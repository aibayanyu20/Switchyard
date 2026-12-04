package configcheck

import (
	"slices"

	"switchyard/internal/model"
)

// all runs every check of one subject.
func (s *subject) all(shadows map[string][]string) []Finding {
	out, _ := s.conflicts()
	out = append(out, s.exitFindings()...)
	out = append(out, s.failoverFindings()...)
	out = append(out, s.profileFindings()...)
	out = append(out, s.collapsedFindings()...)
	out = append(out, s.subDNSFindings()...)
	out = append(out, s.gwIPOnlyFindings()...)
	out = append(out, s.gwShadowFindings(shadows)...)
	out = append(out, s.gwRemoteSetFindings()...)
	return out
}

// Run checks the whole configuration: the global rules, every enabled
// device, the gateway's unknown devices (when the gateway is on and lets
// them through), every rule profile, and the gateway / system settings.
// A finding about global rules only is reported once (the first subject
// that has it), not again for every device that inherits them.
func Run(in Input) []Finding {
	x := newIndex(&in)
	shadows := MirrorShadows(in.GatewayConfig, in.Settings.RuleSets)
	out := gatewayFindings(&in)
	used := map[int64]bool{}
	seen := map[string]int{} // key → index in out
	for _, s := range subjects(&in, x) {
		if s.Kind != subProfile {
			for _, u := range s.exitUses() {
				for _, r := range model.Members(u.out, u.backups) {
					if id, ok := r.NodeID(); ok {
						used[id] = true
					}
				}
			}
		}
		for _, f := range s.all(shadows) {
			if s.Kind != subProfile && f.allGlobal() {
				// reported once; a subject on whose path it is more
				// serious (e.g. ip_only_proxy with a node default) wins
				if i, ok := seen[f.key]; ok {
					if sevRank(f.Severity) < sevRank(out[i].Severity) {
						out[i] = f
					}
					continue
				}
				seen[f.key] = len(out)
			}
			out = append(out, f)
		}
	}
	out = append(out, nodeHostnameFinding(&in, used)...)
	Sort(out)
	if out == nil {
		out = []Finding{}
	}
	return out
}

// subjectFindings runs one subject alone (nil subject: none).
func subjectFindings(in *Input, s *subject) []Finding {
	if s == nil {
		return []Finding{}
	}
	out := s.all(s.shadows())
	Sort(out)
	if out == nil {
		out = []Finding{}
	}
	return out
}

// ForDevice returns the findings of device id (any device, enabled or
// not; [] when it does not exist).
func ForDevice(in Input, id int64) []Finding {
	x := newIndex(&in)
	for _, d := range in.Devices {
		if d.ID == id {
			return subjectFindings(&in, deviceSubject(&in, x, d))
		}
	}
	return []Finding{}
}

// ForGlobal returns the findings of the global rule list.
func ForGlobal(in Input) []Finding {
	return subjectFindings(&in, globalSubject(&in, newIndex(&in)))
}

// ForUnknown returns the findings of the gateway's unknown devices ([]
// when the gateway is off or blocks them).
func ForUnknown(in Input) []Finding {
	return subjectFindings(&in, unknownSubject(&in, newIndex(&in)))
}

// ForProfile returns the findings of rule profile id.
func ForProfile(in Input, id int64) []Finding {
	x := newIndex(&in)
	i := slices.IndexFunc(in.Profiles, func(p Profile) bool { return p.Profile.ID == id })
	if i < 0 {
		return []Finding{}
	}
	return subjectFindings(&in, profileSubject(&in, x, &in.Profiles[i]))
}
