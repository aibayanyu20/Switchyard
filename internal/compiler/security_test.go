package compiler

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestSelfCIDRs(t *testing.T) {
	cases := []struct {
		listen, clash, want string
	}{
		{"0.0.0.0", "127.0.0.1:9090", "[127.0.0.0/8 ::1/128]"},
		{"::", "", "[127.0.0.0/8 ::1/128]"},
		{"127.0.0.1", "[::1]:9090", "[127.0.0.0/8 ::1/128]"},
		{"192.168.1.5", "127.0.0.1:9090", "[127.0.0.0/8 ::1/128 192.168.1.5/32]"},
		{"192.168.1.5", "192.168.1.5:9090", "[127.0.0.0/8 ::1/128 192.168.1.5/32]"},
		{"fd00::5", "10.0.0.1:9090", "[127.0.0.0/8 ::1/128 fd00::5/128 10.0.0.1/32]"},
		{"::ffff:10.1.1.1", "", "[127.0.0.0/8 ::1/128 10.1.1.1/32]"},
	}
	for _, c := range cases {
		t.Run(c.listen+"|"+c.clash, func(t *testing.T) {
			if got := fmt.Sprint(selfCIDRs(c.listen, c.clash)); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestSelfRejectUsesListenIP(t *testing.T) {
	in := snapshot()
	in.Settings.ProxyListen = "192.168.1.5"
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	r := routeRules(t, out)[0]
	if r["action"] != "reject" || fmt.Sprint(r["ip_cidr"]) != "[127.0.0.0/8 ::1/128 192.168.1.5/32]" {
		t.Fatalf("self-reject = %v", r)
	}
}

// Manual node outbounds go through the linkparse allowlist: tor (runs an
// executable), unknown fields and local-path fields are rejected.
func TestNodeOutboundAllowlist(t *testing.T) {
	cases := []struct {
		name, raw, want string
	}{
		{"tor", `{"type":"tor","executable_path":"/tmp/x.sh","extra_args":["-x"]}`, "不支持的 outbound 类型"},
		{"direct", `{"type":"direct","server":"a"}`, "不支持的 outbound 类型"},
		{"selector", `{"type":"selector","outbounds":["direct"]}`, "不支持的 outbound 类型"},
		{"unknown field", `{"type":"socks","server":"a","server_port":1,"foo":1}`, "foo"},
		{"ssh key path", `{"type":"ssh","server":"a","server_port":22,"private_key_path":"/etc/x"}`, "private_key_path"},
		{"tls path", `{"type":"trojan","server":"a","server_port":443,"password":"p","tls":{"enabled":true,"certificate_path":"/x"}}`, "certificate_path"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := snapshot()
			in.Nodes = append(in.Nodes, node(99, true, c.raw))
			_, err := Compile(in)
			var ve *ValidationError
			if !errors.As(err, &ve) || !strings.Contains(err.Error(), "#99") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want validation error mentioning #99 and %q", err, c.want)
			}
		})
	}
}

func TestExplainLoopback(t *testing.T) {
	d := model.Device{Username: "u", Password: "p", Enabled: true, DefaultOutbound: "direct",
		Rules: []model.Rule{rule("direct", model.RuleMatch{IPCIDR: []string{"0.0.0.0/0", "::/0"}, Domain: []string{"localhost"}})}}
	cases := []struct {
		target string
		block  bool
	}{
		{"127.0.0.1:8080", true},
		{"127.9.9.9", true},
		{"[::1]:9090", true},
		{"localhost:80", true},
		{"api.localhost", true},
		{"http://LOCALHOST/x", true},
		{"10.0.0.1", false},
		{"notlocalhost.com", false},
	}
	for _, c := range cases {
		t.Run(c.target, func(t *testing.T) {
			r := Explain(d, nil, nil, c.target)
			if c.block {
				if r.RuleIndex != -1 || r.Outbound != model.OutboundBlock || !strings.Contains(r.Reason, "回环") {
					t.Fatalf("got %+v, want self-block", r)
				}
			} else if r.Outbound == model.OutboundBlock {
				t.Fatalf("got %+v, want not blocked", r)
			}
		})
	}
}
