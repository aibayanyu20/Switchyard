// Package model holds the domain types shared by every other package.
// This file is the contract between packages: do not change field names or
// JSON tags without updating docs/API.md and every package that uses them.
package model

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Outbound references
// ---------------------------------------------------------------------------

// OutboundRef points at where traffic goes. Encoded as a string:
//
//	"direct"      connect directly from the server
//	"block"       reject the connection
//	"node:<id>"   a Node by its database id, e.g. "node:12"
//
// "group:<id>" is reserved for M2 (node groups) and must be rejected by
// Validate until groups exist.
type OutboundRef string

const (
	OutboundDirect OutboundRef = "direct"
	OutboundBlock  OutboundRef = "block"
)

// NodeRef builds a reference to a node.
func NodeRef(id int64) OutboundRef { return OutboundRef("node:" + strconv.FormatInt(id, 10)) }

// NodeID returns the node id and true when the ref points at a node.
func (r OutboundRef) NodeID() (int64, bool) {
	s, ok := strings.CutPrefix(string(r), "node:")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// Validate checks the syntax only (not whether the node exists).
func (r OutboundRef) Validate() error {
	switch r {
	case OutboundDirect, OutboundBlock:
		return nil
	}
	if _, ok := r.NodeID(); ok {
		return nil
	}
	return fmt.Errorf("invalid outbound %q: want direct, block or node:<id>", string(r))
}

// ---------------------------------------------------------------------------
// Nodes
// ---------------------------------------------------------------------------

// Node is one upstream proxy server.
//
// Outbound holds the complete sing-box outbound object for this node
// EXCEPT the "tag" field, which the compiler assigns. Example:
//
//	{"type":"vless","server":"la1.example.net","server_port":443,"uuid":"…",
//	 "flow":"xtls-rprx-vision","tls":{"enabled":true,"server_name":"www.apple.com",
//	 "utls":{"enabled":true,"fingerprint":"chrome"},
//	 "reality":{"enabled":true,"public_key":"…","short_id":"…"}}}
//
// Protocol/Server/Port/Transport/Security are denormalised summary fields for
// list display and search; the linkparse package fills them from the link and
// the store keeps them in sync with Outbound via SummarizeOutbound.
type Node struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Source    string          `json:"source"`    // free text group label, e.g. "自建节点"; "" = manual
	Protocol  string          `json:"protocol"`  // sing-box outbound type: vless, vmess, trojan, shadowsocks, hysteria2, tuic, socks, http, anytls
	Server    string          `json:"server"`    // host or IP
	Port      int             `json:"port"`      // server_port
	Transport string          `json:"transport"` // "", "ws", "grpc", "http", "httpupgrade", "quic"
	Security  string          `json:"security"`  // "", "tls", "reality"
	Outbound  json.RawMessage `json:"outbound"`  // sing-box outbound object without "tag"
	ShareLink string          `json:"shareLink"` // original link if imported from one, else ""
	Enabled   bool            `json:"enabled"`
	// Rules is the node's ordered rule list (v0.4 "node rules" layer). It
	// applies to every device whose DefaultOutbound is this node and whose
	// InheritNodeRules is true; see EffectiveRules for the merge order.
	// Populated by store.ListNodes / GetNode (never nil from the store: empty
	// slice when none). Written ONLY by store.SetNodeRules; CreateNodes and
	// UpdateNode ignore it (UpdateNode keeps the stored rules). Outbounds may
	// reference any existing node, including this node itself.
	Rules []Rule `json:"rules"`
	// Last latency test result; nil = never tested. -1 = timed out / failed.
	LatencyMs *int       `json:"latencyMs"`
	LatencyAt *time.Time `json:"latencyAt"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// SummarizeOutbound fills Protocol/Server/Port/Transport/Security from
// n.Outbound. Unknown or missing fields are left empty / zero.
func (n *Node) SummarizeOutbound() error {
	var o struct {
		Type       string `json:"type"`
		Server     string `json:"server"`
		ServerPort int    `json:"server_port"`
		TLS        *struct {
			Enabled bool `json:"enabled"`
			Reality *struct {
				Enabled bool `json:"enabled"`
			} `json:"reality"`
		} `json:"tls"`
		Transport *struct {
			Type string `json:"type"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(n.Outbound, &o); err != nil {
		return fmt.Errorf("outbound is not a JSON object: %w", err)
	}
	if o.Type == "" {
		return fmt.Errorf("outbound has no \"type\"")
	}
	n.Protocol, n.Server, n.Port = o.Type, o.Server, o.ServerPort
	n.Transport, n.Security = "", ""
	if o.Transport != nil {
		n.Transport = o.Transport.Type
	}
	if o.TLS != nil && o.TLS.Enabled {
		n.Security = "tls"
		if o.TLS.Reality != nil && o.TLS.Reality.Enabled {
			n.Security = "reality"
		}
	}
	// hysteria2 / tuic always use TLS (QUIC)
	if n.Security == "" && (o.Type == "hysteria2" || o.Type == "tuic" || o.Type == "hysteria") {
		n.Security = "tls"
	}
	return nil
}

// ---------------------------------------------------------------------------
// Devices and rules
// ---------------------------------------------------------------------------

// AccessMethod is how a device connects. M1 supports only the proxy methods;
// all of them are served by ONE sing-box "mixed" inbound (SOCKS5 + HTTP on the
// same port) and the device is identified by its username (auth_user).
type AccessMethod string

const (
	AccessSOCKS5 AccessMethod = "socks5"
	AccessHTTP   AccessMethod = "http"
	// M3: AccessGateway = "gateway", AccessWireGuard = "wireguard"
)

// Device is one client (VM, laptop, container…).
type Device struct {
	ID              int64        `json:"id"`
	Name            string       `json:"name"` // display name, any text, unique
	Note            string       `json:"note"`
	Access          AccessMethod `json:"access"`          // informational in M1; both work on the mixed port
	Username        string       `json:"username"`        // proxy username, ^[a-z0-9][a-z0-9_-]{1,31}$, unique; also used as auth_user
	Password        string       `json:"password"`        // proxy password (plain text: sing-box needs it)
	DefaultOutbound OutboundRef  `json:"defaultOutbound"` // fallback when no rule matches
	Enabled         bool         `json:"enabled"`         // disabled = its user is removed from the inbound
	Rules           []Rule       `json:"rules"`           // ordered; first match wins. Populated by store.GetDevice / ListDevices
	// InheritNodeRules: when true and DefaultOutbound is "node:<id>", that
	// node's Rules are appended after this device's own Rules.
	// InheritGlobalRules: when true, the global rule list is appended after
	// the device and node layers. Both default to true (new devices, and
	// existing devices via migration 3). See EffectiveRules.
	InheritNodeRules   bool `json:"inheritNodeRules"`
	InheritGlobalRules bool `json:"inheritGlobalRules"`
	// LastCheck is the most recent "检测连接" result (nil = never checked).
	// Written only by store.SetDeviceCheck; UpdateDevice/CreateDevice ignore it.
	LastCheck *DeviceCheck `json:"lastCheck"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
}

// DeviceCheck is the persisted result of POST /api/devices/{id}/check.
type DeviceCheck struct {
	OK        bool        `json:"ok"`
	ExitIP    string      `json:"exitIp"`
	Location  string      `json:"location"`
	Colo      string      `json:"colo"`
	LatencyMs int         `json:"latencyMs"`
	Outbound  OutboundRef `json:"outbound"`
	Error     string      `json:"error"`
	// Layer that decided Outbound (RuleLayer values); "" for checks stored
	// before v0.4.
	Layer     RuleLayer `json:"layer,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Rule is one line in a rule list: a device's Rules, a node's Rules or the
// global rules (same shape and validation in every layer).
//
// Matching semantics (identical to a sing-box "default" route rule):
//   - destination matchers (Domain, DomainSuffix, DomainKeyword, DomainRegex,
//     Geosite, GeoIP, IPCIDR) are OR-ed together;
//   - Port / PortRange are OR-ed together, and AND-ed with the above;
//   - Network is AND-ed with everything;
//   - empty categories are ignored; a rule with no matchers at all is invalid.
type Rule struct {
	ID       int64       `json:"id"`
	Enabled  bool        `json:"enabled"`
	Match    RuleMatch   `json:"match"`
	Outbound OutboundRef `json:"outbound"`
	Note     string      `json:"note"`
}

type RuleMatch struct {
	Domain        []string `json:"domain,omitempty"`        // exact host
	DomainSuffix  []string `json:"domainSuffix,omitempty"`  // "openai.com" matches openai.com and *.openai.com
	DomainKeyword []string `json:"domainKeyword,omitempty"` // substring
	DomainRegex   []string `json:"domainRegex,omitempty"`   // Go RE2 syntax
	Geosite       []string `json:"geosite,omitempty"`       // names from SagerNet/sing-geosite, e.g. "netflix", "cn", "category-ads-all"
	GeoIP         []string `json:"geoip,omitempty"`         // names from SagerNet/sing-geoip, e.g. "cn", "private"
	IPCIDR        []string `json:"ipCidr,omitempty"`        // "10.0.0.0/8", "1.1.1.1/32", IPv6 ok
	Port          []int    `json:"port,omitempty"`          // 1..65535
	PortRange     []string `json:"portRange,omitempty"`     // "1000:2000", ":3000", "4000:"
	Network       string   `json:"network,omitempty"`       // "", "tcp", "udp"
}

// ---------------------------------------------------------------------------
// Layered rules (v0.4)
// ---------------------------------------------------------------------------

// RuleLayer names where an effective rule (or an explain decision) came from.
type RuleLayer string

const (
	LayerDevice  RuleLayer = "device"  // the device's own Rules
	LayerNode    RuleLayer = "node"    // Rules of the node the device defaults to
	LayerGlobal  RuleLayer = "global"  // the global rule list
	LayerDefault RuleLayer = "default" // no rule matched: DefaultOutbound
	// LayerBuiltin is used only by explain / check results: the decision was
	// made before any rule (device disabled, or loopback self-reject).
	LayerBuiltin RuleLayer = "builtin"
)

// RuleSource identifies the owner of a node-layer rule.
type RuleSource struct {
	NodeID   int64  `json:"nodeId,omitempty"`
	NodeName string `json:"nodeName,omitempty"`
}

// EffectiveRule is one entry of a device's merged rule list.
type EffectiveRule struct {
	Layer  RuleLayer  `json:"layer"`  // device | node | global
	Index  int        `json:"index"`  // 0-based index within that layer's own list
	Rule   Rule       `json:"rule"`   // as stored (disabled rules included)
	Source RuleSource `json:"source"` // node layer only; zero otherwise
}

// GlobalRules is the single global rule list (store.GetGlobalRules /
// SetGlobalRules, GET/PUT /api/rules/global). It is NOT part of Settings.
type GlobalRules struct {
	Rules []Rule `json:"rules"`
}

// EffectiveRules returns the merged, ordered rule list that routes device d.
// MERGE ORDER (first enabled match wins across the whole list):
//
//  1. d.Rules                                   (layer "device")
//  2. node.Rules, where d.DefaultOutbound == "node:<node.ID>" and
//     d.InheritNodeRules                         (layer "node")
//  3. global, if d.InheritGlobalRules            (layer "global")
//  4. d.DefaultOutbound                          (layer "default"; not an entry)
//
// Disabled rules are included (callers skip them) so indices stay stable.
// The node layer applies even when that node is disabled or missing from
// nodes (missing → no node layer). d.Enabled is not consulted.
func EffectiveRules(d Device, nodes []Node, global []Rule) []EffectiveRule {
	out := make([]EffectiveRule, 0, len(d.Rules)+len(global))
	for i, r := range d.Rules {
		out = append(out, EffectiveRule{Layer: LayerDevice, Index: i, Rule: r})
	}
	if id, ok := d.DefaultOutbound.NodeID(); ok && d.InheritNodeRules {
		for _, n := range nodes {
			if n.ID != id {
				continue
			}
			for i, r := range n.Rules {
				out = append(out, EffectiveRule{Layer: LayerNode, Index: i, Rule: r,
					Source: RuleSource{NodeID: n.ID, NodeName: n.Name}})
			}
			break
		}
	}
	if d.InheritGlobalRules {
		for i, r := range global {
			out = append(out, EffectiveRule{Layer: LayerGlobal, Index: i, Rule: r})
		}
	}
	return out
}

// IsEmpty reports whether no matcher is set.
func (m RuleMatch) IsEmpty() bool {
	return len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+
		len(m.Geosite)+len(m.GeoIP)+len(m.IPCIDR)+len(m.Port)+len(m.PortRange) == 0 && m.Network == ""
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

// Settings are global, single-row.
type Settings struct {
	// Proxy inbound shared by all devices (sing-box "mixed": SOCKS5 + HTTP).
	ProxyListen string `json:"proxyListen"` // e.g. "0.0.0.0"
	ProxyPort   int    `json:"proxyPort"`   // e.g. 1080
	// Host the devices should dial; only used to render copyable connection
	// strings in the UI, e.g. "192.168.10.2" or "proxy.example.com".
	PublicHost string `json:"publicHost"`

	// DNS used by sing-box itself (to resolve node server names and, for
	// "direct", destinations). Plain IPs or URLs:
	//   "223.5.5.5"  "udp://1.1.1.1"  "tls://1.1.1.1"  "https://1.1.1.1/dns-query"
	DNSDirect string `json:"dnsDirect"` // default "223.5.5.5"

	// Where rule-set (.srs) files for geosite/geoip are downloaded from and
	// which outbound downloads them. "{name}" is replaced by the set name.
	GeositeURL    string      `json:"geositeUrl"`    // default https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-{name}.srs
	GeoIPURL      string      `json:"geoipUrl"`      // default https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-{name}.srs
	RuleSetDetour OutboundRef `json:"ruleSetDetour"` // default "direct"

	// URL used for latency tests.
	LatencyTestURL string `json:"latencyTestUrl"` // default https://www.gstatic.com/generate_204

	// URL fetched through a device's own credentials by "检测连接" to learn
	// the exit IP. Must return Cloudflare-trace style "key=value" lines
	// (ip=, loc=, colo=) or a plain IP as the whole body.
	ExitCheckURL string `json:"exitCheckUrl"` // default https://www.cloudflare.com/cdn-cgi/trace

	// User-Agent sent when fetching a subscription URL. Many providers pick
	// the response format from it; "clash.meta" yields Clash YAML.
	SubscriptionUA string `json:"subscriptionUa"` // default "clash.meta"

	LogLevel string `json:"logLevel"` // sing-box log level, default "warn"
}

// DefaultSettings returns the values used on first start.
func DefaultSettings() Settings {
	return Settings{
		ProxyListen:    "0.0.0.0",
		ProxyPort:      1080,
		PublicHost:     "",
		DNSDirect:      "223.5.5.5",
		GeositeURL:     "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-{name}.srs",
		GeoIPURL:       "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-{name}.srs",
		RuleSetDetour:  OutboundDirect,
		LatencyTestURL: "https://www.gstatic.com/generate_204",
		ExitCheckURL:   "https://www.cloudflare.com/cdn-cgi/trace",
		SubscriptionUA: "clash.meta",
		LogLevel:       "warn",
	}
}

// ---------------------------------------------------------------------------
// Config versions
// ---------------------------------------------------------------------------

// ConfigVersion is one generated sing-box config and what happened to it.
type ConfigVersion struct {
	ID        int64     `json:"id"`
	Reason    string    `json:"reason"`           // human text, e.g. "修改设备 dev-01 的规则"
	Status    string    `json:"status"`           // "applied" | "check_failed" | "start_failed" | "skipped" (sing-box missing)
	Error     string    `json:"error"`            // sing-box check / start error output, "" if ok
	Config    string    `json:"config,omitempty"` // full JSON; omitted in list responses
	CreatedAt time.Time `json:"createdAt"`
}
