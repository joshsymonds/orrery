package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// controllerHostName is the orrery name of the controller's own host in these tests. The Manager resolves its sessions'
// hosts by name, the controller's among them, so the name is an ordinary host name.
const controllerHostName = "ctl"

// controllerFake is the controller's own host in these tests: a holderhost.Local that holds its holders under the state
// directory it was built with. It records each Launch by session id and each Sessions listing, so a test can tell that
// the controller's work went through it.
type controllerFake struct {
	holderhost.Host
	mu       sync.Mutex
	launches []string
	listings int
}

// Launch records the session spec names, then launches it on the Local.
func (h *controllerFake) Launch(ctx context.Context, spec holderhost.Spec) (*session.Attached, error) {
	h.mu.Lock()
	h.launches = append(h.launches, spec.Session)
	h.mu.Unlock()
	return h.Host.Launch(ctx, spec)
}

// Sessions records the listing, then returns the Local's.
func (h *controllerFake) Sessions(ctx context.Context) ([]string, error) {
	h.mu.Lock()
	h.listings++
	h.mu.Unlock()
	return h.Host.Sessions(ctx)
}

// launched reports whether Launch was called with the session id.
func (h *controllerFake) launched(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.launches, id)
}

// listed returns how many times Sessions was called.
func (h *controllerFake) listed() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listings
}

// newControllerFake returns the controller's host, a controllerFake over a Local that holds its holders under stateHost
// and runs them under scope, or plainly when scope is empty.
func newControllerFake(t *testing.T, scope, stateHost string) *controllerFake {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	return &controllerFake{Host: holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateHost,
		Scope:    scope,
		CronHook: true,
	})}
}

// newControllerManager returns a Manager named controllerHostName whose only host is fake. Its own state directory is
// stateCtl, under which no holder is built, since the Manager builds no holder host of its own. It runs under scope and
// is closed at the end of the test.
func newControllerManager(
	t *testing.T, s *store.Store, writer *Writer, fake *controllerFake, scope, stateCtl string,
) *Manager {
	t.Helper()
	m := newHostedManager(t, Config{
		Writer:      writer,
		Now:         fixedClock,
		Store:       s,
		HolderScope: scope,
		StateDir:    stateCtl,
		HostName:    controllerHostName,
		Hosts:       map[string]holderhost.Host{controllerHostName: fake},
	})
	t.Cleanup(m.Close)
	return m
}

// TestControllerRunsNodeManagerStartsThroughHost: a start that names no host and one that names the controller's host
// each launch through the fake under Hosts[HostName], and the Manager builds no holder host of its own, so no holder of
// either is made under its state directory.
func TestControllerRunsNodeManagerStartsThroughHost(t *testing.T) {
	t.Parallel()
	// Register TempDir cleanup first. Close detaches these holders, so holderRoot
	// must stop their children before TempDir removes the directories they write to.
	stateCtl := t.TempDir()
	stateHost := holderRoot(t)
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	fake := newControllerFake(t, "", stateHost)
	m := newControllerManager(t, s, writer, fake, "", stateCtl)

	unnamed, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start naming no host: %v", err)
	}
	named, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi", Host: controllerHostName})
	if err != nil {
		t.Fatalf("Start naming %s: %v", controllerHostName, err)
	}
	for _, id := range []string{unnamed, named} {
		if !fake.launched(id) {
			t.Fatalf("session %s did not launch through host %s", id, controllerHostName)
		}
		if got := historyOf(t, path, id).Host; got != controllerHostName {
			t.Fatalf("row host of %s = %q, want %s", id, got, controllerHostName)
		}
		if _, err := os.Stat(holderDirOf(stateHost, id)); err != nil {
			t.Fatalf("holder of %s under the host's state directory: %v", id, err)
		}
		if _, err := os.Stat(holderDirOf(stateCtl, id)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("holder of %s under the Manager's state directory: stat = %v, want none", id, err)
		}
	}
}

// TestControllerRunsNodeManagerResumesThroughHost: after a restart, Reconcile lists the controller's holders through the
// fake's Sessions, re-adopts a live session through the fake, and settles a working row of the controller's host that
// the listing does not hold: its turn is interrupted from that listing, with no spool read.
func TestControllerRunsNodeManagerResumesThroughHost(t *testing.T) {
	t.Parallel()
	scope := fakeSystemdRunPath(t)
	stateHost := holderRoot(t)
	stateCtl := t.TempDir()
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	fake := newControllerFake(t, scope, stateHost)
	first := newControllerManager(t, s, writer, fake, scope, stateCtl)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: "STALL"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, engineOf(first), "the stalled block's unfinished text", func() bool {
		return countRows(t, path, "engine_text") == 1
	})
	pid := fakePID(t, dir)
	first.Close()
	requireProcessRunning(t, pid)

	gone := "fedcba9876543210fedcba9876543210"
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: gone, Dir: t.TempDir(), State: "working", Host: controllerHostName},
	}, time.Unix(1, 0)); err != nil {
		t.Fatalf("seed engine row %s: %v", gone, err)
	}

	second := newControllerManager(t, s, writer, fake, scope, stateCtl)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if fake.listed() == 0 {
		t.Fatalf("Reconcile did not list the holders of host %s", controllerHostName)
	}
	if !slices.Contains(second.Live(), id) {
		t.Fatalf("session %s is not live after Reconcile: live %v", id, second.Live())
	}
	requireProcessRunning(t, pid)
	row, err := s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}
	if row.State != "working" {
		t.Fatalf("state of re-adopted session %s = %q, want working", id, row.State)
	}
	noHolder, err := s.EngineSession(t.Context(), gone)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", gone, err)
	}
	if noHolder.State != "interrupted" || noHolder.Reason != "orreryd restarted during the turn" {
		t.Fatalf("row %s with no holder on %s = state %q reason %q, want interrupted by the restart",
			gone, controllerHostName, noHolder.State, noHolder.Reason)
	}
}

// TestControllerRunsNodeManagerDirNotStatted: a start into a directory that does not exist on this machine is not refused
// by the Manager, which hands it to the controller's host as it would any host's.
func TestControllerRunsNodeManagerDirNotStatted(t *testing.T) {
	t.Parallel()
	stateHost := holderRoot(t)
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	fake := newControllerFake(t, "", stateHost)
	m := newControllerManager(t, s, writer, fake, "", t.TempDir())

	missing := filepath.Join(t.TempDir(), "missing")
	id, err := m.Start(t.Context(), StartRequest{Dir: missing, Prompt: "hi"})
	if errors.Is(err, ErrBadDir) {
		t.Fatalf(
			"Start into %s, a directory this machine lacks, = %v; want it handed to host %s",
			missing,
			err,
			controllerHostName,
		)
	}
	if !fake.launched(id) {
		t.Fatalf("session %s did not launch through host %s", id, controllerHostName)
	}
}

// TestControllerRunsNodeManagerCloseDetaches: with no holder scope, Close detaches a session on the controller's host, as it
// detaches any host's that does not keep its holders' spools here. Its holder and child keep running, and Close records
// nothing for the session, as it does for any detached session.
func TestControllerRunsNodeManagerCloseDetaches(t *testing.T) {
	t.Parallel()
	stateHost := holderRoot(t)
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	fake := newControllerFake(t, "", stateHost)
	m := newControllerManager(t, s, writer, fake, "", t.TempDir())
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "STALL"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, engineOf(m), "the stalled block's unfinished text", func() bool {
		return countRows(t, path, "engine_text") == 1
	})
	pid := fakePID(t, dir)

	m.Close()

	requireProcessRunning(t, pid)
	conn, err := holder.Dial(t.Context(), holderSocket(t, stateHost, id))
	if err != nil {
		t.Fatalf("holder of session %s does not answer hello after Close: %v", id, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close holder connection: %v", err)
	}
	row, err := s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession: %v", err)
	}
	if row.State != "working" || row.Reason != "" {
		t.Fatalf(
			"detached session after Close = state %q reason %q, want working with no reason",
			row.State,
			row.Reason,
		)
	}
}
