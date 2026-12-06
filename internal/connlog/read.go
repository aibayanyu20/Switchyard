package connlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// Query reads one page of a day, newest first.
type Query struct {
	Kind   Kind
	Date   string // YYYY-MM-DD
	Cursor string // "" = newest; else Page.Next of the page before
	Limit  int    // 1-1000 (default 200)
	// Match keeps a row (nil = all).
	Match func(*Row) bool
	// Seen gets every decoded row of the scan, before Match (filter
	// choices).
	Seen func(*Row)
}

// Page is one page of rows.
type Page struct {
	Rows []Row
	// Keys: per row part<<36 | offset of its line (unique within the day
	// and kind; larger = later in the file).
	Keys []int64
	// Next continues with the rows before the last one ("" = none left).
	Next string
	// Stopped: "time" | "bytes" when the scan budget ran out before the
	// page was full; Next continues without gaps or repeats.
	Stopped string
	Damaged bool  // an unreadable piece was skipped
	Gone    bool  // the cursor's file was deleted meanwhile
	Scanned int64 // uncompressed bytes looked at
	Skipped int   // lines that did not parse
}

const (
	defReadLimit = 200
	maxReadLimit = 1000
	maxMember    = 8 << 20 // larger members (not ours) are streamed
	maxCarry     = 4 << 20 // a longer line without '\n' is skipped
	keyShift     = 36      // part<<36 | offset
	offMask      = 1<<36 - 1
)

// plainChunk is the backward read size of plain parts (tests shrink it).
var plainChunk int64 = 1 << 20

var reCursor = regexp.MustCompile(`^(\d{1,4})-(\d{1,12})$`)

// Key is the key of the row at offset off of part p.
func Key(p int, off int64) int64 { return int64(p)<<keyShift | off&offMask }

func cursorOf(p int, off int64) string { return strconv.Itoa(p) + "-" + strconv.FormatInt(off, 10) }

func parseCursor(s string) (int, int64, error) {
	m := reCursor.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, ErrBadCursor
	}
	p, _ := strconv.Atoi(m[1])
	off, _ := strconv.ParseInt(m[2], 10, 64)
	if p > maxPart {
		return 0, 0, ErrBadCursor
	}
	return p, off, nil
}

// partRef is one part of a day: its .gz when both exist.
type partRef struct {
	idx  int
	name string
	gz   bool
}

func (l *Log) dayParts(k Kind, date string) ([]partRef, error) {
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return nil, err
	}
	by := map[int]partRef{}
	for _, f := range files {
		if f.Kind != k || f.Date != date || f.Tmp {
			continue
		}
		if cur, ok := by[f.Part]; !ok || (f.GZ && !cur.gz) {
			by[f.Part] = partRef{idx: f.Part, name: f.Name, gz: f.GZ}
		}
	}
	out := make([]partRef, 0, len(by))
	for _, p := range by {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b partRef) int { return a.idx - b.idx })
	return out, nil
}

// reader is the state of one Read call.
type reader struct {
	ctx      context.Context
	l        *Log
	q        Query
	pg       *Page
	deadline time.Time
	budget   int64
	readAny  bool // a block was read (the budget is only checked after one)
}

// over reports whether the budget ran out (and says why in the page).
func (rd *reader) over() bool {
	if !rd.readAny {
		return false
	}
	switch {
	case rd.pg.Scanned >= rd.budget:
		rd.pg.Stopped = "bytes"
	case !rd.l.readNow().Before(rd.deadline):
		rd.pg.Stopped = "time"
	default:
		return false
	}
	return true
}

// Read returns one page of a day's rows, newest first. Memory: one block
// (≤ 1 MiB plain, ≤ 8 MiB gzip member) plus the page. A call stops after
// ReadDeadline or ReadMaxBytes (between blocks only).
func (l *Log) Read(ctx context.Context, q Query) (Page, error) {
	var pg Page
	if !validDate(q.Date) {
		return pg, ErrBadDate
	}
	if q.Limit <= 0 {
		q.Limit = defReadLimit
	}
	q.Limit = min(q.Limit, maxReadLimit)
	cp, coff, hasCursor := 0, int64(0), q.Cursor != ""
	if hasCursor {
		var err error
		if cp, coff, err = parseCursor(q.Cursor); err != nil {
			return pg, err
		}
	}
	t := time.NewTimer(l.readWait)
	select {
	case l.readSem <- struct{}{}:
		t.Stop()
	case <-t.C:
		return pg, ErrBusy
	case <-ctx.Done():
		t.Stop()
		return pg, ctx.Err()
	}
	defer func() { <-l.readSem }()

	parts, err := l.dayParts(q.Kind, q.Date)
	if err != nil {
		return pg, err
	}
	rd := &reader{ctx: ctx, l: l, q: q, pg: &pg, deadline: l.readNow().Add(l.o.ReadDeadline), budget: l.o.ReadMaxBytes}
	i, off := len(parts)-1, int64(-1)
	if hasCursor {
		j := slices.IndexFunc(parts, func(p partRef) bool { return p.idx == cp })
		if j >= 0 {
			i, off = j, coff
		} else {
			pg.Gone = true
			i = -1
			for j := len(parts) - 1; j >= 0; j-- {
				if parts[j].idx < cp {
					i = j
					break
				}
			}
		}
	}
	for ; i >= 0; i-- {
		if ctx.Err() != nil {
			return pg, ctx.Err()
		}
		if rd.part(parts[i], off) {
			return pg, nil
		}
		off = -1
	}
	pg.Next = ""
	return pg, nil
}

// openPart opens a part for reading; a plain part compressed meanwhile is
// read from its .gz.
func (l *Log) openRead(p partRef) (*os.File, partRef, error) {
	f, err := os.Open(filepath.Join(l.o.Dir, p.name))
	if err == nil || p.gz || !errors.Is(err, fs.ErrNotExist) {
		return f, p, err
	}
	p.name, p.gz = p.name+".gz", true
	f, err = os.Open(filepath.Join(l.o.Dir, p.name))
	return f, p, err
}

// part reads part p backwards from off (-1 = its end). done: the page is
// finished (full or stopped).
func (rd *reader) part(p partRef, off int64) (done bool) {
	f, p, err := rd.l.openRead(p)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			rd.pg.Damaged = true
		}
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		rd.pg.Damaged = true
		return false
	}
	if p.gz {
		return rd.gzPart(f, p, st, off)
	}
	return rd.plainPart(f, p, st.Size(), off)
}

func (rd *reader) plainPart(f *os.File, p partRef, size, off int64) bool {
	end := size
	if off >= 0 {
		end = min(off, size)
	}
	end, err := lineEnd(f, end)
	if err != nil {
		rd.pg.Damaged = true
		return false
	}
	pos := end
	var carry []byte
	buf := make([]byte, 0, plainChunk+64<<10)
	for pos > 0 {
		if rd.over() {
			rd.pg.Next = cursorOf(p.idx, pos+int64(len(carry)))
			return true
		}
		a := max(pos-plainChunk, 0)
		buf = slices.Grow(buf[:0], int(pos-a)+len(carry))[:pos-a]
		n, err := f.ReadAt(buf, a)
		if err != nil && err != io.EOF || int64(n) != pos-a {
			rd.pg.Damaged = true
			return false
		}
		buf = append(buf, carry...)
		rd.readAny = true
		rd.pg.Scanned += pos - a
		var lines []byte
		base := a
		if a > 0 {
			i := bytes.IndexByte(buf, '\n')
			if i < 0 {
				if len(buf) > maxCarry {
					rd.pg.Skipped++
					carry = nil
				} else {
					carry = append(carry[:0:0], buf...)
				}
				pos = a
				continue
			}
			lines, base = buf[i+1:], a+int64(i)+1
			carry = append(carry[:0:0], buf[:i+1]...)
		} else {
			lines, carry = buf, nil
		}
		if rd.lines(p.idx, lines, base, -1) {
			return true
		}
		pos = a
	}
	return false
}

func (rd *reader) gzPart(f *os.File, p partRef, st os.FileInfo, off int64) bool {
	path := filepath.Join(rd.l.o.Dir, p.name)
	// building an index decompresses the whole part: not when the budget
	// is gone already, and it stops when the budget runs out (only after
	// something was read: every call gets somewhere) or the caller left
	resume := func() bool {
		rd.pg.Next = cursorOf(p.idx, offMask)
		if off >= 0 {
			rd.pg.Next = cursorOf(p.idx, off)
		}
		return true
	}
	if !rd.l.cachedIndex(path, st.Size(), st.ModTime()) && rd.over() {
		return resume()
	}
	ix := rd.l.index(f, path, st.Size(), st.ModTime(), func() bool {
		return rd.ctx.Err() != nil || rd.readAny && !rd.l.readNow().Before(rd.deadline)
	})
	if ix == nil {
		if rd.ctx.Err() == nil {
			rd.pg.Stopped = "time"
		}
		return resume()
	}
	if ix.damaged {
		rd.pg.Damaged = true
	}
	if off < 0 || off > ix.size {
		off = ix.size
	}
	for j := len(ix.members) - 1; j >= 0; j-- {
		m := ix.members[j]
		if m.uOff >= off {
			continue
		}
		if rd.over() {
			rd.pg.Next = cursorOf(p.idx, min(off, m.uOff+m.uLen))
			return true
		}
		if m.uLen > maxMember {
			if rd.stream(f, p, m, off) {
				return true
			}
			continue
		}
		data, err := readMember(f, m, maxMember)
		rd.readAny = true
		if err != nil {
			rd.pg.Damaged = true
			continue
		}
		rd.pg.Scanned += int64(len(data))
		if rd.lines(p.idx, data, m.uOff, off) {
			return true
		}
	}
	return false
}

// lines handles the whole lines of a block newest first (a remainder
// without '\n' is dropped); lines starting at or after limit (≥ 0) are
// skipped. true: the page is full.
func (rd *reader) lines(part int, b []byte, base, limit int64) bool {
	var starts []int
	s := 0
	for s < len(b) {
		i := bytes.IndexByte(b[s:], '\n')
		if i < 0 {
			break
		}
		starts = append(starts, s)
		s += i + 1
	}
	for j := len(starts) - 1; j >= 0; j-- {
		st := starts[j]
		off := base + int64(st)
		if limit >= 0 && off >= limit {
			continue
		}
		line := b[st:]
		line = line[:bytes.IndexByte(line, '\n')]
		if rd.take(part, off, line) {
			return true
		}
	}
	return false
}

// take decodes one line; true when the page is now full (Next set).
func (rd *reader) take(part int, off int64, line []byte) bool {
	var r Row
	if len(bytes.TrimSpace(line)) == 0 {
		return false
	}
	if err := json.Unmarshal(line, &r); err != nil || r.V == 0 {
		rd.pg.Skipped++
		return false
	}
	if rd.q.Seen != nil {
		rd.q.Seen(&r)
	}
	if rd.q.Match != nil && !rd.q.Match(&r) {
		return false
	}
	rd.pg.Rows = append(rd.pg.Rows, r)
	rd.pg.Keys = append(rd.pg.Keys, Key(part, off))
	if len(rd.pg.Rows) >= rd.q.Limit {
		rd.pg.Next = cursorOf(part, off)
		return true
	}
	return false
}

// stream reads a member too large to hold (not written by us) forward,
// keeping only the last matches before limit that still fit the page.
func (rd *reader) stream(f *os.File, p partRef, m member, limit int64) bool {
	rd.readAny = true
	zr, err := newMemberReader(f, m)
	if err != nil {
		rd.pg.Damaged = true
		return false
	}
	need := rd.q.Limit - len(rd.pg.Rows)
	type hit struct {
		r   Row
		off int64
	}
	ring := make([]hit, 0, need)
	head, overflow := 0, false
	br := bufio.NewReaderSize(zr, 64<<10)
	off := m.uOff
	var long []byte
	for off < limit {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if len(long)+len(line) <= maxCarry {
				long = append(long, line...)
			}
			off += int64(len(line))
			continue
		}
		start := off - int64(len(long))
		off += int64(len(line))
		if err != nil {
			if err != io.EOF {
				rd.pg.Damaged = true
			}
			break
		}
		full := line
		if long != nil {
			full = append(long, line...)
			long = nil
		}
		rd.pg.Scanned += int64(len(full))
		var r Row
		body := full[:len(full)-1]
		if len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		if err := json.Unmarshal(body, &r); err != nil || r.V == 0 {
			rd.pg.Skipped++
			continue
		}
		if rd.q.Seen != nil {
			rd.q.Seen(&r)
		}
		if rd.q.Match != nil && !rd.q.Match(&r) {
			continue
		}
		if len(ring) < need {
			ring = append(ring, hit{r, start})
		} else {
			ring[head] = hit{r, start}
			head = (head + 1) % need
			overflow = true
		}
	}
	// newest first
	for i := len(ring) - 1; i >= 0; i-- {
		h := ring[(head+i)%len(ring)]
		rd.pg.Rows = append(rd.pg.Rows, h.r)
		rd.pg.Keys = append(rd.pg.Keys, Key(p.idx, h.off))
	}
	if len(rd.pg.Rows) >= rd.q.Limit && len(ring) > 0 {
		if overflow || len(ring) == need {
			rd.pg.Next = cursorOf(p.idx, ring[head%len(ring)].off)
			return true
		}
	}
	return false
}

func newMemberReader(f *os.File, m member) (io.Reader, error) {
	zr, err := newGzip(io.NewSectionReader(f, m.cOff, 1<<62))
	if err != nil {
		return nil, err
	}
	return zr, nil
}
