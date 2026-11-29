package relay

// SY_E2E=1 go test ./internal/relay -run TestE2EUsageAttribution -v
//
// Starts a real sing-box server (trojan, self-signed, two users, fallback,
// loopback Clash API) and a client using the subscriber's credentials,
// fetches a page through it, and checks that the server's Clash API
// attributes the connection to the subscriber via the route rule string,
// and that a plain TLS visitor is answered by the fallback site.

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestE2EUsageAttribution(t *testing.T) {
	if os.Getenv("SY_E2E") != "1" {
		t.Skip("set SY_E2E=1")
	}
	bin := sbBinary(t)
	// fallback site and a target site
	fb := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "camouflage") })}
	fbl, _ := net.Listen("tcp", "127.0.0.1:0")
	go fb.Serve(fbl)
	defer fb.Close()
	target := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 100000)))
		w.(http.Flusher).Flush()
		time.Sleep(2 * time.Second)
		w.Write([]byte(strings.Repeat("x", 100000)))
	})}
	tl, _ := net.Listen("tcp", "127.0.0.1:0")
	go target.Serve(tl)
	defer target.Close()

	srvPort := freePort(t)
	sp := model.InboundSpec{Key: "trojan", Protocol: "trojan", Security: "tls", TLSMode: "self", Transport: "tcp", Port: srvPort, Fallback: FallbackNginx}
	r := model.Relay{ID: 9, Host: "127.0.0.1", Inbounds: []model.InboundSpec{sp}, ExitAllowPrivate: true}
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(r, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	creds := map[string]model.InboundSecret{}
	EnsureUserSecrets(creds, "s5", []model.Relay{r})
	users := ServerUsersFor(r, map[int64]map[string]model.InboundSecret{5: creds})
	secret := NewStatsSecret()
	cfg, err := BuildServerConfigOpts(r, sec, false, ServerOptions{Users: users, StatsSecret: secret})
	if err != nil {
		t.Fatal(err)
	}
	// loopback listen for the test
	cfg = []byte(strings.ReplaceAll(string(cfg), `"listen": "0.0.0.0"`, `"listen": "127.0.0.1"`))
	cfg = []byte(strings.ReplaceAll(string(cfg), fmt.Sprintf(`"server_port": %d`, CamouflagePort), fmt.Sprintf(`"server_port": %d`, fbl.Addr().(*net.TCPAddr).Port)))
	dir := t.TempDir()
	start := func(name string, c []byte) *exec.Cmd {
		p := filepath.Join(dir, name+".json")
		os.WriteFile(p, c, 0o600)
		cmd := exec.Command(bin, "run", "-c", p, "-D", dir)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	start("server", cfg)

	ob, _, err := ClientOutbound(r, sp, UserView(r, sec, creds))
	if err != nil {
		t.Fatal(err)
	}
	var o map[string]any
	json.Unmarshal(ob, &o)
	o["tag"] = "out"
	mixed := freePort(t)
	client, _ := json.Marshal(map[string]any{
		"log":       map[string]any{"level": "warn"},
		"inbounds":  []any{map[string]any{"type": "mixed", "tag": "in", "listen": "127.0.0.1", "listen_port": mixed}},
		"outbounds": []any{o},
	})
	start("client", client)
	time.Sleep(1500 * time.Millisecond)

	// a long-ish download so the connection is alive when we look
	pu, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixed))
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: false}, Timeout: 10 * time.Second}
	done := make(chan int64, 1)
	go func() {
		resp, err := hc.Get("http://" + tl.Addr().String() + "/")
		if err != nil {
			done <- -1
			return
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		done <- n
	}()
	time.Sleep(time.Second)
	req, _ := http.NewRequest("GET", "http://"+StatsAPIAddr+"/connections", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	cr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Connections []struct {
			Rule     string `json:"rule"`
			Download int64  `json:"download"`
		} `json:"connections"`
	}
	json.NewDecoder(cr.Body).Decode(&body)
	cr.Body.Close()
	found := false
	for _, c := range body.Connections {
		t.Logf("conn rule=%q down=%d", c.Rule, c.Download)
		if strings.Contains(c.Rule, "auth_user=s5") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no connection attributed to s5: %+v", body.Connections)
	}
	if n := <-done; n != 200000 {
		t.Fatalf("got %d bytes through the proxy", n)
	}
	// fallback with the private guard ON (the default): a plain TLS client
	// that does not speak trojan must get the camouflage site.
	gPort := freePort(t)
	gsp := sp
	gsp.Port = gPort
	g := model.Relay{ID: 10, Host: "127.0.0.1", Inbounds: []model.InboundSpec{gsp}}
	gcfg, err := BuildServerConfigOpts(g, sec, false, ServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gcfg = []byte(strings.ReplaceAll(string(gcfg), `"listen": "0.0.0.0"`, `"listen": "127.0.0.1"`))
	gcfg = []byte(strings.ReplaceAll(string(gcfg), fmt.Sprint(CamouflagePort), fmt.Sprint(fbl.Addr().(*net.TCPAddr).Port)))
	start("guarded", gcfg)
	time.Sleep(time.Second)
	tc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, Timeout: 5 * time.Second}
	fr, err := tc.Get(fmt.Sprintf("https://127.0.0.1:%d/", gPort))
	if err != nil {
		t.Fatalf("fallback: %v", err)
	}
	fbody, _ := io.ReadAll(fr.Body)
	fr.Body.Close()
	if string(fbody) != "camouflage" {
		t.Fatalf("fallback body %q", fbody)
	}
}
