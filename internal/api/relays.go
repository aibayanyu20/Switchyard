package api

// Relays (中转机, v0.7): CRUD, probe and validation (docs/API.md
// "中转机 / relays"). Long operations live in relay_jobs.go.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

const (
	maxRelayName      = 64
	maxSecretLen      = 256
	maxPrivateKeyLen  = 16 << 10
	probeTimeout      = 2 * time.Minute
	msgNeedCreds      = "需要重新输入 SSH 密码或私钥（未保存凭据）"
	msgUntrusted      = "请先完成连接检查并确认主机指纹"
	msgRelayBusy      = "中转机正在执行任务，请稍后"
	codeCredsRequired = "credentials_required"
)

var (
	reSSHUser = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
	reHostFP  = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// relayView is the Relay JSON of the API (model.Relay + computed fields).
type relayView struct {
	model.Relay
	UpgradeAvailable bool    `json:"upgradeAvailable"`
	NodeCount        int     `json:"nodeCount"`
	ActiveJobID      *string `json:"activeJobId"`
}

func (s *Server) viewRelay(r model.Relay, nodes []model.Node) relayView {
	v := relayView{Relay: r}
	v.UpgradeAvailable = r.SingBoxVersion != "" && r.SingBoxVersion != relay.SingBoxVersion
	for _, n := range nodes {
		if n.RelayID != nil && *n.RelayID == r.ID {
			v.NodeCount++
		}
	}
	if id := s.jobs.Active(r.ID); id != "" {
		v.ActiveJobID = &id
	}
	return v
}

func (s *Server) relayViewByID(ctx context.Context, id int64) (relayView, error) {
	r, err := s.st.GetRelay(ctx, id)
	if err != nil {
		return relayView{}, err
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return relayView{}, err
	}
	return s.viewRelay(r, nodes), nil
}

// writeCode writes an error body with a code and extra fields.
func writeCode(w http.ResponseWriter, status int, code, msg string, extra map[string]any) {
	body := map[string]any{"error": msg, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, status, body)
}

// validHost: an IP or a hostname (≤253), no scheme / path / user / port.
func validHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, "/@ []\t\n") || strings.Contains(h, "://") {
		return false
	}
	if strings.Contains(h, ":") {
		a := net.ParseIP(h)
		return a != nil && a.To4() == nil // IPv6 only; "1.2.3.4:22" is rejected
	}
	if net.ParseIP(h) != nil {
		return true
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validateCreds(c *relay.Credentials, auth model.RelayAuthType) []string {
	if c == nil {
		return nil
	}
	var p []string
	if len(c.Password) > maxSecretLen {
		p = append(p, "SSH 密码过长")
	}
	if len(c.PrivateKey) > maxPrivateKeyLen {
		p = append(p, "私钥过长（最多 16 KB）")
	}
	if len(c.Passphrase) > maxSecretLen {
		p = append(p, "私钥密码过长")
	}
	if len(c.SudoPassword) > maxSecretLen {
		p = append(p, "sudo 密码过长")
	}
	if p != nil {
		return p
	}
	if auth == model.RelayAuthKey && c.PrivateKey != "" {
		if _, err := relay.ParseSigner(*c); err != nil {
			p = append(p, err.Error())
		}
	}
	return p
}

// relayConnFields are the SSH connection fields shared by probe / create /
// update; fields are normalised in place.
type relayConnFields struct {
	Host     *string              `json:"host"`
	SSHPort  *int                 `json:"sshPort"`
	SSHUser  *string              `json:"sshUser"`
	AuthType *model.RelayAuthType `json:"authType"`
	Creds    *relay.Credentials   `json:"credentials"`
}

// applyConn validates the present fields of f and copies them into r.
func applyConn(f relayConnFields, r *model.Relay) []string {
	var p []string
	if f.Host != nil {
		r.Host = strings.TrimSpace(*f.Host)
	}
	if !validHost(r.Host) {
		p = append(p, "SSH 地址无效：只填 IP 或域名，不要带端口和 http://")
	}
	if f.SSHPort != nil {
		r.SSHPort = *f.SSHPort
		if r.SSHPort == 0 {
			r.SSHPort = 22
		}
	}
	if r.SSHPort < 1 || r.SSHPort > 65535 {
		p = append(p, "SSH 端口无效（1-65535）")
	}
	if f.SSHUser != nil {
		r.SSHUser = strings.TrimSpace(*f.SSHUser)
		if r.SSHUser == "" {
			r.SSHUser = "root"
		}
	}
	if !reSSHUser.MatchString(r.SSHUser) {
		p = append(p, "SSH 用户名无效")
	}
	if f.AuthType != nil {
		r.AuthType = *f.AuthType
		if r.AuthType == "" {
			r.AuthType = model.RelayAuthPassword
		}
	}
	if r.AuthType != model.RelayAuthPassword && r.AuthType != model.RelayAuthKey {
		p = append(p, "登录方式只能是 password 或 key")
	}
	return append(p, validateCreds(f.Creds, r.AuthType)...)
}

func validListenPort(p int) bool { return p == 0 || (p >= 1024 && p <= 65535 && p != 22) }

func newRelayKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// owner is the remote owner marker "<instanceId>:<relayId>".
func (s *Server) owner(ctx context.Context, relayID int64) (string, error) {
	id, err := s.st.InstanceID(ctx)
	if err != nil {
		return "", err
	}
	return id + ":" + strconv.FormatInt(relayID, 10), nil
}

// credsFor returns the request credentials, else the saved ones. ok=false
// (and a 400 credentials_required written) when there are none.
func (s *Server) credsFor(w http.ResponseWriter, r model.Relay, given *relay.Credentials) (relay.Credentials, bool) {
	if given != nil && !given.IsZero() {
		return *given, true
	}
	if len(r.Credentials) > 0 {
		c, err := s.sealer.Open(r.Credentials)
		if err == nil {
			return c, true
		}
		writeCode(w, http.StatusBadRequest, codeCredsRequired, msgNeedCreds+"："+err.Error(), nil)
		return relay.Credentials{}, false
	}
	writeCode(w, http.StatusBadRequest, codeCredsRequired, msgNeedCreds, nil)
	return relay.Credentials{}, false
}

// credsAuthType is the login method for credentials sent with a request
// that names no authType: a private key alone means key auth, a password
// alone password auth (the credentials prompt lets the user switch method
// even when the relay was created with the other one). Otherwise, and when
// no credentials are sent, the stored method stays.
func credsAuthType(stored model.RelayAuthType, c *relay.Credentials) model.RelayAuthType {
	switch {
	case c == nil || c.IsZero():
		return stored
	case c.PrivateKey != "" && c.Password == "":
		return model.RelayAuthKey
	case c.Password != "" && c.PrivateKey == "":
		return model.RelayAuthPassword
	}
	return stored
}

// sameHost reports whether a and b are the same SSH server (host and port):
// the trusted host key belongs to the server, not to the login.
func sameHost(a, b model.Relay) bool {
	return strings.EqualFold(a.Host, b.Host) && a.SSHPort == b.SSHPort
}

// sameEndpoint reports whether a and b address the same SSH login (host,
// port, user, auth type). Saved credentials are only ever used for the
// endpoint they were saved with.
func sameEndpoint(a, b model.Relay) bool {
	return strings.EqualFold(a.Host, b.Host) && a.SSHPort == b.SSHPort && a.SSHUser == b.SSHUser && a.AuthType == b.AuthType
}

// relayErrBody is the ok:false body of a probe / the error fields of jobs.
func relayErrBody(err error, fp string) map[string]any {
	var re *relay.Error
	if !errors.As(err, &re) {
		re = &relay.Error{Code: relay.CodeInternal, Msg: "内部错误：" + err.Error()}
	}
	body := map[string]any{"ok": false, "code": re.Code, "error": re.Msg, "hint": re.Hint, "fingerprint": fp}
	if re.Code == relay.CodeHostKeyMismatch {
		body["fingerprint"] = re.Got
		body["expectedFingerprint"] = re.Want
	}
	return body
}

// ---------------------------------------------------------------------------
// GET /api/relays, GET /api/relays/{id}
// ---------------------------------------------------------------------------

func (s *Server) handleListRelays(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	relays, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := make([]relayView, 0, len(relays))
	for _, x := range relays {
		out = append(out, s.viewRelay(x, nodes))
	}
	writeJSON(w, http.StatusOK, map[string]any{"relays": out})
}

func (s *Server) handleGetRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.relayViewByID(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"relay": v})
}

// ---------------------------------------------------------------------------
// POST /api/relays/probe
// ---------------------------------------------------------------------------

type probeBody struct {
	RelayID int64 `json:"relayId"`
	relayConnFields
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
	ListenPort         int    `json:"listenPort"`
	Retrust            bool   `json:"retrust"`
}

func (s *Server) handleProbeRelay(w http.ResponseWriter, r *http.Request) {
	var b probeBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := r.Context()
	rl := model.Relay{SSHPort: 22, SSHUser: "root", AuthType: model.RelayAuthPassword}
	var stored model.Relay
	if b.RelayID > 0 {
		var err error
		stored, err = s.st.GetRelay(ctx, b.RelayID)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		rl = stored
		if b.ListenPort == 0 {
			b.ListenPort = stored.ListenPort
		}
		if b.AuthType == nil {
			rl.AuthType = credsAuthType(rl.AuthType, b.Creds)
		}
	}
	if p := applyConn(b.relayConnFields, &rl); p != nil {
		writeProblems(w, "连接参数无效", p)
		return
	}
	if b.RelayID > 0 && (b.Retrust || !sameEndpoint(rl, stored)) {
		// Saved credentials are bound to the endpoint (and host key) they
		// were saved for: never send them to a different or not-yet-trusted
		// server.
		rl.Credentials = nil
	}
	fp := strings.TrimSpace(b.HostKeyFingerprint)
	if fp != "" && !reHostFP.MatchString(fp) {
		writeProblems(w, "主机指纹格式无效", nil)
		return
	}
	if fp == "" && b.RelayID > 0 && !b.Retrust {
		fp = rl.HostKeyFingerprint
	}
	if b.Retrust {
		fp = ""
	}
	if !validListenPort(b.ListenPort) {
		writeProblems(w, "中转端口必须在 1024-65535 之间", nil)
		return
	}
	port := b.ListenPort
	if port == 0 {
		port = relay.RandomPort()
	}
	creds, ok := s.credsFor(w, rl, b.Creds)
	if !ok {
		return
	}
	owner, err := s.owner(ctx, b.RelayID)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	t := relay.Target{Host: rl.Host, Port: rl.SSHPort, User: rl.SSHUser, AuthType: rl.AuthType}
	pr, gotFP, err := relay.ProbeTarget(pctx, s.dialer, t, creds, fp, port, owner, s.now())
	if err != nil {
		body := relayErrBody(err, gotFP)
		body["error"] = relay.Redact(body["error"].(string), creds.Secrets()...)
		writeJSON(w, http.StatusOK, body)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "fingerprint": pr.Fingerprint, "trusted": pr.Trusted,
		"system": pr, "blockers": pr.Blockers, "warnings": pr.Warnings})
}

// ---------------------------------------------------------------------------
// POST /api/relays
// ---------------------------------------------------------------------------

type relayBody struct {
	relayConnFields
	Name               *string `json:"name"`
	HostKeyFingerprint *string `json:"hostKeyFingerprint"`
	ServerAddress      *string `json:"serverAddress"`
	ListenPort         *int    `json:"listenPort"`
	Enabled            *bool   `json:"enabled"`
	SaveCredentials    *bool   `json:"saveCredentials"`
}

// applyRelayBody validates the present fields and copies them into rl.
func applyRelayBody(b relayBody, rl *model.Relay) []string {
	p := applyConn(b.relayConnFields, rl)
	if b.Name != nil {
		rl.Name = strings.TrimSpace(*b.Name)
	}
	if rl.Name == "" {
		rl.Name = rl.Host
	}
	if n := utf8.RuneCountInString(rl.Name); n > maxRelayName || n == 0 {
		p = append(p, "名称最多 64 个字符")
	}
	if b.ServerAddress != nil {
		rl.ServerAddress = strings.TrimSpace(*b.ServerAddress)
	}
	if rl.ServerAddress != "" && !validHost(rl.ServerAddress) {
		p = append(p, "入口地址无效")
	}
	if b.HostKeyFingerprint != nil {
		rl.HostKeyFingerprint = strings.TrimSpace(*b.HostKeyFingerprint)
	}
	if rl.HostKeyFingerprint != "" && !reHostFP.MatchString(rl.HostKeyFingerprint) {
		p = append(p, "主机指纹格式无效")
	}
	if b.Enabled != nil {
		rl.Enabled = *b.Enabled
	}
	return p
}

func (s *Server) handleCreateRelay(w http.ResponseWriter, r *http.Request) {
	var b relayBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	rl := model.Relay{SSHPort: 22, SSHUser: "root", AuthType: model.RelayAuthPassword, Enabled: true,
		Protocol: model.RelayProtocolSS2022, Method: model.RelaySS2022Method, Status: model.RelayNew}
	p := applyRelayBody(b, &rl)
	if b.ListenPort != nil {
		if !validListenPort(*b.ListenPort) {
			p = append(p, "中转端口必须在 1024-65535 之间")
		}
		rl.ListenPort = *b.ListenPort
	}
	if p == nil && rl.HostKeyFingerprint == "" {
		p = append(p, msgUntrusted)
	}
	if p != nil {
		writeProblems(w, "中转机参数无效", p)
		return
	}
	if rl.ListenPort == 0 {
		rl.ListenPort = relay.RandomPort()
	}
	key, err := newRelayKey()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	rl.Key = key
	if b.SaveCredentials != nil && *b.SaveCredentials && b.Creds != nil && !b.Creds.IsZero() {
		blob, err := s.sealer.Seal(*b.Creds)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		rl.Credentials = blob
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	cand := rl
	cand.ID = 1
	for _, x := range in.Relays {
		cand.ID = max(cand.ID, x.ID+1)
	}
	in.Relays = append(in.Relays, cand)
	if problems := s.fullCheck(ctx, in); problems != nil {
		writeProblems(w, "中转机校验失败", problems)
		return
	}
	saved, err := s.st.CreateRelay(ctx, rl)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "新增中转机 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"relay": s.viewRelay(saved, in.Nodes), "apply": apply})
}

// ---------------------------------------------------------------------------
// PUT /api/relays/{id}
// ---------------------------------------------------------------------------

func (s *Server) handleUpdateRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b relayBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if b.ListenPort != nil {
		writeProblems(w, "端口只能在重新部署时修改", nil)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if jid := s.jobs.Active(id); jid != "" {
		writeCode(w, http.StatusConflict, "relay_busy", msgRelayBusy, map[string]any{"jobId": jid})
		return
	}
	prev := rl
	if b.AuthType == nil && b.SaveCredentials != nil && *b.SaveCredentials {
		// saved credentials and the stored login method must agree
		rl.AuthType = credsAuthType(rl.AuthType, b.Creds)
	}
	if p := applyRelayBody(b, &rl); p != nil {
		writeProblems(w, "中转机参数无效", p)
		return
	}
	if !sameEndpoint(rl, prev) {
		// A new SSH endpoint invalidates the saved credentials (they must
		// never follow the record to another server or login); a new server
		// (host / port) also invalidates the trusted host key.
		rl.Credentials = nil
		if b.HostKeyFingerprint == nil && !sameHost(rl, prev) {
			rl.HostKeyFingerprint = ""
		}
	}
	if b.SaveCredentials != nil {
		if !*b.SaveCredentials {
			rl.Credentials = nil
		} else if b.Creds != nil && !b.Creds.IsZero() {
			blob, err := s.sealer.Seal(*b.Creds)
			if err != nil {
				s.writeStoreErr(w, err)
				return
			}
			rl.Credentials = blob
		}
	}
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	for i := range in.Relays {
		if in.Relays[i].ID == id {
			in.Relays[i] = rl
		}
	}
	if problems := s.fullCheck(ctx, in); problems != nil {
		writeProblems(w, "中转机校验失败", problems)
		return
	}
	saved, err := s.st.UpdateRelay(ctx, rl)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "修改中转机 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"relay": s.viewRelay(saved, in.Nodes), "apply": apply})
}

// ---------------------------------------------------------------------------
// DELETE /api/relays/{id}[?detach=1]
// ---------------------------------------------------------------------------

// relayRefMessage explains what (other than node relayIds) references
// relay:id; "" when nothing does.
func relayRefMessage(id int64, devs []model.Device, nodes []model.Node, global []model.Rule, st model.Settings) string {
	refers := func(r model.OutboundRef) bool {
		got, ok := r.RelayID()
		return ok && got == id
	}
	var names []string
	for _, d := range devs {
		used := refers(d.DefaultOutbound)
		for _, r := range d.Rules {
			used = used || refers(r.Outbound)
		}
		if used {
			names = append(names, d.Username)
		}
	}
	sort.Strings(names)
	var parts []string
	if len(names) > 0 {
		parts = append(parts, "设备 "+strings.Join(names, ", "))
	}
	for _, n := range nodes {
		for _, r := range n.Rules {
			if refers(r.Outbound) {
				parts = append(parts, "「节点 "+n.Name+" 的规则」")
				break
			}
		}
	}
	for _, r := range global {
		if refers(r.Outbound) {
			parts = append(parts, "「全局规则」")
			break
		}
	}
	if refers(st.RuleSetDetour) {
		parts = append(parts, "设置「规则集下载出口」")
	}
	if refers(st.Gateway.UnknownOutbound) {
		parts = append(parts, "旁路由设置「未知设备默认出口」")
	}
	if parts == nil {
		return ""
	}
	return fmt.Sprintf("中转机 %d 仍被引用：被%s 用作出口，请先修改这些出口", id, strings.Join(parts, "、"))
}

type nodeRefItem struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func nodesViaRelay(nodes []model.Node, id int64) []nodeRefItem {
	out := []nodeRefItem{}
	for _, n := range nodes {
		if n.RelayID != nil && *n.RelayID == id {
			out = append(out, nodeRefItem{ID: n.ID, Name: n.Name})
		}
	}
	return out
}

// relayDeleteConflict writes the 409 for deleting relay id from snapshot
// in, or returns false when the delete may proceed.
func relayDeleteConflict(w http.ResponseWriter, in snapshotLike, id int64, detach bool) bool {
	if msg := relayRefMessage(id, in.devices, in.nodes, in.global, in.settings); msg != "" {
		writeCode(w, http.StatusConflict, "relay_referenced", msg, nil)
		return true
	}
	if via := nodesViaRelay(in.nodes, id); len(via) > 0 && !detach {
		names := make([]string, len(via))
		for i, n := range via {
			names[i] = n.Name
		}
		writeCode(w, http.StatusConflict, "relay_in_use",
			fmt.Sprintf("仍有 %d 个节点经由此中转机：%s", len(via), strings.Join(names, ", ")),
			map[string]any{"nodes": via})
		return true
	}
	return false
}

type snapshotLike struct {
	devices  []model.Device
	nodes    []model.Node
	global   []model.Rule
	settings model.Settings
}

func (s *Server) refSnapshot(ctx context.Context) (snapshotLike, error) {
	in, err := s.snapshot(ctx)
	return snapshotLike{devices: in.Devices, nodes: in.Nodes, global: in.GlobalRules, settings: in.Settings}, err
}

func (s *Server) handleDeleteRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	detach := r.URL.Query().Get("detach") == "1" || r.URL.Query().Get("detach") == "true"
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if jid := s.jobs.Active(id); jid != "" {
		writeCode(w, http.StatusConflict, "relay_busy", msgRelayBusy, map[string]any{"jobId": jid})
		return
	}
	snap, err := s.refSnapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if relayDeleteConflict(w, snap, id, detach) {
		return
	}
	detached := []int64{}
	for _, n := range nodesViaRelay(snap.nodes, id) {
		detached = append(detached, n.ID)
	}
	if err := s.st.DeleteRelay(ctx, id, detach); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "删除中转机 "+rl.Name)
	writeJSON(w, http.StatusOK, map[string]any{"apply": apply, "detached": detached})
}

// parseRelayIDField decodes a nodeBody relayId: absent → keep (set=false),
// null / 0 → clear, N → set.
func parseRelayIDField(raw json.RawMessage) (id *int64, set bool, problem string) {
	if raw == nil {
		return nil, false, ""
	}
	t := strings.TrimSpace(string(raw))
	if t == "null" || t == "0" {
		return nil, true, ""
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 0 {
		return nil, false, "relayId 必须是中转机 id 或 null"
	}
	return &n, true, ""
}

// relayExists reports whether a relay with id exists in relays.
func relayExists(relays []model.Relay, id int64) bool {
	for _, r := range relays {
		if r.ID == id {
			return true
		}
	}
	return false
}

func relayName(relays []model.Relay, id int64) string {
	for _, r := range relays {
		if r.ID == id {
			return r.Name
		}
	}
	return "#" + strconv.FormatInt(id, 10)
}

// redactRelayPasswords replaces every relay key in a compiled config with
// "***" (GET /api/config/current, /api/config/versions/{id}). Stored
// versions keep the real value.
func redactRelayPasswords(cfg string) string {
	var doc struct {
		Outbounds []struct {
			Tag      string `json:"tag"`
			Password string `json:"password"`
		} `json:"outbounds"`
	}
	if json.Unmarshal([]byte(cfg), &doc) != nil {
		return cfg
	}
	for _, o := range doc.Outbounds {
		if strings.HasPrefix(o.Tag, model.RelayTagPrefix) && o.Password != "" {
			q, _ := json.Marshal(o.Password)
			cfg = strings.ReplaceAll(cfg, string(q), `"***"`)
		}
	}
	return cfg
}
