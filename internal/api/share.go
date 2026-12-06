package api

// GET /api/nodes/{id}/share (v0.9): share links / sing-box JSON of a node.
// Generated nodes get links built from their server spec; imported nodes
// return their original link. Nothing here is ever logged.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

const (
	shareWarnSelfSigned = "分享链接装不下证书指纹，其它 App 导入后会跳过证书校验；Switchyard 自己用时是安全的。想要干净的链接请用 Reality 或自己的域名。"
	shareWarnNoLink     = "此协议没有通用分享链接，可复制 sing-box 配置"
	shareWarnPlain      = "这是不加密的代理，只适合在自己的网络里临时使用"
	shareWarnViaRelay   = "此节点在 Switchyard 里经由中转机，分享出去的链接是直连出口服务器的。"
	shareWarnPending    = "服务器有改动未部署，链接以部署后为准。"
	// shareWarnViaTwin: a 「· 经 X」 variant (额外中转) is shared as its node
	shareWarnViaTwin = "这是经额外中转「%[1]s」的节点，但分享出去的链接和原节点的一样，是直连出口服务器的，不经过「%[1]s」。想让别人经「%[1]s」连接，请把他加进「订阅」。"
)

type shareLink struct {
	Kind    string `json:"kind"` // uri
	Text    string `json:"text"`
	Warning string `json:"warning,omitempty"`
}

func hostPortStr(h string, p int) string { return net.JoinHostPort(h, strconv.Itoa(p)) }

// ShareLinks builds the share links of the node generated for sp.
func ShareLinks(r model.Relay, sp model.InboundSpec, sec model.ServerSecrets, name string) ([]shareLink, string) {
	return shareLinksAt(r, sp, sec, name, r.DialAddress(), r.PublicPort(sp.Port))
}

// ForwardedShareLinks are the share links of the node generated for sp when
// it is dialled at host:port, a 转发端口 of a relay (relay.ForwardedOutbound).
func ForwardedShareLinks(r model.Relay, sp model.InboundSpec, sec model.ServerSecrets, name, host string, port int) []shareLink {
	l, _ := shareLinksAt(r, sp, sec, name, host, port)
	return l
}

// shareLinksAt builds the share links of the node generated for sp, dialled
// at host:port. When that is not the server itself and the server has a
// name, the HTTP host of the transport keeps naming it.
func shareLinksAt(r model.Relay, sp model.InboundSpec, sec model.ServerSecrets, name, host string, port int) ([]shareLink, string) {
	s, ok := sec.Inbounds[sp.Key]
	if !ok {
		return []shareLink{}, "服务器密钥不可用，请先重新部署"
	}
	httpHost := ""
	if orig := r.DialAddress(); !strings.EqualFold(orig, host) && net.ParseIP(orig) == nil && (sp.Transport == "ws" || sp.Transport == "httpupgrade" || sp.Transport == "http") {
		httpHost = orig
	}
	sp.Port = port
	hp := hostPortStr(host, sp.Port)
	frag := "#" + url.PathEscape(name)
	selfTLS := sp.Security == "tls" && sp.TLSMode != "acme"
	sni := relay.CertDNSName
	if sp.TLSMode == "acme" {
		sni = sp.Domain
	}
	warn := ""
	if selfTLS {
		warn = shareWarnSelfSigned
	}
	q := url.Values{}
	transport := func() {
		t := sp.Transport
		if t == "" {
			t = "tcp"
		}
		q.Set("type", t)
		if sp.Path != "" {
			q.Set("path", sp.Path)
		}
		if sp.ServiceName != "" {
			q.Set("serviceName", sp.ServiceName)
		}
		if httpHost != "" {
			q.Set("host", httpHost)
		}
	}
	tlsParams := func() {
		switch sp.Security {
		case "reality":
			q.Set("security", "reality")
			q.Set("sni", sp.RealityTarget)
			q.Set("fp", "chrome")
			q.Set("pbk", s.RealityPublic)
			q.Set("sid", s.ShortID)
		case "tls":
			q.Set("security", "tls")
			q.Set("sni", sni)
			q.Set("fp", "chrome")
			if selfTLS {
				q.Set("allowInsecure", "1")
			}
		default:
			q.Set("security", "none")
		}
	}
	one := func(text string) []shareLink { return []shareLink{{Kind: "uri", Text: text, Warning: warn}} }
	switch sp.Protocol {
	case "vless":
		q.Set("encryption", "none")
		transport()
		tlsParams()
		if sp.Flow != "" {
			q.Set("flow", sp.Flow)
		}
		return one("vless://" + s.UUID + "@" + hp + "?" + q.Encode() + frag), warn
	case "trojan":
		transport()
		tlsParams()
		return one("trojan://" + url.PathEscape(s.Password) + "@" + hp + "?" + q.Encode() + frag), warn
	case "vmess":
		v := map[string]any{"v": "2", "ps": name, "add": host, "port": strconv.Itoa(sp.Port), "id": s.UUID, "aid": "0",
			"scy": "auto", "net": orTCP(sp.Transport), "type": "none", "host": httpHost, "path": sp.Path, "tls": ""}
		if sp.Transport == "grpc" {
			v["path"] = sp.ServiceName
		}
		if sp.Security == "tls" {
			v["tls"], v["sni"], v["fp"] = "tls", sni, "chrome"
			if selfTLS {
				v["allowInsecure"] = true
			}
		}
		b, _ := json.Marshal(v)
		return one("vmess://" + base64.StdEncoding.EncodeToString(b)), warn
	case "shadowsocks":
		ui := base64.RawURLEncoding.EncodeToString([]byte(sp.Method + ":" + s.Password))
		return one("ss://" + ui + "@" + hp + frag), ""
	case "hysteria2":
		q.Set("sni", sni)
		if selfTLS {
			q.Set("insecure", "1")
			if sec.Cert != nil {
				q.Set("pinSHA256", relay.CertDERSHA256(sec.Cert.CertPEM))
			}
		}
		if sp.Obfs != "" {
			q.Set("obfs", sp.Obfs)
			q.Set("obfs-password", s.ObfsPassword)
		}
		return one("hysteria2://" + url.PathEscape(s.Password) + "@" + hp + "/?" + q.Encode() + frag), warn
	case "tuic":
		q.Set("congestion_control", sp.Congestion)
		q.Set("udp_relay_mode", "native")
		q.Set("alpn", "h3")
		q.Set("sni", sni)
		if selfTLS {
			q.Set("allow_insecure", "1")
		}
		return one("tuic://" + s.UUID + ":" + url.PathEscape(s.Password) + "@" + hp + "?" + q.Encode() + frag), warn
	case "anytls":
		if sp.Security == "reality" {
			return []shareLink{}, shareWarnNoLink
		}
		q.Set("sni", sni)
		q.Set("fp", "chrome")
		if selfTLS {
			q.Set("insecure", "1")
		}
		return one("anytls://" + url.PathEscape(s.Password) + "@" + hp + "?" + q.Encode() + frag), warn
	case "socks", "mixed":
		return []shareLink{{Kind: "uri", Text: "socks5://" + userOf(s) + ":" + url.PathEscape(s.Password) + "@" + hp + frag, Warning: shareWarnPlain}}, shareWarnPlain
	case "http":
		if sp.Security == "tls" {
			if selfTLS {
				q.Set("insecure", "1")
			}
			q.Set("sni", sni)
			return one("https://" + userOf(s) + ":" + url.PathEscape(s.Password) + "@" + hp + "?" + q.Encode() + frag), warn
		}
		return []shareLink{{Kind: "uri", Text: "http://" + userOf(s) + ":" + url.PathEscape(s.Password) + "@" + hp + frag, Warning: shareWarnPlain}}, shareWarnPlain
	}
	return []shareLink{}, shareWarnNoLink
}

func orTCP(t string) string {
	if t == "" {
		return "tcp"
	}
	return t
}

func (s *Server) handleNodeShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var ob map[string]any
	_ = json.Unmarshal(n.Outbound, &ob)
	if ob == nil {
		ob = map[string]any{}
	}
	ob["tag"] = n.Name
	if n.ServerID == nil {
		links := []shareLink{}
		warn := ""
		if n.ShareLink != "" {
			links = append(links, shareLink{Kind: "uri", Text: n.ShareLink})
		} else {
			warn = "此节点不是从分享链接导入的，可复制 sing-box 配置"
		}
		writeJSON(w, http.StatusOK, map[string]any{"links": links, "singbox": ob, "qr": len(links) > 0, "warning": warn})
		return
	}
	rl, err := s.st.GetRelay(ctx, *n.ServerID)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var spec *model.InboundSpec
	for i := range rl.Inbounds {
		if rl.Inbounds[i].Key == n.ServerInbound {
			spec = &rl.Inbounds[i]
		}
	}
	if spec == nil {
		writeJSON(w, http.StatusOK, map[string]any{"links": []shareLink{}, "singbox": ob, "qr": false,
			"warning": "这个协议已从服务器移除，重新部署后节点会被删除"})
		return
	}
	sec, err := s.sealer.OpenSecrets(rl.ID, rl.InboundSecrets)
	if err != nil {
		writeCode(w, http.StatusConflict, relay.CodeSecretsLost, "服务器密钥丢失，需要重新生成", nil)
		return
	}
	links, warn := ShareLinks(rl, *spec, sec, n.Name)
	var extra []string
	switch {
	case n.ViaTwin && n.RelayID != nil:
		name := fmt.Sprintf("#%d", *n.RelayID)
		if v, err := s.st.GetRelay(ctx, *n.RelayID); err == nil {
			name = v.Name
		}
		extra = append(extra, fmt.Sprintf(shareWarnViaTwin, name))
	case n.RelayID != nil:
		extra = append(extra, shareWarnViaRelay)
	}
	if s.pendingDeployOf(r.Context(), rl) {
		extra = append(extra, shareWarnPending)
	}
	if len(extra) > 0 {
		warn = strings.Join(append(extra, warn), " ")
	}
	if len(n.Wrapper) > 0 {
		var wr map[string]any
		_ = json.Unmarshal(n.Wrapper, &wr)
		wr["tag"] = n.Name + "-stls"
		ob["detour"] = n.Name + "-stls"
		writeJSON(w, http.StatusOK, map[string]any{"links": links, "singbox": []any{ob, wr}, "qr": false, "warning": strings.TrimSpace(warn)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links, "singbox": ob, "qr": len(links) > 0, "warning": strings.TrimSpace(warn)})
}

// userOf is the proxy user name of s ("u" = the owner).
func userOf(s model.InboundSecret) string {
	if s.Username != "" {
		return url.PathEscape(s.Username)
	}
	return "u"
}
