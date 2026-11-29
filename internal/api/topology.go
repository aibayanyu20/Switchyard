package api

// Routing topology (docs/API.md "Routing topology").
//
// GET /api/topology combines the static routing of every device
// (model.EffectiveRules grouped by layer and outbound) with the live
// client→outbound flows of the activity poller's last poll. It makes no
// extra Clash API call.

import (
	"cmp"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

// maxTopoDiscovered caps the discovered clients drawn on the topology.
const maxTopoDiscovered = 20

type topoStats struct {
	Connections int   `json:"connections"`
	Upload      int64 `json:"upload"`   // bytes of currently open conns
	Download    int64 `json:"download"` // bytes of currently open conns
	UpRate      int64 `json:"upRate"`   // bytes/s, approx (since last poll)
	DownRate    int64 `json:"downRate"`
}

func (t *topoStats) add(o topoStats) {
	t.Connections += o.Connections
	t.Upload += o.Upload
	t.Download += o.Download
	t.UpRate += o.UpRate
	t.DownRate += o.DownRate
}

func statsOf(f flowStat) topoStats {
	return topoStats{Connections: f.conns, Upload: f.up, Download: f.down, UpRate: f.upRate, DownRate: f.downRate}
}

type topoLive struct {
	Available   bool       `json:"available"`
	PolledAt    *time.Time `json:"polledAt"`
	IntervalSec int        `json:"intervalSec"`
	Unmapped    int        `json:"unmapped"`
}

type topoInbound struct {
	ID      string `json:"id"`     // "proxy" | "gateway"
	Label   string `json:"label"`  // "代理端口" | "旁路由"
	Listen  string `json:"listen"` // proxy: Settings.ProxyListen; gateway: resolved server IP or ""
	Port    int    `json:"port,omitempty"`
	Enabled bool   `json:"enabled"`
	Active  bool   `json:"active"`
	Error   string `json:"error"`
}

type topoRoute struct {
	Outbound model.OutboundRef `json:"outbound"`
	Layer    model.RuleLayer   `json:"layer"` // device | node | global | default
	Rules    int               `json:"rules"` // enabled rules of that layer pointing there; 0 for default
	First    int               `json:"first"` // effective index of the first such rule; -1 for default
}

type topoFlow struct {
	Outbound model.OutboundRef `json:"outbound"`
	Via      string            `json:"via"` // proxy | gateway
	topoStats
}

type topoClient struct {
	ID       string      `json:"id"`   // "device:<id>" | "discovered:<ip>" | "unknown"
	Kind     string      `json:"kind"` // device | discovered | unknown
	DeviceID int64       `json:"deviceId,omitempty"`
	Name     string      `json:"name"`
	Username string      `json:"username,omitempty"`
	Mode     string      `json:"mode"` // proxy | gateway | both
	Enabled  bool        `json:"enabled"`
	Online   bool        `json:"online"`
	SourceIP string      `json:"sourceIp,omitempty"`
	MAC      string      `json:"mac,omitempty"`
	Inbounds []string    `json:"inbounds"`
	Routes   []topoRoute `json:"routes"`
	Live     []topoFlow  `json:"live"`
	Totals   topoStats   `json:"totals"`
}

type topoOutbound struct {
	Ref    model.OutboundRef `json:"ref"`
	Kind   string            `json:"kind"` // direct | block | node | relay (v0.7)
	Label  string            `json:"label"`
	NodeID int64             `json:"nodeId,omitempty"`
	// RelayID (v0.7): node entries carry their relay id (or null), relay
	// entries their own id; omitted for direct / block.
	RelayID   any       `json:"relayId,omitempty"`
	Enabled   bool      `json:"enabled"`
	Missing   bool      `json:"missing"`
	Protocol  string    `json:"protocol,omitempty"`
	LatencyMs *int      `json:"latencyMs"`
	Clients   int       `json:"clients"` // distinct clients with a static route to it
	Totals    topoStats `json:"totals"`  // sum of live flows
}

// topoRelay (v0.7) is a relay with chained node outbounds in the topology
// or used as an outbound itself.
type topoRelay struct {
	ID         int64             `json:"id"`
	Ref        model.OutboundRef `json:"ref"`
	Name       string            `json:"name"`
	Host       string            `json:"host"`
	Status     model.RelayStatus `json:"status"`
	Enabled    bool              `json:"enabled"`
	NodeIDs    []int64           `json:"nodeIds"`
	AsOutbound bool              `json:"asOutbound"`
	LatencyMs  *int              `json:"latencyMs"`
	Totals     topoStats         `json:"totals"`
}

type topoSummary struct {
	Relays           int       `json:"relays"`
	Devices          int       `json:"devices"`
	Online           int       `json:"online"`
	Discovered       int       `json:"discovered"`
	DiscoveredHidden int       `json:"discoveredHidden"`
	Nodes            int       `json:"nodes"`
	UnusedNodes      int       `json:"unusedNodes"`
	Totals           topoStats `json:"totals"`
}

type topoResponse struct {
	Live      topoLive       `json:"live"`
	Inbounds  []topoInbound  `json:"inbounds"`
	Clients   []topoClient   `json:"clients"`
	Outbounds []topoOutbound `json:"outbounds"`
	Relays    []topoRelay    `json:"relays"`
	Summary   topoSummary    `json:"summary"`
}

// groupRoutes groups enabled effective rules by (layer, outbound) in
// first-appearance order and appends the default route.
func groupRoutes(eff []model.EffectiveRule, def model.OutboundRef) []topoRoute {
	out := []topoRoute{}
	at := map[[2]string]int{}
	for i, er := range eff {
		if !er.Rule.Enabled {
			continue
		}
		k := [2]string{string(er.Layer), string(er.Rule.Outbound)}
		if j, ok := at[k]; ok {
			out[j].Rules++
			continue
		}
		at[k] = len(out)
		out = append(out, topoRoute{Outbound: er.Rule.Outbound, Layer: er.Layer, Rules: 1, First: i})
	}
	return append(out, topoRoute{Outbound: def, Layer: model.LayerDefault, Rules: 0, First: -1})
}

// clientFlows returns the flows of one client key, sorted by outbound then
// via, and their sum.
func clientFlows(flows map[flowKey]flowStat, client string) ([]topoFlow, topoStats) {
	out := []topoFlow{}
	var tot topoStats
	for k, v := range flows {
		if k.client != client {
			continue
		}
		st := statsOf(v)
		out = append(out, topoFlow{Outbound: model.OutboundRef(k.out), Via: k.via, topoStats: st})
		tot.add(st)
	}
	sortFlows(out)
	return out, tot
}

func sortFlows(fs []topoFlow) {
	slices.SortFunc(fs, func(a, b topoFlow) int {
		return cmp.Or(cmp.Compare(a.Outbound, b.Outbound), cmp.Compare(a.Via, b.Via))
	})
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var only int64
	if q := r.URL.Query().Get("device"); q != "" {
		id, err := strconv.ParseInt(q, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "无效的 id")
			return
		}
		only = id
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if only != 0 && !slices.ContainsFunc(devs, func(d model.Device) bool { return d.ID == only }) {
		s.writeStoreErr(w, store.ErrNotFound)
		return
	}
	nodes, global, err := s.layerInputs(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	relays, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	now := s.now()
	gwActive, gwErr, _ := s.gw.get()
	known := make(map[string]bool, len(devs))
	for _, d := range devs {
		known[d.Username] = true
	}
	_, act := s.act.snapshot(now, known)
	liveOK, polledAt, flows, unmapped := s.act.flowSnapshot()

	res := topoResponse{
		Live:      topoLive{Available: liveOK, IntervalSec: int(s.activityEvery.Seconds()), Unmapped: unmapped},
		Inbounds:  []topoInbound{},
		Clients:   []topoClient{},
		Outbounds: []topoOutbound{},
		Relays:    []topoRelay{},
	}
	if liveOK {
		t := polledAt.UTC()
		res.Live.PolledAt = &t
	}

	// Inbounds.
	running := false
	if s.rt != nil {
		running = s.rt.Status().Running
	}
	res.Inbounds = append(res.Inbounds, topoInbound{ID: "proxy", Label: "代理端口", Listen: st.ProxyListen,
		Port: st.ProxyPort, Enabled: true, Active: running})
	gwOn := st.Gateway.Enabled
	if gwOn {
		gs := s.gatewayState(st.Gateway)
		in := topoInbound{ID: "gateway", Label: "旁路由", Listen: gs.ServerIP, Enabled: true, Active: gwActive}
		if !gwActive {
			in.Error = gs.Error
			if in.Error == "" {
				in.Error = gwErr
			}
		}
		res.Inbounds = append(res.Inbounds, in)
	}

	// Devices.
	var devClients []topoClient
	for _, d := range devs {
		c := topoClient{ID: "device:" + strconv.FormatInt(d.ID, 10), Kind: "device", DeviceID: d.ID, Name: d.Name,
			Username: d.Username, Enabled: d.Enabled, Inbounds: []string{}, Routes: []topoRoute{}}
		switch {
		case d.Access == model.AccessGateway:
			c.Mode = "gateway"
		case d.ProxyAccess() && d.GatewayIdentified() && gwOn:
			c.Mode = "both"
		default:
			c.Mode = "proxy"
		}
		if d.ProxyAccess() {
			c.Inbounds = append(c.Inbounds, "proxy")
		}
		if gwOn && d.GatewayIdentified() {
			c.Inbounds = append(c.Inbounds, "gateway")
		}
		// A device with no usable inbound (gateway-only while the gateway is
		// off, or gateway access without source IP/MAC) gets nothing from the
		// compiler, so it contributes no routes either.
		if d.Enabled && len(c.Inbounds) > 0 {
			c.Routes = groupRoutes(model.EffectiveRules(d, nodes, global), d.DefaultOutbound)
		}
		c.Live, c.Totals = clientFlows(flows, "u:"+d.Username)
		if a, ok := act[d.Username]; ok {
			c.Online = a.Online
			c.SourceIP = a.SourceIP
		}
		if len(d.SourceMACs) > 0 {
			c.MAC = d.SourceMACs[0]
		}
		devClients = append(devClients, c)
		res.Summary.Devices++
		if c.Online {
			res.Summary.Online++
		}
	}
	modeRank := map[string]int{"proxy": 0, "both": 1, "gateway": 2}
	slices.SortStableFunc(devClients, func(a, b topoClient) int {
		return cmp.Or(cmp.Compare(modeRank[a.Mode], modeRank[b.Mode]),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.DeviceID, b.DeviceID))
	})
	res.Clients = append(res.Clients, devClients...)

	// Discovered clients and the unknown-client policy (gateway only).
	if gwOn {
		disc := s.act.discoveredList(now)
		disc = slices.DeleteFunc(disc, func(c model.DiscoveredClient) bool {
			ip, err := netip.ParseAddr(c.IP)
			for _, d := range devs {
				if (err == nil && d.MatchesSourceIP(ip)) || (c.MAC != "" && d.MatchesSourceMAC(c.MAC)) {
					return true
				}
			}
			return false
		})
		res.Summary.Discovered = len(disc)
		if len(disc) > maxTopoDiscovered {
			res.Summary.DiscoveredHidden = len(disc) - maxTopoDiscovered
		}
		var unknownLive []topoFlow
		for i, dc := range disc {
			fl, tot := clientFlows(flows, "ip:"+dc.IP)
			unknownLive = append(unknownLive, fl...)
			if i >= maxTopoDiscovered {
				continue
			}
			name := dc.Hostname
			if name == "" {
				name = dc.IP
			}
			res.Clients = append(res.Clients, topoClient{ID: "discovered:" + dc.IP, Kind: "discovered", Name: name,
				Mode: "gateway", Enabled: true, Online: dc.Connections > 0, SourceIP: dc.IP, MAC: dc.MAC,
				Inbounds: []string{"gateway"}, Routes: []topoRoute{}, Live: fl, Totals: tot})
		}
		g := st.Gateway
		unk := topoClient{ID: "unknown", Kind: "unknown", Name: "未登记设备", Mode: "gateway", Enabled: true,
			Inbounds: []string{"gateway"}, Live: []topoFlow{}}
		if g.UnknownPolicy == model.UnknownBlock {
			unk.Routes = []topoRoute{{Outbound: model.OutboundBlock, Layer: model.LayerDefault, Rules: 0, First: -1}}
		} else {
			def := g.UnknownOutbound
			if def == "" {
				def = model.OutboundDirect
			}
			eff := make([]model.EffectiveRule, 0, len(global))
			for i, r := range global {
				eff = append(eff, model.EffectiveRule{Layer: model.LayerGlobal, Index: i, Rule: r})
			}
			unk.Routes = groupRoutes(eff, def)
		}
		// Aggregate all discovered flows (hidden ones too) by outbound/via.
		agg := map[[2]string]*topoFlow{}
		for _, f := range unknownLive {
			k := [2]string{string(f.Outbound), f.Via}
			if agg[k] == nil {
				agg[k] = &topoFlow{Outbound: f.Outbound, Via: f.Via}
			}
			agg[k].add(f.topoStats)
			unk.Totals.add(f.topoStats)
		}
		for _, f := range agg {
			unk.Live = append(unk.Live, *f)
		}
		sortFlows(unk.Live)
		unk.Online = unk.Totals.Connections > 0
		res.Clients = append(res.Clients, unk)
	}

	// Outbounds over all clients (summary is global), then filtered.
	nodeByID := make(map[int64]model.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}
	relayByID := make(map[int64]model.Relay, len(relays))
	for _, rl := range relays {
		relayByID[rl.ID] = rl
	}
	type obAgg struct {
		clients map[string]bool
		totals  topoStats
	}
	obs := map[model.OutboundRef]*obAgg{model.OutboundDirect: {clients: map[string]bool{}}}
	touch := func(ref model.OutboundRef) *obAgg {
		o := obs[ref]
		if o == nil {
			o = &obAgg{clients: map[string]bool{}}
			obs[ref] = o
		}
		return o
	}
	for _, c := range res.Clients {
		// The unknown client already aggregates every discovered flow
		// (including hidden ones past the cap); counting discovered clients
		// too would double their traffic.
		if c.Kind == "discovered" {
			continue
		}
		for _, rt := range c.Routes {
			touch(rt.Outbound).clients[c.ID] = true
		}
		for _, f := range c.Live {
			touch(f.Outbound).totals.add(f.topoStats)
		}
		res.Summary.Totals.add(c.Totals)
	}
	res.Summary.Nodes = len(nodes)
	for _, n := range nodes {
		if n.Enabled && obs[model.NodeRef(n.ID)] == nil {
			res.Summary.UnusedNodes++
		}
	}
	mkOutbound := func(ref model.OutboundRef, o *obAgg) topoOutbound {
		ob := topoOutbound{Ref: ref, Enabled: true, Clients: len(o.clients), Totals: o.totals}
		switch ref {
		case model.OutboundDirect:
			ob.Kind, ob.Label = "direct", "直连"
		case model.OutboundBlock:
			ob.Kind, ob.Label = "block", "拦截"
		default:
			if rid, ok := ref.RelayID(); ok {
				ob.Kind, ob.RelayID = "relay", rid
				if rl, ok := relayByID[rid]; ok {
					ob.Label, ob.Enabled, ob.LatencyMs = rl.Name, rl.Enabled, rl.LastDelayMs
				} else {
					ob.Label, ob.Missing, ob.Enabled = "中转机 #"+strconv.FormatInt(rid, 10)+"（已删除）", true, false
				}
				break
			}
			ob.Kind = "node"
			id, _ := ref.NodeID()
			ob.NodeID = id
			if n, ok := nodeByID[id]; ok {
				ob.Label, ob.Enabled, ob.Protocol, ob.LatencyMs = n.Name, n.Enabled, n.Protocol, n.LatencyMs
				ob.RelayID = n.RelayID
			} else {
				ob.Label, ob.Missing, ob.Enabled = "节点 #"+strconv.FormatInt(id, 10)+"（已删除）", true, false
				ob.RelayID = (*int64)(nil)
			}
		}
		return ob
	}

	if only != 0 {
		idx := slices.IndexFunc(res.Clients, func(c topoClient) bool { return c.DeviceID == only })
		c := res.Clients[idx]
		res.Clients = []topoClient{c}
		keep := map[model.OutboundRef]bool{model.OutboundDirect: true}
		for _, rt := range c.Routes {
			keep[rt.Outbound] = true
		}
		for _, f := range c.Live {
			keep[f.Outbound] = true
		}
		for ref := range obs {
			if !keep[ref] {
				delete(obs, ref)
			}
		}
	}

	var nodeObs []topoOutbound
	for ref, o := range obs {
		if ref == model.OutboundDirect || ref == model.OutboundBlock {
			continue
		}
		nodeObs = append(nodeObs, mkOutbound(ref, o))
	}
	slices.SortFunc(nodeObs, func(a, b topoOutbound) int {
		return cmp.Or(cmp.Compare(b.Clients, a.Clients), cmp.Compare(a.Label, b.Label), cmp.Compare(a.NodeID, b.NodeID))
	})
	res.Outbounds = append(res.Outbounds, mkOutbound(model.OutboundDirect, obs[model.OutboundDirect]))
	res.Outbounds = append(res.Outbounds, nodeObs...)
	if o, ok := obs[model.OutboundBlock]; ok {
		res.Outbounds = append(res.Outbounds, mkOutbound(model.OutboundBlock, o))
	}
	res.Relays = topoRelays(res.Outbounds, relayByID)
	res.Summary.Relays = len(res.Relays)
	writeJSON(w, http.StatusOK, res)
}

// topoRelays lists every relay with a chained node outbound among obs or
// used as an outbound, ordered by id. Totals = its chained node outbounds'
// totals plus its own relay:N totals.
func topoRelays(obs []topoOutbound, relayByID map[int64]model.Relay) []topoRelay {
	agg := map[int64]*topoRelay{}
	get := func(id int64) *topoRelay {
		if t := agg[id]; t != nil {
			return t
		}
		t := &topoRelay{ID: id, Ref: model.RelayRef(id), Name: "中转机 #" + strconv.FormatInt(id, 10) + "（已删除）",
			NodeIDs: []int64{}}
		if rl, ok := relayByID[id]; ok {
			t.Name, t.Host, t.Status, t.Enabled, t.LatencyMs = rl.Name, rl.Host, rl.Status, rl.Enabled, rl.LastDelayMs
		}
		agg[id] = t
		return t
	}
	for _, o := range obs {
		switch o.Kind {
		case "relay":
			id, _ := o.RelayID.(int64)
			t := get(id)
			t.AsOutbound = true
			t.Totals.add(o.Totals)
		case "node":
			if p, ok := o.RelayID.(*int64); ok && p != nil {
				t := get(*p)
				t.NodeIDs = append(t.NodeIDs, o.NodeID)
				t.Totals.add(o.Totals)
			}
		}
	}
	out := make([]topoRelay, 0, len(agg))
	for _, t := range agg {
		slices.Sort(t.NodeIDs)
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b topoRelay) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
