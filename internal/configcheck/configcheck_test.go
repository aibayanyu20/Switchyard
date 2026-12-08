package configcheck

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

func ip(n int) *int { return &n }

func i64(n int64) *int64 { return &n }

func node(id int64, name string) model.Node {
	return model.Node{ID: id, Name: name, Enabled: true, Protocol: "vless", Server: "1.2.3." + string(rune('0'+id)), Port: 443,
		Outbound:  json.RawMessage(`{"type":"vless","server":"1.2.3.4","server_port":443,"uuid":"b831381d-6324-4d53-ad4f-8cda48b30811"}`),
		LatencyMs: ip(80), Rules: []model.Rule{}}
}

func rule(id int64, out model.OutboundRef, m model.RuleMatch) model.Rule {
	return model.Rule{ID: id, Enabled: true, Match: m, Outbound: out}
}

func proxyDevice(id int64, def model.OutboundRef, rules ...model.Rule) model.Device {
	return model.Device{ID: id, Name: "dev" + string(rune('0'+id)), Access: model.AccessSOCKS5, Username: "u" + string(rune('a'+id)),
		Password: "secret-pw", DefaultOutbound: def, Enabled: true, Rules: rules, InheritGlobalRules: true, InheritNodeRules: true,
		BackupOutbounds: []model.OutboundRef{}, SourceIPs: []string{}, SourceMACs: []string{}}
}

func gwDevice(id int64, def model.OutboundRef, rules ...model.Rule) model.Device {
	d := proxyDevice(id, def, rules...)
	d.Access = model.AccessGateway
	d.SourceIPs = []string{"192.168.1." + string(rune('0'+id))}
	return d
}

// cleanInput is a typical, healthy configuration.
func cleanInput() Input {
	st := model.DefaultSettings()
	return Input{
		Settings: st,
		Nodes:    []model.Node{node(1, "香港"), node(2, "日本")},
		Devices: []model.Device{
			proxyDevice(1, model.NodeRef(1),
				rule(11, model.OutboundDirect, model.RuleMatch{Geosite: []string{"cn"}}),
				rule(12, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"openai.com"}})),
		},
		GlobalRules: []model.Rule{rule(21, model.OutboundBlock, model.RuleMatch{Geosite: []string{"category-ads-all"}})},
		Profiles: []Profile{profile(model.RuleProfile{ID: 1, Name: "默认（国内直连）", GeoIPNoResolve: true, FinalTarget: "proxy",
			Rules: []model.ProfileRule{
				{ID: 1, Enabled: true, Match: model.RuleMatch{IPIsPrivate: true}, Target: "direct"},
				{ID: 2, Enabled: true, Match: model.RuleMatch{Geosite: []string{"category-ads-all"}}, Target: "block"},
				{ID: 3, Enabled: true, Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: "direct"},
				{ID: 4, Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"},
			}})},
	}
}

func profile(p model.RuleProfile) Profile {
	mi := subscribe.MergeInput{KeepIndex: true, Final: p.FinalTarget}
	for i, r := range p.Rules {
		if r.Enabled {
			mi.Profile = append(mi.Profile, subscribe.Rule{Index: i, Match: r.Match, Target: r.Target})
		}
	}
	rules, final := subscribe.Merge(mi)
	return Profile{Profile: p, Rules: rules, Final: final}
}

// withGateway turns the gateway on (active) and compiles the config the
// DNS mirror check reads.
func withGateway(t *testing.T, in Input) Input {
	t.Helper()
	in.Settings.Gateway.Enabled = true
	in.Gateway = GatewayState{Active: true, LANCIDRs: []string{"192.168.1.0/24"}}
	cfg, err := compiler.Compile(compiler.Input{Settings: in.Settings, Nodes: in.Nodes, Devices: in.Devices, GlobalRules: in.GlobalRules,
		Relays: in.Relays, ClashAPIListen: "127.0.0.1:9090", Gateway: compiler.GatewayInput{Active: true, LANCIDRs: in.Gateway.LANCIDRs}})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	in.GatewayConfig = cfg
	return in
}

func byKind(fs []Finding, kind string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func serious(fs []Finding) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Severity != Info {
			out = append(out, f)
		}
	}
	return out
}

func TestCleanConfigHasNoProblems(t *testing.T) {
	in := cleanInput()
	if fs := serious(Run(in)); len(fs) != 0 {
		t.Fatalf("proxy only: %+v", fs)
	}
	in.Devices = append(in.Devices, gwDevice(2, model.NodeRef(1),
		rule(31, model.OutboundDirect, model.RuleMatch{Geosite: []string{"cn"}}),
		rule(32, model.OutboundDirect, model.RuleMatch{IPIsPrivate: true}),
		rule(33, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"google.com"}})))
	in = withGateway(t, in)
	fs := Run(in)
	if s := serious(fs); len(s) != 0 {
		t.Fatalf("with gateway: %+v", s)
	}
	// the only notes: QuanX (IP rules), plain local DNS
	for _, f := range fs {
		if f.Kind != KindSubGeoIPResolve && f.Kind != KindDNSDirectPlain {
			t.Errorf("unexpected note %s: %s", f.Kind, f.Title)
		}
		if f.ID == "" || f.Title == "" || f.Detail == "" || f.Fix == "" || f.Rules == nil {
			t.Errorf("incomplete %+v", f)
		}
	}
	if fs[0].Severity != Info {
		t.Fatal("sorted")
	}
}

type tcase struct {
	name string
	edit func(t *testing.T, in *Input)
	kind string
	sev  string // "" = the kind must not be reported
	n    int    // expected count (0 = at least one when sev != "")
}

func runCases(t *testing.T, cases []tcase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := cleanInput()
			c.edit(t, &in)
			got := byKind(Run(in), c.kind)
			if c.sev == "" {
				if len(got) != 0 {
					t.Fatalf("want no %s, got %+v", c.kind, got)
				}
				return
			}
			if len(got) == 0 || (c.n > 0 && len(got) != c.n) {
				t.Fatalf("want %d × %s, got %+v", c.n, c.kind, got)
			}
			for _, f := range got {
				if f.Severity != c.sev {
					t.Fatalf("severity %s want %s: %+v", f.Severity, c.sev, f)
				}
				if f.Title == "" || f.Detail == "" || f.Fix == "" || !strings.HasPrefix(f.ID, c.kind+":") {
					t.Fatalf("wording / id: %+v", f)
				}
			}
		})
	}
}

func addDeviceRule(in *Input, r model.Rule) { in.Devices[0].Rules = append(in.Devices[0].Rules, r) }

func TestConflictChecks(t *testing.T) {
	runCases(t, []tcase{
		{"catchall", func(t *testing.T, in *Input) {
			in.Devices[0].Rules = slices.Insert(in.Devices[0].Rules, 0, rule(9, model.NodeRef(2), model.RuleMatch{PortRange: []string{"1:65535"}}))
		}, "catchall", Warn, 1},
		{"catchall last, same as default", func(t *testing.T, in *Input) {
			in.GlobalRules = nil
			addDeviceRule(in, rule(9, model.NodeRef(1), model.RuleMatch{PortRange: []string{"1:65535"}}))
		}, "catchall", Info, 1},
		{"tcp only", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.NodeRef(1), model.RuleMatch{Network: "tcp"}))
		}, "catchall", Info, 1},
		{"geosite duplicate, other exit", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.NodeRef(1), model.RuleMatch{Geosite: []string{"cn"}}))
		}, "duplicate", Warn, 1},
		{"same exit duplicate is a note", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.OutboundDirect, model.RuleMatch{Geosite: []string{"cn"}}))
		}, "duplicate", Info, 1},
		{"ip only on proxy, other exit", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.NodeRef(2), model.RuleMatch{GeoIP: []string{"jp"}}))
		}, "ip_only_proxy", Warn, 1},
		{"ip only paired with geosite", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.OutboundDirect, model.RuleMatch{GeoIP: []string{"cn"}}))
		}, "ip_only_proxy", Info, 1},
		{"private ip on proxy", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.OutboundDirect, model.RuleMatch{IPIsPrivate: true}))
		}, "ip_only_proxy", Info, 1},
		{"inverted", func(t *testing.T, in *Input) {
			addDeviceRule(in, rule(9, model.OutboundDirect, model.RuleMatch{Invert: true, Geosite: []string{"google"}}))
		}, "invert_broad", Info, 1},
		{"ip before domain (gateway)", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.NodeRef(1),
				rule(9, model.OutboundDirect, model.RuleMatch{GeoIP: []string{"cn"}}),
				rule(10, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"openai.com"}}))
			*in = withGateway(t, *in)
		}, "ip_before_domain", Info, 1},
		{"no ip_before_domain on proxy", func(t *testing.T, in *Input) {
			in.Devices[0].Rules = []model.Rule{rule(9, model.OutboundDirect, model.RuleMatch{GeoIP: []string{"cn"}}),
				rule(10, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"openai.com"}})}
		}, "ip_before_domain", "", 0},
	})
}

// A global-rule conflict is reported once, not for every device.
func TestGlobalDedupe(t *testing.T) {
	in := cleanInput()
	in.GlobalRules = append(in.GlobalRules, rule(22, model.OutboundDirect, model.RuleMatch{Geosite: []string{"category-ads-all"}}))
	in.Devices = append(in.Devices, proxyDevice(2, model.OutboundDirect), proxyDevice(3, model.OutboundDirect))
	got := byKind(Run(in), "duplicate")
	if len(got) != 1 || got[0].Scope.Type != ScopeGlobal || got[0].Severity != Warn {
		t.Fatalf("%+v", got)
	}
	// the device's own check still has it
	if d := byKind(ForDevice(in, 2), "duplicate"); len(d) != 1 || d[0].Scope.Type != ScopeDevice {
		t.Fatalf("device: %+v", d)
	}
}

func TestExitChecks(t *testing.T) {
	runCases(t, []tcase{
		{"disabled exit", func(t *testing.T, in *Input) {
			in.Nodes[1].Enabled = false
			addDeviceRule(in, rule(9, model.NodeRef(2), model.RuleMatch{Domain: []string{"x.com"}}))
		}, KindExitDisabled, Warn, 1}, // both device rules in one finding
		{"removed exit", func(t *testing.T, in *Input) {
			in.Nodes[1].ExtRemoved, in.Nodes[1].ExtSubID, in.Nodes[1].ExtSubName = true, i64(5), "机场"
		}, KindExitRemoved, Danger, 1},
		{"dead exit", func(t *testing.T, in *Input) {
			in.Nodes[0].LatencyMs = ip(-1)
		}, KindExitDead, Danger, 1},
		{"dead exit with backups is fine", func(t *testing.T, in *Input) {
			in.Nodes[0].LatencyMs = ip(-1)
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
		}, KindExitDead, "", 0},
		{"dead relay of a node", func(t *testing.T, in *Input) {
			in.Relays = []model.Relay{{ID: 7, Name: "中转", Status: model.RelayUnreachable, Enabled: true}}
			in.Nodes[1].RelayID = i64(7)
		}, KindExitDead, Danger, 1},
		{"relay ready", func(t *testing.T, in *Input) {
			in.Relays = []model.Relay{{ID: 7, Name: "中转", Status: model.RelayReady, Enabled: true}}
			in.Nodes[1].RelayID = i64(7)
		}, KindExitDead, "", 0},
		{"group all down", func(t *testing.T, in *Input) {
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
			in.Failover = []GroupState{{Members: []model.OutboundRef{model.NodeRef(1), model.NodeRef(2)}, AllDown: true}}
		}, KindGroupAllDown, Danger, 1},
		{"group up", func(t *testing.T, in *Input) {
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
			in.Failover = []GroupState{{Members: []model.OutboundRef{model.NodeRef(1), model.NodeRef(2)}}}
		}, KindGroupAllDown, "", 0},
		{"backup disabled", func(t *testing.T, in *Input) {
			in.Nodes = append(in.Nodes, node(3, "美国"))
			in.Nodes[2].Enabled = false
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(3)}
		}, KindBackupDisabled, Info, 1},
	})
}

func TestFailoverChecks(t *testing.T) {
	runCases(t, []tcase{
		{"node rules follow the primary", func(t *testing.T, in *Input) {
			in.Nodes[0].Rules = []model.Rule{rule(41, model.NodeRef(1), model.RuleMatch{Domain: []string{"a.com"}})}
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
		}, KindFailoverLayer, Warn, 1},
		{"node rule with backups", func(t *testing.T, in *Input) {
			r := rule(41, model.NodeRef(1), model.RuleMatch{Domain: []string{"a.com"}})
			r.Backups = []model.OutboundRef{model.NodeRef(2)}
			in.Nodes[0].Rules = []model.Rule{r}
			in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
		}, KindFailoverLayer, "", 0},
		{"no backups: nothing to say", func(t *testing.T, in *Input) {
			in.Nodes[0].Rules = []model.Rule{rule(41, model.NodeRef(1), model.RuleMatch{Domain: []string{"a.com"}})}
		}, KindFailoverLayer, "", 0},
		{"external rules collapse", func(t *testing.T, in *Input) {
			in.Nodes[0].ExtSubID, in.Nodes[0].ExtSubName = i64(5), "机场"
			in.Nodes[0].ExtRules = []model.Rule{
				{Enabled: true, Match: model.RuleMatch{Domain: []string{"a.com"}}, Outbound: model.NodeRef(1)},
				{Enabled: true, Match: model.RuleMatch{Domain: []string{"b.com"}}, Outbound: model.OutboundDirect},
			}
		}, KindExtTargetCollapse, Info, 1},
		{"global node rule in a profile", func(t *testing.T, in *Input) {
			in.GlobalRules = append(in.GlobalRules, rule(22, model.NodeRef(2), model.RuleMatch{Domain: []string{"a.com"}}))
			p := in.Profiles[0].Profile
			p.InheritGlobal = true
			mi := subscribe.MergeInput{KeepIndex: true, Final: "proxy",
				Post: []subscribe.Rule{{Index: 0, Match: in.GlobalRules[0].Match, Target: "block"}, {Index: 1, Match: in.GlobalRules[1].Match, Target: "proxy"}}}
			rules, final := subscribe.Merge(mi)
			in.Profiles[0] = Profile{Profile: p, Rules: rules, Final: final}
		}, KindGlobalCollapsed, Info, 1},
	})
}

func TestDNSChecks(t *testing.T) {
	leaky := func(nr bool, final string, rules ...model.ProfileRule) func(*testing.T, *Input) {
		return func(t *testing.T, in *Input) {
			in.Profiles = []Profile{profile(model.RuleProfile{ID: 2, Name: "p", GeoIPNoResolve: nr, FinalTarget: final, Rules: rules})}
		}
	}
	geoipCN := model.ProfileRule{ID: 1, Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"}
	lan := model.ProfileRule{ID: 1, Enabled: true, Match: model.RuleMatch{IPCIDR: []string{"10.0.0.0/8"}}, Target: "direct"}
	set := func(n string) model.ProfileRule {
		return model.ProfileRule{ID: 1, Enabled: true, Match: model.RuleMatch{RuleSet: []string{n}}, Target: "direct"}
	}
	runCases(t, []tcase{
		{"sub geoip without no-resolve", leaky(false, "proxy", geoipCN), KindSubGeoIPResolve, Warn, 1},
		{"sub geoip with no-resolve", leaky(true, "proxy", geoipCN), KindSubGeoIPResolve, "", 0},
		{"sub ip rule without no-resolve: quanx only", leaky(false, "proxy", lan), KindSubGeoIPResolve, Info, 1},
		{"sub ip rule, only a domain rule proxied after it", leaky(false, "direct", lan, model.ProfileRule{ID: 2, Enabled: true, Target: "proxy",
			Match: model.RuleMatch{DomainSuffix: []string{"google.com"}}}), KindSubGeoIPResolve, "", 0},
		{"sub rule set with ip ranges", leaky(false, "proxy", set("builtin-lan")), KindSubGeoIPResolve, Info, 1},
		{"sub rule set with ip ranges, no-resolve", leaky(true, "proxy", set("builtin-lan")), KindSubGeoIPResolve, "", 0},
		{"sub rule set without ip ranges", leaky(false, "proxy", set("builtin-cn")), KindSubGeoIPResolve, "", 0},
		{"sub ip rule with no-resolve", leaky(true, "proxy", lan), KindSubGeoIPResolve, "", 0},
		{"sub geoip, nothing proxied after it", leaky(false, "direct", geoipCN), KindSubGeoIPResolve, "", 0},
		{"sub geosite only", leaky(false, "proxy", model.ProfileRule{Enabled: true, Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: "direct"}), KindSubGeoIPResolve, "", 0},
		{"sub geoip in a logical rule leaks even with no-resolve", leaky(true, "proxy", model.ProfileRule{Enabled: true, Target: "direct",
			Match: model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{{GeoIP: []string{"cn"}}, {Port: []int{443}}}}}}),
			KindSubGeoIPResolve, Warn, 1},
		{"gw ip-only node rule, direct fallback", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.OutboundDirect, rule(9, model.NodeRef(2), model.RuleMatch{GeoIP: []string{"telegram"}}))
			*in = withGateway(t, *in)
		}, KindGWIPOnlyNode, Warn, 1},
		{"gw ip-only node rule, node fallback", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.NodeRef(1), rule(9, model.NodeRef(2), model.RuleMatch{GeoIP: []string{"telegram"}}))
			*in = withGateway(t, *in)
		}, KindGWIPOnlyNode, "", 0},
		{"proxy device: no gateway dns check", func(t *testing.T, in *Input) {
			in.Devices[0] = proxyDevice(1, model.OutboundDirect, rule(9, model.NodeRef(2), model.RuleMatch{GeoIP: []string{"telegram"}}))
			*in = withGateway(t, *in)
		}, KindGWIPOnlyNode, "", 0},
		{"mirror shadow: fixed by the compiler", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.OutboundDirect,
				rule(9, model.OutboundDirect, model.RuleMatch{DomainSuffix: []string{"google.com"}, Port: []int{443}}),
				rule(10, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"google.com"}}))
			*in = withGateway(t, *in)
		}, KindGWMirrorShadow, "", 0},
		{"mirror shadow in an old config", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.OutboundDirect,
				rule(9, model.OutboundDirect, model.RuleMatch{DomainSuffix: []string{"google.com"}, Port: []int{443}}),
				rule(10, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"google.com"}}))
			*in = withGateway(t, *in)
			in.GatewayConfig = []byte(`{"dns":{"rules":[
				{"inbound":["in-tun"],"source_ip_cidr":["192.168.1.1/32"],"domain_suffix":["google.com"],"action":"route","server":"dns-direct"},
				{"inbound":["in-tun"],"source_ip_cidr":["192.168.1.1/32"],"domain_suffix":["google.com"],"action":"route","server":"dns-via-node-2"}]}}`)
		}, KindGWMirrorShadow, Danger, 1},
		{"ipv6 bypass", func(t *testing.T, in *Input) {
			*in = withGateway(t, *in)
			in.Gateway.IPv6Warn = true
		}, KindGWIPv6Bypass, Danger, 1},
		{"ipv6 with ipv4-only on", func(t *testing.T, in *Input) {
			*in = withGateway(t, *in)
			in.Gateway.IPv6Warn = true
			in.Settings.Gateway.DNSIPv4Only = true
		}, KindGWIPv6Bypass, Info, 1},
		{"no ipv6", func(t *testing.T, in *Input) { *in = withGateway(t, *in) }, KindGWIPv6Bypass, "", 0},
		{"remote dns hostname", func(t *testing.T, in *Input) {
			*in = withGateway(t, *in)
			in.Settings.Gateway.RemoteDNS = "https://dns.google/dns-query"
		}, KindGWRemoteHostname, Warn, 1},
		{"kill switch off", func(t *testing.T, in *Input) {
			*in = withGateway(t, *in)
			in.Settings.Gateway.KillSwitch = new(false)
		}, KindKillSwitchOff, Warn, 1},
		{"kill switch off but gateway off", func(t *testing.T, in *Input) {
			in.Settings.Gateway.KillSwitch = new(false)
		}, KindKillSwitchOff, "", 0},
		{"gateway not running", func(t *testing.T, in *Input) {
			*in = withGateway(t, *in)
			in.Gateway.Active = false
		}, KindGWDNSFallback, Info, 1},
		{"plain local dns", func(t *testing.T, in *Input) { *in = withGateway(t, *in) }, KindDNSDirectPlain, Info, 1},
		{"doh local dns", func(t *testing.T, in *Input) {
			in.Settings.DNSDirect = "https://223.5.5.5/dns-query"
			*in = withGateway(t, *in)
		}, KindDNSDirectPlain, "", 0},
		{"local dns public ip", func(t *testing.T, in *Input) {
			in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git.example.com", IPs: []string{"1.2.3.4"}}}
			*in = withGateway(t, *in)
		}, KindGWLocalDNSPublic, Warn, 1},
		{"local dns public ip, gateway not running", func(t *testing.T, in *Input) {
			in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git.example.com", IPs: []string{"1.2.3.4"}}}
			*in = withGateway(t, *in)
			in.Gateway.Active = false
		}, KindGWLocalDNSPublic, Warn, 1},
		{"local dns public ip, gateway off", func(t *testing.T, in *Input) {
			in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git.example.com", IPs: []string{"1.2.3.4"}}}
		}, KindGWLocalDNSPublic, "", 0},
		{"local dns lan ips", func(t *testing.T, in *Input) {
			in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{
				{Domain: "git.example.com", IPs: []string{"10.10.10.107", "192.168.1.2", "172.16.0.1"}},
				{Domain: "*.ts.example.com", IPs: []string{"100.64.1.2"}}}
			*in = withGateway(t, *in)
		}, KindGWLocalDNSPublic, "", 0},
		{"local dns rules shadow nothing", func(t *testing.T, in *Input) {
			in.Devices[0] = gwDevice(1, model.OutboundDirect, rule(10, model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"google.com"}}))
			in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{
				{Domain: "mail.google.com", IPs: []string{"10.0.0.7"}}, {Domain: "*.google.com", IPs: []string{"10.0.0.8"}}}
			*in = withGateway(t, *in)
			if !strings.Contains(string(in.GatewayConfig), `"predefined"`) {
				t.Fatal("no local dns rules compiled")
			}
		}, KindGWMirrorShadow, "", 0},
		{"node hostname in use", func(t *testing.T, in *Input) { in.Nodes[0].Server = "hk.example.com" }, KindDNSNodeHostname, Info, 1},
		{"node hostname unused", func(t *testing.T, in *Input) {
			in.Nodes = append(in.Nodes, node(3, "x"))
			in.Nodes[2].Server = "x.example.com"
		}, KindDNSNodeHostname, "", 0},
		{"chained node hostname", func(t *testing.T, in *Input) {
			in.Nodes[0].Server, in.Nodes[0].RelayID = "hk.example.com", i64(7)
			in.Relays = []model.Relay{{ID: 7, Name: "r", Status: model.RelayReady, Enabled: true}}
		}, KindDNSNodeHostname, "", 0},
	})
}

func TestLocalDNSPublicFinding(t *testing.T) {
	in := cleanInput()
	in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git.example.com", IPs: []string{"192.168.1.2", "1.2.3.4"}}}
	in = withGateway(t, in)
	fs := byKind(Run(in), KindGWLocalDNSPublic)
	if len(fs) != 1 {
		t.Fatalf("%+v", fs)
	}
	f := fs[0]
	if f.Title != "本地解析指向了外网地址" || f.Detail+f.Fix != "「git.example.com」指向的 1.2.3.4 不是局域网地址。如果那台机器在局域网里，改成它的内网 IP（通常 192.168.、10. 或 172.16–31. 开头）；故意的可以忽略。" ||
		f.Action == nil || f.Action.Type != "link" || f.Action.To != "/gateway?tab=dns" || f.Scope.Type != ScopeGateway {
		t.Fatalf("%+v", f)
	}
	// Aggregate: at most 5 listed.
	in.Settings.Gateway.LocalDNS = nil
	for i := range 7 {
		in.Settings.Gateway.LocalDNS = append(in.Settings.Gateway.LocalDNS, model.LocalDNSRecord{Domain: fmt.Sprintf("h%d.example.com", i), IPs: []string{"8.8.8.8"}})
	}
	fs = byKind(Run(in), KindGWLocalDNSPublic)
	if len(fs) != 1 || strings.Count(fs[0].Detail, "指向的") != 5 || !strings.Contains(fs[0].Detail, " 等 7 条不是局域网地址。") {
		t.Fatalf("%+v", fs)
	}
}

// v0.35: the 旁路由 page has tabs; each gateway finding links to the one with its setting.
func TestGatewayFindingLinks(t *testing.T) {
	in := withGateway(t, cleanInput())
	in.Gateway.IPv6Warn = true
	in.Settings.Gateway.DNSIPv4Only = true // the Info variant (the Danger one has a setting action)
	in.Settings.Gateway.RemoteDNS = "https://dns.google/dns-query"
	in.Settings.Gateway.KillSwitch = new(false)
	in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git.example.com", IPs: []string{"1.2.3.4"}}}
	fs := Run(in)
	for kind, want := range map[string]string{
		KindGWIPv6Bypass:     "/gateway?tab=network",
		KindGWRemoteHostname: "/gateway?tab=network",
		KindGWLocalDNSPublic: "/gateway?tab=dns",
		KindKillSwitchOff:    "/gateway",
	} {
		got := byKind(fs, kind)
		if len(got) != 1 || got[0].Action == nil || got[0].Action.Type != "link" || got[0].Action.To != want || got[0].Action.Label != "去旁路由设置" {
			t.Fatalf("%s: %+v", kind, got)
		}
	}
	in.Gateway.Active = false
	if got := byKind(Run(in), KindGWDNSFallback); len(got) != 1 || got[0].Action == nil || got[0].Action.To != "/gateway" {
		t.Fatalf("fallback: %+v", got)
	}
}

func TestSettingActions(t *testing.T) {
	in := cleanInput()
	in.Profiles[0].Profile.GeoIPNoResolve = false
	in = withGateway(t, in)
	in.Gateway.IPv6Warn = true
	fs := Run(in)
	sub := byKind(fs, KindSubGeoIPResolve)
	if len(sub) != 1 || sub[0].Action == nil || sub[0].Action.Type != "setting" || sub[0].Action.Key != ActionProfileGeoIPNoResolve || sub[0].Action.ID != 1 {
		t.Fatalf("profile: %+v", sub)
	}
	v6 := byKind(fs, KindGWIPv6Bypass)
	if len(v6) != 1 || v6[0].Action == nil || v6[0].Action.Key != ActionGatewayDNSIPv4Only {
		t.Fatalf("ipv6: %+v", v6)
	}
	// danger first
	if fs[0].Severity != Danger {
		t.Fatalf("order: %+v", fs[0])
	}
	s := Summarize(fs)
	if s.Danger != 1 || s.Warn != 1 {
		t.Fatalf("summary %+v", s)
	}
}

// MirrorShadows reads the compiled DNS rules, scope by scope.
func TestMirrorShadows(t *testing.T) {
	cfg := []byte(`{"dns":{"rules":[
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.1/32"],"domain_suffix":["google.com"],"server":"dns-direct"},
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.2/32"],"domain":["www.google.com"],"server":"dns-via-node-1"},
		{"type":"logical","mode":"and","rules":[{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.1/32"]},{"domain":["www.google.com"],"rule_set":["geosite-cn"]}],"server":"dns-via-fo-abc"},
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.1/32"],"server":"dns-direct"}]}}`)
	got := MirrorShadows(cfg, nil)
	if len(got) != 1 || len(got["ip:10.0.0.1/32"]) != 1 || got["ip:10.0.0.1/32"][0] != "www.google.com" {
		t.Fatalf("%v", got)
	}
	if MirrorShadows([]byte("nope"), nil) != nil || MirrorShadows(nil, nil) != nil {
		t.Fatal("bad input")
	}
}

func TestGraphDevice(t *testing.T) {
	in := cleanInput()
	in.Nodes[0].Rules = []model.Rule{rule(41, model.OutboundBlock, model.RuleMatch{Domain: []string{"ads.example"}})}
	in.Devices[0].BackupOutbounds = []model.OutboundRef{model.NodeRef(2)}
	in.Devices[0].Rules = append(in.Devices[0].Rules, rule(13, model.NodeRef(1), model.RuleMatch{PortRange: []string{"1:65535"}}),
		rule(14, model.OutboundDirect, model.RuleMatch{Domain: []string{"never.example"}}))
	in.Failover = []GroupState{{Members: []model.OutboundRef{model.NodeRef(1), model.NodeRef(2)}, Active: model.NodeRef(2),
		Health: map[model.OutboundRef]string{model.NodeRef(1): "down", model.NodeRef(2): "up"}}}
	g, ok := Graph(in, GraphDevice, 1)
	if !ok {
		t.Fatal("not found")
	}
	if g.Subject.Kind != "device" || !slices.Equal(g.Subject.Via, []string{"proxy"}) {
		t.Fatalf("subject %+v", g.Subject)
	}
	// device 11 12 13 14, node 41, global 21, default
	if len(g.Rules) != 7 {
		t.Fatalf("rows %+v", g.Rules)
	}
	last := g.Rules[6]
	if last.Layer != "default" || last.N != 7 || !last.Dead || !strings.HasPrefix(last.Exit, "failover:") || len(last.Backups) != 1 {
		t.Fatalf("default row %+v", last)
	}
	if g.Rules[2].Dead || !g.Rules[3].Dead || g.Rules[3].Summary == "" || len(g.Rules[2].Findings) == 0 {
		t.Fatalf("catch-all rows %+v %+v", g.Rules[2], g.Rules[3])
	}
	if d := g.Rules[1].DNS; d == nil || d.Kind != "remote" || d.Leak {
		t.Fatalf("proxy node dns %+v", d)
	}
	if d := g.Rules[0].DNS; d == nil || d.Kind != "direct" {
		t.Fatalf("proxy direct dns %+v", d)
	}
	if g.Rules[4].Layer != "node" || g.Rules[5].Layer != "global" || g.Rules[4].DNS != nil {
		t.Fatalf("layers %+v", g.Rules)
	}
	exits := map[string]GraphExit{}
	for _, e := range g.Exits {
		exits[e.Ref] = e
	}
	fo := exits[last.Exit]
	if fo.Kind != "failover" || len(fo.Members) != 2 || !strings.Contains(fo.Detail, "日本") {
		t.Fatalf("failover exit %+v", fo)
	}
	if exits["node:1"].Health != "down" || exits["node:2"].Health != "ok" || exits["direct"].Kind != "direct" || exits["block"].Kind != "block" {
		t.Fatalf("exits %+v", exits)
	}
	if _, ok := Graph(in, GraphDevice, 99); ok {
		t.Fatal("missing device")
	}
	if _, ok := Graph(in, GraphUnknown, 0); ok {
		t.Fatal("unknown without gateway")
	}
}

func TestGraphGatewayAndUnknown(t *testing.T) {
	in := cleanInput()
	in.Devices = []model.Device{gwDevice(1, model.OutboundDirect,
		rule(9, model.NodeRef(2), model.RuleMatch{GeoIP: []string{"telegram"}}),
		rule(10, model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"openai.com"}}),
		rule(11, model.OutboundDirect, model.RuleMatch{Geosite: []string{"cn"}}))}
	in = withGateway(t, in)
	g, ok := Graph(in, GraphDevice, 1)
	if !ok || !slices.Equal(g.Subject.Via, []string{"gateway"}) {
		t.Fatalf("%+v", g.Subject)
	}
	if d := g.Rules[0].DNS; d == nil || !d.Leak || d.Kind != "direct" {
		t.Fatalf("ip-only node rule dns %+v", d)
	}
	if d := g.Rules[1].DNS; d == nil || d.Leak || d.Kind != "node" || !strings.Contains(d.Label, "1.1.1.1") {
		t.Fatalf("node rule dns %+v", d)
	}
	if d := g.Rules[2].DNS; d == nil || d.Kind != "direct" || d.Leak {
		t.Fatalf("direct rule dns %+v", d)
	}
	u, ok := Graph(in, GraphUnknown, 0)
	if !ok || u.Subject.Kind != "unknown" || len(u.Rules) != 2 || u.Rules[1].Exit != "direct" || u.Rules[1].Link != "/gateway?tab=devices" {
		t.Fatalf("unknown %+v", u)
	}
}

func TestGraphProfile(t *testing.T) {
	in := cleanInput()
	in.Relays = []model.Relay{{ID: 3, Name: "东京", Enabled: true, Status: model.RelayReady, Inbounds: []model.InboundSpec{{Key: "a"}}, DeployedAt: new(in.Nodes[0].CreatedAt)}}
	in.Profiles = []Profile{profile(model.RuleProfile{ID: 2, Name: "p", FinalTarget: "proxy",
		Groups: []model.ProfileGroup{{ID: 1, Name: "AI", Kind: model.GroupKindFallback, Members: []string{"server:3", "auto"}}},
		Rules: []model.ProfileRule{
			{ID: 1, Enabled: true, Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: "direct"},
			{ID: 2, Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"},
			{ID: 3, Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}, Target: "group:1"},
		}})}
	g, ok := Graph(in, GraphProfile, 2)
	if !ok || g.Subject.Kind != "profile" || len(g.Subject.Via) != 0 {
		t.Fatalf("%+v", g.Subject)
	}
	if len(g.Rules) != 4 || g.Rules[3].Layer != "final" || g.Rules[3].Exit != "proxy" {
		t.Fatalf("rows %+v", g.Rules)
	}
	if d := g.Rules[0].DNS; d == nil || d.Kind != "client" || d.Leak {
		t.Fatalf("geosite direct %+v", d)
	}
	if d := g.Rules[2].DNS; d == nil || !d.Leak {
		t.Fatalf("after geoip %+v", d)
	}
	if d := g.Rules[3].DNS; d == nil || !d.Leak {
		t.Fatalf("final %+v", d)
	}
	if len(g.Rules[1].Findings) == 0 {
		t.Fatal("geoip row has the dns finding")
	}
	exits := map[string]GraphExit{}
	for _, e := range g.Exits {
		exits[e.Ref] = e
	}
	if exits["group:1"].Kind != "group" || !slices.Equal(exits["group:1"].Members, []string{"server:3", "auto"}) ||
		exits["server:3"].Kind != "server" || exits["server:3"].Health != "ok" || exits["auto"].Kind != "builtin" ||
		!slices.Contains(exits["proxy"].Members, "server:3") {
		t.Fatalf("exits %+v", exits)
	}
}

func TestRuleSummary(t *testing.T) {
	cases := map[string]model.RuleMatch{
		"访问 a.com、b.com 等 3 个网站时": {Domain: []string{"a.com"}, DomainSuffix: []string{"b.com", "c.com"}},
		"访问 geosite:cn 里的网站时":     {Geosite: []string{"cn"}},
		"目标 IP 属于 geoip:cn 时":     {GeoIP: []string{"cn"}},
		"UDP，端口 443 的流量时":         {Network: "udp", Port: []int{443}},
		"除了访问 x.com之外":            {Invert: true, Domain: []string{"x.com"}},
		"访问 a.com（端口 443）时":       {Domain: []string{"a.com"}, Port: []int{443}},
		"访问 a.com 或者 访问 b.com 时":  {Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{{Domain: []string{"a.com"}}, {Domain: []string{"b.com"}}}}},
	}
	for want, m := range cases {
		if got := RuleSummary(m); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
