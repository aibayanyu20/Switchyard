package relay

// sing-box configs of self-hosted servers (v0.9): the server config that
// is deployed over SSH and the client outbound of each generated node. The
// JSON shapes follow the verified 1.14.6 ground truth.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"switchyard/internal/dnsspec"
	"switchyard/internal/model"
)

// ExitTagPrefix is the inbound tag prefix of exit inbounds on the server.
const ExitTagPrefix = "sy-"

type obj = map[string]any

// privateSuffixes are name suffixes that never belong to a public site; an
// exit with the private guard on rejects them before resolving.
var privateSuffixes = []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"}

// ExitTag is the server inbound tag of spec.
func ExitTag(sp model.InboundSpec) string { return ExitTagPrefix + sp.Key }

func listenAddr(ipv6 bool) string {
	if ipv6 {
		return "::"
	}
	return "0.0.0.0"
}

func srvTransport(sp model.InboundSpec) obj {
	switch sp.Transport {
	case "ws", "httpupgrade", "http":
		return obj{"type": sp.Transport, "path": sp.Path}
	case "grpc":
		return obj{"type": "grpc", "service_name": sp.ServiceName}
	}
	return nil
}

func acmeTag(sp model.InboundSpec) string { return "acme-" + sp.Key }

func serverTLS(sp model.InboundSpec, s model.InboundSecret, sec model.ServerSecrets, alpn ...string) (obj, error) {
	var t obj
	switch {
	case sp.Security == "reality":
		if s.RealityPrivate == "" || s.ShortID == "" {
			return nil, errMissing(sp)
		}
		t = obj{"enabled": true, "server_name": sp.RealityTarget, "reality": obj{"enabled": true,
			"handshake":   obj{"server": sp.RealityTarget, "server_port": 443},
			"private_key": s.RealityPrivate, "short_id": []string{s.ShortID}}}
	case sp.Protocol == "naive":
		if sec.NaiveCert == nil {
			return nil, errMissing(sp)
		}
		t = obj{"enabled": true, "certificate": sec.NaiveCert.CertPEM, "key": sec.NaiveCert.KeyPEM}
	case sp.TLSMode == "acme":
		t = obj{"enabled": true, "server_name": sp.Domain, "certificate_provider": acmeTag(sp)}
	default:
		if sec.Cert == nil {
			return nil, errMissing(sp)
		}
		t = obj{"enabled": true, "certificate": sec.Cert.CertPEM, "key": sec.Cert.KeyPEM}
	}
	if len(alpn) > 0 {
		t["alpn"] = alpn
	}
	return t, nil
}

func errMissing(sp model.InboundSpec) error {
	return fmt.Errorf("%w: %s", ErrSecretsLost, sp.Key)
}

// serverInbounds renders the inbound(s) of one exit spec.
func serverInbounds(sp model.InboundSpec, sec model.ServerSecrets, listen string, users []ServerUser) ([]obj, error) {
	s, ok := sec.Inbounds[sp.Key]
	if !ok {
		return nil, errMissing(sp)
	}
	in := obj{"type": sp.Protocol, "tag": ExitTag(sp), "listen": listen, "listen_port": sp.Port}
	withTLS := func(alpn ...string) error {
		t, err := serverTLS(sp, s, sec, alpn...)
		if err != nil {
			return err
		}
		in["tls"] = t
		return nil
	}
	var err error
	switch sp.Protocol {
	case "vless":
		u := obj{"name": "u", "uuid": s.UUID}
		if sp.Flow != "" {
			u["flow"] = sp.Flow
		}
		in["users"] = withUsers(sp, u, users)
		if sp.Security == "tls" || sp.Security == "reality" {
			err = withTLS()
		}
	case "vmess":
		in["users"] = withUsers(sp, obj{"name": "u", "uuid": s.UUID, "alterId": 0}, users)
		if sp.Security == "tls" {
			err = withTLS()
		}
	case "trojan":
		in["users"] = withUsers(sp, obj{"name": "u", "password": s.Password}, users)
		if sp.Fallback == FallbackNginx {
			err = withTLS("http/1.1")
			in["fallback"] = obj{"server": "127.0.0.1", "server_port": CamouflagePort}
		} else {
			err = withTLS()
		}
	case "shadowsocks":
		in["method"], in["password"] = sp.Method, s.Password
	case "hysteria2":
		in["users"] = withUsers(sp, obj{"name": "u", "password": s.Password}, users)
		if sp.Obfs != "" {
			in["obfs"] = obj{"type": sp.Obfs, "password": s.ObfsPassword}
		}
		if sp.Masquerade != "" {
			in["masquerade"] = sp.Masquerade
		}
		err = withTLS("h3")
	case "hysteria":
		in["up_mbps"], in["down_mbps"] = sp.UpMbps, sp.DownMbps
		if sp.Obfs != "" {
			in["obfs"] = s.ObfsPassword
		}
		in["users"] = withUsers(sp, obj{"name": "u", "auth_str": s.Password}, users)
		err = withTLS("hysteria")
	case "tuic":
		in["users"] = withUsers(sp, obj{"name": "u", "uuid": s.UUID, "password": s.Password}, users)
		in["congestion_control"] = sp.Congestion
		err = withTLS("h3")
	case "anytls":
		in["users"] = withUsers(sp, obj{"name": "u", "password": s.Password}, users)
		err = withTLS()
	case "naive":
		in["users"] = withUsers(sp, obj{"username": "u", "password": s.Password}, users)
		err = withTLS()
	case "snell":
		in["version"], in["psk"] = sp.Version, s.Password
	case "socks", "mixed":
		in["users"] = withUsers(sp, obj{"username": "u", "password": s.Password}, users)
	case "http":
		in["users"] = withUsers(sp, obj{"username": "u", "password": s.Password}, users)
		if sp.Security == "tls" {
			err = withTLS()
		}
	case "shadowtls":
		if s.InnerKey == "" || sp.InnerPort == 0 {
			return nil, errMissing(sp)
		}
		inner := ExitTag(sp) + "-ss"
		in["version"] = 3
		in["users"] = withUsers(sp, obj{"name": "u", "password": s.Password}, users)
		in["handshake"] = obj{"server": sp.HandshakeSite, "server_port": 443}
		in["strict_mode"] = true
		in["detour"] = inner
		// tcp only: the client sends UDP as udp_over_tcp, and a UDP listener
		// here could collide with a hysteria2/tuic port of the same number
		// (the port check claims InnerPort for TCP only).
		ss := obj{"type": "shadowsocks", "tag": inner, "listen": "127.0.0.1", "listen_port": sp.InnerPort,
			"network": "tcp", "method": model.RelaySS2022Method, "password": s.InnerKey}
		return []obj{in, ss}, nil
	default:
		return nil, fmt.Errorf("不支持的协议 %q", sp.Protocol)
	}
	if err != nil {
		return nil, err
	}
	if t := srvTransport(sp); t != nil {
		in["transport"] = t
	}
	return []obj{in}, nil
}

// BuildServerConfig returns the sing-box config of server r with secrets
// sec. A relay-only record yields exactly RelayConfig's bytes.
func BuildServerConfig(r model.Relay, sec model.ServerSecrets, ipv6 bool) ([]byte, error) {
	return BuildServerConfigOpts(r, sec, ipv6, ServerOptions{})
}

// BuildServerConfigOpts is BuildServerConfig plus subscriber users and the
// usage statistics API (zero opts = BuildServerConfig's exact output).
func BuildServerConfigOpts(r model.Relay, sec model.ServerSecrets, ipv6 bool, opts ServerOptions) ([]byte, error) {
	users := opts.Users
	listen := listenAddr(ipv6)
	inbounds := []any{}
	if r.RoleRelay {
		inbounds = append(inbounds, map[string]any{"type": "shadowsocks", "tag": "ss-in", "listen": listen,
			"listen_port": r.ListenPort, "method": model.RelaySS2022Method, "password": r.Key})
	}
	hopIn, hopRules := hopConfig(r, listen, opts.Hop)
	if hopIn != nil {
		inbounds = append(inbounds, hopIn)
	}
	var fwdRule obj
	if r.RoleRelay {
		var fwdIns []any
		fwdIns, fwdRule = fwdConfig(opts.Fwd, listen)
		inbounds = append(inbounds, fwdIns...)
	}
	var exitTags []string
	var providers []any
	for _, sp := range SortedInbounds(r) {
		ins, err := serverInbounds(sp, sec, listen, users)
		if err != nil {
			return nil, err
		}
		for _, x := range ins {
			inbounds = append(inbounds, x)
			// every tag, incl. a shadowtls detour inbound (sy-<key>-ss): sing-box
			// routes the unwrapped connection with the detour's tag.
			exitTags = append(exitTags, x["tag"].(string))
		}
		if sp.TLSMode == "acme" && sp.Security == "tls" && sp.Protocol != "naive" {
			providers = append(providers, obj{"type": "acme", "tag": acmeTag(sp), "domain": []string{sp.Domain},
				"email": sp.ACMEEmail, "data_directory": stateDir + "/acme"})
		}
	}
	route := map[string]any{"final": "direct"}
	var dns map[string]any
	if len(exitTags) > 0 && !r.ExitAllowPrivate {
		// The guard also covers the relay inbound when the same box is an
		// exit: otherwise the relay port would still reach this host's
		// loopback (e.g. the shadowtls inner port) and LAN.
		guarded := exitTags
		if r.RoleRelay {
			guarded = append([]string{"ss-in"}, exitTags...)
		}
		// ip_is_private only sees addresses: resolve domain destinations
		// first, so names pointing at private / loopback addresses
		// (localhost, *.nip.io, internal DNS) are blocked too.
		var allow []any
		for _, sp := range SortedInbounds(r) {
			if sp.Protocol == "trojan" && sp.Fallback == FallbackNginx {
				// sing-box routes the trojan fallback connection like any other:
				// without this the private guard rejects 127.0.0.1:CamouflagePort.
				allow = append(allow, obj{"inbound": []string{ExitTag(sp)}, "ip_cidr": []string{"127.0.0.1/32"},
					"port": []int{CamouflagePort}, "action": "route", "outbound": "direct"})
			}
		}
		route["rules"] = append(allow,
			obj{"inbound": guarded, "domain": []string{"localhost"}, "domain_suffix": privateSuffixes, "action": "reject"},
			obj{"inbound": guarded, "action": "resolve"},
			obj{"inbound": guarded, "ip_is_private": true, "action": "reject"},
		)
		route["default_domain_resolver"] = "local"
		dns = map[string]any{"servers": []any{obj{"type": "local", "tag": "local"}}}
	}
	if len(exitTags) > 0 && r.ExitDNS != "" {
		srv, err := exitDNSServer(r.ExitDNS)
		if err != nil {
			return nil, fmt.Errorf("出口 DNS %q 无效：%w", r.ExitDNS, err)
		}
		// "local" stays: it bootstraps a resolver addressed by name.
		dns = map[string]any{"servers": []any{obj{"type": "local", "tag": "local"}, srv}, "final": ExitDNSTag}
		route["default_domain_resolver"] = ExitDNSTag
	}
	if opts.StatsSecret != "" && len(exitTags) > 0 {
		// One route rule per user: the Clash API reports the matched rule
		// ("auth_user=s12 => route(direct)"), which is how sy-agent
		// attributes traffic (sing-box puts no user in the metadata).
		rules, _ := route["rules"].([]any)
		for _, n := range append([]string{"u"}, userNames(users)...) {
			rules = append(rules, obj{"inbound": exitTags, "auth_user": []string{n}, "action": "route", "outbound": "direct"})
		}
		route["rules"] = rules
	}
	if hopIn != nil {
		rules, _ := route["rules"].([]any)
		route["rules"] = append(hopRules, rules...)
	}
	if fwdRule != nil {
		rules, _ := route["rules"].([]any)
		route["rules"] = append([]any{fwdRule}, rules...)
	}
	cfg := map[string]any{
		"log":       map[string]any{"level": "warn", "timestamp": true},
		"inbounds":  inbounds,
		"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
		"route":     route,
	}
	if dns != nil {
		cfg["dns"] = dns
	}
	if len(providers) > 0 {
		cfg["certificate_providers"] = providers
	}
	if opts.StatsSecret != "" && len(exitTags) > 0 {
		cfg["experimental"] = obj{"clash_api": obj{"external_controller": StatsAPIAddr, "secret": opts.StatsSecret}}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// SpecHash fingerprints what a deploy puts on the server (role, ports,
// inbound specs, private switch). PendingDeploy = SpecHash != DeployedHash.
func SpecHash(r model.Relay) string {
	type h struct {
		RoleRelay        bool                `json:"r"`
		ListenPort       int                 `json:"p"`
		Inbounds         []model.InboundSpec `json:"i"`
		ExitAllowPrivate bool                `json:"a"`
		ExitDNS          string              `json:"n,omitempty"` // exits only; "" keeps pre-v0.13 hashes
		// Exits only: the generated nodes bake in the dial address (and the
		// naive cert names the host), so a change needs a deploy to update
		// them. Relay-only outbounds are compiled from the record.
		Dial string `json:"d,omitempty"`
		Host string `json:"h,omitempty"`
		// The public ports baked into the nodes (NAT machines, where they differ).
		Public map[int]int `json:"q,omitempty"`
	}
	in := SortedInbounds(r)
	for i := range in {
		in[i].Name, in[i].PortAuto = "", false
	}
	x := h{RoleRelay: r.RoleRelay, Inbounds: in, ExitAllowPrivate: r.ExitAllowPrivate}
	if len(in) > 0 {
		x.Dial, x.Host = r.DialAddress(), r.Host
		x.ExitDNS = r.ExitDNS
		for _, sp := range in {
			if p := r.PublicPort(sp.Port); p != sp.Port {
				if x.Public == nil {
					x.Public = map[int]int{}
				}
				x.Public[sp.Port] = p
			}
		}
	}
	if r.RoleRelay {
		x.ListenPort = r.ListenPort
	}
	b, _ := json.Marshal(x)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// client side
// ---------------------------------------------------------------------------

func pinTLS(sec model.ServerSecrets, utls bool, alpn ...string) (obj, error) {
	if sec.Cert == nil {
		return nil, errors.New("缺少证书")
	}
	t := obj{"enabled": true, "server_name": CertDNSName, "certificate_public_key_sha256": []string{sec.Cert.SPKI}}
	if utls {
		t["utls"] = obj{"enabled": true, "fingerprint": "chrome"}
	}
	if len(alpn) > 0 {
		t["alpn"] = alpn
	}
	return t, nil
}

func clientTLS(sp model.InboundSpec, s model.InboundSecret, sec model.ServerSecrets, utls bool, alpn ...string) (obj, error) {
	switch {
	case sp.Security == "reality":
		if s.RealityPublic == "" {
			return nil, errMissing(sp)
		}
		return obj{"enabled": true, "server_name": sp.RealityTarget, "utls": obj{"enabled": true, "fingerprint": "chrome"},
			"reality": obj{"enabled": true, "public_key": s.RealityPublic, "short_id": s.ShortID}}, nil
	case sp.TLSMode == "acme":
		t := obj{"enabled": true, "server_name": sp.Domain}
		if utls {
			t["utls"] = obj{"enabled": true, "fingerprint": "chrome"}
		}
		if len(alpn) > 0 {
			t["alpn"] = alpn
		}
		return t, nil
	}
	return pinTLS(sec, utls, alpn...)
}

// ClientOutbound returns the outbound (no tag) of the node generated for
// spec, and the wrapper outbound (shadowtls) or nil.
func ClientOutbound(r model.Relay, sp model.InboundSpec, sec model.ServerSecrets) (json.RawMessage, json.RawMessage, error) {
	s, ok := sec.Inbounds[sp.Key]
	if !ok {
		return nil, nil, errMissing(sp)
	}
	addr := r.DialAddress()
	sp.Port = r.PublicPort(sp.Port)
	o := obj{"type": sp.Protocol, "server": addr, "server_port": sp.Port}
	var wrapper obj
	var err error
	setTLS := func(utls bool, alpn ...string) {
		var t obj
		t, err = clientTLS(sp, s, sec, utls, alpn...)
		if err == nil {
			o["tls"] = t
		}
	}
	switch sp.Protocol {
	case "vless":
		o["uuid"] = s.UUID
		if sp.Flow != "" {
			o["flow"] = sp.Flow
		}
		if sp.Security == "tls" || sp.Security == "reality" {
			setTLS(true)
		}
	case "vmess":
		o["uuid"], o["security"], o["alter_id"] = s.UUID, "auto", 0
		if sp.Security == "tls" {
			setTLS(true)
		}
	case "trojan":
		o["password"] = s.Password
		setTLS(true)
	case "shadowsocks":
		o["method"], o["password"] = sp.Method, s.Password
	case "hysteria2":
		o["password"] = s.Password
		if sp.Obfs != "" {
			o["obfs"] = obj{"type": sp.Obfs, "password": s.ObfsPassword}
		}
		setTLS(false, "h3")
	case "hysteria":
		o["up_mbps"], o["down_mbps"] = 50, 100
		if sp.Obfs != "" {
			o["obfs"] = s.ObfsPassword
		}
		o["auth_str"] = s.Password
		setTLS(false, "hysteria")
	case "tuic":
		o["uuid"], o["password"] = s.UUID, s.Password
		o["congestion_control"], o["udp_relay_mode"] = sp.Congestion, "native"
		setTLS(false, "h3")
	case "anytls":
		o["password"] = s.Password
		setTLS(true)
	case "naive":
		if sec.NaiveCert == nil {
			return nil, nil, errMissing(sp)
		}
		o["username"], o["password"] = secretUser(s), s.Password
		t := obj{"enabled": true, "certificate": sec.NaiveCert.CertPEM}
		if net.ParseIP(addr) == nil {
			t["server_name"] = addr
		}
		o["tls"] = t
	case "snell":
		v := 4
		if sp.Version == 6 {
			v = 6
		}
		o["version"], o["psk"] = v, s.Password
	case "socks", "mixed":
		o["type"], o["version"], o["username"], o["password"] = "socks", "5", secretUser(s), s.Password
	case "http":
		o["username"], o["password"] = secretUser(s), s.Password
		if sp.Security == "tls" {
			setTLS(false)
		}
	case "shadowtls":
		if s.InnerKey == "" {
			return nil, nil, errMissing(sp)
		}
		o = obj{"type": "shadowsocks", "server": addr, "server_port": sp.Port, "method": model.RelaySS2022Method,
			"password": s.InnerKey, "udp_over_tcp": true}
		wrapper = obj{"type": "shadowtls", "server": addr, "server_port": sp.Port, "version": 3, "password": s.Password,
			"tls": obj{"enabled": true, "server_name": sp.HandshakeSite, "utls": obj{"enabled": true, "fingerprint": "chrome"}}}
	default:
		return nil, nil, fmt.Errorf("不支持的协议 %q", sp.Protocol)
	}
	if err != nil {
		return nil, nil, err
	}
	if t := srvTransport(sp); t != nil {
		o["transport"] = t
	}
	ob, err := marshalSorted(o)
	if err != nil {
		return nil, nil, err
	}
	var wb json.RawMessage
	if wrapper != nil {
		if wb, err = marshalSorted(wrapper); err != nil {
			return nil, nil, err
		}
	}
	return ob, wb, nil
}

// marshalSorted marshals with "type" first (readability), the rest sorted.
func marshalSorted(o obj) (json.RawMessage, error) {
	keys := make([]string, 0, len(o))
	for k := range o {
		if k != "type" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	buf := []byte(`{"type":`)
	t, _ := json.Marshal(o["type"])
	buf = append(buf, t...)
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(o[k])
		if err != nil {
			return nil, err
		}
		buf = append(append(append(append(buf, ','), kb...), ':'), vb...)
	}
	return append(buf, '}'), nil
}

// FullHash is SpecHash plus the subscribers and the statistics switch
// (equal to SpecHash when opts is zero, so pre-subscriber deploys are not
// shown as pending).
func FullHash(r model.Relay, opts ServerOptions) string {
	base := SpecHash(r)
	if len(opts.Users) == 0 && opts.StatsSecret == "" && len(opts.Hop) == 0 && len(opts.Fwd) == 0 {
		return base
	}
	sum := sha256.Sum256([]byte(base + "|" + UsersHash(opts.Users, opts.StatsSecret != "") + hopHash(r, opts.Hop, opts.Fwd)))
	return hex.EncodeToString(sum[:])
}

// ExitDNSTag is the server DNS tag of Relay.ExitDNS.
const ExitDNSTag = "exit-dns"

// exitDNSSchemes are the accepted Relay.ExitDNS URL schemes.
var exitDNSSchemes = []string{"udp", "tcp", "tls", "quic", "https", "h3"}

func exitDNSServer(spec string) (obj, error) {
	d, err := dnsspec.Parse(spec, "udp", exitDNSSchemes, "支持 udp/tcp/tls/quic/https/h3")
	if err != nil {
		return nil, err
	}
	// a typo like 256.1.1.1 or 8.8.8 would pass as a "hostname" that never
	// resolves, silently breaking every lookup on the exit
	if d.IsName() && numericTLD(d.Host) {
		return nil, fmt.Errorf("IP 地址 %q 无效", d.Host)
	}
	srv := obj{"type": d.Type, "tag": ExitDNSTag, "server": d.Host}
	if d.Port != 0 {
		srv["server_port"] = d.Port
	}
	if d.Path != "" {
		srv["path"] = d.Path
	}
	if d.IsName() {
		srv["domain_resolver"] = "local"
	}
	return srv, nil
}

// ValidateExitDNS reports whether spec is a valid Relay.ExitDNS ("" = the
// system resolver).
func ValidateExitDNS(spec string) error {
	if spec == "" {
		return nil
	}
	if len(spec) > 512 {
		return errors.New("太长了")
	}
	_, err := exitDNSServer(spec)
	return err
}

// numericTLD: the last label is all digits (no real hostname ends like that).
func numericTLD(h string) bool {
	last := h[strings.LastIndexByte(h, '.')+1:]
	if last == "" {
		return false
	}
	for _, c := range last {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
