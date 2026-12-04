package configcheck

import (
	"fmt"
	"slices"
	"strings"

	"switchyard/internal/model"
)

// failSentence is the common sentence of the exit findings.
const failSentence = "出口不可用时不会改用下一条规则，流量会直接失败。"

// exitUse is one rule (or the default row) sending traffic to an exit.
type exitUse struct {
	ref     RuleRef
	out     model.OutboundRef
	backups []model.OutboundRef
	fastest bool
	global  bool
}

func (s *subject) exitUses() []exitUse {
	var out []exitUse
	for _, r := range s.Rules {
		if isExit(r.Out) {
			out = append(out, exitUse{ref: r.ref(), out: model.OutboundRef(r.Out), backups: r.Backups, fastest: r.Fastest,
				global: r.Layer == string(model.LayerGlobalPre) || r.Layer == string(model.LayerGlobal)})
		}
	}
	if isExit(s.Default) {
		out = append(out, exitUse{ref: s.defaultRef(), out: model.OutboundRef(s.Default), backups: s.DefaultBackups})
	}
	return out
}

// relayDead reports a relay that cannot carry traffic now.
func relayDead(r model.Relay) bool {
	switch r.Status {
	case model.RelayFailed, model.RelayUnreachable, model.RelayNew:
		return true
	}
	return false
}

func relayStatusText(r model.Relay) string {
	switch r.Status {
	case model.RelayFailed:
		return "部署失败"
	case model.RelayUnreachable:
		return "上次检查连不上"
	case model.RelayNew:
		return "还没部署"
	}
	return string(r.Status)
}

// exitFindings are B1-B5 of one subject (device, unknown, global).
func (s *subject) exitFindings() []Finding {
	if s.Kind == subProfile {
		return nil
	}
	type agg struct {
		kind, sev, extra   string
		title, detail, fix string
		refs               []RuleRef
	}
	var order []string
	groups := map[string]*agg{}
	add := func(kind, sev, extra string, u exitUse, title, detail, fix string) {
		k := kind + "|" + extra
		if s.Kind != subGlobal && u.global {
			k += "|g" // global rules are reported apart (deduped across subjects)
		}
		a := groups[k]
		if a == nil {
			a = &agg{kind: kind, sev: sev, extra: extra, title: title, detail: detail, fix: fix}
			groups[k] = a
			order = append(order, k)
		}
		a.refs = append(a.refs, u.ref)
	}
	x := s.idx
	for _, u := range s.exitUses() {
		p := canon(u.out)
		if id, ok := p.NodeID(); ok {
			n, ok := x.nodes[id]
			if !ok {
				continue
			}
			name := "「" + n.Name + "」"
			switch {
			case n.ExtRemoved:
				src := "外部订阅"
				if n.ExtSubName != "" {
					src = "外部订阅「" + n.ExtSubName + "」"
				}
				add(KindExitRemoved, Danger, string(p), u, "出口"+name+"已从"+src+"里消失",
					"这个节点在订阅更新后已经没有了，走它的流量大概率连不上。"+failSentence,
					"把这些规则改到别的节点，或者给它们加上备用节点。")
			case !n.Enabled:
				add(KindExitDisabled, Warn, string(p), u, "出口"+name+"已停用，但仍有流量送过去",
					"停用不会让流量改走别的规则或默认出口：这些规则仍把流量送往"+name+"。"+failSentence,
					"重新启用这个节点，或把这些规则改到别的出口。")
			}
			if len(u.backups) == 0 && !n.ExtRemoved {
				if n.LatencyMs != nil && *n.LatencyMs < 0 {
					add(KindExitDead, Danger, string(p), u, "出口"+name+"上次测速失败",
						"这些流量会失败，不会改走别的规则或默认出口。"+failSentence,
						"重新测速确认一下；连不上的话换节点，或者加备用节点。")
				} else if n.RelayID != nil {
					if r, ok := x.relays[*n.RelayID]; ok && relayDead(r) {
						add(KindExitDead, Danger, string(p)+"@"+fmt.Sprint(r.ID), u,
							"出口"+name+"经过的中转机「"+r.Name+"」"+relayStatusText(r),
							"节点经由这台中转机连接，中转机不通时这些流量会失败。"+failSentence,
							"到「我的服务器」检查这台中转机，或者给这些规则加备用节点。")
					}
				}
			}
		} else if id, ok := p.RelayID(); ok {
			r, ok := x.relays[id]
			if !ok {
				continue
			}
			name := "中转机「" + r.Name + "」"
			if !r.Enabled {
				add(KindExitDisabled, Warn, string(p), u, "出口"+name+"已停用，但仍有流量送过去",
					"停用不会让流量改走别的规则或默认出口。"+failSentence,
					"重新启用它，或把这些规则改到别的出口。")
			}
			if len(u.backups) == 0 && relayDead(r) {
				add(KindExitDead, Danger, string(p), u, "出口"+name+relayStatusText(r),
					"走它的流量会失败。"+failSentence,
					"到「我的服务器」检查它，或者换出口、加备用节点。")
			}
		}
		if len(u.backups) == 0 || !p.IsExit() {
			continue
		}
		members := model.Members(p, u.backups)
		key := groupKey(members, u.fastest)
		if g, ok := x.groups[key]; ok && g.AllDown {
			add(KindGroupAllDown, Danger, key, u,
				fmt.Sprintf("%s 和它的 %d 个备用节点都连不上", s.outLabel(string(p)), len(u.backups)),
				"主节点和备用节点都测不通，这部分流量会失败（不会走直连）。"+failSentence,
				"检查这些节点，或者换一组能用的节点。")
		}
		for _, b := range u.backups {
			cb := canon(b)
			disabled := false
			if id, ok := cb.NodeID(); ok {
				n, ok := x.nodes[id]
				disabled = ok && !n.Enabled
			} else if id, ok := cb.RelayID(); ok {
				r, ok := x.relays[id]
				disabled = ok && !r.Enabled
			}
			if disabled {
				add(KindBackupDisabled, Info, string(cb), u, "备用节点"+s.outLabel(string(cb))+"已停用",
					"切换备用节点时会跳过它。", "不用它了就从备用节点里移除；还想用就重新启用。")
			}
		}
	}
	var out []Finding
	for _, k := range order {
		a := groups[k]
		f := Finding{Kind: a.kind, Severity: a.sev, Category: CatExit, Scope: s.Scope, Rules: a.refs,
			Title: a.title, Detail: fmt.Sprintf("%s 用到它。", refList(a.refs)) + a.detail, Fix: a.fix}
		if a.kind == KindBackupDisabled {
			f.Category = CatFailover
		}
		f.Action = &Action{Type: "link", To: "/nodes", Label: "去看节点"}
		if strings.HasPrefix(a.extra, "relay:") || strings.Contains(a.extra, "@") {
			f.Action = &Action{Type: "link", To: "/servers", Label: "去看服务器"}
		}
		f.finish(a.extra)
		out = append(out, f)
	}
	return out
}

// profileFindings (v0.20) are the rules of a device's 规则方案 that cannot
// do on this device what they do in a subscription.
func (s *subject) profileFindings() []Finding {
	if s.Kind != subDevice || s.device.Profile == nil {
		return nil
	}
	prof := &Profile{Profile: *s.device.Profile}
	var dead, direct []RuleRef
	var targets []string
	for _, r := range s.Rules {
		switch {
		case r.Unresolved:
			dead = append(dead, r.ref())
			if l := s.idx.outLabel(r.Target, prof); !slices.Contains(targets, l) && len(targets) < 3 {
				targets = append(targets, l)
			}
		case r.Out == string(model.OutboundDirect) && r.Target != "" && !directFirst(s.device.Profile.Groups, r.Target):
			direct = append(direct, r.ref())
		}
	}
	name := "规则方案「" + s.device.Profile.Name + "」"
	var out []Finding
	if len(dead) > 0 {
		f := Finding{Kind: KindProfileUnresolved, Severity: Danger, Category: CatExit, Scope: s.Scope, Rules: dead,
			Title:  fmt.Sprintf("%s的 %d 条规则在这台设备上没有可用节点", name, len(dead)),
			Detail: fmt.Sprintf("%s 的出口（%s）里一个节点都没有，这部分流量会被拦截（不会改走直连，避免暴露真实 IP）。", refList(dead), strings.Join(targets, "、")),
			Fix:    "给对应的服务器、外部订阅或分组补上节点，或者把规则改到别的出口。",
			Action: &Action{Type: "link", To: profileLink(s.device.Profile.ID), Label: "去看方案"}}
		f.finish("")
		out = append(out, f)
	}
	if len(direct) > 0 {
		why := "「节点选择」「自动选择」用的是设备的默认出口，现在是直连；或者分组里没有节点，只剩直连。"
		fix := "把这台设备的默认出口改成节点，或者在方案里给这些规则指定服务器 / 分组。"
		action := &Action{Type: "link", To: s.DefaultLink, Label: "去看设备"}
		if isExit(s.Default) {
			why = "它们的分组里一个节点都没有，只剩直连。"
			fix = "给分组里的服务器、外部订阅补上节点。本来就想直连的话，把「直连」排到分组的第一个。"
			action = &Action{Type: "link", To: profileLink(s.device.Profile.ID), Label: "去看方案"}
		}
		f := Finding{Kind: KindProfileProxyDirect, Severity: Warn, Category: CatExit, Scope: s.Scope, Rules: direct,
			Title:  fmt.Sprintf("%s里 %d 条走代理的规则在这台设备上是直连", name, len(direct)),
			Detail: fmt.Sprintf("%s 在设备上实际走直连：%s", refList(direct), why),
			Fix:    fix,
			Action: action}
		f.finish("")
		out = append(out, f)
	}
	return out
}

// directFirst reports whether target t asks for a direct connection: 直连
// itself, or a group with it in the first place (a device always uses the
// first usable member of 手动选择 and 故障转移).
func directFirst(groups []model.ProfileGroup, t string) bool {
	for range len(groups) + 1 { // groups may contain groups, never a loop
		if t == string(model.OutboundDirect) {
			return true
		}
		i := slices.IndexFunc(groups, func(g model.ProfileGroup) bool { return t == fmt.Sprintf("group:%d", g.ID) })
		if i < 0 || len(groups[i].Members) == 0 || groups[i].Kind == model.GroupKindURLTest || groups[i].Kind == model.GroupKindLoadBalance {
			return false
		}
		t = groups[i].Members[0]
	}
	return false
}

// refList names up to three refs: 「设备规则 #1、默认出口 等 4 处」.
func refList(refs []RuleRef) string {
	var l []string
	for i, r := range refs {
		if i == 3 {
			break
		}
		l = append(l, r.Label)
	}
	s := strings.Join(l, "、")
	if len(refs) > 3 {
		s += fmt.Sprintf(" 等 %d 处", len(refs))
	}
	return s
}

// failoverFindings are C1 / C2 of a device.
func (s *subject) failoverFindings() []Finding {
	if s.Kind != subDevice {
		return nil
	}
	var out []Finding
	def := canon(model.OutboundRef(s.Default))
	if len(s.DefaultBackups) > 0 && def.IsExit() {
		var refs []RuleRef
		for _, r := range s.Rules {
			if (r.Layer == string(model.LayerNode) || r.Layer == string(model.LayerExternal)) &&
				canon(model.OutboundRef(r.Out)) == def && len(r.Backups) == 0 {
				refs = append(refs, r.ref())
			}
		}
		if len(refs) > 0 {
			a := s.outLabel(string(def))
			f := Finding{Kind: KindFailoverLayer, Severity: Warn, Category: CatFailover, Scope: s.Scope, Rules: refs,
				Title:  fmt.Sprintf("默认出口切到备用节点后，%d 条规则仍走主节点%s", len(refs), a),
				Detail: fmt.Sprintf("%s 来自节点规则 / 外部订阅规则，指向主节点%s且没有备用节点：主节点挂了这部分流量会失败。另外，节点规则和外部订阅规则始终按主节点%s来分流。", refList(refs), a, a),
				Fix:    "给这些规则也加上备用节点，或者在设备里关闭“继承节点规则”。",
				Action: &Action{Type: "link", To: s.DefaultLink, Label: "去修改"}}
			f.finish("")
			out = append(out, f)
		}
	}
	// C2: external rules whose target was one of their groups go to the
	// device's default node here
	type ext struct {
		name string
		refs []RuleRef
	}
	var ids []int64
	byExt := map[int64]*ext{}
	for _, r := range s.Rules {
		if r.Layer != string(model.LayerExternal) || !isExit(r.Out) {
			continue
		}
		e := byExt[r.ExtSubID]
		if e == nil {
			e = &ext{name: r.ExtSubName}
			byExt[r.ExtSubID] = e
			ids = append(ids, r.ExtSubID)
		}
		e.refs = append(e.refs, r.ref())
	}
	for _, id := range ids {
		e := byExt[id]
		a := s.outLabel(s.Default)
		f := Finding{Kind: KindExtTargetCollapse, Severity: Info, Category: CatFailover, Scope: s.Scope, Rules: e.refs,
			Title:  fmt.Sprintf("外部订阅「%s」的 %d 条规则统一走%s", e.name, len(e.refs), a),
			Detail: fmt.Sprintf("这些规则在原订阅里指向它自己的分组，在本机一律改走设备的默认节点%s（直连 / 拦截规则不变）。", a),
			Fix:    "如果想让其中一些走别的节点，在设备规则里单独写一条放在前面。",
			Action: &Action{Type: "link", To: "/subscriptions?tab=external", Label: "去看外部订阅"}}
		f.finish(fmt.Sprint(id))
		out = append(out, f)
	}
	return out
}

// collapsedFindings is E2 of a profile: global rules pointing at nodes
// change target in subscriptions.
func (s *subject) collapsedFindings() []Finding {
	if s.Kind != subProfile {
		return nil
	}
	byID := map[int64]model.Rule{}
	for _, r := range s.in.GlobalRules {
		byID[r.ID] = r
	}
	var refs []RuleRef
	var pairs []string
	for _, r := range s.Rules {
		if r.Layer != string(model.LayerGlobalPre) && r.Layer != string(model.LayerGlobal) {
			continue
		}
		g, ok := byID[r.RuleID]
		if !ok {
			continue
		}
		if _, isNode := g.Outbound.NodeID(); !isNode {
			if _, isRelay := g.Outbound.RelayID(); !isRelay {
				continue
			}
		}
		refs = append(refs, r.ref())
		if len(pairs) < 3 {
			pairs = append(pairs, s.idx.outLabel(string(g.Outbound), nil)+" → "+s.outLabel(r.Out))
		}
	}
	if len(refs) == 0 {
		return nil
	}
	f := Finding{Kind: KindGlobalCollapsed, Severity: Info, Category: CatConflict, Scope: s.Scope, Rules: refs,
		Title: fmt.Sprintf("%d 条全局规则在订阅里改走分组", len(refs)),
		Detail: fmt.Sprintf("全局规则指定的节点在订阅里会换成对应的分组（%s）：订阅用户手里没有这些节点本身。",
			strings.Join(pairs, "；")),
		Fix:    "想精确控制订阅用户走哪里，在规则方案里单独写规则（放在前面）。",
		Action: &Action{Type: "link", To: s.DefaultLink, Label: "去看方案"}}
	f.finish("")
	return []Finding{f}
}
