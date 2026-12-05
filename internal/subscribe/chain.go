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
// Quantumult X has nothing like it.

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
	for n := range r.groupNames {
		h.used[n] = true
	}
	return h
}

// of is the name of the relay p is dialled through ("" = directly, with a
// warning when it should not be).
func (h *hops) of(p Proxy, w *warner) string {
	v := p.Via
	switch {
	case v == nil:
		return ""
	case p.ExtID != 0:
		w.proxy(p.Name, extDirect, v.Name)
		return ""
	case v.Outbound == nil && v.NoPort:
		w.proxy(p.Name, "中转「%s」没有空闲端口给订阅用，这个节点是直接连接，可能连不上。请在它的「NAT 端口」里多填一个 1024 以上的端口，再点「立即部署」，完成后更新订阅", v.Name)
		return ""
	case v.Outbound == nil:
		w.proxy(p.Name, "中转「%s」还没有准备好给订阅用，这个节点暂时是直接连接，可能连不上。请到「%s」的页面点「重新部署」，完成后更新订阅", v.Name, v.Name)
		return ""
	case looksUpItself(p, w.target):
		app := "Clash"
		if w.target == TargetSingBox {
			app = "sing-box"
		}
		w.proxy(p.Name, "%s 不能让这个协议经由中转去连域名，这个节点是直接连接，可能连不上。请给服务器加一个别的协议（如 VLESS Reality），或者把它的地址改成 IP", app)
		return ""
	case v.Pending:
		w.proxy(p.Name, "中转「%s」还没有部署最新的改动，在那之前这个节点可能连不上。如果它没有正在部署，请到它的页面点「立即部署」", v.Name)
	}
	if n, ok := h.names[v.ID]; ok {
		return n
	}
	n := uniqueName("中转 · "+orStr(cleanGroupName(v.Name), "服务器"), h.used)
	h.used[n], h.names[v.ID] = true, n
	h.list = append(h.list, Proxy{Name: n, Outbound: v.Outbound})
	return n
}

const extDirect = "外部订阅的节点在订阅里不带中转「%s」，是直接连接"

// noChain warns about p in a format that has no chains.
func noChain(p Proxy, w *warner) {
	if p.Via == nil {
		return
	}
	if p.ExtID != 0 { // direct in every format
		w.proxy(p.Name, extDirect, p.Via.Name)
		return
	}
	app := "分享链接"
	switch w.target {
	case TargetQuanX:
		app = "Quantumult X "
	case TargetShadowrocket:
		app = "Shadowrocket 的订阅"
	}
	w.proxy(p.Name, "%s带不了中转「%s」，这个节点是直接连接，可能连不上。需要中转请改用 Clash 或 sing-box 订阅", app, p.Via.Name)
}
