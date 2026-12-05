package relay

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func busyExec(ports ...int) *fakeExec {
	var b strings.Builder
	for _, p := range ports {
		fmt.Fprintf(&b, "busy_tcp_%d=1\n", p)
	}
	return &fakeExec{handle: func(string, string) (string, string, int) { return b.String(), "", 0 }}
}

// A range that covers RandomPortMin-RandomPortMax (or everything) still
// leaves ShadowTLS an inner port, and a busy one is replaced without a hang.
func TestPortRangeWideInnerPort(t *testing.T) {
	for _, rng := range []string{"1024-65535", "20000-60000"} {
		r := rangedRelay(rng)
		r.Inbounds = []model.InboundSpec{{Key: "st", Protocol: "shadowtls"}}
		AssignPorts(&r)
		sp := r.Inbounds[0]
		if sp.Port == 0 || sp.InnerPort == 0 || sp.InnerPort == sp.Port {
			t.Fatalf("%s: %+v", rng, sp)
		}
		if rng == "20000-60000" && InPortRange(r, sp.InnerPort) {
			t.Fatal("ports outside the range come first", sp.InnerPort)
		}
		if p := strings.Join(ValidateServer(r, false), "；"); strings.Contains(p, "端口") {
			t.Fatal(p)
		}

		spec := r
		spec.Inbounds = slices.Clone(r.Inbounds)
		inner := sp.InnerPort
		done := make(chan struct{})
		var msgs []string
		var err error
		go func() {
			msgs, err = repickPorts(context.Background(), busyExec(), &spec, ProbeResult{Ports: []PortState{{Port: inner, TCP: true, BusyTCP: true}}}, false)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(rng, ": repickPorts hangs")
		}
		got := spec.Inbounds[0].InnerPort
		if err != nil || len(msgs) != 1 || got == 0 || got == inner || got == sp.Port {
			t.Fatal(rng, msgs, err, got)
		}
	}
	// nothing at all is free: an error, not a loop
	r := rangedRelay("1024-65535")
	taken := map[int]bool{}
	if c := innerPortCands(r, 4, func(p int) bool { return taken[p] }); len(c) != 0 {
		t.Fatal(c)
	}
}

// Narrowing the range to one without room keeps the ports that work today;
// widening a full range lets the next deploy look again.
func TestPortRangeNarrowAndWiden(t *testing.T) {
	r := hopRelay() // ListenPort 20001, SubPort 20002
	users := []HopUser{{Name: "r5", Key: "K5"}}
	fwd := []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1, Port: 20020}}
	r.SubFwd = fwd
	before := HopHash(r, users, fwd)
	orig := r

	r.PortRange, r.ListenPort = "30000", 30000 // the relay port took the only one
	if FreeInRange(r) != 0 {
		t.Fatal(FreeInRange(r))
	}
	if got := PickFwdPorts(r, fwd); got[0].Port != 20020 {
		t.Fatalf("a working forward stays when the range has no room: %+v", got)
	}
	if PickSubPort(r) != 20002 {
		t.Fatal("the 订阅中转 stays too")
	}
	if HopHash(r, users, fwd) != before || before == "" {
		t.Fatal("nothing can move: the relay does not wait for a deploy")
	}
	spec := r
	msgs, err := repickFwdPorts(context.Background(), busyExec(), &spec, ProbeResult{})
	if err != nil || len(msgs) != 0 || spec.SubFwd[0].Port != 20020 {
		t.Fatal(msgs, err, spec.SubFwd)
	}
	msgs, err = repickSubPort(context.Background(), busyExec(), &spec, ProbeResult{}, users)
	if err != nil || len(msgs) != 0 || spec.SubPort != 20002 {
		t.Fatal(msgs, err, spec.SubPort)
	}
	// a busy port outside the range still goes
	spec = r
	msgs, _ = repickSubPort(context.Background(), busyExec(), &spec, ProbeResult{Ports: []PortState{{Port: 20002, TCP: true, BusyTCP: true}}}, users)
	if spec.SubPort != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "更大的区间") {
		t.Fatal(msgs, spec.SubPort)
	}

	// room again: they move
	r.PortRange = "30000-30010"
	if HopHash(r, users, fwd) == HopHash(orig, users, fwd) {
		t.Fatal("the range has room: the relay waits for a deploy")
	}
	if got := PickFwdPorts(r, fwd); !InPortRange(r, got[0].Port) {
		t.Fatalf("%+v", got)
	}
	spec = r
	msgs, err = repickSubPort(context.Background(), busyExec(), &spec, ProbeResult{}, users)
	if err != nil || !InPortRange(r, spec.SubPort) || len(msgs) != 1 || !strings.Contains(msgs[0], "不在放行的端口区间里") {
		t.Fatal(msgs, err, spec.SubPort)
	}

	// a full range left the forward and the 订阅中转 without a port
	full := hopRelay()
	full.PortRange, full.ListenPort, full.SubPort = "30000", 30000, 0
	none := []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1}}
	full.SubFwd = none
	h := HopHash(full, users, none)
	hf := HopHash(full, nil, none)
	full.PortRange = "30000-30010"
	if HopHash(full, users, none) == h || HopHash(full, nil, none) == hf {
		t.Fatal("widening a full range waits for a deploy")
	}
	// hashes without a range stay as they were
	plain := hopRelay()
	plain.SubPort = 0
	if !strings.Contains(hopHash(plain, users, none), "|hop:none[]:") || !strings.Contains(fwdHash(plain, none), "=none[]>") {
		t.Fatal(hopHash(plain, users, none))
	}
}

// Ports kept for removed forwards come last for the 订阅中转 and the relay
// port, and are taken when nothing else is left.
func TestPortRangeKeptLast(t *testing.T) {
	r := rangedRelay("30000-30003")
	r.ListenPort, r.SubPort = 30000, 0
	r.SubFwdKept = []HopFwd{{Exit: 9, Key: "gone", Port: 30001}}
	for range 100 {
		if p := PickSubPort(r); p == 30001 || !InPortRange(r, p) {
			t.Fatal(p)
		}
	}
	r.SubFwd = []HopFwd{{Exit: 5, Key: "a", Port: 30002}, {Exit: 5, Key: "b", Port: 30003}}
	if p := PickSubPort(r); p != 30001 {
		t.Fatal("only the kept one is left", p)
	}
	r.SubPort = 30002
	r.SubFwd = r.SubFwd[1:]
	if p := PickListenPort(r); p != 30001 {
		t.Fatal("only the kept one is left", p)
	}
}

// A busy re-pick goes through the range in batches; "too small" is said only
// when the range really is full.
func TestPortRangeBusyBatches(t *testing.T) {
	r := rangedRelay("30000-30100")
	r.ListenPort, r.SubPort = 30100, 30099
	r.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1, Port: 30000}}
	var busy []int
	for p := 30000; p <= 30090; p++ {
		busy = append(busy, p)
	}
	spec := r
	msgs, err := repickFwdPorts(context.Background(), busyExec(busy...), &spec, ProbeResult{Ports: []PortState{{Port: 30000, TCP: true, BusyTCP: true}}})
	if p := spec.SubFwd[0].Port; err != nil || p <= 30090 || p >= 30099 || len(msgs) != 1 {
		t.Fatal(msgs, err, p)
	}
	spec = r
	msgs, err = repickSubPort(context.Background(), busyExec(busy...), &spec, ProbeResult{Ports: []PortState{{Port: 30099, TCP: true, BusyTCP: true}}}, []HopUser{{Name: "u"}})
	if p := spec.SubPort; err != nil || p <= 30090 || p >= 30099 || len(msgs) != 1 {
		t.Fatal(msgs, err, p)
	}
	// all busy: the ports are taken, the range is not too small
	for p := 30091; p <= 30100; p++ {
		busy = append(busy, p)
	}
	spec = r
	msgs, _ = repickFwdPorts(context.Background(), busyExec(busy...), &spec, ProbeResult{Ports: []PortState{{Port: 30000, TCP: true, BusyTCP: true}}})
	if spec.SubFwd[0].Port != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "其他程序占用") || strings.Contains(msgs[0], "更大的区间") {
		t.Fatal(msgs)
	}
}

func TestPortRangeRelayPortMsg(t *testing.T) {
	r := rangedRelay("30000")
	r.SSHPort, r.ListenPort = 30000, 0
	p := strings.Join(ValidateServer(r, false), "；")
	if !strings.Contains(p, "中转需要 1 个") || strings.Contains(p, "新协议") {
		t.Fatal(p)
	}
}
