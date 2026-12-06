package connlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const maxBatch = 512

func idxKey(k Kind, day string) string { return k.String() + "/" + day }

// runWriter is the one goroutine that writes, rotates, checks the disk and
// applies retention.
func (l *Log) runWriter() {
	t := time.NewTicker(l.o.FlushEvery)
	defer t.Stop()
	for {
		select {
		case it := <-l.ch:
			l.batch = append(l.batch[:0], it)
			l.fill()
			l.write(l.batch)
		case m := <-l.ctl:
			if l.handle(m) {
				return
			}
		case <-l.limKick:
			if !l.enabled.Load() {
				l.closeAll(true)
			}
			l.retention()
		case <-l.retKick:
			l.retention()
		case <-t.C:
			l.tick(false)
		}
	}
}

// fill adds what is queued to l.batch without blocking.
func (l *Log) fill() {
	for len(l.batch) < maxBatch {
		select {
		case it := <-l.ch:
			l.batch = append(l.batch, it)
		default:
			return
		}
	}
}

// drain writes (or with discard drops) everything queued now.
func (l *Log) drain(discard bool) {
	for {
		l.batch = l.batch[:0]
		l.fill()
		if len(l.batch) == 0 {
			return
		}
		if !discard {
			l.write(l.batch)
		}
	}
}

func (l *Log) handle(m ctlMsg) (stop bool) {
	var r ctlReply
	switch m.kind {
	case ctlFlush:
		l.drain(false)
		l.tick(true)
	case ctlClear:
		l.drain(m.date == "")
		r.files, r.bytes, r.err = l.removeDay(m.date)
	case ctlClose:
		l.drain(false)
		l.closeAll(true)
		stop = true
	}
	if m.reply != nil {
		m.reply <- r
	}
	return stop
}

// tick: flush, day rollover, write-error retry, and when due (or forced)
// the disk check and retention.
func (l *Log) tick(force bool) {
	l.flushAll()
	l.rollover()
	l.retryWrite()
	now := time.Now()
	if force || now.Sub(l.lastDisk) >= l.o.DiskEvery {
		l.lastDisk = now
		l.diskCheck()
	}
	if force || now.Sub(l.lastRet) >= l.o.RetentionEvery {
		l.lastRet = now
		l.retention()
	}
}

// write writes one batch.
func (l *Log) write(batch []item) {
	if len(batch) == 0 || !l.enabled.Load() {
		return // turned off meanwhile: not saved, not counted
	}
	if l.paused.Load() {
		l.notSaved.Add(uint64(len(batch)))
		return
	}
	if l.o.Prepare != nil {
		var groups [2][]*Row
		for i := range batch {
			groups[batch[i].k] = append(groups[batch[i].k], &batch[i].r)
		}
		for k, rows := range groups {
			if len(rows) > 0 {
				l.o.Prepare(Kind(k), rows)
			}
		}
	}
	today := l.today()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for i := range batch {
		if l.paused.Load() {
			l.notSaved.Add(uint64(len(batch) - i))
			break
		}
		l.writeRow(batch[i].k, &batch[i].r, today, &buf, enc)
	}
	if l.total > l.getLimits().MaxBytes {
		l.retention()
	}
}

func (l *Log) writeRow(k Kind, r *Row, today string, buf *bytes.Buffer, enc *json.Encoder) {
	r.V = RowVersion
	r.normTimes()
	// a row from before midnight goes to today's file; never to a day
	// older than the newest one written (a clock stepped back)
	day := max(l.dateOf(r.Time()), today, l.maxDay)
	p := l.open[k]
	if p != nil && day > p.day {
		l.closePart(p, true)
		p = nil
		l.queuePast()
	}
	if p != nil && day < p.day {
		day = p.day // straggler: the open file
	}
	buf.Reset()
	if err := enc.Encode(r); err != nil || buf.Len() > MaxLine {
		l.dropped.Add(1)
		return
	}
	line := buf.Bytes()
	if p != nil && p.size > 0 && p.size+int64(len(line)) > l.partBytes() {
		l.minIdx[idxKey(k, p.day)] = p.idx + 1
		l.closePart(p, true)
		p = nil
	}
	if p == nil {
		if p = l.openPart(k, day); p == nil {
			l.notSaved.Add(1)
			return
		}
		l.maxDay = max(l.maxDay, p.day)
	}
	if _, err := p.bw.Write(line); err != nil {
		l.writeErr(err)
		l.notSaved.Add(1)
		return
	}
	p.size += int64(len(line))
	l.total += int64(len(line))
}

// partBytes is the size past which a day continues in the next part:
// PartBytes, or an eighth of 最多占用 when that is smaller (at least
// minPartBytes), so the size limit drops a busy day's oldest rows a part
// at a time instead of the whole day.
func (l *Log) partBytes() int64 {
	return min(max(l.getLimits().MaxBytes/8, minPartBytes), l.o.PartBytes)
}

// openPart opens the file rows of (k, day) go to: the highest part when it
// is plain and below partBytes (its torn tail cut), else the next one. A
// part the compressor has queued or is working on is never reopened. The
// directory is listed and the file opened under fsMu, so a compression
// finishing at the same moment is seen.
func (l *Log) openPart(k Kind, day string) *part {
	l.diskCheck()
	if l.paused.Load() {
		return nil
	}
	if err := os.MkdirAll(l.o.Dir, 0o700); err != nil {
		l.writeErr(err)
		return nil
	}
	l.fsMu.Lock()
	p, err := l.openPartLocked(k, day)
	l.fsMu.Unlock()
	if err != nil {
		l.writeErr(err)
		return nil
	}
	return p
}

func (l *Log) openPartLocked(k Kind, day string) (*part, error) {
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return nil, err
	}
	high, plainSize, gz := -1, int64(-1), false
	for _, f := range files {
		if f.Kind != k || f.Date != day || f.Tmp {
			continue
		}
		if f.Part > high {
			high, plainSize, gz = f.Part, -1, false
		}
		if f.Part == high {
			if f.GZ {
				gz = true
			} else {
				plainSize = f.Size
			}
		}
	}
	idx := 0
	if high >= 0 {
		idx = high + 1
		if !gz && plainSize >= 0 && plainSize < l.partBytes() {
			idx = high
		}
	}
	idx = max(idx, l.minIdx[idxKey(k, day)])
	for idx <= maxPart && l.cq.busy(fileName(k, day, idx, false)) {
		idx++
	}
	if idx > maxPart {
		return nil, &os.PathError{Op: "open", Path: fileName(k, day, idx, false), Err: errTooManyParts}
	}
	name := fileName(k, day, idx, false)
	path := filepath.Join(l.o.Dir, name)
	if idx == high && plainSize > 0 {
		// a write error may have left half a line: the next row must not
		// be glued to it
		if _, err := repairTail(path, plainSize); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	p := &part{kind: k, day: day, idx: idx, name: name, f: f, bw: bufio.NewWriterSize(f, 64<<10), size: st.Size()}
	l.open[k] = p
	l.setOpen(name, true)
	return p, nil
}

type errString string

func (e errString) Error() string { return string(e) }

const errTooManyParts = errString("too many parts")

// closePart flushes (with sync: fsyncs) and closes p.
func (l *Log) closePart(p *part, sync bool) {
	err := p.bw.Flush()
	if err == nil && sync {
		err = p.f.Sync()
	}
	if cerr := p.f.Close(); err == nil {
		err = cerr
	}
	l.setOpen(p.name, false)
	if l.open[p.kind] == p {
		l.open[p.kind] = nil
	}
	if err != nil {
		l.writeErr(err)
	}
}

func (l *Log) closeAll(sync bool) {
	for _, p := range l.open {
		if p != nil {
			l.closePart(p, sync)
		}
	}
}

// flushAll writes the buffered rows to the files (no fsync).
func (l *Log) flushAll() {
	for _, p := range l.open {
		if p == nil {
			continue
		}
		if err := p.bw.Flush(); err != nil {
			l.writeErr(err)
			return
		}
	}
}

// rollover closes the files of days before today; on a new day (also with
// no file open: 长期保存 off or paused at midnight) it queues the past
// days for compression and applies retention. A clock stepped back a
// little keeps writing to the newest day's file; one that was more than a
// day ahead and is right again closes the files of those future days.
func (l *Log) rollover() {
	today := l.today()
	if l.maxDay > addDays(today, 1) {
		for _, p := range l.open {
			if p != nil && p.day > today {
				l.closePart(p, true)
			}
		}
		l.maxDay = today
	}
	l.maxDay = max(l.maxDay, today)
	rolled := false
	for _, p := range l.open {
		if p != nil && p.day < today {
			l.closePart(p, true)
			rolled = true
		}
	}
	if rolled || today != l.lastDay {
		l.lastDay = today
		l.queuePast()
		l.retention()
	}
}

// queuePast queues the plain files of past days that are not open for
// compression, oldest first.
func (l *Log) queuePast() {
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return
	}
	today := l.today()
	var names []fileInfo
	for _, f := range files {
		if f.GZ || f.Tmp || f.Date >= today || l.isOpen(f.Name) {
			continue
		}
		names = append(names, f)
	}
	sortFiles(names)
	for _, f := range names {
		l.cq.add(f.Name)
	}
}

// sortFiles orders oldest first: (day, part, kind, plain before gz).
func sortFiles(fs []fileInfo) {
	slices.SortFunc(fs, func(a, b fileInfo) int {
		switch {
		case a.Date != b.Date:
			return cmpStr(a.Date, b.Date)
		case a.Part != b.Part:
			return a.Part - b.Part
		case a.Kind != b.Kind:
			return int(a.Kind) - int(b.Kind)
		case a.GZ != b.GZ:
			if a.GZ {
				return 1
			}
			return -1
		}
		return cmpStr(a.Name, b.Name)
	})
}

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// plainName is the name of a part without .gz / .tmp.
func plainName(f fileInfo) string { return fileName(f.Kind, f.Date, f.Part, false) }

// removeDay deletes the files of date ("" = all): open parts are closed
// first, compression of them is cancelled. Writer goroutine (or not
// running).
func (l *Log) removeDay(date string) (int, int64, error) {
	for _, p := range l.open {
		if p != nil && (date == "" || p.day == date) {
			l.closePart(p, false)
		}
	}
	match := func(name string) bool {
		if date == "" {
			return true
		}
		f, ok := parseName(name)
		return ok && f.Date == date
	}
	l.cq.cancel(match)
	for k := range l.minIdx {
		if date == "" || k[len(k)-len(dateLayout):] == date {
			delete(l.minIdx, k)
		}
	}
	l.fsMu.Lock()
	defer l.fsMu.Unlock()
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return 0, 0, err
	}
	n, bytes := 0, int64(0)
	var firstErr error
	for _, f := range files {
		if !match(f.Name) {
			continue
		}
		if err := os.Remove(filepath.Join(l.o.Dir, f.Name)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !f.Tmp {
			n++
			bytes += f.Size
		}
		l.gz.forget(filepath.Join(l.o.Dir, f.Name))
	}
	syncDir(l.o.Dir)
	l.total = max(l.total-bytes, 0)
	if n > 0 {
		what := date
		if what == "" {
			what = "all"
		}
		l.o.Logger.Info("connection history: cleared", "date", what, "files", n, "bytes", bytes)
	}
	return n, bytes, firstErr
}

// syncDir fsyncs a directory (best effort).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
