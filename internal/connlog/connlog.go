// Package connlog keeps the 连接 page's 已结束 (closed connections) and
// 请求日志 (request log) rows as rolling day files (v0.32 长期保存):
//
//	<dir>/closed-YYYY-MM-DD[.N].jsonl[.gz]
//	<dir>/requests-YYYY-MM-DD[.N].jsonl[.gz]
//
// One JSON object per line. A day (in Options.Location) continues in a
// numbered part past Options.PartBytes; past days are gzip-compressed in the
// background (.tmp, fsync, rename). Files older than Limits.KeepDays, and the
// oldest files while all of them together are over Limits.MaxBytes, are
// deleted. Writing pauses while the filesystem is short of space.
//
// Add never blocks: rows go through a bounded channel to one writer
// goroutine; a full channel drops the row and counts it. Row contents are
// never logged.
package connlog

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// DiskStat is the space of the filesystem holding Options.Dir.
type DiskStat struct {
	Free  uint64 // available to this user
	Total uint64
}

var (
	// ErrDiskUnknown: the free space could not be read (writing goes on).
	ErrDiskUnknown = errors.New("connlog: free disk space unknown")
	ErrBadCursor   = errors.New("connlog: bad cursor")
	ErrBadDate     = errors.New("connlog: bad date")
	// ErrBusy: too many reads at once.
	ErrBusy = errors.New("connlog: busy")
	// ErrClosed: the log was closed.
	ErrClosed = errors.New("connlog: closed")
)

// Pause reasons (Status.Paused).
const (
	PauseDiskLow    = "disk_low"
	PauseWriteError = "write_error"
)

// Default tunables.
const (
	DefPartBytes   = 64 << 20
	DefMemberBytes = 1 << 20
	DefChanSize    = 4096
	DefMinFree     = 1 << 30
	DefMinFreePct  = 10
	DefResumeBytes = 1<<30 + 256<<20
	DefResumePct   = 12
	DefKeepDays    = 7
	DefMaxBytes    = 512 << 20
	// DefCompressFloor: while writing is paused for low disk, a past day is
	// still compressed when the copy leaves this much free (it frees most
	// of the file).
	DefCompressFloor = 256 << 20
	// DefClockSettle: a date more than a day past the one age retention
	// used before (a clock that jumped ahead) must hold this long before
	// files are deleted by age.
	DefClockSettle = 10 * time.Minute
)

// minPartBytes is the smallest part size a small 最多占用 makes (tests
// lower it).
var minPartBytes int64 = 1 << 20

// Options configures a Log. Zero tunables take the defaults.
type Options struct {
	Dir      string                             // created 0700
	Now      func() time.Time                   // default time.Now
	Location *time.Location                     // day boundaries; default time.Local
	DiskFree func(dir string) (DiskStat, error) // default statfs
	Logger   *slog.Logger                       // never given row contents
	// Prepare runs on the writer goroutine just before rows are encoded
	// (the api fills names in). It must not block forever.
	Prepare func(kind Kind, rows []*Row)
	// OnState is called on the writer goroutine when the pause state
	// changes. It must not block (a non-blocking channel send).
	OnState func()

	PartBytes      int64         // a day file continues in .1, .2 … past this
	MemberBytes    int64         // uncompressed bytes per gzip member
	ChanSize       int           // rows queued for the writer
	FlushEvery     time.Duration // buffered rows reach the file
	DiskEvery      time.Duration // free space check
	RetentionEvery time.Duration // age / size limits
	CompressRetry  time.Duration // after a skipped / failed compression
	WriteRetry     time.Duration // after a write error
	MinFreeBytes   uint64        // pause below
	MinFreePct     float64       // pause below
	ResumeBytes    uint64        // resume at or above (with ResumePct)
	ResumePct      float64
	CompressFloor  uint64        // see DefCompressFloor
	ClockSettle    time.Duration // see DefClockSettle; < 0: no wait
	ReadDeadline   time.Duration // per Read call
	ReadMaxBytes   int64         // uncompressed bytes per Read call
	ReadConcurrent int           // Reads at a time
}

func (o *Options) defaults() {
	def := func(p *time.Duration, d time.Duration) {
		if *p <= 0 {
			*p = d
		}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = time.Local
	}
	if o.DiskFree == nil {
		o.DiskFree = statDisk
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.PartBytes <= 0 {
		o.PartBytes = DefPartBytes
	}
	if o.MemberBytes <= 0 {
		o.MemberBytes = DefMemberBytes
	}
	if o.ChanSize <= 0 {
		o.ChanSize = DefChanSize
	}
	def(&o.FlushEvery, time.Second)
	def(&o.DiskEvery, 10*time.Second)
	def(&o.RetentionEvery, time.Minute)
	def(&o.CompressRetry, 10*time.Minute)
	def(&o.WriteRetry, time.Minute)
	def(&o.ReadDeadline, 3*time.Second)
	if o.MinFreeBytes == 0 {
		o.MinFreeBytes = DefMinFree
	}
	if o.MinFreePct == 0 {
		o.MinFreePct = DefMinFreePct
	}
	if o.ResumeBytes == 0 {
		o.ResumeBytes = max(DefResumeBytes, o.MinFreeBytes)
	}
	if o.ResumePct == 0 {
		o.ResumePct = max(DefResumePct, o.MinFreePct)
	}
	if o.CompressFloor == 0 {
		o.CompressFloor = DefCompressFloor
	}
	if o.ClockSettle == 0 {
		o.ClockSettle = DefClockSettle
	}
	if o.ReadMaxBytes <= 0 {
		o.ReadMaxBytes = 256 << 20
	}
	if o.ReadConcurrent <= 0 {
		o.ReadConcurrent = 2
	}
}

// Limits are the user's settings.
type Limits struct {
	Enabled  bool  // 长期保存
	KeepDays int   // today included
	MaxBytes int64 // over every file, compressed sizes count
}

func (x Limits) norm() Limits {
	if x.KeepDays < 1 {
		x.KeepDays = DefKeepDays
	}
	if x.MaxBytes <= 0 {
		x.MaxBytes = DefMaxBytes
	}
	return x
}

// Status is the writer's state; cheap to read.
type Status struct {
	Running     bool
	Limits      Limits
	Paused      string    // "" | PauseDiskLow | PauseWriteError
	PausedSince time.Time // zero when not paused
	Err         string    // write_error: short os error text (file names only)
	Dropped     uint64    // queue full, since Start
	NotSaved    uint64    // not written while paused, since Start
	Disk        DiskStat
	DiskKnown   bool
	Today       string // YYYY-MM-DD in Location
}

// Day is one date that has files.
type Day struct {
	Date          string
	ClosedBytes   int64
	RequestsBytes int64
	Files         int
	Compressed    bool // every file of the day is .gz
}

// Usage sums every file.
type Usage struct {
	Bytes  int64
	Days   int
	Files  int
	Oldest string
}

type item struct {
	k Kind
	r Row
}

type ctlKind int

const (
	ctlFlush ctlKind = iota
	ctlClear
	ctlClose
)

type ctlMsg struct {
	kind  ctlKind
	date  string
	reply chan ctlReply
}

type ctlReply struct {
	files int
	bytes int64
	err   error
}

// part is an open day file of one kind.
type part struct {
	kind Kind
	day  string
	idx  int
	name string
	f    *os.File
	bw   *bufio.Writer
	size int64 // bytes written, buffered included
}

// Log is the rolling log. Create it with New, then Start.
type Log struct {
	o Options

	ch      chan item
	ctl     chan ctlMsg
	limKick chan struct{}
	retKick chan struct{}

	addMu   sync.RWMutex // Add against Start / Close
	running bool
	closed  bool
	started bool // the writer and compressor were started

	// setupMu: Start's synchronous part against Clear without a writer
	// (both touch the writer-only fields).
	setupMu sync.Mutex

	enabled  atomic.Bool
	paused   atomic.Bool // Add refuses (disk low / write error)
	dropped  atomic.Uint64
	notSaved atomic.Uint64

	stMu        sync.Mutex
	limits      Limits
	pause       string
	pausedSince time.Time
	errText     string
	disk        DiskStat
	diskKnown   bool
	diskWarned  bool

	// fsMu serializes the compressor's renames / removes with the writer's
	// deletions.
	fsMu sync.Mutex

	// writer goroutine only
	open     [2]*part
	minIdx   map[string]int // kind+day → lowest part index to open next
	total    int64
	lastDisk time.Time
	lastRet  time.Time
	retryAt  time.Time
	batch    []item
	// maxDay: the newest day a part was opened for or the clock showed;
	// rows never go to an older day's file (a clock stepped back across
	// midnight would reopen a file being compressed).
	maxDay string
	// lastDay: the day the last rollover saw (a new day queues the past
	// days for compression even when no file was open).
	lastDay string
	// ageDay: the date age retention last counted from; jumpDay / jumpAt:
	// a date far past it, seen since jumpAt (monotonic).
	ageDay  string
	jumpDay string
	jumpAt  time.Time

	openMu    sync.Mutex
	openNames map[string]bool // names of the open parts (compressor checks)

	cq compressor

	readSem  chan struct{}
	readWait time.Duration
	readNow  func() time.Time
	gz       *gzCache

	startOnce sync.Once
	closeOnce sync.Once
	done      chan struct{} // writer and compressor exited
}

// New returns a Log; no goroutines, no I/O.
func New(o Options) *Log {
	o.defaults()
	l := &Log{
		o:         o,
		ch:        make(chan item, o.ChanSize),
		ctl:       make(chan ctlMsg, 8),
		limKick:   make(chan struct{}, 1),
		retKick:   make(chan struct{}, 1),
		minIdx:    map[string]int{},
		openNames: map[string]bool{},
		readSem:   make(chan struct{}, o.ReadConcurrent),
		readWait:  2 * time.Second,
		readNow:   time.Now,
		gz:        newGzCache(64),
		done:      make(chan struct{}),
	}
	l.limits = Limits{Enabled: true}.norm()
	l.enabled.Store(true)
	l.cq.init()
	return l
}

// Dir is the directory of the files.
func (l *Log) Dir() string { return l.o.Dir }

func (l *Log) today() string { return l.o.Now().In(l.o.Location).Format(dateLayout) }

func (l *Log) dateOf(t time.Time) string { return t.In(l.o.Location).Format(dateLayout) }

// addDays moves a YYYY-MM-DD date by n days.
func addDays(date string, n int) string {
	t, err := time.Parse(dateLayout, date)
	if err != nil {
		return date
	}
	return t.AddDate(0, 0, n).Format(dateLayout)
}

// Start recovers the directory (synchronously), then starts the writer and
// the compressor. A directory that cannot be made pauses writing
// (write_error, retried later); Start still succeeds then.
func (l *Log) Start(ctx context.Context) error {
	err := ErrClosed
	l.startOnce.Do(func() {
		l.setupMu.Lock()
		defer l.setupMu.Unlock()
		l.addMu.Lock()
		if l.closed {
			l.addMu.Unlock()
			return
		}
		l.addMu.Unlock()
		err = nil
		if e := os.MkdirAll(l.o.Dir, 0o700); e != nil {
			l.o.Logger.Warn("connection history: directory", "err", e)
			l.setPause(PauseWriteError, shortErr(e))
			l.retryAt = l.o.Now().Add(l.o.WriteRetry)
		} else if e := l.recover(ctx); e != nil {
			l.o.Logger.Warn("connection history: recovery", "err", e)
		}
		l.ageDay = l.newestDay()
		l.diskCheck()
		l.lastDisk = time.Now()
		l.retention()
		l.lastRet = time.Now()
		l.queuePast()
		l.lastDay = l.today()
		l.addMu.Lock()
		if l.closed {
			// Close ran meanwhile (it waits for this Do and closes done)
			l.addMu.Unlock()
			err = ErrClosed
			return
		}
		l.running, l.started = true, true
		l.addMu.Unlock()
		compDone := make(chan struct{})
		go func() { defer close(compDone); l.runCompressor() }()
		go func() {
			l.runWriter()
			l.cq.stop()
			<-compDone
			close(l.done)
		}()
	})
	return err
}

// Close stops accepting rows, writes what is queued, flushes, fsyncs and
// closes the files and stops compression (its .tmp removed). Idempotent; on
// ctx's end it returns ctx.Err() without waiting longer.
func (l *Log) Close(ctx context.Context) error {
	l.closeOnce.Do(func() {
		l.addMu.Lock()
		was := l.running
		l.closed = true
		l.addMu.Unlock()
		if !was {
			l.startOnce.Do(func() {}) // a later Start does nothing
			close(l.done)
			return
		}
		go func() { l.ctl <- ctlMsg{kind: ctlClose} }()
	})
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Add queues one row; it never blocks. false: not queued (off, paused,
// queue full, not started or closed).
func (l *Log) Add(k Kind, r Row) bool {
	if k > Requests {
		return false
	}
	l.addMu.RLock()
	defer l.addMu.RUnlock()
	if !l.running || l.closed || !l.enabled.Load() {
		return false
	}
	if l.paused.Load() {
		l.notSaved.Add(1)
		return false
	}
	r.V = RowVersion
	select {
	case l.ch <- item{k: k, r: r}:
		return true
	default:
		l.dropped.Add(1)
		return false
	}
}

// SetLimits changes the settings; the writer applies them at once
// (retention runs; turning off closes the open files).
func (l *Log) SetLimits(x Limits) {
	x = x.norm()
	l.stMu.Lock()
	l.limits = x
	l.stMu.Unlock()
	l.enabled.Store(x.Enabled)
	select {
	case l.limKick <- struct{}{}:
	default:
	}
}

func (l *Log) getLimits() Limits {
	l.stMu.Lock()
	defer l.stMu.Unlock()
	return l.limits
}

func (l *Log) isRunning() bool {
	l.addMu.RLock()
	defer l.addMu.RUnlock()
	return l.running && !l.closed
}

// call sends a control message to the writer and waits for its reply.
func (l *Log) call(ctx context.Context, m ctlMsg) (ctlReply, bool) {
	m.reply = make(chan ctlReply, 1)
	select {
	case l.ctl <- m:
	case <-l.done:
		return ctlReply{}, false
	case <-ctx.Done():
		return ctlReply{err: ctx.Err()}, true
	}
	select {
	case r := <-m.reply:
		return r, true
	case <-l.done:
		return ctlReply{}, false
	case <-ctx.Done():
		return ctlReply{err: ctx.Err()}, true
	}
}

// Flush waits until the rows queued before the call are written and
// flushed; it also runs the day rollover, the disk check and retention.
func (l *Log) Flush(ctx context.Context) error {
	if !l.isRunning() {
		return nil
	}
	r, _ := l.call(ctx, ctlMsg{kind: ctlFlush})
	return r.err
}

// Clear deletes the files of date ("" = every file, today's open ones
// included; rows still queued are discarded). It works without Start too;
// after Close it waits until the writer has stopped.
func (l *Log) Clear(ctx context.Context, date string) (files int, bytes int64, err error) {
	if date != "" && !validDate(date) {
		return 0, 0, ErrBadDate
	}
	for {
		if l.isRunning() {
			if r, ok := l.call(ctx, ctlMsg{kind: ctlClear, date: date}); ok {
				return r.files, r.bytes, r.err
			}
		}
		if l.wasStarted() {
			// closed: the writer may still be draining
			select {
			case <-l.done:
			case <-ctx.Done():
				return 0, 0, ctx.Err()
			}
		}
		l.setupMu.Lock()
		if l.isRunning() || l.wasStarted() && !isDone(l.done) {
			l.setupMu.Unlock() // Start finished meanwhile
			continue
		}
		// nothing writes or compresses
		n, b, err := l.removeDay(date)
		l.setupMu.Unlock()
		return n, b, err
	}
}

func (l *Log) wasStarted() bool {
	l.addMu.RLock()
	defer l.addMu.RUnlock()
	return l.started
}

func isDone(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// Status returns the current state.
func (l *Log) Status() Status {
	l.stMu.Lock()
	s := Status{Limits: l.limits, Paused: l.pause, PausedSince: l.pausedSince, Err: l.errText,
		Disk: l.disk, DiskKnown: l.diskKnown}
	l.stMu.Unlock()
	s.Running = l.isRunning()
	s.Dropped, s.NotSaved = l.dropped.Load(), l.notSaved.Load()
	s.Today = l.today()
	return s
}

// DiskNow reads the free space now (for the page; does not change the
// pause state).
func (l *Log) DiskNow() (DiskStat, bool) {
	st, err := l.o.DiskFree(l.o.Dir)
	if err != nil {
		l.stMu.Lock()
		defer l.stMu.Unlock()
		return l.disk, l.diskKnown
	}
	return st, true
}

// Days lists the dates that have files (newest first) and the totals.
func (l *Log) Days() ([]Day, Usage, error) {
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return nil, Usage{}, err
	}
	by := map[string]*Day{}
	var u Usage
	gz := gzParts(files)
	for _, f := range files {
		if f.Tmp || !f.GZ && gz[f.Name] {
			continue // a plain part next to its finished .gz counts once
		}
		d := by[f.Date]
		if d == nil {
			d = &Day{Date: f.Date, Compressed: true}
			by[f.Date] = d
		}
		if f.Kind == Closed {
			d.ClosedBytes += f.Size
		} else {
			d.RequestsBytes += f.Size
		}
		d.Files++
		d.Compressed = d.Compressed && f.GZ
		u.Bytes += f.Size
		u.Files++
	}
	days := make([]Day, 0, len(by))
	for _, d := range by {
		days = append(days, *d)
	}
	slices.SortFunc(days, func(a, b Day) int {
		switch {
		case a.Date > b.Date:
			return -1
		case a.Date < b.Date:
			return 1
		}
		return 0
	})
	u.Days = len(days)
	if len(days) > 0 {
		u.Oldest = days[len(days)-1].Date
	}
	return days, u, nil
}

// ---------------------------------------------------------------------------
// pause state
// ---------------------------------------------------------------------------

func (l *Log) pauseReason() string {
	l.stMu.Lock()
	defer l.stMu.Unlock()
	return l.pause
}

// setPause changes the pause state ("" = writing). The same reason again
// keeps PausedSince. OnState runs on a change.
func (l *Log) setPause(reason, errText string) {
	l.stMu.Lock()
	changed := l.pause != reason
	if changed {
		l.pause = reason
		l.pausedSince = time.Time{}
		if reason != "" {
			l.pausedSince = l.o.Now()
		}
	}
	l.errText = errText
	l.stMu.Unlock()
	l.paused.Store(reason != "")
	if changed && l.o.OnState != nil {
		l.o.OnState()
	}
}

// shortErr is an os error without directories (file names only).
func shortErr(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return filepath.Base(pe.Path) + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return filepath.Base(le.New) + ": " + le.Err.Error()
	}
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// diskCheck reads the free space and pauses / resumes.
func (l *Log) diskCheck() {
	st, err := l.o.DiskFree(l.o.Dir)
	l.stMu.Lock()
	if err != nil {
		l.diskKnown = false
		warn := !l.diskWarned
		l.diskWarned = true
		l.stMu.Unlock()
		if warn {
			l.o.Logger.Warn("connection history: free disk space unknown; writing goes on", "err", err)
		}
		return
	}
	l.disk, l.diskKnown = st, true
	cur := l.pause
	l.stMu.Unlock()
	pct := 100.0
	if st.Total > 0 {
		pct = float64(st.Free) / float64(st.Total) * 100
	}
	low := st.Free < l.o.MinFreeBytes || pct < l.o.MinFreePct
	ok := st.Free >= l.o.ResumeBytes && pct >= l.o.ResumePct
	switch {
	case cur != PauseDiskLow && low:
		l.closeAll(true)
		l.setPause(PauseDiskLow, "")
		l.o.Logger.Warn("connection history: disk low, writing paused", "free", st.Free, "total", st.Total)
	case cur == PauseDiskLow && ok:
		l.setPause("", "")
		l.o.Logger.Info("connection history: disk space back, writing again", "free", st.Free, "total", st.Total)
		l.cq.retryDeferred()
	}
}

// writeErr pauses after a failed write: the open files are closed, rows are
// not saved until WriteRetry has passed.
func (l *Log) writeErr(err error) {
	for k, p := range l.open {
		if p != nil {
			_ = p.bw.Flush()
			_ = p.f.Close()
			l.setOpen(p.name, false)
			l.open[k] = nil
		}
	}
	first := l.pauseReason() != PauseWriteError
	l.setPause(PauseWriteError, shortErr(err))
	l.retryAt = l.o.Now().Add(l.o.WriteRetry)
	if first {
		l.o.Logger.Warn("connection history: write failed, writing paused", "err", shortErr(err))
	}
}

// probeName is the scratch file retryWrite writes (not one of ours: never
// listed; removed at Start when a crash left it).
const probeName = ".write-check.tmp"

// retryWrite tries again WriteRetry after a write error: a small file is
// written, fsynced and removed. When that works, writing resumes (also on
// a quiet network); else the pause goes on (PausedSince kept) and the next
// try is WriteRetry later.
func (l *Log) retryWrite() {
	if l.pauseReason() != PauseWriteError || l.o.Now().Before(l.retryAt) {
		return
	}
	if err := l.probe(); err != nil {
		l.writeErr(err)
		return
	}
	l.setPause("", "")
	l.o.Logger.Info("connection history: writing again")
}

func (l *Log) probe() error {
	if err := os.MkdirAll(l.o.Dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(l.o.Dir, probeName)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(make([]byte, 4096))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	_ = os.Remove(p)
	return err
}

func (l *Log) setOpen(name string, on bool) {
	l.openMu.Lock()
	defer l.openMu.Unlock()
	if on {
		l.openNames[name] = true
	} else {
		delete(l.openNames, name)
	}
}

func (l *Log) isOpen(name string) bool {
	l.openMu.Lock()
	defer l.openMu.Unlock()
	return l.openNames[name]
}
