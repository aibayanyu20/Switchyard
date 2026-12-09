package api

// 我的服务器 (self-hosted servers, v0.9): the exit-inbound part of a relays
// record. CRUD shares the /api/relays handlers (relays.go); this file holds
// the server fields, views, catalog, Reality check, deploy hooks and health.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

const maxHealthNodes = 8

// naiveOK: the local sing-box can run naive outbounds. No sing-box found
// at all (sbBin "") counts as unavailable: nothing could start it.
func (s *Server) naiveOK() bool { return s.sbBin != "" && runtime.NaiveAvailable(s.sbBin) }

// inboundIn is one requested exit inbound: an InboundSpec, optionally
// starting from a catalog preset.
type inboundIn struct {
	model.InboundSpec
	CatalogID string `json:"catalogId"`
}

// serverFields are the v0.9 fields of POST/PUT /api/servers (and the
// /api/relays aliases).
type serverFields struct {
	RoleRelay        *bool           `json:"roleRelay"`
	Inbounds         *[]inboundIn    `json:"inbounds"`
	ViaRelayID       json.RawMessage `json:"viaRelayId"`
	FirewallAuto     *bool           `json:"firewallAuto"`
	ExitAllowPrivate *bool           `json:"exitAllowPrivate"`
	ExitDNS          *string         `json:"exitDns"`
	// NATPorts (v0.21): the forwarded ports of a NAT machine ([] = normal).
	NATPorts *[]model.NATPort `json:"natPorts"`
	// PortRange (v0.29): 放行的端口区间 ("" = none).
	PortRange *string `json:"portRange"`
	// KeepDirect (v0.29, 保留直连节点; absent on create = on).
	KeepDirect *bool `json:"keepDirect"`
	// ViaExtraIDs (额外中转): absent = keep, [] = none. A body with only
	// viaRelayId never touches them; viaRelayId set to one of them swaps
	// the two (and may not come with viaExtraIds).
	ViaExtraIDs *[]int64 `json:"viaExtraIds"`
}

func (f serverFields) present() bool {
	return f.RoleRelay != nil || f.Inbounds != nil || f.ViaRelayID != nil || f.FirewallAuto != nil || f.ExitAllowPrivate != nil || f.ExitDNS != nil || f.NATPorts != nil || f.PortRange != nil || f.KeepDirect != nil || f.ViaExtraIDs != nil
}

// viaRef names a relay in a server view.
type viaRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// inboundView is an InboundSpec plus its generated node and public facts.
type inboundView struct {
	model.InboundSpec
	PublicPort       int        `json:"publicPort"` // the port clients dial (differs from port on NAT machines)
	Label            string     `json:"label"`
	NodeID           *int64     `json:"nodeId"`
	NodeName         string     `json:"nodeName"`
	LastDelayMs      *int       `json:"lastDelayMs"`
	L4               []string   `json:"l4"`
	RealityPublicKey string     `json:"realityPublicKey,omitempty"`
	CertNotAfter     *time.Time `json:"certNotAfter,omitempty"`
}

func l4Names(p relay.PortL4) []string {
	var out []string
	if p.TCP {
		out = append(out, "tcp")
	}
	if p.UDP {
		out = append(out, "udp")
	}
	return out
}

func (s *Server) fillServerView(v *relayView, nodes []model.Node) {
	r := v.Relay
	v.PendingDeploy = s.pendingDeployOf(context.Background(), r)
	v.SecurityGroupPorts = relay.SecurityGroupText(r)
	v.PortsOutsideRange = relay.OutsideRange(r)
	if v.PortsOutsideRange == nil {
		v.PortsOutsideRange = []string{}
	}
	v.PortRangeFree = relay.FreeInRange(r)
	v.PublicListenPort = r.PublicPort(r.ListenPort)
	v.Inbounds = []inboundView{}
	if r.ViaRelayID != nil {
		v.ViaRelayName = "#" + strconv.FormatInt(*r.ViaRelayID, 10)
		if via, err := s.st.GetRelay(context.Background(), *r.ViaRelayID); err == nil {
			v.ViaRelayName = via.Name
		}
	}
	v.ViaExtras = []viaRef{}
	if len(r.ViaExtraIDs) > 0 {
		names := map[int64]string{}
		if all, err := s.st.ListRelays(context.Background()); err == nil {
			for _, x := range all {
				names[x.ID] = x.Name
			}
		}
		for _, id := range r.ViaExtraIDs {
			name, ok := names[id]
			if !ok {
				name = "#" + strconv.FormatInt(id, 10)
			}
			v.ViaExtras = append(v.ViaExtras, viaRef{ID: id, Name: name})
		}
	}
	if r.SSHViaID != nil {
		v.SSHViaName = "#" + strconv.FormatInt(*r.SSHViaID, 10)
		if via, err := s.st.GetRelay(context.Background(), *r.SSHViaID); err == nil {
			v.SSHViaName = via.Name
		}
	}
	var sec model.ServerSecrets
	if len(r.InboundSecrets) > 0 {
		sec, _ = s.sealer.OpenSecrets(r.ID, r.InboundSecrets)
	}
	for _, sp := range r.Inbounds {
		iv := inboundView{InboundSpec: sp, PublicPort: r.PublicPort(sp.Port), Label: relay.InboundLabel(sp), L4: l4Names(relay.L4Of(sp))}
		for _, n := range nodes {
			if n.ServerID != nil && *n.ServerID == r.ID && n.ServerInbound == sp.Key && !n.IsTwin() {
				id := n.ID
				iv.NodeID, iv.NodeName, iv.LastDelayMs = &id, n.Name, n.LatencyMs
			}
		}
		if is, ok := sec.Inbounds[sp.Key]; ok && sp.Security == "reality" {
			iv.RealityPublicKey = is.RealityPublic
		}
		if sp.Protocol == "naive" && sec.NaiveCert != nil {
			t := sec.NaiveCert.NotAfter
			iv.CertNotAfter = &t
		} else if sec.Cert != nil && sp.Security == "tls" && sp.TLSMode != "acme" {
			t := sec.Cert.NotAfter
			iv.CertNotAfter = &t
		}
		v.Inbounds = append(v.Inbounds, iv)
	}
}

// parseVia decodes viaRelayId (presence-aware): absent → keep, null/0 → clear.
func parseVia(raw json.RawMessage) (id *int64, set bool, problem string) {
	if raw == nil {
		return nil, false, ""
	}
	t := strings.TrimSpace(string(raw))
	if t == "null" || t == "0" {
		return nil, true, ""
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 0 {
		return nil, false, "viaRelayId 必须是中转机 id 或 null"
	}
	return &n, true, ""
}

// applyServerFields validates f and applies it to rl (prev = stored record
// on update, nil on create). all = every relays row (via relay lookup).
func (s *Server) applyServerFields(f serverFields, rl *model.Relay, prev *model.Relay, all []model.Relay) []string {
	var p []string
	naive := s.naiveOK()
	if f.RoleRelay != nil {
		rl.RoleRelay = *f.RoleRelay
	}
	if f.NATPorts != nil {
		if q := relay.ValidateNATPorts(*f.NATPorts); q != nil {
			return q
		}
		rl.NATPorts = append([]model.NATPort{}, *f.NATPorts...)
		if prev != nil {
			// What the new list does not forward gets another port. (Ports
			// named in f.Inbounds replace these and are checked instead.)
			relay.DropUnmappedPorts(rl)
		}
	}
	if f.PortRange != nil {
		v, err := relay.NormalizePortRange(*f.PortRange)
		if err != nil {
			return []string{"放行的端口区间无效：" + err.Error()}
		}
		rl.PortRange = v
	}
	if rl.RoleRelay && rl.ListenPort == 0 && !rl.IsNAT() {
		rl.ListenPort = relay.PickListenPort(*rl)
	}
	if f.FirewallAuto != nil {
		rl.FirewallAuto = *f.FirewallAuto
	}
	if f.ExitAllowPrivate != nil {
		rl.ExitAllowPrivate = *f.ExitAllowPrivate
	}
	if prev == nil {
		rl.KeepDirect = true
	}
	if f.KeepDirect != nil {
		rl.KeepDirect = *f.KeepDirect
	}
	if f.ExitDNS != nil {
		v := strings.TrimSpace(*f.ExitDNS)
		if err := relay.ValidateExitDNS(v); err != nil {
			p = append(p, fmt.Sprintf("出口 DNS %q 无效：%v", v, err))
		} else {
			rl.ExitDNS = v
		}
	}
	if via, set, problem := parseVia(f.ViaRelayID); problem != "" {
		p = append(p, problem)
	} else if set {
		rl.ViaRelayID = via
	}
	// 额外中转: an extra relay made the primary one swaps with it (the old
	// primary takes its place in the list)
	if prev != nil && rl.ViaRelayID != nil && prev.ViaRelayID != nil && *rl.ViaRelayID != *prev.ViaRelayID &&
		slices.Contains(prev.ViaExtraIDs, *rl.ViaRelayID) {
		if f.ViaExtraIDs != nil {
			p = append(p, "更换主中转和修改额外中转请分两次保存")
		} else {
			ex := slices.Clone(prev.ViaExtraIDs)
			ex[slices.Index(ex, *rl.ViaRelayID)] = *prev.ViaRelayID
			rl.ViaExtraIDs = ex
		}
	} else if f.ViaExtraIDs != nil {
		rl.ViaExtraIDs = slices.Clone(*f.ViaExtraIDs)
	}
	if rl.ViaExtraIDs == nil {
		rl.ViaExtraIDs = []int64{}
	}
	p = append(p, viaExtraProblems(*rl, prev, all)...)
	if rl.ViaRelayID != nil {
		found := false
		for _, x := range all {
			if x.ID == *rl.ViaRelayID {
				found = true
				if !x.HasRelayRole() {
					p = append(p, fmt.Sprintf("服务器 %s 没有开启中转功能", x.Name))
				}
			}
		}
		if !found {
			p = append(p, fmt.Sprintf("中转机 #%d 不存在", *rl.ViaRelayID))
		}
		if prev != nil && *rl.ViaRelayID == prev.ID {
			p = append(p, "不能经过自己中转")
		}
	}
	if f.Inbounds != nil {
		if len(*f.Inbounds) > 32 {
			return append(p, "一台服务器最多 32 个协议")
		}
		old := map[string]model.InboundSpec{}
		if prev != nil {
			for _, sp := range prev.Inbounds {
				old[sp.Key] = sp
			}
		}
		out := make([]model.InboundSpec, 0, len(*f.Inbounds))
		ids := make([]string, 0, len(*f.Inbounds))
		for _, x := range *f.Inbounds {
			sp := x.InboundSpec
			sp.Protocol = strings.ToLower(strings.TrimSpace(sp.Protocol))
			if x.CatalogID != "" {
				merged, ok := relay.ApplyPreset(x.CatalogID, sp, naive)
				if !ok {
					p = append(p, fmt.Sprintf("未知的协议模板 %q", x.CatalogID))
					continue
				}
				if (rl.IsNAT() || relay.HasPortRange(*rl)) && x.Port == 0 {
					merged.Port = 0 // the preset's 443 is not a forwarded port, nor in the 放行的端口区间
				}
				sp = merged
			}
			if sp.Key != "" {
				o, ok := old[sp.Key]
				if !ok {
					p = append(p, fmt.Sprintf("未知的协议标识 %q（新增的协议不要带 key）", sp.Key))
					continue
				}
				switch {
				case sp.Port == 0:
					sp.Port, sp.PortAuto = o.Port, o.PortAuto
					if rl.IsNAT() && !relay.NATHas(*rl, sp.Port) {
						sp.Port = 0 // assigned below
					}
				case sp.Port == o.Port:
					sp.PortAuto = o.PortAuto
				default:
					sp.PortAuto = false
				}
				if sp.InnerPort == 0 {
					sp.InnerPort = o.InnerPort
				}
				if sp.Path == "" {
					sp.Path = o.Path
				}
				if sp.ServiceName == "" {
					sp.ServiceName = o.ServiceName
				}
			} else {
				sp.PortAuto = false
			}
			relay.NormalizeInbound(&sp)
			out = append(out, sp)
			ids = append(ids, x.CatalogID)
		}
		relay.AssignKeys(out, ids)
		rl.Inbounds = out
	}
	if rl.Inbounds == nil {
		rl.Inbounds = []model.InboundSpec{}
	}
	if rl.IsNAT() && rl.RoleRelay && prev != nil && !prev.RoleRelay && !relay.RelayPortFree(*rl) {
		rl.ListenPort = 0 // kept from when the role was last on
	}
	relay.AssignPorts(rl)
	return append(p, relay.ValidateServer(*rl, naive)...)
}

// viaExtraProblems checks the extra relays of rl (prev = stored record on
// update, nil on create).
func viaExtraProblems(rl model.Relay, prev *model.Relay, all []model.Relay) []string {
	if len(rl.ViaExtraIDs) == 0 {
		return nil
	}
	if len(rl.ViaExtraIDs) > model.MaxViaExtras {
		return []string{fmt.Sprintf("最多再加 %d 台中转", model.MaxViaExtras)}
	}
	byID := map[int64]model.Relay{}
	for _, x := range all {
		byID[x.ID] = x
	}
	name := func(id int64) string {
		if x, ok := byID[id]; ok {
			return x.Name
		}
		return "#" + strconv.FormatInt(id, 10)
	}
	if rl.ViaRelayID == nil {
		names := make([]string, len(rl.ViaExtraIDs))
		for i, id := range rl.ViaExtraIDs {
			names[i] = name(id)
		}
		return []string{"还有额外中转（" + strings.Join(names, "、") + "）：请先去掉它们，或者先选一台主中转"}
	}
	var p []string
	seen := map[int64]bool{}
	for _, id := range rl.ViaExtraIDs {
		x, ok := byID[id]
		switch {
		case !ok:
			p = append(p, fmt.Sprintf("中转机 #%d 不存在", id))
		case prev != nil && id == prev.ID:
			p = append(p, "不能经过自己中转")
		case id == *rl.ViaRelayID:
			p = append(p, x.Name+" 已经是主中转")
		case seen[id]:
			p = append(p, x.Name+" 重复了")
		case !x.HasRelayRole():
			p = append(p, fmt.Sprintf("服务器 %s 没有开启中转功能", x.Name))
		}
		seen[id] = true
	}
	return p
}

// generatedNodeRefs lists refs to generated nodes of server whose key is
// not in keep (nil = all).
func generatedNodeRefs(in snapshotLike, server int64, keep map[string]bool) []string {
	var refs []string
	for _, n := range in.nodes {
		if n.ServerID == nil || *n.ServerID != server || (keep != nil && keep[n.ServerInbound]) {
			continue
		}
		if msg := nodeRefMessage(n.ID, in.devices, in.nodes, in.global, in.settings); msg != "" {
			refs = append(refs, "节点「"+n.Name+"」"+strings.TrimSuffix(msg, "，无法删除"))
		}
	}
	return refs
}

// wantsDirectTwins reports whether the gateway has direct twins of the
// generated nodes of r (保留直连节点, v0.30): r goes through a relay and
// keeps them.
func wantsDirectTwins(r model.Relay) bool { return r.ViaRelayID != nil && r.KeepDirect }

// directTwinRefs lists refs to the direct twins of server: devices, rules
// and settings (nodeRefMessage) and 规则方案 (rule targets, custom group
// members; model.ProfileRefersToNode). A twin that goes never comes back
// with the same id, so a 规则方案 pointing at it would block that traffic
// on the devices that use it.
func directTwinRefs(in snapshotLike, profiles []model.RuleProfile, server int64) []string {
	return twinRefs(in, profiles, server, func(n model.Node) bool { return n.DirectTwin })
}

// viaTwinRefs is directTwinRefs for the relay variants of server through
// the relays in relays (额外中转).
func viaTwinRefs(in snapshotLike, profiles []model.RuleProfile, server int64, relays map[int64]bool) []string {
	return twinRefs(in, profiles, server, func(n model.Node) bool {
		return n.ViaTwin && n.RelayID != nil && relays[*n.RelayID]
	})
}

// twinRefs lists refs to the generated nodes of server that pick picks
// (directTwinRefs).
func twinRefs(in snapshotLike, profiles []model.RuleProfile, server int64, pick func(model.Node) bool) []string {
	var refs []string
	for _, n := range in.nodes {
		if n.ServerID == nil || *n.ServerID != server || !pick(n) {
			continue
		}
		var parts []string
		if msg := nodeRefMessage(n.ID, in.devices, in.nodes, in.global, in.settings); msg != "" {
			parts = append(parts, strings.TrimSuffix(strings.TrimPrefix(msg, "被"), " 使用，无法删除"))
		}
		for _, p := range profiles {
			if model.ProfileRefersToNode(p, n.ID) {
				parts = append(parts, "规则方案「"+p.Name+"」")
			}
		}
		if len(parts) > 0 {
			refs = append(refs, "节点「"+n.Name+"」被"+strings.Join(parts, "、")+" 使用")
		}
	}
	return refs
}

// autoNodeName is the name a deploy gives the node of inbound sp of r
// (generatedNodes).
func autoNodeName(r model.Relay, sp model.InboundSpec) string {
	name := sp.Name
	if name == "" {
		name = r.Name + " · " + relay.InboundLabel(sp)
	}
	return truncRunes(name, maxNodeName)
}

// autoNodeNames are the names that still count as automatic for the node
// of inbound sp of r at a deploy: r's name with any label of the protocol
// (the node follows a transport / security change then, not before).
func autoNodeNames(r model.Relay, sp model.InboundSpec) []string {
	if sp.Name != "" {
		return nil
	}
	var out []string
	for _, l := range relay.InboundLabels(sp.Protocol) {
		out = append(out, truncRunes(r.Name+" · "+l, maxNodeName))
	}
	return out
}

// nodeRenames maps the inbound keys of next whose node follows a renamed
// server or protocol name (PUT, applied at once). The label (transport,
// security) stays the one of prev: the node's outbound changes only at the
// next deploy, which renames it then (autoNodeNames).
func nodeRenames(prev, next model.Relay) map[string]store.NodeRename {
	old := map[string]model.InboundSpec{}
	for _, sp := range prev.Inbounds {
		old[sp.Key] = sp
	}
	out := map[string]store.NodeRename{}
	for _, sp := range next.Inbounds {
		o, ok := old[sp.Key]
		if !ok || (prev.Name == next.Name && o.Name == sp.Name) {
			continue
		}
		same := o
		same.Name = sp.Name
		nr := store.NodeRename{Old: autoNodeName(prev, o), New: autoNodeName(next, same)}
		if o.Name == "" && sp.Name == "" && prev.Name != next.Name {
			// also names from an older label or an earlier server name
			// that are still "<server> · …"
			nr.OldPrefix, nr.NewPrefix = prev.Name+" · ", next.Name+" · "
		}
		if nr.Old != nr.New {
			out[sp.Key] = nr
		}
	}
	return out
}

// viaRelayUsers names the servers whose generated nodes go through id: as
// their relay (primary) or one of their extra relays (extra).
func viaRelayUsers(relays []model.Relay, id int64) (primary, extra []string) {
	for _, r := range relays {
		if r.ID == id {
			continue
		}
		if r.ViaRelayID != nil && *r.ViaRelayID == id {
			primary = append(primary, r.Name)
		} else if slices.Contains(r.ViaExtraIDs, id) {
			extra = append(extra, r.Name)
		}
	}
	sort.Strings(primary)
	sort.Strings(extra)
	return primary, extra
}

// viaRelayUsersText is 「服务器 A 经过它中转；服务器 B 把它当作额外中转」
// ("" = none).
func viaRelayUsersText(primary, extra []string) string {
	var parts []string
	if len(primary) > 0 {
		parts = append(parts, "服务器 "+strings.Join(primary, ", ")+" 经过它中转")
	}
	if len(extra) > 0 {
		parts = append(parts, "服务器 "+strings.Join(extra, ", ")+" 把它当作额外中转")
	}
	return strings.Join(parts, "；")
}

// serverUpdateConflict writes the 409 of a PUT that would remove a used
// inbound or the relay role of a used relay.
func (s *Server) serverUpdateConflict(w http.ResponseWriter, ctx context.Context, prev, next model.Relay) bool {
	snap, err := s.refSnapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return true
	}
	keep := map[string]bool{}
	for _, sp := range next.Inbounds {
		keep[sp.Key] = true
	}
	if refs := generatedNodeRefs(snap, prev.ID, keep); len(refs) > 0 {
		writeCode(w, http.StatusConflict, "inbound_in_use",
			"要移除的协议生成的节点还在被使用："+strings.Join(refs, "；"), map[string]any{"refs": refs})
		return true
	}
	if wantsDirectTwins(prev) && !wantsDirectTwins(next) {
		profiles, err := s.st.ListRuleProfiles(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return true
		}
		if refs := directTwinRefs(snap, profiles, prev.ID); len(refs) > 0 {
			msg := "直连节点还在被使用：" + strings.Join(refs, "；") + "。请先改掉这些出口，或者保留直连节点"
			if next.ViaRelayID == nil {
				// 保留直连节点 is still on: the twins go because the nodes
				// themselves connect directly now
				msg = "去掉中转后直连节点会消失（原来的节点本身就变成直连，用的是同一个地址和端口）：" + strings.Join(refs, "；") +
					"。请先把这些出口改成对应的原节点（名字去掉「" + strings.TrimPrefix(model.DirectTwinSuffix, " ") + "」的那个），再去掉中转"
			}
			writeCode(w, http.StatusConflict, "direct_twin_in_use", msg, map[string]any{"refs": refs})
			return true
		}
	}
	// 额外中转 taken off (an extra made the primary is not taken off): their
	// relay variants go
	removed := map[int64]bool{}
	var removedNames []string
	for _, x := range prev.ViaExtraIDs {
		if slices.Contains(next.ViaExtraIDs, x) || (next.ViaRelayID != nil && *next.ViaRelayID == x) {
			continue
		}
		removed[x] = true
		name := "#" + strconv.FormatInt(x, 10)
		for _, r := range snap.relays {
			if r.ID == x {
				name = r.Name
			}
		}
		removedNames = append(removedNames, name)
	}
	if len(removed) > 0 {
		profiles, err := s.st.ListRuleProfiles(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return true
		}
		if refs := viaTwinRefs(snap, profiles, prev.ID, removed); len(refs) > 0 {
			suffix := strings.TrimPrefix(model.ViaTwinInfix, " ") + removedNames[0]
			if len(removedNames) > 1 {
				suffix = strings.TrimPrefix(model.ViaTwinInfix, " ") + "…"
			}
			msg := "经「" + strings.Join(removedNames, "」「") + "」的节点还在被使用：" + strings.Join(refs, "；") +
				"。请先把这些出口改成对应的原节点（名字去掉「" + suffix + "」的那个），再去掉这条中转"
			writeCode(w, http.StatusConflict, "via_twin_in_use", msg, map[string]any{"refs": refs})
			return true
		}
	}
	if prev.HasRelayRole() && !next.HasRelayRole() {
		var parts []string
		if msg := relayRefMessage(prev.ID, snap.devices, snap.nodes, snap.global, snap.settings); msg != "" {
			parts = append(parts, msg)
		}
		if via := nodesViaRelay(snap.nodes, prev.ID); len(via) > 0 {
			names := make([]string, len(via))
			for i, n := range via {
				names[i] = n.Name
			}
			parts = append(parts, fmt.Sprintf("仍有 %d 个节点经由此中转机：%s", len(via), strings.Join(names, ", ")))
		}
		if txt := viaRelayUsersText(viaRelayUsers(snap.relays, prev.ID)); txt != "" {
			parts = append(parts, txt)
		}
		if ext := extSubsUsing(snap.extSubs, prev.ID, false, true); len(ext) > 0 {
			parts = append(parts, strings.Join(ext, "、")+"选了它")
		}
		if len(parts) > 0 {
			writeCode(w, http.StatusConflict, "relay_in_use", "不能关闭中转功能："+strings.Join(parts, "；"), nil)
			return true
		}
	}
	return false
}

// saveServerFields persists the server part of next (secrets for new
// inbounds generated, kept for existing ones).
func (s *Server) saveServerFields(ctx context.Context, prev, next model.Relay) (model.Relay, error) {
	cfg := store.ServerConfig{RoleRelay: next.RoleRelay, Inbounds: next.Inbounds, ViaRelayID: next.ViaRelayID,
		FirewallAuto: next.FirewallAuto, ExitAllowPrivate: next.ExitAllowPrivate, ExitDNS: next.ExitDNS, NATPorts: next.NATPorts}
	if next.PortRange != prev.PortRange {
		pr := next.PortRange
		cfg.PortRange = &pr
	}
	if next.KeepDirect != prev.KeepDirect {
		kd := next.KeepDirect
		cfg.KeepDirect = &kd
	}
	if !slices.Equal(next.ViaExtraIDs, prev.ViaExtraIDs) {
		ve := slices.Clone(next.ViaExtraIDs)
		if ve == nil {
			ve = []int64{}
		}
		cfg.ViaExtraIDs = &ve
	}
	if next.RoleRelay && next.ListenPort != prev.ListenPort {
		lp := next.ListenPort
		cfg.ListenPort = &lp
	}
	if next.IsExit() {
		sec, err := s.sealer.OpenSecrets(prev.ID, prev.InboundSecrets)
		if err != nil && len(prev.InboundSecrets) > 0 {
			// secrets_lost: keep the unreadable blob untouched so the next deploy
			// still returns the secrets_lost 409 and asks to regenerate.
			return s.st.SetServerConfig(ctx, prev.ID, cfg)
		}
		if err != nil {
			sec = model.ServerSecrets{}
		}
		changed, err := relay.EnsureMaterial(next, &sec, s.now(), false)
		if err != nil {
			return model.Relay{}, err
		}
		if changed || len(prev.InboundSecrets) == 0 {
			blob, err := s.sealer.SealSecrets(prev.ID, sec)
			if err != nil {
				return model.Relay{}, err
			}
			cfg.Secrets = blob
		}
	}
	return s.st.SetServerConfig(ctx, prev.ID, cfg)
}

// initServerSecrets generates and stores the secrets of a new server.
func (s *Server) initServerSecrets(ctx context.Context, r model.Relay) (model.Relay, error) {
	sec := model.ServerSecrets{}
	if _, err := relay.EnsureMaterial(r, &sec, s.now(), true); err != nil {
		return r, err
	}
	blob, err := s.sealer.SealSecrets(r.ID, sec)
	if err != nil {
		return r, err
	}
	if err := s.st.SetServerSecrets(ctx, r.ID, blob); err != nil {
		return r, err
	}
	r.InboundSecrets = blob
	return r, nil
}

func (s *Server) writeServerStoreErr(w http.ResponseWriter, err error) {
	var se *store.ServerExistsError
	var iu *store.InboundInUseError
	switch {
	case errors.As(err, &se):
		writeCode(w, http.StatusConflict, "server_exists", trimSentinel(err, store.ErrConflict), map[string]any{"serverId": se.ID})
	case errors.As(err, &iu):
		writeCode(w, http.StatusConflict, "inbound_in_use", "生成的节点还在被使用："+strings.Join(iu.Refs, "；"), map[string]any{"refs": iu.Refs})
	default:
		s.writeStoreErr(w, err)
	}
}

// ---------------------------------------------------------------------------
// GET /api/servers/catalog
// ---------------------------------------------------------------------------

func (s *Server) handleServerCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entries": relay.Catalog(s.naiveOK()),
		"unsupported": relay.CatalogUnsupported, "realityTargets": relay.RealityTargetChoices,
		"naiveAvailable": s.naiveOK()})
}

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	relays, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := make([]relayView, 0, len(relays))
	for _, x := range relays {
		out = append(out, s.viewRelay(x, nodes))
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out, "relays": out})
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.relayViewByID(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": v, "relay": v})
}

// ---------------------------------------------------------------------------
// POST /api/servers/{id}/reality-check
// ---------------------------------------------------------------------------

func (s *Server) handleRealityCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Credentials *relay.Credentials `json:"credentials"`
		Targets     []string           `json:"targets"`
	}
	if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := r.Context()
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if rl.HostKeyFingerprint == "" {
		writeCode(w, http.StatusConflict, "untrusted", msgUntrusted, nil)
		return
	}
	if len(b.Targets) == 0 {
		for _, sp := range rl.Inbounds {
			if sp.RealityTarget != "" {
				b.Targets = append(b.Targets, sp.RealityTarget)
			}
		}
	}
	if len(b.Targets) == 0 || len(b.Targets) > 8 {
		writeProblems(w, "请填写 1-8 个要检测的网站", nil)
		return
	}
	for _, h := range b.Targets {
		if !relay.ValidSiteHost(h) {
			writeProblems(w, fmt.Sprintf("伪装网站 %q 无效：请填写域名", h), nil)
			return
		}
	}
	rl.AuthType = credsAuthType(rl.AuthType, b.Credentials)
	if p := validateCreds(b.Credentials, rl.AuthType); p != nil {
		writeProblems(w, "凭据无效", p)
		return
	}
	creds, ok := s.credsFor(w, rl, b.Credentials)
	if !ok {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	t := relay.Target{Host: rl.Host, Port: rl.SSHPort, User: rl.SSHUser, AuthType: rl.AuthType}
	res, err := relay.RealityCheck(pctx, s.dialerFor(ctx, rl), t, creds, rl.HostKeyFingerprint, b.Targets)
	if err != nil {
		body := relayErrBody(err, "")
		body["error"] = relay.Redact(body["error"].(string), creds.Secrets()...)
		writeJSON(w, http.StatusOK, body)
		return
	}
	type item struct {
		Host  string `json:"host"`
		OK    bool   `json:"ok"`
		Ms    int    `json:"ms"`
		Error string `json:"error"`
	}
	out := []item{}
	for _, x := range res {
		it := item{Host: x.Host, OK: x.OK, Ms: x.Ms}
		if !x.OK {
			it.Error = x.Detail
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": out})
}

// ---------------------------------------------------------------------------
// deploy hooks
// ---------------------------------------------------------------------------

// generatedNodes builds the generated node list of spec with sec.
func generatedNodes(spec model.Relay, sec model.ServerSecrets) ([]store.GeneratedNode, error) {
	var out []store.GeneratedNode
	for _, sp := range relay.SortedInbounds(spec) {
		ob, wr, err := relay.ClientOutbound(spec, sp, sec)
		if err != nil {
			return nil, err
		}
		out = append(out, store.GeneratedNode{InboundKey: sp.Key, Name: autoNodeName(spec, sp), AutoNames: autoNodeNames(spec, sp), Outbound: ob,
			Wrapper: wr, RelayID: spec.ViaRelayID})
	}
	return out, nil
}

// serverHooks returns the control-plane hooks of a server deploy job.
func (s *Server) serverHooks(run *relay.Run, rl model.Relay) relay.ServerHooks {
	id := rl.ID
	return relay.ServerHooks{
		SaveSecrets: func(ctx context.Context, sec model.ServerSecrets) error {
			blob, err := s.sealer.SealSecrets(id, sec)
			if err != nil {
				return err
			}
			return s.st.SetServerSecrets(ctx, id, blob)
		},
		Deployed: func(ctx context.Context, res relay.DeployResult) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			cur, err := s.st.GetRelay(ctx, id)
			if err != nil {
				return err
			}
			// Persist re-picked ports (only the port fields of the deployed keys).
			ports := map[string]model.InboundSpec{}
			for _, sp := range res.Spec.Inbounds {
				ports[sp.Key] = sp
			}
			for i := range cur.Inbounds {
				if d, ok := ports[cur.Inbounds[i].Key]; ok {
					cur.Inbounds[i].Port, cur.Inbounds[i].InnerPort = d.Port, d.InnerPort
				}
			}
			// (ViaExtraIDs, PortRange, KeepDirect nil: kept as they are)
			cfg := store.ServerConfig{RoleRelay: cur.RoleRelay, Inbounds: cur.Inbounds, ViaRelayID: cur.ViaRelayID,
				FirewallAuto: cur.FirewallAuto, ExitAllowPrivate: cur.ExitAllowPrivate, ExitDNS: cur.ExitDNS, NATPorts: cur.NATPorts}
			if cur.RoleRelay {
				lp := res.Spec.ListenPort
				cfg.ListenPort = &lp
			}
			if _, err := s.st.SetServerConfig(ctx, id, cfg); err != nil {
				return err
			}
			now := s.now().UTC()
			dp := &now
			port, ver := res.ListenPort, res.SingBoxVersion
			if err := s.st.SetRelayDeploy(ctx, id, store.RelayDeployState{Status: model.RelayReady, Message: "",
				Arch: strPtr(res.Arch), OS: strPtr(res.OS), SingBoxVersion: &ver, ListenPort: &port, DeployedAt: &dp}); err != nil {
				return err
			}
			return s.st.SetDeployedHash(ctx, id, res.ConfigHash)
		},
		Nodes: func(ctx context.Context, res relay.DeployResult, sec model.ServerSecrets) (map[string]int64, string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			cur, err := s.st.GetRelay(ctx, id)
			if err != nil {
				return nil, "", err
			}
			spec := res.Spec
			spec.Name, spec.ViaRelayID, spec.ServerAddress, spec.Host = cur.Name, cur.ViaRelayID, cur.ServerAddress, cur.Host
			gen, err := generatedNodes(spec, sec)
			if err != nil {
				return nil, "", &relay.Error{Code: relay.CodeSecretsLost, Msg: "生成节点失败：" + err.Error(),
					Hint: "服务器密钥丢失，需要重新生成，已生成的节点会自动更新"}
			}
			created, updated, removed, err := s.st.UpsertServerNodes(ctx, id, gen)
			if err != nil {
				var iu *store.InboundInUseError
				if errors.As(err, &iu) {
					return nil, "", &relay.Error{Code: "inbound_in_use", Msg: "生成的节点还在被使用：" + strings.Join(iu.Refs, "；")}
				}
				return nil, "", &relay.Error{Code: relay.CodeInternal, Msg: "保存节点失败：" + err.Error()}
			}
			apply := s.applyLocked(ctx, "部署服务器 "+cur.Name)
			run.SetApplyResult(apply)
			nodes, err := s.st.ListNodes(ctx)
			if err != nil {
				return nil, "", err
			}
			ids := sourceNodeIDs(nodes, id, false, 0)
			msg := fmt.Sprintf("新增 %d 个、更新 %d 个节点", len(created), len(updated))
			if len(removed) > 0 {
				msg += fmt.Sprintf("，删除 %d 个", len(removed))
			}
			return ids, msg, nil
		},
		Delays: func(ctx context.Context, res relay.DeployResult, nodes map[string]int64) (map[string]int, map[string]string, int, bool) {
			if !s.rt.Status().Running {
				return nil, nil, -1, true
			}
			st, err := s.st.GetSettings(ctx)
			if err != nil {
				return nil, nil, -1, true
			}
			// the 「· 经 X」 variants too (额外中转): a security group that lets
			// only the main relay in shows on them right away. They are not
			// part of the result.
			all := map[string]int64{}
			maps.Copy(all, nodes)
			if ns, err := s.st.ListNodes(ctx); err == nil {
				maps.Copy(all, variantNodeIDs(ns, id))
			}
			ms, errs := s.delayNodes(ctx, all, st.LatencyTestURL)
			for k := range all {
				if _, ok := nodes[k]; !ok {
					delete(ms, k)
					delete(errs, k)
				}
			}
			relayMs := -1
			if res.Spec.RoleRelay {
				if d, err := s.rt.Delay(ctx, compiler.OutboundTag(model.RelayRef(id)), st.LatencyTestURL, relayDelayTimeout); err == nil {
					relayMs = d
				}
			}
			best := relayMs
			for _, v := range ms {
				if v >= 0 && (best < 0 || v < best) {
					best = v
				}
			}
			_ = s.st.SetRelayCheck(ctx, id, best, s.now().UTC(), model.RelayReady, "")
			return ms, errs, relayMs, false
		},
	}
}

// delayNodes tests node outbounds (in parallel, ≤8) and records latency.
func (s *Server) delayNodes(ctx context.Context, nodes map[string]int64, testURL string) (map[string]int, map[string]string) {
	type res struct {
		key string
		ms  int
		err string
	}
	ch := make(chan res, len(nodes))
	sem := make(chan struct{}, maxHealthNodes)
	for k, id := range nodes {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			ms, err := s.rt.Delay(ctx, compiler.OutboundTag(model.NodeRef(id)), testURL, relayDelayTimeout)
			r := res{key: k, ms: ms}
			if err != nil {
				r.ms, r.err = -1, cleanErr(err)
			}
			_ = s.st.SetNodeLatency(context.WithoutCancel(ctx), id, r.ms)
			ch <- r
		}()
	}
	ms, errs := map[string]int{}, map[string]string{}
	for range nodes {
		r := <-ch
		ms[r.key] = r.ms
		if r.err != "" {
			errs[r.key] = r.err
		}
	}
	return ms, errs
}

// sourceNodeIDs maps each inbound key of server id to the node it generated
// (never a 「· 直连」 twin or a 「· 经 X」 variant, whose ids are higher):
// enabled ones only with enabledOnly, at most max (0 = all).
func sourceNodeIDs(nodes []model.Node, id int64, enabledOnly bool, max int) map[string]int64 {
	ids := map[string]int64{}
	for _, n := range nodes {
		if n.ServerID != nil && *n.ServerID == id && !n.IsTwin() && (n.Enabled || !enabledOnly) && (max == 0 || len(ids) < max) {
			ids[n.ServerInbound] = n.ID
		}
	}
	return ids
}

// variantNodeIDs are the enabled 「· 经 X」 variants (额外中转) of server id,
// keyed apart from any inbound key (delayNodes).
func variantNodeIDs(nodes []model.Node, id int64) map[string]int64 {
	ids := map[string]int64{}
	for _, n := range nodes {
		if n.ServerID != nil && *n.ServerID == id && n.ViaTwin && n.Enabled {
			ids[variantDelayKey(n.ID)] = n.ID
		}
	}
	return ids
}

// variantDelayKey: no inbound key starts with "~" (relay.SubHopKey).
func variantDelayKey(id int64) string { return "~via:" + strconv.FormatInt(id, 10) }

// checkServer is the health check of a server with exit inbounds: the
// relay port (RoleRelay) plus the delay of ≤8 generated nodes.
func (s *Server) checkServer(ctx context.Context, rl model.Relay) (tcp checkOutcome, delay checkOutcome, items []map[string]any) {
	if rl.RoleRelay {
		tcp, delay = s.checkRelayOnly(ctx, rl)
	}
	nodes, _ := s.st.ListNodes(ctx)
	ids := sourceNodeIDs(nodes, rl.ID, true, maxHealthNodes)
	items = []map[string]any{}
	if len(ids) == 0 || !s.rt.Status().Running {
		return tcp, delay, items
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return tcp, delay, items
	}
	ms, errs := s.delayNodes(ctx, ids, st.LatencyTestURL)
	ok, best := 0, -1
	keys := make([]string, 0, len(ms))
	for k := range ms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := ms[k]
		items = append(items, map[string]any{"key": k, "nodeId": ids[k], "delayMs": v, "error": errs[k]})
		if v >= 0 {
			ok++
			if best < 0 || v < best {
				best = v
			}
		}
	}
	if delay.OK && (best < 0 || delay.LatencyMs < best) {
		best = delay.LatencyMs
	}
	status, msg := rl.Status, rl.StatusMessage
	if rl.Status == model.RelayReady || rl.Status == model.RelayUnreachable {
		switch {
		case ok == len(ms):
			status, msg = model.RelayReady, ""
		case ok == 0 && !delay.OK:
			status = model.RelayUnreachable
			msg = "所有协议都连不上。请确认服务器在运行。" + relay.OpenPortsHint(rl)
		default:
			status, msg = model.RelayReady, fmt.Sprintf("%d/%d 个协议可用", ok, len(ms))
			failed := map[string]string{}
			for _, k := range keys {
				if ms[k] < 0 {
					failed[k] = errs[k]
				}
			}
			// only next to a protocol that works: with none, the relay port
			// answering says nothing about UDP
			if h := relay.UDPBlockedHint(rl, failed); h != "" && ok > 0 {
				msg += "。" + h
			}
		}
	}
	if w := naiveCertWarning(s, rl); w != "" && msg == "" {
		msg = w
	}
	if s.jobs.Active(rl.ID) == "" {
		_ = s.st.SetRelayCheck(context.WithoutCancel(ctx), rl.ID, best, s.now().UTC(), status, msg)
	}
	return tcp, delay, items
}

func naiveCertWarning(s *Server, rl model.Relay) string {
	has := false
	for _, sp := range rl.Inbounds {
		has = has || sp.Protocol == "naive"
	}
	if !has || len(rl.InboundSecrets) == 0 {
		return ""
	}
	sec, err := s.sealer.OpenSecrets(rl.ID, rl.InboundSecrets)
	if err != nil || sec.NaiveCert == nil {
		return ""
	}
	if sec.NaiveCert.NotAfter.Sub(s.now()) < relay.NaiveWarnBefore {
		return "Naive 证书快到期了，点「重新部署」即可自动续期"
	}
	return ""
}

// runServerDeploy is the deploy job of a server with exit inbounds.
func (s *Server) runServerDeploy(jctx context.Context, run *relay.Run, req relay.DeployRequest) error {
	id := req.Relay.ID
	bg := context.WithoutCancel(jctx)
	req.Hooks = s.serverHooks(run, req.Relay)
	deployed := false
	if d := req.Hooks.Deployed; d != nil {
		req.Hooks.Deployed = func(ctx context.Context, res relay.DeployResult) error {
			err := d(ctx, res)
			if err == nil {
				err = s.subDeployed(ctx, req, res)
			}
			deployed = deployed || err == nil
			return err
		}
	}
	res, err := relay.Deploy(jctx, run, req)
	if err == nil {
		s.subReachable(bg, req, res)
		return nil
	}
	var re *relay.Error
	errors.As(err, &re)
	adopting := req.Legacy != nil
	if !adopting && re != nil && (re.Code == relay.CodeUnreachablePort || re.Code == relay.CodeChainUnreachable) {
		// The service runs (Deployed already recorded it): keep the nodes,
		// mark the server unreachable.
		_ = s.st.SetRelayCheck(bg, id, -1, s.now().UTC(), model.RelayUnreachable, re.Hint)
		s.subReachable(bg, req, res)
		return err
	}
	if deployed {
		// The new config runs but a later step (nodes, or a cancel) failed:
		// the generated nodes may not match it yet, so keep 「立即部署」
		// offered (pendingDeploy) instead of the hash written by Deployed.
		if herr := s.st.SetDeployedHash(bg, id, ""); herr != nil {
			s.log.Warn("server: reset deployed hash", "server", id, "err", herr)
		}
	}
	msg := err.Error()
	if re != nil {
		msg = re.Msg
		if re.Code == relay.CodeCanceled {
			msg = "部署已取消"
		}
	}
	msg = relay.Redact(msg, append(req.Credentials.Secrets(), req.Relay.Key)...)
	msg = run.Redact(msg) // server secrets (incl. material generated during the job)
	st := store.RelayDeployState{Status: model.RelayFailed, Message: msg}
	if adopting {
		// A failed takeover is rolled back to the old install (even when
		// only the final reachability check failed), so Switchyard's config
		// does not run there: undo the deployed mark Deployed wrote, or the
		// panel would show it deployed and auto-redeploys onto the old
		// service would follow.
		if deployed {
			prev := req.Relay.DeployedAt
			st.DeployedAt = &prev
		}
		st.Message = "接管失败（已尝试恢复旧服务，详见部署记录）：" + msg
		if res.ReportState == relay.ReportStateOK || res.ReportState == relay.ReportStateWaiting {
			// the rollback restores the server's files from before: the
			// new token's report.json is gone again
			if herr := s.st.SetRelayReportHash(bg, id, ""); herr != nil {
				s.log.Warn("server: clear report token", "server", id, "err", herr)
			}
			s.stat.forgetAgent(id)
		}
	}
	if derr := s.st.SetRelayDeploy(bg, id, st); derr != nil {
		s.log.Warn("server: record failure", "server", id, "err", derr)
	}
	s.log.Info("server deploy failed", "server", id, "code", codeOf(err))
	return err
}
