package configcheck

import (
	"fmt"
	"strings"

	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
)

// Text is the wording and grading of one rulecheck finding.
type Text struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Fix      string `json:"fix"`
}

// Describe grades and words a rulecheck finding. entries is the checked
// list (the ip_only_proxy grade looks at the other rules); out names an
// outbound / target key.
func Describe(f rulecheck.Finding, entries []rulecheck.Entry, out func(string) string) Text {
	t := Text{Category: CatConflict, Severity: Warn}
	by := labels(f.By)
	byOut := outs(f.By, out)
	sample := strings.Join(head(f.Items, 5), "、")
	if f.Covered > 5 && len(f.Items) > 0 {
		sample += " 等"
	}
	label, o := f.Rule.Label, out(f.Rule.Out)
	switch f.Kind {
	case rulecheck.KindDuplicate:
		t.Title = fmt.Sprintf("%s 和 %s 条件完全一样", label, by)
		if f.SameOutcome {
			t.Severity, t.Detail, t.Fix = Info, "出口也一样，这条是多余的。", "可以删掉这条。"
		} else {
			t.Detail = fmt.Sprintf("这条永远不会生效：流量都按 %s 走（%s）。", by, byOut)
			t.Fix = fmt.Sprintf("想让它生效，把它移到 %s 前面，或者删掉其中一条。", by)
		}
	case rulecheck.KindShadowed:
		t.Title = label + " 不会生效"
		if f.SameOutcome {
			t.Severity = Info
			t.Detail = fmt.Sprintf("它的条件都已被 %s 接走，而且出口一样：%s。", by, sample)
			t.Fix = "这条是多余的，可以删掉。"
		} else {
			t.Detail = fmt.Sprintf("它的条件都已被 %s 接走（走%s），不会按这条走%s：%s。", by, byOut, o, sample)
			t.Fix = fmt.Sprintf("想让它生效，把它移到 %s 前面，或在那边去掉这些条目。", by)
		}
	case rulecheck.KindPartial:
		t.Title = fmt.Sprintf("%s 有 %d / %d 个条目不会生效", label, f.Covered, f.Total)
		if f.SameOutcome {
			t.Severity = Info
			t.Detail = fmt.Sprintf("这些条目已被 %s 接走（出口一样）：%s。", by, sample)
			t.Fix = "重复的条目可以删掉。"
		} else {
			t.Detail = fmt.Sprintf("这些条目已被 %s 接走（走%s），不会按这条走%s：%s。", by, byOut, o, sample)
			t.Fix = "如果这些条目应该按这条规则走，把它移到前面。"
		}
	case rulecheck.KindCatchall:
		what := "所有流量"
		if len(f.Items) > 0 && (f.Items[0] == "tcp" || f.Items[0] == "udp") {
			what = "所有 " + strings.ToUpper(f.Items[0]) + " 流量"
		}
		t.Title = fmt.Sprintf("%s 会接走%s", label, what)
		switch {
		case what != "所有流量":
			other := "UDP"
			if f.Items[0] == "udp" {
				other = "TCP"
			}
			t.Severity = Info
			t.Detail = fmt.Sprintf("它只看网络类型，不看网站或 IP：%s都走%s，后面的规则和默认出口只处理 %s 流量。", what, o, other)
			t.Fix = "如果这不是你想要的，加上端口、域名或 IP 条件缩小范围。"
		case f.Covered == 0 && f.SameOutcome:
			t.Severity = Info
			t.Detail = fmt.Sprintf("它没有限定网站或 IP，走%s。它是最后一条，出口和默认出口一样，没有影响。", o)
			t.Fix = "可以删掉这条，效果不变。"
		case f.Covered == 0:
			t.Detail = fmt.Sprintf("它没有限定网站或 IP，所有流量都走%s，默认出口不会再用上。", o)
			t.Fix = "如果想用默认出口，删掉这条或加上条件缩小范围；想全走这里，直接改默认出口更清楚。"
		default:
			t.Detail = fmt.Sprintf("它没有限定网站或 IP，所有流量都走%s：它后面的 %d 条规则（%s）和默认出口都不会再用上。",
				o, f.Covered, more(labels(f.Later), f.Covered > len(f.Later)))
			t.Fix = "把它挪到最后，或者加上域名 / IP 条件缩小范围。"
		}
	case rulecheck.KindInvertBroad:
		t.Severity = Info
		items := strings.Join(head(f.Items, 5), "、")
		t.Title = label + " 是“反选”规则"
		t.Detail = fmt.Sprintf("除了 %s 之外的流量都走%s，后面的规则只会处理 %s 的流量。", items, o, items)
		t.Fix = "确认这是你想要的；如果不是，取消“反选”。"
	case rulecheck.KindIPOnlyProxy:
		t.Severity = Info
		if ipOnlyMatters(f, entries) {
			t.Severity = Warn
		}
		next := "默认出口"
		if f.Next != "" {
			next = "默认出口" + out(f.Next)
		}
		t.Title = label + " 只看 IP，用域名访问时不会命中"
		t.Detail = fmt.Sprintf("代理方式下设备通常把域名直接交给服务器，服务器不做 DNS 解析，所以这条（%s）对用域名访问的网站不会命中，"+
			"流量会继续往下匹配，没有别的规则接走就走%s。只有直接用 IP 连接的流量才会走%s。", strings.Join(head(f.Items, 5), "、"), next, o)
		t.Fix = "改用 geosite / 域名条件（例如 geoip:cn 配 geosite:cn），或者让这台设备改用旁路由方式。"
	case rulecheck.KindIPBeforeDomain:
		t.Severity = Info
		t.Title = label + "（按 IP）排在域名规则前面"
		t.Detail = fmt.Sprintf("旁路由下网站会先解析成 IP 再匹配：后面 %d 条走别的出口的域名规则（%s）里的网站，如果解析到 %s 的地址，会先被这条接走（走%s），不按它们自己的出口走。",
			f.Covered, more(labels(f.Later), f.Covered > len(f.Later)), strings.Join(head(f.Items, 3), "、"), o)
		t.Fix = "如果这不是你想要的，把这条 IP 规则挪到这些域名规则后面。"
	}
	// provider rules cannot be edited here: an IP-only line from an
	// external subscription is a note, never a warning with a fix that
	// cannot be applied
	if (f.Kind == rulecheck.KindIPOnlyProxy || f.Kind == rulecheck.KindIPBeforeDomain) && f.Rule.Layer == string(model.LayerExternal) {
		t.Severity = Info
		t.Fix = "这条来自外部订阅，没法在这里修改；需要时可以在「订阅」→「外部订阅」里关掉导入规则。"
	}
	// the covering rule is in a layer that always comes first
	if (f.Kind == rulecheck.KindDuplicate || f.Kind == rulecheck.KindShadowed || f.Kind == rulecheck.KindPartial) && !f.SameOutcome {
		cross, pre := false, false
		for _, b := range f.By {
			cross = cross || b.Layer != f.Rule.Layer
			pre = pre || b.Layer == string(model.LayerGlobalPre)
		}
		switch {
		case f.Rule.Layer == string(model.LayerExternal):
			// by design our own rules come first
			t.Severity = Info
			t.Fix = "外部订阅的规则总是排在你自己的规则后面，这是正常的；不需要处理。"
		case cross && pre:
			t.Fix = fmt.Sprintf("%s 排在它前面，没法把它移过去：可以让这台设备 / 本方案「不用」那条前置规则，或者到「分流规则」页修改它。", by)
		case cross:
			t.Fix = fmt.Sprintf("它和 %s 不在同一个列表里，没法直接调整顺序：改掉其中一条，或者在那边去掉这些条目。", by)
		}
	}
	return t
}

// ipOnlyMatters: a geoip rule (not private) whose exit differs from the
// default, without a geosite rule of the same name and exit that already
// takes the domain requests.
func ipOnlyMatters(f rulecheck.Finding, entries []rulecheck.Entry) bool {
	if f.SameOutcome {
		return false
	}
	var me *rulecheck.Entry
	for i := range entries {
		if entries[i].Effective == f.Rule.Effective {
			me = &entries[i]
		}
	}
	if me == nil {
		return false
	}
	for _, g := range me.Match.GeoIP {
		if g == "private" {
			continue
		}
		covered := false
		for _, e := range entries {
			if e.Out == me.Out && contains(e.Match.Geosite, g) {
				covered = true
			}
		}
		if !covered {
			return true
		}
	}
	return false
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func more(s string, cut bool) string {
	if cut {
		return s + " 等"
	}
	return s
}

func head(list []string, n int) []string {
	if len(list) > n {
		return list[:n]
	}
	return list
}

func labels(refs []rulecheck.Ref) string {
	if len(refs) == 0 {
		return "前面的规则"
	}
	var l []string
	for _, r := range refs {
		l = append(l, r.Label)
	}
	return strings.Join(l, "、")
}

func outs(refs []rulecheck.Ref, out func(string) string) string {
	var l []string
	seen := map[string]bool{}
	for _, r := range refs {
		o := out(r.Out)
		if !seen[o] {
			seen[o] = true
			l = append(l, o)
		}
	}
	return strings.Join(l, " / ")
}

// entries returns the rulecheck list of s (Effective = 1-based position).
func (s *subject) entries() []rulecheck.Entry {
	out := make([]rulecheck.Entry, 0, len(s.Rules))
	for _, r := range s.Rules {
		out = append(out, rulecheck.Entry{Ref: rulecheck.Ref{Effective: r.N, Layer: r.Layer, Index: r.LayerIndex, Label: r.Label, Out: r.Out},
			Match: r.Match})
	}
	return out
}

func (s *subject) options() rulecheck.Options {
	return rulecheck.Options{SniffAware: s.SniffAware, Proxy: s.Proxy, Gateway: s.Gateway, Default: s.Default}
}

// conflicts runs the rule-order checks of s. It also returns the raw
// findings (dead-rule marking in the graph).
func (s *subject) conflicts() ([]Finding, []rulecheck.Finding) {
	entries := s.entries()
	raw := rulecheck.Check(entries, s.in.Settings.RuleSets, s.options())
	out := make([]Finding, 0, len(raw))
	extIPOnly := map[int64]int{} // external sub → index in out (aggregated)
	extCount := map[int]int{}    // index in out → IP-only lines
	for _, rf := range raw {
		if s.pathOnly(rf) {
			continue
		}
		if rf.Kind == rulecheck.KindIPOnlyProxy && rf.Rule.Layer == string(model.LayerExternal) {
			// one note per external subscription, not one per IP line
			r, _ := s.ruleAt(rf.Rule.Effective)
			if i, ok := extIPOnly[r.ExtSubID]; ok {
				extCount[i]++
				out[i].Title = fmt.Sprintf("外部订阅「%s」有 %d 条只看 IP 的规则", r.ExtSubName, extCount[i])
				continue
			}
			extIPOnly[r.ExtSubID] = len(out)
			extCount[len(out)] = 1
		}
		t := Describe(rf, entries, s.outLabel)
		f := Finding{Kind: rf.Kind, Severity: t.Severity, Category: t.Category, Scope: s.Scope,
			Title: t.Title, Detail: t.Detail, Fix: t.Fix}
		f.Rules = s.refsOf(rf.Rule.Effective)
		for _, b := range rf.By {
			f.Rules = append(f.Rules, s.refsOf(b.Effective)...)
		}
		for _, l := range rf.Later {
			f.Rules = append(f.Rules, s.refsOf(l.Effective)...)
		}
		if len(f.Rules) > 0 && f.Rules[0].Link != "" {
			f.Action = &Action{Type: "link", To: f.Rules[0].Link, Label: "去修改"}
		}
		f.finish("")
		out = append(out, f)
	}
	for _, i := range extIPOnly {
		if f := &out[i]; extCount[i] > 1 {
			f.Detail = fmt.Sprintf("代理方式下用域名访问的网站不会命中这些规则（%s 等），流量会继续往下匹配。只有直接用 IP 连接的流量才会按它们走。", f.Rules[0].Label)
		}
	}
	return out, raw
}

// pathOnly: the global subject has no fallback of its own (each device /
// the unknown devices bring theirs), so findings graded against the
// fallback are left to the subjects that evaluate the global rules with
// their real default (Run dedupes them to one).
func (s *subject) pathOnly(rf rulecheck.Finding) bool {
	if s.Kind != subGlobal || s.Default != "" {
		return false
	}
	switch rf.Kind {
	case rulecheck.KindIPOnlyProxy:
		return true
	case rulecheck.KindCatchall:
		return rf.Covered == 0 // the last rule: graded against the default
	}
	return false
}
