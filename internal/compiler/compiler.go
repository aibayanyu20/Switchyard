// Package compiler turns the database state into one sing-box config.
//
// CONTRACT (used by internal/api and internal/runtime):
package compiler

import (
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
	// Clash API for latency tests / stats. Always bound to loopback.
	ClashAPIListen string // e.g. "127.0.0.1:9090"
	ClashAPISecret string
	// Gateway (v0.5 旁路由). With Active=false the output equals v0.4 except
	// that access:"gateway" devices are not users of the mixed inbound.
	// Policy / unknown outbound / remoteDns / tunAddress come from
	// Settings.Gateway.
	Gateway GatewayInput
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
// "direct" -> "direct", "block" -> "block", "node:12" -> "node-12".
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
	return explain(d, nodes, global, target)
}

type ExplainResult struct {
	Host      string            `json:"host"`
	Port      int               `json:"port"`
	IsIP      bool              `json:"isIp"`
	RuleIndex int               `json:"ruleIndex"` // 0-based index into d.Rules; -1 = fell through to default
	Outbound  model.OutboundRef `json:"outbound"`
	Reason    string            `json:"reason"`    // e.g. `域名后缀 "openai.com"`, "无规则命中，使用默认出口"
	Uncertain []int             `json:"uncertain"` // device-layer indices of earlier rules skipped because they use geosite/geoip or may match a sniffed domain

	// v0.4 layered rules. RuleIndex is set only when Layer == device.
	Layer              model.RuleLayer  `json:"layer"`              // device | node | global | default | builtin
	LayerIndex         int              `json:"layerIndex"`         // index within Layer's list; -1 for default/builtin
	EffectiveIndex     int              `json:"effectiveIndex"`     // index into model.EffectiveRules; -1 for default/builtin
	Note               string           `json:"note"`               // matched rule's note; "" for default/builtin
	Source             model.RuleSource `json:"source"`             // node layer only
	UncertainEffective []int            `json:"uncertainEffective"` // effective indices of every rule skipped as uncertain (never nil)
}

// RefFromTag is the inverse of OutboundTag: "direct" -> direct, "block" ->
// block, "node-12" -> "node:12". Any other tag (inbound tags, "dns-out",
// "node-0", "node-x"…) reports false.
func RefFromTag(tag string) (model.OutboundRef, bool) {
	switch tag {
	case "direct":
		return model.OutboundDirect, true
	case "block":
		return model.OutboundBlock, true
	}
	rest, ok := strings.CutPrefix(tag, "node-")
	if !ok || rest == "" || rest[0] < '1' || rest[0] > '9' {
		return "", false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return "", false
	}
	return model.NodeRef(id), true
}
