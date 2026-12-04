package compiler

import (
	"encoding/json"
	"net"
	"slices"
	"strconv"
)

// RemoteRuleSet is a rule set sing-box downloads itself when it starts.
type RemoteRuleSet struct {
	Tag            string
	Format         string
	URL            string
	UpdateInterval string
	// Exit is the download exit when that is a node or relay: a sing-box
	// config without inbounds (ExitProxyConfig) in which everything goes
	// there. "" = direct.
	Exit string
}

// RemoteRuleSets lists the remote rule sets of a compiled config.
func RemoteRuleSets(cfg []byte) []RemoteRuleSet {
	var c struct {
		DNS struct {
			Servers []json.RawMessage `json:"servers"`
		} `json:"dns"`
		Outbounds []json.RawMessage `json:"outbounds"`
		Route     struct {
			RuleSet []sbRuleSet `json:"rule_set"`
		} `json:"route"`
		HTTPClients []sbHTTPClient `json:"http_clients"`
	}
	if json.Unmarshal(cfg, &c) != nil {
		return nil
	}
	exits := map[string]string{}
	for _, h := range c.HTTPClients {
		if h.Detour != "" {
			exits[h.Tag] = exitConfig(c.DNS.Servers, c.Outbounds, h.Detour)
		}
	}
	var out []RemoteRuleSet
	for _, rs := range c.Route.RuleSet {
		if rs.Type == "remote" {
			out = append(out, RemoteRuleSet{Tag: rs.Tag, Format: rs.Format, URL: rs.URL, UpdateInterval: rs.UpdateInterval, Exit: exits[rs.HTTPClient]})
		}
	}
	return out
}

// exitConfig is the part of a config that reaches the outbound tag: the
// outbound with the ones it goes through, and the direct DNS servers (for the
// address of the node itself).
func exitConfig(dns, outbounds []json.RawMessage, tag string) string {
	type ref struct {
		Tag    string `json:"tag"`
		Detour string `json:"detour"`
	}
	chain := []json.RawMessage{}
	for next := tag; next != "" && len(chain) <= len(outbounds); {
		cur := next
		next = ""
		for _, raw := range outbounds {
			var o ref
			if json.Unmarshal(raw, &o) == nil && o.Tag == cur {
				chain, next = append(chain, raw), o.Detour
				break
			}
		}
	}
	servers := slices.DeleteFunc(slices.Clone(dns), func(raw json.RawMessage) bool {
		var d ref
		return json.Unmarshal(raw, &d) != nil || d.Detour != ""
	})
	b, err := json.Marshal(map[string]any{
		"log":       map[string]any{"level": "error"},
		"dns":       map[string]any{"servers": servers, "final": dnsDirectTag},
		"outbounds": chain,
		"route":     map[string]any{"final": tag, "default_domain_resolver": dnsDirectTag},
	})
	if err != nil { // cannot happen: the parts come from JSON
		return "{}"
	}
	return string(b)
}

// ExitProxyConfig adds an HTTP proxy on the loopback address listen to a
// RemoteRuleSet.Exit.
func ExitProxyConfig(exit, listen, user, password string) ([]byte, error) {
	host, p, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(exit), &cfg); err != nil {
		return nil, err
	}
	cfg["inbounds"] = []sbInbound{{Type: "mixed", Tag: inboundTag, Listen: host, ListenPort: port,
		Users: []sbUser{{Username: user, Password: password}}}}
	return json.Marshal(cfg)
}
