package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
)

var errStartPlacement = errors.New("cannot start session")

// DefaultHost is the configured choice for a new session. Empty leaves the
// host to the caller's locality rules.
func (m *Manager) DefaultHost() string {
	if m.placement == nil {
		return ""
	}
	return m.placement.Default()
}

// startTarget is used only at creation. Explicit choices, including a
// stored schedule or Design, have priority over today's default.
func startTarget(p HostPlacer, controller, named, arrived string) (string, string, error) {
	reason := "Explicit host"
	if named == "" {
		if p == nil || p.Default() == "" {
			if arrived != "" {
				return arrived, "Caller host", nil
			}
			return controller, "Controller (no default configured)", nil
		}
		reason = "hosts.toml default"
	}
	if p == nil {
		return named, reason, nil
	}
	host, err := p.Place(named)
	if err != nil {
		return "", "", fmt.Errorf("place host: %w", err)
	}
	return host, reason, nil
}

// A resume uses resolveHost on the durable row without resolving a new default.
func (m *Manager) placeStart(ctx context.Context, req *StartRequest) (placedHost, error) {
	named := req.Host
	if req.PageDefault {
		named = ""
	}
	name, reason, err := startTarget(m.placement, m.hostName, named, "")
	if err != nil {
		return placedHost{}, err
	}
	place, err := m.resolveHost(name)
	if err != nil {
		return placedHost{}, err
	}
	req.PlacementReason = cmp.Or(req.PlacementReason, reason)
	if req.PageDefault && cmp.Or(req.Host, m.hostName) != name {
		return placedHost{}, fmt.Errorf(
			"%w: default host changed from %s to %s. Refresh hosts or choose a host",
			errStartPlacement,
			cmp.Or(req.Host, m.hostName),
			name,
		)
	}
	// Before accepting a new remote default, admit the folder on that node.
	// Explicit CLI starts retain their existing durable queue behavior.
	if req.PageFolder || req.PageDefault || named == "" && name != m.hostName {
		dir, failure := m.folders.Admit(ctx, name, req.Dir)
		if failure != nil {
			return placedHost{}, fmt.Errorf(
				"%w on %s (%s): %w. Restore the host and directory or choose another host",
				errStartPlacement,
				name,
				reason,
				failure,
			)
		}
		req.Dir = dir
	}
	return place, nil
}

// Reacher is a remote host that work is placed on. Reach reports whether the host reads reachable now, and returns a
// channel that closes at the next change of that. Heard returns when the host was last heard from, or the zero time when
// it never was. *fleethost.Host satisfies it, and reads both from the reports the host sends. Placement reads neither: a
// listed host is placed whatever its reach.
type Reacher interface {
	Reach() (bool, <-chan struct{})
	Heard() time.Time
}

// Compile-time check that *fleethost.Host is a Reacher.
var _ Reacher = (*fleethost.Host)(nil)

// HostPlacer places work on the host it names, and names the default host, which work naming no host takes.
type HostPlacer interface {
	// Place returns the orrery name of the host that work naming named runs on. A name that is none of the controller,
	// its aliases or the listed hosts fails with an error matching ErrUnknownHost. A listed host is placed whether or not
	// its agent reads reachable now: work queued for it waits in its inbox until the host answers.
	Place(named string) (string, error)
	// Default returns the orrery name of the default host, which work naming no host takes. Empty means the controller.
	Default() string
}

// PlacementConfig is what a Placement places work by. The controller's name and its aliases are the names that mean the
// controller, and the hosts are the remote hosts of hosts.toml, by name.
type PlacementConfig struct {
	// Controller is the name the controller's Local is routed under.
	Controller string
	// Aliases are other names that mean the controller, such as hosts.toml's top-level name.
	Aliases []string
	// Default is the default host's name, as hosts.toml names it. Empty means the controller.
	Default string
	// Hosts holds hosts.toml's remote hosts by name.
	Hosts map[string]Reacher
}

// Placement is the HostPlacer over a PlacementConfig.
type Placement struct {
	cfg PlacementConfig
}

// NewPlacement returns the Placement over cfg.
func NewPlacement(cfg PlacementConfig) *Placement {
	return &Placement{cfg: cfg}
}

// Compile-time check that *Placement is a HostPlacer.
var _ HostPlacer = (*Placement)(nil)

// Place returns the orrery name of the host that work naming named runs on. Work that names no host takes the default,
// or the controller when none is set. The controller and its aliases place the controller. A listed host places its name
// whether or not its agent reads reachable now: work queued for it waits in its inbox and lands when the host returns, so
// an unheard host is placed as a heard one is. A name that is none of these fails with an error matching ErrUnknownHost.
// Placement reads no reach, no load and no memory.
func (p *Placement) Place(named string) (string, error) {
	if named == "" {
		named = p.cfg.Default
	}
	if named == "" || p.isController(named) {
		return p.cfg.Controller, nil
	}
	if _, ok := p.cfg.Hosts[named]; !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownHost, named)
	}
	return named, nil
}

// Default returns the orrery name of the default host that Place places work naming no host on. A default that is the
// controller or one of its aliases is the controller's name. Empty means no default is set. Default does not read reach.
func (p *Placement) Default() string {
	switch {
	case p.cfg.Default == "":
		return ""
	case p.isController(p.cfg.Default):
		return p.cfg.Controller
	default:
		return p.cfg.Default
	}
}

// isController reports whether name is the controller's name or one of its aliases.
func (p *Placement) isController(name string) bool {
	return name == p.cfg.Controller || slices.Contains(p.cfg.Aliases, name)
}

type reachSource interface {
	Reach() (bool, <-chan struct{})
}

// The controller's own node takes work over a local socket before its
// first heartbeat. Watch the Take itself so that a disconnect also ends
// admission immediately, even with a recent heartbeat.
func whileServing(parent context.Context, host reachSource, controller bool) (context.Context, context.CancelFunc) {
	if node, ok := host.(hostReadier); controller && ok {
		ready, changed := node.Ready()
		return whileOnline(parent, ready, changed)
	}
	return whileReachable(parent, host)
}

// A synchronous check cannot wait on a disconnected node. The caller
// can retry after contact returns, even when it has no RPC deadline.
func whileReachable(parent context.Context, host reachSource) (context.Context, context.CancelFunc) {
	online, changed := host.Reach()
	return whileOnline(parent, online, changed)
}

func whileOnline(parent context.Context, online bool, changed <-chan struct{}) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if !online {
		cancel()
		return ctx, cancel
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-changed:
			cancel()
		}
	}()
	return ctx, cancel
}
