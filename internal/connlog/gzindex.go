package connlog

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// member is one gzip member of a compressed part: where it starts in the
// file, and which uncompressed bytes it holds.
type member struct {
	cOff, uOff, uLen int64
}

// gzIndex lists the members of a .gz part. damaged: the members after the
// last listed one could not be read.
type gzIndex struct {
	members []member
	size    int64 // uncompressed bytes of the listed members
	damaged bool
}

type gzKey struct {
	path string
	size int64
	mod  int64
}

// gzCache keeps the indexes of recently read parts (LRU).
type gzCache struct {
	mu    sync.Mutex
	max   int
	m     map[gzKey]*gzIndex
	order []gzKey // oldest first
}

func newGzCache(n int) *gzCache { return &gzCache{max: n, m: map[gzKey]*gzIndex{}} }

func (c *gzCache) get(k gzKey) *gzIndex {
	c.mu.Lock()
	defer c.mu.Unlock()
	ix := c.m[k]
	if ix != nil {
		c.touch(k)
	}
	return ix
}

func (c *gzCache) touch(k gzKey) {
	for i, o := range c.order {
		if o == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, k)
}

func (c *gzCache) put(k gzKey, ix *gzIndex) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = ix
	c.touch(k)
	for len(c.order) > c.max {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

// forget drops the entries of a path (deleted / replaced).
func (c *gzCache) forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := c.order[:0]
	for _, k := range c.order {
		if k.path == path || k.path == path+".gz" {
			delete(c.m, k)
			continue
		}
		keep = append(keep, k)
	}
	c.order = keep
}

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// index returns the member index of an open .gz part, building it with one
// decompress-only pass when it is not cached. stop (nil = never) is asked
// between members; when it says so, nil is returned (nothing cached).
func (l *Log) index(f *os.File, path string, size int64, mod time.Time, stop func() bool) *gzIndex {
	k := gzKey{path: path, size: size, mod: mod.UnixNano()}
	if ix := l.gz.get(k); ix != nil {
		return ix
	}
	ix := buildIndex(io.NewSectionReader(f, 0, size), stop)
	if ix != nil {
		l.gz.put(k, ix)
	}
	return ix
}

// cachedIndex reports whether the index of a part is cached.
func (l *Log) cachedIndex(path string, size int64, mod time.Time) bool {
	return l.gz.get(gzKey{path: path, size: size, mod: mod.UnixNano()}) != nil
}

func buildIndex(r io.Reader, stop func() bool) *gzIndex {
	ix := &gzIndex{}
	cr := &countReader{r: r}
	br := bufio.NewReaderSize(cr, 64<<10)
	zr, err := gzip.NewReader(br)
	if err != nil {
		ix.damaged = !errors.Is(err, io.EOF)
		return ix
	}
	var cOff int64
	for {
		if stop != nil && stop() {
			return nil
		}
		zr.Multistream(false)
		n, err := io.Copy(io.Discard, zr)
		if err != nil {
			ix.damaged = true
			return ix
		}
		ix.members = append(ix.members, member{cOff: cOff, uOff: ix.size, uLen: n})
		ix.size += n
		cOff = cr.n - int64(br.Buffered())
		if err := zr.Reset(br); err != nil {
			ix.damaged = !errors.Is(err, io.EOF)
			return ix
		}
	}
}

// readMember decompresses one member (at most max bytes).
func readMember(f *os.File, m member, max int64) ([]byte, error) {
	zr, err := newGzip(io.NewSectionReader(f, m.cOff, 1<<62))
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 0, min(m.uLen, max)+1)
	b := bytesWriter{buf: buf}
	if _, err := io.Copy(&b, io.LimitReader(zr, max+1)); err != nil {
		return nil, err
	}
	if int64(len(b.buf)) != m.uLen {
		return nil, errors.New("connlog: member size changed")
	}
	return b.buf, nil
}

type bytesWriter struct{ buf []byte }

func (b *bytesWriter) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// newGzip reads one gzip member from r.
func newGzip(r io.Reader) (*gzip.Reader, error) {
	zr, err := gzip.NewReader(bufio.NewReaderSize(r, 64<<10))
	if err != nil {
		return nil, err
	}
	zr.Multistream(false)
	return zr, nil
}
