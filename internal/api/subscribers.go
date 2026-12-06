package api

// v0.10 订阅用户 (docs/plan-servers-subscriptions.md §5): subscribers,
// their per-server credentials, the server options of a deploy and the
// automatic redeploys after changes.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
	"switchyard/internal/subscribe"
)

const (
	aadSubToken = "switchyard-subscriber-token"
	maxSubName  = 64
	maxSubNote  = 500
)

func aadSubSecrets(id int64) string { return "switchyard-subscriber:" + strconv.FormatInt(id, 10) }

// newSubToken returns a 32-byte random token (base64url) and its hash.
func newSubToken() (string, string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, tokenHash(t)
}

func tokenHash(t string) string {
	s := sha256.Sum256([]byte("switchyard-sub:" + t))
	return hex.EncodeToString(s[:])
}

func (s *Server) subToken(x model.Subscriber) string {
	b, err := s.sealer.OpenBytes(aadSubToken, x.TokenSealed)
	if err != nil {
		return ""
	}
	return string(b)
}

// storedCreds opens the saved credentials of x (never generates).
func (s *Server) storedCreds(x model.Subscriber) map[string]model.InboundSecret {
	creds := map[string]model.InboundSecret{}
	if len(x.SecretsSealed) > 0 {
		if b, err := s.sealer.OpenBytes(aadSubSecrets(x.ID), x.SecretsSealed); err == nil {
			_ = json.Unmarshal(b, &creds)
		}
	}
	return creds
}

// subCreds opens the credentials of x, fills missing ones for every server
// and, when persist, saves them if they changed.
func (s *Server) subCreds(ctx context.Context, x model.Subscriber, servers []model.Relay, persist bool) (map[string]model.InboundSecret, error) {
	creds := map[string]model.InboundSecret{}
	if len(x.SecretsSealed) > 0 {
		b, err := s.sealer.OpenBytes(aadSubSecrets(x.ID), x.SecretsSealed)
		if err == nil {
			_ = json.Unmarshal(b, &creds)
		}
	}
	if relay.EnsureUserSecrets(creds, relay.SubscriberUserName(x.ID), servers) && persist {
		b, _ := json.Marshal(creds)
		sealed, err := s.sealer.SealBytes(aadSubSecrets(x.ID), b)
		if err != nil {
			return nil, err
		}
		if err := s.st.SetSubscriberSecrets(ctx, x.ID, sealed); err != nil {
			return nil, err
		}
	}
	return creds, nil
}

// serverOptions computes the users and statistics switch of server rl.
// persist=false never writes (views): missing credentials simply make the
// result differ from what a deploy would put there.
func (s *Server) serverOptionsP(ctx context.Context, rl model.Relay, persist bool) (relay.ServerOptions, error) {
	var opts relay.ServerOptions
	hop, err := s.hopUsers(ctx, rl, persist)
	if err != nil {
		return opts, err
	}
	opts.Hop = hop
	if opts.Fwd, err = s.hopForwards(ctx, rl); err != nil {
		return opts, err
	}
	if !rl.IsExit() {
		return opts, nil
	}
	extras, err := s.st.GetServerExtras(ctx)
	if err != nil {
		return opts, err
	}
	e, ok := extras[rl.ID]
	if !ok {
		e = store.DefaultServerExtras()
	}
	if e.StatsEnabled {
		if e.StatsSecret == "" && persist {
			e.StatsSecret = relay.NewStatsSecret()
			if err := s.st.SetServerExtras(ctx, rl.ID, e); err != nil {
				return opts, err
			}
		}
		opts.StatsSecret = e.StatsSecret
		if opts.StatsSecret == "" {
			opts.StatsSecret = "pending"
		}
	}
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		return opts, err
	}
	servers, err := s.st.ListRelays(ctx)
	if err != nil {
		return opts, err
	}
	now := s.now()
	m := map[int64]map[string]model.InboundSecret{}
	for _, x := range subs {
		if !x.Active(now) || !x.UsesServer(rl.ID) {
			continue
		}
		c, err := s.subCreds(ctx, x, servers, persist)
		if err != nil {
			return opts, err
		}
		m[x.ID] = c
	}
	opts.Users = relay.ServerUsersFor(rl, m)
	return opts, nil
}

// hopUsers are the subscribers on the 订阅中转 of rl: those who may use an
// exit server whose nodes go through rl (its relay or an extra relay).
func (s *Server) hopUsers(ctx context.Context, rl model.Relay, persist bool) ([]relay.HopUser, error) {
	if !rl.RoleRelay {
		return nil, nil
	}
	servers, err := s.st.ListRelays(ctx)
	if err != nil {
		return nil, err
	}
	dests := map[int64][]relay.HopDest{}
	for _, r := range servers {
		if r.UsesRelay(rl.ID) && r.ID != rl.ID && r.Enabled && r.DeployedAt != nil {
			dests[r.ID] = relay.HopDests(r)
		}
	}
	if len(dests) == 0 {
		return nil, nil
	}
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []relay.HopUser
	for _, x := range subs {
		if !x.Active(now) {
			continue
		}
		u := relay.HopUser{Name: relay.HopUserName(x.ID)}
		for _, r := range servers { // in id order
			if x.UsesVia(r.ID, rl.ID) {
				u.Dests = append(u.Dests, dests[r.ID]...)
			}
		}
		if len(u.Dests) == 0 {
			continue
		}
		c, err := s.subCreds(ctx, x, servers, persist)
		if err != nil {
			return nil, err
		}
		u.Key = c[relay.CredKey(rl.ID, relay.SubHopKey)].Password
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b relay.HopUser) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// hopForwards are the 转发端口 rl needs, with the ports of its last deploy
// (or of the one before that left them out: SubFwdKept): one per inbound of
// every exit server whose nodes go through rl (its relay or an extra
// relay) and that an active subscriber may use.
func (s *Server) hopForwards(ctx context.Context, rl model.Relay) ([]relay.HopFwd, error) {
	if !rl.RoleRelay {
		return nil, nil
	}
	servers, err := s.st.ListRelays(ctx)
	if err != nil {
		return nil, err
	}
	var exits []model.Relay
	for _, r := range servers {
		if r.IsExit() && r.UsesRelay(rl.ID) && r.ID != rl.ID && r.Enabled && r.DeployedAt != nil {
			exits = append(exits, r)
		}
	}
	if len(exits) == 0 {
		return nil, nil
	}
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var want []relay.HopFwd
	for _, r := range exits { // in id order
		if slices.ContainsFunc(subs, func(x model.Subscriber) bool { return x.Active(now) && x.UsesVia(r.ID, rl.ID) }) {
			want = append(want, relay.ExitForwards(r)...)
		}
	}
	return relay.WithFwdPorts(rl, want), nil
}

func (s *Server) serverOptions(ctx context.Context, rl model.Relay) (relay.ServerOptions, error) {
	return s.serverOptionsP(ctx, rl, true)
}

// pendingDeployOf is pendingDeploy including subscribers and statistics.
func (s *Server) pendingDeployOf(ctx context.Context, r model.Relay) bool {
	if r.IsExit() && r.DeployedHash == "" {
		return true
	}
	opts, err := s.serverOptionsP(ctx, r, false)
	if err != nil {
		return true
	}
	if r.DeployedHash == "" {
		return r.DeployedAt != nil && (len(opts.Hop) > 0 || len(opts.Fwd) > 0) // a relay deployed before there were hashes
	}
	if r.DeployedHash == relay.SpecHash(r) {
		// Deployed without subscribers; the statistics switch alone does not
		// make such a server pending.
		return len(opts.Users) > 0 || len(opts.Hop) > 0 || len(opts.Fwd) > 0
	}
	return r.DeployedHash != relay.FullHash(r, opts)
}

// ---------------------------------------------------------------------------
// views
// ---------------------------------------------------------------------------

type subscriberView struct {
	model.Subscriber
	Token       string            `json:"token"`
	URLs        map[string]string `json:"urls"` // target → URL ("auto" = by User-Agent)
	Active      bool              `json:"active"`
	PeriodUp    int64             `json:"periodUp"`
	PeriodDown  int64             `json:"periodDown"`
	ProfileName string            `json:"ruleProfileName"`
	Servers     int               `json:"serverCount"`
	// ExternalNodes: external-subscription nodes this person actually gets
	// (0 when includeExternal is off or there are none).
	ExternalNodes int `json:"externalNodeCount"`
	// ViaNodes: own nodes in this subscription that go through a relay.
	ViaNodes int `json:"viaNodeCount"`
	// ViaPending: the relays of these whose 订阅中转 is missing or outdated.
	ViaPending []string `json:"viaPending"`
	// ViaNoPort: those that are NAT machines without a free port for it.
	ViaNoPort []string `json:"viaNoPort"`
	// ViaDirect: how many of ViaNodes stay direct in a client (key: target)
	// that chains the others.
	ViaDirect map[string]int `json:"viaDirect"`
	// ViaFwdReady: how many of ViaNodes clients without chains (Quantumult X,
	// Shadowrocket, links) dial at a 转发端口 of the relay.
	ViaFwdReady int `json:"viaFwdReady"`
	// ViaFwdPending: the relays that have not got the 转发端口 of some of
	// them yet; ViaFwdNoPort: NAT machines without a free port for some.
	ViaFwdPending []string `json:"viaFwdPending"`
	ViaFwdNoPort  []string `json:"viaFwdNoPort"`
	// ViaKeepDirect (v0.29): how many of ViaNodes also come as a direct twin
	// (保留直连节点), to pick by hand. Not a fallback: no warning.
	ViaKeepDirect int `json:"viaKeepDirect"`
	// ViaKeepDirectFwd: those of ViaKeepDirect that clients without chains
	// get as well: they list a twin only next to a node at a 转发端口.
	ViaKeepDirectFwd int `json:"viaKeepDirectFwd"`
	// ViaAltNodes (额外中转): how many more nodes this person gets by way of
	// the extra relays of the exits (one per relay and node, to pick by
	// hand; not counted in ViaNodes).
	ViaAltNodes int `json:"viaAltNodes"`
	// ViaAltPending: the extra relays (none of these exits' relay) whose
	// 订阅中转 is missing or outdated: clients with chains leave their
	// nodes out until the deploy (never direct). ViaAltNoPort: NAT machines
	// (or a full 放行的端口区间) without a free port for it.
	ViaAltPending []string `json:"viaAltPending"`
	ViaAltNoPort  []string `json:"viaAltNoPort"`
	// ViaAltFwdMissing: the extra relays without the 转发端口 of some of
	// those yet (clients without chains leave them out until the deploy);
	// ViaAltFwdNoPort: those without a free port for some (a deploy alone
	// does not help).
	ViaAltFwdMissing []string `json:"viaAltFwdMissing"`
	ViaAltFwdNoPort  []string `json:"viaAltFwdNoPort"`
}

// subBase is the public base URL of the subscription port.
func (s *Server) subBase(st model.Settings, r *http.Request) string {
	if st.SubscriptionBaseURL != "" {
		return strings.TrimRight(st.SubscriptionBaseURL, "/")
	}
	host := st.PublicHost
	if host == "" && r != nil {
		host = r.Host
		if h, _, ok := strings.Cut(host, ":"); ok && !strings.Contains(host, "]") {
			host = h
		}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	port := s.subPort
	if port == 0 {
		port = defaultSubPort
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

func subURLs(base, token string) map[string]string {
	u := map[string]string{"auto": base + "/sub/" + token}
	for _, t := range subscribe.Targets {
		u[t] = base + "/sub/" + token + "/" + t
	}
	return u
}

func (s *Server) subscriberViews(ctx context.Context, r *http.Request, subs []model.Subscriber) ([]subscriberView, error) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := s.st.ListRuleProfiles(ctx)
	if err != nil {
		return nil, err
	}
	pname := map[int64]string{}
	for _, p := range profiles {
		pname[p.ID] = p.Name
	}
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return nil, err
	}
	extNodes, err := s.deliverableExtNodeCount(ctx)
	if err != nil {
		return nil, err
	}
	// v0.31 选择节点: the generated node of (server, inbound, route); route
	// 0 = the node, -1 = its 「· 直连」 node, a relay id = its 「· 经 X」 node
	type genKey struct {
		server int64
		key    string
		route  int64
	}
	gen := map[genKey]int64{}
	if slices.ContainsFunc(subs, model.Subscriber.NodeScope) {
		nodes, err := s.st.ListNodes(ctx)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if n.ServerID == nil {
				continue
			}
			k := genKey{*n.ServerID, n.ServerInbound, 0}
			switch {
			case n.DirectTwin:
				k.route = -1
			case n.ViaTwin:
				if n.RelayID == nil {
					continue
				}
				k.route = *n.RelayID
			}
			gen[k] = n.ID
		}
	}
	pending, noPort := map[int64]string{}, map[int64]string{}
	byID, relayPending := map[int64]model.Relay{}, map[int64]bool{}
	for _, rl := range rls {
		byID[rl.ID] = rl
		relayPending[rl.ID] = s.hopPending(ctx, rl)
		if s.hopNoPort(ctx, rl) {
			noPort[rl.ID] = rl.Name
		} else if rl.RoleRelay && (!relay.HopReady(rl) || s.hopPending(ctx, rl)) {
			pending[rl.ID] = rl.Name
		}
	}
	base := s.subBase(st, r)
	out := make([]subscriberView, 0, len(subs))
	for _, x := range subs {
		v := subscriberView{Subscriber: x, Active: x.Active(s.now()), ViaPending: []string{}, ViaNoPort: []string{}, ViaDirect: map[string]int{},
			ViaFwdPending: []string{}, ViaFwdNoPort: []string{},
			ViaAltPending: []string{}, ViaAltNoPort: []string{}, ViaAltFwdMissing: []string{}, ViaAltFwdNoPort: []string{}}
		v.Token = s.subToken(x)
		if v.Token != "" {
			v.URLs = subURLs(base, v.Token)
		}
		v.PeriodUp, v.PeriodDown, _ = s.st.SubscriberPeriodUsage(ctx, x.ID, x.PeriodStart)
		if x.RuleProfileID != nil {
			v.ProfileName = pname[*x.RuleProfileID]
		}
		picked := func(server int64, key string, route int64) bool {
			return !x.NodeScope() || x.PicksNode(gen[genKey{server, key, route}])
		}
		for _, rl := range rls {
			if rl.IsExit() && x.UsesServer(rl.ID) {
				v.Servers++
				if rl.ViaRelayID == nil || !rl.Enabled || rl.DeployedAt == nil {
					continue
				}
				n := v.ViaNodes
				via := byID[*rl.ViaRelayID]
				addName := func(l *[]string) {
					if !slices.Contains(*l, via.Name) {
						*l = append(*l, via.Name)
					}
				}
				for _, sp := range rl.Inbounds {
					if !relay.MultiUser(sp) || !picked(rl.ID, sp.Key, 0) {
						continue
					}
					v.ViaNodes++
					keepDirect := rl.KeepDirect && picked(rl.ID, sp.Key, -1)
					if keepDirect {
						v.ViaKeepDirect++
					}
					want := relay.HopFwd{Exit: rl.ID, Key: sp.Key, Host: strings.ToLower(rl.DialAddress()), DestPort: rl.PublicPort(sp.Port)}
					_, _, fwd := relay.FwdEndpoint(via, want)
					switch {
					case fwd:
						v.ViaFwdReady++
						if keepDirect {
							v.ViaKeepDirectFwd++
						}
					case sp.Protocol == "shadowtls": // no client without chains has it
					case !v.Active: // forwards are for active subscribers: it comes back (with its port) with them
					case relay.FwdNoPort(via, want) && !relayPending[via.ID]:
						addName(&v.ViaFwdNoPort)
					default:
						addName(&v.ViaFwdPending)
					}
					for _, t := range []string{subscribe.TargetClash, subscribe.TargetSingBox} {
						if !fwd && subscribe.LooksUpItself(sp.Protocol, rl.DialAddress(), t) {
							v.ViaDirect[t]++
						}
					}
				}
				addRelay := func(l *[]string, name string) {
					if name != "" && !slices.Contains(*l, name) {
						*l = append(*l, name)
					}
				}
				if v.ViaNodes != n {
					addRelay(&v.ViaPending, pending[*rl.ViaRelayID])
					addRelay(&v.ViaNoPort, noPort[*rl.ViaRelayID])
				} else if !x.NodeScope() {
					continue
				}
				// 额外中转: the same nodes once more through each of them
				// (never direct: left out where the relay is not ready)
				for _, rid := range rl.ViaExtraIDs {
					alt, ok := byID[rid]
					if !ok {
						continue
					}
					got := 0
					for _, sp := range rl.Inbounds {
						if !relay.MultiUser(sp) || !picked(rl.ID, sp.Key, rid) {
							continue
						}
						got++
						v.ViaAltNodes++
						want := relay.HopFwd{Exit: rl.ID, Key: sp.Key, Host: strings.ToLower(rl.DialAddress()), DestPort: rl.PublicPort(sp.Port)}
						_, _, fwd := relay.FwdEndpoint(alt, want)
						switch {
						case fwd, !v.Active, sp.Protocol == "shadowtls":
						case relay.FwdNoPort(alt, want) && !relayPending[rid]:
							addRelay(&v.ViaAltFwdNoPort, alt.Name)
						default:
							addRelay(&v.ViaAltFwdMissing, alt.Name)
						}
					}
					if got == 0 {
						continue
					}
					// apart from ViaPending / ViaNoPort: those nodes go
					// direct, these are left out
					addRelay(&v.ViaAltPending, pending[rid])
					addRelay(&v.ViaAltNoPort, noPort[rid])
				}
			}
		}
		// a relay that is the relay of one exit and an extra one of another
		// is told about once, as the relay
		v.ViaAltPending = without(v.ViaAltPending, v.ViaPending, v.ViaNoPort)
		v.ViaAltNoPort = without(v.ViaAltNoPort, v.ViaPending, v.ViaNoPort)
		v.ViaAltFwdMissing = without(v.ViaAltFwdMissing, v.ViaFwdPending, v.ViaFwdNoPort)
		v.ViaAltFwdNoPort = without(v.ViaAltFwdNoPort, v.ViaFwdPending, v.ViaFwdNoPort)
		if x.IncludeExternal {
			v.ExternalNodes = extNodes
		}
		out = append(out, v)
	}
	return out, nil
}

// without is l without the names in the others (never nil).
func without(l []string, others ...[]string) []string {
	out := []string{}
	for _, n := range l {
		if !slices.ContainsFunc(others, func(o []string) bool { return slices.Contains(o, n) }) {
			out = append(out, n)
		}
	}
	return out
}

// deliverableExtNodeCount counts the external nodes buildProfile hands to a
// subscriber with includeExternal (enabled subscriptions only).
func (s *Server) deliverableExtNodeCount(ctx context.Context) (int, error) {
	exts, err := s.st.ListExternalSubs(ctx)
	if err != nil {
		return 0, err
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range exts {
		if !e.Enabled {
			continue
		}
		for _, x := range nodes {
			if deliverableExtNode(x, e.ID) {
				n++
			}
		}
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// handlers
// ---------------------------------------------------------------------------

type subscriberBody struct {
	Name            *string  `json:"name"`
	Note            *string  `json:"note"`
	RuleProfileID   *int64   `json:"ruleProfileId"` // 0 = none
	Enabled         *bool    `json:"enabled"`
	ExpiresAt       *string  `json:"expiresAt"` // RFC3339 or "" = never
	QuotaBytes      *int64   `json:"quotaBytes"`
	QuotaResetDay   *int     `json:"quotaResetDay"`
	IncludeExternal *bool    `json:"includeExternal"`
	AllServers      *bool    `json:"allServers"`
	ServerIDs       *[]int64 `json:"serverIds"`
	IPv6Proxy       *bool    `json:"ipv6Proxy"`
	// v0.31 选择节点: allServers:true wins; otherwise pickNodes chooses
	// between nodeIds and serverIds. Absent fields keep their stored values.
	PickNodes *bool    `json:"pickNodes"`
	NodeIDs   *[]int64 `json:"nodeIds"`
}

func (b subscriberBody) apply(x *model.Subscriber) []string {
	var p []string
	if b.Name != nil {
		n := strings.TrimSpace(*b.Name)
		if n == "" || utf8.RuneCountInString(n) > maxSubName || strings.ContainsAny(n, "\r\n\t") {
			p = append(p, fmt.Sprintf("名称不能为空，最多 %d 个字符", maxSubName))
		}
		x.Name = n
	}
	if b.Note != nil {
		if utf8.RuneCountInString(*b.Note) > maxSubNote {
			p = append(p, fmt.Sprintf("备注最多 %d 个字符", maxSubNote))
		}
		x.Note = *b.Note
	}
	if b.RuleProfileID != nil {
		if *b.RuleProfileID <= 0 {
			x.RuleProfileID = nil
		} else {
			v := *b.RuleProfileID
			x.RuleProfileID = &v
		}
	}
	if b.Enabled != nil {
		x.Enabled = *b.Enabled
	}
	if b.ExpiresAt != nil {
		if *b.ExpiresAt == "" {
			x.ExpiresAt = nil
		} else if t, err := time.Parse(time.RFC3339, *b.ExpiresAt); err != nil {
			p = append(p, "到期时间格式不对")
		} else {
			t = t.UTC()
			x.ExpiresAt = &t
		}
	}
	if b.QuotaBytes != nil {
		if *b.QuotaBytes < 0 || *b.QuotaBytes > 1<<60 {
			p = append(p, "流量额度无效")
		}
		x.QuotaBytes = *b.QuotaBytes
	}
	if b.QuotaResetDay != nil {
		if *b.QuotaResetDay < 0 || *b.QuotaResetDay > 28 {
			p = append(p, "重置日只能是 1-28，0 表示不重置")
		}
		x.QuotaResetDay = *b.QuotaResetDay
	}
	if b.IncludeExternal != nil {
		x.IncludeExternal = *b.IncludeExternal
	}
	if b.AllServers != nil {
		x.AllServers = *b.AllServers
	}
	if b.IPv6Proxy != nil {
		x.IPv6Proxy = *b.IPv6Proxy
	}
	if b.ServerIDs != nil { // (ignored by the store in 选择节点)
		x.ServerIDs = append([]int64{}, (*b.ServerIDs)...)
	}
	if b.PickNodes != nil {
		x.PickNodes = *b.PickNodes
	}
	if b.NodeIDs != nil {
		ids := append([]int64{}, (*b.NodeIDs)...)
		if slices.ContainsFunc(ids, func(id int64) bool { return id <= 0 }) {
			p = append(p, "节点编号无效")
		}
		slices.Sort(ids)
		x.NodeIDs = slices.Compact(ids)
	}
	if x.AllServers {
		x.PickNodes = false
	}
	if !x.NodeScope() {
		x.NodeIDs = []int64{}
	}
	return p
}

// maxSubNodes is the most nodes 选择节点 takes.
const maxSubNodes = 1000

// checkSubscriberNodes checks the chosen nodes of x (v0.31 选择节点): there
// is at least one and every one is a node of 我的服务器. Under s.mu.
//
// kept says the request left a stored node-mode choice as it was (no
// pickNodes, no nodeIds): its list may have become empty because the
// chosen nodes were removed (server deleted, 直连 off, extra relay
// removed), and that must not block other edits such as 启用/停用.
func (s *Server) checkSubscriberNodes(ctx context.Context, x *model.Subscriber, kept bool) ([]string, error) {
	if !x.NodeScope() {
		x.NodeIDs = []int64{}
		return nil, nil
	}
	switch {
	case len(x.NodeIDs) == 0 && kept:
		return nil, nil
	case len(x.NodeIDs) == 0:
		return []string{"请至少选一个节点，或者改选「全部服务器」"}, nil
	case len(x.NodeIDs) > maxSubNodes:
		return []string{fmt.Sprintf("最多选 %d 个节点", maxSubNodes)}, nil
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	gen := map[int64]bool{}
	for _, n := range nodes {
		gen[n.ID] = n.ServerID != nil
	}
	bad := 0
	for _, id := range x.NodeIDs {
		if !gen[id] {
			bad++
		}
	}
	if bad > 0 {
		return []string{fmt.Sprintf("选中的节点有 %d 个已经不在了，或者不是「我的服务器」的节点，请刷新页面后重新选择", bad)}, nil
	}
	return nil, nil
}

func (s *Server) handleListSubscribers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	v, err := s.subscriberViews(ctx, r, subs)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleGetSubscriber(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	x, err := s.st.GetSubscriber(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	v, err := s.subscriberViews(r.Context(), r, []model.Subscriber{x})
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v[0])
}

// checkSubscriberProfile (v0.32) refuses a device's private 规则方案 as a
// subscriber's. A missing one is left to the store (404).
func (s *Server) checkSubscriberProfile(ctx context.Context, id *int64) ([]string, error) {
	if id == nil {
		return nil, nil
	}
	p, err := s.st.GetRuleProfile(ctx, *id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Private() {
		return []string{fmt.Sprintf("规则方案「%s」是设备「%s」专用的，订阅用户不能用", p.Name, p.OwnerDeviceName)}, nil
	}
	return nil, nil
}

// defaultProfile returns the id of a profile to give new subscribers,
// creating 「默认（国内直连）」 when there is none.
func (s *Server) defaultProfile(ctx context.Context) (*int64, error) {
	ps, err := s.st.ListRuleProfiles(ctx)
	if err != nil {
		return nil, err
	}
	// v0.32: the first shared one (a device's private copy is not for
	// subscribers)
	for _, p := range ps {
		if !p.Private() {
			id := p.ID
			return &id, nil
		}
	}
	// v0.19: a new profile has 防 DNS 泄露 on (its GEOIP rule comes before
	// the proxy final).
	p, err := s.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "默认（国内直连）", FinalTarget: subscribe.OutProxy, GeoIPNoResolve: true,
		Rules: defaultProfileRules()})
	if err != nil {
		return nil, err
	}
	return &p.ID, nil
}

// defaultProfileRules is every built-in category in order, so each one has
// its own exit to change, then 国内 IP. 广告 is off (it can break sites), and
// so are the categories only some people need.
func defaultProfileRules() []model.ProfileRule {
	var out []model.ProfileRule
	for _, c := range model.Catalog {
		t := subscribe.OutProxy
		switch c.Suggest {
		case "direct":
			t = subscribe.OutDirect
		case "block":
			t = subscribe.OutBlock
		}
		out = append(out, model.ProfileRule{Enabled: c.Suggest != "block" && !c.Optional, Match: model.RuleMatch{RuleSet: []string{c.Name}}, Target: t, Note: c.Label})
	}
	return append(out, model.ProfileRule{Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: subscribe.OutDirect, Note: "国内 IP"})
}

func (s *Server) handleCreateSubscriber(w http.ResponseWriter, r *http.Request) {
	var b subscriberBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	x := model.Subscriber{Enabled: true, AllServers: true, QuotaResetDay: 1}
	if p := b.apply(&x); len(p) > 0 || x.Name == "" {
		if x.Name == "" && len(p) == 0 {
			p = []string{"名称不能为空"}
		}
		writeProblems(w, "订阅用户无效", p)
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	if p, err := s.checkSubscriberProfile(ctx, x.RuleProfileID); err != nil || len(p) > 0 {
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeProblems(w, "订阅用户无效", p)
		}
		return
	}
	if p, err := s.checkSubscriberNodes(ctx, &x, false); err != nil || len(p) > 0 {
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeProblems(w, "订阅用户无效", p)
		}
		return
	}
	if b.RuleProfileID == nil {
		id, err := s.defaultProfile(ctx)
		if err != nil {
			s.mu.Unlock()
			s.writeStoreErr(w, err)
			return
		}
		x.RuleProfileID = id
	}
	tok, h := newSubToken()
	sealed, err := s.sealer.SealBytes(aadSubToken, []byte(tok))
	if err != nil {
		s.mu.Unlock()
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	x.TokenSealed, x.TokenHash = sealed, h
	x.PeriodStart = s.now().UTC()
	saved, err := s.st.SaveSubscriber(ctx, x)
	if err == nil {
		var rls []model.Relay
		if rls, err = s.st.ListRelays(ctx); err == nil {
			_, err = s.subCreds(ctx, saved, rls, true)
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.pushServers("新增订阅用户 " + saved.Name)
	v, _ := s.subscriberViews(ctx, r, []model.Subscriber{saved})
	writeJSON(w, http.StatusCreated, v[0])
}

func (s *Server) handleUpdateSubscriber(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b subscriberBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	x, err := s.st.GetSubscriber(ctx, id)
	if err != nil {
		s.mu.Unlock()
		s.writeStoreErr(w, err)
		return
	}
	prev := x
	if p := b.apply(&x); len(p) > 0 {
		s.mu.Unlock()
		writeProblems(w, "订阅用户无效", p)
		return
	}
	kept := prev.NodeScope() && b.PickNodes == nil && b.NodeIDs == nil
	if p, err := s.checkSubscriberProfile(ctx, x.RuleProfileID); err != nil || len(p) > 0 {
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeProblems(w, "订阅用户无效", p)
		}
		return
	}
	if p, err := s.checkSubscriberNodes(ctx, &x, kept); err != nil || len(p) > 0 {
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeProblems(w, "订阅用户无效", p)
		}
		return
	}
	// lifting the limit that paused the user resumes it
	if x.PausedReason == model.PauseExpired && (x.ExpiresAt == nil || s.now().Before(*x.ExpiresAt)) {
		x.PausedReason = ""
	}
	if x.PausedReason == model.PauseQuota && (x.QuotaBytes == 0 || x.QuotaBytes > prev.QuotaBytes) {
		x.PausedReason = ""
	}
	saved, err := s.st.SaveSubscriber(ctx, x)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.pushServers("修改订阅用户 " + saved.Name)
	v, _ := s.subscriberViews(ctx, r, []model.Subscriber{saved})
	writeJSON(w, http.StatusOK, v[0])
}

func (s *Server) handleDeleteSubscriber(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	err := s.st.DeleteSubscriber(ctxNoCancel(r), id)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.pushServers("删除订阅用户")
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/subscribers/{id}/{action}: token | password | renew
func (s *Server) handleSubscriberAction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := ctxNoCancel(r)
	switch r.PathValue("action") {
	case "token":
		tok, h := newSubToken()
		sealed, err := s.sealer.SealBytes(aadSubToken, []byte(tok))
		if err == nil {
			s.mu.Lock()
			if _, err = s.st.GetSubscriber(ctx, id); err == nil {
				err = s.st.SetSubscriberToken(ctx, id, sealed, h)
			}
			s.mu.Unlock()
		}
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
	case "password":
		s.mu.Lock()
		_, err := s.st.GetSubscriber(ctx, id)
		if err == nil {
			err = s.st.SetSubscriberSecrets(ctx, id, nil)
		}
		if err == nil {
			var x model.Subscriber
			var rls []model.Relay
			if x, err = s.st.GetSubscriber(ctx, id); err == nil {
				if rls, err = s.st.ListRelays(ctx); err == nil {
					_, err = s.subCreds(ctx, x, rls, true)
				}
			}
		}
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		s.pushServers("重置订阅用户密码")
	case "renew":
		var b struct {
			Days       int   `json:"days"`       // extend expiry by n days (from max(now, expiry))
			AddBytes   int64 `json:"addBytes"`   // raise the quota
			ResetUsage bool  `json:"resetUsage"` // start a new quota period now
		}
		if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
			return
		}
		if b.Days < 0 || b.Days > 3660 || b.AddBytes < 0 {
			writeProblems(w, "续期参数无效", nil)
			return
		}
		s.mu.Lock()
		x, err := s.st.GetSubscriber(ctx, id)
		if err == nil {
			now := s.now().UTC()
			if b.Days > 0 {
				from := now
				if x.ExpiresAt != nil && x.ExpiresAt.After(now) {
					from = *x.ExpiresAt
				}
				t := from.Add(time.Duration(b.Days) * 24 * time.Hour)
				x.ExpiresAt = &t
			}
			if b.AddBytes > 0 && x.QuotaBytes > 0 {
				x.QuotaBytes += b.AddBytes
			}
			if b.ResetUsage {
				x.PeriodStart = now
			}
			x.PausedReason = ""
			_, err = s.st.SaveSubscriber(ctx, x)
			if err == nil {
				_ = s.st.ClearAlert(ctx, "quota_used", subRef(id))
				_ = s.st.ClearAlert(ctx, "expired", subRef(id))
			}
		}
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		s.pushServers("订阅用户续期")
	default:
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	x, err := s.st.GetSubscriber(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	v, _ := s.subscriberViews(ctx, r, []model.Subscriber{x})
	writeJSON(w, http.StatusOK, v[0])
}

func subRef(id int64) string { return "subscriber:" + strconv.FormatInt(id, 10) }

// GET /api/subscribers/{id}/preview?target=clash
func (s *Server) handlePreviewSubscriber(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	target := r.URL.Query().Get("target")
	if target == "" {
		target = subscribe.TargetClash
	}
	ctx := r.Context()
	x, err := s.st.GetSubscriber(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	p, err := s.buildProfile(ctx, x, s.subBase(st, r), s.subToken(x))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	body, ct, warns, err := subscribe.Render(p, target)
	if err != nil {
		writeProblems(w, err.Error(), nil)
		return
	}
	if warns == nil {
		warns = []subscribe.Warning{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"target": target, "contentType": ct, "body": string(body), "warnings": warns,
		"proxies": len(p.Proxies), "rules": len(p.Rules)})
}

// ---------------------------------------------------------------------------
// server extras (traffic quota, statistics switch)
// ---------------------------------------------------------------------------

func (s *Server) handleGetServerExtras(w http.ResponseWriter, r *http.Request) {
	ex, err := s.st.GetServerExtras(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := map[string]store.ServerExtras{}
	for id, e := range ex {
		out[strconv.FormatInt(id, 10)] = e
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutServerExtras(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		TrafficQuotaGB  *int    `json:"trafficQuotaGb"`
		TrafficResetDay *int    `json:"trafficResetDay"`
		StatsEnabled    *bool   `json:"statsEnabled"`
		TrafficMode     *string `json:"trafficMode"`
		WarnPercents    *[]int  `json:"warnPercents"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	e, ok := s.putServerExtras(ctx, w, id, b.TrafficQuotaGB, b.TrafficResetDay, b.StatsEnabled, b.TrafficMode, b.WarnPercents)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, e)
	// v0.16: reflect the change in the server_quota alert right away.
	go s.evaluateQuotas(ctx)
}

// putServerExtras validates and saves the extras of server id under s.mu
// (released before returning). It writes the error response itself.
func (s *Server) putServerExtras(ctx context.Context, w http.ResponseWriter, id int64, quota, resetDay *int, stats *bool, mode *string, pcts *[]int) (store.ServerExtras, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.st.GetRelay(ctx, id); err != nil {
		s.writeStoreErr(w, err)
		return store.ServerExtras{}, false
	}
	all, err := s.st.GetServerExtras(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return store.ServerExtras{}, false
	}
	e := all[id]
	b := struct {
		TrafficQuotaGB, TrafficResetDay *int
		StatsEnabled                    *bool
	}{quota, resetDay, stats}
	if b.TrafficQuotaGB != nil {
		if *b.TrafficQuotaGB < 0 || *b.TrafficQuotaGB > 1<<20 {
			writeProblems(w, "流量额度无效", nil)
			return store.ServerExtras{}, false
		}
		e.TrafficQuotaGB = *b.TrafficQuotaGB
	}
	if b.TrafficResetDay != nil {
		if *b.TrafficResetDay < 1 || *b.TrafficResetDay > 28 {
			writeProblems(w, "重置日只能是 1-28", nil)
			return store.ServerExtras{}, false
		}
		e.TrafficResetDay = *b.TrafficResetDay
	}
	if b.StatsEnabled != nil {
		e.StatsEnabled = *b.StatsEnabled
	}
	if e.TrafficResetDay == 0 {
		e.TrafficResetDay = 1
	}
	m, p := e.TrafficMode, e.WarnPercents
	if mode != nil {
		m = *mode
	}
	if pcts != nil {
		p = *pcts
	}
	sorted, problem := validateQuotaFields(m, p)
	if problem != "" {
		writeProblems(w, problem, nil)
		return store.ServerExtras{}, false
	}
	e.TrafficMode, e.WarnPercents = m, sorted
	if err := s.st.SetServerExtras(ctx, id, e); err != nil {
		s.writeStoreErr(w, err)
		return store.ServerExtras{}, false
	}
	return e, true
}
