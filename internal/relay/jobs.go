package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Step / job states.
type (
	StepStatus string
	JobStatus  string
	JobKind    string
)

const (
	StepPending StepStatus = "pending"
	StepRunning StepStatus = "running"
	StepDone    StepStatus = "done"
	StepWarn    StepStatus = "warn"
	StepFailed  StepStatus = "failed"
	StepSkipped StepStatus = "skipped"

	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
	JobCanceled  JobStatus = "canceled"

	KindDeploy    JobKind = "deploy"
	KindUninstall JobKind = "uninstall"
	KindSuggest   JobKind = "suggest"
)

const (
	maxStepLog    = 4 << 10
	jobKeepFor    = time.Hour
	maxJobsKept   = 100
	jobIDHexBytes = 8
)

// ErrBusy is returned by JobStore.Start when the relay has a running job.
var ErrBusy = errors.New("relay has a running job")

// Progress is byte (or item) progress of a step.
type Progress struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// Step is one line of a job.
type Step struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Status     StepStatus `json:"status"`
	Message    string     `json:"message"`
	Log        string     `json:"log"`      // redacted, last 4 KiB
	Progress   *Progress  `json:"progress"` // binary / test steps only
	StartedAt  *time.Time `json:"startedAt"`
	EndedAt    *time.Time `json:"endedAt"`
	DurationMs int64      `json:"durationMs"`
}

// Job is a long relay operation (deploy, uninstall, suggest).
type Job struct {
	ID          string          `json:"id"`
	RelayID     int64           `json:"relayId"`
	Kind        JobKind         `json:"kind"`
	Status      JobStatus       `json:"status"`
	Current     string          `json:"current"`
	Code        string          `json:"code"`
	Error       string          `json:"error"`
	Hint        string          `json:"hint"`
	Steps       []Step          `json:"steps"`
	StartedAt   time.Time       `json:"startedAt"`
	FinishedAt  *time.Time      `json:"finishedAt"`
	Result      json.RawMessage `json:"result"`
	ApplyResult any             `json:"applyResult"`
}

// JobSnapshot is a deep copy of a Job, safe to marshal.
type JobSnapshot = Job

type jobEntry struct {
	job     Job
	cancel  context.CancelFunc
	secrets []string
}

// JobStore keeps jobs in memory: one running job per relay; finished jobs
// are kept for an hour, at most 100 (oldest evicted first).
type JobStore struct {
	mu    sync.Mutex
	jobs  map[string]*jobEntry
	order []string // insertion order
	now   func() time.Time
	wg    sync.WaitGroup
	// OnDone (optional, set before the first Start) runs in the goroutine of
	// a job after it ended, when its relay is free for the next one.
	OnDone func(Job)
}

// NewJobStore returns an empty store.
func NewJobStore() *JobStore {
	return &JobStore{jobs: map[string]*jobEntry{}, now: time.Now}
}

// Run is the handle a job function uses to report progress.
type Run struct {
	js *JobStore
	id string
}

func newJobID() string {
	b := make([]byte, jobIDHexBytes)
	_, _ = rand.Read(b)
	return "j" + hex.EncodeToString(b)
}

// Start registers a job with the given steps (status forced to pending) and
// runs fn in a goroutine with a cancellable context. secrets are redacted
// from every string the job reports. It returns ErrBusy when relayID already
// has a running job.
func (s *JobStore) Start(relayID int64, kind JobKind, steps []Step, secrets []string,
	fn func(ctx context.Context, r *Run) error) (*Job, error) {
	s.mu.Lock()
	s.evictLocked()
	for _, e := range s.jobs {
		if e.job.RelayID == relayID && e.job.Status == JobRunning {
			s.mu.Unlock()
			return nil, ErrBusy
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	id := newJobID()
	st := make([]Step, len(steps))
	for i, x := range steps {
		st[i] = Step{ID: x.ID, Title: x.Title, Status: StepPending}
	}
	e := &jobEntry{job: Job{ID: id, RelayID: relayID, Kind: kind, Status: JobRunning, Steps: st,
		StartedAt: s.now().UTC()}, cancel: cancel, secrets: secrets}
	s.jobs[id] = e
	s.order = append(s.order, id)
	snap := snapshot(e.job)
	s.mu.Unlock()

	r := &Run{js: s, id: id}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = newErr(CodeInternal, "内部错误：%v", p)
				}
			}()
			err = fn(ctx, r)
		}()
		done := r.finish(ctx, err)
		if s.OnDone != nil {
			s.OnDone(done)
		}
	}()
	return &snap, nil
}

// Wait blocks until every started job function has returned (tests).
func (s *JobStore) Wait() { s.wg.Wait() }

// Get returns a snapshot of a job.
func (s *JobStore) Get(id string) (JobSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictLocked()
	e, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return snapshot(e.job), true
}

// Active returns the id of relayID's running job, or "".
func (s *JobStore) Active(relayID int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		if e := s.jobs[id]; e != nil && e.job.RelayID == relayID && e.job.Status == JobRunning {
			return id
		}
	}
	return ""
}

// Cancel requests cancellation; false when the job is unknown or finished.
func (s *JobStore) Cancel(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.jobs[id]
	if !ok || e.job.Status != JobRunning {
		return false
	}
	e.cancel()
	return true
}

func (s *JobStore) evictLocked() {
	now := s.now()
	keep := s.order[:0]
	for _, id := range s.order {
		e := s.jobs[id]
		if e == nil {
			continue
		}
		if e.job.FinishedAt != nil && now.Sub(*e.job.FinishedAt) > jobKeepFor {
			delete(s.jobs, id)
			continue
		}
		keep = append(keep, id)
	}
	s.order = keep
	for len(s.order) > maxJobsKept {
		// Oldest finished job first; running jobs are never evicted.
		evicted := false
		for i, id := range s.order {
			if s.jobs[id].job.Status != JobRunning {
				delete(s.jobs, id)
				s.order = append(s.order[:i:i], s.order[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
}

func snapshot(j Job) Job {
	c := j
	c.Steps = make([]Step, len(j.Steps))
	for i, st := range j.Steps {
		c.Steps[i] = st
		if st.Progress != nil {
			p := *st.Progress
			c.Steps[i].Progress = &p
		}
	}
	if j.Result != nil {
		c.Result = append(json.RawMessage(nil), j.Result...)
	}
	return c
}

// update applies fn to the job under the lock.
func (r *Run) update(fn func(e *jobEntry)) {
	r.js.mu.Lock()
	defer r.js.mu.Unlock()
	if e := r.js.jobs[r.id]; e != nil {
		fn(e)
	}
}

func (e *jobEntry) step(id string) *Step {
	for i := range e.job.Steps {
		if e.job.Steps[i].ID == id {
			return &e.job.Steps[i]
		}
	}
	return nil
}

func (e *jobEntry) red(s string) string { return redact(s, e.secrets...) }

// ID returns the job id.
func (r *Run) ID() string { return r.id }

// Redact removes every secret registered with the job so far (start
// secrets and AddSecrets) from s — for messages persisted outside the job
// log.
func (r *Run) Redact(s string) string {
	r.update(func(e *jobEntry) { s = e.red(s) })
	return s
}

// AddSecrets adds values to redact from now on.
func (r *Run) AddSecrets(secrets ...string) {
	r.update(func(e *jobEntry) {
		for _, s := range secrets {
			if s != "" {
				e.secrets = append(e.secrets, s)
			}
		}
	})
}

// Begin marks a step running.
func (r *Run) Begin(stepID, msg string) {
	r.update(func(e *jobEntry) {
		st := e.step(stepID)
		if st == nil {
			return
		}
		t := r.js.now().UTC()
		st.Status, st.Message, st.StartedAt, st.EndedAt = StepRunning, e.red(msg), &t, nil
		e.job.Current = stepID
	})
}

// End finishes a step with status (done / warn / skipped / failed).
func (r *Run) End(stepID string, status StepStatus, msg string) {
	r.update(func(e *jobEntry) {
		st := e.step(stepID)
		if st == nil {
			return
		}
		t := r.js.now().UTC()
		if st.StartedAt == nil {
			st.StartedAt = &t
		}
		st.Status, st.EndedAt = status, &t
		st.Message = e.red(msg)
		st.DurationMs = t.Sub(*st.StartedAt).Milliseconds()
	})
}

// Message updates a step's message.
func (r *Run) Message(stepID, msg string) {
	r.update(func(e *jobEntry) {
		if st := e.step(stepID); st != nil {
			st.Message = e.red(msg)
		}
	})
}

// Log sets a step's log (redacted, last 4 KiB).
func (r *Run) Log(stepID, log string) {
	r.update(func(e *jobEntry) {
		if st := e.step(stepID); st != nil {
			st.Log = tail(e.red(log), maxStepLog)
		}
	})
}

// Progress sets a step's progress.
func (r *Run) Progress(stepID string, done, total int64) {
	r.update(func(e *jobEntry) {
		if st := e.step(stepID); st != nil {
			st.Progress = &Progress{Done: done, Total: total}
		}
	})
}

// SetResult stores the job's result (marshalled to JSON).
func (r *Run) SetResult(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	r.update(func(e *jobEntry) { e.job.Result = json.RawMessage(e.red(string(b))) })
}

// SetApplyResult stores the ApplyResult of the job's apply.
func (r *Run) SetApplyResult(v any) { r.update(func(e *jobEntry) { e.job.ApplyResult = v }) }

// StepStatusOf returns the current status of a step ("" if unknown).
func (r *Run) StepStatusOf(stepID string) StepStatus {
	var s StepStatus
	r.update(func(e *jobEntry) {
		if st := e.step(stepID); st != nil {
			s = st.Status
		}
	})
	return s
}

// finish ends the job and returns its final state.
func (r *Run) finish(ctx context.Context, err error) (done Job) {
	r.update(func(e *jobEntry) {
		defer func() { done = snapshot(e.job) }()
		t := r.js.now().UTC()
		e.job.FinishedAt = &t
		if err == nil {
			e.job.Status = JobSucceeded
			e.job.Current = ""
			return
		}
		var re *Error
		if !errors.As(err, &re) {
			re = newErr(CodeInternal, "内部错误：%s", err.Error())
		}
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			re = &Error{Code: CodeCanceled, Msg: "已取消"}
		}
		if re.Code == CodeCanceled {
			e.job.Status = JobCanceled
		} else {
			e.job.Status = JobFailed
		}
		e.job.Code, e.job.Error, e.job.Hint = re.Code, e.red(re.Msg), e.red(re.Hint)
		// The step that was running fails with the error.
		for i := range e.job.Steps {
			st := &e.job.Steps[i]
			if st.Status != StepRunning {
				continue
			}
			st.Status, st.EndedAt = StepFailed, &t
			if st.StartedAt != nil {
				st.DurationMs = t.Sub(*st.StartedAt).Milliseconds()
			}
			st.Message = e.red(re.Msg)
			if re.Log != "" {
				st.Log = tail(e.red(re.Log), maxStepLog)
			}
		}
	})
	return done
}
