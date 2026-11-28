package linkparse

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// spec is the protocol-neutral description every input format is reduced to
// before it is rendered as a sing-box outbound.
type spec struct {
	Type   string // sing-box outbound type
	Name   string
	Server string
	Port   int

	UUID     string
	Password string
	Username string
	Method   string // shadowsocks cipher
	Flow     string // vless
	Security string // vmess cipher
	AlterID  int

	Plugin     string // shadowsocks: obfs-local | v2ray-plugin
	PluginOpts string

	TLS        bool
	SNI        string
	Insecure   bool
	ALPN       []string
	FP         string
	RealityPBK string
	RealitySID string
	DisableSNI bool

	Net         string // "", ws, grpc, http, httpupgrade
	Path        string
	Host        []string
	ServiceName string
	EarlyData   int
	EarlyHeader string

	ObfsType     string // hysteria2
	ObfsPassword string

	Congestion string // tuic
	UDPRelay   string

	NoUDP bool // source explicitly disabled UDP (Clash udp: false)
}

var knownFingerprints = map[string]bool{
	"chrome": true, "firefox": true, "edge": true, "safari": true, "360": true,
	"qq": true, "ios": true, "android": true, "random": true, "randomized": true,
}

var errUnsupported = errors.New("unsupported")

// build renders s as a sing-box outbound (without "tag").
func (s *spec) build() (map[string]any, error) {
	s.Server = strings.TrimSpace(s.Server)
	s.Server = strings.TrimSuffix(strings.TrimPrefix(s.Server, "["), "]")
	if s.Server == "" {
		return nil, errors.New("缺少服务器地址")
	}
	if s.Port < 1 || s.Port > 65535 {
		return nil, fmt.Errorf("端口无效: %d", s.Port)
	}
	o := map[string]any{"type": s.Type, "server": s.Server, "server_port": s.Port}
	needTLS := false
	switch s.Type {
	case "vless":
		if s.UUID == "" {
			return nil, errors.New("缺少 uuid")
		}
		o["uuid"] = s.UUID
		if s.Flow != "" {
			if s.Net != "" {
				// xtls flow only works over raw TCP
				s.Flow = ""
			} else {
				f, err := normFlow(s.Flow)
				if err != nil {
					return nil, err
				}
				if f != "" {
					o["flow"] = f
				}
			}
		}
	case "vmess":
		if s.UUID == "" {
			return nil, errors.New("缺少 uuid")
		}
		o["uuid"] = s.UUID
		sec := strings.ToLower(s.Security)
		switch sec {
		case "", "auto":
			sec = "auto"
		case "none", "zero", "aes-128-gcm", "chacha20-poly1305", "aes-128-ctr":
		default:
			return nil, fmt.Errorf("不支持的 vmess 加密: %s", s.Security)
		}
		o["security"] = sec
		if s.AlterID > 0 {
			o["alter_id"] = s.AlterID
		}
	case "shadowsocks":
		if s.Method == "" {
			return nil, errors.New("缺少加密方式")
		}
		if !ssMethods[strings.ToLower(s.Method)] {
			return nil, fmt.Errorf("不支持的 shadowsocks 加密: %s", s.Method)
		}
		method := strings.ToLower(s.Method)
		if method == "plain" {
			method = "none"
		}
		if err := checkSS2022Key(method, s.Password); err != nil {
			return nil, err
		}
		o["method"] = method
		o["password"] = s.Password
		if s.Plugin != "" {
			o["plugin"] = s.Plugin
			if s.PluginOpts != "" {
				o["plugin_opts"] = s.PluginOpts
			}
		}
	case "trojan":
		if s.Password == "" {
			return nil, errors.New("缺少密码")
		}
		o["password"] = s.Password
	case "hysteria2":
		needTLS = true
		if s.Password != "" {
			o["password"] = s.Password
		}
		if s.ObfsType != "" {
			if s.ObfsType != "salamander" {
				return nil, fmt.Errorf("不支持的 obfs: %s", s.ObfsType)
			}
			if s.ObfsPassword == "" {
				return nil, errors.New("salamander obfs 缺少 obfs-password")
			}
			o["obfs"] = map[string]any{"type": "salamander", "password": s.ObfsPassword}
		}
	case "tuic":
		needTLS = true
		if s.UUID == "" {
			return nil, errors.New("缺少 uuid")
		}
		if !isUUID(s.UUID) {
			return nil, fmt.Errorf("tuic uuid 格式无效: %s", s.UUID)
		}
		o["uuid"] = s.UUID
		if s.Password != "" {
			o["password"] = s.Password
		}
		switch s.Congestion {
		case "":
		case "cubic", "new_reno", "bbr":
			o["congestion_control"] = s.Congestion
		case "newreno", "new-reno":
			o["congestion_control"] = "new_reno"
		default:
			return nil, fmt.Errorf("不支持的拥塞控制: %s", s.Congestion)
		}
		switch s.UDPRelay {
		case "":
		case "native", "quic":
			o["udp_relay_mode"] = s.UDPRelay
		default:
			return nil, fmt.Errorf("不支持的 udp_relay_mode: %s", s.UDPRelay)
		}
	case "socks":
		o["version"] = "5"
		if s.Username != "" || s.Password != "" {
			o["username"] = s.Username
			o["password"] = s.Password
		}
	case "http":
		if s.Username != "" || s.Password != "" {
			o["username"] = s.Username
			o["password"] = s.Password
		}
	case "anytls":
		needTLS = true
		if s.Password == "" {
			return nil, errors.New("缺少密码")
		}
		o["password"] = s.Password
	default:
		return nil, fmt.Errorf("不支持的协议: %s", s.Type)
	}

	if s.TLS || needTLS {
		t := map[string]any{"enabled": true}
		sni := s.SNI
		if sni == "" && !isIP(s.Server) {
			sni = s.Server
		}
		if sni != "" {
			t["server_name"] = sni
		}
		if s.DisableSNI {
			t["disable_sni"] = true
		}
		if s.Insecure {
			t["insecure"] = true
		}
		if len(s.ALPN) > 0 {
			t["alpn"] = s.ALPN
		}
		fp := strings.ToLower(s.FP)
		if s.RealityPBK != "" && (fp == "" || fp == "none") {
			fp = "chrome" // sing-box requires uTLS for reality
		}
		if fp != "" && fp != "none" && s.Type != "hysteria2" && s.Type != "tuic" {
			if !knownFingerprints[fp] {
				fp = "chrome"
			}
			t["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if s.RealityPBK != "" {
			pbk, err := normRealityKey(s.RealityPBK)
			if err != nil {
				return nil, err
			}
			r := map[string]any{"enabled": true, "public_key": pbk}
			if s.RealitySID != "" {
				sid := strings.ToLower(s.RealitySID)
				if _, err := hex.DecodeString(sid); err != nil || len(sid) > 16 {
					return nil, fmt.Errorf("reality short-id 无效 (需为至多 16 位十六进制): %s", s.RealitySID)
				}
				r["short_id"] = sid
			}
			t["reality"] = r
		}
		o["tls"] = t
	} else if s.RealityPBK != "" {
		return nil, errors.New("reality 需要 pbk 与 tls")
	}

	if s.Net != "" {
		switch s.Type {
		case "vless", "vmess", "trojan":
		default:
			return nil, fmt.Errorf("%s 不支持传输层 %s", s.Type, s.Net)
		}
		tr := map[string]any{"type": s.Net}
		switch s.Net {
		case "ws":
			path := s.Path
			if p, ed, ok := splitEarlyData(path); ok {
				path = p
				if s.EarlyData == 0 {
					s.EarlyData = ed
				}
				if s.EarlyHeader == "" {
					s.EarlyHeader = "Sec-WebSocket-Protocol"
				}
			}
			if path != "" {
				tr["path"] = path
			}
			if len(s.Host) > 0 && s.Host[0] != "" {
				tr["headers"] = map[string]any{"Host": s.Host[0]}
			}
			if s.EarlyData > 0 {
				tr["max_early_data"] = s.EarlyData
				if s.EarlyHeader != "" {
					tr["early_data_header_name"] = s.EarlyHeader
				}
			}
		case "grpc":
			if s.ServiceName != "" {
				tr["service_name"] = s.ServiceName
			}
		case "http":
			hosts := nonEmpty(s.Host)
			if len(hosts) > 0 {
				tr["host"] = hosts
			}
			if s.Path != "" {
				tr["path"] = s.Path
			}
		case "httpupgrade":
			if len(s.Host) > 0 && s.Host[0] != "" {
				tr["host"] = s.Host[0]
			}
			if s.Path != "" {
				tr["path"] = s.Path
			}
		default:
			return nil, fmt.Errorf("不支持的传输层: %s", s.Net)
		}
		o["transport"] = tr
	}
	if s.NoUDP && networkTypes[s.Type] {
		o["network"] = "tcp"
	}
	return o, nil
}

// networkTypes are the outbound types that accept the "network" field.
var networkTypes = map[string]bool{
	"socks": true, "shadowsocks": true, "vmess": true, "vless": true, "trojan": true,
	"tuic": true, "hysteria2": true,
}

// normFlow maps a vless flow to the only value sing-box supports.
func normFlow(f string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "", "none":
		return "", nil
	case "xtls-rprx-vision", "xtls-rprx-vision-udp443":
		return "xtls-rprx-vision", nil
	}
	return "", fmt.Errorf("sing-box 不支持的 vless flow: %s", f)
}

func isUUID(u string) bool {
	if len(u) != 36 {
		return false
	}
	for i, c := range u {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}

// normRealityKey accepts any base64 alphabet/padding and returns the raw-URL
// form sing-box expects; the key must be a 32-byte X25519 public key.
func normRealityKey(k string) (string, error) {
	b, err := decodeB64(strings.TrimSpace(k))
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("reality public-key 无效 (需为 32 字节 base64): %s", k)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// checkSS2022Key validates shadowsocks 2022 PSKs: base64 (std) of the method's
// key length, optionally several joined by ':' (identity PSKs).
func checkSS2022Key(method, password string) error {
	var size int
	switch method {
	case "2022-blake3-aes-128-gcm":
		size = 16
	case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		size = 32
	default:
		return nil
	}
	for _, part := range strings.Split(password, ":") {
		b, err := base64.StdEncoding.DecodeString(part)
		if err != nil || len(b) != size {
			return fmt.Errorf("%s 密钥无效: 需为 %d 字节的 base64", method, size)
		}
	}
	return nil
}

// normNet maps the many spellings of a transport to sing-box names.
// ok=false means the transport is not supported by sing-box.
func normNet(n string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(n)) {
	case "", "tcp", "raw", "none":
		return "", true
	case "ws", "websocket":
		return "ws", true
	case "grpc", "gun":
		return "grpc", true
	case "h2", "http", "http2":
		return "http", true
	case "httpupgrade":
		return "httpupgrade", true
	}
	return "", false
}

func splitEarlyData(path string) (string, int, bool) {
	i := strings.Index(path, "?")
	if i < 0 {
		return path, 0, false
	}
	q := parseQuery(path[i+1:])
	ed := q.get("ed")
	if ed == "" {
		return path, 0, false
	}
	n, err := strconv.Atoi(ed)
	if err != nil || n <= 0 {
		return path, 0, false
	}
	return path[:i], n, true
}

func nonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return nonEmpty(strings.Split(s, ","))
}

var ssMethods = map[string]bool{
	"none": true, "plain": true, // plain is mapped to none
	"2022-blake3-aes-128-gcm": true, "2022-blake3-aes-256-gcm": true, "2022-blake3-chacha20-poly1305": true,
	"aes-128-gcm": true, "aes-192-gcm": true, "aes-256-gcm": true,
	"chacha20-ietf-poly1305": true, "xchacha20-ietf-poly1305": true,
	"aes-128-ctr": true, "aes-192-ctr": true, "aes-256-ctr": true,
	"aes-128-cfb": true, "aes-192-cfb": true, "aes-256-cfb": true,
	"rc4-md5": true, "chacha20-ietf": true, "xchacha20": true,
}

// toNode converts a built outbound into a model.Node.
func toNode(name string, o map[string]any, link string) (model.Node, error) {
	raw, err := json.Marshal(o)
	if err != nil {
		return model.Node{}, err
	}
	n := model.Node{Name: strings.TrimSpace(name), Outbound: raw, ShareLink: link, Enabled: true}
	if err := n.SummarizeOutbound(); err != nil {
		return model.Node{}, err
	}
	if n.Name == "" {
		n.Name = fmt.Sprintf("%s-%s:%d", n.Protocol, n.Server, n.Port)
	}
	return n, nil
}

func (s *spec) node(link string) (model.Node, error) {
	o, err := s.build()
	if err != nil {
		return model.Node{}, err
	}
	return toNode(s.Name, o, link)
}
