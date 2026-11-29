package relay

import (
	"os"
	"regexp"
	"testing"
)

func TestPinsMatchMakefileAndInstallSh(t *testing.T) {
	mk, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	find := func(src []byte, re string) string {
		m := regexp.MustCompile(re).FindSubmatch(src)
		if m == nil {
			t.Fatalf("pattern %q not found", re)
		}
		return string(m[1])
	}
	if v := find(mk, `(?m)^SING_BOX_VERSION \?= (\S+)`); v != SingBoxVersion {
		t.Errorf("Makefile SING_BOX_VERSION = %s, want %s", v, SingBoxVersion)
	}
	if v := find(inst, `SING_BOX_VERSION="\$\{SING_BOX_VERSION:-([^}]+)\}"`); v != SingBoxVersion {
		t.Errorf("install.sh SING_BOX_VERSION = %s, want %s", v, SingBoxVersion)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if v := find(mk, `(?m)^SING_BOX_SHA256_`+arch+` \?= ([0-9a-f]{64})`); v != SingBoxSHA256[arch] {
			t.Errorf("Makefile SING_BOX_SHA256_%s = %s, want %s", arch, v, SingBoxSHA256[arch])
		}
		if v := find(inst, `SING_BOX_SHA256_`+arch+`="([0-9a-f]{64})"`); v != SingBoxSHA256[arch] {
			t.Errorf("install.sh SING_BOX_SHA256_%s = %s, want %s", arch, v, SingBoxSHA256[arch])
		}
	}
	if len(SingBoxSHA256) != 2 {
		t.Errorf("unexpected pins %v", SingBoxSHA256)
	}
}

func TestDownloadURL(t *testing.T) {
	got := DownloadURL("https://ghfast.top/", "arm64")
	want := "https://ghfast.top/https://github.com/SagerNet/sing-box/releases/download/v1.14.6/sing-box-1.14.6-linux-arm64.tar.gz"
	if got != want {
		t.Fatalf("got %s", got)
	}
	if VersionForSHA(SingBoxSHA256["amd64"]) != SingBoxVersion || VersionForSHA("") != "" || VersionForSHA("ab") != "unknown" {
		t.Fatal("VersionForSHA")
	}
}
