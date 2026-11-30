package linkparse

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// rawLink is a share link split into its components without the
// normalisation url.Parse does (which breaks on base64 userinfo, '+', …).
type rawLink struct {
	Scheme   string
	User     string // percent-decoded userinfo, "" if absent
	HasUser  bool
	Host     string // without brackets
	PortStr  string
	Path     string
	Query    query
	Fragment string // percent-decoded
}

type query map[string]string

func (q query) get(keys ...string) string {
	for _, k := range keys {
		if v, ok := q[strings.ToLower(k)]; ok && v != "" {
			return v
		}
	}
	return ""
}

func (q query) bool(keys ...string) bool {
	switch strings.ToLower(q.get(keys...)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func unescape(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}
	return s
}

func parseQuery(s string) query {
	q := query{}
	for _, kv := range strings.FieldsFunc(s, func(r rune) bool { return r == '&' }) {
		k, v, _ := strings.Cut(kv, "=")
		k = strings.ToLower(unescape(k))
		if _, dup := q[k]; !dup {
			q[k] = unescape(v)
		}
	}
	return q
}

func splitLink(s string) (*rawLink, error) {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return nil, errors.New("不是有效的分享链接")
	}
	l := &rawLink{Scheme: strings.ToLower(scheme), Query: query{}}
	if i := strings.Index(rest, "#"); i >= 0 {
		l.Fragment = unescape(rest[i+1:])
		rest = rest[:i]
	}
	if i := strings.Index(rest, "?"); i >= 0 {
		l.Query = parseQuery(rest[i+1:])
		rest = rest[:i]
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		l.User, l.HasUser = unescape(rest[:i]), true
		rest = rest[i+1:]
	}
	if i := strings.Index(rest, "/"); i >= 0 {
		l.Path = rest[i:]
		rest = rest[:i]
	}
	if rest == "" {
		return nil, errors.New("缺少服务器地址")
	}
	if strings.HasPrefix(rest, "[") {
		end := strings.Index(rest, "]")
		if end < 0 {
			return nil, errors.New("IPv6 地址缺少 ]")
		}
		l.Host = rest[1:end]
		l.PortStr = strings.TrimPrefix(rest[end+1:], ":")
	} else if strings.Count(rest, ":") > 1 && !strings.Contains(rest, ",") {
		// bare IPv6 without port
		if h, p, err := net.SplitHostPort(rest); err == nil {
			l.Host, l.PortStr = h, p
		} else {
			l.Host = rest
		}
	} else if h, p, ok := strings.Cut(rest, ":"); ok {
		l.Host, l.PortStr = h, p
	} else {
		l.Host = rest
	}
	return l, nil
}

// port parses the port; multi-port specs ("443,20000-30000") use the first.
func (l *rawLink) port(def int) (int, error) {
	p := l.PortStr
	if p == "" {
		if def > 0 {
			return def, nil
		}
		return 0, errors.New("缺少端口")
	}
	if i := strings.IndexAny(p, ",-"); i > 0 {
		p = p[:i]
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("端口无效: %s", l.PortStr)
	}
	return n, nil
}

func isIP(h string) bool { return net.ParseIP(h) != nil }

// decodeB64 accepts std/URL alphabets, padded or not, ignoring whitespace.
func decodeB64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "=")
	if strings.ContainsAny(s, "-_") {
		return base64.RawURLEncoding.DecodeString(s)
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func parseLink(line string) (model.Node, error) {
	scheme, _, _ := strings.Cut(line, "://")
	switch strings.ToLower(scheme) {
	case "vmess":
		return parseVMess(line)
	case "ss":
		return parseSS(line)
	}
	l, err := splitLink(line)
	if err != nil {
		return model.Node{}, err
	}
	var s *spec
	switch l.Scheme {
	case "vless":
		s, err = vlessSpec(l)
	case "trojan":
		s, err = trojanSpec(l)
	case "hysteria2", "hy2":
		s, err = hy2Spec(l)
	case "tuic":
		s, err = tuicSpec(l)
	case "socks", "socks5", "socks5h":
		s, err = socksSpec(l)
	case "http", "https":
		s, err = httpSpec(l)
	case "anytls":
		s, err = anytlsSpec(l)
	default:
		return model.Node{}, fmt.Errorf("不支持的协议: %s", l.Scheme)
	}
	if err != nil {
		return model.Node{}, err
	}
	return s.node(line)
}

func baseSpec(l *rawLink, typ string, defPort int) (*spec, error) {
	p, err := l.port(defPort)
	if err != nil {
		return nil, err
	}
	return &spec{Type: typ, Name: l.Fragment, Server: l.Host, Port: p}, nil
}

// applyTransport reads the v2ray-style transport/TLS query parameters
// shared by vless and trojan.
func applyTransport(s *spec, q query) error {
	typ := q.get("type", "network")
	if strings.EqualFold(typ, "tcp") && strings.EqualFold(q.get("headertype"), "http") {
		typ = "http"
	}
	net, ok := normNet(typ)
	if !ok {
		return fmt.Errorf("不支持的传输层: %s", typ)
	}
	s.Net = net
	s.Path = q.get("path")
	s.Host = splitList(q.get("host"))
	s.ServiceName = q.get("servicename", "serviceName")
	if s.Net == "grpc" && s.ServiceName == "" {
		s.ServiceName = s.Path
	}
	s.SNI = q.get("sni", "peer", "servername")
	s.FP = q.get("fp", "fingerprint")
	s.ALPN = splitList(q.get("alpn"))
	s.Insecure = q.bool("allowinsecure", "insecure", "skip-cert-verify")
	return nil
}

func vlessSpec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "vless", 0)
	if err != nil {
		return nil, err
	}
	s.UUID = l.User
	if e := l.Query.get("encryption"); e != "" && e != "none" {
		return nil, fmt.Errorf("不支持的 vless encryption: %s", e)
	}
	if err := applyTransport(s, l.Query); err != nil {
		return nil, err
	}
	s.Flow = l.Query.get("flow")
	switch sec := strings.ToLower(l.Query.get("security")); sec {
	case "", "none":
	case "tls", "xtls":
		s.TLS = true
	case "reality":
		s.TLS = true
		s.RealityPBK = l.Query.get("pbk", "publickey")
		s.RealitySID = l.Query.get("sid", "shortid")
		if s.RealityPBK == "" {
			return nil, errors.New("reality 缺少 pbk")
		}
	default:
		return nil, fmt.Errorf("不支持的 security: %s", sec)
	}
	return s, nil
}

func trojanSpec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "trojan", 443)
	if err != nil {
		return nil, err
	}
	s.Password = l.User
	if err := applyTransport(s, l.Query); err != nil {
		return nil, err
	}
	switch sec := strings.ToLower(l.Query.get("security")); sec {
	case "none":
	case "reality":
		s.TLS = true
		s.RealityPBK = l.Query.get("pbk")
		s.RealitySID = l.Query.get("sid")
	default:
		s.TLS = true
	}
	return s, nil
}

func hy2Spec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "hysteria2", 443)
	if err != nil {
		return nil, err
	}
	s.Password = l.User
	if s.Password == "" {
		s.Password = l.Query.get("auth", "password")
	}
	q := l.Query
	s.SNI = q.get("sni", "peer")
	s.Insecure = q.bool("insecure", "allowinsecure")
	s.ALPN = splitList(q.get("alpn"))
	if o := q.get("obfs"); o != "" && o != "none" {
		s.ObfsType = strings.ToLower(o)
		s.ObfsPassword = q.get("obfs-password", "obfs_password", "obfspassword")
	}
	return s, nil
}

func tuicSpec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "tuic", 443)
	if err != nil {
		return nil, err
	}
	s.UUID, s.Password, _ = strings.Cut(l.User, ":")
	q := l.Query
	if s.Password == "" {
		s.Password = q.get("password")
	}
	s.Congestion = strings.ToLower(q.get("congestion_control", "congestion-control", "congestion_controller"))
	s.UDPRelay = strings.ToLower(q.get("udp_relay_mode", "udp-relay-mode"))
	s.ALPN = splitList(q.get("alpn"))
	s.SNI = q.get("sni", "peer")
	s.Insecure = q.bool("allow_insecure", "allowinsecure", "insecure")
	s.DisableSNI = q.bool("disable_sni", "disable-sni")
	return s, nil
}

// userPass splits "user:pass"; when there is no colon the userinfo may be base64.
func userPass(u string) (string, string) {
	if !strings.Contains(u, ":") {
		if b, err := decodeB64(u); err == nil && strings.Contains(string(b), ":") {
			u = string(b)
		}
	}
	user, pass, _ := strings.Cut(u, ":")
	return user, pass
}

func socksSpec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "socks", 1080)
	if err != nil {
		return nil, err
	}
	s.Username, s.Password = userPass(l.User)
	return s, nil
}

func httpSpec(l *rawLink) (*spec, error) {
	def := 80
	if l.Scheme == "https" {
		def = 443
	}
	s, err := baseSpec(l, "http", def)
	if err != nil {
		return nil, err
	}
	s.Username, s.Password = userPass(l.User)
	if l.Scheme == "https" {
		s.TLS = true
		s.SNI = l.Query.get("sni", "peer")
		s.Insecure = l.Query.bool("insecure", "allowinsecure", "skip-cert-verify")
	}
	return s, nil
}

func anytlsSpec(l *rawLink) (*spec, error) {
	s, err := baseSpec(l, "anytls", 443)
	if err != nil {
		return nil, err
	}
	s.Password = l.User
	s.SNI = l.Query.get("sni", "peer")
	s.Insecure = l.Query.bool("insecure", "allowinsecure")
	s.FP = l.Query.get("fp")
	s.ALPN = splitList(l.Query.get("alpn"))
	return s, nil
}

// ---------------------------------------------------------------------------
// vmess: v2rayN (base64 JSON) and Shadowrocket / Kitsunebi
// (base64 "cipher:uuid@host:port" + query, e.g.
// vmess://YXV0bzp1dWlkQGhvc3Q6NDQz?remarks=x&obfs=websocket&path=/&tls=1)
// ---------------------------------------------------------------------------

func parseVMess(line string) (model.Node, error) {
	body := strings.TrimSpace(line[len("vmess://"):])
	frag := ""
	if i := strings.Index(body, "#"); i >= 0 {
		body, frag = body[:i], unescape(body[i+1:])
	}
	// the base64 alphabets have no '?': anything after it is a query
	var q query
	if i := strings.Index(body, "?"); i >= 0 {
		body, q = body[:i], parseQuery(body[i+1:])
	}
	b, err := decodeB64(body)
	if trimmed := strings.TrimSuffix(body, "/"); trimmed != body {
		// vmess://BASE64/?…: '/' is also a base64 character, and lenient
		// decoding turns it into a junk trailing byte instead of an error,
		// so decode both and keep the one whose content makes sense
		if tb, terr := decodeB64(trimmed); terr == nil && (err != nil || !vmessPayloadOK(b) && vmessPayloadOK(tb)) {
			b, err = tb, nil
		}
	}
	if err != nil {
		return model.Node{}, errors.New("vmess 链接不是有效的 base64")
	}
	if dec := strings.TrimSpace(string(b)); !strings.HasPrefix(dec, "{") {
		return parseVMessURI(dec, q, frag, line)
	}
	if frag == "" {
		frag = q.get("remarks", "remark")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return model.Node{}, errors.New("vmess 链接内容不是 JSON")
	}
	g := func(k string) string { return anyString(m[k]) }
	port, err := strconv.Atoi(strings.TrimSpace(g("port")))
	if err != nil {
		return model.Node{}, fmt.Errorf("端口无效: %s", g("port"))
	}
	s := &spec{Type: "vmess", Name: g("ps"), Server: g("add"), Port: port, UUID: g("id"), Security: g("scy")}
	if s.Name == "" {
		s.Name = frag
	}
	if aid := g("aid"); aid != "" {
		s.AlterID, _ = strconv.Atoi(aid)
	}
	netw := g("net")
	if strings.EqualFold(netw, "tcp") && strings.EqualFold(g("type"), "http") {
		netw = "http"
	}
	n, ok := normNet(netw)
	if !ok {
		return model.Node{}, fmt.Errorf("不支持的传输层: %s", netw)
	}
	s.Net = n
	s.Path = g("path")
	s.Host = splitList(g("host"))
	if s.Net == "grpc" {
		s.ServiceName = s.Path
		s.Path = ""
	}
	if t := strings.ToLower(g("tls")); t == "tls" || t == "true" || t == "1" {
		s.TLS = true
		s.SNI = g("sni")
		if s.SNI == "" && len(s.Host) > 0 {
			s.SNI = s.Host[0]
		}
		s.ALPN = splitList(g("alpn"))
		s.FP = g("fp")
		s.Insecure = anyBool(m["allowInsecure"]) || anyBool(m["skip-cert-verify"])
	}
	return s.node(line)
}

// vmessPayloadOK reports whether a decoded vmess body is a JSON object or a
// "[cipher:]uuid@host:port" with a numeric port.
func vmessPayloadOK(b []byte) bool {
	d := strings.TrimSpace(string(b))
	if strings.HasPrefix(d, "{") {
		return json.Valid([]byte(d))
	}
	at := strings.LastIndex(d, "@")
	if at < 0 {
		return false
	}
	_, p, err := net.SplitHostPort(d[at+1:])
	if err != nil {
		return false
	}
	_, err = strconv.Atoi(p)
	return err == nil
}

// parseVMessURI parses the Shadowrocket / Kitsunebi vmess form: dec is the
// decoded "cipher:uuid@host:port" (cipher optional), q the query.
func parseVMessURI(dec string, q query, frag, line string) (model.Node, error) {
	at := strings.LastIndex(dec, "@")
	if at < 0 {
		return model.Node{}, errors.New("vmess 链接内容既不是 JSON，也不是 加密方式:UUID@地址:端口")
	}
	user, hostport := dec[:at], dec[at+1:]
	cipher, uuid, ok := strings.Cut(user, ":")
	if !ok {
		cipher, uuid = "", user
	}
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(hostport))
	if err != nil {
		return model.Node{}, fmt.Errorf("vmess 地址无效: %s", hostport)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return model.Node{}, fmt.Errorf("端口无效: %s", portStr)
	}
	s := &spec{Type: "vmess", Name: q.get("remarks", "remark", "name"), Server: host, Port: port,
		UUID: strings.TrimSpace(uuid), Security: strings.TrimSpace(cipher)}
	if s.Name == "" {
		s.Name = frag
	}
	if aid := q.get("alterid", "aid"); aid != "" {
		s.AlterID, _ = strconv.Atoi(aid)
	}
	netw := q.get("obfs", "network", "net", "type")
	n, ok := normNet(netw)
	if !ok {
		return model.Node{}, fmt.Errorf("不支持的传输层: %s", netw)
	}
	s.Net = n
	// Shadowrocket obfsParam is the Host header, plain or JSON {"Host": …}
	hostKeys := []string{"obfsparam", "host", "wshost", "ws.host"} // Kitsunebi: wsHost / wsPath
	host2 := q.get(hostKeys...)
	if strings.HasPrefix(strings.TrimSpace(host2), "{") {
		var hm map[string]any
		host2 = ""
		if json.Unmarshal([]byte(q.get(hostKeys...)), &hm) == nil {
			host2 = anyString(hm["Host"])
			if host2 == "" {
				host2 = anyString(hm["host"])
			}
		}
	}
	switch s.Net {
	case "": // plain TCP: path / host only matter to a transport
	case "grpc":
		s.ServiceName = q.get("servicename", "path")
	default:
		s.Path = q.get("path", "wspath", "ws.path")
		s.Host = splitList(host2)
	}
	if q.bool("tls") || strings.EqualFold(q.get("security"), "tls") {
		s.TLS = true
		s.SNI = q.get("peer", "sni")
		if s.SNI == "" && len(s.Host) > 0 {
			s.SNI = s.Host[0]
		}
		s.ALPN = splitList(q.get("alpn"))
		s.FP = q.get("fp")
		s.Insecure = q.bool("allowinsecure", "insecure", "skip-cert-verify")
	}
	return s.node(line)
}

func anyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

func anyBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(x) {
		case "1", "true", "yes", "on":
			return true
		}
	case float64:
		return x != 0
	case int:
		return x != 0
	}
	return false
}

// ---------------------------------------------------------------------------
// shadowsocks
// ---------------------------------------------------------------------------

func parseSS(line string) (model.Node, error) {
	body := line[len("ss://"):]
	frag := ""
	if i := strings.Index(body, "#"); i >= 0 {
		body, frag = body[:i], unescape(body[i+1:])
	}
	var q query
	if i := strings.Index(body, "?"); i >= 0 {
		q = parseQuery(body[i+1:])
		body = body[:i]
	}
	body = strings.TrimSuffix(body, "/")
	if !strings.Contains(body, "@") {
		// legacy: base64(method:password@host:port)
		b, err := decodeB64(body)
		if err != nil {
			return model.Node{}, errors.New("ss 链接不是有效的 base64")
		}
		body = string(b)
		if !strings.Contains(body, "@") {
			return model.Node{}, errors.New("ss 链接格式无效")
		}
	}
	rebuilt := "ss://" + body
	l, err := splitLink(rebuilt)
	if err != nil {
		return model.Node{}, err
	}
	s, err := baseSpec(l, "shadowsocks", 0)
	if err != nil {
		return model.Node{}, err
	}
	s.Name = frag
	ui := l.User
	if !strings.Contains(ui, ":") {
		b, err := decodeB64(ui)
		if err != nil || !strings.Contains(string(b), ":") {
			return model.Node{}, errors.New("ss 用户信息无效")
		}
		ui = string(b)
	}
	s.Method, s.Password, _ = strings.Cut(ui, ":")
	if p := q.get("plugin"); p != "" {
		s.Plugin, s.PluginOpts, err = ssPlugin(p)
		if err != nil {
			return model.Node{}, err
		}
	}
	return s.node(line)
}

// ssPlugin converts a SIP003 plugin string ("obfs-local;obfs=http;obfs-host=x").
func ssPlugin(p string) (string, string, error) {
	name, opts, _ := strings.Cut(p, ";")
	switch name {
	case "obfs-local", "simple-obfs", "obfs":
		return "obfs-local", opts, nil
	case "v2ray-plugin":
		return "v2ray-plugin", opts, nil
	}
	return "", "", fmt.Errorf("不支持的 ss 插件: %s", name)
}
