package reqlog

import (
	"fmt"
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
