package relay

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// #15: retire stops acme.sh renewing only the adopted domain. Its cron job
// stays, and its data is found whatever HOME sudo leaves.
func TestLegacyRetireAcmeScoped(t *testing.T) {
	if s := legacyRetire("trojan", ""); strings.Contains(s, "acme.sh") {
		t.Fatalf("unknown domain must leave acme.sh alone:\n%s", s)
	}
	if s := legacyRetire("trojan", "bad;rm -rf /"); strings.Contains(s, "acme.sh") || strings.Contains(s, "rm -rf /") {
		t.Fatalf("unvalidated domain interpolated:\n%s", s)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	log, fake := filepath.Join(dir, "log"), filepath.Join(dir, "acme.sh")
	if err := os.WriteFile(fake, []byte("#!/bin/bash\necho \"$*\" >> "+log+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(legacyRetire("trojan", "t.example.com"), "/root/.acme.sh/acme.sh", fake)
	s = strings.ReplaceAll(s, "systemctl", "true")
	out, err := exec.Command("bash", "-c", s).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "retired") {
		t.Fatalf("%v %s", err, out)
	}
	b, _ := os.ReadFile(log)
	if got := string(b); got != "--home /root/.acme.sh --remove -d t.example.com\n--home /root/.acme.sh --remove -d t.example.com --ecc\n" {
		t.Fatalf("%s", got)
	}
}
