package compiler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/dnsspec"
	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

// GatewayDNSFallbackTag is the plain DNS inbound emitted when gateway mode
// is requested but the tun cannot run (GatewayInput.DNSFallback).
const GatewayDNSFallbackTag = "in-dns-fallback"

const (
	inboundTag    = "in-proxy"
	dnsDirectTag  = "dns-direct"
	dnsLocalTag   = "dns-local"
	defaultDNS    = "223.5.5.5"
	defaultLogLvl = "warn"
)

func validationErrorString(e *ValidationError) string {
	if e == nil || len(e.Problems) == 0 {
		return "配置校验失败"
	}
	return strings.Join(e.Problems, "; ")
}

func outboundTag(r model.OutboundRef) string {
	if id, ok := r.NodeID(); ok {
		return "node-" + strconv.FormatInt(id, 10)
	}
	if id, ok := r.RelayID(); ok {
		return relayTag(id)
	}
	return string(r)
}

func relayTag(id int64) string { return model.RelayTagPrefix + strconv.FormatInt(id, 10) }

// ---------------------------------------------------------------------------
// sing-box JSON shapes (field order here = output order)
// ---------------------------------------------------------------------------

type sbConfig struct {
	Log       sbLog             `json:"log"`
	DNS       sbDNS             `json:"dns"`
	Inbounds  []sbInbound       `json:"inbounds"`
	Outbounds []json.RawMessage `json:"outbounds"`
	Route     sbRoute           `json:"route"`
	// HTTPClients (v0.9) replaces the deprecated rule-set download_detour;
	// emitted only when a remote rule set exists.
	HTTPClients  []sbHTTPClient  `json:"http_clients,omitempty"`
	Experimental *sbExperimental `json:"experimental,omitempty"`
}

type sbHTTPClient struct {
	Tag    string `json:"tag"`
	Detour string `json:"detour,omitempty"` // never set for direct (fatal in sing-box)
}

type sbLog struct {
	Level     string `json:"level"`
	Timestamp bool   `json:"timestamp"`
}

type sbDNS struct {
	Servers []sbDNSServer `json:"servers"`
	Rules   []sbDNSRule   `json:"rules,omitempty"`
	Final   string        `json:"final"`
}

type sbDNSRule struct {
	// Logical (v0.9 gateway mirror of inverted / logical rules). A logical
	// rule carries only type/mode/rules/invert (+ action at top level).
	Type  string      `json:"type,omitempty"`
	Mode  string      `json:"mode,omitempty"`
	Rules []sbDNSRule `json:"rules,omitempty"`

	Inbound           []string `json:"inbound,omitempty"`
	SourceIPCIDR      []string `json:"source_ip_cidr,omitempty"`
	SourceIPIsPrivate bool     `json:"source_ip_is_private,omitempty"`
	SourceMACAddress  []string `json:"source_mac_address,omitempty"`
	Domain            []string `json:"domain,omitempty"`
	DomainSuffix      []string `json:"domain_suffix,omitempty"`
	DomainKeyword     []string `json:"domain_keyword,omitempty"`
	DomainRegex       []string `json:"domain_regex,omitempty"`
	RuleSet           []string `json:"rule_set,omitempty"`
	Invert            bool     `json:"invert,omitempty"`
	// QueryType (v0.19 dnsIPv4Only): e.g. ["AAAA"].
	QueryType []string `json:"query_type,omitempty"`
	// Omitted only in nested (logical sub-) rules, where sing-box rejects
	// any action; top-level rules always set both.
	Action string `json:"action,omitempty"`
	Server string `json:"server,omitempty"`
	// Rcode of a predefined answer (v0.19 dnsIPv4Only: "NOERROR" with no
	// answers = no AAAA record).
	Rcode string `json:"rcode,omitempty"`
	// Answer of a predefined rule (v0.34 本地解析): zone-file RRs, e.g.
	// "*. 120 IN A 10.0.0.7" (sing-box rewrites the "*." owner to the
	// question name).
	Answer []string `json:"answer,omitempty"`
}

type sbDNSServer struct {
	Type           string `json:"type"`
	Tag            string `json:"tag"`
	Server         string `json:"server,omitempty"`
	ServerPort     int    `json:"server_port,omitempty"`
	Path           string `json:"path,omitempty"`
	DomainResolver string `json:"domain_resolver,omitempty"`
	Detour         string `json:"detour,omitempty"`
}

// sbInbound covers the mixed proxy inbound and the gateway tun inbound. For
// mixed, listen / listen_port / users are always non-empty (validated), so
// omitempty does not change the v0.4 output.
type sbInbound struct {
	Type       string   `json:"type"`
	Tag        string   `json:"tag"`
	Listen     string   `json:"listen,omitempty"`
	ListenPort int      `json:"listen_port,omitempty"`
	Users      []sbUser `json:"users,omitempty"`
	// tun
	InterfaceName   string   `json:"interface_name,omitempty"`
	Address         []string `json:"address,omitempty"`
	MTU             int      `json:"mtu,omitempty"`
	AutoRoute       bool     `json:"auto_route,omitempty"`
	AutoRedirect    bool     `json:"auto_redirect,omitempty"`
	StrictRoute     bool     `json:"strict_route,omitempty"`
	ExcludeUIDRange []string `json:"exclude_uid_range,omitempty"`
}

type sbUser struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type sbRoute struct {
	Rules                 []sbRule    `json:"rules"`
	RuleSet               []sbRuleSet `json:"rule_set,omitempty"`
	Final                 string      `json:"final,omitempty"`
	DefaultDomainResolver string      `json:"default_domain_resolver"`
	AutoDetectInterface   bool        `json:"auto_detect_interface,omitempty"`
	FindNeighbor          bool        `json:"find_neighbor,omitempty"`
	DefaultHTTPClient     string      `json:"default_http_client,omitempty"`
}

// sbRule is a route rule, a nested (action-less) rule of a logical rule,
// or a headless rule of an inline rule set. Field order = output order; the
// v0.9 fields are all omitempty, so rules written before v0.9 serialize
// exactly as they did.
type sbRule struct {
	Type              string   `json:"type,omitempty"` // "logical" or "" (default rule)
	Mode              string   `json:"mode,omitempty"` // logical: and | or
	Rules             []sbRule `json:"rules,omitempty"`
	Inbound           []string `json:"inbound,omitempty"`
	AuthUser          []string `json:"auth_user,omitempty"`
	SourceIPCIDR      []string `json:"source_ip_cidr,omitempty"`
	SourceIPIsPrivate bool     `json:"source_ip_is_private,omitempty"`
	SourceMACAddress  []string `json:"source_mac_address,omitempty"`
	SourcePort        []int    `json:"source_port,omitempty"`
	SourcePortRange   []string `json:"source_port_range,omitempty"`
	Protocol          []string `json:"protocol,omitempty"`
	Client            []string `json:"client,omitempty"`
	Domain            []string `json:"domain,omitempty"`
	DomainSuffix      []string `json:"domain_suffix,omitempty"`
	DomainKeyword     []string `json:"domain_keyword,omitempty"`
	DomainRegex       []string `json:"domain_regex,omitempty"`
	IPCIDR            []string `json:"ip_cidr,omitempty"`
	IPIsPrivate       bool     `json:"ip_is_private,omitempty"`
	RuleSet           []string `json:"rule_set,omitempty"`
	Port              []int    `json:"port,omitempty"`
	PortRange         []string `json:"port_range,omitempty"`
	Network           string   `json:"network,omitempty"`
	IPVersion         int      `json:"ip_version,omitempty"`
	Invert            bool     `json:"invert,omitempty"`
	Action            string   `json:"action,omitempty"`
	Outbound          string   `json:"outbound,omitempty"`
	Method            string   `json:"method,omitempty"` // reject: "drop"
}

type sbRuleSet struct {
	Type           string   `json:"type"`
	Tag            string   `json:"tag"`
	Format         string   `json:"format,omitempty"`
	Path           string   `json:"path,omitempty"` // local
	URL            string   `json:"url,omitempty"`
	HTTPClient     string   `json:"http_client,omitempty"`
	UpdateInterval string   `json:"update_interval,omitempty"`
	Rules          []sbRule `json:"rules,omitempty"` // inline
}

type sbExperimental struct {
	ClashAPI  *sbClashAPI `json:"clash_api,omitempty"`
	CacheFile sbCacheFile `json:"cache_file"`
}

type sbClashAPI struct {
	ExternalController string `json:"external_controller"`
	Secret             string `json:"secret"`
}

type sbCacheFile struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path"`
}

// ---------------------------------------------------------------------------
// Compile
// ---------------------------------------------------------------------------

func compile(in Input) ([]byte, error) {
	out, _, err := compileFull(in)
	return out, err
}

// compileFull compiles in and also returns the failover selectors (v0.16)
// the config contains, sorted by tag (nil when none).
func compileFull(in Input) ([]byte, []FailoverGroup, error) {
	relaysByID := make(map[int64]model.Relay, len(in.Relays))
	for _, r := range in.Relays {
		relaysByID[r.ID] = r
	}
	v := &validator{relays: relaysByID}
	enabled := enabledDevicesSorted(in.Devices)
	gwActive := in.Gateway.Active
	nodesByID := make(map[int64]model.Node, len(in.Nodes))
	for _, n := range in.Nodes {
		nodesByID[n.ID] = n
	}

	s := in.Settings
	v.validateSettings(s, nodesByID)
	v.validateDevices(in.Devices, enabled, nodesByID)
	v.validateLayerRules(in.Nodes, in.GlobalRules, nodesByID)
	v.validateServers(in, relaysByID)

	// Each enabled device's enabled effective rules (device → node → global),
	// in evaluation order; this is exactly what gets emitted below.
	emittedByID := make(map[int64][]model.Rule, len(enabled))
	for _, d := range enabled {
		for _, er := range model.EffectiveRules(d, in.Nodes, in.GlobalRules) {
			if er.Rule.Enabled {
				emittedByID[d.ID] = append(emittedByID[d.ID], er.Rule)
			}
		}
	}
	// Proxy users: enabled devices with proxy access (v0.5: access:"gateway"
	// devices are not users of the mixed inbound).
	var devices []model.Device
	for _, d := range enabled {
		if d.ProxyAccess() {
			devices = append(devices, d)
		}
	}
	emitted := make([][]model.Rule, len(devices))
	for i, d := range devices {
		emitted[i] = emittedByID[d.ID]
	}

	// v0.16 failover selectors, recorded as the routes are built.
	groups := failoverGroups{}
	split := newUserSets(in)
	// v0.34 本地解析: the emitters below get the canonical list. Problems
	// fail only the tun config (apply then falls back without it); the DNS
	// fallback config is the fallback itself, so there a stored record that
	// does not validate (a backup from a newer version, say) is left out
	// instead of failing proxy mode too. Saved settings are validated with
	// the same rules on PUT.
	if gwActive || in.Gateway.DNSFallback != "" {
		recs, problems := model.NormalizeLocalDNS(in.Settings.Gateway.LocalDNS)
		if gwActive {
			for _, p := range problems {
				v.add("旁路由: %s", p)
			}
		}
		in.Settings.Gateway.LocalDNS = recs
	}
	var gw *gatewayPlan
	if gwActive {
		gw = planGateway(v, in, emittedByID, nodesByID, split, groups)
	}

	dnsServers, err := buildDNS(s.DNSDirect)
	if err != nil {
		v.add("DNS 服务器 %q 无效: %v", s.DNSDirect, err)
	}

	// Which nodes to emit: every enabled node, plus disabled ones referenced
	// by an enabled device (or by the rule-set detour).
	referenced := map[int64]bool{}
	relayUsed := map[int64]bool{}
	markRef := func(r model.OutboundRef) {
		if id, ok := r.NodeID(); ok {
			referenced[id] = true
		}
		if id, ok := r.RelayID(); ok {
			relayUsed[id] = true
		}
	}
	markRef(s.RuleSetDetour)
	for i, d := range devices {
		markRef(d.DefaultOutbound)
		for _, b := range d.BackupOutbounds {
			markRef(b) // v0.16: backups are emitted even when disabled
		}
		for _, r := range emitted[i] {
			markRef(r.Outbound)
			for _, b := range r.Backups {
				markRef(b)
			}
		}
	}
	if gw != nil {
		for _, r := range gw.refs {
			markRef(r)
		}
	}
	// User rule sets (v0.9) referenced by the emitted rules.
	var userSetNames []string
	for i := range devices {
		for _, r := range emitted[i] {
			userSetNames = append(userSetNames, r.Match.RuleSetNames()...)
		}
	}
	if gw != nil {
		userSetNames = append(userSetNames, gw.ruleSets...)
	}
	usedSets := referencedUserSets(s, uniqSorted(userSetNames))
	for _, rs := range usedSets {
		if rs.Kind == model.RuleSetRemote && rs.Detour != "" {
			markRef(rs.Detour)
		}
	}
	nodes := slices.Clone(in.Nodes)
	slices.SortFunc(nodes, func(a, b model.Node) int { return cmpInt64(a.ID, b.ID) })
	outbounds := []json.RawMessage{json.RawMessage(`{"type":"direct","tag":"direct"}`)}
	for _, n := range nodes {
		if !n.Enabled && !referenced[n.ID] {
			continue
		}
		if p := naiveProblem(in, n); p != "" {
			v.add("%s", p)
		}
		raws, err := nodeOutbounds(n)
		if err != nil {
			v.add("节点 #%d %s: %v", n.ID, n.Name, err)
			continue
		}
		if gwActive && hasRoutingMark(n.Outbound) {
			v.add("节点 %s: 旁路由模式下不能使用 routing_mark", nodeLabel(n))
		}
		if n.RelayID != nil {
			if _, ok := relaysByID[*n.RelayID]; !ok {
				v.add("节点 %s: 经由的中转机 #%d 不存在", nodeLabel(n), *n.RelayID)
			}
			relayUsed[*n.RelayID] = true
		}
		outbounds = append(outbounds, raws...)
	}
	// Relays (v0.7), by id: enabled ones plus every referenced one (a
	// chained node never silently goes direct because its relay is off).
	relays := slices.Clone(in.Relays)
	slices.SortFunc(relays, func(a, b model.Relay) int { return cmpInt64(a.ID, b.ID) })
	for _, r := range relays {
		if !r.HasRelayRole() {
			// v0.9: an exit-only server has no relay inbound to dial.
			if relayUsed[r.ID] {
				v.add("服务器 %s 没有开启中转功能，不能用作中转或 relay:%d 出口", relayLabel(r), r.ID)
			}
			continue
		}
		if !r.Enabled && !relayUsed[r.ID] {
			continue
		}
		raw, err := relayOutbound(r)
		if err != nil {
			v.add("%v", err)
			continue
		}
		outbounds = append(outbounds, raw)
	}

	// Rule-sets referenced by the rules actually emitted.
	var geosites, geoips []string
	for i := range devices {
		for _, r := range emitted[i] {
			gs, gi := r.Match.GeoNames()
			geosites = append(geosites, gs...)
			geoips = append(geoips, gi...)
		}
	}
	if gw != nil {
		geosites = append(geosites, gw.geosites...)
		geoips = append(geoips, gw.geoips...)
	}
	geosites, geoips = uniqSorted(geosites), uniqSorted(geoips)
	if len(geosites) > 0 && !strings.Contains(s.GeositeURL, "{name}") {
		v.add("设置: geosite 下载地址 %q 必须包含 {name}", s.GeositeURL)
	}
	if len(geoips) > 0 && !strings.Contains(s.GeoIPURL, "{name}") {
		v.add("设置: geoip 下载地址 %q 必须包含 {name}", s.GeoIPURL)
	}

	if len(v.problems) > 0 {
		return nil, nil, &ValidationError{Problems: v.problems}
	}

	dl := newDownloadClients(s.RuleSetDetour)
	var ruleSets []sbRuleSet
	geoList := func(tag, url string) {
		if in.RuleListDir != "" && model.BundledList(tag) {
			ruleSets = append(ruleSets, localRuleSet(in.RuleListDir, tag))
			return
		}
		if in.RuleSetFile != nil {
			if f, ok := in.RuleSetFile(tag, url, "binary"); ok {
				ruleSets = append(ruleSets, sbRuleSet{Type: "local", Tag: tag, Format: "binary", Path: f.Path})
				return
			}
		}
		ruleSets = append(ruleSets, sbRuleSet{Type: "remote", Tag: tag, Format: "binary",
			URL: url, HTTPClient: dl.use(""), UpdateInterval: "1d"})
	}
	for _, name := range geosites {
		geoList("geosite-"+name, strings.ReplaceAll(s.GeositeURL, "{name}", name))
	}
	for _, name := range geoips {
		geoList("geoip-"+name, strings.ReplaceAll(s.GeoIPURL, "{name}", name))
	}
	var dnsRules []sbDNSRule
	if gw != nil {
		dnsRules = gw.dnsRules
	}
	ruleSets = append(ruleSets, userRuleSets(usedSets, split, dnsRules, dl, in.RuleListDir)...)

	cfg := sbConfig{
		Log:       sbLog{Level: logLevel(s.LogLevel), Timestamp: true},
		DNS:       sbDNS{Servers: dnsServers, Final: dnsDirectTag},
		Inbounds:  []sbInbound{},
		Outbounds: outbounds,
		Route: sbRoute{
			Rules:                 []sbRule{},
			RuleSet:               ruleSets,
			DefaultDomainResolver: dnsDirectTag,
		},
	}
	if clients := dl.clients(); len(clients) > 0 {
		cfg.HTTPClients = clients
		cfg.Route.DefaultHTTPClient = dl.defaultTag()
	}

	// SECURITY: a mixed inbound with no users is an open proxy. With zero
	// enabled devices there is no inbound at all.
	if len(devices) > 0 {
		users := make([]sbUser, 0, len(devices))
		for _, d := range devices {
			users = append(users, sbUser{Username: d.Username, Password: d.Password})
		}
		cfg.Inbounds = append(cfg.Inbounds, sbInbound{Type: "mixed", Tag: inboundTag,
			Listen: s.ProxyListen, ListenPort: s.ProxyPort, Users: users})

		rules := []sbRule{
			// SECURITY: devices must not reach the router host's own
			// loopback services (admin API, Clash API, anything bound to
			// localhost) or the proxy listen address itself.
			{Inbound: []string{inboundTag}, Domain: []string{"localhost"}, DomainSuffix: []string{".localhost"},
				IPCIDR: selfCIDRs(s.ProxyListen, in.ClashAPIListen), Action: "reject"},
			// Sniff only IP destinations. For a domain destination (SOCKS5h /
			// HTTP CONNECT host) routing must use the requested name, not a
			// sniffed Host / SNI that the client controls. With no resolve
			// action, ip_cidr never matches a domain destination.
			{Inbound: []string{inboundTag}, IPCIDR: []string{"0.0.0.0/0", "::/0"}, Action: "sniff"},
		}
		for i, d := range devices {
			// One auth_user per emitted rule (the activity poller relies on
			// it); inherited node/global rules are duplicated per device.
			sniffed := false
			for _, r := range emitted[i] {
				if !sniffed && r.Match.UsesSniff() {
					// v0.9: protocol / client conditions need the sniffed
					// protocol. Sniff every connection of THIS device from
					// here on (sniff overwrites the matched domain with the
					// sniffed SNI / Host, so it is never done earlier or for
					// devices that do not use these conditions).
					rules = append(rules, sbRule{Inbound: []string{inboundTag}, AuthUser: []string{d.Username}, Action: "sniff"})
					sniffed = true
				}
				rules = append(rules, buildRule(d.Username, r, split, groups))
			}
			fb := sbRule{AuthUser: []string{d.Username}}
			setTarget(&fb, d.DefaultOutbound, d.BackupOutbounds, false, groups)
			rules = append(rules, fb)
		}
		rules = append(rules, sbRule{Inbound: []string{inboundTag}, Action: "reject"})
		cfg.Route.Rules = rules
	}

	if gw != nil {
		gw.apply(&cfg)
	} else if in.Gateway.DNSFallback != "" {
		if a, err := netip.ParseAddr(in.Gateway.DNSFallback); err != nil || !a.IsValid() || a.IsUnspecified() || a.IsLoopback() {
			return nil, nil, &ValidationError{Problems: []string{fmt.Sprintf("旁路由 DNS 兜底地址 %q 无效", in.Gateway.DNSFallback)}}
		} else {
			cfg.Inbounds = append(cfg.Inbounds, sbInbound{Type: "direct", Tag: GatewayDNSFallbackTag,
				Listen: a.Unmap().String(), ListenPort: 53})
			cfg.Route.Rules = append([]sbRule{{Inbound: []string{GatewayDNSFallbackTag}, Action: "hijack-dns"}}, cfg.Route.Rules...)
			// v0.34 本地解析: LAN clients keep their local names while the
			// tun is down (this branch has no other DNS rules).
			cfg.DNS.Rules = localDNSRules(in.Settings.Gateway.LocalDNS, GatewayDNSFallbackTag)
		}
	}

	if in.ClashAPIListen != "" || in.ClashAPISecret != "" {
		cfg.Experimental = &sbExperimental{
			ClashAPI:  &sbClashAPI{ExternalController: in.ClashAPIListen, Secret: in.ClashAPISecret},
			CacheFile: sbCacheFile{Enabled: true, Path: "cache.db"},
		}
	} else {
		cfg.Experimental = &sbExperimental{CacheFile: sbCacheFile{Enabled: true, Path: "cache.db"}}
	}

	// v0.16: one selector per distinct failover member list, after the
	// nodes and relays (every member is emitted: backups are referenced).
	fgList := groups.list()
	for _, fg := range fgList {
		raw, err := json.Marshal(selectorOutbound(fg))
		if err != nil {
			return nil, nil, err
		}
		cfg.Outbounds = append(cfg.Outbounds, raw)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), fgList, nil
}

func buildRule(username string, r model.Rule, sets userSets, g failoverGroups) sbRule {
	return scopedRule(sbRule{AuthUser: []string{username}}, r, sets, g)
}

// lowerAll lowercases domain matcher values: sing-box lowercases the
// destination host but compares rule values verbatim, so an uppercase value
// would silently never match.
func lowerAll(list []string) []string {
	if list == nil {
		return nil
	}
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = strings.ToLower(s)
	}
	return out
}

func setAction(r *sbRule, ref model.OutboundRef) {
	switch ref {
	case model.OutboundBlock:
		r.Action = "reject"
		return
	case model.OutboundDrop:
		r.Action, r.Method = "reject", "drop"
		return
	}
	r.Action = "route"
	r.Outbound = outboundTag(ref)
}

// selfCIDRs lists the destinations that point back at the router host:
// loopback, plus the proxy listen IP and the Clash API IP when they are a
// specific (non-unspecified) address.
func selfCIDRs(listen, clashAPI string) []string {
	out := []string{"127.0.0.0/8", "::1/128"}
	add := func(host string) {
		a, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil {
			return
		}
		a = a.Unmap()
		if a.IsUnspecified() || a.IsLoopback() {
			return
		}
		p := netip.PrefixFrom(a, a.BitLen()).String()
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	add(listen)
	if h, _, err := net.SplitHostPort(clashAPI); err == nil {
		add(h)
	}
	return out
}

func nodeOutbound(n model.Node) (json.RawMessage, error) {
	detour := ""
	if n.RelayID != nil {
		detour = relayTag(*n.RelayID)
	}
	return nodeOutboundTagged(n, outboundTag(model.NodeRef(n.ID)), detour)
}

// nodeOutboundTagged renders n's outbound with the given tag and, when
// detour != "", "detour":detour (and never a domain_resolver).
func nodeOutboundTagged(n model.Node, tagName, detour string) (json.RawMessage, error) {
	if err := linkparse.CheckOutbound(n.Outbound); err != nil {
		return nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(n.Outbound, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("outbound 不是 JSON 对象")
	}
	var typ string
	if err := json.Unmarshal(obj["type"], &typ); err != nil || typ == "" {
		return nil, fmt.Errorf("outbound 缺少 \"type\"")
	}
	tag, _ := json.Marshal(tagName)
	obj["tag"] = tag
	if detour != "" {
		// Chained through a relay (v0.7). Never a domain_resolver on a
		// detoured outbound: the node's server name must be resolved at the
		// relay (local resolution would fail for relay-only names / leak).
		d, _ := json.Marshal(detour)
		obj["detour"] = d
		delete(obj, "domain_resolver")
	}
	// Put type and tag first for readability; the rest sorted by key.
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if k != "type" && k != "tag" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b bytes.Buffer
	b.WriteString(`{"type":`)
	b.Write(obj["type"])
	b.WriteString(`,"tag":`)
	b.Write(tag)
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		b.WriteByte(',')
		b.Write(kb)
		b.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, obj[k]); err != nil {
			return nil, fmt.Errorf("outbound 字段 %q 无效", k)
		}
		b.Write(compact.Bytes())
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// buildDNS turns Settings.DNSDirect into typed sing-box DNS servers.
func buildDNS(spec string) ([]sbDNSServer, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = defaultDNS
	}
	d, err := dnsspec.Parse(spec, "udp", []string{"udp", "tcp", "tls", "quic", "https", "h3"}, "支持 udp/tcp/tls/quic/https/h3")
	if err != nil {
		return nil, err
	}
	servers := []sbDNSServer{{Tag: dnsDirectTag, Type: d.Type, Server: d.Host, ServerPort: d.Port, Path: d.Path}}
	if d.IsName() {
		// A DNS server addressed by name needs a bootstrap resolver.
		servers[0].DomainResolver = dnsLocalTag
		servers = append(servers, sbDNSServer{Type: "local", Tag: dnsLocalTag})
	}
	return servers, nil
}

func splitHostPortLoose(s string) (host, port string) { return dnsspec.SplitHostPortLoose(s) }

func validHostname(h string) bool { return dnsspec.ValidHostname(h) }

func logLevel(l string) string {
	if l == "" {
		return defaultLogLvl
	}
	return l
}

func enabledDevicesSorted(all []model.Device) []model.Device {
	var out []model.Device
	for _, d := range all {
		if d.Enabled {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b model.Device) int { return cmpInt64(a.ID, b.ID) })
	return out
}

func uniqSorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

func cmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
