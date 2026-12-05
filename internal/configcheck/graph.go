package configcheck

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/dnsspec"
	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
	"switchyard/internal/subscribe"
)

// GraphResult is GET /api/config-graph: one subject's rules in order, the
// exits they reach and the findings about them.
type GraphResult struct {
	Subject  GraphSubject `json:"subject"`
	Rules    []GraphRule  `json:"rules"`
	Exits    []GraphExit  `json:"exits"`
	Findings []Finding    `json:"findings"`
}

// GraphSubject describes what the graph is about.
type GraphSubject struct {
	Kind string   `json:"kind"` // device | unknown | profile
	ID   int64    `json:"id,omitempty"`
	Name string   `json:"name"`
	Via  []string `json:"via"`            // proxy | gateway (device); gateway (unknown); [] (profile)
	Note string   `json:"note,omitempty"` // e.g. 「这台设备已停用」
}

// GraphRule is one row: an enabled rule, or the last default / final row.
type GraphRule struct {
	N          int       `json:"n"`     // 1-based effective position
	Layer      string    `json:"layer"` // pre | device | node | global | external | profile | default | final
	LayerIndex int       `json:"layerIndex"`
	RuleID     int64     `json:"ruleId,omitempty"`
	Label      string    `json:"label"`   // 「设备规则 #2」
	Summary    string    `json:"summary"` // 「访问 openai.com 等 2 个网站时」
	Exit       string    `json:"exit"`    // exit ref (GraphExit.ref)
	Backups    []string  `json:"backups"` // 备用节点 refs
	DNS        *GraphDNS `json:"dns,omitempty"`
	Findings   []string  `json:"findings"` // Finding ids mentioning this row
	Dead       bool      `json:"dead"`     // never reached: shadowed, or after a catch-all
	Link       string    `json:"link,omitempty"`
}

// GraphDNS is who answers the DNS of a row's domains.
type GraphDNS struct {
	Kind  string `json:"kind"`  // remote | direct | node | client
	Label string `json:"label"` // 「经节点 1.1.1.1」「本地 223.5.5.5」「客户端本地 DNS」
	Leak  bool   `json:"leak"`
}

// GraphExit is one exit reachable from the rows.
type GraphExit struct {
	Ref     string   `json:"ref"`
	Kind    string   `json:"kind"` // direct | block | node | relay | failover | group | server | ext | builtin
	Label   string   `json:"label"`
	Detail  string   `json:"detail,omitempty"`
	Members []string `json:"members"` // failover / group / builtin members
	Chain   []string `json:"chain"`   // relay hops before the node
	Server  *IDName  `json:"server,omitempty"`
	ExtSub  *IDName  `json:"extSub,omitempty"`
	// Auto (group): members are also added by name (按名字自动加入)
	Auto    bool   `json:"auto,omitempty"`
	Health  string `json:"health"` // ok | down | disabled | removed | unknown
	Latency *int   `json:"latencyMs,omitempty"`
}

// IDName is a small {id, name} pair.
type IDName struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Graph subject kinds.
const (
	GraphDevice  = "device"
	GraphUnknown = "unknown"
	GraphProfile = "profile"
)

// Graph builds the 规则走向 of one subject; ok=false when it does not
// exist (unknown: the gateway is off or blocks unknown devices).
func Graph(in Input, kind string, id int64) (GraphResult, bool) {
	x := newIndex(&in)
	var s *subject
	switch kind {
	case GraphDevice:
		for _, d := range in.Devices {
			if d.ID == id {
				s = deviceSubject(&in, x, d)
			}
		}
	case GraphUnknown:
		s = unknownSubject(&in, x)
	case GraphProfile:
		for i := range in.Profiles {
			if in.Profiles[i].Profile.ID == id {
				s = profileSubject(&in, x, &in.Profiles[i])
			}
		}
	}
	if s == nil {
		return GraphResult{}, false
	}
	return s.graph(), true
}

func (s *subject) graph() GraphResult {
	fs := s.all(s.shadows())
	Sort(fs)
	if fs == nil {
		fs = []Finding{}
	}
	g := GraphResult{Findings: fs, Rules: []GraphRule{}, Exits: []GraphExit{}}
	g.Subject = GraphSubject{Kind: s.Kind, ID: s.Scope.ID, Name: s.Scope.Name, Via: []string{}, Note: s.Note}
	if s.Proxy {
		g.Subject.Via = append(g.Subject.Via, "proxy")
	}
	if s.Gateway {
		g.Subject.Via = append(g.Subject.Via, "gateway")
	}

	// dead rows
	_, raw := s.conflicts()
	dead := map[int]bool{}
	for _, f := range raw {
		switch f.Kind {
		case rulecheck.KindShadowed, rulecheck.KindDuplicate:
			dead[f.Rule.Effective] = true
		case rulecheck.KindCatchall:
			if len(f.Items) > 0 && f.Items[0] == "all" {
				for n := f.Rule.Effective + 1; n <= len(s.Rules)+1; n++ {
					dead[n] = true
				}
			}
		}
	}
	// DNS leaks found by the checks
	leak := map[int]bool{}
	for _, f := range fs {
		if (f.Kind == KindGWMirrorShadow || f.Kind == KindGWIPOnlyNode) && len(f.Rules) > 0 {
			leak[f.Rules[0].Effective] = true
		}
	}
	ex := newExitSet(s)
	row := func(n int, layer string, li int, id int64, label, summary, out string, backups []model.OutboundRef, fastest bool, m *model.RuleMatch, link string) {
		r := GraphRule{N: n, Layer: layer, LayerIndex: li, RuleID: id, Label: label, Summary: summary,
			Exit: ex.add(out, backups, fastest), Backups: []string{}, Dead: dead[n], Link: link, Findings: []string{}}
		for _, b := range backups {
			r.Backups = append(r.Backups, string(canon(b)))
		}
		r.DNS = s.dnsFor(n, out, m, leak[n])
		for _, f := range fs {
			if f.ForRule(n) {
				r.Findings = append(r.Findings, f.ID)
			}
		}
		g.Rules = append(g.Rules, r)
	}
	for _, r := range s.Rules {
		m := r.Match
		row(r.N, r.Layer, r.LayerIndex, r.RuleID, r.Label, RuleSummary(r.Match), r.Out, r.Backups, r.Fastest, &m, r.Link)
	}
	d := s.defaultRef()
	sum := "其他所有流量"
	if s.Kind == subProfile {
		sum = "没被上面规则接走的流量"
	}
	row(d.Effective, d.Layer, 0, 0, d.Label, sum, s.Default, s.DefaultBackups, false, nil, d.Link)
	g.Exits = ex.list
	return g
}

// dnsFor says who answers the DNS of row n (m nil = the default row).
func (s *subject) dnsFor(n int, out string, m *model.RuleMatch, leaked bool) *GraphDNS {
	direct := &GraphDNS{Kind: "direct", Label: "本地 " + s.dnsDirectLabel()}
	if s.Kind == subProfile {
		if out == "block" || out == "drop" {
			return nil
		}
		if !isExit(out) {
			return &GraphDNS{Kind: "client", Label: "客户端本地 DNS"}
		}
		if l := s.geoipLeak(); l.clash > 0 && n >= l.clash {
			apps := "Clash"
			if l.quanx > 0 {
				apps = "Clash、Quantumult X"
			}
			return &GraphDNS{Kind: "client", Label: "客户端先在本地解析（" + apps + "：国内公共 DNS 可见；小火箭：运营商可见）", Leak: true}
		}
		return &GraphDNS{Kind: "remote", Label: "代理服务器解析"}
	}
	if out == "block" || out == "drop" {
		return nil
	}
	if s.Gateway {
		if m != nil && (!rulecheck.DomainShaped(*m) || s.ipOnly(*m)) && !isExit(out) {
			return nil // an IP rule: its DNS is decided elsewhere
		}
		if !isExit(out) {
			return direct
		}
		if leaked {
			direct.Leak = true
			return direct
		}
		if m != nil && s.ipOnly(*m) {
			if isExit(s.Default) {
				return &GraphDNS{Kind: "node", Label: "经默认出口的节点 " + s.remoteDNSLabel()}
			}
			direct.Leak = true
			return direct
		}
		return &GraphDNS{Kind: "node", Label: "经节点 " + s.remoteDNSLabel()}
	}
	if s.Proxy {
		if isExit(out) {
			return &GraphDNS{Kind: "remote", Label: "远端解析（节点那边）"}
		}
		return direct
	}
	return nil
}

func (s *subject) remoteDNSLabel() string {
	g := s.in.Settings.Gateway
	model.FillGatewayDefaults(&g)
	if d, err := dnsspec.Parse(g.RemoteDNS, "tcp", []string{"tcp", "tls", "https"}, ""); err == nil {
		return d.Host
	}
	return g.RemoteDNS
}

// exitSet collects the exits of a graph (each once, members included).
type exitSet struct {
	s    *subject
	list []GraphExit
	seen map[string]bool
}

func newExitSet(s *subject) *exitSet { return &exitSet{s: s, seen: map[string]bool{}} }

// add registers the exit of out (+ backups) and returns its ref.
func (e *exitSet) add(out string, backups []model.OutboundRef, fastest bool) string {
	p := canon(model.OutboundRef(out))
	if len(backups) > 0 && p.IsExit() {
		members := model.Members(p, backups)
		ref := "failover:" + groupKey(members, fastest)
		if !e.seen[ref] {
			e.seen[ref] = true
			x := GraphExit{Ref: ref, Kind: "failover", Label: fmt.Sprintf("%s + %d 个备用", e.s.outLabel(string(p)), len(backups)),
				Members: []string{}, Chain: []string{}, Health: "unknown"}
			for _, m := range members {
				x.Members = append(x.Members, string(canon(m)))
			}
			if g, ok := e.s.idx.groups[groupKey(members, fastest)]; ok {
				x.Health = "ok"
				if g.AllDown {
					x.Health = "down"
				}
				if g.Active != "" {
					x.Detail = "正在用：" + e.s.outLabel(string(g.Active))
				}
			}
			if x.Detail == "" {
				x.Detail = "按顺序用第一个能用的"
				if fastest {
					x.Detail = "自动选延迟最低的节点"
				}
			}
			if fastest {
				x.Label = fmt.Sprintf("%d 个节点里自动选最快", len(members))
			}
			e.list = append(e.list, x)
			for _, m := range members {
				e.add(string(m), nil, false)
			}
		}
		return ref
	}
	ref := string(p)
	if e.seen[ref] {
		return ref
	}
	e.seen[ref] = true
	x := e.s.exitOf(ref)
	e.list = append(e.list, x)
	for _, c := range x.Chain {
		e.add(c, nil, false)
	}
	for _, m := range x.Members {
		e.add(m, nil, false)
	}
	return ref
}

// exitOf describes one plain exit ref.
func (s *subject) exitOf(ref string) GraphExit {
	x := GraphExit{Ref: ref, Label: s.outLabel(ref), Members: []string{}, Chain: []string{}, Health: "unknown"}
	ix := s.idx
	r := model.OutboundRef(ref)
	switch {
	case ref == "direct":
		x.Kind, x.Health = "direct", "ok"
	case ref == "block" || ref == "drop":
		x.Kind, x.Health = "block", "ok"
	case ref == subscribe.OutProxy || ref == subscribe.OutAuto:
		x.Kind, x.Health = "builtin", "ok"
		x.Detail = "手动选择节点"
		if ref == subscribe.OutAuto {
			x.Detail = "自动选延迟最低的节点"
		}
		for _, rl := range s.in.Relays {
			if rl.IsExit() && rl.Enabled && rl.DeployedAt != nil {
				x.Members = append(x.Members, subscribe.ServerTarget(rl.ID))
			}
		}
		for _, e := range s.in.ExtSubs {
			if e.Enabled {
				x.Members = append(x.Members, subscribe.ExtTarget(e.ID))
			}
		}
	default:
		if id, ok := r.NodeID(); ok {
			x.Kind = "node"
			n, ok := ix.nodes[id]
			if !ok {
				x.Health = "removed"
				return x
			}
			if n.RelayID != nil {
				x.Chain = append(x.Chain, string(model.RelayRef(*n.RelayID)))
			}
			if n.ServerID != nil {
				x.Server = &IDName{ID: *n.ServerID, Name: n.ServerName}
			}
			if n.ExtSubID != nil {
				x.ExtSub = &IDName{ID: *n.ExtSubID, Name: n.ExtSubName}
			}
			x.Detail = strings.TrimSpace(n.Protocol + " " + n.Server)
			x.Latency = n.LatencyMs
			x.Health = s.nodeHealth(n)
			return x
		}
		if id, ok := r.RelayID(); ok {
			x.Kind = "relay"
			rl, ok := ix.relays[id]
			if !ok {
				x.Health = "removed"
				return x
			}
			x.Detail = rl.DialAddress()
			x.Latency = rl.LastDelayMs
			switch {
			case !rl.Enabled:
				x.Health = "disabled"
			case relayDead(rl):
				x.Health = "down"
			case rl.Status == model.RelayReady:
				x.Health = "ok"
			}
			return x
		}
		if id, ok := subscribe.ServerID(ref); ok {
			x.Kind = "server"
			rl, ok := ix.relays[id]
			if !ok {
				x.Health = "removed"
				return x
			}
			x.Server = &IDName{ID: rl.ID, Name: rl.Name}
			switch {
			case !rl.Enabled:
				x.Health = "disabled"
			case relayDead(rl):
				x.Health = "down"
			case rl.Status == model.RelayReady:
				x.Health = "ok"
			}
			return x
		}
		if id, ok := subscribe.ExtID(ref); ok {
			x.Kind = "ext"
			e, ok := ix.exts[id]
			if !ok {
				x.Health = "removed"
				return x
			}
			x.ExtSub = &IDName{ID: e.ID, Name: e.Name}
			switch {
			case !e.Enabled:
				x.Health = "disabled"
			case e.LastError != "":
				x.Health, x.Detail = "down", "上次更新失败："+e.LastError
			case e.LastOKAt != nil:
				x.Health = "ok"
			}
			return x
		}
		if id, ok := subscribe.GroupID(ref); ok && s.profile != nil {
			x.Kind = "group"
			for _, g := range s.profile.Profile.Groups {
				if g.ID != id {
					continue
				}
				x.Members = append(x.Members, g.Members...)
				x.Health = "ok"
				x.Detail = groupKindText(g.Kind)
				if len(g.Include) > 0 {
					x.Detail += "；按名字自动加入：" + strings.Join(g.Include, "、")
					x.Auto = true
					// the nodes the rendered group adds by name (servers'
					// nodes and external-subscription nodes)
					for _, n := range s.in.Nodes {
						if !n.Enabled || n.ExtRemoved || n.DirectTwin || (n.ServerID == nil && n.ExtSubID == nil) {
							continue
						}
						ref := subscribe.NodeMember(n.ID)
						if subscribe.NameMatches(n.Name, g.Include, g.Exclude) && !slices.Contains(x.Members, ref) {
							x.Members = append(x.Members, ref)
						}
					}
				}
				return x
			}
			x.Health = "removed"
			return x
		}
	}
	return x
}

func groupKindText(k string) string {
	switch k {
	case model.GroupKindURLTest:
		return "自动测速（选延迟最低）"
	case model.GroupKindFallback:
		return "故障转移（按顺序用第一个能用的）"
	case model.GroupKindLoadBalance:
		return "负载均衡"
	}
	return "手动选择"
}

func (s *subject) nodeHealth(n model.Node) string {
	switch {
	case n.ExtRemoved:
		return "removed"
	case !n.Enabled:
		return "disabled"
	}
	if n.RelayID != nil {
		if r, ok := s.idx.relays[*n.RelayID]; ok && relayDead(r) {
			return "down"
		}
	}
	// live failover state wins over the last manual test
	ref := model.NodeRef(n.ID)
	for _, g := range s.in.Failover {
		switch g.Health[ref] {
		case "down":
			return "down"
		case "up":
			return "ok"
		}
	}
	if n.LatencyMs != nil {
		if *n.LatencyMs < 0 {
			return "down"
		}
		return "ok"
	}
	return "unknown"
}

// RuleSummary says in plain words when a rule applies: 「访问 openai.com 等 2 个网站时」.
func RuleSummary(m model.RuleMatch) string {
	if m.Logical != nil {
		var parts []string
		for _, c := range m.Logical.Rules {
			parts = append(parts, strings.TrimSpace(strings.TrimSuffix(RuleSummary(c), "时")))
		}
		join := "并且"
		if m.Logical.Mode == model.LogicalOr {
			join = "或者"
		}
		s := strings.Join(parts, " "+join+" ")
		if m.Invert {
			return "不满足（" + s + "）时"
		}
		return withShi(s)
	}
	var parts []string
	var hosts []string
	hosts = append(hosts, m.Domain...)
	hosts = append(hosts, m.DomainSuffix...)
	for _, k := range m.DomainKeyword {
		hosts = append(hosts, "含“"+k+"”")
	}
	for _, r := range m.DomainRegex {
		hosts = append(hosts, "匹配 "+r)
	}
	if len(hosts) > 0 {
		s := "访问 " + strings.Join(head(hosts, 2), "、")
		if len(hosts) > 2 {
			s += fmt.Sprintf(" 等 %d 个网站", len(hosts))
		}
		parts = append(parts, s)
	}
	if len(m.Geosite) > 0 {
		parts = append(parts, "访问 geosite:"+strings.Join(m.Geosite, "、")+" 里的网站")
	}
	if len(m.RuleSet) > 0 {
		names := slices.Clone(m.RuleSet)
		for i, n := range names {
			if c, ok := model.CatalogByName(n); ok {
				names[i] = c.Label
			}
		}
		parts = append(parts, "命中规则集 "+strings.Join(names, "、"))
	}
	var ips []string
	for _, g := range m.GeoIP {
		ips = append(ips, "geoip:"+g)
	}
	ips = append(ips, head(m.IPCIDR, 2)...)
	if len(ips) > 0 {
		s := "目标 IP 属于 " + strings.Join(head(ips, 3), "、")
		if len(m.IPCIDR) > 2 {
			s += " 等"
		}
		parts = append(parts, s)
	}
	if m.IPIsPrivate {
		parts = append(parts, "访问局域网 / 私有地址")
	}
	dest := strings.Join(parts, "或")
	var cond []string
	if m.Network != "" {
		cond = append(cond, strings.ToUpper(m.Network))
	}
	if len(m.Port)+len(m.PortRange) > 0 {
		var ps []string
		for _, p := range m.Port {
			ps = append(ps, strconv.Itoa(p))
		}
		ps = append(ps, m.PortRange...)
		cond = append(cond, "端口 "+strings.Join(head(ps, 4), "、"))
	}
	if len(m.Protocol) > 0 {
		cond = append(cond, "协议 "+strings.Join(m.Protocol, "、"))
	}
	if len(m.Client) > 0 {
		cond = append(cond, "客户端 "+strings.Join(m.Client, "、"))
	}
	if m.IPVersion != 0 {
		cond = append(cond, "IPv"+strconv.Itoa(m.IPVersion))
	}
	var src []string
	src = append(src, head(m.SourceIPCIDR, 2)...)
	if m.SourceIPIsPrivate {
		src = append(src, "局域网")
	}
	for _, p := range m.SourcePort {
		src = append(src, "端口 "+strconv.Itoa(p))
	}
	src = append(src, m.SourcePortRange...)
	if len(src) > 0 {
		cond = append(cond, "来源 "+strings.Join(head(src, 3), "、"))
	}
	all := dest
	if len(cond) > 0 {
		c := strings.Join(cond, "，")
		if all == "" {
			all = c + " 的流量"
		} else {
			all += "（" + c + "）"
		}
	}
	if all == "" {
		all = "任何流量"
	}
	if m.Invert {
		return "除了" + all + "之外"
	}
	return withShi(all)
}

// withShi appends 时, with a space after a Latin word / number.
func withShi(s string) string {
	if c := s[len(s)-1]; c < 0x80 && c != ')' {
		return s + " 时"
	}
	return s + "时"
}
