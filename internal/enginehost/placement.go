package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/fleethost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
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
	if req.PageFolder || req.PageDefault || req.project.expected != "" || named == "" && name != m.hostName {
		dir, failure := m.folders.admit(ctx, name, req.Dir, req.project)
		if failure != nil {
			return placedHost{}, fmt.Errorf(
				"%w on %s (%s): %w. Restore the host and directory or choose another host",
				errStartPlacement,
				name,
				reason,
				failure,
			)
		}
		if req.project.expected != "" && req.Dir != dir {
			return placedHost{}, fmt.Errorf(
				"%w: selected directory changed. Check the project again",
				errStartPlacement,
			)
		}
		req.Dir = dir
	}
	return place, nil
}

type projectGuard struct {
	expected string
	threads  enginev1connect.ServiceThreadsHandler
}

// Project the freshly admitted path with the same identity rules as
// ResolveProject. Only a new start reaches this check, never an ID replay.
func (g projectGuard) verify(ctx context.Context, host, dir, checkout, root string) (string, error) {
	if g.expected == "" {
		return dir, nil
	}
	if g.threads == nil {
		return "", errors.New("project identity unavailable")
	}
	res, err := g.threads.Project(ctx, connect.NewRequest(&v1.ProjectRequest{
		Directories: []*v1.ProjectDirectory{{Host: host, Dir: dir, Checkout: checkout, Root: root, Checked: true}},
	}))
	if err != nil || len(res.Msg.DirectoryKeys) != 1 || res.Msg.DirectoryKeys[0] != g.expected {
		return "", errors.New("could not confirm the selected project. Check the directory again")
	}
	return dir, nil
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
	// Place returns the Vada name of the host that work naming named runs on. A name that is none of the controller,
	// its aliases or the listed hosts fails with an error matching ErrUnknownHost. A listed host is placed whether or not
	// its agent reads reachable now: work queued for it waits in its inbox until the host answers.
	Place(named string) (string, error)
	// Default returns the Vada name of the default host, which work naming no host takes. Empty means the controller.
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

// Place returns the Vada name of the host that work naming named runs on. Work that names no host takes the default,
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

// Default returns the Vada name of the default host that Place places work naming no host on. A default that is the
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

// The controller's own Take can open before its first heartbeat. Remote
// synchronous work needs both a recent heartbeat and a compatible Take.
// Either can disappear while the other still looks healthy.
func whileServing(parent context.Context, host reachSource, controller bool) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	var take, reach <-chan struct{}
	node, reportsReady := host.(hostReadier)
	if reportsReady {
		ready, changed := node.Ready()
		if !ready {
			cancel()
			return ctx, cancel
		}
		take = changed
	}
	if !controller || !reportsReady {
		online, changed := host.Reach()
		if !online {
			cancel()
			return ctx, cancel
		}
		reach = changed
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-take:
			cancel()
		case <-reach:
			cancel()
		}
	}()
	return ctx, cancel
}
