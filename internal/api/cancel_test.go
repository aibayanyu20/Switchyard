package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"switchyard/internal/model"
)

// A check whose request context ends mid-probe must not overwrite the
// device's last real result with a "context canceled" failure.
func TestRunCheckCanceledNotPersisted(t *testing.T) {
	e := newAuthedEnv(t)
	d := e.mkDevice(map[string]any{"name": "vm"})
	bg := context.Background()
	good := &model.DeviceCheck{OK: true, ExitIP: "203.0.113.7", Outbound: model.OutboundDirect, CheckedAt: time.Now().UTC()}
	if err := e.st.SetDeviceCheck(bg, d.ID, good); err != nil {
		t.Fatal(err)
	}

	// A "proxy" that accepts and never answers, so only cancellation ends the probe.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	st, err := e.st.GetSettings(bg)
	if err != nil {
		t.Fatal(err)
	}
	st.ProxyListen = "127.0.0.1"
	st.ProxyPort = l.Addr().(*net.TCPAddr).Port
	st.ExitCheckURL = "http://203.0.113.9/cdn-cgi/trace"

	d, err = e.st.GetDevice(bg, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(150*time.Millisecond, cancel)
	start := time.Now()
	_, ce := e.srv.runCheck(ctx, d, st)
	if ce != errCheckCanceled {
		t.Fatalf("runCheck after cancel: %v", ce)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("probe ignored cancellation")
	}
	got, err := e.st.GetDevice(bg, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastCheck == nil || !got.LastCheck.OK || got.LastCheck.ExitIP != good.ExitIP {
		t.Fatalf("cancelled check overwrote lastCheck: %+v", got.LastCheck)
	}

	// Batch loop with an already-cancelled request: remaining ids are reported
	// as cancelled, not as store/internal errors, and nothing is persisted.
	cctx, ccancel := context.WithCancel(bg)
	ccancel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(cctx, "POST", "/api/devices/batch", nil)
	e.srv.devicesBatchCheck(rec, req, []int64{d.ID, 4242})
	var b batchJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	fm := b.failMap()
	if rec.Code != 200 || len(b.Done) != 0 || fm[d.ID] != msgCheckCanceled || fm[4242] != msgCheckCanceled {
		t.Fatalf("cancelled batch %d: %s", rec.Code, rec.Body.String())
	}
}
