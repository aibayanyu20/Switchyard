package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// gwInput: snapshot + one gateway-only IP device (10), one MAC device (11)
// that also has proxy access, one disabled gateway device (12), a global
// rule, and gateway settings.
func gwInput() Input {
	in := snapshot()
	in.Devices = append(in.Devices,
		model.Device{ID: 10, Name: "tv", Username: "tv", Password: "unused1", Access: model.AccessGateway,
			DefaultOutbound: "direct", Enabled: true, InheritGlobalRules: true,
			SourceIPs: []string{"192.168.1.10", "192.168.1.64/28"},
			Rules:     []model.Rule{rule(model.NodeRef(3), model.RuleMatch{DomainSuffix: []string{"Example.com"}})}},
		model.Device{ID: 11, Name: "phone", Username: "phone", Password: "pw-phone", Access: model.AccessSOCKS5,
			DefaultOutbound: model.NodeRef(1), Enabled: true,
			SourceMACs: []string{"02-42-AC-1F-32-0B"},
			Rules: []model.Rule{
				rule("direct", model.RuleMatch{IPCIDR: []string{"10.9.0.0/16"}}),
				rule("block", model.RuleMatch{Domain: []string{"ads.example"}, Port: []int{443}}),
			}},
		model.Device{ID: 12, Name: "old", Username: "old", Password: "unused2", Access: model.AccessGateway,
			DefaultOutbound: "direct", Enabled: false, SourceIPs: []string{"192.168.1.99"}},
	)
	in.GlobalRules = []model.Rule{rule(model.NodeRef(3), model.RuleMatch{DomainSuffix: []string{"example.org"}})}
	in.Settings.Gateway.Enabled = true
	in.Gateway = GatewayInput{Active: true, LANCIDRs: []string{"192.168.1.0/24"}}
	return in
}

func compileDoc(t *testing.T, in Input) (sbConfig, []byte) {
	t.Helper()
	out, err := Compile(in)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	var doc sbConfig
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, out
}

// gwSingboxCheck runs `sing-box check`. auto_redirect is Linux-only, so on
// other hosts it is stripped first (everything else is still checked);
// scripts/e2e-gateway.sh checks the real config on Linux.
func gwSingboxCheck(t *testing.T, cfg []byte) {
	t.Helper()
	if runtime.GOOS != "linux" {
		cfg = bytes.ReplaceAll(cfg, []byte(`"auto_redirect": true,`), nil)
	}
	singboxCheck(t, cfg)
}

func TestGatewayInactiveMatchesV04(t *testing.T) {
	base, err := Compile(snapshot())
	if err != nil {
		t.Fatal(err)
	}
	in := snapshot()
	in.Settings.Gateway.Enabled = true // requested but not active
	in.Settings.Gateway.UnknownOutbound = model.NodeRef(6)
	in.Devices[0].SourceIPs = []string{"192.168.1.5"} // identifiers alone change nothing while inactive
	got, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(base, got) {
		t.Fatalf("inactive gateway changed the output:\n%s\n---\n%s", base, got)
	}
	if strings.Contains(string(got), "in-tun") || strings.Contains(string(got), `"rules": [`+"\n      {\n        \"inbound\": [\n          \"in-tun\"") {
		t.Fatal("tun emitted while inactive")
	}

	// A gateway-only device is not a mixed user even while inactive.
	in = gwInput()
	in.Gateway.Active = false
	doc, _ := compileDoc(t, in)
	for _, ib := range doc.Inbounds {
		if ib.Type == "tun" {
			t.Fatal("tun inbound while inactive")
		}
		for _, u := range ib.Users {
			if u.Username == "tv" || u.Username == "old" {
				t.Fatalf("gateway-only device %q is a mixed user", u.Username)
			}
		}
	}
	if len(rulesFor(doc.Route.Rules, "tv")) != 0 {
		t.Fatal("rules emitted for gateway-only device on the proxy path")
	}
	if len(rulesFor(doc.Route.Rules, "phone")) != 3 {
		t.Fatalf("phone (proxy+gateway) proxy rules = %+v", rulesFor(doc.Route.Rules, "phone"))
	}
	if doc.Route.AutoDetectInterface || doc.Route.FindNeighbor || len(doc.DNS.Rules) != 0 {
		t.Fatal("gateway route/dns settings while inactive")
	}
}

func TestGatewayOnlyDevicesNoProxyInbound(t *testing.T) {
	in := gwInput()
	in.Devices = in.Devices[4:] // tv, phone, old
	in.Devices[1].Access = model.AccessGateway
	doc, out := compileDoc(t, in)
	for _, ib := range doc.Inbounds {
		if ib.Type == "mixed" {
			t.Fatal("mixed inbound emitted with no proxy devices")
		}
	}
	for _, r := range doc.Route.Rules {
		if len(r.AuthUser) > 0 || slices.Contains(r.Inbound, inboundTag) {
			t.Fatalf("proxy rule without proxy devices: %+v", r)
		}
	}
	gwSingboxCheck(t, out)
}

func TestGatewayActiveStructure(t *testing.T) {
	in := gwInput()
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	again, _ := Compile(in)
	if !bytes.Equal(out, again) {
		t.Fatal("output not deterministic")
	}
	if strings.Contains(string(out), "default_mark") || strings.Contains(string(out), "route_exclude_address") {
		t.Fatal("forbidden tun/route option emitted")
	}

	// Inbounds: mixed (proxy users without gateway-only devices) + tun.
	if len(doc.Inbounds) != 2 || doc.Inbounds[0].Type != "mixed" || doc.Inbounds[1].Type != "tun" {
		t.Fatalf("inbounds = %+v", doc.Inbounds)
	}
	var users []string
	for _, u := range doc.Inbounds[0].Users {
		users = append(users, u.Username)
	}
	if !slices.Equal(users, []string{"dev-01", "laptop", "blk", "phone"}) {
		t.Fatalf("mixed users = %v", users)
	}
	tun := doc.Inbounds[1]
	if tun.Tag != "in-tun" || tun.InterfaceName != "sy-tun0" || !tun.AutoRoute || !tun.AutoRedirect || !tun.StrictRoute ||
		tun.MTU != 9000 || !slices.Equal(tun.Address, []string{"198.18.0.1/30", "fdfe:dcba:9876::1/126"}) ||
		!slices.Equal(tun.ExcludeUIDRange, []string{"0:4294967294"}) || tun.Listen != "" || tun.Users != nil {
		t.Fatalf("tun = %+v", tun)
	}
	if !doc.Route.AutoDetectInterface || !doc.Route.FindNeighbor {
		t.Fatal("auto_detect_interface / find_neighbor missing")
	}

	// Proxy invariant: every rule with auth_user has exactly one and no tun
	// rule carries auth_user.
	for _, r := range doc.Route.Rules {
		if len(r.AuthUser) > 1 {
			t.Fatalf("rule with %d auth_user: %+v", len(r.AuthUser), r)
		}
		if slices.Contains(r.Inbound, tunTag) && len(r.AuthUser) > 0 {
			t.Fatalf("tun rule with auth_user: %+v", r)
		}
	}

	// The gateway part, in order, after the proxy part.
	first := slices.IndexFunc(doc.Route.Rules, func(r sbRule) bool { return slices.Contains(r.Inbound, tunTag) })
	lastProxy := slices.IndexFunc(doc.Route.Rules, func(r sbRule) bool {
		return slices.Equal(r.Inbound, []string{inboundTag}) && r.Action == "reject" && len(r.IPCIDR) == 0 && len(r.Domain) == 0
	})
	if first < 0 || lastProxy < 0 || first != lastProxy+1 {
		t.Fatalf("gateway part not right after the proxy part (%d, %d)", first, lastProxy)
	}
	gw := doc.Route.Rules[first:]
	type exp struct {
		src, mac, action, outbound string
		domainSuffix, domain       []string
	}
	ip10 := "192.168.1.10/32,192.168.1.64/28"
	want := []exp{
		{action: "sniff"},
		{action: "hijack-dns"},
		{src: ip10, action: "route", outbound: "node-3", domainSuffix: []string{"example.com"}}, // device rule (lowercased)
		{src: ip10, action: "route", outbound: "node-3", domainSuffix: []string{"example.org"}}, // inherited global
		{src: ip10, action: "route", outbound: "direct"},                                        // fallback
		{src: "192.168.1.99/32", action: "reject"},                                              // disabled device
		{mac: "02:42:ac:1f:32:0b", action: "route", outbound: "direct"},                         // ipcidr rule
		{mac: "02:42:ac:1f:32:0b", action: "reject", domain: []string{"ads.example"}},
		{mac: "02:42:ac:1f:32:0b", action: "route", outbound: "node-1"}, // fallback
		{src: "192.168.1.0/24", action: "route", outbound: "node-3", domainSuffix: []string{"example.org"}},
		{src: "192.168.1.0/24", action: "route", outbound: "direct"},
		{action: "route", outbound: "direct"},
	}
	if len(gw) != len(want) {
		t.Fatalf("gateway rules = %d, want %d:\n%+v", len(gw), len(want), gw)
	}
	for i, w := range want {
		r := gw[i]
		if !slices.Equal(r.Inbound, []string{tunTag}) || strings.Join(r.SourceIPCIDR, ",") != w.src ||
			strings.Join(r.SourceMACAddress, ",") != w.mac || r.Action != w.action || r.Outbound != w.outbound ||
			!slices.Equal(r.DomainSuffix, w.domainSuffix) || !slices.Equal(r.Domain, w.domain) {
			t.Errorf("gateway rule %d = %+v, want %+v", i, r, w)
		}
	}
	if !slices.Equal(gw[1].Protocol, []string{"dns"}) {
		t.Errorf("hijack rule = %+v", gw[1])
	}
	if !slices.Equal(gw[6].IPCIDR, []string{"10.9.0.0/16"}) || !slices.Equal(gw[7].Port, []int{443}) {
		t.Errorf("matchers lost: %+v %+v", gw[6], gw[7])
	}

	// DNS: per-node servers detoured through the node, rules mirroring the
	// domain rules / node fallbacks in route order.
	var via []sbDNSServer
	for _, s := range doc.DNS.Servers {
		if strings.HasPrefix(s.Tag, "dns-via-") {
			via = append(via, s)
		}
	}
	if len(via) != 2 || via[0].Tag != "dns-via-node-1" || via[0].Detour != "node-1" || via[1].Tag != "dns-via-node-3" ||
		via[1].Type != "tcp" || via[1].Server != "1.1.1.1" || via[1].Detour != "node-3" {
		t.Fatalf("dns via servers = %+v", via)
	}
	type dexp struct{ src, mac, server, suffix, domain string }
	dwant := []dexp{
		{src: ip10, server: "dns-via-node-3", suffix: "example.com"},
		{src: ip10, server: "dns-via-node-3", suffix: "example.org"},
		{src: ip10, server: "dns-direct"},
		{src: "192.168.1.99/32", server: "dns-direct"},
		// v0.19: no {mac, dns-direct, ads.example} row any more. The
		// "block ads.example port 443" mirror drops the port (lossy), and
		// the device's own fallback (node 1) resolves every remaining
		// domain through the node, so ads.example is resolved there.
		{mac: "02:42:ac:1f:32:0b", server: "dns-via-node-1"},
		{src: "192.168.1.0/24", server: "dns-via-node-3", suffix: "example.org"},
	}
	if len(doc.DNS.Rules) != len(dwant) {
		t.Fatalf("dns rules = %+v", doc.DNS.Rules)
	}
	for i, w := range dwant {
		r := doc.DNS.Rules[i]
		if !slices.Equal(r.Inbound, []string{tunTag}) || strings.Join(r.SourceIPCIDR, ",") != w.src ||
			strings.Join(r.SourceMACAddress, ",") != w.mac || r.Server != w.server || r.Action != "route" ||
			strings.Join(r.DomainSuffix, ",") != w.suffix || strings.Join(r.Domain, ",") != w.domain {
			t.Errorf("dns rule %d = %+v, want %+v", i, r, w)
		}
	}
	if doc.DNS.Final != "dns-direct" {
		t.Fatalf("dns final = %q", doc.DNS.Final)
	}
}

func TestGatewayBlockPolicyAndRefs(t *testing.T) {
	in := gwInput()
	in.Settings.Gateway.UnknownPolicy = model.UnknownBlock
	in.Settings.Gateway.UnknownOutbound = model.NodeRef(6) // ignored under block
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	n := len(doc.Route.Rules)
	if r := doc.Route.Rules[n-2]; r.Action != "reject" || !slices.Equal(r.SourceIPCIDR, []string{"192.168.1.0/24"}) {
		t.Fatalf("unknown layer under block = %+v", r)
	}
	if r := doc.Route.Rules[n-1]; r.Action != "route" || r.Outbound != "direct" || len(r.SourceIPCIDR) != 0 {
		t.Fatalf("final = %+v", r)
	}
	for _, r := range doc.DNS.Rules {
		if slices.Equal(r.SourceIPCIDR, []string{"192.168.1.0/24"}) {
			t.Fatalf("dns rule for unknown layer under block: %+v", r)
		}
	}

	// A disabled node referenced only by the unknown outbound is emitted.
	in = gwInput()
	in.Settings.Gateway.UnknownOutbound = model.NodeRef(5)
	in.Settings.Gateway.RemoteDNS = "https://dns.google/dns-query"
	doc, out = compileDoc(t, in)
	gwSingboxCheck(t, out)
	if !strings.Contains(string(out), `"tag": "node-5"`) {
		t.Fatal("node-5 (unknownOutbound) not emitted")
	}
	var srv *sbDNSServer
	for i := range doc.DNS.Servers {
		if doc.DNS.Servers[i].Tag == "dns-via-node-5" {
			srv = &doc.DNS.Servers[i]
		}
	}
	if srv == nil || srv.Type != "https" || srv.Server != "dns.google" || srv.DomainResolver != "dns-direct" || srv.Detour != "node-5" {
		t.Fatalf("dns-via-node-5 = %+v", srv)
	}

	// No MAC devices → no find_neighbor; geosite in gateway rules → rule-set.
	in = gwInput()
	in.Devices = in.Devices[:5]
	in.GlobalRules = []model.Rule{rule("direct", model.RuleMatch{Geosite: []string{"gw-only"}})}
	doc, _ = compileDoc(t, in)
	if doc.Route.FindNeighbor {
		t.Fatal("find_neighbor without MAC rules")
	}
	found := false
	for _, rs := range doc.Route.RuleSet {
		found = found || rs.Tag == "geosite-gw-only"
	}
	if !found {
		t.Fatal("geosite used by gateway rules not in rule_set")
	}
}

func TestGatewayValidation(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Input)
		want string
	}{
		{"routing_mark", func(in *Input) {
			in.Nodes[6].Outbound = json.RawMessage(`{"type":"socks","server":"10.0.0.9","server_port":1080,"routing_mark":255}`)
		}, "旁路由模式下不能使用 routing_mark"},
		{"tun address", func(in *Input) { in.Settings.Gateway.TunAddress = "198.18.0.1/16" }, "tun 地址"},
		{"remote dns udp", func(in *Input) { in.Settings.Gateway.RemoteDNS = "udp://1.1.1.1" }, "远程 DNS"},
		{"policy", func(in *Input) { in.Settings.Gateway.UnknownPolicy = "maybe" }, "未知设备策略"},
		{"unknown outbound", func(in *Input) { in.Settings.Gateway.UnknownOutbound = model.NodeRef(99) }, "未知设备默认出口"},
		{"bad source ip", func(in *Input) { in.Devices[4].SourceIPs = []string{"127.0.0.1"} }, "不能用于识别设备"},
		{"bad mac", func(in *Input) { in.Devices[5].SourceMACs = []string{"ff:ff:ff:ff:ff:ff"} }, "组播/广播"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := gwInput()
			c.mut(&in)
			_, err := Compile(in)
			var ve *ValidationError
			if !errors.As(err, &ve) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
	// routing_mark is fine while inactive (v0.4 behaviour).
	in := gwInput()
	in.Gateway.Active = false
	in.Nodes[6].Outbound = json.RawMessage(`{"type":"socks","server":"10.0.0.9","server_port":1080,"routing_mark":255}`)
	if _, err := Compile(in); err != nil {
		t.Fatalf("inactive routing_mark: %v", err)
	}
}

func TestValidateRemoteDNS(t *testing.T) {
	for _, ok := range []string{"", "1.1.1.1", "1.1.1.1:53", "tcp://8.8.8.8", "tls://dns.google", "https://1.1.1.1/dns-query", "https://dns.google/resolve"} {
		if err := ValidateRemoteDNS(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"udp://1.1.1.1", "quic://dns.adguard.com", "tcp://", "tcp://1.1.1.1/x", "bad host!", "tcp://1.1.1.1:99999"} {
		if err := ValidateRemoteDNS(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestGatewayDNSFallback(t *testing.T) {
	in := gwInput()
	in.Gateway = GatewayInput{DNSFallback: "192.168.1.5"}
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Inbounds []map[string]any `json:"inbounds"`
		Route    struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, ib := range cfg.Inbounds {
		if ib["type"] == "tun" {
			t.Fatal("DNS fallback emitted a tun")
		}
		if ib["tag"] == GatewayDNSFallbackTag {
			found = ib["type"] == "direct" && ib["listen"] == "192.168.1.5" && ib["listen_port"] == float64(53)
		}
	}
	if !found {
		t.Fatalf("no DNS fallback inbound: %s", out)
	}
	r0 := cfg.Route.Rules[0]
	if r0["action"] != "hijack-dns" || len(r0["inbound"].([]any)) != 1 || r0["inbound"].([]any)[0] != GatewayDNSFallbackTag || len(r0) != 2 {
		t.Fatalf("first rule = %v", r0)
	}
	// Ignored while the tun is active.
	in.Gateway = GatewayInput{Active: true, LANCIDRs: []string{"192.168.1.0/24"}, DNSFallback: "192.168.1.5"}
	if out, err = Compile(in); err != nil || bytes.Contains(out, []byte(GatewayDNSFallbackTag)) {
		t.Fatalf("active + fallback: %v", err)
	}
	for _, bad := range []string{"nope", "0.0.0.0", "127.0.0.1"} {
		in.Gateway = GatewayInput{DNSFallback: bad}
		var ve *ValidationError
		if _, err := Compile(in); !errors.As(err, &ve) {
			t.Errorf("DNSFallback %q: err = %v", bad, err)
		}
	}
}

// v0.9 finding #5: inverted, logical and rule-set rules routed to a node
// must be mirrored into dns.rules (scoped to the device like the route
// rule), or their domains are answered by the polluted local resolver.
func TestGatewayDNSMirrorInvertLogicalRuleSet(t *testing.T) {
	in := gwInput()
	tv := len(in.Devices) - 3
	in.Devices[tv].Rules = []model.Rule{
		rule(model.NodeRef(1), model.RuleMatch{Geosite: []string{"cn"}, Invert: true}),
		rule(model.NodeRef(1), model.RuleMatch{RuleSet: []string{"gfw"}}),
		rule(model.NodeRef(6), model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"and.example"}}, {Protocol: []string{"quic"}}}}}),
		rule(model.NodeRef(6), model.RuleMatch{Invert: true, Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"a.cn"}}, {Geosite: []string{"geolocation-cn"}}}}}),
		// Nothing domain-shaped left: never mirrored.
		rule(model.NodeRef(3), model.RuleMatch{DomainSuffix: []string{"skip1.example"}, Port: []int{443}, Invert: true}),
		rule(model.NodeRef(3), model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"skip2.example"}}, {Network: "udp"}}}}),
	}
	in.Settings.RuleSets = append(in.Settings.RuleSets, model.UserRuleSet{Name: "gfw", Kind: "inline",
		Rules: []model.RuleMatch{{DomainSuffix: []string{"google.com"}}, {IPCIDR: []string{"8.8.8.0/24"}}}})
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	singboxCheckClean(t, out)

	tvSrc := []string{"192.168.1.10/32", "192.168.1.64/28"}
	wrapped := func(srv string, pred func(sbDNSRule) bool) bool {
		for _, d := range doc.DNS.Rules {
			if d.Type == "logical" && d.Mode == "and" && len(d.Rules) == 2 && d.Action == "route" && d.Server == srv &&
				len(d.Inbound) == 0 && slices.Equal(d.Rules[0].Inbound, []string{tunTag}) &&
				slices.Equal(d.Rules[0].SourceIPCIDR, tvSrc) && !d.Rules[0].Invert && pred(d.Rules[1]) {
				return true
			}
		}
		return false
	}
	if !wrapped("dns-via-node-1", func(r sbDNSRule) bool { return r.Invert && slices.Equal(r.RuleSet, []string{"geosite-cn"}) }) {
		t.Errorf("inverted geosite not mirrored: %+v", doc.DNS.Rules)
	}
	if !wrapped("dns-via-node-1", func(r sbDNSRule) bool { return !r.Invert && slices.Equal(r.RuleSet, []string{UserRuleSetTag("gfw")}) }) {
		t.Errorf("rule-set rule not mirrored: %+v", doc.DNS.Rules)
	}
	if !wrapped("dns-via-node-6", func(r sbDNSRule) bool { return r.Type == "" && slices.Equal(r.DomainSuffix, []string{"and.example"}) }) {
		t.Errorf("logical AND (protocol dropped) not mirrored: %+v", doc.DNS.Rules)
	}
	if !wrapped("dns-via-node-6", func(r sbDNSRule) bool {
		return r.Type == "logical" && r.Mode == "or" && r.Invert && len(r.Rules) == 2 &&
			slices.Equal(r.Rules[0].DomainSuffix, []string{"a.cn"}) && slices.Equal(r.Rules[1].RuleSet, []string{"geosite-geolocation-cn"})
	}) {
		t.Errorf("inverted logical OR not mirrored: %+v", doc.DNS.Rules)
	}
	js, _ := json.Marshal(doc.DNS.Rules)
	for _, never := range []string{"skip1.example", "skip2.example"} {
		if strings.Contains(string(js), never) {
			t.Errorf("%s mirrored although nothing domain-shaped is left: %s", never, js)
		}
	}
	// The plain-rule mirror keeps the pre-v0.9 merged shape.
	in = gwInput()
	doc, _ = compileDoc(t, in)
	if d := doc.DNS.Rules[0]; d.Type != "" || !slices.Equal(d.DomainSuffix, []string{"example.com"}) || !slices.Equal(d.Inbound, []string{tunTag}) {
		t.Fatalf("plain mirror shape changed: %+v", d)
	}
}

// A direct / block rule with a v0.9 condition that cannot be known at
// query time must not get an over-wide dns-direct mirror that shadows a
// later node rule for the same domain ("block QUIC, then proxy the site").
func TestGatewayDNSMirrorDirectNoShadow(t *testing.T) {
	in := gwInput()
	tv := len(in.Devices) - 3
	in.Devices[tv].Rules = []model.Rule{
		rule("block", model.RuleMatch{DomainSuffix: []string{"shadow.example"}, Protocol: []string{"quic"}}),
		rule("direct", model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"shadow.example"}}, {Network: "udp"}}}}),
		rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"shadow.example"}}),
	}
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	for _, d := range doc.DNS.Rules {
		js, _ := json.Marshal(d)
		if strings.Contains(string(js), "shadow.example") {
			if d.Server != "dns-via-node-1" {
				t.Fatalf("shadow.example resolved by %s before the node rule: %s", d.Server, js)
			}
			return
		}
	}
	t.Fatalf("node rule not mirrored: %+v", doc.DNS.Rules)
}
