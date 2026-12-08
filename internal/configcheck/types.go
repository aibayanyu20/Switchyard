// Package configcheck is the v0.19 配置体检: one list of findings over the
// whole configuration — rule conflicts (规则跳转), exits that do not work,
// 备用节点 gaps and DNS leaks — plus the 规则走向 graph of one subject
// (a device, the gateway's 其他设备 policy, or a subscription rule
// profile).
//
// The package is pure: the API layer loads everything into Input (store,
// failover state, gateway state, the compiled gateway config) and calls
// Run / Subject / Graph. Nothing here does I/O or network.
package configcheck

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Severities.
const (
	Danger = "danger"
	Warn   = "warn"
	Info   = "info"
)

// Categories.
const (
	CatConflict = "conflict" // 规则冲突 / 规则跳转
	CatExit     = "exit"     // 出口
	CatDNS      = "dns"      // DNS 泄露
	CatFailover = "failover" // 备用节点
)

// Scope types.
const (
	ScopeDevice  = "device"
	ScopeUnknown = "unknown" // 其他设备（默认策略）: unregistered clients of the gateway
	ScopeGlobal  = "global"  // 全局规则
	ScopeProfile = "profile" // 规则方案
	ScopeGateway = "gateway" // 旁路由设置
	ScopeSystem  = "system"  // 系统设置 / 节点
)

// Finding kinds (besides the rulecheck kinds duplicate / shadowed /
// partial / catchall / invert_broad / ip_only_proxy / ip_before_domain).
const (
	KindExitDisabled       = "exit_disabled"
	KindExitRemoved        = "exit_removed"
	KindExitDead           = "exit_dead"
	KindGroupAllDown       = "group_all_down"
	KindBackupDisabled     = "backup_disabled"
	KindFailoverLayer      = "failover_layer"
	KindProfileUnresolved  = "profile_unresolved"   // v0.20
	KindProfileProxyDirect = "profile_proxy_direct" // v0.20
	KindExtTargetCollapse  = "ext_target_collapsed"
	KindGlobalCollapsed    = "target_collapsed"
	KindSubGeoIPResolve    = "dns_sub_geoip_resolve"
	KindGWIPOnlyNode       = "dns_gw_iponly_node"
	KindGWMirrorShadow     = "dns_gw_mirror_shadow"
	KindGWRemoteSet        = "dns_gw_remote_set"
	KindGWIPv6Bypass       = "dns_gw_ipv6_bypass"
	KindGWRemoteHostname   = "dns_gw_remote_hostname"
	KindKillSwitchOff      = "killswitch_off"
	KindGWDNSFallback      = "gateway_dns_fallback"
	KindDNSDirectPlain     = "dns_direct_plaintext"
	KindDNSNodeHostname    = "dns_node_hostname"
	KindGWLocalDNSPublic   = "dns_gw_local_public" // v0.34 本地解析 points at a non-LAN IPv4
)

// Setting actions (POST /api/config-check/apply).
const (
	ActionProfileGeoIPNoResolve = "profile.geoipNoResolve"
	ActionGatewayDNSIPv4Only    = "gateway.dnsIPv4Only"
)

// Finding is one problem (or note) of the configuration.
type Finding struct {
	ID       string    `json:"id"` // stable: kind:scopeType:scopeId[:extra]:rule refs
	Kind     string    `json:"kind"`
	Severity string    `json:"severity"` // danger | warn | info
	Category string    `json:"category"` // conflict | exit | dns | failover
	Scope    Scope     `json:"scope"`
	Rules    []RuleRef `json:"rules"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Fix      string    `json:"fix"`
	Action   *Action   `json:"action,omitempty"`

	// dedupe key (ID without the scope)
	key string
}

// Scope is what a finding is about.
type Scope struct {
	Type string `json:"type"` // device | unknown | global | profile | gateway | system
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// RuleRef points at one rule (or the default / final row) of a subject.
type RuleRef struct {
	Layer      string `json:"layer"`      // pre | device | node | global | external | profile | default | final
	LayerIndex int    `json:"layerIndex"` // 0-based within the layer
	// Effective is the 1-based position in the subject's effective order
	// (enabled rules only; the default / final row is last); 0 = n/a.
	Effective int    `json:"effective"`
	RuleID    int64  `json:"ruleId,omitempty"`
	Label     string `json:"label"`          // 「设备规则 #2」
	Link      string `json:"link,omitempty"` // UI route to edit it
}

// Action is the button of a finding: a link to where it is fixed, or a
// setting the API can turn on (POST /api/config-check/apply).
type Action struct {
	Type  string `json:"type"`            // link | setting
	To    string `json:"to,omitempty"`    // link: UI route
	Key   string `json:"key,omitempty"`   // setting: ActionProfileGeoIPNoResolve | ActionGatewayDNSIPv4Only
	ID    int64  `json:"id,omitempty"`    // setting: the profile id (profile.geoipNoResolve)
	Label string `json:"label,omitempty"` // button text
}

// Summary counts findings by severity.
type Summary struct {
	Danger int `json:"danger"`
	Warn   int `json:"warn"`
	Info   int `json:"info"`
}

// Summarize counts fs.
func Summarize(fs []Finding) Summary {
	var s Summary
	for _, f := range fs {
		switch f.Severity {
		case Danger:
			s.Danger++
		case Warn:
			s.Warn++
		default:
			s.Info++
		}
	}
	return s
}

func sevRank(s string) int {
	switch s {
	case Danger:
		return 0
	case Warn:
		return 1
	}
	return 2
}

// Sort orders findings: severity, then scope, then first rule position.
func Sort(fs []Finding) {
	slices.SortStableFunc(fs, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(sevRank(a.Severity), sevRank(b.Severity)),
			cmp.Compare(scopeRank(a.Scope.Type), scopeRank(b.Scope.Type)),
			cmp.Compare(a.Scope.ID, b.Scope.ID),
			cmp.Compare(firstEff(a), firstEff(b)))
	})
}

func scopeRank(t string) int {
	return slices.Index([]string{ScopeSystem, ScopeGateway, ScopeGlobal, ScopeDevice, ScopeUnknown, ScopeProfile}, t)
}

func firstEff(f Finding) int {
	if len(f.Rules) == 0 {
		return 0
	}
	return f.Rules[0].Effective
}

// finish fills ID / key from kind, scope, extra and the rule refs.
func (f *Finding) finish(extra string) {
	refs := make([]string, 0, len(f.Rules))
	for _, r := range f.Rules {
		if r.RuleID > 0 {
			refs = append(refs, strconv.FormatInt(r.RuleID, 10))
		} else {
			refs = append(refs, r.Layer+"#"+strconv.Itoa(r.LayerIndex))
		}
	}
	tail := strings.Join(refs, ",")
	if extra != "" {
		tail = extra + ":" + tail
	}
	f.key = f.Kind + ":" + tail
	f.ID = f.Kind + ":" + f.Scope.Type + ":" + strconv.FormatInt(f.Scope.ID, 10) + ":" + tail
	if f.Rules == nil {
		f.Rules = []RuleRef{}
	}
}

// allGlobal reports whether every rule of f is a global (前置 / 后置) rule.
func (f Finding) allGlobal() bool {
	if len(f.Rules) == 0 {
		return false
	}
	for _, r := range f.Rules {
		if r.Layer != "pre" && r.Layer != "global" {
			return false
		}
	}
	return true
}

// ForRule reports whether f mentions the rule at effective position n.
func (f Finding) ForRule(n int) bool {
	for _, r := range f.Rules {
		if r.Effective == n && n > 0 {
			return true
		}
	}
	return false
}
