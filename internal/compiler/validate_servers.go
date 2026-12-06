package compiler

// 我的服务器 (v0.9): server-level checks and the node outbound emission of
// generated nodes (ShadowTLS wrapper).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

// stlsSuffix is appended to node-<id> for the wrapper outbound.
const stlsSuffix = "-stls"

func (v *validator) validateServers(in Input, relays map[int64]model.Relay) {
	for _, r := range in.Relays {
		if r.ViaRelayID == nil {
			if len(r.ViaExtraIDs) > 0 {
				v.add("服务器 %s: 有额外中转就要有主中转", relayLabel(r))
			}
			continue
		}
		if *r.ViaRelayID == r.ID {
			v.add("服务器 %s: 不能经过自己中转", relayLabel(r))
			continue
		}
		via, ok := relays[*r.ViaRelayID]
		switch {
		case !ok:
			v.add("服务器 %s: 经由的中转机 #%d 不存在", relayLabel(r), *r.ViaRelayID)
		case !via.HasRelayRole():
			v.add("服务器 %s 没有开启中转功能", relayLabel(via))
		}
		// 额外中转: each one more way to the same nodes
		seen := map[int64]bool{}
		for _, x := range r.ViaExtraIDs {
			extra, ok := relays[x]
			switch {
			case x == r.ID:
				v.add("服务器 %s: 不能经过自己中转", relayLabel(r))
			case x == *r.ViaRelayID:
				v.add("服务器 %s: 额外中转和主中转重复", relayLabel(r))
			case !ok:
				v.add("服务器 %s: 额外中转 #%d 不存在", relayLabel(r), x)
			case seen[x]:
				v.add("服务器 %s: 额外中转 %s 重复", relayLabel(r), relayLabel(extra))
			case !extra.HasRelayRole():
				v.add("服务器 %s 没有开启中转功能", relayLabel(extra))
			}
			seen[x] = true
		}
	}
	// Naive nodes without libcronet are reported where nodes are emitted
	// (compile.go): enabled, or disabled but still referenced.
}

// naiveProblem is the problem of an emitted naive node when the local
// sing-box cannot run naive ("" otherwise).
func naiveProblem(in Input, n model.Node) string {
	if in.NaiveUnavailable && n.Protocol == "naive" {
		return fmt.Sprintf("节点 %s: 本机的 sing-box 缺少 libcronet，无法使用 Naive 节点", nodeLabel(n))
	}
	return ""
}

// nodeOutbounds renders node n: its outbound, plus "node-<id>-stls" when
// it has a wrapper (the node then dials through it; the wrapper goes
// through the node's relay).
func nodeOutbounds(n model.Node) ([]json.RawMessage, error) {
	if len(n.Wrapper) == 0 {
		raw, err := nodeOutbound(n)
		if err != nil {
			return nil, err
		}
		return []json.RawMessage{raw}, nil
	}
	if err := linkparse.CheckWrapper(n.Wrapper); err != nil {
		return nil, err
	}
	tag := outboundTag(model.NodeRef(n.ID))
	main, err := nodeOutboundTagged(n, tag, tag+stlsSuffix)
	if err != nil {
		return nil, err
	}
	detour := ""
	if n.RelayID != nil {
		detour = relayTag(*n.RelayID)
	}
	w := model.Node{ID: n.ID, Outbound: n.Wrapper}
	wrap, err := wrapperOutboundTagged(w, tag+stlsSuffix, detour)
	if err != nil {
		return nil, fmt.Errorf("shadowtls: %w", err)
	}
	return []json.RawMessage{main, wrap}, nil
}

// wrapperOutboundTagged is nodeOutboundTagged without the CheckOutbound
// allowlist (the wrapper was checked by CheckWrapper).
func wrapperOutboundTagged(n model.Node, tagName, detour string) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(n.Outbound, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("wrapper 不是 JSON 对象")
	}
	tag, _ := json.Marshal(tagName)
	obj["tag"] = tag
	if detour != "" {
		d, _ := json.Marshal(detour)
		obj["detour"] = d
	}
	return marshalTypeTagFirst(obj)
}

func marshalTypeTagFirst(obj map[string]json.RawMessage) (json.RawMessage, error) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if k != "type" && k != "tag" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b bytes.Buffer
	b.WriteString(`{"type":`)
	b.Write(obj["type"])
	b.WriteString(`,"tag":`)
	b.Write(obj["tag"])
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		b.WriteByte(',')
		b.Write(kb)
		b.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, obj[k]); err != nil {
			return nil, fmt.Errorf("字段 %q 无效", k)
		}
		b.Write(compact.Bytes())
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
