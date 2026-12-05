// Package store persists everything in one SQLite file (pure-Go driver
// modernc.org/sqlite, no CGO).
//
// CONTRACT: the exported API below is used by internal/api. Implementations
// may add unexported helpers and new files, but must keep these signatures.
package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"switchyard/internal/model"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned for unique-constraint violations
// (duplicate device name/username). Wrap it with a message naming the field:
// fmt.Errorf("%w: username %q already used", ErrConflict, u).
var ErrConflict = errors.New("conflict")

// Store is safe for concurrent use.
type Store struct {
	// implementation fields
	impl
}

// Open opens (creating if needed) the database at path and runs migrations.
// Settings are seeded with model.DefaultSettings() on first open.
func Open(path string) (*Store, error) { return open(path) }

func (s *Store) Close() error { return s.close() }

// --- nodes (Rules are always loaded with the node, ordered; [] when none) ---
// ListNodes returns all nodes ordered by Source, then ID.
func (s *Store) ListNodes(ctx context.Context) ([]model.Node, error) { return s.listNodes(ctx) }
func (s *Store) GetNode(ctx context.Context, id int64) (model.Node, error) {
	return s.getNode(ctx, id)
}

// CreateNodes inserts nodes in one transaction, sets ID/CreatedAt/UpdatedAt
// on the returned copies, and calls SummarizeOutbound on each.
func (s *Store) CreateNodes(ctx context.Context, nodes []model.Node) ([]model.Node, error) {
	return s.createNodes(ctx, nodes)
}

// CreateNodes ignores n.Rules (new nodes have no rules).
//
// UpdateNode replaces name/source/outbound/enabled/relayId (and
// re-summarises). Callers that do not intend to change RelayID must pass the
// stored value (v0.7). An unknown relay id returns ErrNotFound.
// It does NOT touch the node's Rules; the returned node has them loaded.
func (s *Store) UpdateNode(ctx context.Context, n model.Node) (model.Node, error) {
	return s.updateNode(ctx, n)
}

// DeleteNode deletes a node (and, by cascade, its own Rules). If any device
// DefaultOutbound, device rule Outbound, Settings.RuleSetDetour,
// Settings.Gateway.UnknownOutbound (v0.5, named "设置 / settings:
// gateway.unknownOutbound"), another
// node's rule Outbound, or a global rule Outbound references it, it returns
// an error wrapping ErrConflict that names every referrer (devices by name,
// 「节点 <name> 的规则」, 「全局规则」, settings), and deletes nothing.
// References from the node's OWN rules do not block deletion.
// v0.16: 备用节点 (Device.BackupOutbounds, Rule.Backups in every layer)
// count as references too; a device that refers to the node only through
// its 备用节点 is named with the suffix （备用）.
func (s *Store) DeleteNode(ctx context.Context, id int64) error { return s.deleteNode(ctx, id) }

// SetNodeRules replaces the full ordered rule list of a node in one
// transaction; rule IDs in the input are ignored and reassigned. Returns
// ErrNotFound (wrapped) for an unknown node. Does not change UpdatedAt.
func (s *Store) SetNodeRules(ctx context.Context, nodeID int64, rules []model.Rule) ([]model.Rule, error) {
	return s.setNodeRules(ctx, nodeID, rules)
}

// SetNodeLatency records a test result (ms = -1 means failed).
func (s *Store) SetNodeLatency(ctx context.Context, id int64, ms int) error {
	return s.setNodeLatency(ctx, id, ms)
}

// --- devices (Rules are always loaded with the device, ordered) ---
func (s *Store) ListDevices(ctx context.Context) ([]model.Device, error) {
	return s.listDevices(ctx)
}
func (s *Store) GetDevice(ctx context.Context, id int64) (model.Device, error) {
	return s.getDevice(ctx, id)
}

// CreateDevice inserts the device and its rules (d.Rules may be empty).
//
// v0.5: CreateDevice and UpdateDevice also write d.SourceIPs / d.SourceMACs
// (table device_sources, migration 4), replacing the device's whole lists.
// The store stores the values as given (the API normalises them with
// model.NormalizeSourceIP / NormalizeMAC, dedupes, and checks CIDR overlap)
// and returns ErrConflict wrapped with a Chinese message naming the owner on
// an exact duplicate of another device's entry, e.g.
// fmt.Errorf("%w: IP 192.168.1.23 已被设备「客厅电视」使用", ErrConflict).
// GetDevice / ListDevices always return non-nil SourceIPs / SourceMACs, in
// insertion order.
func (s *Store) CreateDevice(ctx context.Context, d model.Device) (model.Device, error) {
	return s.createDevice(ctx, d)
}

// UpdateDevice replaces the device's scalar fields (NOT its rules), including
// InheritNodeRules / InheritGlobalRules.
func (s *Store) UpdateDevice(ctx context.Context, d model.Device) (model.Device, error) {
	return s.updateDevice(ctx, d)
}

// ReplaceRules replaces the full ordered rule list of a device in one
// transaction; rule IDs in the input are ignored and reassigned.
func (s *Store) ReplaceRules(ctx context.Context, deviceID int64, rules []model.Rule) ([]model.Rule, error) {
	return s.replaceRules(ctx, deviceID, rules)
}

// SetDeviceCheck stores the latest connection-check result of a device
// (nil clears it). Returns ErrNotFound for an unknown id. It does not change
// UpdatedAt; CreateDevice/UpdateDevice never touch the stored check.
func (s *Store) SetDeviceCheck(ctx context.Context, id int64, c *model.DeviceCheck) error {
	return s.setDeviceCheck(ctx, id, c)
}

func (s *Store) DeleteDevice(ctx context.Context, id int64) error { return s.deleteDevice(ctx, id) }

// --- global rules (v0.4; one ordered list, [] when none) ---
func (s *Store) GetGlobalRules(ctx context.Context) ([]model.Rule, error) {
	return s.getGlobalRules(ctx)
}

// SetGlobalRules replaces the whole global list in one transaction; rule IDs
// in the input are ignored and reassigned. Returns the stored list.
func (s *Store) SetGlobalRules(ctx context.Context, rules []model.Rule) ([]model.Rule, error) {
	return s.setGlobalRules(ctx, rules)
}

// --- settings ---
// GetSettings fills zero fields from model.DefaultSettings and, per field,
// Settings.Gateway via model.FillGatewayDefaults (v0.5). SaveSettings stores
// the whole struct including Gateway; callers that must not change Gateway
// (PUT /api/settings) copy the stored value in first.
func (s *Store) GetSettings(ctx context.Context) (model.Settings, error) {
	return s.getSettings(ctx)
}
func (s *Store) SaveSettings(ctx context.Context, st model.Settings) error {
	return s.saveSettings(ctx, st)
}

// --- config versions (keep the newest 50, delete older ones on insert) ---
func (s *Store) AddConfigVersion(ctx context.Context, v model.ConfigVersion) (model.ConfigVersion, error) {
	return s.addConfigVersion(ctx, v)
}

// ListConfigVersions returns newest first, WITHOUT the Config field.
func (s *Store) ListConfigVersions(ctx context.Context, limit int) ([]model.ConfigVersion, error) {
	return s.listConfigVersions(ctx, limit)
}
func (s *Store) GetConfigVersion(ctx context.Context, id int64) (model.ConfigVersion, error) {
	return s.getConfigVersion(ctx, id)
}

// LastAppliedConfig returns the newest version with Status "applied".
func (s *Store) LastAppliedConfig(ctx context.Context) (model.ConfigVersion, error) {
	return s.lastAppliedConfig(ctx)
}

// --- admin auth ---
// AdminPasswordHash returns "" if no admin password has been set yet.
func (s *Store) AdminPasswordHash(ctx context.Context) (string, error) {
	return s.adminPasswordHash(ctx)
}
func (s *Store) SetAdminPasswordHash(ctx context.Context, hash string) error {
	return s.setAdminPasswordHash(ctx, hash)
}

// DefaultAdminUsername is the admin username of installs that never stored
// one (everything before v0.8).
const DefaultAdminUsername = "admin"

// AdminUsername returns the admin username, DefaultAdminUsername if unset.
func (s *Store) AdminUsername(ctx context.Context) (string, error) {
	v, err := s.kvGet(ctx, kvAdminUsername)
	if err != nil || v == "" {
		return DefaultAdminUsername, err
	}
	return v, nil
}

// SetAdminAccount stores the admin username and password hash in one
// transaction and deletes the first-run setup token (it is consumed).
func (s *Store) SetAdminAccount(ctx context.Context, username, hash string) error {
	return s.setAdminAccount(ctx, username, hash)
}

// SetupToken returns the first-run setup token and its expiry ("" and the
// zero time if there is none).
func (s *Store) SetupToken(ctx context.Context) (string, time.Time, error) {
	return s.setupToken(ctx)
}

// SetSetupToken stores the first-run setup token and its expiry.
func (s *Store) SetSetupToken(ctx context.Context, tok string, exp time.Time) error {
	return s.setSetupToken(ctx, tok, exp)
}

// EnsureSetupToken returns the current setup token if it is still valid at
// now (and forceNew is false); otherwise it stores gen() with expiry
// now+ttl and returns that (created = true). All in one transaction. It
// returns ErrConflict if an admin account already exists.
func (s *Store) EnsureSetupToken(ctx context.Context, gen func() string, now time.Time, ttl time.Duration, forceNew bool) (tok string, exp time.Time, created bool, err error) {
	return s.ensureSetupToken(ctx, gen, now, ttl, forceNew)
}

// WebListen returns the -listen address of the last server boot ("" if
// never recorded); setup-link uses it to build URLs.
func (s *Store) WebListen(ctx context.Context) (string, error) {
	return s.kvGet(ctx, kvWebListen)
}

// SetWebListen records the server's -listen address.
func (s *Store) SetWebListen(ctx context.Context, addr string) error {
	return s.kvSet(ctx, kvWebListen, addr)
}

// --- relays (中转机, v0.7) ---

// ListRelays returns all relays ordered by id.
func (s *Store) ListRelays(ctx context.Context) ([]model.Relay, error) { return s.listRelays(ctx) }

// GetRelay returns one relay or ErrNotFound.
func (s *Store) GetRelay(ctx context.Context, id int64) (model.Relay, error) {
	return s.getRelay(ctx, id)
}

// CreateRelay inserts r (all columns, including key, listen port and
// status) and returns it with ID and timestamps set. A duplicate name
// returns ErrConflict "名称「x」已被其他中转机使用".
func (s *Store) CreateRelay(ctx context.Context, r model.Relay) (model.Relay, error) {
	return s.createRelay(ctx, r)
}

// UpdateRelay replaces name, host, ssh_port, ssh_user, auth_type,
// credentials, host_key_fp, server_address and enabled. It does NOT touch
// the deploy / status / check columns or the key / listen port.
func (s *Store) UpdateRelay(ctx context.Context, r model.Relay) (model.Relay, error) {
	return s.updateRelay(ctx, r)
}

// RelayDeployState is the deploy-state update of SetRelayDeploy; a nil
// pointer keeps the stored value.
type RelayDeployState struct {
	Status                   model.RelayStatus
	Message                  string
	Arch, OS, SingBoxVersion *string
	ListenPort               *int
	DeployedAt               **time.Time
}

// SetRelayDeploy is the only writer of status, status_message, arch, os,
// singbox_version, deployed_at and listen_port.
func (s *Store) SetRelayDeploy(ctx context.Context, id int64, d RelayDeployState) error {
	return s.setRelayDeploy(ctx, id, d)
}

// SetRelayCheck records a health check (ms -1 = failed) with the resulting
// status and message. The status/message are only written when the relay is
// deployed and currently ready or unreachable (and status is one of those);
// otherwise only last_delay_ms/last_check_at change. It does not change
// updated_at.
func (s *Store) SetRelayCheck(ctx context.Context, id int64, ms int, at time.Time, status model.RelayStatus, msg string) error {
	return s.setRelayCheck(ctx, id, ms, at, status, msg)
}

// ResetInterruptedRelays marks relays left in "deploying" (the panel
// restarted mid-job) as failed.
func (s *Store) ResetInterruptedRelays(ctx context.Context) error {
	return s.resetInterruptedRelays(ctx)
}

// DeleteRelay deletes a relay in one transaction. It returns ErrConflict
// when relay:id is referenced by a device default / rule, a node rule, a
// global rule, settings.ruleSetDetour or gateway.unknownOutbound (detach
// does not override this), or when nodes have relay_id=id and !detach
// ("仍有 K 个节点经由此中转机：a, b"). With detach those nodes' relay_id is
// cleared first.
func (s *Store) DeleteRelay(ctx context.Context, id int64, detach bool) error {
	return s.deleteRelay(ctx, id, detach)
}

// SetNodesRelay sets (relayID != nil) or clears relay_id of the given nodes
// in one transaction and returns the ids that exist. An unknown relay
// returns ErrNotFound "中转机 N". It does not change the nodes' UpdatedAt.
func (s *Store) SetNodesRelay(ctx context.Context, ids []int64, relayID *int64) ([]int64, error) {
	return s.setNodesRelay(ctx, ids, relayID)
}

// InstanceID returns this database's random instance id (kv "instance_id"),
// creating it on first use. It marks relays deployed by this instance.
func (s *Store) InstanceID(ctx context.Context) (string, error) { return s.instanceID(ctx) }

// LastLANCIDRs returns the LAN networks detected last on this host (empty =
// none yet): what 断网保护 covers while the LAN address is not there.
func (s *Store) LastLANCIDRs(ctx context.Context) ([]string, error) {
	v, err := s.kvGet(ctx, kvLastLAN)
	return strings.Fields(v), err
}

// SetLastLANCIDRs records the detected LAN networks. They describe this
// host's network, so Snapshot leaves them out of backups.
func (s *Store) SetLastLANCIDRs(ctx context.Context, cidrs []string) error {
	return s.kvSet(ctx, kvLastLAN, strings.Join(cidrs, " "))
}

// ClashSecret returns the sing-box Clash API secret, generated once (48 hex
// characters) and kept in the database: the same database then compiles to
// the same config bytes on every start, so a restarted switchyard can adopt
// the sing-box it left running instead of restarting it.
func (s *Store) ClashSecret(ctx context.Context) (string, error) {
	return s.kvGetOrCreate(ctx, kvClashSecret, 24)
}

// --- 我的服务器 (self-hosted servers, v0.9) ---

// SetServerConfig writes the desired exit configuration of server id (role,
// inbounds, via relay, firewall/private switches, optionally the sealed
// secrets and listen port) and re-points the generated nodes' relay_id to
// ViaRelayID, in one transaction; the direct twins (v0.30) come and go with
// ViaRelayID / KeepDirect (a used one blocks it: *InboundInUseError).
func (s *Store) SetServerConfig(ctx context.Context, id int64, c ServerConfig) (model.Relay, error) {
	return s.setServerConfig(ctx, id, c)
}

// SetServerSecrets replaces the sealed ServerSecrets blob (nil = clear).
func (s *Store) SetServerSecrets(ctx context.Context, id int64, blob []byte) error {
	return s.setServerSecrets(ctx, id, blob)
}

// SetDeployedHash records the spec hash of the last successful deploy.
func (s *Store) SetDeployedHash(ctx context.Context, id int64, hash string) error {
	return s.setDeployedHash(ctx, id, hash)
}

// UpsertServerNodes makes the generated nodes of serverID exactly gen (by
// InboundKey) in one transaction: existing nodes keep id, name, enabled and
// rules (outbound, wrapper, summary, source and relay_id are overwritten),
// missing ones are created enabled, and nodes whose key is gone are deleted
// unless referenced (*InboundInUseError). The direct twins (v0.30) are
// synced too (their ids are in created / removed).
func (s *Store) UpsertServerNodes(ctx context.Context, serverID int64, gen []GeneratedNode) (created, updated, removed []int64, err error) {
	return s.upsertServerNodes(ctx, serverID, gen)
}

// GeneratedNodeRefs lists the references to generated nodes of server whose
// inbound key is not in keep (nil = all), as Chinese strings.
func (s *Store) GeneratedNodeRefs(ctx context.Context, server int64, keep map[string]bool) ([]string, error) {
	return s.generatedNodeRefs(ctx, server, keep)
}
