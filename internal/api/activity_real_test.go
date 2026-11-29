package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// TestRealSingBoxActivity holds a connection open through the real mixed
// inbound and checks that the poller attributes it to the device.
func TestRealSingBoxActivity(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	lan := nonLoopbackIPv4(t)
	l, err := net.Listen("tcp", net.JoinHostPort(lan, "0"))
	if err != nil {
		t.Skip("cannot listen on ", lan, ": ", err)
	}
	release := make(chan struct{})
	slow := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("hello"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})}}
	slow.Start()
	defer slow.Close()
	defer close(release)

	clash := "127.0.0.1:" + strconv.Itoa(freePort(t))
	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	var sr struct {
		Settings map[string]any `json:"settings"`
		Apply    ApplyResult    `json:"apply"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["proxyListen"] = "127.0.0.1"
	sr.Settings["proxyPort"] = freePort(t)
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200).json(t, &sr)
	if sr.Apply.Status != "applied" {
		t.Fatalf("settings apply %+v", sr.Apply)
	}
	d := e.mkDevice(map[string]any{"name": "act", "username": "act-01", "defaultOutbound": "direct"})
	e.mkDevice(map[string]any{"name": "idle", "username": "idle-01", "defaultOutbound": "direct"})
	st, _ := e.st.GetSettings(context.Background())

	tr := &http.Transport{Proxy: http.ProxyURL(deviceProxyURL(st, d))}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", slow.URL, nil)
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, 5)
	if _, err := res.Body.Read(buf); err != nil && string(buf) != "hello" {
		t.Fatal(err)
	}

	e.srv.pollActivity(context.Background())
	var a activityJSON
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
	if !a.Available {
		t.Fatalf("activity unavailable: %+v", a)
	}
	got, ok := a.Devices["act-01"]
	if !ok || !got.Online || got.Connections < 1 || got.Download == 0 || got.LastSeen == nil {
		t.Fatalf("act-01 %+v (all %+v)", got, a.Devices)
	}
	if _, ok := a.Devices["idle-01"]; ok {
		t.Fatal("idle device reported")
	}
}
