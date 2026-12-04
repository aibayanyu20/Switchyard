package configcheck

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// A rule that goes direct on a device is a problem only when the profile asked
// for a proxy, not when 直连 is the first choice of its group.
func TestProfileProxyDirect(t *testing.T) {
	group := func(id int64, kind string, members ...string) model.ProfileGroup {
		return model.ProfileGroup{ID: id, Name: "g", Kind: kind, Members: members}
	}
	for _, c := range []struct {
		name   string
		def    model.OutboundRef
		target string
		groups []model.ProfileGroup
		want   string // "" = no finding, else in the detail
	}{
		{"direct itself", "node:1", "direct", nil, ""},
		{"select, direct first", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "direct", "proxy")}, ""},
		{"select, direct first, default direct", "direct", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "direct", "proxy")}, ""},
		{"fallback, direct first", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindFallback, "direct", "proxy")}, ""},
		{"nested, direct first", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "group:6"), group(6, model.GroupKindSelect, "direct")}, ""},
		{"select, proxy first", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "proxy", "direct")}, ""},
		{"proxy, default direct", "direct", "proxy", nil, "默认出口，现在是直连"},
		{"select, proxy first, default direct", "direct", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "proxy", "direct")}, "默认出口，现在是直连"},
		{"server without nodes, then direct", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindSelect, "server:99", "direct")}, "一个节点都没有"},
		{"url-test with only direct left", "node:1", "group:5", []model.ProfileGroup{group(5, model.GroupKindURLTest, "direct", "server:99")}, "一个节点都没有"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := cleanInput()
			d := gwDevice(1, c.def)
			d.Profile = &model.RuleProfile{ID: 4, Name: "p", Groups: c.groups,
				Rules: []model.ProfileRule{{ID: 1, Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"apple.com"}}, Target: c.target}}}
			in.Devices[0] = d
			got := byKind(Run(in), KindProfileProxyDirect)
			if c.want == "" && len(got) > 0 || c.want != "" && (len(got) != 1 || !strings.Contains(got[0].Detail, c.want)) {
				t.Fatalf("want %q, got %+v", c.want, got)
			}
		})
	}
}
