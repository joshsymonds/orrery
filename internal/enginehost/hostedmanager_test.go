package enginehost

import (
	"maps"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
)

// testHostName is the name of the controller's host a test's Manager runs on when its Config names no HostName.
const testHostName = "test-host"

// newHostedManager returns the session Manager a test runs against. Every enginehost test builds its Manager here, so one
// place gives each test's Manager its controller host: a holderhost.Local under the Config's HostName, or under
// testHostName when the Config names none. A Config whose Hosts already holds that name keeps its own host.
func newHostedManager(_ testing.TB, cfg Config) *Manager {
	if cfg.HostName == "" {
		cfg.HostName = testHostName
	}
	hosts := make(map[string]holderhost.Host, len(cfg.Hosts)+1)
	maps.Copy(hosts, cfg.Hosts)
	if _, ok := hosts[cfg.HostName]; !ok {
		hosts[cfg.HostName] = holderhost.NewLocal(holderhost.LocalConfig{
			Shell:    cfg.Shell,
			Claude:   cfg.Claude,
			Environ:  cfg.Environ,
			StateDir: cfg.StateDir,
			Scope:    cfg.HolderScope,
			CronHook: true,
		})
	}
	cfg.Hosts = hosts
	return NewManager(cfg)
}
