package model

// v0.10: subscribers, rule profiles, external subscriptions, usage
// (docs/plan-servers-subscriptions.md §5–§7).

import (
	"encoding/json"
	"time"
)

// Subscriber pause reasons.
const (
	PauseNone    = ""
	PauseQuota   = "quota"
	PauseExpired = "expired"
)

// Subscriber is one person who gets a subscription URL.
type Subscriber struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Note            string     `json:"note"`
	RuleProfileID   *int64     `json:"ruleProfileId"`
	Enabled         bool       `json:"enabled"`
	ExpiresAt       *time.Time `json:"expiresAt"`
	QuotaBytes      int64      `json:"quotaBytes"`    // 0 = unlimited
	QuotaResetDay   int        `json:"quotaResetDay"` // 0 = never; 1..28 = day of month
	PeriodStart     time.Time  `json:"periodStart"`   // start of the current quota period
	PausedReason    string     `json:"pausedReason"`  // "" | quota | expired
	IncludeExternal bool       `json:"includeExternal"`
	AllServers      bool       `json:"allServers"`
	// ServerIDs: 选择服务器: the chosen servers; 选择节点: the servers of the
	// chosen nodes (derived by the store, ascending, read-only); 全部: [].
	ServerIDs []int64 `json:"serverIds"`
	// PickNodes (v0.31 选择节点, only when !AllServers): the user gets
	// exactly the nodes in NodeIDs.
	PickNodes bool `json:"pickNodes"`
	// NodeIDs: with PickNodes the chosen generated nodes of 我的服务器,
	// ascending; [] otherwise. Never nil from the store.
	NodeIDs []int64 `json:"nodeIds"`
	// Picks: where each chosen node goes (filled by the store with NodeIDs).
	Picks       []NodePick `json:"-"`
	LastFetchAt *time.Time `json:"lastFetchAt"`
	LastFetchUA string     `json:"lastFetchUa"`
	LastFetchIP string     `json:"lastFetchIp"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`

	// IPv6Proxy (v0.29, 「我的网络有 IPv6」): Clash and Shadowrocket take
	// all IPv6 into the TUN and through the rules, for a network that
	// really has IPv6 (off: IPv6 stays outside the TUN, see
	// subscribe.Profile.IPv6Proxy).
	IPv6Proxy bool `json:"ipv6Proxy"`

	// server-side only
	TokenSealed   []byte `json:"-"`
	TokenHash     string `json:"-"`
	SecretsSealed []byte `json:"-"`
}

// Active reports whether s may connect (enabled, not paused, not expired at now).
func (s Subscriber) Active(now time.Time) bool {
	if !s.Enabled || s.PausedReason != "" {
		return false
	}
	return s.ExpiresAt == nil || now.Before(*s.ExpiresAt)
}

// NodePick is one chosen node of 我的服务器 (Subscriber.Picks, v0.31).
type NodePick struct {
	NodeID   int64
	ServerID int64 // nodes.server_id
	RelayID  int64 // nodes.relay_id; 0 = direct (a 「· 直连」 node, or an exit without relay)
}

// NodeScope reports 选择节点 (v0.31): s gets exactly NodeIDs.
func (s Subscriber) NodeScope() bool { return !s.AllServers && s.PickNodes }

// UsesServer reports whether s may use server id (选择节点: some chosen
// node is on it).
func (s Subscriber) UsesServer(id int64) bool {
	if s.AllServers {
		return true
	}
	if s.NodeScope() {
		for _, p := range s.Picks {
			if p.ServerID == id {
				return true
			}
		}
		return false
	}
	for _, x := range s.ServerIDs {
		if x == id {
			return true
		}
	}
	return false
}

// UsesVia reports whether s needs relay rl to reach exit server exit: in
// 选择节点 some chosen node of exit goes through rl; otherwise
// UsesServer(exit) (callers only ask for exits that use rl).
func (s Subscriber) UsesVia(exit, rl int64) bool {
	if !s.NodeScope() {
		return s.UsesServer(exit)
	}
	for _, p := range s.Picks {
		if p.ServerID == exit && p.RelayID == rl {
			return true
		}
	}
	return false
}

// PicksNode reports whether s gets node id: in 选择节点 id is chosen (0
// never is); otherwise true.
func (s Subscriber) PicksNode(id int64) bool {
	if !s.NodeScope() {
		return true
	}
	if id == 0 {
		return false
	}
	for _, x := range s.NodeIDs {
		if x == id {
			return true
		}
	}
	return false
}

// RuleProfile is a set of subscription rules.
type RuleProfile struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	InheritGlobal bool   `json:"inheritGlobal"`
	// ExcludeGlobal (v0.11): global rule ids this profile skips.
	ExcludeGlobal []int64       `json:"excludeGlobal"`
	FinalTarget   string        `json:"finalTarget"` // "" = external MATCH, then proxy
	Rules         []ProfileRule `json:"rules"`
	// GeoIPNoResolve (v0.19): GEOIP rules are rendered with no-resolve
	// (Clash / Shadowrocket) so clients do not resolve every unmatched
	// domain locally just to test GEOIP (DNS leak). Default off for
	// existing profiles; the UI defaults new profiles to on.
	GeoIPNoResolve bool `json:"geoipNoResolve"`
	// Groups (v0.17): the profile's custom proxy groups (自定义分组), in
	// the order the clients show them (after 节点选择 / 自动选择). Always
	// an array in JSON.
	Groups    []ProfileGroup `json:"groups"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	// v0.32 设备专用: OwnerDeviceID is the device this private copy belongs
	// to (nil = shared: subscribers and any device may use it).
	// OwnerDeviceName is read-only (join). CopiedFromID is the shared
	// profile it was copied from (nil = not a copy, or it was deleted);
	// CopiedFromName its current name, or its last name once it is gone;
	// CopiedAt the last (re)copy. All read-only for clients.
	OwnerDeviceID   *int64     `json:"ownerDeviceId"`
	OwnerDeviceName string     `json:"ownerDeviceName,omitempty"`
	CopiedFromID    *int64     `json:"copiedFromId"`
	CopiedFromName  string     `json:"copiedFromName,omitempty"`
	CopiedAt        *time.Time `json:"copiedAt,omitempty"`
}

// Private (v0.32) reports whether p is a device's private copy (设备专用).
func (p RuleProfile) Private() bool { return p.OwnerDeviceID != nil }

// Custom group kinds (v0.17).
const (
	GroupKindSelect      = "select"       // 手动选择
	GroupKindURLTest     = "url-test"     // 自动测速（选延迟最低）
	GroupKindFallback    = "fallback"     // 故障转移（按顺序用第一个能用的）
	GroupKindLoadBalance = "load-balance" // 负载均衡（分散到多个节点）
)

// ProfileGroup (v0.17) is a custom proxy group of a rule profile (自定义分组).
type ProfileGroup struct {
	ID   int64  `json:"id"`   // stable within the profile (>0); rules point at "group:<id>"
	Name string `json:"name"` // shown in the clients
	Kind string `json:"kind"` // select | url-test | fallback | load-balance
	// Members are the explicit members, in order: proxy auto direct block
	// server:<id> node:<id> ext:<id> group:<id>.
	Members []string `json:"members"`
	// 按名字自动加入: every node the subscriber receives whose name contains
	// one of Include (case-insensitive substring; empty = none auto-added)
	// and none of Exclude is appended after Members (deduped, in profile
	// proxy order).
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}

// ProfileRule is one subscription rule (Target: proxy auto direct block
// drop server:<id> ext:<id> group:<id>).
type ProfileRule struct {
	ID      int64     `json:"id"`
	Enabled bool      `json:"enabled"`
	Match   RuleMatch `json:"match"`
	Target  string    `json:"target"`
	Note    string    `json:"note"`
}

// SubUserinfo is a subscription-userinfo header.
type SubUserinfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// ExternalSub is a third-party subscription refreshed periodically.
type ExternalSub struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	URLHint     string          `json:"urlHint"` // masked URL for display
	UA          string          `json:"ua"`      // "" = Settings.SubscriptionUA
	IntervalMin int             `json:"intervalMin"`
	Enabled     bool            `json:"enabled"`
	Position    int             `json:"position"`
	ImportRules bool            `json:"importRules"`
	ApplyLocal  bool            `json:"applyLocal"` // its rules also route local devices (external layer)
	FinalGroup  string          `json:"finalGroup"` // its MATCH policy (their group name)
	LastFetchAt *time.Time      `json:"lastFetchAt"`
	LastOKAt    *time.Time      `json:"lastOkAt"`
	LastError   string          `json:"lastError"`
	LastResult  json.RawMessage `json:"lastResult"` // {"added":n,"updated":n,"removed":n,"disabled":n,"rules":n,"warnings":n}
	Userinfo    *SubUserinfo    `json:"userinfo"`
	NodeCount   int             `json:"nodeCount"`
	RuleCount   int             `json:"ruleCount"`
	WarnCount   int             `json:"warnCount"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`

	// FetchServerID (下载订阅经由): download the subscription and its rule
	// providers through this server's SSH login (nil = directly).
	FetchServerID *int64 `json:"fetchServerId"`
	// NodesRelayID (节点经由中转机): every node of the subscription uses
	// this relay (nodes.relay_id; nil = the nodes connect directly).
	NodesRelayID *int64 `json:"nodesRelayId"`

	// server-side only
	URLSealed []byte `json:"-"`
}

// ExtGroup maps one of their policy groups to our target.
type ExtGroup struct {
	Name   string `json:"name"`
	Target string `json:"target"` // direct block drop proxy auto server:<id> ext:<id>
	Auto   bool   `json:"auto"`   // still the automatic default (refresh may re-guess it)
	Hint   string `json:"hint"`   // e.g. "成员全是 DIRECT"
}

// ExtRule is one imported rule: the original line and its conversion.
type ExtRule struct {
	ID       int64      `json:"id"`
	Position int        `json:"position"`
	Raw      string     `json:"raw"`
	Match    *RuleMatch `json:"match"` // nil = skipped
	Group    string     `json:"group"` // their policy
	Warning  string     `json:"warning"`
}

// ExtRuleProvider is one of their rule-providers.
type ExtRuleProvider struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Behavior string `json:"behavior"` // domain | ipcidr | classical
	Format   string `json:"format"`   // yaml | text | mrs
	Path     string `json:"path,omitempty"`
	Interval int    `json:"interval,omitempty"`
}

// ExtNode is one parsed node of a refresh.
type ExtNode struct {
	Key       string
	Name      string
	Outbound  json.RawMessage
	ShareLink string
}

// ExtRefresh is what one successful refresh stores.
type ExtRefresh struct {
	Nodes      []ExtNode
	Rules      []ExtRule
	Groups     []ExtGroup // automatic guesses; user-set targets are kept
	Providers  []ExtRuleProvider
	FinalGroup string
	Userinfo   *SubUserinfo
}

// ExtRefreshResult counts what a refresh changed.
type ExtRefreshResult struct {
	Added    int `json:"added"`
	Updated  int `json:"updated"`
	Removed  int `json:"removed"`
	Disabled int `json:"disabled"` // vanished but referenced
	Rules    int `json:"rules"`
	Warnings int `json:"warnings"`
}

// UsagePoint is one bucket of a usage series.
type UsagePoint struct {
	At    time.Time `json:"at"`
	Key   int64     `json:"key"` // subscriber id (0 = 本机) or server id
	Up    int64     `json:"up"`
	Down  int64     `json:"down"`
	Conns int64     `json:"conns"`
	IPs   int       `json:"ips"`
}

// ServerTrafficPoint is one bucket of interface traffic.
type ServerTrafficPoint struct {
	At       time.Time `json:"at"`
	ServerID int64     `json:"serverId"`
	RX       int64     `json:"rx"`
	TX       int64     `json:"tx"`
}

// FetchLog is one subscription fetch.
type FetchLog struct {
	ID           int64     `json:"id"`
	SubscriberID int64     `json:"subscriberId"`
	At           time.Time `json:"at"`
	IP           string    `json:"ip"`
	UA           string    `json:"ua"`
	Target       string    `json:"target"`
	Status       int       `json:"status"`
}

// Alert levels.
const (
	AlertInfo = "info"
	AlertWarn = "warn"
	AlertCrit = "crit"
)

// Alert is one reminder on the usage workbench.
type Alert struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"` // quota_near quota_used expire_near expired sharing server_quota agent_stale cert_expiring ext_failed ext_low server_expiring (v0.11) host_quota (v0.16) push_failed sub_relay_blocked (v0.28) sub_fwd_blocked (v0.29) connlog_paused (v0.32)
	Ref        string     `json:"ref"`  // "subscriber:3", "server:2", "ext:1", "host"
	Level      string     `json:"level"`
	Message    string     `json:"message"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	ResolvedAt *time.Time `json:"resolvedAt"`
}
