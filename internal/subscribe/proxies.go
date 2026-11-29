package subscribe

// sing-box outbound → client proxy definitions.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type sbOut struct {
	Type       string          `json:"type"`
	Server     string          `json:"server"`
	ServerPort int             `json:"server_port"`
	UUID       string          `json:"uuid"`
	Password   string          `json:"password"`
	Username   string          `json:"username"`
	Method     string          `json:"method"`
	Flow       string          `json:"flow"`
	Security   string          `json:"security"`
	AlterID    int             `json:"alter_id"`
	AuthStr    string          `json:"auth_str"`
	UpMbps     int             `json:"up_mbps"`
	DownMbps   int             `json:"down_mbps"`
	Congestion string          `json:"congestion_control"`
	UDPRelay   string          `json:"udp_relay_mode"`
	Version    json.RawMessage `json:"version"`
	Obfs       json.RawMessage `json:"obfs"`
	Plugin     string          `json:"plugin"`
	PluginOpts string          `json:"plugin_opts"`
	UoT        bool            `json:"udp_over_tcp"`
	TLS        *struct {
		Enabled    bool     `json:"enabled"`
		ServerName string   `json:"server_name"`
		Insecure   bool     `json:"insecure"`
		ALPN       []string `json:"alpn"`
		SPKI       []string `json:"certificate_public_key_sha256"`
		Cert       any      `json:"certificate"`
		UTLS       *struct {
			Enabled     bool   `json:"enabled"`
			Fingerprint string `json:"fingerprint"`
		} `json:"utls"`
		Reality *struct {
			Enabled   bool   `json:"enabled"`
			PublicKey string `json:"public_key"`
			ShortID   string `json:"short_id"`
		} `json:"reality"`
	} `json:"tls"`
	Transport *struct {
		Type        string            `json:"type"`
		Path        string            `json:"path"`
		Host        any               `json:"host"`
		Headers     map[string]any    `json:"headers"`
		ServiceName string            `json:"service_name"`
		Extra       map[string]string `json:"-"`
	} `json:"transport"`
}

func (o sbOut) obfs() (typ, pw string) {
	if len(o.Obfs) == 0 {
		return "", ""
	}
	var s string
	if json.Unmarshal(o.Obfs, &s) == nil {
		return "", s // hysteria v1: plain string
	}
	var x struct {
		Type     string `json:"type"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(o.Obfs, &x)
	return x.Type, x.Password
}

func (o sbOut) version() string {
	var n int
	if json.Unmarshal(o.Version, &n) == nil && n > 0 {
		return strconv.Itoa(n)
	}
	var s string
	_ = json.Unmarshal(o.Version, &s)
	return s
}

func (o sbOut) wsHost() string {
	if o.Transport == nil {
		return ""
	}
	switch h := o.Transport.Host.(type) {
	case string:
		return h
	case []any:
		if len(h) > 0 {
			if s, ok := h[0].(string); ok {
				return s
			}
		}
	}
	if v, ok := o.Transport.Headers["Host"]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func parseOut(raw json.RawMessage) (sbOut, error) {
	var o sbOut
	if err := json.Unmarshal(raw, &o); err != nil {
		return o, err
	}
	return o, nil
}

// tlsInfo summarises the TLS part.
type tlsInfo struct {
	on, insecure, reality, pinned bool
	sni, fp, pub, sid             string
	alpn                          []string
}

func tlsOf(o sbOut, certSHA string) tlsInfo {
	t := tlsInfo{}
	if o.TLS == nil || !o.TLS.Enabled {
		return t
	}
	t.on, t.sni, t.insecure, t.alpn = true, o.TLS.ServerName, o.TLS.Insecure, o.TLS.ALPN
	if o.TLS.UTLS != nil && o.TLS.UTLS.Enabled {
		t.fp = o.TLS.UTLS.Fingerprint
		if t.fp == "" {
			t.fp = "chrome"
		}
	}
	if o.TLS.Reality != nil && o.TLS.Reality.Enabled {
		t.reality, t.pub, t.sid = true, o.TLS.Reality.PublicKey, o.TLS.Reality.ShortID
	}
	if len(o.TLS.SPKI) > 0 || o.TLS.Cert != nil {
		t.pinned = true
	}
	_ = certSHA
	return t
}

// clashProxy converts p into a mihomo proxy. ok=false = unsupported (warned).
func clashProxy(p Proxy, w *warner) (map[string]any, bool) {
	o, err := parseOut(p.Outbound)
	if err != nil {
		w.proxy(p.Name, "节点数据无法解析，已跳过")
		return nil, false
	}
	m := map[string]any{"name": p.Name, "server": o.Server, "port": o.ServerPort}
	t := tlsOf(o, p.CertSHA256)
	setTLS := func(sniKey string) {
		if !t.on {
			return
		}
		if t.sni != "" {
			m[sniKey] = t.sni
		}
		if len(t.alpn) > 0 {
			m["alpn"] = t.alpn
		}
		if t.fp != "" {
			m["client-fingerprint"] = t.fp
		}
		if t.reality {
			m["reality-opts"] = map[string]any{"public-key": t.pub, "short-id": t.sid}
		}
		switch {
		case t.insecure:
			m["skip-cert-verify"] = true
		case t.pinned && p.CertSHA256 != "":
			m["fingerprint"] = p.CertSHA256
			m["skip-cert-verify"] = false
		case t.pinned:
			m["skip-cert-verify"] = true
			w.proxy(p.Name, "自签名证书无法在 Clash 中固定，已跳过证书校验")
		}
	}
	setNet := func() bool {
		if o.Transport == nil {
			return true
		}
		switch o.Transport.Type {
		case "ws":
			m["network"] = "ws"
			opts := map[string]any{"path": orSlash(o.Transport.Path)}
			if h := o.wsHost(); h != "" {
				opts["headers"] = map[string]any{"Host": h}
			}
			m["ws-opts"] = opts
		case "grpc":
			m["network"] = "grpc"
			m["grpc-opts"] = map[string]any{"grpc-service-name": o.Transport.ServiceName}
		case "httpupgrade":
			m["network"] = "ws"
			opts := map[string]any{"path": orSlash(o.Transport.Path), "v2ray-http-upgrade": true}
			if h := o.wsHost(); h != "" {
				opts["headers"] = map[string]any{"Host": h}
			}
			m["ws-opts"] = opts
		case "http":
			m["network"] = "h2"
			m["h2-opts"] = map[string]any{"path": orSlash(o.Transport.Path)}
		default:
			w.proxy(p.Name, "Clash 不支持传输方式 %s，已跳过", o.Transport.Type)
			return false
		}
		return true
	}
	switch o.Type {
	case "trojan":
		m["type"], m["password"], m["udp"] = "trojan", o.Password, true
		setTLS("sni")
		if !setNet() {
			return nil, false
		}
	case "vless":
		m["type"], m["uuid"], m["udp"] = "vless", o.UUID, true
		if o.Flow != "" {
			m["flow"] = o.Flow
		}
		if t.on {
			m["tls"] = true
		}
		setTLS("servername")
		if !setNet() {
			return nil, false
		}
	case "vmess":
		m["type"], m["uuid"], m["alterId"], m["cipher"], m["udp"] = "vmess", o.UUID, o.AlterID, orStr(o.Security, "auto"), true
		if t.on {
			m["tls"] = true
		}
		setTLS("servername")
		if !setNet() {
			return nil, false
		}
	case "shadowsocks":
		m["type"], m["cipher"], m["password"], m["udp"] = "ss", o.Method, o.Password, true
		if o.Plugin != "" {
			w.proxy(p.Name, "Clash 订阅暂不转换 shadowsocks 插件 %s，已跳过", o.Plugin)
			return nil, false
		}
		if len(p.Wrapper) > 0 {
			wo, err := parseOut(p.Wrapper)
			if err != nil || wo.Type != "shadowtls" {
				w.proxy(p.Name, "节点数据无法解析，已跳过")
				return nil, false
			}
			wt := tlsOf(wo, "")
			opts := map[string]any{"host": wt.sni, "password": wo.Password, "version": 3}
			m["plugin"], m["plugin-opts"] = "shadow-tls", opts
			m["client-fingerprint"] = orStr(wt.fp, "chrome")
			m["server"], m["port"] = wo.Server, wo.ServerPort
			delete(m, "udp")
			if o.UoT {
				m["udp-over-tcp"] = true
				m["udp"] = true
			}
		}
	case "hysteria2":
		m["type"], m["password"] = "hysteria2", o.Password
		if ot, pw := o.obfs(); ot != "" {
			m["obfs"], m["obfs-password"] = ot, pw
		}
		setTLS("sni")
	case "hysteria":
		m["type"], m["auth-str"], m["protocol"] = "hysteria", o.AuthStr, "udp"
		m["up"], m["down"] = strconv.Itoa(max(o.UpMbps, 1))+" Mbps", strconv.Itoa(max(o.DownMbps, 1))+" Mbps"
		if _, pw := o.obfs(); pw != "" {
			m["obfs"] = pw
		}
		setTLS("sni")
	case "tuic":
		m["type"], m["uuid"], m["password"] = "tuic", o.UUID, o.Password
		m["congestion-controller"] = orStr(o.Congestion, "bbr")
		m["udp-relay-mode"] = orStr(o.UDPRelay, "native")
		m["reduce-rtt"] = true
		setTLS("sni")
	case "anytls":
		m["type"], m["password"], m["udp"] = "anytls", o.Password, true
		setTLS("sni")
	case "socks":
		m["type"], m["udp"] = "socks5", true
		if o.Username != "" {
			m["username"], m["password"] = o.Username, o.Password
		}
	case "http":
		m["type"] = "http"
		if o.Username != "" {
			m["username"], m["password"] = o.Username, o.Password
		}
		if t.on {
			m["tls"] = true
			setTLS("sni")
		}
	default:
		w.proxy(p.Name, "Clash 不支持 %s 协议，已跳过", o.Type)
		return nil, false
	}
	return m, true
}

func orSlash(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// quanxProxy converts p into a Quantumult X server_local line.
func quanxProxy(p Proxy, w *warner) (string, bool) {
	o, err := parseOut(p.Outbound)
	if err != nil {
		w.proxy(p.Name, "节点数据无法解析，已跳过")
		return "", false
	}
	if len(p.Wrapper) > 0 {
		w.proxy(p.Name, "Quantumult X 不支持 ShadowTLS，已跳过")
		return "", false
	}
	t := tlsOf(o, p.CertSHA256)
	hp := hostPort(o.Server, o.ServerPort)
	var parts []string
	tlsParts := func(obfsHost bool) {
		if t.sni != "" {
			if obfsHost {
				parts = append(parts, "obfs-host="+t.sni)
			} else {
				parts = append(parts, "tls-host="+t.sni)
			}
		}
		if t.insecure || t.pinned {
			parts = append(parts, "tls-verification=false")
			if t.pinned {
				w.proxy(p.Name, "自签名证书无法在 Quantumult X 中固定，已关闭证书校验")
			}
		} else {
			parts = append(parts, "tls-verification=true")
		}
	}
	transport := ""
	if o.Transport != nil {
		transport = o.Transport.Type
	}
	switch o.Type {
	case "shadowsocks":
		if o.Plugin != "" {
			w.proxy(p.Name, "Quantumult X 订阅暂不转换 shadowsocks 插件，已跳过")
			return "", false
		}
		parts = append(parts, "shadowsocks="+hp, "method="+o.Method, "password="+o.Password, "udp-relay=true")
	case "trojan":
		switch transport {
		case "":
			parts = append(parts, "trojan="+hp, "password="+o.Password, "over-tls=true")
			tlsParts(false)
		case "ws":
			parts = append(parts, "trojan="+hp, "password="+o.Password, "obfs=wss", "obfs-uri="+orSlash(o.Transport.Path))
			tlsParts(true)
		default:
			w.proxy(p.Name, "Quantumult X 不支持 trojan + %s，已跳过", transport)
			return "", false
		}
		parts = append(parts, "udp-relay=true")
	case "vmess", "vless":
		if o.Type == "vless" && t.reality {
			parts = append(parts, "vless="+hp, "method=none", "password="+o.UUID, "obfs=over-tls")
			if t.sni != "" {
				parts = append(parts, "obfs-host="+t.sni)
			}
			parts = append(parts, "reality-base64-pubkey="+t.pub, "reality-hex-shortid="+t.sid)
			if o.Flow != "" {
				parts = append(parts, "vless-flow="+o.Flow)
			}
			break
		}
		method := "chacha20-ietf-poly1305"
		if o.Type == "vless" {
			method = "none"
		}
		parts = append(parts, o.Type+"="+hp, "method="+method, "password="+o.UUID)
		switch {
		case transport == "ws" && t.on:
			parts = append(parts, "obfs=wss", "obfs-uri="+orSlash(o.Transport.Path))
			tlsParts(true)
		case transport == "ws":
			parts = append(parts, "obfs=ws", "obfs-uri="+orSlash(o.Transport.Path))
			if h := o.wsHost(); h != "" {
				parts = append(parts, "obfs-host="+h)
			}
		case transport == "" && t.on:
			parts = append(parts, "obfs=over-tls")
			tlsParts(true)
		case transport == "":
		default:
			w.proxy(p.Name, "Quantumult X 不支持 %s + %s，已跳过", o.Type, transport)
			return "", false
		}
		if o.Type == "vless" && o.Flow != "" {
			parts = append(parts, "vless-flow="+o.Flow)
		}
		parts = append(parts, "udp-relay=true")
	case "http":
		parts = append(parts, "http="+hp)
		if o.Username != "" {
			parts = append(parts, "username="+o.Username, "password="+o.Password)
		}
		if t.on {
			parts = append(parts, "over-tls=true")
			tlsParts(false)
		}
	case "socks":
		parts = append(parts, "socks5="+hp)
		if o.Username != "" {
			parts = append(parts, "username="+o.Username, "password="+o.Password)
		}
		parts = append(parts, "udp-relay=true")
	default:
		w.proxy(p.Name, "Quantumult X 不支持 %s 协议，已跳过（可以改用分享链接导入）", o.Type)
		return "", false
	}
	parts = append(parts, "tag="+p.Name)
	return strings.Join(parts, ", "), true
}

func hostPort(h string, p int) string {
	if strings.Contains(h, ":") {
		return fmt.Sprintf("[%s]:%d", h, p)
	}
	return fmt.Sprintf("%s:%d", h, p)
}
