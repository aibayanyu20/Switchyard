package configcheck

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// Input is everything the checks read.
type Input struct {
	Settings    model.Settings
	Nodes       []model.Node // with Rules / ExtRules (store.ListNodes)
	Relays      []model.Relay
	Devices     []model.Device
	GlobalRules []model.Rule
	Profiles    []Profile
	ExtSubs     []model.ExternalSub
	// Failover is the live state of the failover selectors (GET /api/failover).
	Failover []GroupState
	Gateway  GatewayState
	// GatewayConfig is the sing-box config compiled from the current state
	// with the gateway active (nil = gateway off or it does not compile).
	// The DNS mirror check reads its dns.rules.
	GatewayConfig []byte
	// IPOnlySets are the user rule sets without any domain (by name).
	IPOnlySets map[string]bool
}

// Profile is a rule profile with its merged rule list.
type Profile struct {
	Profile model.RuleProfile
	// Rules is subscribe.Merge of 前置 / profile / 后置 / external layers
	// (KeepIndex: Index is the stored position in its layer).
	Rules []subscribe.Rule
	Final string
}

// GroupState is the live state of one failover selector.
type GroupState struct {
	Members []model.OutboundRef // primary first, canonical
	Fastest bool                // v0.20: lowest latency instead of first healthy
	AllDown bool
	Active  model.OutboundRef // "" = unknown
	// Health by member ref: up | down | unknown.
	Health map[model.OutboundRef]string
}

// GatewayState is the runtime gateway state.
type GatewayState struct {
	Active   bool     // the running config has the tun inbound
	IPv6Warn bool     // the LAN interface has a global IPv6 (preflight ipv6_leak warns)
	LANCIDRs []string // resolved LAN CIDRs (scope of the unknown-client layer)
}

// subject kinds
const (
	subDevice  = "device"
	subUnknown = "unknown"
	subGlobal  = "global"
	subProfile = "profile"
)

// srule is one enabled rule of a subject, in evaluation order.
type srule struct {
	N          int // 1-based effective position
	Layer      string
	LayerIndex int
	RuleID     int64
	Label      string
	Match      model.RuleMatch
	Out        string
	Backups    []model.OutboundRef
	Fastest    bool   // v0.20: model.Rule.Fastest
	Target     string // v0.20: the 规则方案 target Out was resolved from (device subjects)
	Unresolved bool   // v0.20: that target has no node (Out is block)
	NodeID     int64  // node / external layer: the source node
	ExtSubID   int64
	ExtSubName string
	Link       string
}

func (r srule) ref() RuleRef {
	return RuleRef{Layer: r.Layer, LayerIndex: r.LayerIndex, Effective: r.N, RuleID: r.RuleID, Label: r.Label, Link: r.Link}
}

// subject is one first-match rule list with its fallback.
type subject struct {
	Kind           string
	Scope          Scope
	Proxy, Gateway bool
	SniffAware     bool
	Rules          []srule
	Default        string
	DefaultBackups []model.OutboundRef
	DefaultLink    string
	Note           string

	in      *Input
	idx     *index
	device  *model.Device
	profile *Profile
}

// defaultRef is the RuleRef of the default / final row.
func (s *subject) defaultRef() RuleRef {
	layer, label := "default", "默认出口"
	if s.Kind == subProfile {
		layer, label = "final", "兜底"
	}
	return RuleRef{Layer: layer, Effective: len(s.Rules) + 1, Label: label, Link: s.DefaultLink}
}

// index is the lookup tables over Input.
type index struct {
	nodes    map[int64]model.Node
	relays   map[int64]model.Relay
	exts     map[int64]model.ExternalSub
	groups   map[string]GroupState // by members key
	preIDs   []int64
	postIDs  []int64
	settings model.Settings
}

func newIndex(in *Input) *index {
	x := &index{nodes: map[int64]model.Node{}, relays: map[int64]model.Relay{}, exts: map[int64]model.ExternalSub{},
		groups: map[string]GroupState{}, settings: in.Settings}
	for _, n := range in.Nodes {
		x.nodes[n.ID] = n
	}
	for _, r := range in.Relays {
		x.relays[r.ID] = r
	}
	for _, e := range in.ExtSubs {
		x.exts[e.ID] = e
	}
	for _, g := range in.Failover {
		x.groups[groupKey(g.Members, g.Fastest)] = g
	}
	pre, post := model.SplitGlobal(in.GlobalRules)
	for _, r := range pre {
		x.preIDs = append(x.preIDs, r.ID)
	}
	for _, r := range post {
		x.postIDs = append(x.postIDs, r.ID)
	}
	return x
}

// canon returns the canonical node: / relay: ref.
func canon(r model.OutboundRef) model.OutboundRef {
	if id, ok := r.NodeID(); ok {
		return model.NodeRef(id)
	}
	if id, ok := r.RelayID(); ok {
		return model.RelayRef(id)
	}
	return r
}

func membersKey(m []model.OutboundRef) string {
	s := make([]string, len(m))
	for i, r := range m {
		s[i] = string(canon(r))
	}
	return strings.Join(s, ",")
}

// groupKey is membersKey plus the mode (as GET /api/failover "key").
func groupKey(m []model.OutboundRef, fastest bool) string {
	if fastest {
		return "fast:" + membersKey(m)
	}
	return membersKey(m)
}

// outLabel names an outbound (device subjects) or a subscription target.
func (x *index) outLabel(out string, prof *Profile) string {
	switch out {
	case "direct":
		return "直连"
	case "block":
		return "拦截"
	case "drop":
		return "拦截（静默）"
	case subscribe.OutProxy:
		return subscribe.GroupSelect
	case subscribe.OutAuto:
		return subscribe.GroupAuto
	}
	r := model.OutboundRef(out)
	if id, ok := r.NodeID(); ok {
		if n, ok := x.nodes[id]; ok {
			return "「" + n.Name + "」"
		}
		return fmt.Sprintf("节点 #%d（已删除）", id)
	}
	if id, ok := r.RelayID(); ok {
		if rl, ok := x.relays[id]; ok {
			return "中转机「" + rl.Name + "」"
		}
		return fmt.Sprintf("中转机 #%d", id)
	}
	if id, ok := subscribe.ServerID(out); ok {
		if rl, ok := x.relays[id]; ok {
			return "服务器「" + rl.Name + "」"
		}
		return fmt.Sprintf("服务器 #%d", id)
	}
	if id, ok := subscribe.ExtID(out); ok {
		if e, ok := x.exts[id]; ok {
			return "外部订阅「" + e.Name + "」"
		}
		return fmt.Sprintf("外部订阅 #%d", id)
	}
	if id, ok := subscribe.GroupID(out); ok && prof != nil {
		for _, g := range prof.Profile.Groups {
			if g.ID == id {
				return "分组「" + g.Name + "」"
			}
		}
		return fmt.Sprintf("分组 #%d", id)
	}
	return out
}

// isExit: the outbound is a node / relay (or, for profiles, anything
// that is not direct / block / drop).
func isExit(out string) bool {
	switch out {
	case "direct", "block", "drop", "":
		return false
	}
	return true
}

// LayerLabel names a rule of the effective list (「前置全局规则 #2」).
func LayerLabel(layer string, index int, nodeName, extName string) string {
	n := index + 1
	switch layer {
	case string(model.LayerGlobalPre):
		return fmt.Sprintf("前置全局规则 #%d", n)
	case string(model.LayerGlobal):
		return fmt.Sprintf("全局规则 #%d", n)
	case string(model.LayerNode):
		return fmt.Sprintf("节点「%s」规则 #%d", nodeName, n)
	case string(model.LayerExternal):
		return fmt.Sprintf("外部订阅「%s」规则 #%d", extName, n)
	case subscribe.LayerProfile:
		return fmt.Sprintf("方案规则 #%d", n)
	}
	return fmt.Sprintf("设备规则 #%d", n)
}

// profileLink is the page of a 规则方案.
func profileLink(id int64) string { return "/rules/profiles/" + strconv.FormatInt(id, 10) }

func globalLink(id int64) string {
	if id > 0 {
		return "/rules?rule=" + strconv.FormatInt(id, 10)
	}
	return "/rules"
}

// deviceSubject builds the subject of device d.
func deviceSubject(in *Input, x *index, d model.Device) *subject {
	s := &subject{Kind: subDevice, Scope: Scope{Type: ScopeDevice, ID: d.ID, Name: d.Name}, in: in, idx: x,
		device: &d, Proxy: d.ProxyAccess(), Gateway: d.GatewayIdentified() && in.Settings.Gateway.Enabled,
		SniffAware: d.ProxyAccess(), Default: string(d.DefaultOutbound), DefaultBackups: d.BackupOutbounds}
	dl := "/devices/" + strconv.FormatInt(d.ID, 10) + "?tab=rules"
	s.DefaultLink = dl
	if !s.Proxy && !s.Gateway {
		s.Note = "旁路由没有开启，这台设备现在不经过本机"
	}
	if !d.Enabled {
		s.Note = "这台设备已停用"
	}
	for _, er := range model.EffectiveRules(d, in.Nodes, in.GlobalRules) {
		if !er.Rule.Enabled {
			continue
		}
		r := srule{N: len(s.Rules) + 1, Layer: string(er.Layer), LayerIndex: er.Index, RuleID: er.Rule.ID,
			Match: er.Rule.Match, Out: string(er.Rule.Outbound), Backups: er.Rule.Backups,
			Fastest: er.Rule.Fastest, Target: er.Target, Unresolved: er.Unresolved,
			NodeID: er.Source.NodeID, ExtSubID: er.Source.ExtSubID, ExtSubName: er.Source.ExtSubName,
			Label: LayerLabel(string(er.Layer), er.Index, er.Source.NodeName, er.Source.ExtSubName)}
		switch er.Layer {
		case model.LayerGlobalPre, model.LayerGlobal:
			r.Link = globalLink(er.Rule.ID)
		case model.LayerProfile:
			r.Link = profileLink(er.Source.ProfileID)
			if er.Rule.ID > 0 {
				r.Link += "?rule=" + strconv.FormatInt(er.Rule.ID, 10)
			}
		case model.LayerNode:
			r.Link = "/nodes/" + strconv.FormatInt(er.Source.NodeID, 10) + "/rules"
			if er.Rule.ID > 0 {
				r.Link += "?rule=" + strconv.FormatInt(er.Rule.ID, 10)
			}
		case model.LayerExternal:
			r.Link = "/subscriptions?tab=external"
		default:
			r.Link = dl
			if er.Rule.ID > 0 {
				r.Link += "&rule=" + strconv.FormatInt(er.Rule.ID, 10)
			}
		}
		s.Rules = append(s.Rules, r)
	}
	return s
}

// globalRulesSubject is the global list alone (前置 then 后置) with the
// given scope and fallback.
func globalRulesSubject(in *Input, x *index, kind string, scope Scope, def model.OutboundRef) *subject {
	s := &subject{Kind: kind, Scope: scope, in: in, idx: x, Default: string(def)}
	pre, post := model.SplitGlobal(in.GlobalRules)
	add := func(layer string, list []model.Rule) {
		for i, r := range list {
			if !r.Enabled {
				continue
			}
			s.Rules = append(s.Rules, srule{N: len(s.Rules) + 1, Layer: layer, LayerIndex: i, RuleID: r.ID,
				Match: r.Match, Out: string(r.Outbound), Backups: r.Backups,
				Label: LayerLabel(layer, i, "", ""), Link: globalLink(r.ID)})
		}
	}
	add(string(model.LayerGlobalPre), pre)
	add(string(model.LayerGlobal), post)
	return s
}

// unknownSubject is the gateway's 其他设备 policy (nil when the gateway is off
// or unknown clients are blocked).
func unknownSubject(in *Input, x *index) *subject {
	g := in.Settings.Gateway
	model.FillGatewayDefaults(&g)
	if !g.Enabled || g.UnknownPolicy == model.UnknownBlock {
		return nil
	}
	s := globalRulesSubject(in, x, subUnknown, Scope{Type: ScopeUnknown, Name: "其他设备（默认策略）"}, g.UnknownOutbound)
	s.Gateway = true
	s.DefaultLink = "/gateway?tab=devices" // v0.35: 陌生设备怎么处理 is on the 接入设备 tab
	return s
}

// globalSubject is the global rule list as its own scope. Path-specific
// checks run when some subject evaluates it on that path.
func globalSubject(in *Input, x *index) *subject {
	s := globalRulesSubject(in, x, subGlobal, Scope{Type: ScopeGlobal, Name: "全局规则"}, "")
	for _, d := range in.Devices {
		if d.Enabled && d.InheritGlobalRules && d.ProxyAccess() {
			s.Proxy = true
		}
	}
	if u := unknownSubject(in, x); u != nil {
		s.Gateway = true
	}
	s.DefaultLink = "/rules"
	return s
}

// profileSubject is a subscription rule profile.
func profileSubject(in *Input, x *index, p *Profile) *subject {
	link := profileLink(p.Profile.ID)
	s := &subject{Kind: subProfile, Scope: Scope{Type: ScopeProfile, ID: p.Profile.ID, Name: p.Profile.Name},
		in: in, idx: x, profile: p, Default: p.Final, DefaultLink: link}
	pre, post := model.SplitGlobal(in.GlobalRules)
	for _, r := range p.Rules {
		sr := srule{N: len(s.Rules) + 1, Layer: r.Layer, LayerIndex: r.Index, Match: r.Match, Out: r.Target}
		switch {
		case r.Layer == subscribe.LayerGlobalPre:
			if r.Index < len(pre) {
				sr.RuleID = pre[r.Index].ID
			}
			sr.Label, sr.Link = LayerLabel(r.Layer, r.Index, "", ""), globalLink(sr.RuleID)
		case r.Layer == subscribe.LayerGlobal:
			if r.Index < len(post) {
				sr.RuleID = post[r.Index].ID
			}
			sr.Label, sr.Link = LayerLabel(r.Layer, r.Index, "", ""), globalLink(sr.RuleID)
		case r.Layer == subscribe.LayerProfile:
			if r.Index < len(p.Profile.Rules) {
				sr.RuleID = p.Profile.Rules[r.Index].ID
			}
			sr.Label, sr.Link = LayerLabel(r.Layer, r.Index, "", ""), link
			if sr.RuleID > 0 {
				sr.Link += "?rule=" + strconv.FormatInt(sr.RuleID, 10)
			}
		default: // external:<id>
			sr.Layer = string(model.LayerExternal)
			if id, err := strconv.ParseInt(strings.TrimPrefix(r.Layer, "external:"), 10, 64); err == nil {
				sr.ExtSubID = id
				sr.ExtSubName = x.exts[id].Name
			}
			sr.Label, sr.Link = LayerLabel(sr.Layer, r.Index, "", sr.ExtSubName), "/subscriptions?tab=external"
		}
		s.Rules = append(s.Rules, sr)
	}
	return s
}

// ruleAt returns the rule at effective position n.
func (s *subject) ruleAt(n int) (srule, bool) {
	if n >= 1 && n <= len(s.Rules) {
		return s.Rules[n-1], true
	}
	return srule{}, false
}

// refsOf maps effective positions to refs.
func (s *subject) refsOf(ns ...int) []RuleRef {
	var out []RuleRef
	for _, n := range ns {
		if r, ok := s.ruleAt(n); ok {
			out = append(out, r.ref())
		} else if n == len(s.Rules)+1 {
			out = append(out, s.defaultRef())
		}
	}
	return out
}

func (s *subject) outLabel(out string) string { return s.idx.outLabel(out, s.profile) }

// subjects lists every subject of a full check, in report order.
func subjects(in *Input, x *index) []*subject {
	out := []*subject{globalSubject(in, x)}
	devs := slices.Clone(in.Devices)
	slices.SortStableFunc(devs, func(a, b model.Device) int { return int(a.ID - b.ID) })
	for _, d := range devs {
		if d.Enabled {
			out = append(out, deviceSubject(in, x, d))
		}
	}
	if u := unknownSubject(in, x); u != nil {
		out = append(out, u)
	}
	for i := range in.Profiles {
		out = append(out, profileSubject(in, x, &in.Profiles[i]))
	}
	return out
}

// OutLabeler names outbounds / subscription targets the way the findings
// do (profileID > 0: that profile's custom groups are known too).
func OutLabeler(in Input, profileID int64) func(string) string {
	x := newIndex(&in)
	var p *Profile
	for i := range in.Profiles {
		if in.Profiles[i].Profile.ID == profileID {
			p = &in.Profiles[i]
		}
	}
	return func(out string) string { return x.outLabel(out, p) }
}
