// Package model holds the domain types shared by every other package.
// This file is the contract between packages: do not change field names or
// JSON tags without updating docs/API.md and every package that uses them.
package model

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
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
//	"block"       reject the connection (TCP RST / ICMP unreachable)
//	"drop"        (v0.9) reject silently: packets are dropped, the client waits for its timeout
//	"node:<id>"   a Node by its database id, e.g. "node:12"
//	"relay:<id>"  a Relay (v0.7 中转机) used directly as an exit, e.g. "relay:3"
//
// "group:<id>" is reserved for M2 (node groups) and must be rejected by
// Validate until groups exist.
type OutboundRef string

const (
	OutboundDirect OutboundRef = "direct"
	OutboundBlock  OutboundRef = "block"
	// OutboundDrop (v0.9) is a reject with method "drop". Valid wherever
	// "block" is (rule outbound, DefaultOutbound, Gateway.UnknownOutbound),
	// never as a rule-set download detour.
	OutboundDrop OutboundRef = "drop"
)

// IsReject reports whether r rejects the connection ("block" or "drop").
func (r OutboundRef) IsReject() bool { return r == OutboundBlock || r == OutboundDrop }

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

const relayPrefix = "relay:"

// RelayRef builds a reference to a relay used as an exit (v0.7).
func RelayRef(id int64) OutboundRef { return OutboundRef(relayPrefix + strconv.FormatInt(id, 10)) }

// RelayID returns the relay id and true when the ref points at a relay
// (same parsing rules as NodeID).
func (r OutboundRef) RelayID() (int64, bool) {
	s, ok := strings.CutPrefix(string(r), relayPrefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// Validate checks the syntax only (not whether the node / relay exists).
func (r OutboundRef) Validate() error {
	switch r {
	case OutboundDirect, OutboundBlock, OutboundDrop:
		return nil
	}
	if _, ok := r.NodeID(); ok {
		return nil
	}
	if _, ok := r.RelayID(); ok {
		return nil
	}
	return fmt.Errorf("invalid outbound %q: want direct, block, drop, node:<id> or relay:<id>", string(r))
}

// MaxBackups (v0.16) is the most 备用节点 a device default or a rule may have.
const MaxBackups = 8

// IsExit reports whether r is node:<id> or relay:<id> (the only kinds a
// failover group may contain).
func (r OutboundRef) IsExit() bool {
	if _, ok := r.NodeID(); ok {
		return true
	}
	_, ok := r.RelayID()
	return ok
}

// canonExit returns the canonical form of a node:/relay: ref ("node:007" →
// "node:7"); other refs are returned unchanged.
func canonExit(r OutboundRef) OutboundRef {
	if id, ok := r.NodeID(); ok {
		return NodeRef(id)
	}
	if id, ok := r.RelayID(); ok {
		return RelayRef(id)
	}
	return r
}

// Members returns [primary, backups...] as a new slice.
func Members(primary OutboundRef, backups []OutboundRef) []OutboundRef {
	out := make([]OutboundRef, 0, 1+len(backups))
	out = append(out, primary)
	return append(out, backups...)
}

// BackupProblem (v0.16) checks the structure of a 备用节点 list (not
// whether the nodes / relays exist). It returns a Chinese message without a
// location prefix, or "" when the list is fine. An empty list is always fine.
func BackupProblem(primary OutboundRef, backups []OutboundRef) string {
	if len(backups) == 0 {
		return ""
	}
	if !primary.IsExit() {
		return "只有走节点（或中转机）时才能设置备用节点，直连 / 拦截不能设置"
	}
	if len(backups) > MaxBackups {
		return fmt.Sprintf("备用节点最多 %d 个", MaxBackups)
	}
	p := canonExit(primary)
	for i, b := range backups {
		if !b.IsExit() {
			return fmt.Sprintf("备用节点 %d（%q）无效：只能选节点或中转机，不能是直连 / 拦截", i+1, string(b))
		}
		cb := canonExit(b)
		if cb == p {
			return fmt.Sprintf("备用节点 %d 和主节点相同", i+1)
		}
		for j := 0; j < i; j++ {
			if canonExit(backups[j]) == cb {
				return fmt.Sprintf("备用节点 %d 与备用节点 %d 重复", i+1, j+1)
			}
		}
	}
	return ""
}

// SanitizeBackups (v0.16) silently repairs a 备用节点 list: it returns nil
// when primary is not node:/relay:, and otherwise drops entries that are not
// node:/relay:, equal the primary or repeat an earlier entry, canonicalizes
// them and caps the list at MaxBackups. Used when a client changes only the
// primary and the stored list must stay consistent.
func SanitizeBackups(primary OutboundRef, backups []OutboundRef) []OutboundRef {
	if !primary.IsExit() {
		return nil
	}
	p := canonExit(primary)
	var out []OutboundRef
	seen := map[OutboundRef]bool{p: true}
	for _, b := range backups {
		if !b.IsExit() {
			continue
		}
		cb := canonExit(b)
		if seen[cb] {
			continue
		}
		seen[cb] = true
		out = append(out, cb)
		if len(out) == MaxBackups {
			break
		}
	}
	return out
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
	// RelayID (v0.7): when set, the node is dialled THROUGH that relay
	// (compiled with "detour":"relay-<id>"; the node's server name is then
	// resolved at the relay). nil = direct. Written by CreateNodes and
	// UpdateNode (callers that do not intend to change it pass the stored
	// value) and by SetNodesRelay. Relay status/enabled never change how a
	// chained node compiles: if the relay is down its connections fail, they
	// never silently go direct.
	RelayID *int64 `json:"relayId"`
	// ServerID / ServerInbound (v0.9 我的服务器): set on nodes generated by a
	// self-hosted server (relays row ServerID, InboundSpec.Key). Such nodes
	// are managed by the server: only name, enabled and rules may be edited.
	// ServerName is the server's name (read-only, filled by the store).
	ServerID      *int64 `json:"serverId"`
	ServerInbound string `json:"serverInbound"`
	ServerName    string `json:"serverName,omitempty"`
	// DirectTwin (v0.30, 保留直连节点 on the gateway): a generated node that
	// is the direct twin of the generated node with the same ServerID /
	// ServerInbound (its "source"): the same outbound — the exit's own
	// address and public port — but never through the server's relay
	// (RelayID nil). It exists while the server has a ViaRelayID and
	// KeepDirect; the store keeps it in sync (outbound, credentials and
	// name follow the source, see DirectTwinName); enabled and rules are
	// its own. Automatic choices (a whole server, url-test groups) leave it
	// out unless it is picked by hand.
	DirectTwin bool `json:"directTwin"`
	// ViaTwin (额外中转): a generated node that is its source node (the
	// one with the same ServerID / ServerInbound, DirectTwin and ViaTwin
	// false) by way of one of the server's extra relays, RelayID (one row
	// per relay in Relay.ViaExtraIDs, nodes.via_twin = that relay's id). The
	// store derives it like a direct twin (outbound and credentials follow
	// the source, name ViaTwinName); enabled and rules are its own. It is
	// never chosen automatically (a whole server, url-test groups), only by
	// hand.
	ViaTwin bool `json:"viaTwin"`
	// Wrapper (v0.9) is an optional second outbound (without tag/detour) the
	// node is dialled through, e.g. the shadowtls client of a ShadowTLS v3
	// node. The compiler emits it as "node-<id>-stls". Server-side only.
	Wrapper json.RawMessage `json:"-"`
	// ExtSubID / ExtSubName / ExtRemoved (v0.10 外部订阅): the node belongs to an
	// external subscription and is refreshed from it (only name, enabled and
	// rules may be edited). ExtRemoved = it vanished from the subscription but
	// is still referenced, so it was disabled instead of deleted. ExtKey is
	// its identity within the subscription (server-side).
	ExtSubID   *int64 `json:"extSubId"`
	ExtSubName string `json:"extSubName,omitempty"`
	ExtRemoved bool   `json:"extRemoved"`
	ExtKey     string `json:"-"`
	// ExtRules (server-side, filled by store.ListNodes): the external
	// subscription's rules resolved for this node (targets: direct / block /
	// drop / this node), when the subscription applies to local devices.
	ExtRules []Rule `json:"-"`
	// Last latency test result; nil = never tested. -1 = timed out / failed.
	LatencyMs *int       `json:"latencyMs"`
	LatencyAt *time.Time `json:"latencyAt"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// IsTwin reports whether n is derived from another generated node (a
// direct twin or a relay variant): never the source of its inbound, never
// chosen automatically.
func (n Node) IsTwin() bool { return n.DirectTwin || n.ViaTwin }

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

// AccessMethod is how a device connects.
//
//   - "socks5" / "http": proxy access. Both are served by ONE sing-box
//     "mixed" inbound (SOCKS5 + HTTP on the same port); the device is
//     identified by its username (auth_user). Such a device MAY also carry
//     gateway identifiers (SourceIPs / SourceMACs) and is then routed in
//     both paths.
//   - "gateway" (v0.5 旁路由): gateway-only. The device is NOT a user of the
//     mixed inbound (its username/password exist but are unused); it is
//     identified only by SourceIPs / SourceMACs on captured (tun) traffic and
//     needs at least one identifier.
type AccessMethod string

const (
	AccessSOCKS5  AccessMethod = "socks5"
	AccessHTTP    AccessMethod = "http"
	AccessGateway AccessMethod = "gateway"
	// later: AccessWireGuard = "wireguard"
)

// AccessPath is the way one connection reached sing-box (activity, check).
type AccessPath string

const (
	PathProxy   AccessPath = "proxy"   // mixed inbound "in-proxy", attributed by auth_user
	PathGateway AccessPath = "gateway" // tun inbound "in-tun", attributed by source IP / MAC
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
	// BackupOutbounds (v0.16): ordered 备用节点 for DefaultOutbound (node:/
	// relay: only, and only when DefaultOutbound is node:/relay:). The
	// failover controller uses the first healthy member of
	// [DefaultOutbound, BackupOutbounds...]. Never nil from the store ([]).
	BackupOutbounds []OutboundRef `json:"backupOutbounds"`
	Enabled         bool          `json:"enabled"` // disabled = its user is removed from the inbound
	Rules           []Rule        `json:"rules"`   // ordered; first match wins. Populated by store.GetDevice / ListDevices
	// InheritNodeRules: when true and DefaultOutbound is "node:<id>", that
	// node's Rules are appended after this device's own Rules.
	// InheritGlobalRules: when true, the global rule list is appended after
	// the device and node layers. Both default to true (new devices, and
	// existing devices via migration 3). See EffectiveRules.
	InheritNodeRules   bool `json:"inheritNodeRules"`
	InheritGlobalRules bool `json:"inheritGlobalRules"`
	// ExcludedGlobalRules (v0.11): ids of global rules (前置 or 后置) this
	// device skips although it inherits the global rules. Never nil from
	// the store; ids of deleted rules are harmless.
	ExcludedGlobalRules []int64 `json:"excludedGlobalRules"`
	// RuleProfileID (v0.20): the 规则方案 whose rules follow the device's
	// own (nil = none); see profile_device.go for how its targets resolve.
	RuleProfileID *int64 `json:"ruleProfileId"`
	// Profile is that profile. Filled by store.GetDevice / ListDevices;
	// whoever changes RuleProfileID in memory must replace it too.
	Profile *RuleProfile `json:"-"`
	// SourceIPs / SourceMACs (v0.5 旁路由) identify the device on traffic
	// captured by the gateway (tun) inbound. Stored canonical (see
	// NormalizeSourceIP / NormalizeMAC); never nil from the store ([] when
	// none). Unique across ALL devices (enabled or not): a MAC may belong to
	// one device only, and no two devices' IP/CIDR entries may overlap
	// (store: exact duplicates → ErrConflict; API: overlaps → 409).
	// Written by CreateDevice / UpdateDevice (replace the whole lists).
	SourceIPs  []string `json:"sourceIps"`  // "192.168.1.23", "192.168.1.0/28", "fd00::23"; max 32
	SourceMACs []string `json:"sourceMacs"` // "aa:bb:cc:dd:ee:ff"; max 16
	// LastCheck is the most recent "检测连接" result (nil = never checked).
	// Written only by store.SetDeviceCheck; UpdateDevice/CreateDevice ignore it.
	LastCheck *DeviceCheck `json:"lastCheck"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
}

// ProxyAccess reports whether the device is a user of the mixed proxy
// inbound (Access is socks5/http, or empty for legacy rows).
func (d Device) ProxyAccess() bool { return d.Access != AccessGateway }

// GatewayIdentified reports whether the device has gateway identifiers.
func (d Device) GatewayIdentified() bool { return len(d.SourceIPs)+len(d.SourceMACs) > 0 }

// MatchesSourceIP reports whether ip is one of d.SourceIPs (exact or inside
// a CIDR entry). Invalid entries are ignored.
func (d Device) MatchesSourceIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, s := range d.SourceIPs {
		if p, err := SourcePrefix(s); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

// MatchesSourceMAC reports whether mac (any accepted spelling) is one of
// d.SourceMACs.
func (d Device) MatchesSourceMAC(mac string) bool {
	m, err := NormalizeMAC(mac)
	if err != nil {
		return false
	}
	for _, x := range d.SourceMACs {
		if x == m {
			return true
		}
	}
	return false
}

// NormalizeSourceIP validates one SourceIPs entry and returns its canonical
// form: a plain address ("192.168.1.23", "fd00::23"; IPv4-mapped IPv6 is
// unmapped, zones rejected) or a masked prefix ("192.168.1.0/24"; a prefix of
// full length is returned as the plain address). Rejected: unparsable,
// unspecified (0.0.0.0, ::), loopback, multicast, IPv4 prefixes shorter
// than /8 and IPv6 prefixes shorter than /32.
func NormalizeSourceIP(s string) (string, error) {
	s = strings.TrimSpace(s)
	var p netip.Prefix
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return "", fmt.Errorf("IP/网段 %q 无效", s)
		}
		a := p.Addr()
		if a.Is4In6() {
			bits := p.Bits() - 96
			if bits < 0 {
				return "", fmt.Errorf("IP/网段 %q 无效", s)
			}
			p = netip.PrefixFrom(a.Unmap(), bits)
		}
		p = p.Masked()
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return "", fmt.Errorf("IP %q 无效", s)
		}
		if a.Zone() != "" {
			return "", fmt.Errorf("IP %q 不能带接口后缀", s)
		}
		a = a.Unmap()
		p = netip.PrefixFrom(a, a.BitLen())
	}
	a := p.Addr()
	switch {
	case a.IsUnspecified(), a.IsLoopback(), a.IsMulticast():
		return "", fmt.Errorf("IP/网段 %q 不能用于识别设备", s)
	case a.Is4() && p.Bits() < 8, a.Is6() && p.Bits() < 32:
		return "", fmt.Errorf("网段 %q 范围太大", s)
	}
	if p.IsSingleIP() {
		return a.String(), nil
	}
	return p.String(), nil
}

// SourcePrefix parses a (canonical or not) SourceIPs entry into a prefix;
// a plain address becomes /32 or /128. Used by the compiler to emit
// source_ip_cidr and by attribution.
func SourcePrefix(s string) (netip.Prefix, error) {
	c, err := NormalizeSourceIP(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if strings.Contains(c, "/") {
		return netip.ParsePrefix(c)
	}
	a := netip.MustParseAddr(c)
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// NormalizeMAC validates a MAC address ("AA:BB:CC:DD:EE:FF",
// "aa-bb-cc-dd-ee-ff" or "aabb.ccdd.eeff") and returns lowercase colon form.
// Only 6-byte (EUI-48) unicast addresses are accepted: all-zero, broadcast
// and multicast (low bit of the first octet set) are rejected.
func NormalizeMAC(s string) (string, error) {
	s = strings.TrimSpace(s)
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return "", fmt.Errorf("MAC 地址 %q 无效", s)
	}
	if hw[0]&1 == 1 {
		return "", fmt.Errorf("MAC 地址 %q 是组播/广播地址", s)
	}
	zero := true
	for _, b := range hw {
		if b != 0 {
			zero = false
		}
	}
	if zero {
		return "", fmt.Errorf("MAC 地址 %q 无效", s)
	}
	return strings.ToLower(hw.String()), nil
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
	Layer RuleLayer `json:"layer,omitempty"`
	// Mode (v0.5): "proxy" = real probe through the device's credentials;
	// "gateway" = recent-traffic check of a gateway-only device (no probe,
	// ExitIP/Location/Colo/LatencyMs empty). "" for checks stored before v0.5
	// (= proxy).
	Mode      AccessPath `json:"mode,omitempty"`
	CheckedAt time.Time  `json:"checkedAt"`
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
	// Backups (v0.16): ordered 备用节点 for Outbound (same constraints as
	// Device.BackupOutbounds); omitted when empty so existing rule JSON,
	// snapshots and hashes are unchanged.
	Backups []OutboundRef `json:"backups,omitempty"`
	// Fastest (v0.20, effective 规则方案 rules only, never stored): use the
	// member of [Outbound, Backups...] with the lowest latency instead of
	// the first healthy one.
	Fastest bool   `json:"fastest,omitempty"`
	Note    string `json:"note"`
	// Stage (v0.11, global rules only): StagePre = 前置, checked before
	// every device / profile rule; "" = 后置 (after them, the default).
	Stage string `json:"stage,omitempty"`
	// Replaces (v0.22, PUT /api/rules/global only, never stored): id of the
	// global rule this one takes over from. Devices and profiles that skip
	// that rule skip this one too.
	Replaces int64 `json:"replaces,omitempty"`
}

// Global rule stages (Rule.Stage).
const (
	StagePre  = "pre"
	StagePost = "" // the default: after device / node rules
)

// SplitGlobal splits the stored global list into its 前置 and 后置 lists
// (each in stored order).
func SplitGlobal(global []Rule) (pre, post []Rule) {
	for _, r := range global {
		if r.Stage == StagePre {
			pre = append(pre, r)
		} else {
			post = append(post, r)
		}
	}
	return pre, post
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
	Network       string   `json:"network,omitempty"`       // "", "tcp", "udp", "icmp" (v0.9; icmp only matches 旁路由 traffic)

	// v0.9 conditions (docs/API.md "Rules v0.9"). All additive: rules
	// stored before v0.9 decode and compile exactly as before.
	IPIsPrivate       bool     `json:"ipIsPrivate,omitempty"`       // destination is a private / LAN address
	RuleSet           []string `json:"ruleSet,omitempty"`           // names of Settings.RuleSets (compiled tag "user-<name>")
	SourceIPCIDR      []string `json:"sourceIpCidr,omitempty"`      // connection source address / prefix
	SourceIPIsPrivate bool     `json:"sourceIpIsPrivate,omitempty"` // source is a private / LAN address
	SourcePort        []int    `json:"sourcePort,omitempty"`        // 1..65535
	SourcePortRange   []string `json:"sourcePortRange,omitempty"`   // same syntax as PortRange
	IPVersion         int      `json:"ipVersion,omitempty"`         // 0 (any) | 4 | 6
	Protocol          []string `json:"protocol,omitempty"`          // sniffed: tls http quic dns stun bittorrent dtls ssh rdp ntp
	Client            []string `json:"client,omitempty"`            // sniffed QUIC client: chromium safari firefox quic-go
	Invert            bool     `json:"invert,omitempty"`            // match when the conditions do NOT hold
	// Logical: when set, ONLY Invert may also be set; the children are
	// combined with Mode "and" / "or" (1..16 children, nesting depth <= 3
	// counting this one, <= 64 leaf conditions in total).
	Logical *LogicalMatch `json:"logical,omitempty"`
}

// LogicalMatch combines child matches (sing-box "logical" rule).
type LogicalMatch struct {
	Mode  string      `json:"mode"` // "and" | "or"
	Rules []RuleMatch `json:"rules"`
}

// Logical modes.
const (
	LogicalAnd = "and"
	LogicalOr  = "or"
)

// ---------------------------------------------------------------------------
// Layered rules (v0.4)
// ---------------------------------------------------------------------------

// RuleLayer names where an effective rule (or an explain decision) came from.
type RuleLayer string

const (
	LayerDevice RuleLayer = "device" // the device's own Rules
	// LayerProfile (v0.20): the device's 规则方案, after its own rules.
	LayerProfile RuleLayer = "profile"
	LayerNode    RuleLayer = "node"   // Rules of the node the device defaults to
	LayerGlobal  RuleLayer = "global" // the global rule list (后置: Stage "")
	// LayerGlobalPre (v0.11): 前置 global rules (Stage "pre"), checked
	// before the device's own rules.
	LayerGlobalPre RuleLayer = "pre"
	LayerExternal  RuleLayer = "external" // v0.10: rules of the external subscription the default node belongs to
	LayerDefault   RuleLayer = "default"  // no rule matched: DefaultOutbound
	// LayerBuiltin is used only by explain / check results: the decision was
	// made before any rule (device disabled, or loopback self-reject).
	LayerBuiltin RuleLayer = "builtin"
)

// RuleSource identifies the owner of a node-layer rule.
type RuleSource struct {
	NodeID   int64  `json:"nodeId,omitempty"`
	NodeName string `json:"nodeName,omitempty"`
	// ExtSubID / ExtSubName (external layer)
	ExtSubID   int64  `json:"extSubId,omitempty"`
	ExtSubName string `json:"extSubName,omitempty"`
	// ProfileID / ProfileName (profile layer, v0.20)
	ProfileID   int64  `json:"profileId,omitempty"`
	ProfileName string `json:"profileName,omitempty"`
	// ProfilePrivate (v0.32): the profile is this device's private copy
	// (设备专用).
	ProfilePrivate bool `json:"profilePrivate,omitempty"`
}

// EffectiveRule is one entry of a device's merged rule list.
type EffectiveRule struct {
	Layer  RuleLayer  `json:"layer"`  // pre | device | profile | node | global | external
	Index  int        `json:"index"`  // 0-based index within that layer's own list (pre / global: within that stage)
	Rule   Rule       `json:"rule"`   // as stored (disabled rules included); Enabled is false when Excluded
	Source RuleSource `json:"source"` // node layer only; zero otherwise
	// Excluded (v0.11): a global rule this device opted out of
	// (Device.ExcludedGlobalRules). Rule.Enabled is cleared too, so every
	// consumer that skips disabled rules skips it.
	Excluded bool `json:"excluded,omitempty"`
	// Target (v0.20, profile layer): the profile's own target ("group:2",
	// "proxy" …) Rule.Outbound / Backups were resolved from. Unresolved: it
	// has no node at all, so the traffic is blocked.
	Target     string `json:"target,omitempty"`
	Unresolved bool   `json:"unresolved,omitempty"`
}

// GlobalRules is the single global rule list (store.GetGlobalRules /
// SetGlobalRules, GET/PUT /api/rules/global). It is NOT part of Settings.
type GlobalRules struct {
	Rules []Rule `json:"rules"`
}

// EffectiveRules returns the merged, ordered rule list that routes device d.
// MERGE ORDER (first enabled match wins across the whole list):
//
//  0. 前置 global rules (Stage "pre"), if d.InheritGlobalRules (layer "pre", v0.11)
//  1. d.Rules                                   (layer "device")
//     then the rules of d.Profile, the device's 规则方案 (layer "profile", v0.20)
//  2. node.Rules, where d.DefaultOutbound == "node:<node.ID>" and
//     d.InheritNodeRules                         (layer "node")
//  3. 后置 global rules, if d.InheritGlobalRules (layer "global")
//  4. node.ExtRules of the default node (v0.10: the rules of the external
//     subscription it belongs to; ALWAYS after our layers)   (layer "external")
//  5. d.DefaultOutbound                          (layer "default"; not an entry)
//
// Disabled rules are included (callers skip them) so indices stay stable;
// global rules listed in d.ExcludedGlobalRules are included with Excluded
// set and Rule.Enabled cleared.
// The node layer applies even when that node is disabled or missing from
// nodes (missing → no node layer). d.Enabled is not consulted.
func EffectiveRules(d Device, nodes []Node, global []Rule) []EffectiveRule {
	out := make([]EffectiveRule, 0, len(d.Rules)+len(global))
	pre, post := SplitGlobal(global)
	excluded := map[int64]bool{}
	for _, id := range d.ExcludedGlobalRules {
		excluded[id] = true
	}
	addGlobal := func(layer RuleLayer, list []Rule) {
		for i, r := range list {
			er := EffectiveRule{Layer: layer, Index: i, Rule: r}
			if r.ID != 0 && excluded[r.ID] {
				er.Excluded, er.Rule.Enabled = true, false
			}
			out = append(out, er)
		}
	}
	if d.InheritGlobalRules {
		addGlobal(LayerGlobalPre, pre)
	}
	for i, r := range d.Rules {
		out = append(out, EffectiveRule{Layer: LayerDevice, Index: i, Rule: r})
	}
	out = append(out, profileRules(d, nodes)...)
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
		addGlobal(LayerGlobal, post)
	}
	if id, ok := d.DefaultOutbound.NodeID(); ok {
		for _, n := range nodes {
			if n.ID != id || len(n.ExtRules) == 0 || n.ExtSubID == nil {
				continue
			}
			for i, r := range n.ExtRules {
				out = append(out, EffectiveRule{Layer: LayerExternal, Index: i, Rule: r,
					Source: RuleSource{NodeID: n.ID, NodeName: n.Name, ExtSubID: *n.ExtSubID, ExtSubName: n.ExtSubName}})
			}
			break
		}
	}
	return out
}

// IsEmpty reports whether no matcher is set. A non-nil Logical counts as a
// matcher; Invert alone does not.
func (m RuleMatch) IsEmpty() bool {
	return len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+
		len(m.Geosite)+len(m.GeoIP)+len(m.IPCIDR)+len(m.Port)+len(m.PortRange)+
		len(m.RuleSet)+len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange)+
		len(m.Protocol)+len(m.Client) == 0 &&
		m.Network == "" && !m.IPIsPrivate && !m.SourceIPIsPrivate && m.IPVersion == 0 && m.Logical == nil
}

// UsesSniff reports whether m (at any depth) needs the sniffed protocol /
// client (Protocol or Client set).
func (m RuleMatch) UsesSniff() bool {
	if len(m.Protocol)+len(m.Client) > 0 {
		return true
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			if c.UsesSniff() {
				return true
			}
		}
	}
	return false
}

// NeedsWrap reports whether, when scoped to a device (auth_user / source
// IP), the rule must be wrapped as logical AND(scope, rule) instead of
// merging the scope fields into it: Invert or Logical is set, or a source
// condition would collide with (or be OR-ed against) the scope. Top level
// only.
func (m RuleMatch) NeedsWrap() bool {
	return m.Invert || m.Logical != nil || len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange) > 0 ||
		m.SourceIPIsPrivate
}

// RuleSetNames returns every Settings.RuleSets name m references (at any
// depth, in order, duplicates kept).
func (m RuleMatch) RuleSetNames() []string {
	out := append([]string(nil), m.RuleSet...)
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			out = append(out, c.RuleSetNames()...)
		}
	}
	return out
}

// GeoNames returns every geosite and geoip name m references (any depth).
func (m RuleMatch) GeoNames() (geosite, geoip []string) {
	geosite = append(geosite, m.Geosite...)
	geoip = append(geoip, m.GeoIP...)
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			gs, gi := c.GeoNames()
			geosite = append(geosite, gs...)
			geoip = append(geoip, gi...)
		}
	}
	return geosite, geoip
}

// ---------------------------------------------------------------------------
// User rule sets (v0.9)
// ---------------------------------------------------------------------------

// Rule-set kinds.
const (
	RuleSetRemote = "remote"
	RuleSetInline = "inline"
)

// UserRuleSet is a user-defined sing-box rule-set (Settings.RuleSets),
// referenced from rules by RuleMatch.RuleSet. Compiled tag "user-<name>";
// only referenced sets are emitted.
type UserRuleSet struct {
	Name   string `json:"name"`             // ^[a-z0-9][a-z0-9_-]{0,31}$, unique
	Label  string `json:"label,omitempty"`  // display name, <= 64 runes
	Kind   string `json:"kind"`             // remote | inline
	URL    string `json:"url,omitempty"`    // remote: http(s), <= 2048 chars
	Format string `json:"format,omitempty"` // remote: binary | source; "" = by extension (.json source, else binary)
	// Detour (remote only): outbound used to download it; "" =
	// Settings.RuleSetDetour. block / drop are invalid.
	Detour         OutboundRef `json:"detour,omitempty"`
	UpdateInterval string      `json:"updateInterval,omitempty"` // "" = "1d"; ^[1-9][0-9]{0,3}[mhd]$
	// Rules (inline only, 1..256): headless subset — domain, domainSuffix,
	// domainKeyword, domainRegex, ipCidr, sourceIpCidr, port, portRange,
	// sourcePort, sourcePortRange, network (tcp|udp), invert, logical.
	Rules []RuleMatch `json:"rules,omitempty"`
	Note  string      `json:"note,omitempty"`

	// 我的规则库 (v0.11): sets imported together share a Group (display
	// name, <= 32 runes); Order is the recommended position inside it
	// (1 = first), Suggest the outbound kind (direct | proxy | block) and
	// Origin the source policy name (e.g. the Clash proxy group). All are
	// display hints only: a set does nothing until a rule references it.
	Group   string `json:"group,omitempty"`
	Order   int    `json:"order,omitempty"`
	Suggest string `json:"suggest,omitempty"`
	Origin  string `json:"origin,omitempty"`
}

// AllRuleSets returns the user's rule sets followed by the built-in ones.
func (s Settings) AllRuleSets() []UserRuleSet {
	out := make([]UserRuleSet, 0, len(s.RuleSets)+len(Catalog))
	out = append(out, s.RuleSets...)
	for _, c := range Catalog {
		out = append(out, c.RuleSet())
	}
	return out
}

// RuleSetByName returns the user or built-in rule set with that name.
func (s Settings) RuleSetByName(name string) (UserRuleSet, bool) {
	if c, ok := CatalogByName(name); ok {
		return c.RuleSet(), true
	}
	for _, rs := range s.RuleSets {
		if rs.Name == name {
			return rs, true
		}
	}
	return UserRuleSet{}, false
}

// RuleSetDownloadRefs returns the outbounds used to download rule sets:
// RuleSetDetour and every remote user set's own Detour (empty ones skipped).
func (s Settings) RuleSetDownloadRefs() []OutboundRef {
	out := []OutboundRef{}
	if s.RuleSetDetour != "" {
		out = append(out, s.RuleSetDetour)
	}
	for _, rs := range s.RuleSets {
		if rs.Detour != "" {
			out = append(out, rs.Detour)
		}
	}
	return out
}

// OutboundRefs returns every outbound reference held by Settings:
// RuleSetDownloadRefs plus Gateway.UnknownOutbound (when set).
func (s Settings) OutboundRefs() []OutboundRef {
	out := s.RuleSetDownloadRefs()
	if s.Gateway.UnknownOutbound != "" {
		out = append(out, s.Gateway.UnknownOutbound)
	}
	return out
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
	// RuleSets (v0.9) are the user's own rule sets (remote URL or inline).
	RuleSets []UserRuleSet `json:"ruleSets,omitempty"`

	// URL used for latency tests.
	LatencyTestURL string `json:"latencyTestUrl"` // default https://www.gstatic.com/generate_204

	// URL fetched through a device's own credentials by "检测连接" to learn
	// the exit IP. Must return Cloudflare-trace style "key=value" lines
	// (ip=, loc=, colo=) or a plain IP as the whole body.
	ExitCheckURL string `json:"exitCheckUrl"` // default https://www.cloudflare.com/cdn-cgi/trace

	// User-Agent sent when fetching a subscription URL. Many providers pick
	// the response format from it; "clash.meta" yields Clash YAML.
	SubscriptionUA string `json:"subscriptionUa"` // default "clash.meta"
	// SubscriptionBaseURL (v0.10) is the address clients use for the
	// subscriptions Switchyard serves (the -sub-listen port), e.g.
	// "https://sub.example.com" or "http://192.168.1.10:8881". "" =
	// http://<PublicHost>:<sub port>.
	SubscriptionBaseURL string `json:"subscriptionBaseUrl"`
	// TrustedProxies (v0.10.2) are the reverse proxies (IPs or CIDR
	// prefixes, e.g. "127.0.0.1", "192.168.1.0/24") in front of the
	// subscription port whose X-Forwarded-For names the real client
	// (subscription rate limit, fetch log). Requests from any other address
	// use the TCP peer and ignore the header. The panel port never believes
	// forwarded headers. Empty = trust nobody.
	TrustedProxies []string `json:"trustedProxies,omitempty"`

	LogLevel string `json:"logLevel"` // sing-box log level, default "warn"

	// GithubMirror (v0.7) is an optional prefix prepended to GitHub download
	// URLs (relay sing-box binaries), e.g. "https://ghfast.top/". "" = direct.
	// Must be "" or an https URL ending with "/".
	GithubMirror string `json:"githubMirror"`

	// Gateway is the v0.5 旁路由 (side-router) configuration. It is returned
	// by GET /api/settings but PUT /api/settings IGNORES it (keeps the stored
	// value); it is changed only by PUT /api/gateway/settings.
	Gateway GatewaySettings `json:"gateway"`

	// Upgrade (检查版本 / 一键升级) is returned by GET /api/settings but, like
	// Gateway, PUT /api/settings IGNORES it; it is changed only by
	// PUT /api/system/upgrade/settings.
	Upgrade UpgradeSettings `json:"upgrade"`
}

// UpgradeSettings configures automatic upgrades.
type UpgradeSettings struct {
	// AutoUpgrade: install a newer release by itself between 03:00 and 05:00
	// (server local time). Only works on one-click (systemd) installs that
	// have the panel upgrade helper. Default false.
	AutoUpgrade bool `json:"autoUpgrade"`
}

// ---------------------------------------------------------------------------
// Gateway (旁路由) mode — v0.5
// ---------------------------------------------------------------------------

// Fixed names of the gateway data plane. install.sh / docs refer to the
// interface name (FORWARD accept rules), the activity poller to the tag.
const (
	GatewayInboundTag      = "in-tun"                // sing-box tun inbound tag; Clash API metadata.type "tun/in-tun"
	GatewayTunInterface    = "sy-tun0"               // tun interface_name
	GatewayTunInet6        = "fdfe:dcba:9876::1/126" // always added to the tun address list
	GatewayDefaultTunAddr  = "198.18.0.1/30"         // NOT 172.19.0.1/30: Docker uses 172.17-31
	GatewayDefaultRemoteNS = "tcp://1.1.1.1"
	GatewayTunMTU          = 9000
)

// GatewayUnknownPolicy decides what happens to captured traffic from LAN
// clients that match no device.
type GatewayUnknownPolicy string

const (
	// UnknownAllow: global rules (all of them, enabled ones), then
	// GatewaySettings.UnknownOutbound.
	UnknownAllow GatewayUnknownPolicy = "allow"
	// UnknownBlock: reject everything (DNS is still answered); only devices
	// registered with an IP/MAC can use the side router.
	UnknownBlock GatewayUnknownPolicy = "block"
)

// GatewaySettings — every zero value means "default" (the store fills zero
// fields from DefaultGatewaySettings on read, per field).
type GatewaySettings struct {
	// Enabled is the user's switch. The tun inbound is compiled only when
	// Enabled AND the host preflight passes (GatewayPreflight.OK); otherwise
	// proxy mode keeps working and the reason is reported.
	Enabled bool `json:"enabled"`
	// LANInterface: "" = auto (the interface of the IPv4 default route).
	// Used for preflight and LAN CIDR auto-detection only (not passed to
	// sing-box).
	LANInterface string `json:"lanInterface"`
	// LANCIDRs: client networks the unknown-client layer and discovery apply
	// to. Empty = auto (the IPv4 prefixes of LANInterface, masked, e.g.
	// "192.168.1.0/24"). Canonical masked prefixes, max 32. Captured traffic
	// from sources outside these (e.g. Docker containers on this host) is
	// routed "direct" and never listed in discovery. NEVER fed into
	// route_exclude_address (breaks DNS to the gateway IP).
	LANCIDRs []string `json:"lanCidrs"`
	// UnknownPolicy: "" = "allow".
	UnknownPolicy GatewayUnknownPolicy `json:"unknownPolicy"`
	// UnknownOutbound: where unknown LAN clients go when no global rule
	// matches (policy allow). "" = "direct". node refs must exist and count
	// as a reference for node delete (like RuleSetDetour).
	UnknownOutbound OutboundRef `json:"unknownOutbound"`
	// RemoteDNS: resolver used THROUGH a node for captured clients' queries
	// whose domain is routed to that node (avoids DNS pollution). Syntax like
	// Settings.DNSDirect but TCP-based only: "1.1.1.1" (= tcp), "tcp://…",
	// "tls://…", "https://…/dns-query". udp:// is rejected. "" = default.
	RemoteDNS string `json:"remoteDns"`
	// TunAddress: IPv4 /30 (or /29…/24) of the tun interface. "" = default.
	// Must not overlap LANCIDRs or any device SourceIPs.
	TunAddress string `json:"tunAddress"`
	// KillSwitch (断网保护): while gateway mode is enabled, LAN clients get
	// no internet instead of going out directly whenever sing-box is down
	// (restart, upgrade, crash). nil (absent in stored JSON / in a PUT) =
	// on; filled to true/false on read. Use KillSwitchOn.
	KillSwitch *bool `json:"killSwitch"`
	// DNSIPv4Only (v0.19): answer captured clients' DNS queries with IPv4
	// addresses only (sing-box strategy ipv4_only on the tun DNS), so a
	// dual-stack client cannot bypass the gateway over native IPv6.
	DNSIPv4Only bool `json:"dnsIpv4Only"`
	// LocalDNS (v0.34 本地解析): names the gateway DNS answers itself with
	// LAN IPs for captured clients (in-tun, and in-dns-fallback while the
	// tun cannot run), before every other DNS rule. Canonical (see
	// NormalizeLocalDNS); [] = none, never nil after FillGatewayDefaults.
	// Never applied to in-proxy users. A PUT without the key keeps it.
	LocalDNS []LocalDNSRecord `json:"localDns"`
}

// KillSwitchOn reports the effective 断网保护 switch (nil = on).
func (g GatewaySettings) KillSwitchOn() bool { return g.KillSwitch == nil || *g.KillSwitch }

// DefaultGatewaySettings returns the per-field defaults.
func DefaultGatewaySettings() GatewaySettings {
	return GatewaySettings{
		Enabled:         false,
		LANInterface:    "",
		LANCIDRs:        []string{},
		UnknownPolicy:   UnknownAllow,
		UnknownOutbound: OutboundDirect,
		RemoteDNS:       GatewayDefaultRemoteNS,
		TunAddress:      GatewayDefaultTunAddr,
		KillSwitch:      new(true),
		LocalDNS:        []LocalDNSRecord{},
	}
}

// FillGatewayDefaults sets every zero field of g from DefaultGatewaySettings
// (LANCIDRs / LocalDNS / a record's IPs nil → []).
func FillGatewayDefaults(g *GatewaySettings) {
	def := DefaultGatewaySettings()
	if g.LANCIDRs == nil {
		g.LANCIDRs = []string{}
	}
	if g.UnknownPolicy == "" {
		g.UnknownPolicy = def.UnknownPolicy
	}
	if g.UnknownOutbound == "" {
		g.UnknownOutbound = def.UnknownOutbound
	}
	if g.RemoteDNS == "" {
		g.RemoteDNS = def.RemoteDNS
	}
	if g.TunAddress == "" {
		g.TunAddress = def.TunAddress
	}
	if g.KillSwitch == nil {
		g.KillSwitch = def.KillSwitch
	}
	if g.LocalDNS == nil {
		g.LocalDNS = []LocalDNSRecord{}
	}
	for i, r := range g.LocalDNS {
		if r.IPs == nil {
			// Copy first: g is often a copy sharing the caller's array.
			g.LocalDNS = slices.Clone(g.LocalDNS)
			for j := i; j < len(g.LocalDNS); j++ {
				if g.LocalDNS[j].IPs == nil {
					g.LocalDNS[j].IPs = []string{}
				}
			}
			break
		}
	}
}

// PreflightStatus of one host check.
type PreflightStatus string

const (
	PreflightOK   PreflightStatus = "ok"
	PreflightWarn PreflightStatus = "warn" // works, but something may leak / break; shown in yellow
	PreflightFail PreflightStatus = "fail" // gateway mode cannot be activated
)

// Preflight check IDs (stable; the UI may key icons/links on them).
const (
	CheckOS            = "os"             // fail unless runtime.GOOS == "linux"
	CheckCapNetAdmin   = "cap_net_admin"  // fail: euid != 0 and CAP_NET_ADMIN not in CapEff AND CapAmb (child sing-box needs it)
	CheckTunDevice     = "tun_device"     // fail: /dev/net/tun missing / not a char device / not openable
	CheckIPForward     = "ip_forward"     // fail: /proc/sys/net/ipv4/ip_forward != 1
	CheckIPv6Forward   = "ipv6_forward"   // ok (informational): IPv6 forwarding is not needed (v0.5 captures IPv4 only) and turning it on disables kernel RA/SLAAC
	CheckNftables      = "nftables"       // warn: nf_tables / nfnetlink_queue not visible in /sys/module or /proc/modules
	CheckKillSwitch    = "kill_switch"    // warn: 断网保护 on but the nft command is missing (the guard cannot be installed); ok when off or nft found
	CheckForwardPolicy = "forward_policy" // warn: FORWARD policy DROP (iptables/nft/ufw/docker) without an ACCEPT for sy-tun0; warn "无法检测" if no tool
	CheckInputPolicy   = "input_policy"   // warn: INPUT policy DROP (ufw/firewalld/nft) without accepting DNAT'ed (auto_redirect) connections; captured TCP would time out
	CheckSingbox       = "singbox"        // fail: sing-box missing or version < 1.14.0
	CheckLAN           = "lan"            // fail: no LAN interface / no IPv4 prefix detected and LANCIDRs empty
	CheckIPv6Leak      = "ipv6_leak"      // warn (informational): LAN interface has a global IPv6 → clients may bypass via IPv6 RA
)

// PreflightCheck is one line of GET /api/gateway/preflight.
type PreflightCheck struct {
	ID     string          `json:"id"`     // Check* constant
	Title  string          `json:"title"`  // Chinese, e.g. "IP 转发 (net.ipv4.ip_forward)"
	Status PreflightStatus `json:"status"` // ok | warn | fail
	Detail string          `json:"detail"` // what was found, e.g. "当前值 0"
	Fix    string          `json:"fix"`    // Chinese fix hint incl. commands; "" when ok
}

// GatewayPreflight is the result of the host checks.
type GatewayPreflight struct {
	OK           bool             `json:"ok"` // no check has status "fail"
	Checks       []PreflightCheck `json:"checks"`
	LANInterface string           `json:"lanInterface"` // resolved ("" if none)
	LANCIDRs     []string         `json:"lanCidrs"`     // resolved: configured or auto-detected; [] if none
	ServerIP     string           `json:"serverIp"`     // first IPv4 of LANInterface: what clients set as gateway + DNS; "" if none
	CheckedAt    time.Time        `json:"checkedAt"`
}

// GatewayState is the runtime state of gateway mode (status endpoint,
// apply results).
type GatewayState struct {
	Enabled      bool     `json:"enabled"`      // Settings.Gateway.Enabled
	Active       bool     `json:"active"`       // the running sing-box config contains the tun inbound
	Error        string   `json:"error"`        // why Enabled && !Active (preflight summary or tun start error, Chinese); "" otherwise
	LANInterface string   `json:"lanInterface"` // resolved
	LANCIDRs     []string `json:"lanCidrs"`     // resolved
	ServerIP     string   `json:"serverIp"`     // resolved
	// KillSwitch is the 断网保护 state (v0.14).
	KillSwitch KillSwitchState `json:"killSwitch"`
}

// KillSwitchState reports the 断网保护 nftables guard.
type KillSwitchState struct {
	// Wanted: gateway mode enabled and the switch on.
	Wanted bool `json:"wanted"`
	// Active: the guard table was installed by the last apply.
	Active bool `json:"active"`
	// Error: why Wanted && !Active (Chinese); "" otherwise.
	Error string `json:"error"`
	// LANCIDRs: the client networks the guard protects ([] if none).
	LANCIDRs []string `json:"lanCidrs"`
}

// DiscoveredClient is a LAN source seen on captured traffic that belongs to
// no device (GET /api/gateway/clients). In memory only.
type DiscoveredClient struct {
	IP          string    `json:"ip"`       // canonical address
	MAC         string    `json:"mac"`      // from the host neighbour table; "" if unknown
	Hostname    string    `json:"hostname"` // from a local DHCP lease file; usually ""
	Vendor      string    `json:"vendor"`   // reserved, always "" in v0.5
	FirstSeen   time.Time `json:"firstSeen"`
	LastSeen    time.Time `json:"lastSeen"`
	Connections int       `json:"connections"` // currently open
	Upload      int64     `json:"upload"`      // bytes of currently open connections
	Download    int64     `json:"download"`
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
		Gateway:        DefaultGatewaySettings(),
	}
}

// ---------------------------------------------------------------------------
// Relays (中转机) — v0.7
// ---------------------------------------------------------------------------

// RelayStatus is the deploy / health state of a relay.
type RelayStatus string

const (
	RelayNew         RelayStatus = "new"         // created / uninstalled, nothing running
	RelayDeploying   RelayStatus = "deploying"   // a deploy or uninstall job is running
	RelayReady       RelayStatus = "ready"       // deployed, port reachable at last check
	RelayFailed      RelayStatus = "failed"      // last deploy failed
	RelayUnreachable RelayStatus = "unreachable" // deployed, but TCP connect to server:listenPort failed at last check
)

// RelayAuthType is how Switchyard logs in over SSH: "password" | "key".
type RelayAuthType string

const (
	RelayAuthPassword RelayAuthType = "password"
	RelayAuthKey      RelayAuthType = "key"
)

const (
	RelayProtocolSS2022 = "ss2022"
	RelaySS2022Method   = "2022-blake3-aes-128-gcm"
	// RelayTagPrefix is the sing-box outbound tag prefix of relays.
	RelayTagPrefix = "relay-"
)

// HopDest is an address subscribers may reach through a relay (订阅中转).
type HopDest struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// HopFwd is a 转发端口 of a relay (v0.29): whatever reaches Port on the relay
// (TCP and UDP) is passed on to Host:DestPort, the address clients dial for
// inbound Key of exit server Exit. Clients that cannot dial through a relay
// (Quantumult X, Shadowrocket, share links) get the node of that inbound
// with the relay's address and this port; the exit still signs the
// subscriber in, so the relay holds no secret of anybody.
type HopFwd struct {
	Exit     int64  `json:"exit"`
	Key      string `json:"key"`
	Port     int    `json:"port"` // local port on the relay; 0 = none was free
	Host     string `json:"host"` // lower case
	DestPort int    `json:"destPort"`
}

// Relay is a VPS owned by the user on which Switchyard deploys a sing-box
// shadowsocks-2022 server over SSH. Nodes with RelayID go through it, and
// "relay:<id>" may be used as an exit. Key and Credentials never leave the
// server (json:"-").
type Relay struct {
	ID                 int64         `json:"id"`
	Name               string        `json:"name"`               // unique, 1–64 runes
	Host               string        `json:"host"`               // SSH host: hostname or IP, no scheme/port
	SSHPort            int           `json:"sshPort"`            // default 22
	SSHUser            string        `json:"sshUser"`            // default "root"
	AuthType           RelayAuthType `json:"authType"`           // password | key
	HasCredentials     bool          `json:"hasCredentials"`     // encrypted SSH creds stored
	HostKeyFingerprint string        `json:"hostKeyFingerprint"` // "SHA256:…", "" = not trusted yet
	ServerAddress      string        `json:"serverAddress"`      // address the control plane dials for the relay inbound; "" = Host
	Protocol           string        `json:"protocol"`           // "ss2022"
	Method             string        `json:"method"`             // RelaySS2022Method
	ListenPort         int           `json:"listenPort"`         // deployed (or planned) inbound port
	HasKey             bool          `json:"hasKey"`             // always true after create
	Status             RelayStatus   `json:"status"`
	StatusMessage      string        `json:"statusMessage"`  // Chinese, "" when fine
	Arch               string        `json:"arch"`           // "amd64"|"arm64"|"" (from last deploy)
	OS                 string        `json:"os"`             // e.g. "Debian GNU/Linux 12 (bookworm)"
	SingBoxVersion     string        `json:"singBoxVersion"` // deployed version, "" = not deployed
	DeployedAt         *time.Time    `json:"deployedAt"`
	LastCheckAt        *time.Time    `json:"lastCheckAt"`
	LastDelayMs        *int          `json:"lastDelayMs"` // -1 = failed
	Enabled            bool          `json:"enabled"`
	CreatedAt          time.Time     `json:"createdAt"`
	UpdatedAt          time.Time     `json:"updatedAt"`
	// v0.9 我的服务器 (self-hosted servers). A relays row is one SSH host
	// running one sing-box: RoleRelay = the ss2022 relay inbound "ss-in" is
	// deployed (every pre-v0.9 row); Inbounds = exit protocols whose
	// generated nodes (Node.ServerID) use this host as an exit.
	RoleRelay        bool          `json:"roleRelay"`
	Inbounds         []InboundSpec `json:"inbounds"`
	ViaRelayID       *int64        `json:"viaRelayId"`       // generated nodes are dialled through this relay (中转 + 出口)
	FirewallAuto     bool          `json:"firewallAuto"`     // open the ports in ufw/firewalld on deploy
	ExitAllowPrivate bool          `json:"exitAllowPrivate"` // false: exit inbounds may not reach private/LAN IPs
	// KeepDirect (v0.29, 保留直连节点): with ViaRelayID, subscriptions also
	// get each node of this exit as it is, "<name> · 直连", to pick by hand
	// where no relay is needed. On for new and existing exits.
	KeepDirect bool `json:"keepDirect"`
	// ViaExtraIDs (额外中转): further relays, in order, the generated nodes
	// can also be dialled through; each gives every node a variant
	// "<name> · 经 <relay>" (Node.ViaTwin) to pick by hand. Requires
	// ViaRelayID; never contains it, the server itself or duplicates; at
	// most MaxViaExtras. Always an array in JSON.
	ViaExtraIDs []int64 `json:"viaExtraIds"`
	// ExitDNS (v0.13): resolver the exit uses for destinations, e.g.
	// "1.1.1.1", "tls://8.8.8.8", "https://1.1.1.1/dns-query". "" = the
	// server's own system resolver (/etc/resolv.conf).
	ExitDNS string `json:"exitDns"`
	// NATPorts (v0.21): the forwarded ports of a NAT machine (the provider
	// gives a shared address and a few ports). Empty = a normal server.
	// ListenPort and InboundSpec.Port are local ports; clients dial
	// PublicPort of them. Always an array in JSON.
	NATPorts []NATPort `json:"natPorts"`
	// SSHViaID (v0.27): the SSH login goes through this server, for a
	// machine this host cannot reach or resolve (nil = directly). Where the
	// traffic of its nodes goes is ViaRelayID.
	SSHViaID *int64 `json:"sshViaId"`
	// SubPort (v0.28): the local port of the 订阅中转 inbound, where
	// subscribers with their own keys reach exits that go through this relay
	// (0 = never deployed). It is kept while nobody needs it.
	SubPort int `json:"subPort"`
	// SubFwd (v0.29) are the 转发端口 of the last deploy (always an array in
	// JSON); the next one keeps their ports where it can.
	SubFwd []HopFwd `json:"subFwd"`
	// SubFwdKept are 转发端口 a deploy left out because nobody active needed
	// them then (a paused subscriber, an exit switched off for a while): a
	// later deploy gives such a forward its old port back, so the security
	// group and the clients' nodes stay right. Server-side only; cleared with
	// SubFwd (uninstall, another host).
	SubFwdKept []HopFwd `json:"-"`
	// PortRange (v0.29): 放行的端口区间, the ports the user opened in the
	// cloud firewall, e.g. "30000-30100, 40000" (normalized; "" = none). The
	// ports the panel picks itself (转发端口, 订阅中转, new protocols, the
	// relay port) come from it. Ignored on NAT machines.
	PortRange     string `json:"portRange"`
	PendingDeploy bool   `json:"pendingDeploy"` // computed by the API: desired spec differs from the deployed one
	// Info (v0.11) is the user's own bookkeeping (purchase, expiry,
	// renewal). It never affects deploys or routing.
	Info ServerInfo `json:"info"`
	// server-side only
	Key         string `json:"-"` // base64 of 16 random bytes (ss2022 PSK)
	Credentials []byte `json:"-"` // sealed SSH credentials (nil = none); HasCredentials = len>0
	SubKey      string `json:"-"` // server key of the 订阅中转 inbound ("" = none yet)
	// SubHash is relay.HopHash of the running config ("" = no 订阅中转 there).
	SubHash string `json:"-"`
	// SubDests are the addresses subscribers dialled when this exit server was
	// last deployed. Relays let them through besides the ones of the record.
	SubDests       []HopDest `json:"-"`
	DeployedHash   string    `json:"-"` // SpecHash of the last deployed spec ("" = unknown / never)
	InboundSecrets []byte    `json:"-"` // sealed ServerSecrets (nil = none)
	// ReportHash (v0.33) is the sha256 hex of the token the server's
	// 状态上报程序 (sy-agent) sends its status with ("" = not deployed with
	// reporting).
	ReportHash string `json:"-"`
}

// NATPort is one port forward of a NAT machine: Public on the shared
// address → Local on the machine (the same number for 1:1 forwards). The
// user sets it up for TCP, UDP or both in the provider's panel.
type NATPort struct {
	Public int `json:"public"`
	Local  int `json:"local"`
}

// IsNAT reports whether only the forwarded ports in NATPorts are reachable.
func (r Relay) IsNAT() bool { return len(r.NATPorts) > 0 }

// PublicPort is the port clients dial to reach local (local itself on a
// normal server).
func (r Relay) PublicPort(local int) int {
	for _, m := range r.NATPorts {
		if m.Local == local {
			return m.Public
		}
	}
	return local
}

// ServerInfo is free bookkeeping about a server (v0.11 我的服务器).
type ServerInfo struct {
	Note        string `json:"note,omitempty"`        // 备注: purchase details, anything (<= 2000 runes)
	Provider    string `json:"provider,omitempty"`    // 服务商 (<= 64 runes)
	Price       string `json:"price,omitempty"`       // 费用, free text e.g. "¥99/年" (<= 64 runes)
	PurchasedAt string `json:"purchasedAt,omitempty"` // YYYY-MM-DD
	ExpiresAt   string `json:"expiresAt,omitempty"`   // YYYY-MM-DD (server local date of expiry)
	RenewURL    string `json:"renewUrl,omitempty"`    // 续费官网, http(s)
	AutoRenew   bool   `json:"autoRenew"`             // 自动续费
}

// MaxViaExtras is the most extra relays (Relay.ViaExtraIDs) a server has.
const MaxViaExtras = 8

// UsesRelay reports whether the generated nodes of r go through relay id:
// it is the primary relay or one of the extra relays.
func (r Relay) UsesRelay(id int64) bool {
	return (r.ViaRelayID != nil && *r.ViaRelayID == id) || slices.Contains(r.ViaExtraIDs, id)
}

// ViaIDs are the relays of r: the primary first, then the extras.
func (r Relay) ViaIDs() []int64 {
	var out []int64
	if r.ViaRelayID != nil {
		out = append(out, *r.ViaRelayID)
	}
	return append(out, r.ViaExtraIDs...)
}

// IsExit reports whether the server has exit inbounds.
func (r Relay) IsExit() bool { return len(r.Inbounds) > 0 }

// HasRelayRole reports whether the ss2022 relay inbound is (to be)
// deployed: RoleRelay, or a record without exit inbounds (pre-v0.9 rows and
// callers that never set RoleRelay).
func (r Relay) HasRelayRole() bool { return r.RoleRelay || len(r.Inbounds) == 0 }

// InboundSpec is one exit protocol of a self-hosted server (public part;
// keys and certificates live in ServerSecrets). Field meaning per protocol:
// see internal/relay/catalog.go and docs/API.md "我的服务器".
type InboundSpec struct {
	Key           string `json:"key"`      // ^[a-z0-9][a-z0-9-]{0,31}$, unique per server
	Protocol      string `json:"protocol"` // vless vmess trojan shadowsocks hysteria2 hysteria tuic anytls shadowtls naive snell socks http mixed
	Port          int    `json:"port"`
	PortAuto      bool   `json:"portAuto"`                // the port was chosen automatically (may be re-picked on deploy)
	Security      string `json:"security,omitempty"`      // none|tls|reality
	TLSMode       string `json:"tlsMode,omitempty"`       // self|acme
	Domain        string `json:"domain,omitempty"`        // acme
	ACMEEmail     string `json:"acmeEmail,omitempty"`     // acme
	Transport     string `json:"transport,omitempty"`     // tcp|ws|grpc|httpupgrade|http
	Path          string `json:"path,omitempty"`          // ws/httpupgrade/http path
	ServiceName   string `json:"serviceName,omitempty"`   // grpc service name
	Flow          string `json:"flow,omitempty"`          // ""|xtls-rprx-vision
	Method        string `json:"method,omitempty"`        // shadowsocks method
	Obfs          string `json:"obfs,omitempty"`          // hysteria2 ""|salamander|gecko; hysteria "on"|""
	Masquerade    string `json:"masquerade,omitempty"`    // hysteria2 https URL
	Congestion    string `json:"congestion,omitempty"`    // tuic bbr|cubic|new_reno
	UpMbps        int    `json:"upMbps,omitempty"`        // hysteria v1
	DownMbps      int    `json:"downMbps,omitempty"`      // hysteria v1
	Version       int    `json:"version,omitempty"`       // snell 5|6
	RealityTarget string `json:"realityTarget,omitempty"` // reality handshake host (port 443)
	HandshakeSite string `json:"handshakeSite,omitempty"` // shadowtls handshake host (port 443)
	InnerPort     int    `json:"innerPort,omitempty"`     // shadowtls loopback ss port
	Name          string `json:"name,omitempty"`          // initial name of the generated node
	// Fallback (trojan + acme only): "nginx" = non-trojan connections are
	// forwarded to the camouflage site on 127.0.0.1:CamouflagePort (plan §3).
	Fallback string `json:"fallback,omitempty"`
}

// ServerSecrets are the sealed per-server keys (AAD
// "switchyard-server-inbounds:<id>"). Never leaves the server.
type ServerSecrets struct {
	Inbounds  map[string]InboundSecret `json:"inbounds"`
	Cert      *ServerCert              `json:"cert,omitempty"`
	NaiveCert *ServerCert              `json:"naiveCert,omitempty"`
}

// InboundSecret holds the generated material of one inbound.
type InboundSecret struct {
	UUID           string `json:"uuid,omitempty"`
	Password       string `json:"password,omitempty"`
	ObfsPassword   string `json:"obfsPassword,omitempty"`
	RealityPrivate string `json:"realityPrivate,omitempty"`
	RealityPublic  string `json:"realityPublic,omitempty"`
	ShortID        string `json:"shortId,omitempty"`
	InnerKey       string `json:"innerKey,omitempty"`
	// Username (subscriber credentials only): socks/http/mixed/naive user name; "" = "u".
	Username string `json:"username,omitempty"`
}

// ServerCert is a self-signed certificate (PEM) and its SPKI pin
// (base64 std of sha256 of the DER SubjectPublicKeyInfo).
type ServerCert struct {
	CertPEM  string    `json:"certPem"`
	KeyPEM   string    `json:"keyPem"`
	SPKI     string    `json:"spki"`
	NotAfter time.Time `json:"notAfter"`
	SANs     []string  `json:"sans,omitempty"`
}

// DialAddress is the address the control plane dials for the relay inbound:
// ServerAddress, or Host when it is empty.
func (r Relay) DialAddress() string {
	if r.ServerAddress != "" {
		return r.ServerAddress
	}
	return r.Host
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
	Held      bool      `json:"held,omitempty"`   // only in API responses: waits for a rule set, applied by itself afterwards
	CreatedAt time.Time `json:"createdAt"`
}
