package compiler

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

var (
	usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)
	geoNameRe  = regexp.MustCompile(`^[a-z0-9!@._-]+$`)
)

var validLogLevels = map[string]bool{
	"trace": true, "debug": true, "info": true, "warn": true, "warning": true,
	"error": true, "fatal": true, "panic": true,
}

type validator struct {
	problems []string
	relays   map[int64]model.Relay // v0.7: relay:N existence
	// ruleSets (v0.9): Settings.RuleSets by name, set by validateSettings
	// (which runs before any rule is validated).
	ruleSets map[string]model.UserRuleSet
}

func (v *validator) add(format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf(format, args...))
}

func deviceLabel(d model.Device) string {
	if d.Name != "" {
		return d.Name
	}
	if d.Username != "" {
		return d.Username
	}
	return "#" + strconv.FormatInt(d.ID, 10)
}

// checkRef validates syntax and existence of a reference; where names the
// location for the message.
func (v *validator) checkRef(where string, r model.OutboundRef, nodes map[int64]model.Node) {
	if err := r.Validate(); err != nil {
		v.add("%s: 出口 %q 无效（应为 direct、block、node:<id> 或 relay:<id>）", where, string(r))
		return
	}
	if id, ok := r.NodeID(); ok {
		if _, exists := nodes[id]; !exists {
			v.add("%s: 出口引用的节点 #%d 不存在", where, id)
		}
	}
	if id, ok := r.RelayID(); ok {
		if _, exists := v.relays[id]; !exists {
			v.add("%s: 出口引用的中转机 #%d 不存在", where, id)
		}
	}
}

// checkBackups (v0.16) validates a 备用节点 list: structure first
// (model.BackupProblem, reported alone), then existence of each entry. A
// backup relay without the relay role is reported by the relay emission pass
// (the referenced pass marks backups like primaries).
func (v *validator) checkBackups(where string, primary model.OutboundRef, backups []model.OutboundRef, nodes map[int64]model.Node) {
	if msg := model.BackupProblem(primary, backups); msg != "" {
		v.add("%s: %s", where, msg)
		return
	}
	for i, b := range backups {
		if id, ok := b.NodeID(); ok {
			if _, exists := nodes[id]; !exists {
				v.add("%s: 备用节点 %d 引用的节点 #%d 不存在", where, i+1, id)
			}
		}
		if id, ok := b.RelayID(); ok {
			if _, exists := v.relays[id]; !exists {
				v.add("%s: 备用节点 %d 引用的中转机 #%d 不存在", where, i+1, id)
			}
		}
	}
}

func (v *validator) validateSettings(s model.Settings, nodes map[int64]model.Node) {
	if net.ParseIP(s.ProxyListen) == nil {
		v.add("设置: 监听地址 %q 不是合法 IP", s.ProxyListen)
	}
	if s.ProxyPort < 1 || s.ProxyPort > 65535 {
		v.add("设置: 代理端口 %d 无效（1-65535）", s.ProxyPort)
	}
	if s.LogLevel != "" && !validLogLevels[s.LogLevel] {
		v.add("设置: 日志级别 %q 无效", s.LogLevel)
	}
	if s.RuleSetDetour.IsReject() {
		v.add("设置: 规则集下载出口不能为 %s", string(s.RuleSetDetour))
	} else if s.RuleSetDetour != "" {
		v.checkRef("设置: 规则集下载出口", s.RuleSetDetour, nodes)
	}
	for _, u := range []struct{ label, val string }{{"geosite 下载地址", s.GeositeURL}, {"geoip 下载地址", s.GeoIPURL}} {
		if u.val == "" {
			continue
		}
		pu, err := url.Parse(strings.ReplaceAll(u.val, "{name}", "x"))
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
			v.add("设置: %s %q 不是合法的 http(s) URL", u.label, u.val)
		}
	}
	v.validateRuleSets(s.RuleSets, nodes)
}

func (v *validator) validateDevices(all, enabled []model.Device, nodes map[int64]model.Node) {
	seen := map[string]string{}
	for _, d := range all {
		if d.Username == "" {
			continue
		}
		if prev, dup := seen[d.Username]; dup {
			v.add("设备 %s: 用户名 %q 与设备 %s 重复", deviceLabel(d), d.Username, prev)
			continue
		}
		seen[d.Username] = deviceLabel(d)
	}
	for _, d := range enabled {
		dl := "设备 " + deviceLabel(d)
		if !usernameRe.MatchString(d.Username) {
			v.add("%s: 用户名 %q 无效（需匹配 ^[a-z0-9][a-z0-9_-]{1,31}$）", dl, d.Username)
		}
		if msg := passwordProblem(d.Password); msg != "" {
			v.add("%s: %s", dl, msg)
		}
		v.checkRef(dl+" 默认出口", d.DefaultOutbound, nodes)
		v.checkBackups(dl+" 默认出口", d.DefaultOutbound, d.BackupOutbounds, nodes)
		for i, r := range d.Rules {
			if !r.Enabled {
				continue
			}
			v.validateRuleFor(fmt.Sprintf("%s 规则 #%d", dl, i+1), r, nodes, gatewayCapable(d))
		}
	}
	// v0.20: the conditions of every 规则方案 an enabled device uses (once
	// each; the resolved exits come from nodes, so they exist).
	checked := map[int64]bool{}
	for _, d := range enabled {
		if d.Profile == nil || checked[d.Profile.ID] {
			continue
		}
		checked[d.Profile.ID] = true
		for i, r := range d.Profile.Rules {
			if r.Enabled {
				v.validateRule(fmt.Sprintf("规则方案 %s 规则 #%d", d.Profile.Name, i+1),
					model.Rule{Match: r.Match, Outbound: model.OutboundDirect}, nodes)
			}
		}
	}
}

// nodeLabel names a node for messages (its name, else #id).
func nodeLabel(n model.Node) string {
	if n.Name != "" {
		return n.Name
	}
	return "#" + strconv.FormatInt(n.ID, 10)
}

// validateLayerRules validates every node's enabled rules and the enabled
// global rules, whether or not any device inherits them, so a stored list can
// never make a later compile fail unexpectedly.
func (v *validator) validateLayerRules(nodes []model.Node, global []model.Rule, byID map[int64]model.Node) {
	for _, n := range nodes {
		for i, r := range n.Rules {
			if r.Enabled {
				v.validateRule(fmt.Sprintf("节点 %s 规则 #%d", nodeLabel(n), i+1), r, byID)
			}
		}
	}
	pre, post := model.SplitGlobal(global)
	for i, r := range pre {
		if r.Enabled {
			v.validateRule(fmt.Sprintf("前置全局规则 #%d", i+1), r, byID)
		}
	}
	for i, r := range post {
		if r.Enabled {
			v.validateRule(fmt.Sprintf("全局规则 #%d", i+1), r, byID)
		}
	}
}

func passwordProblem(p string) string {
	if len(p) < 4 || len(p) > 64 {
		return "密码长度须为 4-64"
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c > 0x7e {
			return "密码只能包含可打印 ASCII 字符"
		}
		if c == ':' || c == '@' {
			return "密码不能包含 ':' 或 '@'"
		}
	}
	return ""
}

// validCIDR accepts a prefix ("10.0.0.0/8") or a bare IP, as sing-box does.
func validCIDR(s string) bool {
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

func parseCIDR(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

// parsePortRange parses "a:b", ":b", "a:" into an inclusive range.
func parsePortRange(s string) (lo, hi int, ok bool) {
	a, b, found := strings.Cut(s, ":")
	if !found || (a == "" && b == "") {
		return 0, 0, false
	}
	lo, hi = 1, 65535
	var err error
	if a != "" {
		if lo, err = strconv.Atoi(a); err != nil || lo < 1 || lo > 65535 {
			return 0, 0, false
		}
	}
	if b != "" {
		if hi, err = strconv.Atoi(b); err != nil || hi < 1 || hi > 65535 {
			return 0, 0, false
		}
	}
	if lo > hi {
		return 0, 0, false
	}
	return lo, hi, true
}
