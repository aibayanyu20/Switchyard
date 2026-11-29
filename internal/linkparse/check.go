package linkparse

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// manualDialFields are the dial fields a hand-written node may set. Fields
// that point at host objects owned by the compiler (detour, domain_resolver)
// or at host paths (netns) are not allowed.
var manualDialFields = map[string]bool{
	"bind_interface": true, "inet4_bind_address": true, "inet6_bind_address": true,
	"bind_address_no_port": true, "routing_mark": true, "reuse_addr": true,
	"connect_timeout": true, "tcp_fast_open": true, "tcp_multi_path": true,
	"disable_tcp_keep_alive": true, "tcp_keep_alive": true, "tcp_keep_alive_interval": true,
	"udp_fragment": true, "network_strategy": true, "network_type": true,
	"fallback_network_type": true, "fallback_delay": true,
}

// CheckOutbound validates a user-supplied sing-box outbound (with or without
// "tag") against an allowlist of protocol types and fields. Unknown types
// (tor runs an executable), unknown fields, and any field naming a local file
// (a key ending in "_path", at any depth) are rejected. It does not modify raw.
func CheckOutbound(raw json.RawMessage) error {
	var o map[string]any
	if err := json.Unmarshal(raw, &o); err != nil || o == nil {
		return errors.New("outbound 不是 JSON 对象")
	}
	typ, _ := o["type"].(string)
	if typ == "" {
		return errors.New(`outbound 缺少 "type"`)
	}
	switch typ {
	case "wireguard":
		return errors.New("wireguard 在 sing-box 1.12+ 中是 endpoint，不支持作为节点")
	case "shadowtls":
		return errors.New("shadowtls 只能作为链式 detour 使用，不支持单独作为节点")
	}
	fields, ok := singBoxFields[typ]
	if !ok {
		return fmt.Errorf("不支持的 outbound 类型: %s", typ)
	}
	for k := range o {
		switch {
		case k == "type" || k == "tag" || k == "server" || k == "server_port":
		case slices.Contains(fields, k), manualDialFields[k]:
		default:
			return fmt.Errorf("%s outbound 不允许字段: %s", typ, k)
		}
	}
	if p := findPathField(o, ""); p != "" {
		return fmt.Errorf("outbound 不允许引用本地文件的字段: %s", p)
	}
	return nil
}

// findPathField returns the dotted name of the first key ending in "_path"
// anywhere inside v, or "". A plain "path" key (HTTP / transport) is a URL
// path, not a file, and is allowed.
func findPathField(v any, prefix string) string {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			name := k
			if prefix != "" {
				name = prefix + "." + k
			}
			if strings.HasSuffix(strings.ToLower(k), "_path") {
				return name
			}
			if p := findPathField(x[k], name); p != "" {
				return p
			}
		}
	case []any:
		for i, e := range x {
			if p := findPathField(e, fmt.Sprintf("%s[%d]", prefix, i)); p != "" {
				return p
			}
		}
	}
	return ""
}

// wrapperFields are the fields of a generated ShadowTLS v3 wrapper outbound
// (v0.9 我的服务器), besides type / server / server_port.
var wrapperFields = map[string]bool{"version": true, "password": true, "tls": true}

// CheckWrapper validates the wrapper outbound of a generated node (only a
// shadowtls client, without tag / detour). Importing shadowtls stays
// rejected by CheckOutbound.
func CheckWrapper(raw json.RawMessage) error {
	var o map[string]any
	if err := json.Unmarshal(raw, &o); err != nil || o == nil {
		return errors.New("wrapper 不是 JSON 对象")
	}
	if typ, _ := o["type"].(string); typ != "shadowtls" {
		return fmt.Errorf("wrapper 只能是 shadowtls，不能是 %q", typ)
	}
	for k := range o {
		switch {
		case k == "type" || k == "server" || k == "server_port":
		case wrapperFields[k]:
		default:
			return fmt.Errorf("shadowtls wrapper 不允许字段: %s", k)
		}
	}
	if p := findPathField(o, ""); p != "" {
		return fmt.Errorf("wrapper 不允许引用本地文件的字段: %s", p)
	}
	return nil
}
