// Package linkparse turns share links and subscription bodies into nodes.
//
// CONTRACT (used by internal/api):
package linkparse

import "switchyard/internal/model"

// LineError describes one input line that could not be parsed.
type LineError struct {
	Line  int    `json:"line"`  // 1-based line number in the (decoded) input
	Input string `json:"input"` // the offending line, truncated to 120 chars
	Error string `json:"error"` // human readable, Chinese is fine
}

// Parse accepts any of:
//   - one or more share links, one per line (blank lines and lines starting
//     with # are ignored): vless:// vmess:// ss:// trojan:// hysteria2:// hy2://
//     tuic:// socks:// socks5:// http:// https:// anytls://
//   - a base64 (std or URL alphabet, padded or not) blob that decodes to the above
//   - a Clash / Mihomo YAML document with a top-level "proxies:" list
//   - a sing-box JSON config with an "outbounds" array (non-proxy types such as
//     direct/block/dns/selector/urltest are skipped silently)
//
// Every returned node has Name, Protocol, Server, Port, Transport, Security,
// Outbound (valid sing-box outbound JSON without "tag"), ShareLink (for link
// input) and Enabled=true. ID/Source/timestamps are left zero.
// Nodes without a name get "<protocol>-<server>:<port>".
func Parse(input string) (nodes []model.Node, errs []LineError) { return parse(input) }
