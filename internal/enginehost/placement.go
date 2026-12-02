package enginehost

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
)

// ErrUnreachableHost means a host that work names is listed in hosts.toml but its agent cannot be reached now. The
// sentinel that means a name none of the controller, its aliases or the listed hosts answers to, ErrUnknownHost, is
// declared in manager.go and is the one Place returns for such a name.
var ErrUnreachableHost = errors.New("enginehost: host unreachable")

// Reacher is a remote host that work is placed on. Reach reports whether the host reads reachable now, and returns a
// channel that closes at the next change of that. Heard returns when the host was last heard from, or the zero time when
// it never was. *fleethost.Host satisfies it, and reads both from the reports the host sends.
type Reacher interface {
	Reach() (bool, <-chan struct{})
	Heard() time.Time
}

// Compile-time check that *fleethost.Host is a Reacher.
var _ Reacher = (*fleethost.Host)(nil)

// unreachableText returns the text of a refusal that names host as unreachable and when it was last heard, in
// fleetctl.UnavailableError's words. Zero heard says the host was never heard.
func unreachableText(host string, heard time.Time) string {
	return (&fleetctl.UnavailableError{Host: host, Heard: heard}).Error()
}

// HostPlacer places work on the host it names, and names the default host, which work naming no host takes.
type HostPlacer interface {
	// Place returns the orrery name of the host that work naming named runs on. A name that is none of the controller,
	// its aliases or the listed hosts fails with an error matching ErrUnknownHost, and a listed host whose agent cannot
	// be reached fails with an error matching ErrUnreachableHost.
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
// or the controller when none is set. The controller and its aliases place the controller. A listed host places its
// name when its Reacher reports it reachable, and otherwise fails with an error matching ErrUnreachableHost that names
// the host and when it was last heard; a name that is none of these fails with an error matching ErrUnknownHost. A
// default that is unreachable fails the same way, and nothing falls back to another host. Placement reads no load and
// no memory.
func (p *Placement) Place(named string) (string, error) {
	if named == "" {
		named = p.cfg.Default
	}
	if named == "" || p.isController(named) {
		return p.cfg.Controller, nil
	}
	reacher, ok := p.cfg.Hosts[named]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownHost, named)
	}
	if reachable, _ := reacher.Reach(); !reachable {
		return "", fmt.Errorf("%w (%s): %s", ErrUnreachableHost, unreachableText(named, reacher.Heard()), named)
	}
	return named, nil
}

// Default returns the orrery name of the default host that Place places work naming no host on. A default that is the
// controller or one of its aliases is the controller's name. Empty means no default is set. Default does not check
// that the host is reachable.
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
