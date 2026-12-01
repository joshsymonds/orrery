package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// newHostKeeper returns the fleetctl.Keeper that records the reports of the hosts in st, the open store, each host's
// pane transitions through hub.observeRemote, which routes them as that host's pane notices, and each queued send
// whose landing fails through hub.observeUndelivered, which routes it as a notice of its own. The Keeper stamps each
// heard time with now, the controller's clock, and logs to logger. It answers each remote host that the hosts file that
// getenv locates lists, heard or not. A hosts file that does not load is an error.
func newHostKeeper(
	ctx context.Context, st *store.Store, hub *relay, now func() time.Time, logger *slog.Logger,
	getenv func(string) string,
) (*fleetctl.Keeper, error) {
	file, err := loadHostsFile(getenv)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(file.Hosts))
	for _, host := range file.Hosts {
		names = append(names, host.Name)
	}
	return fleetctl.New(fleetctl.Config{
		Store: st,
		Hosts: names,
		Now:   now,
		Transitions: func(host string, event node.PaneEvent) {
			hub.observeRemote(ctx, host, event)
		},
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			hub.observeUndelivered(ctx, host, work, result)
		},
		Logger: logger,
	}), nil
}

// attachHostKeeper sets the Keeper of opts.fleet to the keeper of the hosts file that getenv locates, which records the
// reports of the hosts in st, and its Work to the same keeper, which runs the hosts' pane work. A hosts file that does
// not load is an error, and then no Keeper is set, so the Fleet service refuses its RPCs as unavailable.
func attachHostKeeper(
	ctx context.Context, opts options, st *store.Store, hub *relay, logger *slog.Logger, getenv func(string) string,
) error {
	keeper, err := newHostKeeper(ctx, st, hub, time.Now, logger, getenv)
	if err != nil {
		return err
	}
	opts.fleet.Keeper = keeper
	opts.fleet.Work = keeper
	return nil
}

// fleetSecretOf returns the fleet secret that the file at path holds, which each client of a hosts file's agent sends.
// A file that lists no host needs none, so it returns "" and no error. A file that lists a host needs one: an unset
// path, or a file that node.ReadSecret refuses, is an error that names --fleet-secret.
func fleetSecretOf(file hosts.File, path string) (string, error) {
	if len(file.Hosts) == 0 {
		return "", nil
	}
	if path == "" {
		return "", errors.New("--fleet-secret: needed, since hosts.toml lists a host, the file of the fleet secret")
	}
	secret, err := node.ReadSecret(path)
	if err != nil {
		return "", fmt.Errorf("--fleet-secret: %w", err)
	}
	return secret, nil
}

// loadHostsFile returns the hosts file that getenv locates, as controllerHost reads it: the zero File when no path can
// be located, which is when neither XDG_CONFIG_HOME nor HOME is set, and the file's contents otherwise. A file that
// does not load is an error.
func loadHostsFile(getenv func(string) string) (hosts.File, error) {
	var file hosts.File
	if _, pathErr := hosts.Path(getenv); pathErr == nil {
		loaded, err := hosts.Load(getenv)
		if err != nil {
			return hosts.File{}, fmt.Errorf("load hosts: %w", err)
		}
		file = loaded
	}
	return file, nil
}

// hostClients returns one node.Client for each host of the hosts file that getenv locates, by the host's name. Each
// client dials its host's agent with net.Dialer, and sends the fleet secret that the file at fleetSecretFile holds.
// Each client times its waits on clock, which node.NewClient takes as holder.SystemClock{} when clock is nil.
// startSessions routes each host's work through its client, and the caller-event delivery wakes panes through the same
// clients (see paneWaiters and holderHosts). A hosts file that does not load, or a fleet secret that fleetSecretOf
// refuses, is logged, and no client is returned. controllerHost has already refused the same file and flag.
func hostClients(
	ctx context.Context, getenv func(string) string, logger *slog.Logger, fleetSecretFile string, clock holder.Clock,
) map[string]*node.Client {
	file, err := loadHostsFile(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "remote hosts: serving without their agents", "error", err)
		return nil
	}
	secret, err := fleetSecretOf(file, fleetSecretFile)
	if err != nil {
		logger.ErrorContext(ctx, "remote hosts: serving without their agents", "error", err)
		return nil
	}
	var dialer net.Dialer
	clients := make(map[string]*node.Client, len(file.Hosts))
	for _, host := range file.Hosts {
		clients[host.Name] = node.NewClient(node.ClientConfig{
			Name: host.Name, Address: host.Address, Dial: dialer.DialContext, Secret: secret, Logger: logger,
			Clock: clock,
		})
	}
	return clients
}

// routedHosts returns the hostexec.Map that startSessions resolves each host's work through, and the node.Client of each
// hosts.toml host by the host's name. The controller's own Local is under hostName, and each client's RemoteHost is under
// its host's name, each passed through opts.wrapHost. A hosts file that does not load leaves the map with the controller
// alone and no clients (see hostClients).
func routedHosts(
	ctx context.Context, opts options, hostName string, getenv func(string) string, logger *slog.Logger,
) (hostexec.Map, map[string]*node.Client) {
	clients := hostClients(ctx, getenv, logger, opts.fleetSecret, opts.nodeClock)
	routed := hostexec.Map{hostName: opts.wrapHost(hostName, hostexec.NewLocal())}
	for name, client := range clients {
		routed[name] = opts.wrapHost(name, node.NewRemoteHost(client))
	}
	return routed, clients
}

// listsHost reports whether file lists a remote host named name.
func listsHost(file hosts.File, name string) bool {
	for _, host := range file.Hosts {
		if host.Name == name {
			return true
		}
	}
	return false
}

// hostPlacement returns the enginehost.Placement that places work by the hosts file that getenv locates: the controller
// is hostName, its alias is the file's top-level name when set, the default is the file's default, and the remote hosts
// are clients, by their names. A hosts file that does not load is an error, which controllerHost has already refused.
func hostPlacement(
	hostName string, getenv func(string) string, clients map[string]*node.Client,
) (*enginehost.Placement, error) {
	file, err := loadHostsFile(getenv)
	if err != nil {
		return nil, err
	}
	var aliases []string
	if file.Name != "" {
		aliases = []string{file.Name}
	}
	reachers := make(map[string]enginehost.Reacher, len(clients))
	for name, client := range clients {
		reachers[name] = client
	}
	return enginehost.NewPlacement(enginehost.PlacementConfig{
		Controller: hostName, Aliases: aliases, Default: file.Default, Hosts: reachers,
	}), nil
}

// holderHosts returns the holderhost.Host of each client, by the host's name. The session manager starts a session on a
// remote host through the holder host of that name.
func holderHosts(clients map[string]*node.Client) map[string]holderhost.Host {
	hosts := make(map[string]holderhost.Host, len(clients))
	for name, client := range clients {
		hosts[name] = client
	}
	return hosts
}

// paneWaiters returns the enginehost.PaneWaker of each client, by the host's name. HostPaneWake wakes a pane on that host
// through it.
func paneWaiters(clients map[string]*node.Client) map[string]enginehost.PaneWaker {
	agents := make(map[string]enginehost.PaneWaker, len(clients))
	for name, client := range clients {
		agents[name] = client
	}
	return agents
}

// controllerPageNotices returns the PageNotices serve answers the Notices service with: it watches pages, reports each
// seen notice to router at now's time, and lists and marks read router's notice history. A pane key that names no host
// is the controller's own pane, named orrery, while the hosts file that getenv locates lists no other host, and is
// dropped once it lists one. A hosts file that does not load is an error.
func controllerPageNotices(
	pages *inapp.Hub, router *route.Router, orrery string, now func() time.Time, getenv func(string) string,
) (*enginehost.PageNotices, error) {
	file, err := loadHostsFile(getenv)
	if err != nil {
		return nil, err
	}
	return enginehost.NewPageNotices(
		pages, router, router, now, enginehost.WithControllerPanes(orrery, len(file.Hosts) > 0),
	), nil
}
