package relay

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestLegacyTakeoverRestoreAndRetire(t *testing.T) {
	pw := base64.StdEncoding.EncodeToString([]byte("a\nb"))
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		switch {
		case cmd == "bash -s":
			if !strings.Contains(stdin, "detect_legacy") {
				t.Error("detect script not sent on stdin")
			}
			return "legacy=A4\ndomain=t.example.com\nport=443\npasswords_b64=" + pw + "\nservice=trojan\nowner=\ndetails=xray\n", "", 0
		case strings.Contains(cmd, "systemctl stop trojan"):
			return "backup=/var/backups/trojan-adopt-1.tgz\nstopped\n", "", 0
		case strings.Contains(cmd, "systemctl start trojan"):
			return "restored\n", "", 0
		}
		return "retired\n", "", 0
	}}
	l := ParseLegacy("legacy=A4\ndomain=t.example.com\nport=443\npasswords_b64=" + pw + "\nservice=trojan\n")
	if !l.Adoptable() || l.PasswordN != 2 || l.Domain != "t.example.com" {
		t.Fatalf("%+v", l)
	}
	for _, ok := range []bool{false, true} {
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
		if snap.Status != JobSucceeded {
			t.Fatalf("%+v", snap)
		}
	}
	var sawRestore, sawRetire bool
	for _, c := range ex.calls {
		sawRestore = sawRestore || strings.Contains(c.cmd, "systemctl start trojan")
		sawRetire = sawRetire || strings.Contains(c.cmd, "systemctl disable trojan")
	}
	if !sawRestore || !sawRetire {
		t.Fatal("restore / retire not run")
	}
	// an unknown install is refused
	bad := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) { return "legacy=unknown\n", "", 0 }}
	js := NewJobStore()
	j, _ := js.Start(2, KindDeploy, []Step{{ID: StepLegacy}}, nil, func(ctx context.Context, run *Run) error {
		_, _, err := legacyTakeover(ctx, run, bad, &LegacyInfo{})
		return err
	})
	js.Wait()
	if snap, _ := js.Get(j.ID); snap.Status == JobSucceeded {
		t.Fatal("unknown install must be refused")
	}
}
