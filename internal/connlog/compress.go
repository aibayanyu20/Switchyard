package connlog

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// testHook, when set (tests), is called after each step of a compression
// ("tmp-written", "renamed", "removed"); true stops the job right there as
// if the process had died.
var testHook func(step string) bool

func crashAt(step string) bool { return testHook != nil && testHook(step) }

// compressor is the queue of plain past-day parts to gzip, worked off by
// one goroutine (runCompressor).
type compressor struct {
	mu       sync.Mutex
	queue    []string        // plain file names, oldest first
	queued   map[string]bool // in queue
	deferred map[string]bool // skipped (low disk / error): retried later
	cur      string
	cancelF  context.CancelFunc
	curDone  chan struct{}
	wake     chan struct{}
	quit     chan struct{}
	stopped  bool
}

func (c *compressor) init() {
	c.queued, c.deferred = map[string]bool{}, map[string]bool{}
	c.wake, c.quit = make(chan struct{}, 1), make(chan struct{})
}

func (c *compressor) kick() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *compressor) add(name string) {
	c.mu.Lock()
	if c.stopped || c.queued[name] || c.cur == name {
		c.mu.Unlock()
		return
	}
	delete(c.deferred, name)
	c.queued[name] = true
	c.queue = append(c.queue, name)
	c.mu.Unlock()
	c.kick()
}

// next pops the next job and makes it current.
func (c *compressor) next() (string, context.Context, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || len(c.queue) == 0 {
		return "", nil, false
	}
	name := c.queue[0]
	c.queue = c.queue[1:]
	delete(c.queued, name)
	ctx, cancel := context.WithCancel(context.Background())
	c.cur, c.cancelF, c.curDone = name, cancel, make(chan struct{})
	return name, ctx, true
}

func (c *compressor) finish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelF()
	close(c.curDone)
	c.cur, c.cancelF, c.curDone = "", nil, nil
}

func (c *compressor) deferJob(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deferred[name] = true
}

func (c *compressor) retryDeferred() {
	c.mu.Lock()
	names := make([]string, 0, len(c.deferred))
	for n := range c.deferred {
		names = append(names, n)
	}
	c.mu.Unlock()
	for _, n := range names {
		c.add(n)
	}
}

// cancel drops the queued jobs match reports true for and stops a running
// one, waiting until it is gone (its .tmp removed).
func (c *compressor) cancel(match func(name string) bool) {
	c.mu.Lock()
	q := c.queue[:0]
	for _, n := range c.queue {
		if match(n) {
			delete(c.queued, n)
		} else {
			q = append(q, n)
		}
	}
	c.queue = q
	for n := range c.deferred {
		if match(n) {
			delete(c.deferred, n)
		}
	}
	var wait chan struct{}
	if c.cur != "" && match(c.cur) {
		c.cancelF()
		wait = c.curDone
	}
	c.mu.Unlock()
	if wait != nil {
		<-wait
	}
}

// busy reports whether name is queued, being compressed or waiting for a
// retry (the writer must not reopen it).
func (c *compressor) busy(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queued[name] || c.cur == name || c.deferred[name]
}

func (c *compressor) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.queue)
	if c.cur != "" {
		n++
	}
	return n
}

// stop ends runCompressor (a running job is cancelled).
func (c *compressor) stop() {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.stopped = true
	if c.cancelF != nil {
		c.cancelF()
	}
	c.mu.Unlock()
	close(c.quit)
}

func (l *Log) runCompressor() {
	retry := time.NewTicker(l.o.CompressRetry)
	defer retry.Stop()
	for {
		name, ctx, ok := l.cq.next()
		if !ok {
			select {
			case <-l.cq.quit:
				return
			case <-l.cq.wake:
			case <-retry.C:
				l.cq.retryDeferred()
			}
			continue
		}
		done, again := l.compressOne(ctx, name)
		l.cq.finish()
		if again {
			l.cq.add(name)
		}
		if done {
			select {
			case l.retKick <- struct{}{}:
			default:
			}
		}
	}
}

// compressOne gzips the plain part name into name.gz:
//
//  0. name.gz exists already → remove name (an interrupted finish)
//  1. enough free space for the copy, else skip (retried later)
//  2. create name.gz.tmp (O_EXCL)
//  3. copy into gzip members of MemberBytes, cut at '\n'
//  4. fsync, close
//  5. under fsMu: name is still closed and as large as what was copied
//     (else the .tmp goes and the job is queued again), rename to
//     name.gz, fsync the dir
//  6. remove name, fsync the dir
//
// A crash before 5 leaves the .tmp (removed at the next Start, the plain
// file intact); between 5 and 6 both exist and the .gz is complete (the
// plain one is removed at the next Start; readers prefer .gz). It reports
// whether a file was finished, and whether the job should run again.
func (l *Log) compressOne(ctx context.Context, name string) (done, again bool) {
	dir := l.o.Dir
	plain := filepath.Join(dir, name)
	gzPath := plain + ".gz"
	tmp := gzPath + ".tmp"
	if l.isOpen(name) {
		return false, false
	}
	if _, err := os.Stat(gzPath); err == nil {
		l.fsMu.Lock()
		if !l.isOpen(name) {
			_ = os.Remove(plain)
			syncDir(dir)
		}
		l.fsMu.Unlock()
		return true, false
	}
	st, err := os.Stat(plain)
	if err != nil {
		return false, false // deleted meanwhile
	}
	if !l.roomToCompress(uint64(st.Size())) {
		l.cq.deferJob(name)
		return false, false
	}
	copied, err := l.gzipTo(ctx, plain, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		if ctx.Err() == nil && !errors.Is(err, errEmpty) {
			l.o.Logger.Warn("connection history: compress", "file", name, "err", shortErr(err))
			l.cq.deferJob(name)
		}
		if errors.Is(err, errEmpty) && ctx.Err() == nil {
			l.fsMu.Lock()
			if st, err := os.Stat(plain); err == nil && st.Size() == copied && !l.isOpen(name) {
				_ = os.Remove(plain)
				syncDir(dir)
			}
			l.fsMu.Unlock()
			return true, false
		}
		return false, false
	}
	if crashAt("tmp-written") {
		return false, false
	}
	l.fsMu.Lock()
	if ctx.Err() != nil {
		l.fsMu.Unlock()
		_ = os.Remove(tmp)
		return false, false
	}
	// the writer may have written to it since the copy (a clock stepped
	// back reopened the day): the copy would lose those rows
	if now, err := os.Stat(plain); err != nil || now.Size() != copied || l.isOpen(name) {
		open := l.isOpen(name)
		l.fsMu.Unlock()
		_ = os.Remove(tmp)
		// an open file is queued again when it is closed
		return false, err == nil && !open
	}
	if err := os.Rename(tmp, gzPath); err != nil {
		l.fsMu.Unlock()
		_ = os.Remove(tmp)
		l.o.Logger.Warn("connection history: compress", "file", name, "err", shortErr(err))
		l.cq.deferJob(name)
		return false, false
	}
	syncDir(dir)
	if crashAt("renamed") {
		l.fsMu.Unlock()
		return false, false
	}
	_ = os.Remove(plain)
	syncDir(dir)
	l.fsMu.Unlock()
	l.gz.forget(plain)
	crashAt("removed")
	return true, false
}

// roomToCompress: the copy of a size-byte file keeps the free space above
// the pause limits; while writing is paused for low disk anyway, above
// CompressFloor (compressing frees most of the file).
func (l *Log) roomToCompress(size uint64) bool {
	paused := l.pauseReason() == PauseDiskLow
	ds, err := l.o.DiskFree(l.o.Dir)
	if err != nil {
		return !paused
	}
	free := ds.Free - min(size, ds.Free)
	if paused {
		return free >= l.o.CompressFloor
	}
	pct := 100.0
	if ds.Total > 0 {
		pct = float64(free) / float64(ds.Total) * 100
	}
	return free >= l.o.MinFreeBytes && pct >= l.o.MinFreePct
}

const errEmpty = errString("empty file")

// gzipTo writes the whole lines of src to a new dst as gzip members of
// about MemberBytes each (every member holds whole lines), then fsyncs. It
// returns the size src had when the copy began.
func (l *Log) gzipTo(ctx context.Context, src, dst string) (size int64, err error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return 0, err
	}
	size = st.Size()
	end, err := lineEnd(in, size)
	if err != nil {
		return size, err
	}
	if end == 0 {
		return size, errEmpty
	}
	_ = os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return size, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = out.Close()
		}
	}()
	bw := bufio.NewWriterSize(out, 256<<10)
	zw, _ := gzip.NewWriterLevel(bw, gzip.DefaultCompression)
	br := bufio.NewReaderSize(io.LimitReader(in, end), 256<<10)
	var member int64
	for {
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			if _, werr := zw.Write(line); werr != nil {
				return size, werr
			}
			member += int64(len(line))
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return size, err
		}
		if member >= l.o.MemberBytes {
			if err := zw.Close(); err != nil {
				return size, err
			}
			if ctx.Err() != nil {
				return size, ctx.Err()
			}
			zw.Reset(bw)
			member = 0
		}
	}
	if member > 0 {
		if err := zw.Close(); err != nil {
			return size, err
		}
	}
	if err := bw.Flush(); err != nil {
		return size, err
	}
	if err := out.Sync(); err != nil {
		return size, err
	}
	ok = true
	return size, out.Close()
}
