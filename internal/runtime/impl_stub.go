package runtime

// STUB — replace this file with the real implementation.

import (
	"context"
	"errors"
	"time"
)

var errUnavailable = errors.New("sing-box binary not available")

type impl struct{}

func newManager(Options) *Manager                      { return &Manager{} }
func (m *Manager) available() (bool, string)           { return false, "" }
func (m *Manager) apply(context.Context, []byte) error { return errUnavailable }
func (m *Manager) start(context.Context) error         { return nil }
func (m *Manager) stop() error                         { return nil }
func (m *Manager) status() Status                      { return Status{} }
func (m *Manager) delay(context.Context, string, string, time.Duration) (int, error) {
	return 0, errUnavailable
}
