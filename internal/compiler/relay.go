package compiler

// Relays (中转机, v0.7): the shadowsocks-2022 client outbound of a relay and
// the throw-away probe config of the relay "suggest" job.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"

	"switchyard/internal/model"
)

// sbRelayOutbound: field order here = output order (contract).
type sbRelayOutbound struct {
	Type       string `json:"type"`
	Tag        string `json:"tag"`
	Server     string `json:"server"`
	ServerPort int    `json:"server_port"`
	Method     string `json:"method"`
	Password   string `json:"password"`
}

func relayLabel(r model.Relay) string {
	if r.Name != "" {
		return r.Name
	}
	return "#" + strconv.FormatInt(r.ID, 10)
}

// relayOutbound validates r and renders its outbound. The relay's own
// hostname is resolved by route.default_domain_resolver (dns-direct).
func relayOutbound(r model.Relay) (json.RawMessage, error) {
	addr := r.DialAddress()
	if net.ParseIP(addr) == nil && !validHostname(addr) {
		return nil, fmt.Errorf("中转机 %s: 地址 %q 无效", relayLabel(r), addr)
	}
	if r.ListenPort < 1 || r.ListenPort > 65535 {
		return nil, fmt.Errorf("中转机 %s: 端口 %d 无效（1-65535）", relayLabel(r), r.ListenPort)
	}
	if r.Method != model.RelaySS2022Method {
		return nil, fmt.Errorf("中转机 %s: 加密方式 %q 不支持", relayLabel(r), r.Method)
	}
	if k, err := base64.StdEncoding.DecodeString(r.Key); err != nil || len(k) != 16 {
		return nil, fmt.Errorf("中转机 %s: 密钥无效", relayLabel(r))
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(sbRelayOutbound{Type: "shadowsocks", Tag: relayTag(r.ID), Server: addr,
		ServerPort: r.PublicPort(r.ListenPort), Method: r.Method, Password: r.Key}); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSpace(b.Bytes())), nil
}

// ProbeTags returns the probe outbound tags of a node: [direct, viaRelay].
func probeTags(id int64) [2]string {
	s := strconv.FormatInt(id, 10)
	return [2]string{"probe-d-" + s, "probe-r-" + s}
}

func probeConfig(s model.Settings, nodes []model.Node, relay model.Relay, clashListen, secret string) ([]byte, map[int64][2]string, error) {
	v := &validator{}
	dns, err := buildDNS(s.DNSDirect)
	if err != nil {
		v.add("DNS 服务器 %q 无效: %v", s.DNSDirect, err)
	}
	outbounds := []json.RawMessage{json.RawMessage(`{"type":"direct","tag":"direct"}`)}
	raw, err := relayOutbound(relay)
	if err != nil {
		v.add("%v", err)
	} else {
		outbounds = append(outbounds, raw)
	}
	tags := make(map[int64][2]string, len(nodes))
	sorted := slices.Clone(nodes)
	slices.SortFunc(sorted, func(a, b model.Node) int { return cmpInt64(a.ID, b.ID) })
	for _, n := range sorted {
		t := probeTags(n.ID)
		d, err := nodeOutboundTagged(n, t[0], "")
		if err != nil {
			v.add("节点 #%d %s: %v", n.ID, n.Name, err)
			continue
		}
		r, err := nodeOutboundTagged(n, t[1], relayTag(relay.ID))
		if err != nil {
			v.add("节点 #%d %s: %v", n.ID, n.Name, err)
			continue
		}
		outbounds = append(outbounds, d, r)
		tags[n.ID] = t
	}
	if len(v.problems) > 0 {
		return nil, nil, &ValidationError{Problems: v.problems}
	}
	cfg := sbConfig{
		Log:       sbLog{Level: "warn", Timestamp: true},
		DNS:       sbDNS{Servers: dns, Final: dnsDirectTag},
		Inbounds:  []sbInbound{},
		Outbounds: outbounds,
		Route:     sbRoute{Rules: []sbRule{}, DefaultDomainResolver: dnsDirectTag},
		Experimental: &sbExperimental{ClashAPI: &sbClashAPI{ExternalController: clashListen, Secret: secret},
			CacheFile: sbCacheFile{Enabled: false, Path: ""}},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), tags, nil
}
