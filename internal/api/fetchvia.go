package api

// 下载订阅经由: a subscription (paste import with a URL, 外部订阅 and its
// rule providers) can be downloaded through one of 我的服务器 instead of
// from this machine. The download opens an SSH connection with the
// server's saved login and dials TCP from the server side; it never falls
// back to a direct download when that fails. This only changes how the
// panel gets the node list — which relay the nodes then use is a separate
// choice (nodes.relay_id / external_subs.nodes_relay_id).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

// dialFunc has the net.Dialer.DialContext signature.
type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// fetchVia is how a download connects: dial nil = directly from this
// machine; otherwise through server (its name, for messages).
type fetchVia struct {
	dial   dialFunc
	server string
}

// fetchServerProblem checks that server id can carry downloads: it exists,
// has saved SSH credentials and a confirmed host key. It returns the
// server, or a Chinese problem ("" = usable) and a store error other than
// not-found.
func (s *Server) fetchServerProblem(ctx context.Context, id int64) (model.Relay, string, error) {
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return rl, fmt.Sprintf("下载订阅经由的服务器 %d 不存在", id), nil
		}
		return rl, "", err
	}
	if p := fetchServerUnusable(rl); p != "" {
		return rl, fmt.Sprintf("不能经服务器 %s 下载订阅：%s", rl.Name, p), nil
	}
	return rl, "", nil
}

// fetchServerUnusable says why rl cannot carry downloads ("" = it can).
func fetchServerUnusable(rl model.Relay) string {
	switch {
	case len(rl.Credentials) == 0:
		return "没有保存 SSH 凭据"
	case rl.HostKeyFingerprint == "":
		return "还没有确认主机指纹（请先在「我的服务器」里完成连接检查）"
	}
	return ""
}

// openFetchVia returns the fetchVia for server id (nil = direct) and a
// closer for its tunnel. Every failure is an error naming the server: the
// caller must not download directly instead.
func (s *Server) openFetchVia(ctx context.Context, id *int64) (fetchVia, io.Closer, error) {
	if id == nil || *id <= 0 {
		return fetchVia{}, nopCloser{}, nil
	}
	rl, err := s.st.GetRelay(ctx, *id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fetchVia{}, nil, fmt.Errorf("经服务器 %d 下载失败：这台服务器已不存在", *id)
		}
		return fetchVia{}, nil, err
	}
	if p := fetchServerUnusable(rl); p != "" {
		return fetchVia{}, nil, fmt.Errorf("经服务器 %s 下载失败：%s", rl.Name, p)
	}
	dial, closer, err := s.serverTunnel(ctx, rl)
	if err != nil {
		return fetchVia{}, nil, fmt.Errorf("经服务器 %s 下载失败：%s", rl.Name, err.Error())
	}
	return fetchVia{dial: dial, server: rl.Name}, closer, nil
}

// sshServerTunnel is the real serverTunnel: it unseals the saved
// credentials and logs in, requiring the stored host key.
func (s *Server) sshServerTunnel(ctx context.Context, rl model.Relay) (dialFunc, io.Closer, error) {
	if len(rl.Credentials) == 0 {
		return nil, nil, errors.New("没有保存 SSH 凭据")
	}
	creds, err := s.sealer.Open(rl.Credentials)
	if err != nil {
		return nil, nil, errors.New("保存的 SSH 凭据无法解密：" + err.Error())
	}
	t := relay.Target{Host: rl.Host, Port: rl.SSHPort, User: rl.SSHUser, AuthType: rl.AuthType}
	if rl.SSHViaID != nil {
		if t.Via, err = s.sshJump(ctx, *rl.SSHViaID); err != nil {
			return nil, nil, err
		}
	}
	tun, err := relay.DialTunnel(ctx, t, creds, rl.HostKeyFingerprint)
	if err != nil {
		return nil, nil, err
	}
	return tun.DialContext, tun, nil
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// tunnelPublicAddr reports whether a rule provider may be downloaded from
// a through a server: compiler.PublicRuleSetHost plus no private / CGNAT
// ranges (those are the server's own LAN, not the internet).
func tunnelPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !compiler.PublicRuleSetHost(a.String()) || a.IsPrivate() {
		return false
	}
	return !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// tunnelResolvers: DNS over TCP, dialed through the server, so a name the
// panel's own network cannot resolve (or gets a poisoned answer for) is
// looked up the way the server sees it.
var tunnelResolvers = []string{"1.1.1.1:53", "8.8.8.8:53"}

// lookupNetIP resolves rule-provider hosts before a tunnel dial: through the
// tunnel first, the panel's own resolver only when that fails (tests
// replace it).
var lookupNetIP = func(ctx context.Context, dial dialFunc, host string) ([]netip.Addr, error) {
	for _, ns := range tunnelResolvers {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// a stream conn: the Go resolver uses TCP framing
			return dial(ctx, "tcp", ns)
		}}
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ips, err := r.LookupNetIP(lctx, "ip", host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips, nil
		}
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// publicOnlyDial wraps a tunnel dial for rule providers: the host is
// resolved here, every address must pass tunnelPublicAddr, and the server
// is asked to dial the checked IP (so its own DNS cannot point elsewhere).
// A refused destination sets blocked and dials nothing.
func publicOnlyDial(dial dialFunc, blocked *atomic.Bool) dialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := lookupNetIP(ctx, dial, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("无法解析 %s", host)
		}
		for _, ip := range ips {
			if !tunnelPublicAddr(ip) {
				blocked.Store(true)
				return nil, errors.New(msgProviderHost)
			}
		}
		var last error
		for _, ip := range ips {
			c, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}
