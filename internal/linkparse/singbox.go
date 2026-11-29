package linkparse

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"switchyard/internal/model"
)

var singBoxSkip = map[string]bool{
	"direct": true, "block": true, "dns": true, "selector": true, "urltest": true,
}

func parseSingBox(input string) (nodes []model.Node, errs []LineError) {
	var list []json.RawMessage
	b := []byte(input)
	if bytes.HasPrefix(b, []byte("[")) {
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, []LineError{lineErr(1, input, fmt.Errorf("JSON 无效: %v", err))}
		}
	} else {
		var cfg struct {
			Outbounds []json.RawMessage `json:"outbounds"`
		}
		if err := json.Unmarshal(b, &cfg); err != nil {
			return nil, []LineError{lineErr(1, input, fmt.Errorf("JSON 无效: %v", err))}
		}
		if cfg.Outbounds == nil {
			return nil, []LineError{lineErr(1, input, errors.New("JSON 中没有 outbounds 数组"))}
		}
		list = cfg.Outbounds
	}
	for i, raw := range list {
		line := lineOf(b, raw)
		if line == 0 {
			line = i + 1
		}
		var o map[string]any
		if err := json.Unmarshal(raw, &o); err != nil {
			errs = append(errs, lineErr(line, string(raw), errors.New("outbound 不是 JSON 对象")))
			continue
		}
		typ, _ := o["type"].(string)
		if typ == "" {
			errs = append(errs, lineErr(line, string(raw), errors.New("outbound 缺少 type")))
			continue
		}
		if singBoxSkip[typ] {
			continue
		}
		if s, _ := o["server"].(string); s == "" {
			errs = append(errs, lineErr(line, string(raw), errors.New("outbound 缺少 server")))
			continue
		}
		name, _ := o["tag"].(string)
		delete(o, "tag")
		if err := sanitizeSingBox(typ, o); err != nil {
			errs = append(errs, lineErr(line, string(raw), err))
			continue
		}
		n, err := toNode(name, o, "")
		if err != nil {
			errs = append(errs, lineErr(line, string(raw), err))
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes, errs
}

// lineOf finds the 1-based line of sub inside doc (sub is a slice of doc).
func lineOf(doc, sub []byte) int {
	if len(sub) == 0 {
		return 0
	}
	i := bytes.Index(doc, sub)
	if i < 0 {
		return 0
	}
	return bytes.Count(doc[:i], []byte("\n")) + 1
}

// Protocol fields accepted per outbound type (sing-box 1.14). Anything else
// is rejected so one bad import cannot break the whole compiled config.
var singBoxFields = map[string][]string{
	"socks":       {"version", "username", "password", "network", "udp_over_tcp"},
	"http":        {"username", "password", "path", "headers", "tls"},
	"shadowsocks": {"method", "password", "plugin", "plugin_opts", "network", "udp_over_tcp", "multiplex"},
	"vmess":       {"uuid", "security", "alter_id", "global_padding", "authenticated_length", "network", "tls", "packet_encoding", "transport", "multiplex"},
	"trojan":      {"password", "network", "tls", "multiplex", "transport"},
	"naive":       {"username", "password", "insecure_concurrency", "extra_headers", "udp_over_tcp", "quic", "quic_congestion_control", "tls"},
	"hysteria":    {"server_ports", "hop_interval", "up", "up_mbps", "down", "down_mbps", "obfs", "auth", "auth_str", "recv_window_conn", "recv_window", "disable_mtu_discovery", "network", "tls"},
	"vless":       {"uuid", "flow", "network", "tls", "packet_encoding", "multiplex", "transport"},
	"tuic":        {"uuid", "password", "congestion_control", "udp_relay_mode", "udp_over_stream", "zero_rtt_handshake", "heartbeat", "network", "tls"},
	"hysteria2":   {"server_ports", "hop_interval", "hop_interval_max", "up_mbps", "down_mbps", "obfs", "password", "network", "tls", "brutal_debug", "bbr_profile", "disable_chrome_parrot"},
	"snell":       {"version", "psk", "userkey", "reuse", "network", "obfs_mode", "obfs_host", "mode"},
	"anytls":      {"password", "idle_session_check_interval", "idle_session_timeout", "min_idle_session", "tls"},
	"ssh":         {"user", "password", "private_key", "private_key_passphrase", "host_key", "host_key_algorithms", "client_version"},
}

// Dial fields are host-local (interfaces, marks, resolver tags) and are owned
// by the compiler, so they are dropped on import.
var singBoxDialFields = map[string]bool{
	"bind_interface": true, "inet4_bind_address": true, "inet6_bind_address": true,
	"bind_address_no_port": true, "routing_mark": true, "reuse_addr": true, "netns": true,
	"connect_timeout": true, "tcp_fast_open": true, "tcp_multi_path": true,
	"disable_tcp_keep_alive": true, "tcp_keep_alive": true, "tcp_keep_alive_interval": true,
	"udp_fragment": true, "domain_resolver": true, "network_strategy": true,
	"network_type": true, "fallback_network_type": true, "fallback_delay": true,
	"domain_strategy": true,
}

// sanitizeSingBox validates a passthrough outbound (tag already removed) in place.
func sanitizeSingBox(typ string, o map[string]any) error {
	switch typ {
	case "wireguard":
		return errors.New("wireguard 在 sing-box 1.12+ 中是 endpoint，不支持作为节点导入")
	case "shadowtls":
		return errors.New("shadowtls 只能作为链式 detour 使用，不支持单独导入")
	}
	fields, ok := singBoxFields[typ]
	if !ok {
		return fmt.Errorf("不支持的 outbound 类型: %s", typ)
	}
	if d, has := o["detour"]; has {
		if ds, _ := d.(string); ds != "" {
			return fmt.Errorf("不支持链式 detour (%s)，请单独导入上游节点", ds)
		}
		delete(o, "detour")
	}
	allowed := map[string]bool{"type": true, "server": true, "server_port": true}
	for _, f := range fields {
		allowed[f] = true
	}
	for k := range o {
		if singBoxDialFields[k] {
			delete(o, k)
			continue
		}
		if !allowed[k] {
			return fmt.Errorf("%s outbound 含未知字段: %s", typ, k)
		}
	}
	if p := findPathField(o, ""); p != "" {
		return fmt.Errorf("不允许引用本地文件的字段: %s", p)
	}
	if typ == "vless" {
		if f, _ := o["flow"].(string); f != "" {
			nf, err := normFlow(f)
			if err != nil {
				return err
			}
			if nf == "" {
				delete(o, "flow")
			} else {
				o["flow"] = nf
			}
		}
	}
	return nil
}
