package api

// Device activity (docs/API.md "Device activity (online status)").
//
// sing-box 1.14.6's Clash API does NOT put the inbound user in a
// connection's "metadata" (verified against a real instance: metadata only
// has network/type/sourceIP/sourcePort/destinationIP/destinationPort/host/
// dnsMode/processPath). It does report the route rule that matched, e.g.
//
//	"rule": "auth_user=dev-01 => route(direct)"
//	"rule": "network=tcp auth_user=dev-01 domain_suffix=example.com port=443 => route(node-3)"
//
// Every device route rule the compiler emits carries exactly one auth_user
// (per-device rules and the per-device fallback), so the user is read from
// that rule string. If live connections exist but none can be attributed
// (a future sing-box changed the format), activity reports available:false.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"
)

const (
	activityInterval    = 10 * time.Second
	activityOnlineGrace = 5 * time.Minute
	activityPollTimeout = 5 * time.Second
	maxConnectionsBody  = 32 << 20
)

// reAuthUser extracts the single auth_user of a Clash API rule string.
// A multi-user rule is printed as "auth_user=[a b]" and is not attributed.
var reAuthUser = regexp.MustCompile(`(?:^|\s)auth_user=([a-z0-9][a-z0-9_-]{0,63})(?:\s|$)`)

type clashConnections struct {
	Connections []clashConnection `json:"connections"`
}

type clashConnection struct {
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Rule     string `json:"rule"`
}

// userFromRule returns the device username a connection belongs to.
func userFromRule(rule string) (string, bool) {
	m := reAuthUser.FindStringSubmatch(rule)
	if m == nil {
		return "", false
	}
	return m[1], true
}

type liveStats struct {
	conns            int
	upload, download int64
}

// activityTracker is the in-memory state behind GET /api/devices/activity.
type activityTracker struct {
	mu        sync.Mutex
	polled    bool                 // at least one poll has run
	available bool                 // last poll succeeded and connections were attributable
	live      map[string]liveStats // username -> currently open connections (last poll)
	lastSeen  map[string]time.Time // username -> last poll that saw a connection
}

func newActivityTracker() *activityTracker {
	return &activityTracker{live: map[string]liveStats{}, lastSeen: map[string]time.Time{}}
}

// record stores one successful poll taken at now.
func (a *activityTracker) record(now time.Time, conns []clashConnection) {
	live := map[string]liveStats{}
	unattributed := 0
	for _, c := range conns {
		u, ok := userFromRule(c.Rule)
		if !ok {
			unattributed++
			continue
		}
		l := live[u]
		l.conns++
		l.upload += max(c.Upload, 0)
		l.download += max(c.Download, 0)
		live[u] = l
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polled = true
	a.available = !(unattributed > 0 && len(live) == 0)
	a.live = live
	for u := range live {
		a.lastSeen[u] = now
	}
}

// fail records a poll that could not read the connection list.
func (a *activityTracker) fail() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polled = true
	a.available = false
	a.live = map[string]liveStats{}
}

type deviceActivity struct {
	Online      bool       `json:"online"`
	Connections int        `json:"connections"`
	Upload      int64      `json:"upload"`
	Download    int64      `json:"download"`
	LastSeen    *time.Time `json:"lastSeen"`
}

// snapshot returns (available, per-username activity). When known is
// non-nil, only those usernames are reported.
func (a *activityTracker) snapshot(now time.Time, known map[string]bool) (bool, map[string]deviceActivity) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]deviceActivity{}
	if !a.polled || !a.available {
		return false, out
	}
	for u, seen := range a.lastSeen {
		if known != nil && !known[u] {
			continue
		}
		l := a.live[u]
		t := seen.UTC()
		out[u] = deviceActivity{
			Online:      l.conns > 0 || now.Sub(seen) <= activityOnlineGrace,
			Connections: l.conns,
			Upload:      l.upload,
			Download:    l.download,
			LastSeen:    &t,
		}
	}
	return true, out
}

// fetchConnections reads GET /connections from the sing-box Clash API.
func (s *Server) fetchConnections(ctx context.Context) ([]clashConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, activityPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.clash+"/connections", nil)
	if err != nil {
		return nil, err
	}
	if s.secret != "" {
		req.Header.Set("Authorization", "Bearer "+s.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return nil, fmt.Errorf("clash api /connections: HTTP %d", res.StatusCode)
	}
	var body clashConnections
	if err := json.NewDecoder(io.LimitReader(res.Body, maxConnectionsBody)).Decode(&body); err != nil {
		return nil, fmt.Errorf("clash api /connections: %w", err)
	}
	return body.Connections, nil
}

// pollActivity runs one poll and updates the tracker.
func (s *Server) pollActivity(ctx context.Context) {
	// No sing-box running simply fails the request (connection refused).
	if s.clash == "" {
		s.act.fail()
		return
	}
	conns, err := s.fetchConnections(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Debug("activity poll", "err", err)
		}
		s.act.fail()
		return
	}
	s.act.record(s.now(), conns)
}

// RunActivityPoller polls the sing-box Clash API every 10 s (once
// immediately) until ctx is cancelled. It is not started by New: call it
// in its own goroutine.
func (s *Server) RunActivityPoller(ctx context.Context) {
	t := time.NewTicker(s.activityEvery)
	defer t.Stop()
	for {
		s.pollActivity(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	devs, err := s.st.ListDevices(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	known := make(map[string]bool, len(devs))
	for _, d := range devs {
		known[d.Username] = true
	}
	avail, m := s.act.snapshot(s.now(), known)
	writeJSON(w, http.StatusOK, map[string]any{"available": avail, "devices": m})
}
