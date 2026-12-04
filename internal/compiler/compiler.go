// Package compiler turns the database state into one sing-box config.
//
// CONTRACT (used by internal/api and internal/runtime):
package compiler

import (
	"net/netip"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// Input is a snapshot of everything the compiler needs.
type Input struct {
	Settings model.Settings
	Nodes    []model.Node   // all nodes; disabled ones are still emitted if referenced
	Devices  []model.Device // with Rules populated
	// GlobalRules is the global rule list (v0.4); node rules travel on Nodes.
	// Each enabled device's route is its model.EffectiveRules list.
	GlobalRules []model.Rule
	// Relays (v0.7 中转机). A relay outbound "relay-<id>" is emitted when the
	// relay is enabled, is the RelayID of an emitted node, or is referenced
	// as "relay:<id>" by an emitted route / ruleSetDetour / gateway ref.
	// Relay Enabled / Status never change how a chained node compiles.
	Relays []model.Relay
	// Clash API for latency tests / stats. Always bound to loopback.
	ClashAPIListen string // e.g. "127.0.0.1:9090"
	ClashAPISecret string
	// Gateway (v0.5 旁路由). With Active=false the output equals v0.4 except
	// that access:"gateway" devices are not users of the mixed inbound.
	// Policy / unknown outbound / remoteDns / tunAddress come from
	// Settings.Gateway.
	Gateway GatewayInput
	// NaiveUnavailable (v0.9): the local sing-box cannot run naive
	// outbounds (purego build without libcronet.so); naive nodes are then
	// rejected instead of breaking the whole config at start.
	NaiveUnavailable bool
	// RuleListDir is the directory of the bundled lists and built-in
	// categories (internal/rulelists). "" = the bundled geosite / geoip
	// lists are downloaded by sing-box like any other.
	RuleListDir string
	// RuleSetFile finds the copy of a remote rule set on this machine (by
	// tag, URL and format "binary" | "source"). Not ok (or a nil func) = the
	// set is emitted as "remote": sing-box downloads it when it starts.
	RuleSetFile func(tag, url, format string) (RuleSetFile, bool)
}

// GatewayInput is the resolved runtime part of gateway mode.
type GatewayInput struct {
	Active   bool     // Settings.Gateway.Enabled && preflight OK (and not stripped after a failed start)
	LANCIDRs []string // resolved client networks (preflight.LANCIDRs); scopes the unknown-client layer
	// DNSFallback, only used when !Active: a LAN address (the server IP) on
	// which a plain DNS listener (port 53, hijack-dns → dns.final) is
	// emitted, so LAN clients that point their DNS at this host keep
	// resolving while the tun cannot run. "" = none.
	DNSFallback string
}

// Compile validates the input and returns the sing-box config as indented
// JSON. Validation errors (unknown node referenced, bad CIDR, bad regex,
// invalid port, empty rule, duplicate username…) are returned as
// *ValidationError and no config is produced.
func Compile(in Input) ([]byte, error) { return compile(in) }

// ValidationError lists every problem found, not just the first.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string { return validationErrorString(e) }

// OutboundTag returns the sing-box tag used for a reference:
// "direct" -> "direct", "block" -> "block", "node:12" -> "node-12",
// "relay:3" -> "relay-3".
func OutboundTag(r model.OutboundRef) string { return outboundTag(r) }

// Explain simulates routing for one device and one target, using the same
// semantics the compiled config has, so the UI rule tester can show which
// rule would match. It evaluates model.EffectiveRules(d, nodes, global)
// (device → node → global → default) and reports the deciding Layer.
//
// target is a host ("api.openai.com"), an IP ("1.1.1.1"), optionally with
// ":port" ("example.com:443", "[::1]:53"), or a URL ("https://x.com/a").
// Port defaults to 443 when absent. Network is assumed "tcp".
//
// Geosite / GeoIP matchers cannot be evaluated offline: a rule that would
// otherwise depend on them sets Uncertain=true and evaluation continues as if
// it did NOT match, collecting it in result.Uncertain. For an IP target, a
// rule whose domain/geosite matchers would otherwise not match is also
// Uncertain, since the compiled config sniffs HTTP Host / TLS SNI first.
// A disabled device yields RuleIndex -1 and Outbound "block" (its
// connections fail authentication). A loopback target (localhost,
// *.localhost, 127.0.0.0/8, ::1) also yields RuleIndex -1 and "block": the
// compiled config rejects it before any device rule. (The proxy listen IP and
// Clash API IP are rejected too, but Explain does not see Settings.)
func Explain(d model.Device, nodes []model.Node, global []model.Rule, target string) ExplainResult {
	return explain(d, nodes, global, nil, target)
}

// ExplainWithRuleSets is Explain with the user rule sets (v0.9,
// Settings.RuleSets) known: inline sets are evaluated, remote ones are
// uncertain. Inverted and logical ("组合条件") rules are evaluated in
// three-valued logic (not unknown = unknown; and = min; or = max).
func ExplainWithRuleSets(d model.Device, nodes []model.Node, global []model.Rule, ruleSets []model.UserRuleSet, target string) ExplainResult {
	return explain(d, nodes, global, ruleSets, target)
}

// ExplainWithSets is ExplainWithRuleSets with the content of some geosite /
// geoip / non-inline sets known: those sets stop being uncertain, the ones
// resolve has no content for (an error) stay so.
func ExplainWithSets(d model.Device, nodes []model.Node, global []model.Rule, ruleSets []model.UserRuleSet, resolve SetResolver, target string) ExplainResult {
	return explainOpts(d, nodes, global, SimulateOptions{RuleSets: ruleSets, Sets: resolve, offline: true}, target)
}

// SimulateOptions (v0.11, 模拟请求) extend ExplainWithRuleSets.
type SimulateOptions struct {
	RuleSets []model.UserRuleSet
	// Via is the inbound the request enters by: "proxy" (代理端口) or
	// "gateway" (旁路由). "" = the device's own: gateway for a gateway-only
	// device, proxy otherwise.
	Via string
	// Sets expands geosite / geoip / remote user rule sets (nil = they stay
	// uncertain, as in Explain).
	Sets SetResolver
	// ResolvedIP is the address a domain target resolves to. Used only when
	// Via is gateway: the client dials that IP and sing-box sniffs the name,
	// so IP conditions match it and domain conditions match the name.
	ResolvedIP netip.Addr
	// Trace records every enabled rule evaluated before the verdict.
	Trace bool
	// offline: Sets only knows local content; the result is an Explain.
	offline bool
}

// SetKind is the kind of rule set a SetResolver expands.
type SetKind string

const (
	SetGeosite SetKind = "geosite"
	SetGeoIP   SetKind = "geoip"
	SetUser    SetKind = "user" // remote Settings.RuleSets entry
)

// SetRule is one headless rule of an expanded rule set. Opaque = it has
// conditions the evaluator does not model (always uncertain).
type SetRule struct {
	Match  model.RuleMatch
	Opaque bool
}

// SetResolver returns the rules of a rule set or an error (download or
// conversion failure); the set is then uncertain.
type SetResolver func(kind SetKind, name string) ([]SetRule, error)

// TargetHost parses a rule-tester target (URL, host[:port], IP) the way
// Explain does and returns the lower-case host and whether it is an IP.
func TargetHost(target string) (host string, isIP bool) {
	t := parseTarget(target)
	return t.host, t.isIP
}

// Simulate is ExplainWithRuleSets with SimulateOptions.
func Simulate(d model.Device, nodes []model.Node, global []model.Rule, opts SimulateOptions, target string) ExplainResult {
	return explainOpts(d, nodes, global, opts, target)
}

// ExplainStep is one rule evaluated by Simulate with Trace.
type ExplainStep struct {
	EffectiveIndex int               `json:"effectiveIndex"`
	Layer          model.RuleLayer   `json:"layer"`
	LayerIndex     int               `json:"layerIndex"`
	Verdict        string            `json:"verdict"` // "no" | "unknown" | "yes"
	Why            string            `json:"why,omitempty"`
	Outbound       model.OutboundRef `json:"outbound"`
	// Backups (v0.16): the rule's 备用节点 (Outbound is the primary).
	Backups []model.OutboundRef `json:"backups,omitempty"`
	Fastest bool                `json:"fastest,omitempty"` // v0.20: model.Rule.Fastest
	Note    string              `json:"note,omitempty"`
}

// RuleSetUse reports a rule set Simulate expanded (or failed to).
type RuleSetUse struct {
	Kind  SetKind `json:"kind"`
	Name  string  `json:"name"`
	Rules int     `json:"rules"`
	Error string  `json:"error,omitempty"`
}

type ExplainResult struct {
	Host      string            `json:"host"`
	Port      int               `json:"port"`
	IsIP      bool              `json:"isIp"`
	RuleIndex int               `json:"ruleIndex"` // 0-based index into d.Rules; -1 = fell through to default
	Outbound  model.OutboundRef `json:"outbound"`
	// Backups (v0.16): 备用节点 of the deciding rule (or of the device
	// default on the default layer); empty for builtin / block / drop.
	// Outbound is always the primary.
	Backups []model.OutboundRef `json:"backups,omitempty"`
	// Fastest / Target (v0.20): see model.Rule.Fastest, EffectiveRule.Target.
	Fastest   bool   `json:"fastest,omitempty"`
	Target    string `json:"target,omitempty"`
	Reason    string `json:"reason"`    // e.g. `域名后缀 "openai.com"`, "无规则命中，使用默认出口"
	Uncertain []int  `json:"uncertain"` // device-layer indices of earlier rules skipped because they use geosite/geoip or may match a sniffed domain

	// v0.4 layered rules. RuleIndex is set only when Layer == device.
	Layer              model.RuleLayer  `json:"layer"`              // device | node | global | default | builtin
	LayerIndex         int              `json:"layerIndex"`         // index within Layer's list; -1 for default/builtin
	EffectiveIndex     int              `json:"effectiveIndex"`     // index into model.EffectiveRules; -1 for default/builtin
	Note               string           `json:"note"`               // matched rule's note; "" for default/builtin
	Source             model.RuleSource `json:"source"`             // node layer only
	UncertainEffective []int            `json:"uncertainEffective"` // effective indices of every rule skipped as uncertain (never nil)

	// RelayID (v0.7): for a node:N outbound whose node has a RelayID, that
	// relay's id; for a relay:N outbound, N; otherwise 0 (omitted).
	RelayID int64 `json:"relayId,omitempty"`

	// v0.11 Simulate only (omitted by Explain).
	Via            string        `json:"via,omitempty"`            // "proxy" | "gateway"
	Why            string        `json:"why,omitempty"`            // the matched condition, e.g. `域名后缀 "x"` (no notes)
	ResolvedIP     string        `json:"resolvedIp,omitempty"`     // IP conditions were matched against it
	Steps          []ExplainStep `json:"steps,omitempty"`          // Trace: enabled rules evaluated, in order
	StepsTruncated bool          `json:"stepsTruncated,omitempty"` // Trace stopped after maxTraceSteps
	RuleSetsUsed   []RuleSetUse  `json:"ruleSetsUsed,omitempty"`
}

// RefFromTag is the inverse of OutboundTag: "direct" -> direct, "block" ->
// block, "node-12" -> "node:12", "relay-3" -> "relay:3". Any other tag
// (inbound tags, "dns-out", "node-0", "node-x", "probe-…"…) reports false.
func RefFromTag(tag string) (model.OutboundRef, bool) {
	switch tag {
	case "direct":
		return model.OutboundDirect, true
	case "block":
		return model.OutboundBlock, true
	}
	if id, ok := tagID(tag, "node-"); ok {
		return model.NodeRef(id), true
	}
	if id, ok := tagID(tag, model.RelayTagPrefix); ok {
		return model.RelayRef(id), true
	}
	return "", false
}

// tagID parses "<prefix><positive id without leading zero>".
func tagID(tag, prefix string) (int64, bool) {
	rest, ok := strings.CutPrefix(tag, prefix)
	if !ok || rest == "" || rest[0] < '1' || rest[0] > '9' {
		return 0, false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

// ProbeConfig (v0.7, relay "suggest") returns a minimal throw-away config:
// log warn, dns-direct from s, no inbounds, the relay outbound "relay-<id>"
// and, per node, "probe-d-<nodeID>" (no detour) and "probe-r-<nodeID>"
// (detour relay-<id>); default_domain_resolver dns-direct and the Clash API
// on clashListen. The map gives nodeID -> [directTag, viaTag].
func ProbeConfig(s model.Settings, nodes []model.Node, relay model.Relay, clashListen, secret string) ([]byte, map[int64][2]string, error) {
	return probeConfig(s, nodes, relay, clashListen, secret)
}
