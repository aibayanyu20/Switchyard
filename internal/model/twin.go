package model

// 保留直连节点 (v0.29 in subscriptions, v0.30 on the gateway): the direct
// twin of a node that goes through its server's relay.

// DirectTwinSuffix ends the name of a direct twin: "<node> · 直连".
const DirectTwinSuffix = " · 直连"

// MaxNodeName is the longest node name (in runes) the API accepts.
const MaxNodeName = 128

// DirectTwinName is the name of the direct twin of the node named name:
// "<name> · 直连", the name cut (never the suffix) to fit MaxNodeName.
func DirectTwinName(name string) string {
	suffix := []rune(DirectTwinSuffix)
	r := []rune(name)
	if max := MaxNodeName - len(suffix); len(r) > max {
		r = r[:max]
	}
	return string(r) + DirectTwinSuffix
}

// ViaTwinInfix joins a node name and an extra relay's name in the name of
// a relay variant (Node.ViaTwin): "<node> · 经 <relay>".
const ViaTwinInfix = " · 经 "

// ViaTwinName is the name of the variant of the node named name by way of
// the relay named relay: "<name> · 经 <relay>". To fit MaxNodeName the
// name is cut first; the relay name only when the suffix alone is too
// long. " · 经 " is never dropped.
func ViaTwinName(name, relay string) string {
	infix := []rune(ViaTwinInfix)
	rr := []rune(relay)
	if max := MaxNodeName - len(infix); len(rr) > max {
		rr = rr[:max]
	}
	r := []rune(name)
	if max := MaxNodeName - len(infix) - len(rr); len(r) > max {
		r = r[:max]
	}
	return string(r) + ViaTwinInfix + string(rr)
}

// ProfileRefersToNode reports whether 规则方案 p uses node id: as a rule
// target, its final target or a member of one of its custom groups.
// (Keyword members are not references: they follow the names.) v0.32: the
// final target of a device's private copy is not a use: only subscriptions
// read it, a copy is never offered to one, and its editor hides it.
func ProfileRefersToNode(p RuleProfile, id int64) bool {
	refers := func(t string) bool {
		got, ok := OutboundRef(t).NodeID()
		return ok && got == id
	}
	if !p.Private() && refers(p.FinalTarget) {
		return true
	}
	for _, r := range p.Rules {
		if refers(r.Target) {
			return true
		}
	}
	for _, g := range p.Groups {
		for _, m := range g.Members {
			if refers(m) {
				return true
			}
		}
	}
	return false
}
