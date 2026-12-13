// Package fleethost is the controller's side of one remote host over the inbox. A Host runs a host's session holders and
// host operations by queuing a Work for the host in its inbox, and by waiting for each Result.
package fleethost

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

// Keeper is the controller's record of its hosts that a Host works through: it queues Work for a host and waits for the
// Result, and it reports each host's reachability and heartbeat. The fleetctl Keeper is one.
type Keeper interface {
	// CallHost stores work in host's inbox, waits for the host to answer it, and returns the Result the host gives it. The work
	// is stored whether or not host holds an open Take and whether or not it is behind, and it waits however long the host is
	// away: the call has no bound of its own. When ctx ends first, the work is cancelled, and the error matches
	// holderhost.ErrUnreachable and names host. A write Work is the exception: it stays stored unsettled when ctx ends, so
	// the host still applies it once, and its error is ctx's.
	CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error)
	// Ready reports whether host is ready to take work: it holds an open Take and is not behind. It also returns a channel that
	// closes at the next change in that. A host op does not wait on it: the Keeper stores the op's Work whether or not host is
	// ready.
	Ready(host string) (bool, <-chan struct{})
	// Reach reports whether host is reachable now, and returns a channel that closes at the next change in that.
	Reach(host string) (bool, <-chan struct{})
	// Heard returns the time host was last heard from, or the zero time when it has never been heard.
	Heard(host string) time.Time
	// Heartbeat returns host's stored heartbeat and the time it was heard.
	Heartbeat(ctx context.Context, host string) (*fleetv1.Heartbeat, time.Time, error)
	// Health returns host's newest health message and the time the controller received it. A host that has sent none has an
	// empty Health and the zero time.
	Health(ctx context.Context, host string) (*fleetv1.Health, time.Time, error)
	// Follow stores a follow Work in host's inbox, or finds the unsettled follow of the same session or holder_dir, and
	// returns the follow's id. The follow's pushes are read through Feed, and its cursors are stored through Cursor.
	Follow(ctx context.Context, host string, work *fleetv1.Work) (string, error)
	// Feed registers the reader of the pushes of the follow named follow on host, from the stdout offset from. The
	// returned FollowFeed gives the bytes of each push once each, in offset order, and its Close ends the registration.
	Feed(host, follow string, from int64) FollowFeed
	// Cursor stores a reader registration or a flush acknowledgment for a follow, replacing a cursor no Take has sent.
	// The cursor is stored whether or not host holds an open Take.
	Cursor(ctx context.Context, host string, cursor *fleetv1.Cursor) error
}

// WrittenKeeper is a Keeper that also tells which stdin writes of a follow's session its host has applied. The fleetctl Keeper is
// one. A Keeper that is not one has no record of the writes, so Reattach returns none, as it did before the record was kept.
type WrittenKeeper interface {
	// Written returns the write ids that the holder of the session of the follow named follow has applied, as the controller
	// holds them, so that a re-attached process does not write them again.
	Written(ctx context.Context, host, follow string) ([]string, error)
}

// StoringKeeper is a Keeper that also stores a Work of a follow in host's inbox without waiting for the Result the host gives it,
// and that waits for the stops of a session stored there. The fleetctl Keeper is one. A Keeper that is not one cannot store a
// stop without waiting for its Result, so a stop of a session on it is an error rather than a wait.
type StoringKeeper interface {
	// StoreFollowWork stores work, a host-work Work that belongs to the follow named follow, in host's inbox as an item of that
	// follow, and returns once the item is stored. It waits for nothing: the item stays unsettled until the Result the host gives
	// it, or a cancel, settles it, and each Take of host sends it until then, whether or not ctx has ended.
	StoreFollowWork(ctx context.Context, host, follow string, work *fleetv1.Work) error
	// AwaitStops waits until each stop of the session named session that host's inbox holds unsettled has its Result, and returns
	// once none is unsettled. When ctx ends first, it returns ctx's error, and the stops stay stored and unsettled.
	AwaitStops(ctx context.Context, host, session string) error
}

// FollowFeed is the reader of the pushes of one follow, which Keeper.Feed registers.
type FollowFeed interface {
	// Read gives the pushed bytes once each, in offset order.
	Read(p []byte) (int, error)
	// Done returns a channel that closes once the follow settles.
	Done() <-chan struct{}
	// Result returns the Result that settles the follow.
	Result() *fleetv1.Result
	// Close ends the registration.
	Close() error
}

// AttachWaitFeed is a FollowFeed that also reports the attach wait of its follow, as hostexec.AttachWaiter describes. A
// FollowFeed that is not one reads as attached.
type AttachWaitFeed interface {
	AttachWait() (hostexec.AttachWait, <-chan struct{})
}

// StallFeed is a FollowFeed that also reports the stall of its follow's gate, as hostexec.StallWatcher describes. A
// FollowFeed that is not one reports no stall.
type StallFeed interface {
	Stall() (hostexec.Stall, <-chan struct{})
}

// Config is what a Host works with. Name is the orrery name of the host, as hosts.toml names it. Keeper queues the host's
// Work and reports its reachability and heartbeat. Clock supplies the timers the holder operations wait on. Logger
// receives what the Host logs.
type Config struct {
	Name   string
	Keeper Keeper
	Clock  holder.Clock
	Logger *slog.Logger
}

// Host is one remote host's session holders and host reports, reached through the host's inbox. Its methods are those of
// holderhost.Host and grants.HostProcesses, and HostState, WakePane, DeclinePane, Roots, ListPanes, Load, Heard, Name and
// Exec.
type Host struct {
	cfg Config
}

// New returns the Host that cfg describes. A nil cfg.Clock is holder.SystemClock{}, and a nil cfg.Logger discards what the
// Host logs.
func New(cfg Config) *Host {
	if cfg.Clock == nil {
		cfg.Clock = holder.SystemClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Host{cfg: cfg}
}

// Reports is what a Host reports of its host. The host's state and load come from the host's newest health, and its folder
// roots and its panes come from its stored heartbeat.
type Reports interface {
	// HostState returns the host's state, as grants.HostState describes it.
	HostState(ctx context.Context) (grants.HostState, error)
	// Roots returns the absolute directories whose folders the host reports.
	Roots(ctx context.Context) ([]string, error)
	// ListPanes returns every pane of the host's tmux servers.
	ListPanes(ctx context.Context) ([]*orreryv1.Pane, error)
	// Load returns the host's load and memory use.
	Load(ctx context.Context) (node.Load, error)
}

// Compile-time checks that *Host is the holderhost.Host, the grants.HostProcesses and the Reports of its host, and that
// *Exec is the hostexec.Host of the same host.
var (
	_ holderhost.Host      = (*Host)(nil)
	_ grants.HostProcesses = (*Host)(nil)
	_ Reports              = (*Host)(nil)
	_ hostexec.Host        = (*Exec)(nil)
)

// ProcessAlive reports whether the process with pid lives on the host under the start time start, as the host answers it.
func (h *Host) ProcessAlive(ctx context.Context, pid int, start int64) (bool, error) {
	work := &fleetv1.Work{
		Kind: &fleetv1.Work_ProcessAlive{ProcessAlive: &fleetv1.ProcessAlive{Pid: int64(pid), Start: start}},
	}
	res, err := h.call(ctx, "process alive", work)
	if err != nil {
		return false, err
	}
	return h.aliveOf("process alive", res.GetProcessAlive())
}

// HolderAlive reports whether the holder directory dir lives on the host, as the host answers it.
func (h *Host) HolderAlive(ctx context.Context, dir string) (bool, error) {
	work := &fleetv1.Work{Kind: &fleetv1.Work_HolderAlive{HolderAlive: &fleetv1.HolderAlive{HolderDir: dir}}}
	res, err := h.call(ctx, "holder alive", work)
	if err != nil {
		return false, err
	}
	return h.aliveOf("holder alive", res.GetHolderAlive())
}

// aliveOf returns whether the answer of op says a process or holder lives, or the error of an answer that carries none.
func (h *Host) aliveOf(op string, answer *fleetv1.AliveAnswer) (bool, error) {
	if answer == nil {
		return false, h.missing(op)
	}
	return answer.GetAlive(), nil
}

// HostState returns the host's state, as the newest health the host sent carries it. It queues no Work for the host.
func (h *Host) HostState(ctx context.Context) (grants.HostState, error) {
	readings, err := newestReadings(ctx, h)
	if err != nil {
		return grants.HostState{Sample: readings.GetSample()}, err
	}
	return hostStateOf(readings), nil
}

// hostStateOf returns the grants.HostState that readings hold. Its Scopes are a copy, so the caller does not share the map
// of the health message.
func hostStateOf(readings *fleetv1.HostReadings) grants.HostState {
	return grants.HostState{
		Sample:            readings.GetSample(),
		PressureSomeAvg10: readings.GetPressureSomeAvg10(),
		PressureRead:      readings.GetPressureRead(),
		MemTotal:          readings.GetMemTotal(),
		MemAvailable:      readings.GetMemAvailable(),
		CPUs:              int(readings.GetCpus()),
		GateSliceCPUUsec:  readings.GetGateSliceCpuUsec(),
		GateSliceMemory:   readings.GetGateSliceMemory(),
		Scopes:            maps.Clone(readings.GetScopes()),
		BusyCPUs:          readings.GetBusyCpus(),
		GPUs:              int(readings.GetGpus()),
		GPUBusy:           readings.GetGpuBusy(),
		VRAMBytes:         readings.GetVramTotal(),
		VRAMUsed:          readings.GetVramUsed(),
	}
}

// newestReadings returns the readings of host's newest health. A read error is returned wrapped. A host that has sent no
// health, or whose health carries no readings, is an error that names the host and says why.
func newestReadings(ctx context.Context, host *Host) (*fleetv1.HostReadings, error) {
	name := host.cfg.Name
	health, received, err := host.cfg.Keeper.Health(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("fleethost: health of %s: %w", name, err)
	}
	if received.IsZero() {
		return nil, fmt.Errorf("fleethost: host %s has sent no health", name)
	}
	readings := proto.CloneOf(health.GetReadings())
	if readings != nil {
		readings.Sample = grants.HealthSample(health, received)
	}
	if unread := health.GetReadingsUnread(); unread != "" {
		return readings, fmt.Errorf("fleethost: host %s has no readings: %s", name, unread)
	}
	if health.GetReadings() == nil {
		return nil, fmt.Errorf("fleethost: host %s sent health with no readings", name)
	}
	return readings, nil
}

// Name returns the orrery name of the host, as Config names it.
func (h *Host) Name() string {
	return h.cfg.Name
}

// Exec returns the git, file-system and process operations of the host.
func (h *Host) Exec() *Exec {
	return &Exec{host: h}
}
