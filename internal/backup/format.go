// Package backup implements 备份与迁移: an encrypted, password-protected
// copy of a Switchyard instance (database + credential key) that can be
// restored on the same or another machine.
//
// File format (.sybak):
//
//	"SYBAK1\n"
//	one JSON header line: {"kdf":"scrypt","n":32768,"r":8,"p":1,
//	                       "salt":"<b64>","nonce":"<b64, 7 bytes>","chunk":65536}
//	segments: uint32 big-endian ciphertext length || AES-256-GCM ciphertext
//
// The key is scrypt(password, salt). Segment i is sealed with the nonce
// prefix || uint32(i) || final flag (1 on the last segment, 0 otherwise)
// and SHA-256(magic + header line) as associated data, so reordering,
// truncation, appended data and header edits all fail authentication. A
// wrong password and a tampered file are therefore indistinguishable
// (ErrBadPassword). The plaintext is a tar (see archive.go).
package backup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"

	"golang.org/x/crypto/scrypt"
)

// Magic starts every backup file.
const Magic = "SYBAK1\n"

const (
	chunkSize   = 64 << 10
	noncePrefix = 7
	tagSize     = 16
	maxHeader   = 4 << 10

	scryptN = 1 << 15
	scryptR = 8
	scryptP = 1
	// maxScryptMem bounds the memory a file's KDF parameters may demand.
	maxScryptMem = 256 << 20
)

// MinPasswordLen is the shortest accepted backup password.
const MinPasswordLen = 8

var (
	// ErrBadPassword: the password is wrong or the file was modified or
	// truncated (the two cannot be told apart).
	ErrBadPassword = errors.New("密码不对，或者文件已损坏")
	// ErrBadFile: not a Switchyard backup at all.
	ErrBadFile = errors.New("这不是 Switchyard 备份文件")
)

type header struct {
	KDF   string `json:"kdf"`
	N     int    `json:"n"`
	R     int    `json:"r"`
	P     int    `json:"p"`
	Salt  []byte `json:"salt"`
	Nonce []byte `json:"nonce"`
	Chunk int    `json:"chunk"`
}

func deriveAEAD(password string, h header) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(password), h.Salt, h.N, h.R, h.P, 32)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func headerAAD(line []byte) []byte {
	sum := sha256.Sum256(append([]byte(Magic), line...))
	return sum[:]
}

func segNonce(prefix []byte, i uint32, final bool) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[noncePrefix:], i)
	if final {
		n[11] = 1
	}
	return n
}

// encWriter seals everything written to it; Close writes the final segment.
type encWriter struct {
	w      io.Writer
	aead   cipher.AEAD
	prefix []byte
	aad    []byte
	buf    []byte
	seq    uint32
	out    []byte
	closed bool
}

// NewWriter writes the file header to w and returns a writer that encrypts
// to w. Close must be called to write the final segment (it does not close w).
func NewWriter(w io.Writer, password string) (io.WriteCloser, error) {
	h := header{KDF: "scrypt", N: scryptN, R: scryptR, P: scryptP, Salt: make([]byte, 16), Nonce: make([]byte, noncePrefix), Chunk: chunkSize}
	if _, err := rand.Read(h.Salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(h.Nonce); err != nil {
		return nil, err
	}
	line, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	aead, err := deriveAEAD(password, h)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, Magic); err != nil {
		return nil, err
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return nil, err
	}
	return &encWriter{w: w, aead: aead, prefix: h.Nonce, aad: headerAAD(line), buf: make([]byte, 0, 2*chunkSize)}, nil
}

func (e *encWriter) Write(p []byte) (int, error) {
	if e.closed {
		return 0, errors.New("backup: write after close")
	}
	n := len(p)
	for len(p) > 0 {
		take := min(len(p), 2*chunkSize-len(e.buf))
		e.buf = append(e.buf, p[:take]...)
		p = p[take:]
		// Keep at least one byte back: only Close knows which segment is last.
		for len(e.buf) > chunkSize {
			if err := e.seal(e.buf[:chunkSize], false); err != nil {
				return n - len(p), err
			}
			e.buf = append(e.buf[:0], e.buf[chunkSize:]...)
		}
	}
	return n, nil
}

func (e *encWriter) seal(pt []byte, final bool) error {
	e.out = e.out[:0]
	e.out = binary.BigEndian.AppendUint32(e.out, uint32(len(pt)+tagSize))
	e.out = e.aead.Seal(e.out, segNonce(e.prefix, e.seq, final), pt, e.aad)
	e.seq++
	_, err := e.w.Write(e.out)
	return err
}

func (e *encWriter) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	return e.seal(e.buf, true)
}

// EncryptedSize is the size of the file NewWriter produces for plain bytes
// of plaintext.
func EncryptedSize(plain int64) int64 {
	h := header{KDF: "scrypt", N: scryptN, R: scryptR, P: scryptP, Salt: make([]byte, 16), Nonce: make([]byte, noncePrefix), Chunk: chunkSize}
	line, _ := json.Marshal(h)
	segs := max((plain+chunkSize-1)/chunkSize, 1)
	return int64(len(Magic)+len(line)+1) + segs*(4+tagSize) + plain
}

// decReader decrypts segments.
type decReader struct {
	r      *bufio.Reader
	aead   cipher.AEAD
	prefix []byte
	aad    []byte
	chunk  int
	seq    uint32
	plain  []byte
	pbuf   []byte
	ct     []byte
	done   bool
	err    error
}

// NewReader reads and checks the header of r and returns a reader of the
// plaintext. A header that is not a backup header returns ErrBadFile; any
// authentication failure (wrong password, modified, truncated or extended
// file) surfaces as ErrBadPassword, from NewReader (first segment) or Read.
func NewReader(r io.Reader, password string) (io.Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	magic := make([]byte, len(Magic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != Magic {
		return nil, ErrBadFile
	}
	line, err := readLine(br, maxHeader)
	if err != nil {
		return nil, ErrBadFile
	}
	var h header
	dec := json.NewDecoder(bytes.NewReader(line))
	if err := dec.Decode(&h); err != nil {
		return nil, ErrBadFile
	}
	if h.KDF != "scrypt" || h.N < 1<<14 || h.N > 1<<20 || h.N&(h.N-1) != 0 || h.R < 1 || h.R > 32 || h.P < 1 || h.P > 4 ||
		len(h.Salt) < 16 || len(h.Salt) > 64 || len(h.Nonce) != noncePrefix || h.Chunk < 1<<10 || h.Chunk > 1<<20 ||
		128*int64(h.N)*int64(h.R) > maxScryptMem {
		return nil, ErrBadFile
	}
	aead, err := deriveAEAD(password, h)
	if err != nil {
		return nil, ErrBadFile
	}
	d := &decReader{r: br, aead: aead, prefix: h.Nonce, aad: headerAAD(line), chunk: h.Chunk}
	// Authenticate the first segment now: a wrong password fails here.
	if err := d.next(); err != nil {
		return nil, err
	}
	return d, nil
}

func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == '\n' {
			return out, nil
		}
		if len(out) >= limit {
			return nil, errors.New("header too long")
		}
		out = append(out, b)
	}
}

// next decrypts the next segment into d.plain.
func (d *decReader) next() error {
	var lb [4]byte
	if _, err := io.ReadFull(d.r, lb[:]); err != nil {
		return ErrBadPassword // truncated
	}
	n := int(binary.BigEndian.Uint32(lb[:]))
	if n < tagSize || n > d.chunk+tagSize {
		return ErrBadPassword
	}
	if cap(d.ct) < n {
		d.ct = make([]byte, n)
	}
	ct := d.ct[:n]
	if _, err := io.ReadFull(d.r, ct); err != nil {
		return ErrBadPassword
	}
	// A short segment can only be the final one; a full one may be either.
	final := n < d.chunk+tagSize
	pt, err := d.aead.Open(d.pbuf[:0], segNonce(d.prefix, d.seq, final), ct, d.aad)
	if err != nil && !final {
		final = true
		pt, err = d.aead.Open(d.pbuf[:0], segNonce(d.prefix, d.seq, true), ct, d.aad)
	}
	if err != nil {
		return ErrBadPassword
	}
	d.seq++
	d.pbuf = pt[:0]
	d.plain = pt
	if final {
		d.done = true
		// Nothing may follow the final segment.
		if _, err := d.r.ReadByte(); err != io.EOF {
			return ErrBadPassword
		}
	}
	return nil
}

func (d *decReader) Read(p []byte) (int, error) {
	for len(d.plain) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		if d.done {
			return 0, io.EOF
		}
		if err := d.next(); err != nil {
			d.err = err
			return 0, err
		}
	}
	n := copy(p, d.plain)
	d.plain = d.plain[n:]
	return n, nil
}
