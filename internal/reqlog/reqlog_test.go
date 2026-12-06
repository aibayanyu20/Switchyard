package reqlog

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func feed(t *testing.T, p *Parser, lines ...string) []Event {
	t.Helper()
	var out []Event
	for _, l := range lines {
		if e, ok := p.Feed(time.Unix(1000, 0), l); ok {
			out = append(out, e)
		}
	}
	return out
}

func TestParser(t *testing.T) {
	const tun = "inbound=in-tun source_ip_cidr=10.10.10.98/32"
	open := func(id, dst string) []string {
		return []string{
			"[" + id + " 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:50000",
			"[" + id + " 0ms] inbound/tun[in-tun]: inbound connection to " + dst,
			"[" + id + " 0ms] router: match[0] inbound=in-tun => sniff",
		}
	}
	for _, c := range []struct {
		name  string
		lines []string
		want  string // kind|user|ruleNet|mac|source|host|ip|port|net|outbound|error
	}{
		{"unmatched", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: sniffed protocol: tls, domain: WWW.Example.com, client: chromium",
			"[1 2ms] router: match[9] "+tun+" => route(node-3)"),
			"unmatched||10.10.10.98/32||10.10.10.98|www.example.com|93.184.216.34|443|tcp|node-3|"},
		{"a rule matched", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: sniffed protocol: tls, domain: www.example.com",
			"[1 2ms] router: match[4] inbound=in-tun source_ip_cidr=10.10.10.98/32 && rule_set=user-builtin-cn => route(direct)"), ""},
		{"then it fails", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: found reverse mapped domain: www.example.com",
			"[1 2ms] router: match[4] inbound=in-tun source_ip_cidr=10.10.10.98/32 && rule_set=[user-builtin-cn user-x] => route(direct)",
			"[1 5.00s] connection: open connection to 93.184.216.34:443 using outbound/direct[direct]: dial tcp 93.184.216.34:443: i/o timeout"),
			"failed||10.10.10.98/32||10.10.10.98|www.example.com|93.184.216.34|443|tcp|direct|dial tcp 93.184.216.34:443: i/o timeout"},
		{"the client gave up", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: match[4] "+tun+" domain=a.com => route(direct)",
			"[1 5.00s] connection: open connection to 93.184.216.34:443 using outbound/direct[direct]: context canceled"), ""},
		{"blocked", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: sniffed protocol: tls, domain: ads.example.com",
			"[1 2ms] router: match[4] inbound=in-tun source_ip_cidr=10.10.10.98/32 && rule_set=user-builtin-ads => reject(drop)"),
			"blocked||10.10.10.98/32||10.10.10.98|ads.example.com|93.184.216.34|443|tcp|block|"},
		{"a blocked port is not about the site", append(open("1", "93.184.216.34:25"),
			"[1 2ms] router: match[4] inbound=in-tun port=[25 465 587] source_ip_cidr=10.10.10.98/32 => reject"), ""},
		{"blocked QUIC is tried again over TCP", []string{
			"[2 0ms] router: sniffed packet protocol: quic, domain: youtube.com, client: safari",
			"[2 0ms] router: pre-match[4] inbound=in-tun protocol=quic domain_suffix=youtube.com source_ip_cidr=10.10.10.98/32 => reject"}, ""},
		{"blocked before the connection", []string{
			"[2 0ms] router: sniffed packet protocol: quic, domain: ads.example.com, client: safari",
			"[2 0ms] router: pre-match[4] inbound=in-tun source_mac_address=aa:bb:cc:dd:ee:ff && domain_suffix=example.com => reject"},
			"blocked|||aa:bb:cc:dd:ee:ff||ads.example.com||0|udp|block|"},
		{"the default blocks", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: sniffed protocol: tls, domain: www.example.com",
			"[1 2ms] router: match[9] "+tun+" => reject"),
			"unmatched||10.10.10.98/32||10.10.10.98|www.example.com|93.184.216.34|443|tcp|block|"},
		{"proxy user", []string{
			"[3 0ms] inbound/mixed[in-proxy]: inbound connection from 10.10.10.5:49741",
			"[3 1ms] inbound/mixed[in-proxy]: [dev-01] inbound connection to example.org:8443",
			"[3 4ms] router: match[3] auth_user=dev-01 => route(fo-12)"},
			"unmatched|dev-01|||10.10.10.5|example.org||8443|tcp|fo-12|"},
		{"several addresses", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: match[9] inbound=in-tun source_ip_cidr=[10.10.10.96/28 10.10.10.5/32 10.10.10.6/32...] => route(node-3)"),
			"unmatched||10.10.10.96/28||10.10.10.98||93.184.216.34|443|tcp|node-3|"},
		{"pre-match is not the answer yet", []string{
			"[4 0ms] router: pre-match[9] " + tun + " => route(node-3)"}, ""},
		{"forwarded flow", []string{
			"[4 0ms] router: sniffed packet protocol: quic, domain: example.com",
			"[4 0ms] router: pre-match[9] " + tun + " => route(direct)",
			"[4 0ms] router: pre-match: forward udp connection from 10.10.10.98 to 93.184.216.34 via outbound/direct[direct]"},
			"unmatched||10.10.10.98/32||10.10.10.98|example.com|93.184.216.34|0|udp|direct|"},
		{"DNS is not a request", []string{
			"[5 0ms] inbound/tun[in-tun]: inbound packet connection from 10.10.10.98:5353",
			"[5 0ms] inbound/tun[in-tun]: inbound packet connection to 8.8.8.8:53",
			"[5 0ms] router: match[1] inbound=in-tun protocol=dns => hijack-dns"}, ""},
		{"a failed query", []string{
			"[5 0ms] inbound/tun[in-tun]: inbound DNS packet from 10.10.10.98:5353",
			"[5 5.00s] dns: exchange failed for www.example.com. IN A: context deadline exceeded"},
			"failed||||10.10.10.98|www.example.com||0|udp||dns: context deadline exceeded"},
		{"local names and addresses", append(open("1", "192.168.1.5:443"),
			"[1 2ms] router: match[9] "+tun+" => route(node-3)",
			"[6 0ms] inbound/mixed[in-proxy]: [dev-01] inbound connection to nas.lan:443",
			"[6 4ms] router: match[3] auth_user=dev-01 => route(node-3)"), ""},
		{"a name that is not one", append(open("1", "93.184.216.34:443"),
			"[1 2ms] router: sniffed protocol: http, domain: a b;<x>.com",
			"[1 2ms] router: match[9] "+tun+" => route(node-3)"),
			"unmatched||10.10.10.98/32||10.10.10.98||93.184.216.34|443|tcp|node-3|"},
		{"not from a client", []string{"[7 0ms] router: match[9] inbound=in-tun => route(direct)", "started at sy-tun0", "[x] y"}, ""},
	} {
		got := ""
		for _, e := range feed(t, NewParser(), c.lines...) {
			s := func(v interface {
				IsValid() bool
				String() string
			}) string {
				if v.IsValid() {
					return v.String()
				}
				return ""
			}
			got += fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%d|%s|%s|%s", e.Kind, e.User, s(e.RuleNet), e.RuleMAC, s(e.Source), e.Host, s(e.IP), e.Port, e.Network, e.Outbound, e.Error)
		}
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestParserIsBounded(t *testing.T) {
	p := NewParser()
	for i := range 3 * maxConns {
		feed(t, p, fmt.Sprintf("[%d 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:1", i))
	}
	if len(p.conns) > maxConns {
		t.Fatal(len(p.conns))
	}
}

// OnRequest (请求日志) sees every request sing-box decided, while Feed's own
// result (待处理请求) stays what it was.
func TestParserOnRequest(t *testing.T) {
	const tun = "inbound=in-tun source_ip_cidr=10.10.10.98/32"
	var got []string
	p := NewParser()
	p.OnRequest = func(e Event) {
		s := func(v interface {
			IsValid() bool
			String() string
		}) string {
			if v.IsValid() {
				return v.String()
			}
			return ""
		}
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s|%d|%s|%s|%t|%s", e.Kind, e.User, s(e.Source), e.Host, s(e.IP), e.Port, e.Network, e.Outbound, e.Fallback, e.Error))
	}
	pending := feed(t, p,
		// routed to a node by a site rule: logged, not pending
		"[1 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:50000",
		"[1 0ms] inbound/tun[in-tun]: inbound connection to 93.184.216.34:443",
		"[1 0ms] router: match[0] inbound=in-tun => sniff",
		"[1 2ms] router: sniffed protocol: tls, domain: www.example.com, client: chromium",
		"[1 2ms] router: match[4] "+tun+" && rule_set=user-builtin-cn => route(node-3)",
		// the fallback rule: logged and pending (unmatched)
		"[2 0ms] inbound/mixed[in-proxy]: inbound connection from 10.10.10.5:49741",
		"[2 1ms] inbound/mixed[in-proxy]: [dev-01] inbound connection to example.org:8443",
		"[2 4ms] router: match[3] auth_user=dev-01 => route(direct)",
		// then it fails: logged twice
		"[2 5.00s] connection: open connection to example.org:8443 using outbound/direct[direct]: dial tcp: i/o timeout",
		// a blocked port (not pending): logged
		"[3 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:50001",
		"[3 0ms] inbound/tun[in-tun]: inbound connection to 93.184.216.34:25",
		"[3 2ms] router: match[4] inbound=in-tun port=[25 465 587] source_ip_cidr=10.10.10.98/32 => reject",
		// a client that gave up: routed only
		"[4 0ms] inbound/tun[in-tun]: inbound connection to 10.10.10.1:443",
		"[4 2ms] router: match[9] "+tun+" => route(direct)",
		"[4 5.00s] connection: open connection to 10.10.10.1:443 using outbound/direct[direct]: context canceled",
		// a forwarded UDP flow
		"[5 0ms] router: sniffed packet protocol: quic, domain: example.com",
		"[5 0ms] router: pre-match[9] "+tun+" => route(direct)",
		"[5 0ms] router: pre-match: forward udp connection from 10.10.10.98 to 93.184.216.34 via outbound/direct[direct]",
		// DNS is not a request; neither is a line without a destination
		"[6 0ms] inbound/tun[in-tun]: inbound packet connection to 8.8.8.8:53",
		"[6 0ms] router: match[1] inbound=in-tun protocol=dns => hijack-dns",
		"[7 0ms] router: match[9] inbound=in-tun => route(direct)",
	)
	want := []string{
		"routed||10.10.10.98|www.example.com|93.184.216.34|443|tcp|node-3|false|",
		"routed|dev-01|10.10.10.5|example.org||8443|tcp|direct|true|",
		"failed|dev-01|10.10.10.5|example.org||8443|tcp|direct|true|dial tcp: i/o timeout",
		"blocked||10.10.10.98||93.184.216.34|25|tcp|block|false|",
		"routed||||10.10.10.1|443|tcp|direct|true|",
		"routed||10.10.10.98|example.com|93.184.216.34|0|udp|direct|true|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logged:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var kinds []string
	for _, e := range pending {
		kinds = append(kinds, string(e.Kind)+" "+e.Host)
	}
	// the same as without OnRequest
	if g := strings.Join(kinds, ", "); g != "unmatched example.org, failed example.org, unmatched example.com" {
		t.Fatalf("pending: %s", g)
	}
}

// The proxy user and the inbound type of the inbound lines reach the event
// (请求日志 attributes a request by them when the rule names nobody, like
// the panel's own loopback guard); Feed's result does not use them.
func TestParserInboundUser(t *testing.T) {
	var got []string
	p := NewParser()
	p.OnRequest = func(e Event) {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s", e.Kind, e.User, e.InboundUser, e.Inbound, e.Host))
	}
	feed(t, p,
		"[1 0ms] inbound/mixed[in-proxy]: inbound connection from 127.0.0.1:50000",
		"[1 0ms] inbound/mixed[in-proxy]: [pc] inbound connection to localhost:57106",
		"[1 1ms] router: match[0] inbound=[in-proxy] domain=[localhost] domain_suffix=[.localhost] ip_cidr=[127.0.0.0/8 ::1/128] => reject",
		"[2 0ms] inbound/mixed[in-proxy]: inbound connection from 127.0.0.1:50001",
		"[2 0ms] inbound/mixed[in-proxy]: [phone] inbound connection to sg.example.com:443",
		"[2 1ms] router: match[5] auth_user=phone => route(node-2)",
		"[3 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:50000",
		"[3 0ms] inbound/tun[in-tun]: inbound connection to 93.184.216.34:443",
		"[3 2ms] router: match[9] inbound=in-tun source_ip_cidr=10.10.10.98/32 => route(direct)",
		"[4 0ms] inbound/mixed[in-proxy]: ["+strings.Repeat("u", 80)+"] inbound connection to a.example.com:443",
		"[4 1ms] router: match[5] auth_user=x => route(direct)",
	)
	want := []string{
		"blocked||pc|mixed|localhost",
		"routed|phone|phone|mixed|sg.example.com",
		"routed|||tun|",
		"routed|x||mixed|a.example.com",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
