package api

// 待处理请求: putting a site into a rule. Every apply can interrupt running
// connections, so the page collects decisions and sends them together, first
// as a dry run.

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/reqlog"
	"switchyard/internal/store"
)

const (
	noteRequests      = "待处理请求"     // at the end: sites no rule matched
	noteRequestsFirst = "待处理请求（优先）" // at the top: sites another rule decided
	noteSupplement    = "补充："       // + category, directly before its rule
	maxRequestItems   = 100
	maxRequestProbes  = 3

	otherDevices = "其他设备" // LAN clients that are no device

	scopeDevice  = "device"
	scopeProfile = "profile"
	scopeGlobal  = "global"
)

// requestItem is one decision.
type requestItem struct {
	DeviceID int64  `json:"deviceId"` // who asked (0 = 其他设备)
	Kind     string `json:"kind"`
	Host     string `json:"host"`
	// Exact: only Host itself, not its subdomains.
	Exact bool   `json:"exact"`
	Scope string `json:"scope"` // device | profile | global
	// Category (a built-in category the scope has a rule for): the site goes
	// where that rule sends it. Else Target: an exit, in the profile scope a
	// subscription target.
	Category string `json:"category"`
	Target   string `json:"target"`
}

func (it requestItem) isIP() bool {
	_, err := netip.ParseAddr(it.Host)
	return err == nil
}

// covers: the rule made for it matches host.
func (it requestItem) covers(host string) bool {
	return host == it.Host || !it.Exact && !it.isIP() && strings.HasSuffix(host, "."+it.Host)
}

// values returns the list of m the item belongs to, and its value.
func (it requestItem) values(m *model.RuleMatch) (*[]string, string) {
	switch a, err := netip.ParseAddr(it.Host); {
	case err == nil:
		return &m.IPCIDR, netip.PrefixFrom(a, a.BitLen()).String()
	case it.Exact:
		return &m.Domain, it.Host
	}
	return &m.DomainSuffix, it.Host
}

// within: m already covers everything the item is about.
func (it requestItem) within(m model.RuleMatch) bool {
	return slices.ContainsFunc(m.DomainSuffix, func(d string) bool { return it.Host == d || strings.HasSuffix(it.Host, "."+d) })
}

// wider: the item covers a name of m.
func (it requestItem) wider(m model.RuleMatch) bool {
	return !it.Exact && slices.ContainsFunc(slices.Concat(m.Domain, m.DomainSuffix), it.covers)
}

// siteList is one rule list while decisions are put into it. The rules of a
// profile are handled as model.Rule with the target as Outbound.
type siteList struct {
	scope   string
	id      int64
	name    string
	rules   []model.Rule
	profile *model.RuleProfile
	// who it affects
	devices     []string
	subscribers int
	// skips: who opted out of a global rule (by id)
	skips map[int64]string
}

// requestDeviceModel returns the device that asked. 其他设备 only have the
// global rules.
func requestDeviceModel(devs []model.Device, st model.Settings, id int64) (model.Device, bool) {
	if id == 0 {
		return model.Device{Name: otherDevices, Enabled: true, Access: model.AccessGateway, InheritGlobalRules: true, DefaultOutbound: st.Gateway.UnknownOutbound}, true
	}
	i := slices.IndexFunc(devs, func(d model.Device) bool { return d.ID == id })
	if i < 0 {
		return model.Device{}, false
	}
	return devs[i], true
}

// ruleState is what decisions are made on.
type ruleState struct {
	devs     []model.Device
	subs     []model.Subscriber
	profiles []model.RuleProfile
	nodes    []model.Node
	global   []model.Rule
	st       model.Settings
}

func (s *Server) loadRuleState(ctx context.Context) (x ruleState, err error) {
	if x.devs, err = s.st.ListDevices(ctx); err != nil {
		return x, err
	}
	if x.subs, err = s.st.ListSubscribers(ctx); err != nil {
		return x, err
	}
	if x.profiles, err = s.st.ListRuleProfiles(ctx); err != nil {
		return x, err
	}
	if x.nodes, x.global, err = s.layerInputs(ctx); err != nil {
		return x, err
	}
	x.st, err = s.st.GetSettings(ctx)
	return x, err
}

// list returns the rule list of a scope as device d sees it, nil when d has
// none.
func (x *ruleState) list(scope string, d model.Device) *siteList {
	l := &siteList{scope: scope, devices: []string{}}
	switch {
	case scope == scopeDevice && d.ID != 0:
		l.id, l.name, l.rules = d.ID, d.Name, slices.Clone(d.Rules)
		l.devices = append(l.devices, d.Name)
	case scope == scopeProfile && d.Profile != nil:
		l.id, l.name, l.profile = d.Profile.ID, d.Profile.Name, d.Profile
		for _, r := range d.Profile.Rules {
			l.rules = append(l.rules, model.Rule{ID: r.ID, Enabled: r.Enabled, Match: r.Match, Outbound: model.OutboundRef(r.Target), Note: r.Note})
		}
		for _, o := range x.devs {
			if o.RuleProfileID != nil && *o.RuleProfileID == l.id {
				l.devices = append(l.devices, o.Name)
			}
		}
		for _, u := range x.subs {
			if u.RuleProfileID != nil && *u.RuleProfileID == l.id {
				l.subscribers++
			}
		}
	case scope == scopeGlobal && d.InheritGlobalRules:
		l.rules, l.skips = slices.Clone(x.global), map[int64]string{}
		for _, o := range x.devs {
			for _, id := range o.ExcludedGlobalRules {
				l.skips[id] += fmt.Sprintf("d%d ", o.ID)
			}
		}
		for _, p := range x.profiles {
			for _, id := range p.ExcludeGlobal {
				l.skips[id] += fmt.Sprintf("p%d ", p.ID)
			}
		}
		for _, o := range x.devs {
			if o.InheritGlobalRules {
				l.devices = append(l.devices, o.Name)
			}
		}
		if g := x.st.Gateway; g.Enabled && g.UnknownPolicy != model.UnknownBlock {
			l.devices = append(l.devices, otherDevices)
		}
		for _, u := range x.subs {
			if u.RuleProfileID != nil && slices.ContainsFunc(x.profiles, func(p model.RuleProfile) bool { return p.ID == *u.RuleProfileID && p.InheritGlobal }) {
				l.subscribers++
			}
		}
	default:
		return nil
	}
	return l
}

func (l *siteList) title() string {
	switch l.scope {
	case scopeDevice:
		return "设备 " + l.name
	case scopeProfile:
		if l.profile != nil && l.profile.Private() { // v0.32
			return "设备专用规则方案 " + l.name
		}
		return "规则方案 " + l.name
	}
	return "全局规则"
}

// profileRules converts the list of a profile back.
func (l *siteList) profileRules() []model.ProfileRule {
	out := make([]model.ProfileRule, 0, len(l.rules))
	for _, r := range l.rules {
		out = append(out, model.ProfileRule{ID: r.ID, Enabled: r.Enabled, Match: r.Match, Target: string(r.Outbound), Note: r.Note})
	}
	return out
}

// categoryRule finds the enabled rule that is only about categories or rule
// sets, name among them.
func categoryRule(rules []model.Rule, name string) int {
	return slices.IndexFunc(rules, func(r model.Rule) bool {
		m := r.Match
		m.RuleSet = nil
		return r.Enabled && !m.Invert && m.IsEmpty() && slices.Contains(r.Match.RuleSet, name)
	})
}

// onlySites: the rule has nothing but the kind of values the item has.
func onlySites(r model.Rule, it requestItem) bool {
	m := r.Match
	if m.Invert {
		return false
	}
	if it.isIP() {
		m.IPCIDR = nil
	} else {
		m.Domain, m.DomainSuffix = nil, nil
	}
	return m.IsEmpty()
}

func ownNote(n string) bool {
	return n == noteRequests || n == noteRequestsFirst || strings.HasPrefix(n, noteSupplement)
}

// blockedOnPurpose: the user chose to block host on this page.
func blockedOnPurpose(d model.Device, global []model.Rule, host string) bool {
	in := func(note string, out string, m model.RuleMatch) bool {
		if !ownNote(note) || out != string(model.OutboundBlock) && out != string(model.OutboundDrop) {
			return false
		}
		if a, err := netip.ParseAddr(host); err == nil {
			return slices.Contains(m.IPCIDR, netip.PrefixFrom(a, a.BitLen()).String())
		}
		return slices.Contains(m.Domain, host) || requestItem{Host: host}.within(m)
	}
	rules := d.Rules
	if d.InheritGlobalRules {
		rules = slices.Concat(rules, global)
	}
	return slices.ContainsFunc(rules, func(r model.Rule) bool { return r.Enabled && in(r.Note, string(r.Outbound), r.Match) }) ||
		d.Profile != nil && slices.ContainsFunc(d.Profile.Rules, func(r model.ProfileRule) bool { return r.Enabled && in(r.Note, r.Target, r.Match) })
}

func sameExit(a, b model.Rule) bool {
	return a.Outbound == b.Outbound && slices.Equal(a.Backups, b.Backups)
}

// origin is the stored rule whose opt-outs apply to r (0 = none yet).
func origin(r model.Rule) int64 {
	if r.ID > 0 {
		return r.ID
	}
	return r.Replaces
}

// take removes the values the item is about from r and returns them. all: also
// those of its subdomains.
func (it requestItem) take(r *model.Rule, all bool) (out model.RuleMatch) {
	vals, v := it.values(&r.Match)
	dst, _ := it.values(&out)
	cut := func(from, to *[]string, is func(string) bool) {
		var keep []string
		for _, x := range *from {
			if is(x) {
				*to = append(*to, x)
			} else {
				keep = append(keep, x)
			}
		}
		*from = keep
	}
	cut(vals, dst, func(x string) bool { return x == v })
	if all && !it.Exact && !it.isIP() {
		cut(&r.Match.Domain, &out.Domain, it.covers)
		cut(&r.Match.DomainSuffix, &out.DomainSuffix, it.covers)
	}
	return out
}

// put adds the item to the list. Among the rules made on this page a subdomain
// keeps its own exit, whichever of the two was decided first.
func (l *siteList) put(it requestItem, atEnd bool) {
	own := func(r model.Rule) bool { return ownNote(r.Note) && onlySites(r, it) }
	dropEmpty := func() {
		l.rules = slices.DeleteFunc(l.rules, func(r model.Rule) bool { return own(r) && r.Match.IsEmpty() })
	}
	nr := model.Rule{Enabled: true, Outbound: model.OutboundRef(it.Target), Note: noteRequestsFirst}
	// an earlier decision about the same site is replaced
	for i := range l.rules {
		if r := &l.rules[i]; own(*r) && !it.take(r, false).IsEmpty() && l.scope == scopeGlobal && nr.Replaces == 0 {
			nr.Replaces = origin(*r) // who opted out of it stays out
		}
	}
	dropEmpty()

	// the rules it may join are l.rules[from:to]; at is where a new one goes
	var from, to, at int
	switch {
	case it.Category != "":
		to = categoryRule(l.rules, it.Category)
		c, _ := model.CatalogByName(it.Category)
		cr := l.rules[to]
		nr.Note, nr.Outbound, nr.Backups, nr.Stage = noteSupplement+c.Label, cr.Outbound, slices.Clone(cr.Backups), cr.Stage
		at = to
	case atEnd:
		nr.Note = noteRequests
		to, at = len(l.rules), len(l.rules)
	default:
		if l.scope == scopeGlobal {
			nr.Stage = model.StagePre
		}
		for to < len(l.rules) && l.rules[to].Note == nr.Note {
			to++
		}
	}
	// before rule i in the order they are checked
	before := func(i, pos int, stage string) bool {
		if s := l.rules[i].Stage; s != stage {
			return s == model.StagePre
		}
		return i < pos
	}
	// the decision about the whole site would come first: go before that one
	for i, o := range l.rules {
		if o.Enabled && own(o) && !sameExit(o, nr) && it.within(o.Match) && before(i, to, nr.Stage) {
			nr.Note, nr.Stage, to, at = o.Note, o.Stage, i, i
			break
		}
	}
	if from = to; it.Category != "" || at == to {
		// only its direct neighbours: a rule of the user's own in between
		// must not change sides
		for from > 0 && l.rules[from-1].Note == nr.Note {
			from--
		}
	} else {
		from = 0
	}
	// decisions about subdomains that the new rule would come before: as soon
	// as one has another exit they all move in front of it, in their order
	later := func(i int) bool {
		return l.rules[i].Enabled && own(l.rules[i]) && it.wider(l.rules[i].Match) && !before(i, to, nr.Stage)
	}
	move := false
	for i := range l.rules {
		move = move || later(i) && !sameExit(l.rules[i], nr)
	}
	var moved []model.Rule
	for _, i := range slices.Concat(l.inStage(model.StagePre), l.inStage(model.StagePost)) {
		if !move || !later(i) {
			continue
		}
		r := &l.rules[i]
		m := model.Rule{Enabled: true, Match: it.take(r, true), Outbound: r.Outbound, Backups: slices.Clone(r.Backups), Note: nr.Note, Stage: nr.Stage}
		if l.scope == scopeGlobal {
			m.Replaces = origin(*r)
		}
		moved = append(moved, m)
	}
	for i := from; i < to; i++ {
		if o := l.rules[i]; own(o) && it.wider(o.Match) && (len(moved) > 0 || !sameExit(o, nr)) {
			from, at = i+1, max(at, i+1)
		}
	}
	if len(moved) == 0 {
		for i := from; i < to; i++ {
			if r := &l.rules[i]; r.Enabled && own(*r) && r.Note == nr.Note && r.Stage == nr.Stage && sameExit(*r, nr) && l.skips[origin(*r)] == l.skips[nr.Replaces] {
				vals, v := it.values(&r.Match)
				*vals = append(slices.Clone(*vals), v)
				return
			}
		}
	}
	vals, v := it.values(&nr.Match)
	*vals = []string{v}
	l.rules = slices.Insert(l.rules, at, append(moved, nr)...)
	dropEmpty()
}

// inStage returns the indexes of the rules of a stage.
func (l *siteList) inStage(stage string) (out []int) {
	for i, r := range l.rules {
		if r.Stage == stage {
			out = append(out, i)
		}
	}
	return out
}

// placed returns the rule of this page the item is in.
func (l *siteList) placed(it requestItem) model.Rule {
	for _, r := range l.rules {
		if vals, v := it.values(&r.Match); ownNote(r.Note) && onlySites(r, it) && slices.Contains(*vals, v) {
			return r
		}
	}
	return model.Rule{}
}

// split finds the rule of this page with a more specific decision about host
// than the item (-1 = none).
func (l *siteList) split(it requestItem, host string) int {
	if it.Exact || it.isIP() {
		return -1
	}
	return slices.IndexFunc(l.rules, func(r model.Rule) bool {
		if !r.Enabled || !ownNote(r.Note) || !onlySites(r, it) {
			return false
		}
		return slices.Contains(r.Match.Domain, host) || slices.ContainsFunc(r.Match.DomainSuffix, func(d string) bool {
			return d != it.Host && it.covers(d) && requestItem{Host: d}.covers(host)
		})
	})
}

// ---------------------------------------------------------------------------
// POST /api/requests/inspect
// ---------------------------------------------------------------------------

type requestCategoryRule struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Outbound string `json:"outbound"` // an exit, or the target of a profile rule
}

type requestScope struct {
	Scope       string                `json:"scope"`
	ID          int64                 `json:"id,omitempty"`
	Name        string                `json:"name,omitempty"`
	Devices     []string              `json:"devices"`
	Subscribers int                   `json:"subscribers"`
	Categories  []requestCategoryRule `json:"categories"` // what the scope has a rule for
	// Private (v0.32, profile scope): the device's private copy; a rule
	// put there reaches this device only.
	Private bool `json:"private,omitempty"`
}

// handleInspectRequest says what happens to a site now and where it can go.
func (s *Server) handleInspectRequest(w http.ResponseWriter, r *http.Request) {
	var b struct {
		DeviceID int64  `json:"deviceId"`
		Host     string `json:"host"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	host := cleanSite(b.Host)
	if host == "" {
		writeProblems(w, "网站名称无效", nil)
		return
	}
	ctx := r.Context()
	x, err := s.loadRuleState(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	d, ok := requestDeviceModel(x.devs, x.st, b.DeviceID)
	if !ok {
		writeError(w, http.StatusNotFound, "设备不存在")
		return
	}
	res := s.explainLocal(ctx, d, x.nodes, x.global, x.st, host)
	out := struct {
		Host     string                 `json:"host"`
		Now      compiler.ExplainResult `json:"now"`
		IP       string                 `json:"ip,omitempty"`
		DNSError string                 `json:"dnsError,omitempty"`
		// China: IP is one of the Chinese addresses; null = cannot say.
		China    *bool            `json:"china"`
		Category *requestCategory `json:"category,omitempty"`
		Scopes   []requestScope   `json:"scopes"`
	}{Host: host, Now: res, Scopes: []requestScope{}}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		out.Category = s.requestCategories().find(host)
		if ip, err = simResolve(ctx, host); err != nil {
			out.DNSError = err.Error()
		}
	}
	if err == nil {
		out.IP = ip.String()
		out.China = s.chinaIP(ctx, x.st, ip)
	}
	for _, sc := range []string{scopeProfile, scopeDevice, scopeGlobal} {
		l := x.list(sc, d)
		if l == nil {
			continue
		}
		rs := requestScope{Scope: sc, ID: l.id, Name: l.name, Devices: l.devices, Subscribers: l.subscribers, Categories: []requestCategoryRule{},
			Private: l.profile != nil && l.profile.Private()}
		for _, c := range model.Catalog {
			if i := categoryRule(l.rules, c.Name); i >= 0 {
				rs.Categories = append(rs.Categories, requestCategoryRule{Name: c.Name, Label: c.Label, Outbound: string(l.rules[i].Outbound)})
			}
		}
		out.Scopes = append(out.Scopes, rs)
	}
	writeJSON(w, http.StatusOK, out)
}

// chinaIP looks ip up in the bundled list of Chinese addresses.
func (s *Server) chinaIP(ctx context.Context, st model.Settings, ip netip.Addr) *bool {
	if s.lists == nil || !s.lists.Has("geoip-cn") {
		return nil
	}
	rules, err := s.simSetRules(ctx, st, compiler.SetGeoIP, "cn")
	if err != nil {
		return nil
	}
	in := slices.ContainsFunc(rules, func(r compiler.SetRule) bool {
		return slices.ContainsFunc(r.Match.IPCIDR, func(c string) bool {
			p, err := netip.ParsePrefix(c)
			return err == nil && p.Contains(ip)
		})
	})
	return &in
}

// ---------------------------------------------------------------------------
// POST /api/requests/rules
// ---------------------------------------------------------------------------

type requestChange struct {
	Scope       string             `json:"scope"`
	ID          int64              `json:"id,omitempty"`
	Name        string             `json:"name,omitempty"`
	Devices     []string           `json:"devices"`
	Subscribers int                `json:"subscribers"`
	Items       []requestPlacement `json:"items"`
}

type requestPlacement struct {
	Item     int    `json:"item"` // its index in the request
	Host     string `json:"host"`
	Exact    bool   `json:"exact"`
	Note     string `json:"note"` // of the rule it is in
	Outbound string `json:"outbound"`
	// Warning: an earlier rule still decides, this one does nothing.
	Warning string `json:"warning,omitempty"`
}

func (s *Server) handleRequestRules(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Items  []requestItem `json:"items"`
		DryRun bool          `json:"dryRun"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if len(b.Items) == 0 || len(b.Items) > maxRequestItems {
		writeProblems(w, fmt.Sprintf("一次提交 1-%d 个网站", maxRequestItems), nil)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	if err := s.flushRequests(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	x, err := s.loadRuleState(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	rows, err := s.st.ListRequests(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var (
		lists    []*siteList
		in       = make([]*siteList, len(b.Items))
		rank     = make([]int, len(b.Items)) // at the end, before a category, at the top
		outs     = make([]string, len(b.Items))
		problems []string
	)
	for i := range b.Items {
		it := &b.Items[i]
		bad := func(m string) { problems = append(problems, fmt.Sprintf("%s：%s", cut(it.Host, 100), m)) }
		host := cleanSite(it.Host)
		if host == "" {
			bad("网站名称无效")
			continue
		}
		it.Host = host
		if !reqlog.Kind(it.Kind).Valid() {
			bad("类型无效")
			continue
		}
		d, ok := requestDeviceModel(x.devs, x.st, it.DeviceID)
		if !ok {
			bad("设备已经不存在")
			continue
		}
		l := x.list(it.Scope, d)
		if l == nil {
			bad("这台设备没有使用所选的规则列表")
			continue
		}
		if k := slices.IndexFunc(lists, func(o *siteList) bool { return o.scope == l.scope && o.id == l.id }); k >= 0 {
			l = lists[k]
		} else {
			lists = append(lists, l)
		}
		if it.Category != "" {
			k := categoryRule(l.rules, it.Category)
			if k < 0 {
				bad("所选范围里没有这个分类的规则")
				continue
			}
			outs[i] = string(l.rules[k].Outbound)
		} else {
			if it.Target == "" {
				bad("请选择出口")
				continue
			}
			if l.profile != nil {
				groups := map[int64]bool{}
				for _, g := range l.profile.Groups {
					groups[g.ID] = true
				}
				if m := s.validateTarget(ctx, it.Target, groups); m != "" {
					bad(m)
					continue
				}
			}
			outs[i] = it.Target
		}
		in[i] = l
		// after every rule when nothing matches the site, else before them
		switch {
		case it.Category != "":
			rank[i] = 1
		case it.Kind == string(reqlog.Blocked), it.Kind == string(reqlog.Failed) && s.decidedElsewhere(ctx, x, d, *it, rows):
			rank[i] = 2
		}
		for k, o := range b.Items[:i] {
			if in[k] == l && o.Host == it.Host && o.Exact == it.Exact && outs[k] != outs[i] {
				bad(fmt.Sprintf("在%s里选了两个不同的出口，请只留一个", l.title()))
				break
			}
		}
	}
	// the same site can be in there twice, say blocked and without a rule: the
	// strongest place, put last, is the one that stays
	for r := range 3 {
		for i, it := range b.Items {
			if in[i] != nil && rank[i] == r {
				in[i].put(it, r == 0)
			}
		}
	}
	if len(problems) == 0 {
		if problems, err = s.checkSiteLists(ctx, lists); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	if len(problems) > 0 {
		writeProblems(w, "这些规则不能保存", problems)
		return
	}

	after := x.with(lists)
	changes := make([]requestChange, 0, len(lists))
	for _, l := range lists {
		c := requestChange{Scope: l.scope, ID: l.id, Name: l.name, Devices: l.devices, Subscribers: l.subscribers}
		for i, it := range b.Items {
			if in[i] == l {
				c.Items = append(c.Items, requestPlacement{Item: i, Host: it.Host, Exact: it.Exact, Note: l.placed(it).Note, Outbound: outs[i],
					Warning: s.placementWarning(ctx, after, l, it, outs[i], rows)})
			}
		}
		changes = append(changes, c)
	}
	if b.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{"changes": changes})
		return
	}
	var save store.RuleLists
	var where []string
	for _, l := range lists {
		switch l.scope {
		case scopeDevice:
			if save.Devices == nil {
				save.Devices = map[int64][]model.Rule{}
			}
			save.Devices[l.id] = l.rules
			where = append(where, l.title())
		case scopeProfile:
			if save.Profiles == nil {
				save.Profiles = map[int64][]model.ProfileRule{}
			}
			save.Profiles[l.id] = l.profileRules()
			where = append(where, l.title())
		default:
			save.Global = l.rules
			where = append(where, l.title())
		}
	}
	if err := s.st.SaveRuleLists(ctx, save); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, fmt.Sprintf("处理 %d 个待处理请求（%s）", len(b.Items), strings.Join(where, "、")))
	// decided: they come back if something is still wrong
	err = s.dropRequests(ctx, func(row store.RequestRow) bool {
		return slices.ContainsFunc(b.Items, func(it requestItem) bool { return it.covers(row.Host) && x.reaches(it, row.DeviceID) })
	})
	if err != nil {
		s.log.Warn("drop decided requests", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": changes, "apply": apply})
}

// decidedElsewhere: a rule that was not made on this page decides about a host
// the item is about. The rules made here do not count where the new one comes
// before them, or replaces them, anyway.
func (s *Server) decidedElsewhere(ctx context.Context, x ruleState, d model.Device, it requestItem, rows []store.RequestRow) bool {
	global := slices.DeleteFunc(slices.Clone(x.global), func(r model.Rule) bool { return ownNote(r.Note) })
	if it.Scope != scopeGlobal && d.Profile != nil {
		p := *d.Profile
		p.Rules = slices.DeleteFunc(slices.Clone(p.Rules), func(r model.ProfileRule) bool { return ownNote(r.Note) })
		d.Profile = &p
	}
	if it.Scope == scopeDevice {
		d.Rules = slices.DeleteFunc(slices.Clone(d.Rules), func(r model.Rule) bool { return ownNote(r.Note) })
	}
	return slices.ContainsFunc(probes(it, rows), func(h string) bool {
		res := s.explainLocal(ctx, d, x.nodes, global, x.st, h)
		return res.Layer != model.LayerDefault || len(res.UncertainEffective) > 0
	})
}

// reaches: the list the item goes into is used by device id.
func (x *ruleState) reaches(it requestItem, id int64) bool {
	if id == it.DeviceID {
		return true
	}
	o, ok := requestDeviceModel(x.devs, x.st, id)
	if !ok {
		return false
	}
	switch it.Scope {
	case scopeGlobal:
		return o.InheritGlobalRules
	case scopeProfile:
		d, _ := requestDeviceModel(x.devs, x.st, it.DeviceID)
		return o.Profile != nil && d.Profile != nil && o.Profile.ID == d.Profile.ID
	}
	return false
}

// checkSiteLists validates the changed lists like their own pages do.
func (s *Server) checkSiteLists(ctx context.Context, lists []*siteList) ([]string, error) {
	var out []string
	for _, l := range lists {
		var p []string
		var err error
		switch l.scope {
		case scopeDevice:
			var d model.Device
			if d, err = s.st.GetDevice(ctx, l.id); err == nil {
				d.Rules = l.rules
				p, err = s.validateDevice(ctx, d)
			}
		case scopeProfile:
			if len(l.rules) > maxProfileRules {
				p = []string{fmt.Sprintf("规则方案「%s」最多 %d 条规则", l.name, maxProfileRules)}
				break
			}
			cand := *l.profile
			cand.Rules = l.profileRules()
			for i := range cand.Rules {
				cand.Rules[i].Enabled = true
			}
			p, err = s.validateLayerCandidate(ctx, nil, model.Device{DefaultOutbound: model.OutboundDirect, Profile: &cand}, func(*compiler.Input, []model.Rule) {})
		default:
			p, err = s.validateLayerCandidate(ctx, l.rules, globalLayerProbe(), func(in *compiler.Input, forced []model.Rule) { in.GlobalRules = forced })
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p...)
	}
	return out, nil
}

// with returns the state with the changed lists in place.
func (x ruleState) with(lists []*siteList) ruleState {
	x.devs = slices.Clone(x.devs)
	for _, l := range lists {
		switch l.scope {
		case scopeGlobal:
			// a rule that takes over from another is skipped by the same devices
			x.global = slices.Clone(l.rules)
			for i := range x.global {
				x.global[i].ID = origin(x.global[i])
			}
		case scopeProfile:
			p := *l.profile
			p.Rules = l.profileRules()
			for i := range x.devs {
				if x.devs[i].Profile != nil && x.devs[i].Profile.ID == l.id {
					x.devs[i].Profile = &p
				}
			}
		default:
			for i := range x.devs {
				if x.devs[i].ID == l.id {
					x.devs[i].Rules = l.rules
				}
			}
		}
	}
	return x
}

// probes are the hosts the device asked for that the item is about.
func probes(it requestItem, rows []store.RequestRow) []string {
	var out []string
	for _, r := range rows {
		if len(out) < maxRequestProbes && r.DeviceID == it.DeviceID && r.Kind == it.Kind && it.covers(r.Host) {
			out = append(out, r.Host)
		}
	}
	if len(out) == 0 {
		out = []string{it.Host}
	}
	return out
}

// placementWarning checks that the rule the item is in decides from now on.
func (s *Server) placementWarning(ctx context.Context, x ruleState, l *siteList, it requestItem, exit string, rows []store.RequestRow) string {
	d, ok := requestDeviceModel(x.devs, x.st, it.DeviceID)
	if !ok {
		return ""
	}
	if id := origin(l.placed(it)); l.scope == scopeGlobal && id > 0 && slices.Contains(d.ExcludedGlobalRules, id) {
		return fmt.Sprintf("「%s」设置了不使用这条全局规则，对它不起作用。请改为加到这台设备", d.Name)
	}
	hosts := probes(it, rows)
	other, split := "", 0
	for _, h := range hosts {
		if i := l.split(it, h); i >= 0 {
			if string(l.rules[i].Outbound) != exit {
				other = h
			}
			split++ // not what this item is about
			continue
		}
		res := s.explainLocal(ctx, d, x.nodes, x.global, x.st, h)
		layer := map[string][]model.RuleLayer{scopeDevice: {model.LayerDevice}, scopeProfile: {model.LayerProfile},
			scopeGlobal: {model.LayerGlobalPre, model.LayerGlobal}}[it.Scope]
		got := string(res.Outbound)
		if l.profile != nil {
			got = res.Target
		}
		if ownNote(res.Note) && got == exit && slices.Contains(layer, res.Layer) {
			continue
		}
		if res.EffectiveIndex < 0 {
			return fmt.Sprintf("%s 仍然走默认出口，这条规则对「%s」不起作用", h, d.Name)
		}
		by := res.Note
		if by == "" {
			by = res.Reason
		}
		return fmt.Sprintf("%s 会先命中%s的第 %d 条（%s），这条规则对「%s」不起作用", h, compiler.LayerName(res.Layer), res.LayerIndex+1, by, d.Name)
	}
	if split == len(hosts) && other != "" {
		return fmt.Sprintf("%s 已经单独选过出口，整个网站的选择对它不起作用。要改它，请选「只处理一个域名」", other)
	}
	return ""
}
