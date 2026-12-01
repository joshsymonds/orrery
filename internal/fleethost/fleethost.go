// Package fleethost is the controller's side of one remote host over the inbox. A Host runs a host's session holders and
// host operations by queuing a Work for the host in its inbox, and by taking the connection a holder link carries.
package fleethost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"time"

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
	// CallHost queues work in host's inbox, waits for the host to answer it, and returns the Result the host gives it.
	CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error)
	// Link queues work in host's inbox for a host-work kind that needs a connection, and returns the connection the host
	// dialed for it, and the Result the host gives the Work.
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

// New returns the Host that cfg describes. A nil cfg.Clock takes holder.SystemClock{}, and a nil cfg.Logger discards what
// the Host logs.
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

// ProcessAlive reports whether the process with pid lives on the host under the start time start. It is a stub.
func (h *Host) ProcessAlive(_ context.Context, _ int, _ int64) (bool, error) {
	return false, unsupported("Host.ProcessAlive")
}

// HolderAlive reports whether the holder directory dir lives on the host. It is a stub.
func (h *Host) HolderAlive(_ context.Context, _ string) (bool, error) {
	return false, unsupported("Host.HolderAlive")
}

// HostState returns the host's state, as its agent samples it. It is a stub.
func (h *Host) HostState(_ context.Context) (grants.HostState, error) {
	return grants.HostState{}, unsupported("Host.HostState")
}

// Name returns the orrery name of the host, as Config names it.
func (h *Host) Name() string {
	return h.cfg.Name
}

// Exec returns the git, file-system and process operations of the host.
func (h *Host) Exec() *Exec {
	return &Exec{host: h}
}

// Exec is the git, file-system and process operations of one remote host. It has the methods of hostexec.Host, which
// it runs through the host's inbox.
type Exec struct {
	host *Host
}

// Git runs one git run on the host, as hostexec.Host.Git does. It is a stub.
func (e *Exec) Git(_ context.Context, _ hostexec.GitCall) ([]byte, error) {
	return nil, unsupported("Exec.Git")
}

// Command runs one program on the host, as hostexec.Host.Command does. It is a stub.
func (e *Exec) Command(_ context.Context, _ hostexec.CommandCall) ([]byte, error) {
	return nil, unsupported("Exec.Command")
}

// ReadFile reads the file at path on the host. It is a stub.
func (e *Exec) ReadFile(_ context.Context, _ string) ([]byte, error) {
	return nil, unsupported("Exec.ReadFile")
}

// ReadRooted reads the regular file name inside root on the host. It is a stub.
func (e *Exec) ReadRooted(_ context.Context, _, _ string) ([]byte, error) {
	return nil, unsupported("Exec.ReadRooted")
}

// Stat describes the file at path on the host, following symlinks. It is a stub.
func (e *Exec) Stat(_ context.Context, _ string) (fs.FileInfo, error) {
	return nil, unsupported("Exec.Stat")
}

// Lstat describes the file at path on the host without following a final symlink. It is a stub.
func (e *Exec) Lstat(_ context.Context, _ string) (fs.FileInfo, error) {
	return nil, unsupported("Exec.Lstat")
}

// ReadDir lists the directory at path on the host. It is a stub.
func (e *Exec) ReadDir(_ context.Context, _ string) ([]fs.DirEntry, error) {
	return nil, unsupported("Exec.ReadDir")
}

// WriteFile writes data to the file at path on the host. It is a stub.
func (e *Exec) WriteFile(_ context.Context, _ string, _ []byte, _ fs.FileMode) error {
	return unsupported("Exec.WriteFile")
}

// Symlink makes link a symbolic link to target on the host. It is a stub.
func (e *Exec) Symlink(_ context.Context, _, _ string) error {
	return unsupported("Exec.Symlink")
}

// MkdirTemp makes a new directory in dir on the host. It is a stub.
func (e *Exec) MkdirTemp(_ context.Context, _, _ string) (string, error) {
	return "", unsupported("Exec.MkdirTemp")
}

// MkdirAll makes path and any missing parents of it on the host. It is a stub.
func (e *Exec) MkdirAll(_ context.Context, _ string, _ fs.FileMode) error {
	return unsupported("Exec.MkdirAll")
}

// Remove removes the file or empty directory at path on the host. It is a stub.
func (e *Exec) Remove(_ context.Context, _ string) error {
	return unsupported("Exec.Remove")
}

// RemoveAll removes path and everything under it on the host. It is a stub.
func (e *Exec) RemoveAll(_ context.Context, _ string) error {
	return unsupported("Exec.RemoveAll")
}

// EvalSymlinks returns path with every symlink in it resolved, on the host. It is a stub.
func (e *Exec) EvalSymlinks(_ context.Context, _ string) (string, error) {
	return "", unsupported("Exec.EvalSymlinks")
}

// SessionDir returns the directory of a session's holder files under holders on the host. It is a stub.
func (e *Exec) SessionDir(_, _ string) (string, error) {
	return "", unsupported("Exec.SessionDir")
}

// Launch starts the child cfg describes under a holder on the host. It is a stub.
func (e *Exec) Launch(_ context.Context, _ hostexec.Launch) (hostexec.Held, error) {
	return nil, unsupported("Exec.Launch")
}

// Reattach takes over the gate holder that serves dir on the host. It is a stub.
func (e *Exec) Reattach(_ context.Context, _, _ string) (hostexec.Held, error) {
	return nil, unsupported("Exec.Reattach")
}

// Stop ends the holder that serves dir on the host and leaves dir in place. It is a stub.
func (e *Exec) Stop(_ context.Context, _ string) error {
	return unsupported("Exec.Stop")
}

// Clear stops the holder that serves dir on the host and removes dir. It is a stub.
func (e *Exec) Clear(_ context.Context, _ string) error {
	return unsupported("Exec.Clear")
}

// ExitRecord returns the exit record that the holder of dir left on the host, and false when it left none. It is a stub
// that reports none.
func (e *Exec) ExitRecord(_ string) (hostexec.Exit, bool) {
	return hostexec.Exit{}, false
}

// KillLeftovers kills the processes that a session's child left running on the host. It is a stub.
func (e *Exec) KillLeftovers(_ string) error {
	return unsupported("Exec.KillLeftovers")
}
