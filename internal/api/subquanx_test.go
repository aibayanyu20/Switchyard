package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

const qxUA = "Quantumult%20X/1.9.0 (iPhone16,2; iOS 27.0.1)"

// v0.31.1: what Quantumult X fetches when a config is downloaded — the config
// and every [filter_remote] list in it — answers 200 with a length and a body
// it can read; the node list (节点 → 引用/订阅) has node lines only, and the
// link without a format gives the node list to Quantumult X. A rule file that
// fails is logged with its name, never the token.
func TestSubQuanXImport(t *testing.T) {
	e := newAuthedEnv(t)
	lb := &syncBuf{}
	e.srv.log = slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ex := &v10Exec{}
	e.srv.dialer = &v10Dialer{ex: ex}
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}, {"catalogId": "trojan", "port": tcpPort + 1}}})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "saveCredentials": true}), 202).json(t, &jj)
	if job := e.waitJob(jj.Job.ID); job.Status != relay.JobSucceeded {
		b, _ := json.Marshal(job)
		t.Fatalf("deploy %s", b)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "iphone"}), 201).json(t, &sub)
	if !strings.HasSuffix(sub.URLs[subscribe.TargetQuanXNodes], "/sub/"+sub.Token+"/quanx-nodes") {
		t.Fatalf("urls %+v", sub.URLs)
	}

	subTS := httptest.NewServer(e.srv.SubHandler())
	defer subTS.Close()
	get := func(u string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", qxUA)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r, string(b)
	}
	sized := func(what string, r *http.Response, body string) {
		t.Helper()
		if r.StatusCode != 200 || body == "" || r.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
			r.Header.Get("Content-Length") != strconv.Itoa(len(body)) || strings.HasPrefix(body, "\uFEFF") || strings.Contains(body, "\r") {
			t.Fatalf("%s: %d %v\n%q", what, r.StatusCode, r.Header, body)
		}
	}

	// the config: a plain text file (v0.31.1: no download-as-file, no
	// subscription headers)
	r, conf := get(subTS.URL + "/sub/" + sub.Token + "/quanx")
	sized("config", r, conf)
	for _, k := range []string{"Content-Disposition", "Profile-Title", "Subscription-Userinfo", "Profile-Update-Interval"} {
		if v := r.Header.Get(k); v != "" {
			t.Errorf("config header %s: %q", k, v)
		}
	}
	if r.TransferEncoding != nil {
		t.Errorf("config transfer encoding %v", r.TransferEncoding)
	}
	if !strings.Contains(conf, "\n[server_local]\n") || !strings.Contains(conf, "\nvless=") || !strings.Contains(conf, "\n[filter_remote]\n") {
		t.Fatalf("config:\n%s", conf)
	}
	// every list in it
	_, remote, _ := strings.Cut(conf, "\n[filter_remote]\n")
	remote, _, _ = strings.Cut(remote, "\n\n")
	rule := regexp.MustCompile(`^(HOST|HOST-SUFFIX|HOST-KEYWORD|IP-CIDR|IP6-CIDR|GEOIP),[^,\s]+,proxy$`)
	n := 0
	for _, l := range strings.Split(remote, "\n") {
		u, _, _ := strings.Cut(l, ", ")
		if !strings.HasPrefix(u, subTS.URL+"/sub/"+sub.Token+"/rules/") {
			t.Fatalf("list URL %q", l)
		}
		n++
		r, list := get(u)
		sized(u, r, list)
		rules := 0
		// rule lines only (v0.31.1: no comment line), never none
		for _, x := range strings.Split(strings.TrimSuffix(list, "\n"), "\n") {
			if rule.MatchString(x) {
				rules++
			} else {
				t.Errorf("%s: line %q", u, x)
			}
		}
		if rules == 0 || !strings.HasSuffix(list, "\n") {
			t.Errorf("%s: no rule:\n%s", u, list)
		}
		// every list served is logged with its name and size
		file := u[strings.LastIndex(u, "/")+1:]
		if !strings.Contains(lb.String(), fmt.Sprintf("msg=\"subscription: rule file\" subscriber=%d file=%s status=200 bytes=%d ", sub.ID, file, len(list))) {
			t.Errorf("%s: not logged:\n%s", file, lb.String())
		}
	}
	if n < 3 {
		t.Fatalf("%d lists:\n%s", n, conf)
	}
	if !strings.Contains(lb.String(), fmt.Sprintf("msg=\"subscription: served\" subscriber=%d target=quanx bytes=%d ", sub.ID, len(conf))) {
		t.Errorf("config not logged:\n%s", lb.String())
	}

	// the node list: the [server_local] lines alone
	_, local, _ := strings.Cut(conf, "\n[server_local]\n")
	local, _, _ = strings.Cut(local, "\n[")
	r, nodes := get(subTS.URL + "/sub/" + sub.Token + "/quanx-nodes")
	sized("nodes", r, nodes)
	// a node resource: its traffic is shown from subscription-userinfo
	if !strings.HasPrefix(r.Header.Get("Subscription-Userinfo"), "upload=") {
		t.Errorf("nodes headers %v", r.Header)
	}
	// the other formats keep their subscription headers
	if r, _ := get(subTS.URL + "/sub/" + sub.Token + "/clash"); r.StatusCode != 200 ||
		!strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment; ") || r.Header.Get("Profile-Title") == "" ||
		r.Header.Get("Profile-Update-Interval") != "12" || !strings.HasPrefix(r.Header.Get("Subscription-Userinfo"), "upload=") {
		t.Errorf("clash headers %d %v", r.StatusCode, r.Header)
	}
	if nodes != local || strings.Contains(nodes, "[") || !strings.Contains(nodes, "vless=") || !strings.Contains(nodes, "trojan=") || strings.Count(nodes, "\n") != 2 {
		t.Fatalf("nodes:\n%s\nwant\n%s", nodes, local)
	}
	// without a format Quantumult X gets the node list, the others as before
	if r, auto := get(subTS.URL + "/sub/" + sub.Token); r.StatusCode != 200 || auto != nodes {
		t.Fatalf("auto: %d\n%s", r.StatusCode, auto)
	}

	// a list that is gone: 404, and the log says which, without the token
	if r, _ := get(subTS.URL + "/sub/" + sub.Token + "/rules/rule-0123456789abcdef.quanx"); r.StatusCode != 404 {
		t.Fatalf("stale list %d", r.StatusCode)
	}
	logs := lb.String()
	if !strings.Contains(logs, "subscription: rule file") || !strings.Contains(logs, "file=rule-0123456789abcdef.quanx") ||
		!strings.Contains(logs, "status=404") || strings.Contains(logs, sub.Token) {
		t.Fatalf("log:\n%s", logs)
	}
}

// A client that is throttled is logged once a minute (an app shows nothing
// more than an invalid response for a 429); a proxy on this network that
// forwards for others but is not trusted is logged once.
func TestSubThrottleAndForwarderLogged(t *testing.T) {
	e := newAuthedEnv(t)
	lb := &syncBuf{}
	e.srv.log = slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelInfo}))
	forwarderWarned.Delete(netip.MustParseAddr("127.0.0.1"))
	forwarderWarnN.Store(0)
	h := e.srv.SubHandler()
	do := func(path string, xff bool) int {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "127.0.0.1:5555"
		if xff {
			req.Header.Set("X-Forwarded-For", "198.51.100.7")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for range subFailMax {
		if c := do("/sub/"+strings.Repeat("A", 43), true); c != 404 {
			t.Fatalf("bad token: %d", c)
		}
	}
	for range 3 {
		if c := do("/sub/"+strings.Repeat("B", 43)+"/rules/user-x.quanx", false); c != 429 {
			t.Fatalf("throttled: %d", c)
		}
	}
	logs := lb.String()
	if strings.Count(logs, "subscription: too many requests") != 1 || !strings.Contains(logs, "ip=127.0.0.1") ||
		!strings.Contains(logs, "path=/sub/…/rules/user-x.quanx") || strings.Contains(logs, strings.Repeat("B", 43)) {
		t.Fatalf("throttle log:\n%s", logs)
	}
	if strings.Count(logs, "not trusted") != 1 || !strings.Contains(logs, "proxy=127.0.0.1") {
		t.Fatalf("forwarder log:\n%s", logs)
	}
}
