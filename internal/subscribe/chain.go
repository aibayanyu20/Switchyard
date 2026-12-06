package subscribe

// Nodes that are dialled through a relay of the user (经由中转).
//
// The relay has an inbound for subscribers where everybody has a key of their
// own, good for the exit servers of that subscription and nothing else
// (internal/relay/subhop.go). mihomo (dialer-proxy) and sing-box (detour) dial
// through it. It is in no group: on its own it leads nowhere.
//
// A share link has no room for it, so the node list of Shadowrocket has not
// either (the app knows 代理通过 only as a setting made by hand), and
// Quantumult X has nothing like it. They get the node by way of a 转发端口 of
// the relay instead (Fwd), and so do the nodes the relay cannot carry for
// Clash and sing-box (LooksUpItself).

import (
	"encoding/json"
	"net"
	"strings"
)

// Via is the relay a node is dialled through.
type Via struct {
	ID   int64
	Name string
	// Outbound is the subscriber's way through the relay (sing-box outbound
	// without tag); nil = not there (yet).
	Outbound json.RawMessage
	// Pending: the relay does not let all of it through until its next deploy.
	Pending bool
	// NoPort: a NAT machine without a free port for it.
	NoPort bool
}

func looksUpItself(p Proxy, target string) bool {
	o, err := parseOut(p.Outbound)
	return err == nil && LooksUpItself(o.Type, o.Server, target)
}

// LooksUpItself: for a node of protocol typ at server, the client of target
// looks up the name itself although a relay is in between. The relay lets only
// the name through, and often nobody but the relay can look it up, so such a
// node stays direct.
func LooksUpItself(typ, server, target string) bool {
	if net.ParseIP(strings.Trim(server, "[]")) != nil {
		return false
	}
	switch typ {
	case "hysteria2", "tuic", "hysteria":
		return target == TargetClash // UDP; a name for TCP is left to the relay
	case "naive":
		return target == TargetSingBox
	}
	return false
}

// hops are the relays a config needs: each is added once, under its own name.
type hops struct {
	names map[int64]string
	used  map[string]bool
	list  []Proxy
}

func (r *resolved) newHops() *hops {
	h := &hops{names: map[int64]string{}, used: map[string]bool{"direct": true}}
	for n := range builtinNames() {
		h.used[n] = true
	}
	for _, n := range r.allNames {
		h.used[n] = true
	}
	for _, n := range r.twins {
		h.used[n] = true
	}
	for _, l := range r.alts {
		for _, n := range l {
			h.used[n] = true
		}
	}
	for n := range r.groupNames {
		h.used[n] = true
	}
	return h
}

// Fwd is a node dialled at a 转发端口 of its relay, which passes everything
// on to the exit server (internal/relay/subfwd.go): the same node with the
// relay's address. Clients that cannot chain get it instead.
type Fwd struct {
	// Outbound (sing-box, without tag), Wrapper and Link replace those of the
	// node; Outbound nil = the relay has not got the port (yet).
	Outbound json.RawMessage
	Wrapper  json.RawMessage
	Link     string
	// NoPort: a NAT machine without a free port for it.
	NoPort bool
}

// forwarded is p by way of its 转发端口 (ok=false: p as it is).
func forwarded(p Proxy) (Proxy, bool) {
	if p.Via == nil || p.ExtID != 0 || p.Fwd == nil || p.Fwd.Outbound == nil {
		return p, false
	}
	q := p
	q.Outbound, q.Wrapper, q.Link = p.Fwd.Outbound, p.Fwd.Wrapper, p.Fwd.Link
	return q, true
}

// way is how a client with chains dials p: through its relay (chain), by way
// of the 转发端口 (q is that node) when the relay cannot carry it, or
// directly, with a warning when it should not be. relayed: chain or 转发端口,
// i.e. not the direct node (its direct twin, see Proxy.KeepDirect, is only
// added then).
func (h *hops) way(p Proxy, w *warner) (q Proxy, chain, relayed bool) {
	v := p.Via
	switch {
	case v == nil:
		return p, false, false
	case p.ExtID != 0:
		w.proxy(p.Name, extDirect, v.Name)
		return p, false, false
	case v.Outbound == nil || looksUpItself(p, w.target):
		if q, ok := forwarded(p); ok {
			return q, false, true
		}
	}
	switch {
	case v.Outbound == nil && v.NoPort:
		w.proxy(p.Name, "中转「%s」没有空闲端口给订阅用，这个节点是直接连接，可能连不上。请在它的「NAT 端口」里多填一个 1024 以上的端口，再点「立即部署」，完成后更新订阅", v.Name)
		return p, false, false
	case v.Outbound == nil:
		w.proxy(p.Name, "中转「%s」还没有准备好给订阅用，这个节点暂时是直接连接，可能连不上。请到「%s」的页面点「重新部署」，完成后更新订阅", v.Name, v.Name)
		return p, false, false
	case looksUpItself(p, w.target):
		app := "Clash"
		if w.target == TargetSingBox {
			app = "sing-box"
		}
		w.proxy(p.Name, "%s 不能让这个协议经由中转去连域名，中转「%s」也还没有它的转发端口，这个节点暂时是直接连接，可能连不上。请到「%s」的页面点「立即部署」，或者给服务器加一个别的协议（如 VLESS Reality），或者把它的地址改成 IP", app, v.Name, v.Name)
		return p, false, false
	case v.Pending:
		w.proxy(p.Name, "中转「%s」还没有部署最新的改动，在那之前这个节点可能连不上。如果它没有正在部署，请到它的页面点「立即部署」", v.Name)
	}
	return p, true, true
}

// name is the name of relay v in the config: it is added once.
func (h *hops) name(v *Via) string {
	if n, ok := h.names[v.ID]; ok {
		return n
	}
	n := uniqueName("中转 · "+orStr(cleanGroupName(v.Name), "服务器"), h.used)
	h.used[n], h.names[v.ID] = true, n
	h.list = append(h.list, Proxy{Name: n, Outbound: v.Outbound})
	return n
}

// twin is the direct twin of p (Proxy.KeepDirect): the node as it is, under
// p.Twin, for manual choice. ok=false: p has none.
func twin(p Proxy) (Proxy, bool) {
	if p.Twin == "" || p.Via == nil || p.ExtID != 0 {
		return p, false
	}
	q := p
	q.Name, q.Via, q.Fwd, q.Twin, q.KeepDirect, q.NodeID, q.TwinNodeID = p.Twin, nil, nil, "", false, p.TwinNodeID, 0
	return q, true
}

// alts are the alts of p (Proxy.Alts, named by resolve) as proxies: p by
// way of each extra relay.
func alts(p Proxy) []Proxy {
	if p.Via == nil || p.ExtID != 0 {
		return nil
	}
	var out []Proxy
	for _, a := range p.Alts {
		if a.Name == "" || a.Via == nil {
			continue
		}
		q := p
		q.Name, q.Via, q.Fwd, q.NodeID = a.Name, a.Via, a.Fwd, a.NodeID
		q.Twin, q.KeepDirect, q.TwinNodeID, q.Alts = "", false, 0, nil
		out = append(out, q)
	}
	return out
}

// altWay is how a client with chains dials alt p (alts): through its relay
// (chain), or by way of its 转发端口 (q is that node) when the relay cannot
// carry it. An alt is only there when it really goes through its relay:
// ok=false (with a warning) leaves it out, it never becomes a direct node.
func (h *hops) altWay(p Proxy, w *warner) (q Proxy, chain, ok bool) {
	v := p.Via
	if v == nil { // (a NoDirect proxy without its relay: nothing to go through)
		return p, false, false
	}
	if v.Outbound == nil || looksUpItself(p, w.target) {
		if q, ok := forwarded(p); ok {
			return q, false, true
		}
		altMissing(p, w, v.NoPort)
		return p, false, false
	}
	if v.Pending {
		w.proxy(p.Name, "中转「%s」还没有部署最新的改动，在那之前这个节点可能连不上。如果它没有正在部署，请到它的页面点「立即部署」", v.Name)
	}
	return p, true, true
}

// altFwd is alt p (alts) for a client without chains: by way of its
// 转发端口, or left out with a warning (ok=false).
func altFwd(p Proxy, w *warner) (Proxy, bool) {
	if q, ok := forwarded(p); ok {
		return q, true
	}
	altMissing(p, w, false)
	return p, false
}

// altMissing warns that alt p is left out of the subscription.
func altMissing(p Proxy, w *warner, noPort bool) {
	if p.Via == nil {
		return
	}
	if noPort || (p.Fwd != nil && p.Fwd.NoPort) {
		w.proxy(p.Name, "中转「%s」没有空闲端口给订阅用，经它的这个节点暂时不在订阅里。请在「%s」的「NAT 端口」里多填一个 1024 以上的端口（或者放宽「放行的端口区间」），再点「立即部署」，完成后更新订阅", p.Via.Name, p.Via.Name)
		return
	}
	w.proxy(p.Name, "中转「%s」还没有准备好给订阅用（或者没有这个节点的转发端口），经它的这个节点暂时不在订阅里。请到「%s」的页面点「立即部署」，完成后更新订阅", p.Via.Name, p.Via.Name)
}

const extDirect = "外部订阅的节点在订阅里不带中转「%s」，是直接连接"

// viaWarn warns about p in a format without chains when it stays direct
// although it should go through a relay (no 转发端口 for it yet).
func viaWarn(p Proxy, w *warner) {
	if p.Via == nil {
		return
	}
	if _, ok := forwarded(p); ok {
		return
	}
	if p.ExtID != 0 { // direct in every format
		w.proxy(p.Name, extDirect, p.Via.Name)
		return
	}
	if p.Fwd != nil && p.Fwd.NoPort {
		w.proxy(p.Name, "中转「%s」没有空闲端口转发这个节点，它是直接连接，可能连不上。请在「%s」的「NAT 端口」里多填一个 1024 以上的端口，再点「立即部署」，完成后更新订阅", p.Via.Name, p.Via.Name)
		return
	}
	w.proxy(p.Name, "中转「%s」还没有部署这个节点的转发端口，它暂时是直接连接，可能连不上。如果「%s」没有正在部署，请到它的页面点「立即部署」，完成后更新订阅", p.Via.Name, p.Via.Name)
}
