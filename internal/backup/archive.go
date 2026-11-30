package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"switchyard/internal/relay"
	"switchyard/internal/store"
)

// FormatVersion is Manifest.Format of the files this package writes.
const FormatVersion = 1

// Archive entry names (the only entries a backup may contain).
const (
	ManifestName = "manifest.json"
	DBName       = "switchyard.db"
	KeyName      = relay.SecretKeyFile
)

// MaxDBSize is the largest database a backup may carry: the size of the
// largest upload the panel accepts, so a small file can never expand into
// more than that on disk.
const MaxDBSize = 512 << 20

const (
	maxManifest = 64 << 10
	maxDB       = MaxDBSize
	keySize     = 32
)

// Counts summarises what a backup holds (shown before restoring).
type Counts struct {
	Servers      int `json:"servers"`
	Nodes        int `json:"nodes"`
	Devices      int `json:"devices"`
	Subscribers  int `json:"subscribers"`
	ExternalSubs int `json:"externalSubs"`
	GlobalRules  int `json:"globalRules"`
}

// Manifest is manifest.json.
type Manifest struct {
	Format     int    `json:"format"`
	AppVersion string `json:"appVersion"`
	Schema     int    `json:"schema"`
	CreatedAt  string `json:"createdAt"`
	Hostname   string `json:"hostname"`
	Counts     Counts `json:"counts"`
}

// TooNewError: the backup needs a newer Switchyard than this one.
type TooNewError struct {
	AppVersion string
	Schema     int
}

func (e *TooNewError) Error() string {
	v := e.AppVersion
	if v == "" {
		v = "（未知）"
	}
	return fmt.Sprintf("这个备份来自更新的版本 %s，请先把本机升级到同版本或更新", v)
}

// Hostname returns this machine's host name ("switchyard" if unknown).
func Hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "switchyard"
	}
	return h
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9.-]+`)

// FileName is the suggested file name of a backup made now on host.
func FileName(host string, now time.Time) string {
	h := unsafeName.ReplaceAllString(host, "-")
	if len(h) > 64 {
		h = h[:64]
	}
	h = strings.Trim(h, ".-")
	if h == "" {
		h = "switchyard"
	}
	return fmt.Sprintf("switchyard-backup-%s-%s.sybak", h, now.Format("20060102-1504"))
}

// Snapshot is a consistent copy of an instance, ready to be written.
type Snapshot struct {
	Manifest Manifest
	dbPath   string
	key      []byte
	dbSize   int64
}

// Close removes the temporary database copy.
func (s *Snapshot) Close() error {
	if s.dbPath == "" {
		return nil
	}
	err := os.Remove(s.dbPath)
	s.dbPath = ""
	return err
}

// Size is the exact size of the encrypted file WriteTo produces.
func (s *Snapshot) Size() int64 {
	return EncryptedSize(s.tarSize())
}

func tarEntrySize(n int64) int64 { return 512 + (n+511)/512*512 }

func (s *Snapshot) manifestJSON() []byte {
	b, _ := json.MarshalIndent(s.Manifest, "", "  ")
	return b
}

func (s *Snapshot) tarSize() int64 {
	return tarEntrySize(int64(len(s.manifestJSON()))) + tarEntrySize(int64(len(s.key))) + tarEntrySize(s.dbSize) + 1024
}

// TakeSnapshot copies the live database (VACUUM INTO, safe while the server
// runs) into a temporary file in dataDir and reads relay-secret.key. When
// the key file does not exist yet nothing was ever sealed with it, so a new
// random key goes into the backup instead (the data dir is not changed).
// The caller must Close the snapshot.
func TakeSnapshot(ctx context.Context, st *store.Store, dataDir, appVersion string, now time.Time) (*Snapshot, error) {
	if dataDir == "" {
		return nil, errors.New("backup: no data directory")
	}
	key, err := os.ReadFile(filepath.Join(dataDir, relay.SecretKeyFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
		key = make([]byte, keySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", relay.SecretKeyFile, err)
	case len(key) != keySize:
		return nil, fmt.Errorf("%s: want %d bytes, got %d", relay.SecretKeyFile, keySize, len(key))
	}
	counts, err := countAll(ctx, st)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dataDir, tempPrefix+"snapshot-*.db")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	f.Close()
	snap := &Snapshot{dbPath: path, key: key}
	if err := st.Snapshot(ctx, path); err != nil {
		snap.Close()
		return nil, fmt.Errorf("snapshot database: %w", err)
	}
	ver, err := store.CheckDatabase(ctx, path)
	if err != nil {
		snap.Close()
		return nil, fmt.Errorf("check snapshot: %w", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		snap.Close()
		return nil, err
	}
	snap.dbSize = fi.Size()
	if snap.dbSize > MaxDBSize {
		snap.Close()
		return nil, fmt.Errorf("the database is %d MiB; a backup can hold at most %d MiB", snap.dbSize>>20, MaxDBSize>>20)
	}
	snap.Manifest = Manifest{
		Format:     FormatVersion,
		AppVersion: appVersion,
		Schema:     ver,
		CreatedAt:  now.UTC().Format(time.RFC3339),
		Hostname:   Hostname(),
		Counts:     counts,
	}
	return snap, nil
}

func countAll(ctx context.Context, st *store.Store) (Counts, error) {
	var c Counts
	relays, err := st.ListRelays(ctx)
	if err != nil {
		return c, err
	}
	nodes, err := st.ListNodes(ctx)
	if err != nil {
		return c, err
	}
	devices, err := st.ListDevices(ctx)
	if err != nil {
		return c, err
	}
	subs, err := st.ListSubscribers(ctx)
	if err != nil {
		return c, err
	}
	ext, err := st.ListExternalSubs(ctx)
	if err != nil {
		return c, err
	}
	rules, err := st.GetGlobalRules(ctx)
	if err != nil {
		return c, err
	}
	return Counts{Servers: len(relays), Nodes: len(nodes), Devices: len(devices), Subscribers: len(subs),
		ExternalSubs: len(ext), GlobalRules: len(rules)}, nil
}

// WriteTo writes the encrypted backup to w.
func (s *Snapshot) WriteTo(w io.Writer, password string) error {
	if len(password) < MinPasswordLen {
		return errors.New("backup: password too short")
	}
	ew, err := NewWriter(w, password)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(ew)
	mt := time.Now().Truncate(time.Second)
	add := func(name string, size int64, r io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: mt, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		n, err := io.Copy(tw, io.LimitReader(r, size))
		if err == nil && n != size {
			err = fmt.Errorf("%s changed while writing the backup", name)
		}
		return err
	}
	mj := s.manifestJSON()
	if err := add(ManifestName, int64(len(mj)), bytes.NewReader(mj)); err != nil {
		return err
	}
	if err := add(KeyName, int64(len(s.key)), bytes.NewReader(s.key)); err != nil {
		return err
	}
	db, err := os.Open(s.dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := add(DBName, s.dbSize, db); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return ew.Close()
}

// Extract decrypts a backup from r into dir (which must exist and be
// private): manifest.json, switchyard.db and relay-secret.key. Entries
// are checked strictly (only those three names, each once, plain USTAR
// regular files without PAX/GNU extensions such as sparse maps, size
// limits), so at most MaxDBSize plus a few KiB is ever written. It stops early with *TooNewError when the manifest says the
// backup is newer than this binary supports.
func Extract(r io.Reader, password, dir string) (Manifest, error) {
	var m Manifest
	pr, err := NewReader(r, password)
	if err != nil {
		return m, err
	}
	tr := tar.NewReader(pr)
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, wrapRead(err)
		}
		limit := int64(0)
		switch hdr.Name {
		case ManifestName:
			limit = maxManifest
		case DBName:
			limit = maxDB
		case KeyName:
			limit = keySize
		default:
			return m, ErrBadFile
		}
		if seen[hdr.Name] || !plainEntry(hdr) || hdr.Size < 0 || hdr.Size > limit {
			return m, ErrBadFile
		}
		seen[hdr.Name] = true
		if hdr.Name == ManifestName {
			b, err := io.ReadAll(io.LimitReader(tr, limit))
			if err != nil {
				return m, wrapRead(err)
			}
			if err := json.Unmarshal(b, &m); err != nil {
				return m, ErrBadFile
			}
			if m.Format > FormatVersion || m.Schema > store.SchemaVersion() {
				return m, &TooNewError{AppVersion: m.AppVersion, Schema: m.Schema}
			}
			if m.Format < 1 {
				return m, ErrBadFile
			}
			if err := os.WriteFile(filepath.Join(dir, ManifestName), b, 0o600); err != nil {
				return m, err
			}
			continue
		}
		if err := writeEntry(filepath.Join(dir, hdr.Name), tr, hdr.Size); err != nil {
			return m, err
		}
	}
	if !seen[ManifestName] || !seen[DBName] || !seen[KeyName] {
		return m, ErrBadFile
	}
	// The encrypted stream must end exactly here (its final segment
	// authenticates the end); drain the tar padding / trailer.
	if _, err := io.Copy(io.Discard, pr); err != nil {
		return m, wrapRead(err)
	}
	return m, nil
}

// plainEntry reports whether hdr is what Snapshot.WriteTo writes: a USTAR
// regular file with no PAX records (GNU sparse maps, which make a tiny
// entry read back as gigabytes of zeros, travel in PAX records) and no
// GNU extensions.
func plainEntry(hdr *tar.Header) bool {
	return hdr.Typeflag == tar.TypeReg && hdr.Format == tar.FormatUSTAR && len(hdr.PAXRecords) == 0
}

func wrapRead(err error) error {
	if errors.Is(err, ErrBadPassword) {
		return ErrBadPassword
	}
	var te *TooNewError
	if errors.As(err, &te) {
		return err
	}
	return ErrBadFile
}

func writeEntry(path string, r io.Reader, size int64) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	n, err := io.Copy(f, io.LimitReader(r, size))
	if err != nil {
		return wrapRead(err)
	}
	if n != size {
		return ErrBadFile
	}
	return f.Sync()
}

// Problem is a reason (Chinese) why an extracted backup cannot be restored.
type Problem string

// Validate checks an extracted backup in dir: the key is 32 bytes and the
// database opens, passes PRAGMA integrity_check and is not newer than this
// binary (*TooNewError). A problem with the contents returns a non-empty
// Problem and a nil error.
func Validate(ctx context.Context, dir string, m Manifest) (Problem, error) {
	key, err := os.ReadFile(filepath.Join(dir, KeyName))
	if err != nil {
		return "", err
	}
	if len(key) != keySize {
		return "备份里的密钥文件不完整", nil
	}
	ver, err := store.CheckDatabase(ctx, filepath.Join(dir, DBName))
	if err != nil {
		return "备份里的数据库已损坏，无法使用", nil
	}
	if ver > store.SchemaVersion() {
		return "", &TooNewError{AppVersion: m.AppVersion, Schema: ver}
	}
	if ver < 1 {
		return "备份里的数据库是空的", nil
	}
	return "", nil
}

// Inspect decrypts and checks the backup in r inside a temporary directory
// under tmpParent (removed before returning) and returns its manifest.
func Inspect(ctx context.Context, r io.Reader, password, tmpParent string) (Manifest, Problem, error) {
	dir, err := os.MkdirTemp(tmpParent, tempPrefix+"inspect-*")
	if err != nil {
		return Manifest{}, "", err
	}
	defer os.RemoveAll(dir)
	m, err := Extract(r, password, dir)
	if err != nil {
		return m, "", err
	}
	p, err := Validate(ctx, dir, m)
	return m, p, err
}
