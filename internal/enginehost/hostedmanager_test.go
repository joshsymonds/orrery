package enginehost

import "testing"

// newHostedManager returns the session Manager a test runs against. Every
// enginehost test builds its Manager here, so one place gives each test's
// Manager its controller host. At this base it is NewManager(cfg) and nothing else.
func newHostedManager(_ testing.TB, cfg Config) *Manager {
	return NewManager(cfg)
}
