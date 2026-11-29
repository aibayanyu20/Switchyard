// Package store persists everything in one SQLite file (pure-Go driver
// modernc.org/sqlite, no CGO).
//
// CONTRACT: the exported API below is used by internal/api. Implementations
// may add unexported helpers and new files, but must keep these signatures.
package store

import (
	"context"
	"errors"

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
// UpdateNode replaces name/source/outbound/enabled (and re-summarises).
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
