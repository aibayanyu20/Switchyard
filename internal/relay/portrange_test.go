package relay

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestParsePortRange(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "",
		"30000-30100":                    "30000-30100",
		" 30000 - 30100 ，40000":          "30000-30100, 40000",
		"40000, 30000-30100;30050~30200": "30000-30200, 40000",
		"30000:30010、30011-30020":        "30000-30020",
		"500-2000":                       "500-2000",
	} {
		got, err := NormalizePortRange(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for in, msg := range map[string]string{
		"30100-30000":                "写反了",
		"0-10":                       "1-65535",
		"30000-70000":                "1-65535",
		"abc":                        "不是端口号",
		"80-443":                     "1024 以上",
		"1-2-3":                      "不是端口号",
		strings.Repeat("30000,", 33): "最多",
	} {
		if _, err := NormalizePortRange(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%q: %v, want %q", in, err, msg)
		}
	}
}

func rangedRelay(rng string) model.Relay {
	r := hopRelay() // ListenPort 20001, SubPort 20002
	r.PortRange = rng
	return r
}

func TestPortRangeApplies(t *testing.T) {
	r := rangedRelay("30000-30009")
	if !HasPortRange(r) || InPortRange(r, 20002) || !InPortRange(r, 30005) {
		t.Fatal("range")
	}
	if FreeInRange(r) != 10 {
		t.Fatal(FreeInRange(r))
	}
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}}
	if HasPortRange(r) || !InPortRange(r, 20002) || FreeInRange(r) != -1 {
		t.Fatal("NAT machines have their own list")
	}
	r = rangedRelay("")
	if HasPortRange(r) || FreeInRange(r) != -1 || OutsideRange(r) != nil {
		t.Fatal("no range")
	}
}

// Every port the panel picks comes from the range, none twice.
func TestPortRangePicks(t *testing.T) {
	for range 20 {
		r := rangedRelay("30000-30009")
		r.SSHPort = 30000
		r.Inbounds = []model.InboundSpec{{Key: "x", Protocol: "trojan", Port: 443}}
		// the relay port
		lp := PickListenPort(r)
		if lp < 30001 || lp > 30009 {
			t.Fatal("listen", lp)
		}
		r.ListenPort = lp
		// the 订阅中转 moves into the range
		if subPortOK(r) {
			t.Fatal("20002 is outside")
		}
		r.SubPort = PickSubPort(r)
		if !InPortRange(r, r.SubPort) || r.SubPort == lp || r.SubPort == 30000 {
			t.Fatal("sub", r.SubPort)
		}
		// forwards: one outside moves, one inside stays
		want := ExitForwards(fwdExit())
		want[0].Port, want[1].Port = 20020, 0
		got := PickFwdPorts(r, want)
		seen := map[int]bool{lp: true, r.SubPort: true, 30000: true}
		for _, f := range got {
			if !InPortRange(r, f.Port) || seen[f.Port] {
				t.Fatalf("%+v", got)
			}
			seen[f.Port] = true
		}
		stay := got[0].Port
		if again := PickFwdPorts(r, got); again[0].Port != stay || again[1].Port != got[1].Port {
			t.Fatal("ports inside the range stay")
		}
		r.SubFwd = got
		// new protocols
		r.Inbounds = append(r.Inbounds, model.InboundSpec{Key: "y", Protocol: "trojan"}, model.InboundSpec{Key: "z", Protocol: "shadowtls"})
		AssignPorts(&r)
		for _, sp := range r.Inbounds[1:] {
			if !InPortRange(r, sp.Port) || seen[sp.Port] {
				t.Fatalf("%+v", r.Inbounds)
			}
			seen[sp.Port] = true
		}
		if ip := r.Inbounds[2].InnerPort; ip == 0 || InPortRange(r, ip) {
			t.Fatal("the inner port is loopback only: it never uses up the range", ip)
		}
		// 443 stays where it is; the page lists it
		if o := OutsideRange(r); len(o) != 1 || !strings.Contains(o[0], "443") {
			t.Fatal(o)
		}
		if p := strings.Join(ValidateServer(r, false), "；"); strings.Contains(p, "端口") {
			t.Fatal(p)
		}
	}
}

func TestPortRangeKeptAndExhausted(t *testing.T) {
	r := rangedRelay("30000-30003") // ListenPort 20001 (kept as it is), SubPort 20002
	r.SubPort = 30000
	want := ExitForwards(fwdExit())
	// a kept forward gets its port back; a new one takes it only when no other is left
	r.SubFwdKept = []HopFwd{{Exit: 5, Key: want[1].Key, Port: 30003}, {Exit: 9, Key: "gone", Port: 30002}}
	got := PickFwdPorts(r, WithFwdPorts(r, want))
	if got[1].Port != 30003 || got[0].Port != 30001 {
		t.Fatalf("%+v", got)
	}
	// a kept port outside the range is dropped
	spec := r
	spec.SubFwd = nil
	prev := r
	prev.SubFwd = []HopFwd{{Exit: 5, Key: "a", Port: 20050}, {Exit: 5, Key: "b", Port: 30001}}
	prev.SubFwdKept = nil
	if k := KeptFwd(prev, spec); len(k) != 1 || k[0].Port != 30001 {
		t.Fatalf("kept %+v", k)
	}
	// full: 2 forwards fit, the third has none
	r.SubFwdKept, r.ListenPort = nil, 30002
	three := append(want, HopFwd{Exit: 6, Key: "x", Host: "h", DestPort: 1})
	got = PickFwdPorts(r, three)
	if fwdMissing(got) != 1 {
		t.Fatalf("%+v", got)
	}
	free := &fakeExec{handle: func(string, string) (string, string, int) { return "", "", 0 }}
	spec = r
	spec.SubFwd = got
	msgs, err := repickFwdPorts(context.Background(), free, &spec, ProbeResult{})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0], "需要 3 个") || !strings.Contains(msgs[0], "只剩 2 个") || !strings.Contains(msgs[0], "30000-30003") {
		t.Fatal(msgs, err)
	}
	if !FwdNoPort(spec, three[2]) {
		t.Fatal("a full range: another deploy does not help")
	}
	// new protocols: no port left is said
	r.SubFwd = got
	r.Inbounds = []model.InboundSpec{{Key: "y", Protocol: "trojan"}}
	AssignPorts(&r)
	if r.Inbounds[0].Port != 0 {
		t.Fatal(r.Inbounds[0].Port)
	}
	if p := strings.Join(ValidateServer(r, false), "；"); !strings.Contains(p, "放行的端口区间 30000-30003") || !strings.Contains(p, "新协议需要 1 个") {
		t.Fatal(p)
	}
}

// A busy port moves to another free one of the range.
func TestPortRangeBusyRepick(t *testing.T) {
	busyOut := func(ports ...int) *fakeExec {
		var b strings.Builder
		for _, p := range ports {
			fmt.Fprintf(&b, "busy_tcp_%d=1\n", p)
		}
		return &fakeExec{handle: func(string, string) (string, string, int) { return b.String(), "", 0 }}
	}
	r := rangedRelay("30000-30003")
	r.SubPort = 30000
	r.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1, Port: 30001}}
	spec := r
	msgs, err := repickFwdPorts(context.Background(), busyOut(30002), &spec, ProbeResult{Ports: []PortState{{Port: 30001, TCP: true, BusyTCP: true}}})
	if err != nil || spec.SubFwd[0].Port != 30003 || len(msgs) != 1 || !strings.Contains(msgs[0], "30003") {
		t.Fatal(msgs, err, spec.SubFwd)
	}
	spec = r
	spec.SubFwd = nil
	msgs, err = repickSubPort(context.Background(), busyOut(30001, 30002), &spec, ProbeResult{Ports: []PortState{{Port: 30000, TCP: true, BusyTCP: true}}}, []HopUser{{Name: "u"}})
	if err != nil || spec.SubPort != 30003 {
		t.Fatal(msgs, err, spec.SubPort)
	}
	spec = r
	spec.SubFwd = nil
	msgs, _ = repickSubPort(context.Background(), busyOut(30001, 30002, 30003), &spec, ProbeResult{Ports: []PortState{{Port: 30000, TCP: true, BusyTCP: true}}}, []HopUser{{Name: "u"}})
	// the range has free ports, other programs have them: not "too small"
	if spec.SubPort != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "其他程序占用") || strings.Contains(msgs[0], "更大的区间") {
		t.Fatal(msgs)
	}

	// an exit: a busy auto port and the relay port
	s := rangedRelay("30000-30005")
	s.SubPort, s.SubFwd = 0, nil
	s.ListenPort = 30000
	s.Inbounds = []model.InboundSpec{{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Port: 30001, PortAuto: true}}
	spec = s
	spec.Inbounds = slices.Clone(s.Inbounds)
	msgs, err = repickPorts(context.Background(), busyOut(30002), &spec, ProbeResult{PortBusy: true, Ports: []PortState{{Port: 30001, TCP: true, BusyTCP: true}}}, false)
	lp, ip := spec.ListenPort, spec.Inbounds[0].Port
	if err != nil || len(msgs) != 2 || lp == ip || lp < 30003 || ip < 30003 || lp > 30005 || ip > 30005 {
		t.Fatal(msgs, err, lp, ip)
	}
	// …and nothing left
	spec = s
	spec.Inbounds = []model.InboundSpec{{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Port: 30001, PortAuto: true}}
	_, err = repickPorts(context.Background(), busyOut(30002, 30003, 30004, 30005), &spec, ProbeResult{PortBusy: true, Ports: []PortState{{Port: 30001, TCP: true, BusyTCP: true}}}, false)
	if err == nil || !strings.Contains(err.Error(), "30000-30005") {
		t.Fatal(err)
	}
}

func TestPortRangeHashAndHints(t *testing.T) {
	r := hopRelay()
	users := []HopUser{{Name: "r5", Key: "K5"}}
	fwd := []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1, Port: 20020}}
	before := HopHash(r, users, fwd)
	r.PortRange = "20000-20100"
	if HopHash(r, users, fwd) != before {
		t.Fatal("everything is inside: nothing to deploy")
	}
	r.PortRange = "30000-30100"
	if HopHash(r, users, fwd) == before || HopHash(r, nil, fwd) == HopHash(hopRelay(), nil, fwd) {
		t.Fatal("ports outside the range move: the relay waits for a deploy")
	}

	r.PortRange = "20000-20100"
	r.SubPort = 20002
	if h := FwdBlockedHint(r, []int{20020}); !strings.Contains(h, "放行的端口区间 20000-20100") || !strings.Contains(h, "TCP 和 UDP") {
		t.Fatal(h)
	}
	if h := SubBlockedHint(r); !strings.Contains(h, "放行的端口区间") {
		t.Fatal(h)
	}
	if h := FwdBlockedHint(r, []int{40000}); strings.Contains(h, "放行的端口区间") {
		t.Fatal("a port outside the range: the usual words")
	}
	if h := OpenPortsHint(r); !strings.Contains(h, "放行的端口区间") {
		t.Fatal(h)
	}
	if h := SubBlockedHint(hopRelay()); strings.Contains(h, "放行的端口区间") {
		t.Fatal(h)
	}
}
