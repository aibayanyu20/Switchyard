package relay

// Subscribers on self-hosted servers (plan §3 / §5): every exit inbound
// keeps the owner user "u" (Switchyard's own generated node) and gets one
// extra user "s<subscriber id>" per enabled subscriber with its own
// credentials. Shadowsocks (single PSK) and Snell (no users) cannot carry
// subscribers.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

const (
	// FallbackNginx is InboundSpec.Fallback for the camouflage site.
	FallbackNginx = "nginx"
	// CamouflagePort is the loopback port of the camouflage nginx site.
	CamouflagePort = 18080
	// StatsAPIAddr is the loopback Clash API the usage agent reads.
	StatsAPIAddr = "127.0.0.1:19095"
)

// ServerUser is one subscriber on a server.
type ServerUser struct {
	Name  string                         // "s<id>"
	Creds map[string]model.InboundSecret // inbound key → credentials (UUID / Password / Username)
}

// ServerOptions are the per-deploy extras of BuildServerConfigOpts.
type ServerOptions struct {
	Users []ServerUser
	// StatsSecret enables the loopback Clash API (and the per-user route
	// rules) for sy-agent. "" = off.
	StatsSecret string
	// Hop are the subscribers on the 订阅中转 inbound (subhop.go).
	Hop []HopUser
	// Fwd are the 转发端口 (subfwd.go), with their ports.
	Fwd []HopFwd

	// Report turns on the v0.33 状态上报 step (DeployStepsOpts): on every
	// server, relay-only ones too, sy-agent pushes the status to the panel.
	// Off keeps the pre-v0.33 agent step (usage collection on exits only).
	Report bool
	// ReportURL is where sy-agent POSTs its reports (…/sub/agent/report);
	// "" or not ReportURLUsable = reporting impossible (ReportWhy says why,
	// shown as the step's warning; "" = NoReportURLText).
	ReportURL string
	// ReportToken is the fresh bearer token of this deploy (NewReportToken,
	// 64 hex); the panel keeps ReportTokenHash of it (ReportHooks).
	ReportToken string
	ReportWhy   string
}

// SubscriberUserName is the server user name of subscriber id.
func SubscriberUserName(id int64) string { return "s" + strconv.FormatInt(id, 10) }

// ParseUserName returns the subscriber id of a server user name; 0 for
// the owner "u"; ok=false for anything else.
func ParseUserName(n string) (int64, bool) {
	if n == "u" {
		return 0, true
	}
	s, ok := strings.CutPrefix(n, "s")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

// MultiUser reports whether sp can carry subscribers.
func MultiUser(sp model.InboundSpec) bool {
	switch sp.Protocol {
	case "shadowsocks", "snell":
		return false
	}
	return true
}

// NewUserSecret generates subscriber credentials for sp.
func NewUserSecret(sp model.InboundSpec, user string) model.InboundSecret {
	s := model.InboundSecret{}
	switch sp.Protocol {
	case "vless", "vmess":
		s.UUID = NewUUID()
	case "tuic":
		s.UUID, s.Password = NewUUID(), NewPassword()
	case "socks", "mixed", "http", "naive":
		s.Username, s.Password = user, NewPassword()
	default:
		s.Password = NewPassword()
	}
	return s
}

// CredKey is the subscriber credential key of inbound key on server id.
func CredKey(serverID int64, inboundKey string) string {
	return strconv.FormatInt(serverID, 10) + "/" + inboundKey
}

// EnsureUserSecrets fills creds (CredKey → secret) for every multi-user
// inbound and 订阅中转 of every server and drops keys of inbounds that no longer exist.
// It reports whether creds changed.
func EnsureUserSecrets(creds map[string]model.InboundSecret, user string, servers []model.Relay) bool {
	changed := false
	want := map[string]bool{}
	for _, r := range servers {
		if r.RoleRelay {
			k := CredKey(r.ID, SubHopKey)
			want[k] = true
			if !validSSKey(model.RelaySS2022Method, creds[k].Password) {
				creds[k] = model.InboundSecret{Password: NewSS2022Key(model.RelaySS2022Method)}
				changed = true
			}
		}
		for _, sp := range r.Inbounds {
			if !MultiUser(sp) {
				continue
			}
			k := CredKey(r.ID, sp.Key)
			want[k] = true
			cur, ok := creds[k]
			if ok && credFits(sp, cur) {
				continue
			}
			creds[k] = NewUserSecret(sp, user)
			changed = true
		}
	}
	for k := range creds {
		if !want[k] {
			delete(creds, k)
			changed = true
		}
	}
	return changed
}

// credFits reports whether s has what sp needs (the protocol of an inbound
// key may have changed).
func credFits(sp model.InboundSpec, s model.InboundSecret) bool {
	switch sp.Protocol {
	case "vless", "vmess":
		return s.UUID != ""
	case "tuic":
		return s.UUID != "" && s.Password != ""
	case "socks", "mixed", "http", "naive":
		return s.Username != "" && s.Password != ""
	}
	return s.Password != ""
}

// UserView returns sec with the owner credentials of server r replaced by
// the subscriber's (everything else — obfs, Reality, certificates — stays):
// ClientOutbound / ShareLinks on the result give the subscriber's node.
// Inbounds without subscriber credentials are removed.
func UserView(r model.Relay, sec model.ServerSecrets, creds map[string]model.InboundSecret) model.ServerSecrets {
	out := sec
	out.Inbounds = map[string]model.InboundSecret{}
	for _, sp := range r.Inbounds {
		base, ok := sec.Inbounds[sp.Key]
		c, ok2 := creds[CredKey(r.ID, sp.Key)]
		if !ok || !ok2 || !MultiUser(sp) {
			continue
		}
		if c.UUID != "" {
			base.UUID = c.UUID
		}
		base.Password = c.Password
		base.Username = c.Username
		out.Inbounds[sp.Key] = base
	}
	return out
}

// ServerUsersFor builds the ServerUser list of server r from subscriber
// credentials (subscriber id → creds), sorted by id.
func ServerUsersFor(r model.Relay, subs map[int64]map[string]model.InboundSecret) []ServerUser {
	ids := make([]int64, 0, len(subs))
	for id := range subs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var out []ServerUser
	for _, id := range ids {
		u := ServerUser{Name: SubscriberUserName(id), Creds: map[string]model.InboundSecret{}}
		for _, sp := range r.Inbounds {
			if c, ok := subs[id][CredKey(r.ID, sp.Key)]; ok && MultiUser(sp) {
				u.Creds[sp.Key] = c
			}
		}
		if len(u.Creds) > 0 {
			out = append(out, u)
		}
	}
	return out
}

func userNames(users []ServerUser) []string {
	out := make([]string, len(users))
	for i, u := range users {
		out[i] = u.Name
	}
	return out
}

// withUsers appends the subscriber entries to the owner entry tmpl.
func withUsers(sp model.InboundSpec, tmpl obj, users []ServerUser) []obj {
	out := []obj{tmpl}
	if !MultiUser(sp) {
		return out
	}
	for _, u := range users {
		c, ok := u.Creds[sp.Key]
		if !ok {
			continue
		}
		e := obj{}
		for k, v := range tmpl {
			e[k] = v
		}
		if _, ok := e["name"]; ok {
			e["name"] = u.Name
		}
		if _, ok := e["username"]; ok {
			e["username"] = c.Username
			if c.Username == "" {
				e["username"] = u.Name
			}
		}
		if _, ok := e["uuid"]; ok {
			e["uuid"] = c.UUID
		}
		if _, ok := e["password"]; ok {
			e["password"] = c.Password
		}
		if _, ok := e["auth_str"]; ok {
			e["auth_str"] = c.Password
		}
		out = append(out, e)
	}
	return out
}

func secretUser(s model.InboundSecret) string {
	if s.Username != "" {
		return s.Username
	}
	return "u"
}

// UserSecretValues lists every credential value (job-output redaction).
func UserSecretValues(users []ServerUser) []string {
	var out []string
	for _, u := range users {
		for _, c := range u.Creds {
			for _, v := range []string{c.UUID, c.Password} {
				if v != "" {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// Secrets lists every credential value of o (job-output redaction).
func (o ServerOptions) Secrets() []string {
	out := UserSecretValues(o.Users)
	for _, u := range o.Hop {
		out = append(out, u.Key)
	}
	if o.StatsSecret != "" {
		out = append(out, o.StatsSecret)
	}
	if o.ReportToken != "" {
		out = append(out, o.ReportToken)
	}
	return out
}

// UsersHash fingerprints the user set (it is part of what a deploy puts on
// the server: a change makes the server pending).
func UsersHash(users []ServerUser, stats bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "stats=%v;", stats)
	for _, u := range users {
		keys := make([]string, 0, len(u.Creds))
		for k := range u.Creds {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString(u.Name + ":")
		for _, k := range keys {
			c := u.Creds[k]
			b.WriteString(k + "=" + c.UUID + "," + c.Password + "," + c.Username + ";")
		}
	}
	return b.String()
}

// NewStatsSecret returns a random Clash API secret for sy-agent.
func NewStatsSecret() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HasFallback reports whether r needs the camouflage site.
func HasFallback(r model.Relay) bool {
	for _, sp := range r.Inbounds {
		if sp.Protocol == "trojan" && sp.Fallback == FallbackNginx {
			return true
		}
	}
	return false
}
