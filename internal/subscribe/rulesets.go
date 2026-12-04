package subscribe

// Rule-set files for the clients: a sing-box rule-set source (what
// `sing-box rule-set decompile` prints, or an inline user set) converted to
// the list formats of mihomo (classical text), Shadowrocket and Quantumult X.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// HeadlessRule is the part of a sing-box headless rule the lists can carry.
type HeadlessRule struct {
	Type          string         `json:"type,omitempty"` // "" | logical
	Domain        stringList     `json:"domain,omitempty"`
	DomainSuffix  stringList     `json:"domain_suffix,omitempty"`
	DomainKeyword stringList     `json:"domain_keyword,omitempty"`
	DomainRegex   stringList     `json:"domain_regex,omitempty"`
	IPCIDR        stringList     `json:"ip_cidr,omitempty"`
	Port          intList        `json:"port,omitempty"`
	Invert        bool           `json:"invert,omitempty"`
	Mode          string         `json:"mode,omitempty"` // logical: "and" | "or"
	Rules         []HeadlessRule `json:"rules,omitempty"`
	// Other holds the fields not modelled above (source_ip_cidr, network,
	// process_name …), keyed by JSON name; filled by UnmarshalJSON.
	Other map[string]json.RawMessage `json:"-"`
}

var headlessKnown = map[string]bool{"type": true, "domain": true, "domain_suffix": true, "domain_keyword": true,
	"domain_regex": true, "ip_cidr": true, "port": true, "invert": true, "mode": true, "rules": true}

// UnmarshalJSON decodes the modelled fields and keeps the rest in Other.
func (h *HeadlessRule) UnmarshalJSON(b []byte) error {
	type plain HeadlessRule
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		if !headlessKnown[k] {
			if p.Other == nil {
				p.Other = map[string]json.RawMessage{}
			}
			p.Other[k] = v
		}
	}
	*h = HeadlessRule(p)
	return nil
}

// intList accepts an int or a list of ints (sing-box listable: decompiled
// .srs files print a one-element list as a scalar).
type intList []int

func (l *intList) UnmarshalJSON(b []byte) error {
	var one int
	if json.Unmarshal(b, &one) == nil {
		*l = []int{one}
		return nil
	}
	var many []int
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*l = many
	return nil
}

// stringList accepts a string or a list of strings (sing-box listable).
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*s = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

// RuleSetSource is a sing-box rule-set source file.
type RuleSetSource struct {
	Version int            `json:"version"`
	Rules   []HeadlessRule `json:"rules"`
}

// ParseRuleSetSource parses a rule-set source JSON.
func ParseRuleSetSource(b []byte) (RuleSetSource, error) {
	var s RuleSetSource
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("规则集内容无法解析：%w", err)
	}
	return s, nil
}

// ListFormats are the list formats RuleSetList accepts.
var ListFormats = []string{"clash", "clash-domain", "shadowrocket", "quanx", quanxHost, quanxIP}

// RuleSetList converts src to a list for format. skipped counts entries
// the format cannot carry (logical / inverted rules, regexes for
// Shadowrocket / Quantumult X, ports). quanx-host and quanx-ip are the domain
// and the IP half of quanx. noResolve: see RuleSetRef.NoResolve.
func RuleSetList(src RuleSetSource, format string, noResolve bool) (body []byte, skipped int, err error) {
	half := ""
	if format == quanxHost || format == quanxIP {
		half, format = format, "quanx"
	}
	var b strings.Builder
	write := func(kind, v string) {
		if hasLineBreak(v) {
			skipped++ // would inject extra lines
			return
		}
		if half != "" && (half == quanxIP) != strings.HasPrefix(kind, "IP") {
			return // in the other half
		}
		switch format {
		case "clash-domain": // behavior: domain, mihomo looks names up in a tree
			switch kind {
			case "DOMAIN":
				b.WriteString(v + "\n")
			case "DOMAIN-SUFFIX":
				b.WriteString("+." + v + "\n")
			default:
				skipped++
			}
		case "clash", "shadowrocket":
			b.WriteString(kind + "," + v + "\n")
		case "quanx":
			b.WriteString(kind + "," + v + ",proxy\n")
		}
	}
	switch format {
	case "clash", "clash-domain", "shadowrocket", "quanx":
	default:
		return nil, 0, fmt.Errorf("未知的规则集格式 %q", format)
	}
	for _, r := range src.Rules {
		// logical / inverted rules, ports and any condition the lists cannot
		// carry (process_name, network, source …) would make a plain line
		// match more than the rule does
		if r.Type == "logical" || r.Invert || len(r.Port) > 0 || len(r.Other) > 0 {
			skipped++
			continue
		}
		// domain-ish and ip_cidr entries form ONE OR group in sing-box, so
		// every entry can become its own line (v0.11: domain + ip rules used
		// to be skipped as if they were AND-ed)
		if len(r.Domain)+len(r.DomainSuffix)+len(r.DomainKeyword)+len(r.DomainRegex)+len(r.IPCIDR) == 0 {
			skipped++
			continue
		}
		for _, d := range r.Domain {
			write(pick(format, "DOMAIN", "DOMAIN", "HOST"), strings.ToLower(d))
		}
		for _, d := range r.DomainSuffix {
			d = strings.ToLower(strings.TrimPrefix(d, "."))
			write(pick(format, "DOMAIN-SUFFIX", "DOMAIN-SUFFIX", "HOST-SUFFIX"), d)
		}
		for _, d := range r.DomainKeyword {
			write(pick(format, "DOMAIN-KEYWORD", "DOMAIN-KEYWORD", "HOST-KEYWORD"), strings.ToLower(d))
		}
		for _, d := range r.DomainRegex {
			if format != "clash" {
				skipped++
				continue
			}
			write("DOMAIN-REGEX", d)
		}
		for _, c := range r.IPCIDR {
			if !strings.Contains(c, "/") {
				if strings.Contains(c, ":") {
					c += "/128"
				} else {
					c += "/32"
				}
			}
			kind := "IP-CIDR"
			if strings.Contains(c, ":") {
				kind = pick(format, "IP-CIDR6", "IP-CIDR6", "IP6-CIDR")
			}
			if noResolve && format == "shadowrocket" {
				c += ",no-resolve" // Clash has it on the RULE-SET rule instead
			}
			write(kind, c)
		}
	}
	if half != "" && b.Len() == 0 {
		b.WriteString(quanxEmpty)
	}
	if skipped > 0 {
		return []byte("# 有 " + strconv.Itoa(skipped) + " 条规则无法转换，已跳过\n" + b.String()), skipped, nil
	}
	return []byte(b.String()), 0, nil
}

func pick(format, clash, rocket, quanx string) string {
	switch format {
	case "shadowrocket":
		return rocket
	case "quanx":
		return quanx
	}
	return clash
}
