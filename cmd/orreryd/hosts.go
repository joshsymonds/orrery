package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// newHostKeeper returns the fleetctl.Keeper that records the reports of the hosts in st, the open store, and sets it as
// hub's remote pane snapshots (see remotePanes). Each host's pane transitions go through hub.observeRemote, which routes
// them as that host's pane notices, and each queued send whose landing fails through hub.observeUndelivered, which
// routes it as a notice of its own. A Result that settles a Work its drive did not survive to take goes to hub.owned,
// which the flow's SettleOwned takes once startFlow sets it. A Result that settles a pane message's Work goes through
// hub.clientSettled to the client sender, which startSessions sets once it builds the sender. The Keeper stamps each
// heard time with now, the controller's clock, and logs to logger. It answers the controller's own name, hub.orrery, as
// one of its hosts, since
// the controller's node reports its panes and calls through sessions.sock under that name, and each remote host that the
// hosts file that getenv locates lists, heard or not. Before it returns, it cancels the work the previous controller's
// callers left (Keeper.CancelOrphans), so the Fleet service takes no stream before that is settled. That cancel is not
// cut short by ctx, since a signal that ends the start must not leave the work unsettled. A hosts file that does not
// load, or a failure to cancel that work, is an error. An await of a host the start refuses is logged with its host and
// the kind of its Work. newHostKeeper calls no start-await seam.
func newHostKeeper(
	ctx context.Context, st *store.Store, hub *relay, now func() time.Time, logger *slog.Logger,
	getenv func(string) string,
) (*fleetctl.Keeper, error) {
	return newHostKeeperOn(ctx, st, hub, now, time.After, logger, getenv, nil)
}

// newHostKeeperOn is newHostKeeper with the timer of each host's offline deadline set to after, the clock orreryd reads its
// intervals from (see attachHostKeeper). A nil after is time.After. An await of a host the start refuses is logged with
// its host and the kind of its Work, and then startAwait, when set, is called with the same host and kind.
func newHostKeeperOn(
	ctx context.Context, st *store.Store, hub *relay, now func() time.Time, after func(time.Duration) <-chan time.Time,
	logger *slog.Logger, getenv func(string) string, startAwait func(host, kind string),
) (*fleetctl.Keeper, error) {
	file, err := loadHostsFile(getenv)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(file.Hosts)+1)
	names = append(names, hub.orrery)
	for _, remote := range file.Hosts {
		names = append(names, remote.Name)
	}
	keeper := fleetctl.New(fleetctl.Config{
		Store: st,
		Hosts: names,
		Now:   now,
		After: after,
		Transitions: func(host string, event node.PaneEvent) {
			hub.observeRemote(ctx, host, event)
		},
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			hub.observeUndelivered(ctx, host, work, result)
		},
		Owned: func(_ string, owner fleetctl.Owner, _ *fleetv1.Work, result *fleetv1.Result) {
			if !hub.owned.settle(ctx, owner, result) {
				logger.ErrorContext(ctx, "result for a host call with no flow to settle it",
					"epic", owner.Epic, "seq", owner.Seq)
			}
		},
		PaneResult: func(_ string, work int64, result *fleetv1.Result) {
			if err := hub.clientSettled.settle(ctx, work, result); err != nil {
				logger.ErrorContext(ctx, "settle the message of a pane work", "work", work, "error", err)
			}
		},
		StartAwait: func(host, kind string) {
			logger.ErrorContext(ctx, "host work refused under orreryd's start", "host", host, "kind", kind)
			if startAwait != nil {
				startAwait(host, kind)
			}
		},
		Logger: logger,
	})
	hub.panes = keeper
	if err = keeper.CancelOrphans(context.WithoutCancel(ctx)); err != nil {
		return nil, fmt.Errorf("cancel the work of the previous controller: %w", err)
	}
	return keeper, nil
}

// attachHostKeeper sets the Keeper of opts.fleet to the keeper of the hosts file that getenv locates, which records the
// reports of the hosts in st, and its Work to the same keeper, which runs the hosts' pane work. A hosts file that does
// not load is an error, and then no Keeper is set, so the Fleet service refuses its RPCs as unavailable.
func attachHostKeeper(
	ctx context.Context, opts options, st *store.Store, hub *relay, logger *slog.Logger, getenv func(string) string,
) error {
	// The Keeper's offline deadlines are timers on the clock orreryd reads its intervals from, which is the wall clock unless
	// ORRERY_CLOCK names a driven clock (see opts.intervals).
	after := time.After
	if opts.intervals != nil {
		after = opts.intervals.After
	}
	keeper, err := newHostKeeperOn(ctx, st, hub, time.Now, after, logger, getenv, opts.startAwait)
	if err != nil {
		return err
	}
	opts.fleet.Keeper = keeper
	opts.fleet.Work = keeper
	return nil
}

// remoteFiles resolves each host's name to the hostexec.Host that orreryd's routing gives it, so a remote pane's transcript
// and context stamp are read through that host's file ops. startSessions sets it to the routing before the session socket
// serves, and until then no host resolves.
type remoteFiles struct {
	mu    sync.Mutex
	hosts hostexec.Hosts
}

// set makes routing the Hosts that host resolves names through.
func (f *remoteFiles) set(routing hostexec.Hosts) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts = routing
}

// host returns the Host that the routing gives the name, or an error matching hostexec.ErrUnknownHost when the routing
// names no such host, or when none is set.
func (f *remoteFiles) host(name string) (hostexec.Host, error) {
	f.mu.Lock()
	routing := f.hosts
	f.mu.Unlock()
	if routing == nil {
		routing = hostexec.Map{}
	}
	host, err := routing.Host(name)
	if err != nil {
		return nil, fmt.Errorf("files of host %q: %w", name, err)
	}
	return host, nil
}

// fleetReports is the sink of the Fleet service's ReportRead and ReportInput RPCs. A read a host reports keeps its read
// time under the host's pane key, and an input a host reports notes the viewing tracker with that host.
type fleetReports struct {
	reads   *readTimes
	viewing *viewTracker
}

// Read keeps the read time of key, the pane of a host and the time it was read.
func (s fleetReports) Read(_ context.Context, key notice.Key, read int64) {
	s.reads.note(key, read)
}

// Input notes the viewing report of host: the view key it names, and the unix seconds of the input.
func (s fleetReports) Input(_ context.Context, host string, input int64, view protocol.ViewKey) {
	s.viewing.noteFrom(host, input, view)
}

// ownedRelay hands the Results that settle a Work owned by a drive to the flow's SettleOwned, which startFlow sets. The
// Fleet service is served only once startFlow has set it, so every such Result reaches the flow, the previous
// controller's drives' included. Until then, and when no flow starts, settle reports false and hands nothing.
type ownedRelay struct {
	mu   sync.Mutex
	flow func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result)
}

// set makes flow the function that settle hands Results to.
func (r *ownedRelay) set(flow func(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flow = flow
}

// settle hands the Result of owner's Work to the flow and reports true, or reports false when no flow is set. The flow
// is called outside the lock.
func (r *ownedRelay) settle(ctx context.Context, owner fleetctl.Owner, result *fleetv1.Result) bool {
	r.mu.Lock()
	flow := r.flow
	r.mu.Unlock()
	if flow == nil {
		return false
	}
	flow(ctx, owner, result)
	return true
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

// loadClassesOf returns the classes that the classes file beside the hosts file getenv locates names, checked against
// file, the hosts file, and the reason that file did not load, empty when it loaded or when it is missing. A file that
// does not load names no class, and orreryd serves on without one. When no path can be located there is no classes
// file, so it names no class and gives no reason.
func loadClassesOf(getenv func(string) string, file hosts.File) ([]hosts.Class, string) {
	if _, pathErr := hosts.ClassesPath(getenv); pathErr != nil {
		return nil, ""
	}
	classes, err := hosts.LoadClasses(getenv, file)
	if err != nil {
		return nil, err.Error()
	}
	return classes, ""
}

// setClasses gives the grants broker the classes that loadClassesOf reads against the hosts file that getenv locates,
// and the reason they did not load, so the broker's status shows both. A hosts file that does not load gives the broker
// no class and that reason. It sets nothing when the host has no broker, which is when there is no store.
func (h *sessionHost) setClasses(getenv func(string) string) {
	if h.broker == nil {
		return
	}
	file, err := loadHostsFile(getenv)
	if err != nil {
		h.broker.SetClasses(nil, err.Error())
		return
	}
	classes, reason := loadClassesOf(getenv, file)
	h.broker.SetClasses(classes, reason)
}

// remoteHosts returns one fleethost.Host for each name of own and of each host of the hosts file that getenv locates,
// by the name. own is the controller's one name, whose node runs on the controller's machine and is reached through
// sessions.sock like any host's node. Each Host works through keeper, the Keeper that attachHostKeeper set, which is the
// Keeper the relay's Fleet service uses, and times its holder and retry waits on clock, which fleethost.New takes as
// holder.SystemClock{} when clock is nil. A hosts file that does not load is logged, and only own is returned:
// controllerHost has already refused the same file. Without a keeper no host can be reached, so none is returned, and
// that is logged too.
func remoteHosts(
	ctx context.Context, own string, getenv func(string) string, logger *slog.Logger, keeper fleethost.Keeper,
	clock holder.Clock,
) map[string]*fleethost.Host {
	file, err := loadHostsFile(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "remote hosts: serving without their agents", "error", err)
		file = hosts.File{}
	}
	if keeper == nil {
		logger.ErrorContext(ctx, "remote hosts: serving without their agents", "error", "no host keeper")
		return nil
	}
	remotes := make(map[string]*fleethost.Host, len(file.Hosts)+1)
	remotes[own] = fleethost.New(fleethost.Config{Name: own, Keeper: keeper, Clock: clock, Logger: logger})
	for _, host := range file.Hosts {
		remotes[host.Name] = fleethost.New(
			fleethost.Config{Name: host.Name, Keeper: keeper, Clock: clock, Logger: logger},
		)
	}
	return remotes
}

// routedHosts returns the hostexec.Map that startSessions resolves each host's work through, and the fleethost.Host of
// each host by its name (see remoteHosts). The controller's own host is under hostName, the same as each hosts.toml
// host, so no work runs on this machine's Local: each host's Exec is under its host's name, each passed through
// opts.wrapHost. The map is also set on opts.hostFiles, so the relay reads a remote pane's files through the same
// routing. Without a keeper there is no host, and the map is empty.
func routedHosts(
	ctx context.Context, opts options, hostName string, getenv func(string) string, logger *slog.Logger,
) (hostexec.Map, map[string]*fleethost.Host) {
	// The hosts work through the Keeper of opts.fleet, which attachHostKeeper set. It is nil when opts.fleet has none,
	// which is when no store is open.
	var keeper fleethost.Keeper
	if opts.fleet != nil {
		keeper, _ = opts.fleet.Keeper.(fleethost.Keeper)
	}
	remotes := remoteHosts(ctx, hostName, getenv, logger, keeper, opts.nodeClock)
	routed := hostexec.Map{}
	for name, host := range remotes {
		routed[name] = opts.wrapHost(name, host.Exec())
	}
	if opts.hostFiles != nil {
		opts.hostFiles.set(routed)
	}
	return routed, remotes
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
// is hostName, the controller's one name, the default is the file's default, and the remote hosts are the given hosts, by
// their names. A hosts file that does not load is an error, which controllerHost has already refused.
func hostPlacement(
	hostName string, getenv func(string) string, remotes map[string]*fleethost.Host,
) (*enginehost.Placement, error) {
	file, err := loadHostsFile(getenv)
	if err != nil {
		return nil, err
	}
	reachers := make(map[string]enginehost.Reacher, len(remotes))
	for name, host := range remotes {
		reachers[name] = host
	}
	return enginehost.NewPlacement(enginehost.PlacementConfig{
		Controller: hostName, Default: file.Default, Hosts: reachers,
	}), nil
}

// holderHosts returns the holderhost.Host of each remote host, by the host's name. The session manager starts a session on
// a remote host through the holder host of that name.
func holderHosts(remotes map[string]*fleethost.Host) map[string]holderhost.Host {
	hosts := make(map[string]holderhost.Host, len(remotes))
	for name, host := range remotes {
		hosts[name] = host
	}
	return hosts
}

// paneWaiters returns the enginehost.PaneWaker of each host, by the host's name, the controller's included. HostPaneWake
// wakes a pane on that host through it.
func paneWaiters(remotes map[string]*fleethost.Host) map[string]enginehost.PaneWaker {
	agents := make(map[string]enginehost.PaneWaker, len(remotes))
	for name, host := range remotes {
		agents[name] = host
	}
	return agents
}

// controllerWakePane returns the function that types into a pane of the controller's own machine, which the node of the
// controller's name runs and wakes through its agent in opts.paneAgents. Without that agent the function fails, and no
// pane is typed from this process.
func controllerWakePane(opts options) func(ctx context.Context, server, pane, text string) (bool, error) {
	agent, ok := opts.paneAgents[opts.orrery]
	if !ok {
		return func(_ context.Context, server, pane, _ string) (bool, error) {
			return false, fmt.Errorf(
				"wake pane %s of server %q: no node for the controller %q",
				pane,
				server,
				opts.orrery,
			)
		}
	}
	return agent.WakePane
}
