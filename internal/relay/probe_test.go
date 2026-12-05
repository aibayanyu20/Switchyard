package relay

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
)

// The probes dial the address and public port, at most parallel at a time,
// and name the local ports in order.
func TestProbeBlocked(t *testing.T) {
	r := model.Relay{Host: "203.0.113.5", RoleRelay: true, SubPort: 30001,
		SubFwd: []model.HopFwd{{Exit: 1, Key: "a", Port: 30002}, {Exit: 1, Key: "b"}, {Exit: 2, Key: "c", Port: 30003}}}
	sp, ok := SubProbe(r)
	if !ok || sp.Addr != "203.0.113.5:30001" {
		t.Fatalf("%+v", sp)
	}
	ps := append([]PortProbe{sp}, FwdProbes(r)...)
	if len(ps) != 3 || ps[2].Port != 30003 {
		t.Fatalf("%+v", ps)
	}
	var cur, peak atomic.Int32
	var mu sync.Mutex
	got := map[string]time.Duration{}
	dial := func(addr string, wait time.Duration) error {
		n := cur.Add(1)
		defer cur.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		got[addr] = wait
		mu.Unlock()
		if strings.HasSuffix(addr, ":30002") {
			return nil
		}
		return errors.New("refused")
	}
	if b := ProbeBlocked(ps, dial, 2); len(b) != 2 || b[0] != 30001 || b[1] != 30003 {
		t.Fatalf("blocked %v", b)
	}
	if peak.Load() > 2 || len(got) != 3 || got["203.0.113.5:30003"] != tcpVerifyWait {
		t.Fatalf("peak %d, dials %v", peak.Load(), got)
	}
	if _, ok := SubProbe(model.Relay{}); ok {
		t.Fatal("no 订阅中转 port, but a probe")
	}

	// NAT: the public port is dialled, the local one named
	nat := model.Relay{Host: "nat.example", RoleRelay: true, NATPorts: []model.NATPort{{Public: 40002, Local: 30002}},
		SubFwd: []model.HopFwd{{Exit: 1, Key: "a", Port: 30002}}}
	if p := FwdProbes(nat); len(p) != 1 || p[0].Port != 30002 || p[0].Addr != "nat.example:40002" {
		t.Fatalf("%+v", p)
	}
}

func TestAutoRecheckNote(t *testing.T) {
	plain, nat := model.Relay{}, model.Relay{NATPorts: []model.NATPort{{Public: 1, Local: 2}}}
	if n := AutoRecheckNote(plain, false); !strings.HasPrefix(n, "放行后一分钟内会自动确认") || !strings.Contains(n, "不用重新部署") {
		t.Fatal(n)
	}
	if n := AutoRecheckNote(nat, true); !strings.HasPrefix(n, "加好映射后十分钟内") {
		t.Fatal(n)
	}
	// the note about the 放行的端口区间 stays in front of it
	r := model.Relay{PortRange: "30000-30100", SubPort: 30005}
	if h := SubBlockedHint(r) + "。" + AutoRecheckNote(r, false); !strings.Contains(h, "TCP 和 UDP 两种") || !strings.Contains(h, "自动确认") {
		t.Fatal(h)
	}
}

// The 验证 step says where the reminder is; a reminder the panel no longer
// dials says that a 重新部署 is needed.
func TestRecheckNoteVariants(t *testing.T) {
	plain, nat := model.Relay{}, model.Relay{NATPorts: []model.NATPort{{Public: 1, Local: 2}}}
	if n := AutoRecheckStepNote(plain); !strings.Contains(n, "「流量与用量」页的提醒") || strings.Contains(n, "这条提醒") {
		t.Fatal(n)
	}
	if n := AutoRecheckStepNote(nat); !strings.HasPrefix(n, "加好映射后") {
		t.Fatal(n)
	}
	for _, from := range []model.Relay{plain, nat} {
		for _, slow := range []bool{false, true} {
			got, ok := WithRedeployNote("「r」的端口连不上。"+AutoRecheckNote(from, slow), plain)
			if !ok || got != "「r」的端口连不上。放行后点「重新部署」，这条提醒就会消失。" {
				t.Fatalf("%v %v: %q", from.IsNAT(), slow, got)
			}
		}
	}
	if got, ok := WithRedeployNote("「r」没有空闲端口。", plain); ok || got != "「r」没有空闲端口。" {
		t.Fatal(got)
	}
	if got, _ := WithRedeployNote("x"+AutoRecheckNote(nat, false), nat); !strings.HasSuffix(got, "加好映射后点「重新部署」，这条提醒就会消失。") {
		t.Fatal(got)
	}
}
