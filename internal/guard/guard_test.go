package guard

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestRulesetGolden(t *testing.T) {
	script, lan, err := Ruleset([]string{"192.168.1.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `add table inet switchyard_guard
delete table inet switchyard_guard
table inet switchyard_guard {
	chain forward {
		type filter hook forward priority -5; policy accept;
		iifname "sy-tun0" accept
		oifname "sy-tun0" accept
		ip saddr { 192.168.1.0/24 } ip daddr != { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4, 240.0.0.0/4 } counter drop comment "switchyard: LAN direct blocked while proxy is down"
	}
}
`
	if script != want {
		t.Fatalf("script =\n%s\nwant\n%s", script, want)
	}
	if strings.Join(lan, ",") != "192.168.1.0/24" {
		t.Fatalf("lan = %v", lan)
	}
}

func TestRulesetCollapsesAndSkipsIPv6(t *testing.T) {
	script, lan, err := Ruleset([]string{" 10.1.2.3/16 ", "10.0.0.0/8", "fd00::/64", "bogus", "192.168.1.7/24", "::ffff:192.168.2.0/120", "192.168.1.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lan, ","); got != "10.0.0.0/8,192.168.1.0/24,192.168.2.0/24" {
		t.Fatalf("lan = %s", got)
	}
	if !strings.Contains(script, "ip saddr { 10.0.0.0/8, 192.168.1.0/24, 192.168.2.0/24 } ") || strings.Contains(script, "fd00") {
		t.Fatalf("script = %s", script)
	}
	// The drop must come after both tun accepts and be the only drop.
	iAcc, oAcc, drop := strings.Index(script, "iifname"), strings.Index(script, "oifname"), strings.Index(script, "drop")
	if iAcc < 0 || oAcc < 0 || drop < oAcc || drop < iAcc || strings.Count(script, "drop") != 1 {
		t.Fatalf("rule order: %s", script)
	}
	// Atomic replace: add + delete + definition in one script.
	if !strings.HasPrefix(script, "add table inet switchyard_guard\ndelete table inet switchyard_guard\ntable inet switchyard_guard {") {
		t.Fatalf("not an atomic replace: %s", script)
	}
}

// Bridged frames (br_netfilter, bridge-nf-call-iptables=1) are not
// addressed to this host at L2: accepted after the tun accepts and before
// the drop. Verified on Linux 6.10 with nft 1.0.9 and 0.9.3 (bridge netns
// harness: VM bridged to the main router keeps internet, a client routed by
// this host is blocked).
func TestRulesetBridgedFramesExempt(t *testing.T) {
	script, _, err := Ruleset([]string{"192.168.1.0/24"}, []string{"02:00:00:00:00:01", "52:54:00:aa:bb:cc"})
	if err != nil {
		t.Fatal(err)
	}
	line := "\t\tether daddr != { 02:00:00:00:00:01, 52:54:00:aa:bb:cc } accept\n"
	i, o, d := strings.Index(script, line), strings.Index(script, "oifname"), strings.Index(script, "drop")
	if i < 0 || i < o || i > d {
		t.Fatalf("script = %s", script)
	}
	// No MACs (unknown): no exemption rule at all, never an empty set.
	script, _, _ = Ruleset([]string{"192.168.1.0/24"}, nil)
	if strings.Contains(script, "ether") {
		t.Fatalf("script = %s", script)
	}
}

func TestNormMACs(t *testing.T) {
	mac := func(s string) net.HardwareAddr {
		hw, err := net.ParseMAC(s)
		if err != nil {
			t.Fatal(err)
		}
		return hw
	}
	got := NormMACs([]net.HardwareAddr{
		nil, // lo, tun
		mac("52:54:00:AA:BB:CC"),
		mac("02:00:00:00:00:01"),
		mac("52:54:00:aa:bb:cc"), // dup (bridge shares a port's MAC)
		mac("00:00:00:00:00:00"), // all zero
		mac("01:00:5e:00:00:01"), // multicast
		mac("00:00:00:00:fe:80:00:00:00:00:00:00:02:00:5e:10:00:00:00:01"), // infiniband
	})
	if strings.Join(got, ",") != "02:00:00:00:00:01,52:54:00:aa:bb:cc" {
		t.Fatalf("NormMACs = %v", got)
	}
}

func TestInstallUsesHostMACs(t *testing.T) {
	g, calls := fakeGuard("/usr/sbin/nft", "", nil)
	g.MACs = func() ([]string, error) { return []string{"02:00:00:00:00:01"}, nil }
	if _, err := g.Install(context.Background(), []string{"192.168.1.0/24"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*calls)[0].stdin, "ether daddr != { 02:00:00:00:00:01 } accept") {
		t.Fatalf("stdin = %s", (*calls)[0].stdin)
	}
	g.MACs = func() ([]string, error) { return nil, errors.New("boom") }
	if _, err := g.Install(context.Background(), []string{"192.168.1.0/24"}); err == nil || len(*calls) != 1 {
		t.Fatalf("MAC error: %v, calls %d", err, len(*calls))
	}
}

func TestRulesetNoLAN(t *testing.T) {
	for _, in := range [][]string{nil, {}, {"fd00::/64"}, {"nope"}} {
		if _, _, err := Ruleset(in, []string{"aa:bb:cc:dd:ee:ff"}); !errors.Is(err, ErrNoLAN) {
			t.Errorf("Ruleset(%v) err = %v", in, err)
		}
	}
}

func TestDecide(t *testing.T) {
	off, on := false, true
	cases := []struct {
		name string
		g    model.GatewaySettings
		want Action
	}{
		{"gateway disabled", model.GatewaySettings{Enabled: false, KillSwitch: &on}, ActionRemove},
		{"enabled, switch absent = on", model.GatewaySettings{Enabled: true}, ActionInstall},
		{"enabled, switch on", model.GatewaySettings{Enabled: true, KillSwitch: &on}, ActionInstall},
		{"enabled, switch off", model.GatewaySettings{Enabled: true, KillSwitch: &off}, ActionRemove},
		{"defaults (boot of a fresh install)", model.DefaultGatewaySettings(), ActionRemove},
	}
	for _, c := range cases {
		if got := Decide(c.g); got != c.want {
			t.Errorf("%s: Decide = %v, want %v", c.name, got, c.want)
		}
	}
}

type call struct {
	stdin string
	name  string
	args  []string
}

func fakeGuard(nftPath string, out string, runErr error) (*Guard, *[]call) {
	var calls []call
	g := &Guard{
		LookPath: func(n string) (string, error) {
			if nftPath == "" || n != "nft" {
				return "", exec.ErrNotFound
			}
			return nftPath, nil
		},
		Run: func(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
			calls = append(calls, call{stdin, name, args})
			return []byte(out), runErr
		},
	}
	return g, &calls
}

func TestInstallRemoveRunner(t *testing.T) {
	g, calls := fakeGuard("/usr/sbin/nft", "", nil)
	lan, err := g.Install(context.Background(), []string{"192.168.1.0/24"})
	if err != nil || strings.Join(lan, ",") != "192.168.1.0/24" {
		t.Fatalf("Install = %v, %v", lan, err)
	}
	if len(*calls) != 1 || (*calls)[0].name != "/usr/sbin/nft" || strings.Join((*calls)[0].args, " ") != "-f -" ||
		!strings.Contains((*calls)[0].stdin, "counter drop") {
		t.Fatalf("calls = %+v", *calls)
	}
	if err := g.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[1].stdin != RemoveScript() || !strings.Contains(RemoveScript(), "delete table inet switchyard_guard") {
		t.Fatalf("remove calls = %+v", *calls)
	}
}

func TestRunnerErrorsSurfaced(t *testing.T) {
	g, calls := fakeGuard("", "", nil)
	if _, err := g.Install(context.Background(), []string{"192.168.1.0/24"}); !errors.Is(err, ErrNoNft) {
		t.Fatalf("no nft: %v", err)
	}
	if err := g.Remove(context.Background()); err != nil || len(*calls) != 0 {
		t.Fatalf("remove without nft: %v %v", err, *calls)
	}
	g, _ = fakeGuard("/usr/sbin/nft", "Error: Could not process rule: Operation not permitted\n", errors.New("exit status 1"))
	_, err := g.Install(context.Background(), []string{"192.168.1.0/24"})
	if err == nil || !strings.Contains(err.Error(), "nft 执行失败") || !strings.Contains(err.Error(), "CAP_NET_ADMIN") ||
		!strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("nft failure: %v", err)
	}
	if err := g.Remove(context.Background()); err == nil || !strings.Contains(err.Error(), "nft 执行失败") {
		t.Fatalf("remove failure: %v", err)
	}
	g, calls = fakeGuard("/usr/sbin/nft", "", nil)
	if _, err := g.Install(context.Background(), nil); !errors.Is(err, ErrNoLAN) || len(*calls) != 0 {
		t.Fatalf("no LAN: %v %v", err, *calls)
	}
}
