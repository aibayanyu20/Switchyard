package relay

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runLegacyJob(t *testing.T, ex Executor, ok bool) JobStatus {
	t.Helper()
	js := NewJobStore()
	j, err := js.Start(1, KindDeploy, []Step{{ID: StepLegacy, Title: "x"}}, nil, func(ctx context.Context, run *Run) error {
		restore, retire, err := legacyTakeover(ctx, run, ex, &LegacyInfo{})
		if err != nil {
			return err
		}
		if ok {
			retire()
		} else {
			restore()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	js.Wait()
	snap, _ := js.Get(j.ID)
	return snap.Status
}

// #12: the rollback undoes what the takeover installed (enabled unit, owner
// marker), so the old service keeps 443 and the install stays adoptable.
func TestLegacyRestoreUndoesTakeover(t *testing.T) {
	s := legacyScript(legacyRestoreScript, "trojan")
	for _, want := range []string{"systemctl disable --now switchyard-relay", "rm -f /etc/switchyard-relay/owner", "systemctl start trojan"} {
		if !strings.Contains(s, want) {
			t.Fatalf("restore script lacks %q:\n%s", want, s)
		}
	}
	if strings.Index(s, "rm -f /etc/switchyard-relay/owner") > strings.Index(s, "systemctl start trojan") {
		t.Fatal("old service started before the takeover was undone")
	}
}

// #14: a kind S takeover is backed up first and really restored on failure;
// a failed backup refuses the takeover.
func TestLegacyStandaloneBackupRestore(t *testing.T) {
	det := "legacy=S\ndomain=t.example.com\nport=443\npasswords_b64=\nservice=switchyard-relay\nowner=standalone\n"
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		switch {
		case cmd == "bash -s":
			return det, "", 0
		case strings.Contains(cmd, "cp -a /etc/switchyard-relay \"$b/etc\""):
			return "backup=/var/backups/trojan-adopt-1.tgz\nsaved\n", "", 0
		case strings.Contains(cmd, "systemctl restart switchyard-relay"):
			return "restored\n", "", 0
		}
		return "retired\n", "", 0
	}}
	for _, ok := range []bool{false, true} {
		if st := runLegacyJob(t, ex, ok); st != JobSucceeded {
			t.Fatalf("ok=%v: %s", ok, st)
		}
	}
	var backup, restore, retire int
	for _, c := range ex.calls {
		switch {
		case strings.Contains(c.cmd, "cp -a /etc/switchyard-relay \"$b/etc\""):
			backup++
		case strings.Contains(c.cmd, "cp -a \"$b/etc\" /etc/switchyard-relay.adopt-new"):
			restore++
		case strings.Contains(c.cmd, "rm -rf /var/backups/switchyard-adopt-standalone"):
			retire++
		}
	}
	if backup != 2 || restore != 1 || retire != 1 {
		t.Fatalf("backup=%d restore=%d retire=%d", backup, restore, retire)
	}
	// backup failure → takeover refused before anything is changed
	bad := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if cmd == "bash -s" {
			return det, "", 0
		}
		return "", "cp: no space left", 1
	}}
	if st := runLegacyJob(t, bad, true); st == JobSucceeded {
		t.Fatal("takeover must be refused when the backup fails")
	}
	for _, sc := range []string{standaloneBackupScript, standaloneRestoreScript, standaloneRetireScript, legacyRetire("trojan", "t.example.com"), legacyScript(legacyRestoreScript, "trojan")} {
		if out, err := exec.Command("bash", "-n", "-c", sc).CombinedOutput(); err != nil {
			t.Fatalf("bash -n: %v %s\n%s", err, out, sc)
		}
	}
}

// #15: retire stops acme.sh renewing only the adopted domain and removes the
// host-wide cron job only when no other domain remains.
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
	for _, tc := range []struct {
		name, list string
		wantCron   bool
	}{
		{"other domains remain", "Main_Domain|KeyLength|SAN_Domains|CA|Created|Renew\nblog.example.com|\"ec-256\"|no|LetsEncrypt|x|y", false},
		{"no domain left", "Main_Domain|KeyLength|SAN_Domains|CA|Created|Renew", true},
		{"list fails", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			fake := filepath.Join(dir, "acme.sh")
			listOut := filepath.Join(dir, "list")
			if err := os.WriteFile(listOut, []byte(tc.list), 0o600); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/bash\necho \"$*\" >> " + log + "\ncase \"$1\" in --list) [ -s " + listOut + " ] || exit 1; cat " + listOut + "; echo;; esac\n"
			if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			s := strings.ReplaceAll(legacyRetire("trojan", "t.example.com"), "/root/.acme.sh/acme.sh", fake)
			s = strings.ReplaceAll(s, "systemctl", "true")
			out, err := exec.Command("bash", "-c", s).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "retired") {
				t.Fatalf("%v %s", err, out)
			}
			b, _ := os.ReadFile(log)
			got := string(b)
			if !strings.Contains(got, "--remove -d t.example.com") || strings.Contains(got, "blog.example.com") {
				t.Fatalf("remove: %s", got)
			}
			if strings.Contains(got, "--uninstall-cronjob") != tc.wantCron {
				t.Fatalf("cron removal=%v want %v: %s", !tc.wantCron, tc.wantCron, got)
			}
		})
	}
}
