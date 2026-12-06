package connlog

import (
	"time"
)

// RowVersion is written as "v" on every line. Readers skip lines whose v is
// 0 (not ours) and decode higher versions best-effort.
const RowVersion = 1

// MaxLine is the longest encoded line that is written; a longer one is
// dropped (counted as Dropped). The api caps every string well below it.
const MaxLine = 16 << 10

// Kind says which list a row belongs to; it is the file name prefix.
type Kind uint8

const (
	Closed   Kind = iota // 已结束: "closed-<date>…"
	Requests             // 请求日志: "requests-<date>…"
)

var kindNames = [...]string{"closed", "requests"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

func kindOf(s string) (Kind, bool) {
	for i, n := range kindNames {
		if n == s {
			return Kind(i), true
		}
	}
	return 0, false
}

// Route is where a row's traffic left, with the names it had when the row
// was written (a node / server renamed or deleted later keeps them).
type Route struct {
	Kind    string   `json:"kind"`              // node | relay | direct | block | other
	Ref     string   `json:"ref"`               // node:<id> | relay:<id> | direct | block | other
	Name    string   `json:"name,omitempty"`    // name at write time
	ViaID   int64    `json:"via,omitempty"`     // the server a node is dialled through
	ViaName string   `json:"viaName,omitempty"` // its name at write time
	Tag     string   `json:"tag,omitempty"`     // sing-box outbound tag
	Chains  []string `json:"chains,omitempty"`  // closed only
}

// Row is one line of a log file: a request (At set) or a closed
// connection (End set). Field caps are applied by the caller.
type Row struct {
	V int `json:"v"`
	// requests
	At     time.Time `json:"at,omitzero"`
	Result string    `json:"res,omitempty"` // proxy | direct | block | failed
	Err    string    `json:"err,omitempty"`
	// closed
	ID    string    `json:"id,omitempty"`
	Start time.Time `json:"start,omitzero"`
	End   time.Time `json:"end,omitzero"`
	Path  string    `json:"path,omitempty"` // proxy | gateway | other
	Up    int64     `json:"up,omitempty"`
	Down  int64     `json:"down,omitempty"`
	// both
	DevID   int64  `json:"dev,omitempty"`
	DevName string `json:"devName,omitempty"`
	Src     string `json:"src,omitempty"`
	Net     string `json:"net,omitempty"`
	Host    string `json:"host,omitempty"`
	IP      string `json:"ip,omitempty"`
	Port    int    `json:"port,omitempty"`
	Rule    string `json:"rule,omitempty"`
	Label   string `json:"label,omitempty"`
	Route   Route  `json:"route"`
}

// Time is when the row happened: a request's time, a connection's end.
func (r *Row) Time() time.Time {
	if !r.At.IsZero() {
		return r.At
	}
	return r.End
}

// normTimes stores times as UTC with millisecond precision.
func (r *Row) normTimes() {
	n := func(t time.Time) time.Time {
		if t.IsZero() {
			return t
		}
		return t.UTC().Truncate(time.Millisecond)
	}
	r.At, r.Start, r.End = n(r.At), n(r.Start), n(r.End)
}
