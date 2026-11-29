package api

import (
	"net"
	"os/exec"
	"strconv"
	"testing"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestRealSingBoxApply drives the API against the installed sing-box binary.
func TestRealSingBoxApply(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	clash := "127.0.0.1:" + strconv.Itoa(freePort(t))
	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)

	// proxy on a free loopback port so the test does not collide with 1080
	var sr struct {
		Settings map[string]any `json:"settings"`
		Apply    ApplyResult    `json:"apply"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	s := sr.Settings
	s["proxyListen"] = "127.0.0.1"
	s["proxyPort"] = freePort(t)
	e.mustStatus(e.do("PUT", "/api/settings", s), 200).json(t, &sr)
	if sr.Apply.Status != "applied" {
		t.Fatalf("settings apply %+v", sr.Apply)
	}

	var nr struct {
		Node struct {
			ID int64 `json:"id"`
		} `json:"node"`
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{
		"name": "local-socks", "outbound": map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1},
	}), 200).json(t, &nr)
	if nr.Apply.Status != "applied" || !nr.Apply.OK {
		t.Fatalf("node apply %+v", nr.Apply)
	}

	var dr struct {
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{
		"name": "vm-real", "defaultOutbound": "direct",
		"rules": []map[string]any{
			{"match": map[string]any{"domainSuffix": []string{"example.org"}}, "outbound": "node:" + itoa(nr.Node.ID)},
			{"match": map[string]any{"ipCidr": []string{"10.0.0.0/8"}, "port": []int{22}}, "outbound": "block"},
		},
	}), 200).json(t, &dr)
	if dr.Apply.Status != "applied" || !dr.Apply.OK || dr.Apply.VersionID == 0 {
		t.Fatalf("device apply %+v", dr.Apply)
	}

	var status struct {
		Singbox struct {
			Running bool `json:"running"`
		} `json:"singbox"`
	}
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &status)
	if !status.Singbox.Running {
		t.Fatal("sing-box not running after apply")
	}

	// latency endpoint works against the Clash API (the node points at a
	// closed port, so the result is a failure, but it must be recorded).
	var lr struct {
		Results []latencyResult `json:"results"`
	}
	e.mustStatus(e.do("POST", "/api/nodes/latency", map[string]any{"ids": []int64{nr.Node.ID}}), 200).json(t, &lr)
	if len(lr.Results) != 1 || lr.Results[0].ID != nr.Node.ID {
		t.Fatalf("latency %+v", lr)
	}
	if lr.Results[0].LatencyMs != -1 || lr.Results[0].Error == "" {
		t.Logf("unexpected latency success: %+v", lr.Results[0])
	}
}
