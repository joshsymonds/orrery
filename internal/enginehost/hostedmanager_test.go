package enginehost

import (
	"maps"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
)

// testHostName is the name of the controller's host a test's Manager runs on when its Config names no HostName.
const testHostName = "test-host"

// newHostedManager returns the session Manager a test runs against. Every enginehost test builds its Manager here, so one
// place gives each test's Manager its controller host: a holderhost.Local under the Config's HostName, or under
// testHostName when the Config names none. A Config whose Hosts already holds that name keeps its own host. A Config
// whose Environ names no XDG_CONFIG_HOME gets an empty one of its own, so no test reads the machine's role file.
func newHostedManager(tb testing.TB, cfg Config) *Manager {
	tb.Helper()
	if cfg.HostName == "" {
		cfg.HostName = testHostName
	}
	if _, ok := holderhost.EnvironValue(cfg.Environ, "XDG_CONFIG_HOME"); !ok {
		cfg.Environ = append(slices.Clone(cfg.Environ), "XDG_CONFIG_HOME="+tb.TempDir())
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
