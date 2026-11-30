package backup

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// craftedBackup builds an encrypted backup from hand-written tar headers.
func craftedBackup(t *testing.T, entries []tar.Header, bodies [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := range entries {
		if err := tw.WriteHeader(&entries[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(bodies[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return encrypt(t, buf.Bytes(), testPW)
}

func TestExtractRejectsTarExtensions(t *testing.T) {
	manifest := []byte(`{"format":1,"appVersion":"v1","schema":1,"createdAt":"2026-01-01T00:00:00Z","hostname":"x"}`)
	key := bytes.Repeat([]byte{7}, keySize)
	ustar := func(name string, size int) tar.Header {
		return tar.Header{Name: name, Mode: 0o600, Size: int64(size), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
	}
	// A GNU sparse (format 1.0) entry: a few bytes in the file, but it
	// reads back as 5 GB of zeros.
	sparseMap := []byte("0\n")
	sparseMap = append(sparseMap, make([]byte, 512-len(sparseMap))...)
	pax := tar.Header{Name: KeyName, Mode: 0o600, Size: keySize, Typeflag: tar.TypeReg, Format: tar.FormatPAX,
		PAXRecords: map[string]string{"comment": "x"}}
	gnu := tar.Header{Name: KeyName, Mode: 0o600, Size: keySize, Typeflag: tar.TypeReg, Format: tar.FormatGNU}
	big := ustar(DBName, 0)
	big.Size = MaxDBSize + 1

	cases := map[string]struct {
		hdrs   []tar.Header
		bodies [][]byte
	}{
		"pax records": {[]tar.Header{ustar(ManifestName, len(manifest)), pax}, [][]byte{manifest, key}},
		"gnu format":  {[]tar.Header{ustar(ManifestName, len(manifest)), gnu}, [][]byte{manifest, key}},
	}
	tests := map[string][]byte{}
	for name, c := range cases {
		tests[name] = craftedBackup(t, c.hdrs, c.bodies)
	}
	// tar.Writer drops GNU.sparse.* records, so the sparse entry is built
	// by hand: a PAX header block ('x') followed by the regular header.
	// 5 GB is over the size limit; 64 MiB is under it and must be refused
	// for being sparse at all.
	for _, realSize := range []string{"5000000000", "67108864"} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, e := range []struct {
			h tar.Header
			b []byte
		}{{ustar(ManifestName, len(manifest)), manifest}, {ustar(KeyName, keySize), key}} {
			_ = tw.WriteHeader(&e.h)
			_, _ = tw.Write(e.b)
		}
		var recs []byte
		for _, kv := range [][2]string{{"GNU.sparse.major", "1"}, {"GNU.sparse.minor", "0"}, {"GNU.sparse.name", DBName}, {"GNU.sparse.realsize", realSize}} {
			recs = append(recs, paxRecord(kv[0], kv[1])...)
		}
		start := (buf.Len() + 511) / 512 * 512 // the writer pads lazily
		xh := ustar("PaxHeaders.0/"+DBName, len(recs))
		_ = tw.WriteHeader(&xh)
		_, _ = tw.Write(recs)
		db := ustar(DBName, len(sparseMap))
		_ = tw.WriteHeader(&db)
		_, _ = tw.Write(sparseMap)
		_ = tw.Close()
		raw := buf.Bytes()
		setTypeflag(raw[start:start+512], tar.TypeXHeader)
		// Make sure the archive really is what it claims to be.
		tr := tar.NewReader(bytes.NewReader(raw))
		var last *tar.Header
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			last = h
		}
		if last == nil || last.Name != DBName || last.Format != tar.FormatPAX || strconv.FormatInt(last.Size, 10) != realSize {
			t.Fatalf("crafted sparse entry not read as one: %+v", last)
		}
		tests["gnu sparse in pax "+realSize] = encrypt(t, raw, testPW)
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := Extract(bytes.NewReader(data), testPW, dir)
			if !errors.Is(err, ErrBadFile) {
				t.Fatalf("err %v, want ErrBadFile", err)
			}
			if fi, err := os.Stat(filepath.Join(dir, DBName)); err == nil && fi.Size() > 1<<20 {
				t.Fatalf("wrote %d bytes", fi.Size())
			}
		})
	}

	// The header alone is enough to refuse a database over the limit (no
	// body needed: Extract must stop before reading it).
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	h := ustar(ManifestName, len(manifest))
	_ = tw.WriteHeader(&h)
	_, _ = tw.Write(manifest)
	_ = tw.WriteHeader(&big)
	_ = tw.Flush() // incomplete entry: fine, the reader never gets there
	dir := t.TempDir()
	if _, err := Extract(bytes.NewReader(encrypt(t, buf.Bytes(), testPW)), testPW, dir); !errors.Is(err, ErrBadFile) {
		t.Fatalf("oversized database: %v", err)
	}
	if exists(filepath.Join(dir, DBName)) {
		t.Fatal("oversized database written")
	}

	// The plain USTAR entries the writer produces still pass.
	ok := craftedBackup(t, []tar.Header{ustar(ManifestName, len(manifest)), ustar(KeyName, keySize)}, [][]byte{manifest, key})
	if _, err := Extract(bytes.NewReader(ok), testPW, t.TempDir()); !errors.Is(err, ErrBadFile) {
		// missing database → ErrBadFile, but only after both entries passed
		t.Fatalf("plain entries: %v", err)
	}
}

func paxRecord(k, v string) []byte {
	body := " " + k + "=" + v + "\n"
	for l := 1; ; l++ { // l: digits of the total length
		if total := len(body) + l; len(strconv.Itoa(total)) == l {
			return []byte(strconv.Itoa(total) + body)
		}
	}
}

// setTypeflag rewrites the typeflag of a 512-byte tar header block and
// fixes its checksum.
func setTypeflag(blk []byte, flag byte) {
	blk[156] = flag
	copy(blk[148:156], "        ")
	sum := 0
	for _, b := range blk {
		sum += int(b)
	}
	copy(blk[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

func TestPlainEntryAcceptsWriterOutput(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	data := exportTo(t, a)
	if _, err := Extract(bytes.NewReader(data), testPW, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
