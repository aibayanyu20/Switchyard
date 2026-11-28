package linkparse

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"switchyard/internal/model"
)

func parseClash(input string) (nodes []model.Node, errs []LineError) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(input), &doc); err != nil {
		return nil, []LineError{lineErr(1, "proxies:", fmt.Errorf("YAML 无效: %v", err))}
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, []LineError{lineErr(1, "proxies:", errors.New("YAML 顶层不是映射"))}
	}
	root := doc.Content[0]
	var seq *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "proxies" {
			seq = root.Content[i+1]
		}
	}
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil, nil
	}
	lines := strings.Split(input, "\n")
	for _, item := range seq.Content {
		src := ""
		if item.Line-1 < len(lines) {
			src = strings.TrimSpace(lines[item.Line-1])
		}
		m, ok := yamlValue(item, 0).(map[string]any)
		if !ok {
			errs = append(errs, lineErr(item.Line, src, errors.New("代理条目不是映射")))
			continue
		}
		s, err := clashSpec(m)
		if err == nil {
			var n model.Node
			if n, err = s.node(""); err == nil {
				nodes = append(nodes, n)
				continue
			}
		}
		errs = append(errs, lineErr(item.Line, src, err))
	}
	return nodes, errs
}

// yamlValue converts a yaml.Node into plain Go values while keeping every
// scalar as its raw text (node.Value). Decoding into map[string]any would let
// yaml.v3 resolve unquoted scalars as ints/floats/bools (0123 -> octal 83,
// 1e10 -> float), which corrupts passwords, uuids and short-ids. Mihomo reads
// these fields as strings, so we do too. Aliases and "<<" merge keys are
// resolved. Nulls become nil.
func yamlValue(n *yaml.Node, depth int) any {
	if n == nil || depth > 32 {
		return nil
	}
	switch n.Kind {
	case yaml.AliasNode:
		return yamlValue(n.Alias, depth+1)
	case yaml.DocumentNode:
		if len(n.Content) > 0 {
			return yamlValue(n.Content[0], depth+1)
		}
		return nil
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			return nil
		}
		return n.Value
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			out = append(out, yamlValue(c, depth+1))
		}
		return out
	case yaml.MappingNode:
		out := map[string]any{}
		var merges []map[string]any
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Value == "<<" && k.Tag == "!!merge" {
				switch mv := yamlValue(v, depth+1).(type) {
				case map[string]any:
					merges = append(merges, mv)
				case []any:
					for _, x := range mv {
						if mm, ok := x.(map[string]any); ok {
							merges = append(merges, mm)
						}
					}
				}
				continue
			}
			out[k.Value] = yamlValue(v, depth+1)
		}
		for _, mm := range merges {
			for k, v := range mm {
				if _, ok := out[k]; !ok {
					out[k] = v
				}
			}
		}
		return out
	}
	return nil
}

type cmap map[string]any

func (m cmap) str(keys ...string) string {
	for _, k := range keys {
		if v := anyString(m[k]); v != "" {
			return v
		}
	}
	return ""
}

func (m cmap) boolean(k string) bool { return anyBool(m[k]) }

func (m cmap) sub(k string) cmap {
	if v, ok := m[k].(map[string]any); ok {
		return cmap(v)
	}
	return cmap{}
}

func (m cmap) list(k string) []string {
	switch v := m[k].(type) {
	case []any:
		var out []string
		for _, x := range v {
			if s := anyString(x); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		return splitList(v)
	}
	return nil
}

func clashSpec(raw map[string]any) (*spec, error) {
	m := cmap(raw)
	port, err := strconv.Atoi(m.str("port"))
	if err != nil {
		return nil, fmt.Errorf("端口无效: %v", m["port"])
	}
	s := &spec{Name: m.str("name"), Server: m.str("server"), Port: port}
	s.SNI = m.str("servername", "sni")
	s.Insecure = m.boolean("skip-cert-verify")
	s.ALPN = m.list("alpn")
	s.FP = m.str("client-fingerprint")
	if v, ok := m["udp"]; ok && v != nil && !anyBool(v) {
		s.NoUDP = true
	}

	typ := strings.ToLower(m.str("type"))
	switch typ {
	case "ss", "shadowsocks":
		s.Type = "shadowsocks"
		s.Method, s.Password = m.str("cipher"), m.str("password")
		if p := m.str("plugin"); p != "" {
			if s.Plugin, s.PluginOpts, err = clashPlugin(p, m.sub("plugin-opts")); err != nil {
				return nil, err
			}
		}
		s.FP = ""
		return s, nil
	case "vmess":
		s.Type = "vmess"
		s.UUID, s.Security = m.str("uuid"), m.str("cipher")
		s.AlterID, _ = strconv.Atoi(m.str("alterId", "alterid", "alter-id"))
		s.TLS = m.boolean("tls")
	case "vless":
		s.Type = "vless"
		s.UUID, s.Flow = m.str("uuid"), m.str("flow")
		s.TLS = m.boolean("tls")
	case "trojan":
		s.Type = "trojan"
		s.Password = m.str("password")
		s.TLS = true
	case "hysteria2", "hy2":
		s.Type = "hysteria2"
		s.Password = m.str("password", "auth")
		if o := m.str("obfs"); o != "" {
			s.ObfsType, s.ObfsPassword = strings.ToLower(o), m.str("obfs-password")
		}
		return s, nil
	case "tuic":
		s.Type = "tuic"
		s.UUID, s.Password = m.str("uuid"), m.str("password")
		s.Congestion = strings.ToLower(m.str("congestion-controller", "congestion-control"))
		s.UDPRelay = strings.ToLower(m.str("udp-relay-mode"))
		s.DisableSNI = m.boolean("disable-sni")
		return s, nil
	case "socks5", "socks":
		s.Type = "socks"
		s.Username, s.Password = m.str("username"), m.str("password")
		if m.boolean("tls") {
			return nil, errors.New("sing-box 不支持 socks over TLS")
		}
		return s, nil
	case "http":
		s.Type = "http"
		s.Username, s.Password = m.str("username"), m.str("password")
		s.TLS = m.boolean("tls")
		return s, nil
	case "anytls":
		s.Type = "anytls"
		s.Password = m.str("password")
		return s, nil
	default:
		return nil, fmt.Errorf("不支持的代理类型: %s", typ)
	}

	// vmess / vless / trojan: transport + reality
	network := m.str("network")
	if r := m.sub("reality-opts"); len(r) > 0 {
		s.TLS = true
		s.RealityPBK, s.RealitySID = r.str("public-key"), r.str("short-id")
	}
	switch strings.ToLower(network) {
	case "ws":
		o := m.sub("ws-opts")
		s.Net, s.Path = "ws", o.str("path")
		if h := o.sub("headers").str("Host", "host"); h != "" {
			s.Host = []string{h}
			// Mihomo vmess/vless ws: SNI = servername, else ws Host header,
			// else server. Trojan uses sni only and does not fall back.
			if typ != "trojan" && s.TLS && s.SNI == "" {
				s.SNI = h
			}
		}
		s.EarlyData, _ = strconv.Atoi(o.str("max-early-data"))
		s.EarlyHeader = o.str("early-data-header-name")
		if o.boolean("v2ray-http-upgrade") {
			s.Net, s.EarlyData, s.EarlyHeader = "httpupgrade", 0, ""
		}
	case "grpc":
		s.Net, s.ServiceName = "grpc", m.sub("grpc-opts").str("grpc-service-name")
	case "h2":
		o := m.sub("h2-opts")
		s.Net, s.Path, s.Host = "http", o.str("path"), o.list("host")
	case "http":
		o := m.sub("http-opts")
		s.Net, s.Host = "http", o.sub("headers").list("Host")
		if p := o.list("path"); len(p) > 0 {
			s.Path = p[0]
		}
	case "", "tcp":
	default:
		return nil, fmt.Errorf("不支持的传输层: %s", network)
	}
	return s, nil
}

// clashPlugin converts Clash plugin/plugin-opts into a SIP003 plugin string.
func clashPlugin(p string, o cmap) (string, string, error) {
	var opts []string
	switch p {
	case "obfs", "obfs-local", "simple-obfs":
		if mode := o.str("mode"); mode != "" {
			opts = append(opts, "obfs="+mode)
		}
		if h := o.str("host"); h != "" {
			opts = append(opts, "obfs-host="+h)
		}
		return "obfs-local", strings.Join(opts, ";"), nil
	case "v2ray-plugin":
		if mode := o.str("mode"); mode != "" {
			opts = append(opts, "mode="+mode)
		}
		if o.boolean("tls") {
			opts = append(opts, "tls")
		}
		if h := o.str("host"); h != "" {
			opts = append(opts, "host="+h)
		}
		if pa := o.str("path"); pa != "" {
			opts = append(opts, "path="+pa)
		}
		if o.boolean("mux") {
			opts = append(opts, "mux=1")
		}
		return "v2ray-plugin", strings.Join(opts, ";"), nil
	}
	return "", "", fmt.Errorf("不支持的 ss 插件: %s", p)
}
