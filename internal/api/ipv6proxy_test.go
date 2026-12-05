package api

import (
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/subscribe"
)

// 「我的网络有 IPv6」: off for a new subscriber; on, Clash gets no
// tun.route-address (all of IPv6 into the TUN) and Shadowrocket ipv6 = true.
// sing-box refuses public IPv6 either way.
func TestIPv6ProxyRoundTrip(t *testing.T) {
	e := newPushEnv(t)
	alice := e.create("alice")
	if e.sub(alice).IPv6Proxy {
		t.Fatal("off for a new subscriber")
	}
	clash, _ := e.preview(alice, subscribe.TargetClash)
	sr, _ := e.preview(alice, subscribe.TargetShadowrocket)
	sb, _ := e.preview(alice, subscribe.TargetSingBox)
	if !strings.Contains(clash, "route-address:") || !strings.Contains(sr, "\nipv6 = false\n") {
		t.Fatalf("off:\n%s\n%s", clash, sr)
	}
	if !strings.Contains(sb, `"no_drop": true`) || !strings.Contains(sb, `"fdfe:dcba:9876::1/126"`) {
		t.Fatalf("sing-box:\n%s", sb)
	}

	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"ipv6Proxy": true}), 200)
	if !e.sub(alice).IPv6Proxy {
		t.Fatal("not saved")
	}
	clash, _ = e.preview(alice, subscribe.TargetClash)
	sr, _ = e.preview(alice, subscribe.TargetShadowrocket)
	if sb2, _ := e.preview(alice, subscribe.TargetSingBox); sb2 != sb {
		t.Error("sing-box changed")
	}
	if strings.Contains(clash, "route-address") || !strings.Contains(sr, "\nipv6 = true\n") {
		t.Fatalf("on:\n%s\n%s", clash, sr)
	}
	// another edit keeps it
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"note": "家里"}), 200)
	if !e.sub(alice).IPv6Proxy {
		t.Fatal("a partial PUT cleared it")
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"ipv6Proxy": false}), 200)
	if e.sub(alice).IPv6Proxy {
		t.Fatal("still on")
	}
	var v subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "bob", "ipv6Proxy": true}), 201).json(t, &v)
	if !v.IPv6Proxy {
		t.Fatal("create with ipv6Proxy")
	}
}
