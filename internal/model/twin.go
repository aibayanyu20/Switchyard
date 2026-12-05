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

// ProfileRefersToNode reports whether 规则方案 p uses node id: as a rule
// target, its final target or a member of one of its custom groups.
// (Keyword members are not references: they follow the names.)
func ProfileRefersToNode(p RuleProfile, id int64) bool {
	refers := func(t string) bool {
		got, ok := OutboundRef(t).NodeID()
		return ok && got == id
	}
	if refers(p.FinalTarget) {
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
