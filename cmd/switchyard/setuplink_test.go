package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"switchyard/internal/store"
)

func TestSetupLinkCmd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := setupLinkCmd(args, &out, &errb)
		return code, out.String(), errb.String()
	}

	code, tok1, msg := run("-data", dir, "-token-only")
	tok1 = strings.TrimSpace(tok1)
	if code != exitOK || len(tok1) != 32 {
		t.Fatalf("first: %d %q %q", code, tok1, msg)
	}
	// Reused while valid.
	if _, tok, _ := run("-data", dir, "-token-only"); strings.TrimSpace(tok) != tok1 {
		t.Fatalf("not reused: %q vs %q", tok, tok1)
	}
	// The box: no web_listen recorded -> port 8880.
	code, box, _ := run("-data", dir)
	if code != exitOK || !strings.Contains(box, ":8880/setup?token="+tok1) || !strings.Contains(box, "创建你的管理员账号和密码") {
		t.Fatalf("box: %d %q", code, box)
	}
	// web_listen from the last boot is used.
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetWebListen(context.Background(), "10.0.0.5:9000"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, box, _ := run("-data", dir); !strings.Contains(box, "http://10.0.0.5:9000/setup?token="+tok1+"\n") {
		t.Fatalf("listen box: %q", box)
	}
	// -new rotates.
	_, tok2, _ := run("-data", dir, "-new", "-token-only")
	tok2 = strings.TrimSpace(tok2)
	if tok2 == tok1 || len(tok2) != 32 {
		t.Fatalf("-new: %q", tok2)
	}

	// Claimed instance: exit 3.
	st, _ = store.Open(filepath.Join(dir, "switchyard.db"))
	if err := st.SetAdminAccount(context.Background(), "admin", "$2a$x"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if code, out, msg := run("-data", dir); code != exitAlreadySetup || out != "" || !strings.Contains(msg, "admin-password") {
		t.Fatalf("claimed: %d %q %q", code, out, msg)
	}

	// Wrong data dir: no database is created.
	typo := filepath.Join(t.TempDir(), "typo")
	if code, _, _ := run("-data", typo); code != exitFailure {
		t.Fatalf("typo dir: %d", code)
	}
	if code, _, _ := run("-nope"); code != exitUsage {
		t.Fatalf("bad flag: %d", code)
	}
}

func TestResolveDataDir(t *testing.T) {
	withDB := t.TempDir()
	if err := os.WriteFile(filepath.Join(withDB, "switchyard.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	cases := []struct {
		flag, env string
		cands     []string
		want      string
	}{
		{"/f", "/e", []string{withDB}, "/f"},
		{"", "/e", []string{withDB}, "/e"},
		{"", "", []string{empty, withDB}, withDB},
		{"", "", []string{empty}, "./data"},
	}
	for _, c := range cases {
		if got := resolveDataDirFrom(c.flag, c.env, c.cands); got != c.want {
			t.Errorf("%+v = %q", c, got)
		}
	}
}

func TestSetupURLs(t *testing.T) {
	if got := setupURLs("192.168.1.10:8880", "T"); !reflect.DeepEqual(got, []string{"http://192.168.1.10:8880/setup?token=T"}) {
		t.Errorf("host: %v", got)
	}
	if got := setupURLs("[fd00::1]:9000", "T"); !reflect.DeepEqual(got, []string{"http://[fd00::1]:9000/setup?token=T"}) {
		t.Errorf("v6: %v", got)
	}
	for _, l := range []string{"0.0.0.0:8880", ":8880", "[::]:8880"} {
		got := setupURLs(l, "T")
		if len(got) == 0 || len(got) > 3 {
			t.Fatalf("%s: %v", l, got)
		}
		for _, u := range got {
			if !strings.HasPrefix(u, "http://") || !strings.HasSuffix(u, ":8880/setup?token=T") || strings.Contains(u, "127.0.0.1") {
				t.Errorf("%s: %q", l, u)
			}
		}
	}
	ips := []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("127.0.0.1"), net.ParseIP("10.1.2.3"), net.ParseIP("fe80::1"),
		net.ParseIP("169.254.1.1"), net.ParseIP("192.168.0.2"), net.ParseIP("172.16.0.9"), net.ParseIP("1.1.1.1")}
	if got := orderIPs(ips, 3); !reflect.DeepEqual(got, []string{"10.1.2.3", "192.168.0.2", "172.16.0.9"}) {
		t.Errorf("orderIPs = %v", got)
	}
	if got := orderIPs(ips, 10); !reflect.DeepEqual(got, []string{"10.1.2.3", "192.168.0.2", "172.16.0.9", "8.8.8.8", "1.1.1.1"}) {
		t.Errorf("orderIPs all = %v", got)
	}
}

func TestSetupBox(t *testing.T) {
	var b bytes.Buffer
	writeSetupBox(&b, []string{"http://a/setup?token=T", "http://b/setup?token=T"}, boxOptions{})
	s := b.String()
	for _, want := range []string{"任意一个链接", "    http://a/setup?token=T\n", "    http://b/setup?token=T\n", "24 小时内有效", "sudo switchyard setup-link", strings.Repeat("=", 64) + "\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("box lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "\033") || strings.Contains(s, "docker compose") {
		t.Errorf("unexpected text:\n%s", s)
	}
	b.Reset()
	writeSetupBox(&b, []string{"http://a/setup?token=T"}, boxOptions{Bold: true, Docker: true})
	s = b.String()
	if !strings.Contains(s, "\033[1mhttp://a/setup?token=T\033[0m") || !strings.Contains(s, "docker compose exec switchyard switchyard setup-link") || strings.Contains(s, "sudo") || strings.Contains(s, "任意") {
		t.Errorf("docker box:\n%s", s)
	}
	for _, tc := range []struct {
		urls     []string
		loopback bool
	}{
		{[]string{"http://127.0.0.1:55910/setup?token=T"}, true},
		{[]string{"http://[::1]:8880/setup?token=T"}, true},
		{[]string{"http://localhost:8880/setup?token=T"}, true},
		{[]string{"http://127.0.0.1:1/setup?token=T", "http://192.168.1.2:1/setup?token=T"}, false},
		{[]string{"http://<服务器IP>:8880/setup?token=T"}, false},
	} {
		b.Reset()
		writeSetupBox(&b, tc.urls, boxOptions{})
		s = b.String()
		if got := strings.Contains(s, "只能在服务器本机打开"); got != tc.loopback || strings.Contains(s, "同一个局域网") == tc.loopback {
			t.Errorf("%v: loopback hint = %v, want %v:\n%s", tc.urls, got, tc.loopback, s)
		}
	}
}

func TestSeedAdmin(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	t.Setenv("SWITCHYARD_ADMIN_PASSWORD", "password123")
	t.Setenv("SWITCHYARD_ADMIN_USERNAME", "bad name")
	if err := seedAdmin(ctx, st, discardLog()); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.AdminPasswordHash(ctx); h != "" {
		t.Fatal("seeded with an invalid username")
	}
	t.Setenv("SWITCHYARD_ADMIN_USERNAME", "owner")
	if err := seedAdmin(ctx, st, discardLog()); err != nil {
		t.Fatal(err)
	}
	if u, _ := st.AdminUsername(ctx); u != "owner" {
		t.Fatalf("username %q", u)
	}
}
