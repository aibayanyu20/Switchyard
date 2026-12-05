package api

// 连接方式 (v0.27): the SSH login to a server can go through another one of
// 我的服务器 (with its saved login), for a machine this host cannot reach or
// whose name it cannot resolve. One hop: the server in between is always
// logged in to directly. There is no fallback to a direct login.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

// viaDialer logs in through server id. Its login is read at every dial: a
// job may start long after the record was loaded.
type viaDialer struct {
	s    *Server
	id   int64
	name string
}

// dialerFor is how the server of rl is logged in to.
func (s *Server) dialerFor(ctx context.Context, rl model.Relay) relay.Dialer {
	if rl.SSHViaID == nil {
		return s.dialer
	}
	d := viaDialer{s: s, id: *rl.SSHViaID, name: fmt.Sprintf("#%d", *rl.SSHViaID)}
	if via, err := s.st.GetRelay(ctx, d.id); err == nil {
		d.name = via.Name
	}
	return d
}

// Through names the server in between (job progress).
func (d viaDialer) Through() string { return d.name }

func (d viaDialer) Dial(ctx context.Context, t relay.Target, c relay.Credentials, wantFP string) (relay.Executor, string, error) {
	j, err := d.s.sshJump(ctx, d.id)
	if err != nil {
		return nil, "", err
	}
	t.Via = j
	return d.s.dialer.Dial(ctx, t, c, wantFP)
}

// DialPlain implements relay.PlainDialer (the login without the privilege
// check) when the real dialer does.
func (d viaDialer) DialPlain(ctx context.Context, t relay.Target, c relay.Credentials, wantFP string) (relay.Executor, string, error) {
	j, err := d.s.sshJump(ctx, d.id)
	if err != nil {
		return nil, "", err
	}
	t.Via = j
	if pd, ok := d.s.dialer.(relay.PlainDialer); ok {
		return pd.DialPlain(ctx, t, c, wantFP)
	}
	return d.s.dialer.Dial(ctx, t, c, wantFP)
}

// sshJump opens the saved login of server id for logging in through it.
func (s *Server) sshJump(ctx context.Context, id int64) (*relay.Jump, error) {
	bad := func(format string, args ...any) error {
		return &relay.Error{Code: relay.CodeSSHVia, Msg: fmt.Sprintf(format, args...)}
	}
	via, err := s.st.GetRelay(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, bad("「连接方式」选的服务器 %d 已不存在", id)
		}
		return nil, err
	}
	if p := sshViaUnusable(via); p != "" {
		return nil, bad("不能经由「%s」连接：%s", via.Name, p)
	}
	creds, err := s.sealer.Open(via.Credentials)
	if err != nil {
		return nil, bad("不能经由「%s」连接：它保存的 SSH 凭据无法解密", via.Name)
	}
	return &relay.Jump{Name: via.Name, Target: relay.Target{Host: via.Host, Port: via.SSHPort, User: via.SSHUser, AuthType: via.AuthType},
		Credentials: creds, Fingerprint: via.HostKeyFingerprint}, nil
}

// sshViaUnusable says why no login can go through rl ("" = it can).
func sshViaUnusable(rl model.Relay) string {
	if rl.SSHViaID != nil {
		return "它自己也要经由别的服务器连接"
	}
	return fetchServerUnusable(rl)
}

// applySSHVia sets rl.SSHViaID from a request field (absent = keep, null /
// 0 = directly). all = every server; the stored choice may stay even when it
// cannot be used any more.
func applySSHVia(raw json.RawMessage, rl *model.Relay, all []model.Relay) []string {
	id, set, problem := parseRelayIDField(raw)
	if problem != "" {
		return []string{"sshViaId 必须是服务器 id 或 null"}
	}
	if !set || id != nil && rl.SSHViaID != nil && *id == *rl.SSHViaID {
		return nil
	}
	rl.SSHViaID = id
	if id == nil {
		return nil
	}
	if rl.ID != 0 {
		if names := sshViaUsers(all, rl.ID); len(names) > 0 {
			return []string{fmt.Sprintf("服务器 %s 经由这台连接，所以这台只能直接连接", strings.Join(names, ", "))}
		}
	}
	for _, x := range all {
		if x.ID != *id {
			continue
		}
		if x.ID == rl.ID || sameHost(x, *rl) {
			return []string{"不能经由自己连接"}
		}
		if p := sshViaUnusable(x); p != "" {
			return []string{fmt.Sprintf("不能经由「%s」连接：%s", x.Name, p)}
		}
		return nil
	}
	return []string{fmt.Sprintf("「连接方式」选的服务器 %d 不存在", *id)}
}

// sshViaUsers names the servers logged in to through id.
func sshViaUsers(relays []model.Relay, id int64) []string {
	var out []string
	for _, r := range relays {
		if r.ID != id && r.SSHViaID != nil && *r.SSHViaID == id {
			out = append(out, r.Name)
		}
	}
	sort.Strings(out)
	return out
}
