package store

// STUB — replace this file with the real implementation.

import (
	"context"
	"errors"

	"switchyard/internal/model"
)

var errTODO = errors.New("store: not implemented")

type impl struct{}

func open(path string) (*Store, error)                              { return &Store{}, nil }
func (s *Store) close() error                                       { return nil }
func (s *Store) listNodes(context.Context) ([]model.Node, error)    { return nil, errTODO }
func (s *Store) getNode(context.Context, int64) (model.Node, error) { return model.Node{}, errTODO }
func (s *Store) createNodes(context.Context, []model.Node) ([]model.Node, error) {
	return nil, errTODO
}
func (s *Store) updateNode(context.Context, model.Node) (model.Node, error) {
	return model.Node{}, errTODO
}
func (s *Store) deleteNode(context.Context, int64) error             { return errTODO }
func (s *Store) setNodeLatency(context.Context, int64, int) error    { return errTODO }
func (s *Store) listDevices(context.Context) ([]model.Device, error) { return nil, errTODO }
func (s *Store) getDevice(context.Context, int64) (model.Device, error) {
	return model.Device{}, errTODO
}
func (s *Store) createDevice(context.Context, model.Device) (model.Device, error) {
	return model.Device{}, errTODO
}
func (s *Store) updateDevice(context.Context, model.Device) (model.Device, error) {
	return model.Device{}, errTODO
}
func (s *Store) replaceRules(context.Context, int64, []model.Rule) ([]model.Rule, error) {
	return nil, errTODO
}
func (s *Store) deleteDevice(context.Context, int64) error { return errTODO }
func (s *Store) getSettings(context.Context) (model.Settings, error) {
	return model.DefaultSettings(), nil
}
func (s *Store) saveSettings(context.Context, model.Settings) error { return errTODO }
func (s *Store) addConfigVersion(_ context.Context, v model.ConfigVersion) (model.ConfigVersion, error) {
	return v, errTODO
}
func (s *Store) listConfigVersions(context.Context, int) ([]model.ConfigVersion, error) {
	return nil, errTODO
}
func (s *Store) getConfigVersion(context.Context, int64) (model.ConfigVersion, error) {
	return model.ConfigVersion{}, errTODO
}
func (s *Store) lastAppliedConfig(context.Context) (model.ConfigVersion, error) {
	return model.ConfigVersion{}, ErrNotFound
}
func (s *Store) adminPasswordHash(context.Context) (string, error)  { return "", nil }
func (s *Store) setAdminPasswordHash(context.Context, string) error { return errTODO }
