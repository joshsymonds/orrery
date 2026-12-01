// Package fleethost is the controller's side of one remote host over the inbox. A Host runs a host's session holders and
// host operations by queuing a Work for the host in its inbox, and by taking the connection a holder link carries.
package fleethost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

// Keeper is the controller's record of its hosts that a Host works through: it queues Work for a host and waits for the
// Result, it takes the connection a host dials for a Work, and it reports each host's reachability and heartbeat. The
// fleetctl Keeper is one.
type Keeper interface {
	// CallHost queues work in host's inbox, waits for the host to answer it, and returns the Result the host gives it. A host
	// it cannot reach, or that does not answer in time, is an error that matches holderhost.ErrUnreachable and names host.
	CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error)
	// Link queues work in host's inbox for a host-work kind that needs a connection, and returns the connection the host
	// dialed for it, and the Result the host gives the Work. The connection is nil unless the Result is ok, and it stays open
	// after ctx ends. A host it cannot reach, or that does not answer in time, is an error that matches
	// holderhost.ErrUnreachable and names host.
	Link(ctx context.Context, host string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error)
	// Reach reports whether host is reachable now, and returns a channel that closes at the next change in that.
	Reach(host string) (bool, <-chan struct{})
	// Heard returns the time host was last heard from, or the zero time when it has never been heard.
	Heard(host string) time.Time
	// Heartbeat returns host's stored heartbeat and the time it was heard.
	Heartbeat(ctx context.Context, host string) (*fleetv1.Heartbeat, time.Time, error)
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

// Reports is what a Host reports of its host: the host's state, which its host_state Work answers, and its folder roots,
// its panes and its load, which the host's stored Heartbeat carries.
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

// unsupported is the error a stub method returns. It names the method and wraps errors.ErrUnsupported.
func unsupported(method string) error {
	return fmt.Errorf("fleethost: %s: %w", method, errors.ErrUnsupported)
}

// Launch starts the session that spec describes under a holder on the host, and returns it as a session. It is a stub.
func (h *Host) Launch(_ context.Context, _ holderhost.Spec) (*session.Session, error) {
	return nil, unsupported("Host.Launch")
}

// Reattach takes over the holder of session id at replayFrom, speaking version. It is a stub.
func (h *Host) Reattach(
	_ context.Context, _ string, _ int64, _ int,
) (*holder.Process, []string, error) {
	return nil, nil, unsupported("Host.Reattach")
}

// Stop ends the holder of session id and leaves its directory in place. It is a stub.
func (h *Host) Stop(_ context.Context, _ string) error {
	return unsupported("Host.Stop")
}

// Kill ends the holder of session id without asking it. It is a stub.
func (h *Host) Kill(_ context.Context, _ string) error {
	return unsupported("Host.Kill")
}

// Clear empties the holder directory of session id. It is a stub.
func (h *Host) Clear(_ context.Context, _ string) error {
	return unsupported("Host.Clear")
}

// StopOrphan stops the child that the gone holder of session id recorded. It is a stub.
func (h *Host) StopOrphan(_ context.Context, _ string) error {
	return unsupported("Host.StopOrphan")
}

// OpenGone returns the child of session id as its gone holder left it, with its stdout from offset from. It is a stub.
func (h *Host) OpenGone(_ context.Context, _ string, _ int64) (holderhost.Gone, error) {
	return nil, unsupported("Host.OpenGone")
}

// Sessions returns the ids that have a holder directory on the host. It is a stub.
func (h *Host) Sessions(_ context.Context) ([]string, error) {
	return nil, unsupported("Host.Sessions")
}

// Reach reports whether the host is reachable now, and returns a channel that closes at the next change in that. It is a
// stub that reports the host unreachable, with a nil channel that never closes.
func (h *Host) Reach() (bool, <-chan struct{}) {
	return false, nil
}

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

// HostState returns the host's state, as its agent samples it. It is asked once, without a retry, as node.Client asks it.
func (h *Host) HostState(ctx context.Context) (grants.HostState, error) {
	work := &fleetv1.Work{Kind: &fleetv1.Work_HostState{HostState: &fleetv1.HostState{}}}
	res, err := h.send(ctx, "host state", work)
	if err != nil {
		return grants.HostState{}, err
	}
	answer := res.GetHostState()
	if answer == nil {
		return grants.HostState{}, h.missing("host state")
	}
	return hostStateOf(answer), nil
}

// hostStateOf returns the grants.HostState that answer describes.
func hostStateOf(answer *fleetv1.HostStateAnswer) grants.HostState {
	return grants.HostState{
		PressureSomeAvg10: answer.GetPressureSomeAvg10(),
		PressureRead:      answer.GetPressureRead(),
		MemTotal:          answer.GetMemTotal(),
		MemAvailable:      answer.GetMemAvailable(),
		CPUs:              int(answer.GetCpus()),
		GateSliceCPUUsec:  answer.GetGateSliceCpuUsec(),
		GateSliceMemory:   answer.GetGateSliceMemory(),
		Scopes:            answer.GetScopes(),
	}
}

// WakePane types text into pane of the tmux server column server when the pane is idle, and reports whether it did. It is
// a stub.
func (h *Host) WakePane(_ context.Context, _, _, _ string) (bool, error) {
	return false, unsupported("Host.WakePane")
}

// DeclinePane declines the open question on pane, which asks the question whose hash is questionHash. It is a stub.
func (h *Host) DeclinePane(_ context.Context, _, _ string) error {
	return unsupported("Host.DeclinePane")
}

// Roots returns the absolute directories whose folders the host reports. It is a stub.
func (h *Host) Roots(_ context.Context) ([]string, error) {
	return nil, unsupported("Host.Roots")
}

// ListPanes returns every pane of the host's tmux servers. It is a stub.
func (h *Host) ListPanes(_ context.Context) ([]*orreryv1.Pane, error) {
	return nil, unsupported("Host.ListPanes")
}

// Load returns the host's load and memory use. It is a stub.
func (h *Host) Load(_ context.Context) (node.Load, error) {
	return node.Load{}, unsupported("Host.Load")
}

// Heard returns the time the host was last heard from, or the zero time when it has never been heard. It is a stub that
// returns the zero time.
func (h *Host) Heard() time.Time {
	return time.Time{}
}

// Name returns the orrery name of the host, as Config names it.
func (h *Host) Name() string {
	return h.cfg.Name
}

// Exec returns the git, file-system and process operations of the host.
func (h *Host) Exec() *Exec {
	return &Exec{host: h}
}
