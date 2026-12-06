package relay

// Protocol catalog of self-hosted exit servers (v0.9, GET /api/servers/
// catalog) and validation of InboundSpec lists. The L4 sets below were
// checked against the sing-box 1.14.6 source.

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// PortL4 is one listen port and its transports (firewall / security group).
type PortL4 struct {
	Port int  `json:"port"`
	TCP  bool `json:"tcp"`
	UDP  bool `json:"udp"`
}

// CatalogParam describes one user-editable field of an entry.
type CatalogParam struct {
	Field    string   `json:"field"` // InboundSpec JSON field
	Label    string   `json:"label"`
	Options  []string `json:"options,omitempty"`
	Advanced bool     `json:"advanced,omitempty"`
	Help     string   `json:"help,omitempty"`
}

// CatalogEntry is one protocol choice of the wizard.
type CatalogEntry struct {
	ID                string            `json:"id"`
	Protocol          string            `json:"protocol"`
	Label             string            `json:"label"`
	Short             string            `json:"short"`
	Tags              []string          `json:"tags"`
	Reason            string            `json:"reason"`
	Recommended       bool              `json:"recommended"`
	Preselected       bool              `json:"preselected"`
	L4                []string          `json:"l4"`
	ListenUDP         bool              `json:"listenUDP"`
	DefaultPort       int               `json:"defaultPort"` // 0 = random free port 20000–60000
	Preset            model.InboundSpec `json:"preset"`
	Params            []CatalogParam    `json:"params"`
	Danger            bool              `json:"danger"`
	Available         bool              `json:"available"`
	UnavailableReason string            `json:"unavailableReason,omitempty"`
	Shareable         bool              `json:"shareable"`
}

// CatalogUnsupported lists what v0.9 does not offer (wizard footnote).
var CatalogUnsupported = []string{"Hysteria2 端口跳跃", "WireGuard/Tailscale", "SSH 免安装出口"}

// DefaultRealityTarget / DefaultHandshakeSite are the default camouflage sites.
const (
	DefaultRealityTarget = "www.microsoft.com"
	DefaultHandshakeSite = "www.microsoft.com"
)

// RealityTargetChoices are offered in the UI (plus 自定义).
var RealityTargetChoices = []string{"www.microsoft.com", "www.apple.com", "gateway.icloud.com", "www.amazon.com", "addons.mozilla.org"}

var (
	tlsParams = []CatalogParam{{Field: "tlsMode", Label: "证书", Options: []string{"self", "acme"},
		Help: "自动（自签名，推荐）或我有域名（自动申请证书）"},
		{Field: "domain", Label: "域名", Advanced: true}, {Field: "acmeEmail", Label: "邮箱", Advanced: true}}
	portParam = CatalogParam{Field: "port", Label: "端口"}
)

// Catalog returns the entries in display order. naive reports whether the
// naive protocol can be offered (the control plane's sing-box can dial it).
func Catalog(naive bool) []CatalogEntry {
	tcp, udp, both := []string{"tcp"}, []string{"udp"}, []string{"tcp", "udp"}
	e := []CatalogEntry{
		{ID: "vless-reality", Protocol: "vless", Label: "VLESS + Reality", Short: "VLESS Reality",
			Tags: []string{"推荐"}, Recommended: true, Preselected: true, L4: tcp, DefaultPort: 443, Shareable: true,
			Reason: "不需要域名和证书，看起来就像在访问大网站，最难被识别。首选。",
			Preset: model.InboundSpec{Protocol: "vless", Security: "reality", Transport: "tcp", Flow: "xtls-rprx-vision", RealityTarget: DefaultRealityTarget},
			Params: []CatalogParam{portParam, {Field: "realityTarget", Label: "伪装网站", Options: RealityTargetChoices,
				Help: "Reality 会伪装成访问这个网站，选一个服务器能连上的大网站即可。"}}},
		{ID: "hysteria2", Protocol: "hysteria2", Label: "Hysteria2", Short: "Hysteria2",
			Tags: []string{"推荐"}, Recommended: true, Preselected: true, L4: udp, ListenUDP: true, DefaultPort: 443, Shareable: true,
			Reason: "基于 UDP，丢包多、晚高峰时通常最快；部分运营商会限速 UDP，建议和 Reality 一起装。",
			Preset: model.InboundSpec{Protocol: "hysteria2", Security: "tls", TLSMode: "self", Obfs: "salamander"},
			Params: append([]CatalogParam{portParam, {Field: "obfs", Label: "混淆", Options: []string{"salamander", "gecko", ""}, Advanced: true},
				{Field: "masquerade", Label: "伪装网址", Advanced: true}}, tlsParams...)},
		{ID: "ss2022", Protocol: "shadowsocks", Label: "Shadowsocks 2022", Short: "SS2022",
			Tags: []string{"推荐·备用"}, Recommended: true, L4: both, ListenUDP: true, Shareable: true,
			Reason: "最简单最稳，几乎所有客户端都支持，分享链接最干净。",
			Preset: model.InboundSpec{Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm"},
			Params: []CatalogParam{portParam}},
		{ID: "tuic", Protocol: "tuic", Label: "TUIC v5", Short: "TUIC", Tags: []string{}, L4: udp, ListenUDP: true, Shareable: true,
			Reason: "类似 Hysteria2 的 QUIC 协议",
			Preset: model.InboundSpec{Protocol: "tuic", Security: "tls", TLSMode: "self", Congestion: "bbr"},
			Params: append([]CatalogParam{portParam, {Field: "congestion", Label: "拥塞控制", Options: []string{"bbr", "cubic", "new_reno"}, Advanced: true}}, tlsParams...)},
		{ID: "anytls", Protocol: "anytls", Label: "AnyTLS", Short: "AnyTLS", Tags: []string{}, L4: tcp, Shareable: true,
			Reason: "抗流量特征分析",
			Preset: model.InboundSpec{Protocol: "anytls", Security: "tls", TLSMode: "self"},
			Params: append([]CatalogParam{portParam, {Field: "security", Label: "加密方式", Options: []string{"tls", "reality"}},
				{Field: "realityTarget", Label: "伪装网站", Options: RealityTargetChoices, Advanced: true}}, tlsParams...)},
		{ID: "vless", Protocol: "vless", Label: "VLESS（自定义）", Short: "VLESS", Tags: []string{}, L4: tcp, Shareable: true,
			Reason: "可选 Reality / TLS / 不加密 和 ws/grpc/httpupgrade/http 传输；ws 可以套 CDN（需要域名）",
			Preset: model.InboundSpec{Protocol: "vless", Security: "tls", TLSMode: "self", Transport: "ws"},
			Params: append([]CatalogParam{portParam, {Field: "security", Label: "加密方式", Options: []string{"reality", "tls", "none"}},
				{Field: "transport", Label: "传输方式", Options: []string{"tcp", "ws", "grpc", "httpupgrade", "http"}},
				{Field: "flow", Label: "Vision 流控", Options: []string{"", "xtls-rprx-vision"}, Advanced: true},
				{Field: "path", Label: "路径", Advanced: true}, {Field: "serviceName", Label: "gRPC 服务名", Advanced: true},
				{Field: "realityTarget", Label: "伪装网站", Options: RealityTargetChoices, Advanced: true}}, tlsParams...)},
		{ID: "vmess", Protocol: "vmess", Label: "VMess", Short: "VMess", Tags: []string{}, L4: tcp, Shareable: true,
			Reason: "老牌协议，兼容老客户端",
			Preset: model.InboundSpec{Protocol: "vmess", Security: "tls", TLSMode: "self", Transport: "ws"},
			Params: append([]CatalogParam{portParam, {Field: "security", Label: "TLS", Options: []string{"tls", "none"}},
				{Field: "transport", Label: "传输方式", Options: []string{"tcp", "ws", "grpc"}},
				{Field: "path", Label: "路径", Advanced: true}, {Field: "serviceName", Label: "gRPC 服务名", Advanced: true}}, tlsParams...)},
		{ID: "trojan-domain", Protocol: "trojan", Label: "Trojan · 自己的域名", Short: "Trojan", Tags: []string{"推荐给手机"}, L4: tcp, DefaultPort: 443, Shareable: true,
			Reason: "用你自己的域名自动申请正式证书，非 Trojan 访问会看到一个普通网站。Clash、Shadowrocket、Quantumult X 都支持，最适合放进订阅发给手机。",
			Preset: model.InboundSpec{Protocol: "trojan", Security: "tls", TLSMode: "acme", Transport: "tcp", Fallback: FallbackNginx},
			Params: []CatalogParam{portParam, {Field: "domain", Label: "域名", Help: "域名要先解析到这台服务器，并放行 TCP 443"},
				{Field: "acmeEmail", Label: "邮箱", Advanced: true}, {Field: "fallback", Label: "伪装站", Options: []string{"nginx", ""}, Advanced: true,
					Help: "非 Trojan 的访问转给 nginx 伪装站"}}},
		{ID: "trojan", Protocol: "trojan", Label: "Trojan", Short: "Trojan", Tags: []string{}, L4: tcp, Shareable: true,
			Reason: "基于 TLS 的经典协议",
			Preset: model.InboundSpec{Protocol: "trojan", Security: "tls", TLSMode: "self", Transport: "tcp"},
			Params: append([]CatalogParam{portParam, {Field: "transport", Label: "传输方式", Options: []string{"tcp", "ws", "grpc"}},
				{Field: "path", Label: "路径", Advanced: true}, {Field: "serviceName", Label: "gRPC 服务名", Advanced: true}}, tlsParams...)},
		{ID: "shadowsocks", Protocol: "shadowsocks", Label: "Shadowsocks（选择加密方式）", Short: "Shadowsocks", Tags: []string{}, L4: both, ListenUDP: true, Shareable: true,
			Reason: "aes-256-gcm 等经典方式兼容旧客户端",
			Preset: model.InboundSpec{Protocol: "shadowsocks", Method: "2022-blake3-aes-256-gcm"},
			Params: []CatalogParam{portParam, {Field: "method", Label: "加密方式", Options: ShadowsocksMethods,
				Help: "aes-128-gcm / aes-256-gcm / chacha20-ietf-poly1305 / xchacha20-ietf-poly1305 兼容旧客户端"}}},
		{ID: "hysteria", Protocol: "hysteria", Label: "Hysteria v1", Short: "Hysteria", Tags: []string{"旧版"}, L4: udp, ListenUDP: true,
			Reason: "旧版，仅为兼容",
			Preset: model.InboundSpec{Protocol: "hysteria", Security: "tls", TLSMode: "self", Obfs: "on", UpMbps: 100, DownMbps: 100},
			Params: append([]CatalogParam{portParam, {Field: "upMbps", Label: "上行 Mbps", Advanced: true}, {Field: "downMbps", Label: "下行 Mbps", Advanced: true}}, tlsParams...)},
		{ID: "shadowtls", Protocol: "shadowtls", Label: "ShadowTLS v3 + SS2022", Short: "ShadowTLS", Tags: []string{}, L4: tcp,
			Reason: "需要一个真实的大网站做伪装（客户端会校验该网站的真实证书）",
			Preset: model.InboundSpec{Protocol: "shadowtls", HandshakeSite: DefaultHandshakeSite},
			Params: []CatalogParam{portParam, {Field: "handshakeSite", Label: "伪装网站", Options: RealityTargetChoices}}},
		{ID: "naive", Protocol: "naive", Label: "NaiveProxy", Short: "Naive", Tags: []string{}, L4: both, ListenUDP: true,
			Reason: "用 Chrome 网络栈伪装成普通 HTTPS；证书最长 180 天，重新部署会自动续期",
			Preset: model.InboundSpec{Protocol: "naive", Security: "tls", TLSMode: "self"},
			Params: []CatalogParam{portParam}},
		{ID: "snell", Protocol: "snell", Label: "Snell v5/v6", Short: "Snell", Tags: []string{}, L4: tcp,
			Reason: "Surge 用户",
			Preset: model.InboundSpec{Protocol: "snell", Version: 5},
			Params: []CatalogParam{portParam, {Field: "version", Label: "版本", Options: []string{"5", "6"}}}},
		{ID: "socks", Protocol: "socks", Label: "SOCKS5", Short: "SOCKS5", Tags: []string{"不加密·不适合翻墙"}, L4: both, Danger: true, Shareable: true,
			Reason: "仅适合自己网络里临时用", Preset: model.InboundSpec{Protocol: "socks"}, Params: []CatalogParam{portParam}},
		{ID: "http", Protocol: "http", Label: "HTTP 代理", Short: "HTTP", Tags: []string{"不加密·不适合翻墙"}, L4: tcp, Danger: true, Shareable: true,
			Reason: "仅适合自己网络里临时用", Preset: model.InboundSpec{Protocol: "http", Security: "none"}, Params: []CatalogParam{portParam}},
		{ID: "https", Protocol: "http", Label: "HTTPS 代理", Short: "HTTPS", Tags: []string{"不适合翻墙"}, L4: tcp, Danger: true, Shareable: true,
			Reason: "HTTP 代理加 TLS，特征明显，仅适合临时用", Preset: model.InboundSpec{Protocol: "http", Security: "tls", TLSMode: "self"},
			Params: append([]CatalogParam{portParam}, tlsParams...)},
		{ID: "mixed", Protocol: "mixed", Label: "Mixed（SOCKS5 + HTTP）", Short: "Mixed", Tags: []string{"不加密·不适合翻墙"}, L4: both, Danger: true, Shareable: true,
			Reason: "仅适合自己网络里临时用", Preset: model.InboundSpec{Protocol: "mixed"}, Params: []CatalogParam{portParam}},
	}
	for i := range e {
		e[i].Available = true
		e[i].Preset.Port = e[i].DefaultPort
		if e[i].ID == "naive" && !naive {
			e[i].Available = false
			e[i].UnavailableReason = "当前安装方式缺少 libcronet，Naive 暂不可用（Docker 版可用）"
		}
	}
	return e
}

// CatalogEntryByID returns the entry with id.
func CatalogEntryByID(id string, naive bool) (CatalogEntry, bool) {
	for _, e := range Catalog(naive) {
		if e.ID == id {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// ShadowsocksMethods lists the supported shadowsocks methods.
var ShadowsocksMethods = []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
	"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305"}

// L4Of returns the firewall transports of spec.
func L4Of(sp model.InboundSpec) PortL4 {
	p := PortL4{Port: sp.Port}
	switch sp.Protocol {
	case "hysteria2", "hysteria", "tuic":
		p.UDP = true
	case "shadowsocks", "naive", "socks", "mixed":
		p.TCP, p.UDP = true, true
	default:
		p.TCP = true
	}
	return p
}

// listenWaitL4 is what the service step waits for after the start.
func listenWaitL4(sp model.InboundSpec) PortL4 {
	p := PortL4{Port: sp.Port}
	switch sp.Protocol {
	case "hysteria2", "hysteria", "tuic":
		p.UDP = true
	case "shadowsocks":
		p.TCP, p.UDP = true, true
	default:
		p.TCP = true
	}
	return p
}

// ServerPorts returns the firewall set of r (relay port tcp+udp first,
// then each inbound), merged per port.
func ServerPorts(r model.Relay) []PortL4 {
	m := map[int]*PortL4{}
	var order []int
	add := func(p PortL4) {
		if p.Port <= 0 {
			return
		}
		if x, ok := m[p.Port]; ok {
			x.TCP, x.UDP = x.TCP || p.TCP, x.UDP || p.UDP
			return
		}
		c := p
		m[p.Port] = &c
		order = append(order, p.Port)
	}
	if r.RoleRelay && r.ListenPort > 0 {
		add(PortL4{Port: r.ListenPort, TCP: true, UDP: true})
	}
	for _, p := range subPorts(r) {
		add(p)
	}
	for _, sp := range r.Inbounds {
		add(L4Of(sp))
	}
	out := make([]PortL4, 0, len(order))
	for _, p := range order {
		out = append(out, *m[p])
	}
	return out
}

// SecurityGroupText is the "TCP 443、UDP 443" list for the security-group hint.
func SecurityGroupText(r model.Relay) string {
	if r.IsNAT() {
		return natPortsText(r)
	}
	return fmtPorts(ServerPorts(r))
}

var (
	reInboundKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	reSiteHost   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	reURLPath    = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,63}$`)
	reService    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reEmail      = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24}$`)
)

// ValidSiteHost reports whether h is a public hostname usable as a Reality /
// ShadowTLS handshake target (not an IP).
func ValidSiteHost(h string) bool {
	return len(h) <= 253 && net.ParseIP(h) == nil && reSiteHost.MatchString(h)
}

func protoLabel(p string) string {
	switch p {
	case "vless":
		return "VLESS"
	case "vmess":
		return "VMess"
	case "trojan":
		return "Trojan"
	case "shadowsocks":
		return "Shadowsocks"
	case "hysteria2":
		return "Hysteria2"
	case "hysteria":
		return "Hysteria"
	case "tuic":
		return "TUIC"
	case "anytls":
		return "AnyTLS"
	case "shadowtls":
		return "ShadowTLS"
	case "naive":
		return "Naive"
	case "snell":
		return "Snell"
	case "socks":
		return "SOCKS5"
	case "http":
		return "HTTP"
	case "mixed":
		return "Mixed"
	}
	return p
}

// InboundLabel is a short human name of spec, e.g. "VLESS Reality".
func InboundLabel(sp model.InboundSpec) string {
	l := protoLabel(sp.Protocol)
	switch {
	case sp.Protocol == "shadowsocks" && strings.HasPrefix(sp.Method, "2022-"):
		return "SS2022"
	case sp.Protocol == "http" && sp.Security == "tls":
		return "HTTPS"
	case sp.Security == "reality":
		l += " Reality"
	case sp.Protocol == "vless" || sp.Protocol == "vmess" || sp.Protocol == "trojan":
		if sp.Transport != "" && sp.Transport != "tcp" {
			l += " " + sp.Transport
		}
		if sp.Security == "tls" && sp.Protocol != "trojan" {
			l += " TLS"
		}
	}
	return l
}

// InboundLabels lists every InboundLabel an inbound of protocol p can
// have, whatever its transport, security or method: a node named
// "<server> · <one of these>" still has its automatic name (v0.30: it
// follows a transport change at the next deploy).
func InboundLabels(p string) []string {
	var out []string
	for _, tr := range []string{"", "tcp", "ws", "grpc", "httpupgrade", "http"} {
		for _, sec := range []string{"", "none", "tls", "reality"} {
			for _, m := range []string{"", "2022-blake3-aes-128-gcm"} {
				if l := InboundLabel(model.InboundSpec{Protocol: p, Transport: tr, Security: sec, Method: m}); !slices.Contains(out, l) {
					out = append(out, l)
				}
			}
		}
	}
	return out
}

// randomAlnum returns n random [a-z0-9] chars.
func randomAlnum(n int) string {
	const alpha = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := randBytes(n)
	for i := range b {
		b[i] = alpha[int(b[i])%len(alpha)]
	}
	return string(b)
}

// NormalizeInbound fills defaults of a user spec in place (security, tls
// mode, transport path / service, method, congestion, version, sites).
// It never touches Key / Port.
func NormalizeInbound(sp *model.InboundSpec) {
	sp.Protocol = strings.ToLower(strings.TrimSpace(sp.Protocol))
	sp.RealityTarget = strings.ToLower(strings.TrimSpace(sp.RealityTarget))
	sp.HandshakeSite = strings.ToLower(strings.TrimSpace(sp.HandshakeSite))
	sp.Domain = strings.ToLower(strings.TrimSpace(sp.Domain))
	sp.ACMEEmail = strings.TrimSpace(sp.ACMEEmail)
	sp.Name = strings.TrimSpace(sp.Name)
	switch sp.Protocol {
	case "trojan", "hysteria2", "hysteria", "tuic", "naive":
		sp.Security = "tls"
	case "anytls":
		if sp.Security != "reality" {
			sp.Security = "tls"
		}
	case "vless", "vmess":
		if sp.Security == "" {
			sp.Security = "tls"
		}
	case "http":
		if sp.Security == "" {
			sp.Security = "none"
		}
	case "shadowsocks", "shadowtls", "snell", "socks", "mixed":
		sp.Security = ""
	}
	if sp.Security == "tls" && sp.TLSMode == "" {
		sp.TLSMode = "self"
	}
	if sp.Security != "tls" {
		sp.TLSMode, sp.Domain, sp.ACMEEmail = "", "", ""
	}
	if sp.Protocol == "naive" {
		sp.TLSMode = "self"
	}
	switch sp.Protocol {
	case "vless", "vmess", "trojan":
		if sp.Transport == "" {
			sp.Transport = "tcp"
		}
	default:
		sp.Transport = ""
	}
	switch sp.Transport {
	case "ws", "httpupgrade", "http":
		if sp.Path == "" {
			sp.Path = "/" + randomAlnum(8)
		}
		sp.ServiceName = ""
	case "grpc":
		if sp.ServiceName == "" {
			sp.ServiceName = randomAlnum(8)
		}
		sp.Path = ""
	default:
		sp.Path, sp.ServiceName = "", ""
	}
	if sp.Protocol != "vless" {
		sp.Flow = ""
	}
	if sp.Security == "reality" && sp.RealityTarget == "" {
		sp.RealityTarget = DefaultRealityTarget
	}
	if sp.Security != "reality" {
		sp.RealityTarget = ""
	}
	switch sp.Protocol {
	case "shadowsocks":
		if sp.Method == "" {
			sp.Method = "2022-blake3-aes-128-gcm"
		}
	default:
		sp.Method = ""
	}
	if sp.Protocol == "tuic" {
		if sp.Congestion == "" {
			sp.Congestion = "bbr"
		}
	} else {
		sp.Congestion = ""
	}
	if sp.Protocol == "hysteria" {
		if sp.UpMbps == 0 {
			sp.UpMbps = 100
		}
		if sp.DownMbps == 0 {
			sp.DownMbps = 100
		}
		if sp.Obfs != "" {
			sp.Obfs = "on"
		}
	} else {
		sp.UpMbps, sp.DownMbps = 0, 0
	}
	if sp.Protocol != "hysteria2" && sp.Protocol != "hysteria" {
		sp.Obfs = ""
	}
	if sp.Protocol != "hysteria2" {
		sp.Masquerade = ""
	}
	if sp.Protocol == "snell" {
		if sp.Version == 0 {
			sp.Version = 5
		}
	} else {
		sp.Version = 0
	}
	if sp.Protocol == "shadowtls" {
		if sp.HandshakeSite == "" {
			sp.HandshakeSite = DefaultHandshakeSite
		}
	} else {
		sp.HandshakeSite, sp.InnerPort = "", 0
	}
}

// ApplyPreset returns the catalog preset of id merged with the non-zero
// fields of sp (sp wins).
func ApplyPreset(id string, sp model.InboundSpec, naive bool) (model.InboundSpec, bool) {
	e, ok := CatalogEntryByID(id, naive)
	if !ok {
		return sp, false
	}
	out := e.Preset
	out.Port = sp.Port
	if sp.Port == 0 {
		out.Port = e.DefaultPort
	}
	out.Key, out.Name, out.PortAuto = sp.Key, sp.Name, sp.PortAuto
	merge := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	merge(&out.Security, sp.Security)
	merge(&out.TLSMode, sp.TLSMode)
	merge(&out.Domain, sp.Domain)
	merge(&out.ACMEEmail, sp.ACMEEmail)
	merge(&out.Transport, sp.Transport)
	merge(&out.Path, sp.Path)
	merge(&out.ServiceName, sp.ServiceName)
	merge(&out.Flow, sp.Flow)
	merge(&out.Method, sp.Method)
	merge(&out.Obfs, sp.Obfs)
	merge(&out.Masquerade, sp.Masquerade)
	merge(&out.Congestion, sp.Congestion)
	merge(&out.RealityTarget, sp.RealityTarget)
	merge(&out.HandshakeSite, sp.HandshakeSite)
	if sp.UpMbps != 0 {
		out.UpMbps = sp.UpMbps
	}
	if sp.DownMbps != 0 {
		out.DownMbps = sp.DownMbps
	}
	if sp.Version != 0 {
		out.Version = sp.Version
	}
	return out, true
}

// ValidateInbound checks one normalized spec (what `sing-box check` does
// not catch). naive: the control plane can dial naive.
func ValidateInbound(sp model.InboundSpec, naive bool) []string {
	var p []string
	where := sp.Key
	if where == "" {
		where = sp.Protocol
	}
	add := func(f string, a ...any) { p = append(p, where+"："+fmt.Sprintf(f, a...)) }
	switch sp.Protocol {
	case "vless", "vmess", "trojan", "shadowsocks", "hysteria2", "hysteria", "tuic", "anytls", "shadowtls", "naive", "snell", "socks", "http", "mixed":
	default:
		return []string{fmt.Sprintf("不支持的协议 %q", sp.Protocol)}
	}
	if sp.Key != "" && !reInboundKey.MatchString(sp.Key) {
		add("标识无效")
	}
	if sp.Port < 1 || sp.Port > 65535 {
		add("端口 %d 无效（1-65535）", sp.Port)
	}
	switch sp.Fallback {
	case "":
	case FallbackNginx:
		if sp.Protocol != "trojan" || (sp.Transport != "" && sp.Transport != "tcp") {
			add("伪装站只能用于 Trojan + tcp")
		}
	default:
		add("伪装站只能是 nginx 或留空")
	}
	if sp.Protocol == "naive" && !naive {
		add("当前安装方式缺少 libcronet，Naive 暂不可用（Docker 版可用）")
	}
	switch sp.Security {
	case "", "none", "tls", "reality":
	default:
		add("加密方式只能是 none、tls 或 reality")
	}
	if sp.Security == "reality" && sp.Protocol != "vless" && sp.Protocol != "anytls" {
		add("只有 VLESS 和 AnyTLS 支持 Reality")
	}
	if sp.Security == "none" && sp.Protocol != "vless" && sp.Protocol != "vmess" && sp.Protocol != "http" {
		add("此协议必须使用 TLS")
	}
	switch sp.Transport {
	case "", "tcp":
	case "ws", "grpc":
		if sp.Protocol != "vless" && sp.Protocol != "vmess" && sp.Protocol != "trojan" {
			add("此协议不支持传输方式 %s", sp.Transport)
		}
	case "httpupgrade", "http":
		if sp.Protocol != "vless" {
			add("此协议不支持传输方式 %s", sp.Transport)
		}
	default:
		add("传输方式只能是 tcp、ws、grpc、httpupgrade 或 http")
	}
	if sp.Security == "reality" && sp.Transport != "" && sp.Transport != "tcp" && sp.Transport != "grpc" && sp.Transport != "http" {
		add("Reality 只能配合 tcp、grpc 或 http 传输")
	}
	if sp.Protocol == "vmess" && sp.Transport == "grpc" && sp.Security != "tls" {
		add("VMess + gRPC 必须开启 TLS")
	}
	switch sp.Flow {
	case "":
	case "xtls-rprx-vision":
		if sp.Protocol != "vless" || (sp.Transport != "" && sp.Transport != "tcp") || (sp.Security != "tls" && sp.Security != "reality") {
			add("Vision 流控只能用于 VLESS + tcp + TLS/Reality")
		}
	default:
		add("流控只能是 xtls-rprx-vision 或留空")
	}
	if sp.Path != "" && !reURLPath.MatchString(sp.Path) {
		add("路径格式无效（以 / 开头，最多 64 个字符）")
	}
	if sp.ServiceName != "" && !reService.MatchString(sp.ServiceName) {
		add("gRPC 服务名无效")
	}
	if sp.Security == "reality" && !ValidSiteHost(sp.RealityTarget) {
		add("伪装网站 %q 无效：请填写域名，例如 www.microsoft.com", sp.RealityTarget)
	}
	if sp.Protocol == "shadowtls" && !ValidSiteHost(sp.HandshakeSite) {
		add("伪装网站 %q 无效：请填写域名，例如 www.microsoft.com", sp.HandshakeSite)
	}
	switch sp.TLSMode {
	case "", "self":
	case "acme":
		if sp.Domain == "" || !ValidSiteHost(sp.Domain) {
			add("自动申请证书需要一个有效的域名")
		}
		if !reEmail.MatchString(sp.ACMEEmail) {
			add("自动申请证书需要填写邮箱")
		}
		// sing-box answers the TLS-ALPN-01 challenge on the inbound's own
		// listener, which the CA reaches only on TCP 443 (port 80 is
		// neither bindable by sy-relay nor opened in the firewall).
		if sp.Protocol == "naive" {
			add("Naive 只支持自签名证书")
		} else if sp.Port != 443 || !L4Of(sp).TCP {
			add("自动申请证书需要使用 TCP 443 端口")
		}
	default:
		add("证书方式只能是 self 或 acme")
	}
	if sp.Protocol == "shadowsocks" {
		ok := false
		for _, m := range ShadowsocksMethods {
			ok = ok || m == sp.Method
		}
		if !ok {
			add("加密方式 %q 不支持", sp.Method)
		}
	}
	switch sp.Obfs {
	case "":
	case "salamander", "gecko":
		if sp.Protocol != "hysteria2" {
			add("混淆方式无效")
		}
	case "on":
		if sp.Protocol != "hysteria" {
			add("混淆方式无效")
		}
	default:
		add("混淆方式无效")
	}
	if sp.Masquerade != "" && (!strings.HasPrefix(sp.Masquerade, "https://") || len(sp.Masquerade) > 256 || strings.ContainsAny(sp.Masquerade, " \t\n\"'\\")) {
		add("伪装网址必须是 https:// 开头的网址")
	}
	switch sp.Congestion {
	case "", "bbr", "cubic", "new_reno":
	default:
		add("拥塞控制只能是 bbr、cubic 或 new_reno")
	}
	if sp.UpMbps < 0 || sp.UpMbps > 10000 || sp.DownMbps < 0 || sp.DownMbps > 10000 {
		add("带宽无效（0-10000 Mbps）")
	}
	if sp.Protocol == "snell" && sp.Version != 5 && sp.Version != 6 {
		add("Snell 版本只能是 5 或 6")
	}
	if sp.Protocol == "shadowtls" && sp.InnerPort != 0 && (sp.InnerPort < 1024 || sp.InnerPort > 65535) {
		add("内部端口无效")
	}
	if utf8Len(sp.Name) > 128 {
		add("名称最多 128 个字符")
	}
	return p
}

func utf8Len(s string) int { return len([]rune(s)) }

// ValidateServer checks the whole inbound list of r: each spec, unique
// keys, and port conflicts per (port, transport) including the relay port
// (tcp+udp) and the SSH port.
func ValidateServer(r model.Relay, naive bool) []string {
	var p []string
	if !r.RoleRelay && len(r.Inbounds) == 0 {
		p = append(p, "至少要选择一个协议，或者开启中转功能")
	}
	if len(r.Inbounds) > 32 {
		p = append(p, "一台服务器最多 32 个协议")
	}
	keys := map[string]bool{}
	type slot struct {
		port int
		udp  bool
	}
	used := map[slot]string{}
	claim := func(port int, udp bool, who string) {
		s := slot{port, udp}
		if prev, ok := used[s]; ok {
			proto := "TCP"
			if udp {
				proto = "UDP"
			}
			p = append(p, fmt.Sprintf("端口冲突：%s 和 %s 都使用 %s %d", prev, who, proto, port))
			return
		}
		used[s] = who
	}
	if r.RoleRelay && r.ListenPort > 0 {
		claim(r.ListenPort, false, "中转")
		claim(r.ListenPort, true, "中转")
	}
	if r.IsNAT() {
		p = append(p, validateNAT(r)...)
	}
	ranged := HasPortRange(r)
	short := 0 // protocols without a port: the 放行的端口区间 is full
	if ranged && r.RoleRelay && r.ListenPort == 0 {
		p = append(p, RangeShortMsg(r, "中转", 1, FreeInRange(r)))
	}
	for _, sp := range r.Inbounds {
		c := sp
		if r.IsNAT() && (c.Port == 0 || c.TLSMode == "acme") {
			c.Port = 443 // validateNAT reports missing and certificate ports in its own words
		}
		if ranged && c.Port == 0 {
			c.Port = 443 // reported below
			short++
		}
		p = append(p, ValidateInbound(c, naive)...)
		if keys[sp.Key] {
			p = append(p, fmt.Sprintf("协议标识 %q 重复", sp.Key))
		}
		keys[sp.Key] = true
		if !r.IsNAT() && sp.Port == r.SSHPort {
			p = append(p, fmt.Sprintf("%s：端口 %d 是 SSH 端口，请换一个", InboundLabel(sp), sp.Port))
		}
		l4 := L4Of(sp)
		who := InboundLabel(sp)
		if sp.Port == 0 {
			continue
		}
		if l4.TCP {
			claim(sp.Port, false, who)
		}
		if l4.UDP {
			claim(sp.Port, true, who)
		}
		if sp.Protocol == "shadowtls" && sp.InnerPort > 0 {
			claim(sp.InnerPort, false, who+"（内部）")
		}
	}
	if short > 0 {
		p = append(p, RangeShortMsg(r, "新协议", short, FreeInRange(r)))
	}
	if r.ID != 0 && ((r.ViaRelayID != nil && *r.ViaRelayID == r.ID) || slices.Contains(r.ViaExtraIDs, r.ID)) {
		p = append(p, "不能经过自己中转")
	}
	return p
}

// AssignKeys gives every spec without a key one (catalog-ish id, then
// "-2", "-3"…), keeping existing keys.
func AssignKeys(list []model.InboundSpec, catalogIDs []string) {
	used := map[string]bool{}
	for _, sp := range list {
		if sp.Key != "" {
			used[sp.Key] = true
		}
	}
	for i := range list {
		if list[i].Key != "" {
			continue
		}
		base := ""
		if i < len(catalogIDs) {
			base = catalogIDs[i]
		}
		if base == "" || !reInboundKey.MatchString(base) {
			base = defaultKeyBase(list[i])
		}
		k := base
		for n := 2; used[k]; n++ {
			k = base + "-" + strconv.Itoa(n)
		}
		used[k] = true
		list[i].Key = k
	}
}

func defaultKeyBase(sp model.InboundSpec) string {
	switch {
	case sp.Protocol == "vless" && sp.Security == "reality":
		return "vless-reality"
	case sp.Protocol == "anytls" && sp.Security == "reality":
		return "anytls-reality"
	case sp.Protocol == "shadowsocks" && strings.HasPrefix(sp.Method, "2022-"):
		return "ss2022"
	case sp.Protocol == "http" && sp.Security == "tls":
		return "https"
	}
	return sp.Protocol
}

// AssignPorts gives every spec with Port 0 a random free port (PortAuto)
// not colliding with taken ports, the SSH port or the relay port, and
// picks a shadowtls InnerPort when missing. With a 放行的端口区间 the ports
// come from it and stay 0 when none is left (ValidateServer reports it).
//
// On a NAT machine the ports (the relay port included) come from NATPorts
// and stay 0 when none is left.
func AssignPorts(r *model.Relay) {
	taken := map[int]bool{r.SSHPort: true}
	if r.IsNAT() {
		assignNATPorts(r)
		for _, m := range r.NATPorts {
			taken[m.Local] = true // inner ports must not use up a forwarded one
		}
	}
	if r.RoleRelay && r.ListenPort > 0 {
		taken[r.ListenPort], taken[r.SubPort] = true, true
		for _, f := range r.SubFwd {
			taken[f.Port] = true
		}
	}
	for _, sp := range r.Inbounds {
		if sp.Port > 0 {
			taken[sp.Port] = true
		}
		if sp.InnerPort > 0 {
			taken[sp.InnerPort] = true
		}
	}
	pick := func() int { // inner ports: loopback only, outside the range while they can
		if c := innerPortCands(*r, 1, func(p int) bool { return !taken[p] }); len(c) > 0 {
			taken[c[0]] = true
			return c[0]
		}
		return 0
	}
	// pickPublic: a port clients dial, from the 放行的端口区间 when there is
	// one. Ports kept for 转发端口 come last.
	kept := map[int]bool{}
	for _, f := range r.SubFwdKept {
		kept[f.Port] = true
	}
	pickPublic := func() int {
		c := PickPort(*r, func(p int) bool { return !taken[p] && !kept[p] })
		if c == 0 && HasPortRange(*r) {
			c = PickPort(*r, func(p int) bool { return !taken[p] })
		}
		taken[c] = true
		return c
	}
	for i := range r.Inbounds {
		sp := &r.Inbounds[i]
		if sp.Port == 0 && sp.TLSMode == "acme" && !taken[443] && !r.IsNAT() {
			// ACME needs TCP 443 (see ValidateInbound).
			taken[443] = true
			sp.Port, sp.PortAuto = 443, false
		}
		if sp.Port == 0 && !r.IsNAT() {
			sp.Port, sp.PortAuto = pickPublic(), true
		}
		if sp.Protocol == "shadowtls" && sp.InnerPort == 0 {
			sp.InnerPort = pick()
		}
	}
}

// SortedInbounds returns r.Inbounds sorted by Key (config order).
func SortedInbounds(r model.Relay) []model.InboundSpec {
	out := append([]model.InboundSpec(nil), r.Inbounds...)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// lowPorts reports whether any listen port of r is below 1024.
func lowPorts(r model.Relay) bool {
	if r.RoleRelay && r.ListenPort > 0 && r.ListenPort < 1024 {
		return true
	}
	for _, sp := range r.Inbounds {
		if sp.Port < 1024 {
			return true
		}
	}
	return false
}
