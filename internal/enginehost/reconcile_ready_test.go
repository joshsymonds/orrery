package enginehost

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// readyFar is the remote host the readiness tests run a session on. It is a holderhost.Local, so the session runs for real
// under its holder. Its reach and its readiness are the test's to set separately: SetReach follows the host's heartbeats,
// and SetReady the host's open Take. Its Sessions waits until the host is ready, as host work waits for its host, and it
// counts each listing it is asked for and each it answers, and each read of its readiness.
type readyFar struct {
	*holderhost.Local
	mu           sync.Mutex
	reachable    bool
	reachChanged chan struct{}
	ready        bool
	readyChanged chan struct{}
	readyReads   int
	asked        int
	answered     int
}

// newReadyFar returns a host that holds its holders under stateDir, reachable and ready.
func newReadyFar(sh, claude string, environ []string, stateDir string) *readyFar {
	return &readyFar{
		Local: holderhost.NewLocal(holderhost.LocalConfig{
			Shell: sh, Claude: claude, Environ: environ, StateDir: stateDir, CronHook: true,
		}),
		reachable:    true,
		reachChanged: make(chan struct{}),
		ready:        true,
		readyChanged: make(chan struct{}),
	}
}

// Reach reports the reach the test set, and the channel that closes at the next SetReach.
func (h *readyFar) Reach() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reachable, h.reachChanged
}

// SetReach sets the reach of the host, and closes the channel the last Reach returned.
func (h *readyFar) SetReach(reachable bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reachable = reachable
	close(h.reachChanged)
	h.reachChanged = make(chan struct{})
}

// Ready reports the readiness the test set, and the channel that closes at the next SetReady. It counts each read.
func (h *readyFar) Ready() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readyReads++
	return h.ready, h.readyChanged
}

// SetReady sets the readiness of the host, and closes the channel the last Ready returned.
func (h *readyFar) SetReady(ready bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ready = ready
	close(h.readyChanged)
	h.readyChanged = make(chan struct{})
}

// Sessions counts the listing as asked, and answers it once the host is ready to take work. While the host is not ready
// the listing waits, and it returns with ctx's error when ctx ends first.
func (h *readyFar) Sessions(ctx context.Context) ([]string, error) {
	h.mu.Lock()
	h.asked++
	h.mu.Unlock()
	for {
		ready, changed := h.Ready()
		if ready {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ids, err := h.Local.Sessions(ctx)
	h.mu.Lock()
	h.answered++
	h.mu.Unlock()
	return ids, err
}

// readinessReads returns the number of times the host's readiness was read.
func (h *readyFar) readinessReads() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.readyReads
}

// listings returns the number of listings the host was asked for, and the number it answered.
func (h *readyFar) listings() (asked, answered int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked, h.answered
}

// readyRig is a controller over the store s, whose remote host far holds a session, id, left running under its holder with
// its process pid, as a controller that was closed leaves it.
type readyRig struct {
	sh, claude string
	environ    []string
	root       string
	far        *readyFar
	store      *store.Store
	path       string
	writer     *Writer
	id         string
	pid        int
}

// newReadyRig starts a session on far, and closes the manager that started it, which leaves the session's holder running.
func newReadyRig(t *testing.T) readyRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := fakeClaudePath(t)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	root := holderRoot(t)
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	rig := readyRig{
		sh: sh, claude: claude, environ: environ, root: root,
		far: newReadyFar(sh, claude, environ, root), store: s, path: path, writer: writer,
	}

	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: hostBackFar})
	if err != nil {
		t.Fatalf("Start on %s: %v", hostBackFar, err)
	}
	rig.id = id
	waitHistory(t, engineOf(first), path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	rig.pid = fakePID(t, dir)
	first.Close()
	requireProcessRunning(t, rig.pid)
	return rig
}

// manager returns a controller manager over the rig's store whose other host is far. Its Close runs at the end of the test.
func (r readyRig) manager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(Config{
		Shell:    r.sh,
		Claude:   r.claude,
		Environ:  r.environ,
		HostName: hostBackHome,
		Hosts:    map[string]holderhost.Host{hostBackFar: r.far},
		Writer:   r.writer,
		Now:      fixedClock,
		Notifier: &fakeSink{},
		Store:    r.store,
	})
	t.Cleanup(m.Close)
	return m
}

// TestNodeUnreachableReachBeforeTakeReAdopts reconciles a controller while the remote host of a session is unreachable. The
// host then reads reachable before its Take opens, so it is not ready to take work, and the controller must still list its
// holders and re-adopt the session once the host is ready, with no further change of its reach.
func TestNodeUnreachableReachBeforeTakeReAdopts(t *testing.T) {
	t.Parallel()
	rig := newReadyRig(t)
	rig.far.SetReach(false)
	rig.far.SetReady(false)
	second := rig.manager(t)
	t.Cleanup(func() { closeAndClear(t, second, rig.root, rig.id) })
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while %s is unreachable: %v", hostBackFar, err)
	}
	if slices.Contains(second.Live(), rig.id) {
		t.Fatalf("session %s is live while %s is unreachable", rig.id, hostBackFar)
	}

	// The host reads reachable before its Take opens. The controller reads its readiness and waits for it, so it asks the
	// host for no holders yet, and the session is not re-adopted yet.
	reads := rig.far.readinessReads()
	rig.far.SetReach(true)
	waittest.Until(t, nil, "the controller reads the readiness of "+hostBackFar, func() bool {
		return rig.far.readinessReads() > reads
	})
	if asked, _ := rig.far.listings(); asked != 0 {
		t.Fatalf("the controller asked %s for its holders %d times before it was ready to take work, want none",
			hostBackFar, asked)
	}
	if slices.Contains(second.Live(), rig.id) {
		t.Fatalf("session %s is live before %s is ready to take work", rig.id, hostBackFar)
	}

	// The Take opens. The listing is asked and answered, and the session is re-adopted with no further change of reach.
	rig.far.SetReady(true)
	waittest.Until(t, nil, "the controller re-adopts the session on "+hostBackFar, func() bool {
		return slices.Contains(second.Live(), rig.id)
	})
	requireListedOnce(t, rig.far)
	requireProcessRunning(t, rig.pid)
}

// requireListedOnce fails the test unless far was asked for its holders once and answered once.
func requireListedOnce(t *testing.T, far *readyFar) {
	t.Helper()
	if asked, answered := far.listings(); asked != 1 || answered != 1 {
		t.Fatalf("%s was asked for its holders %d times and answered %d, want once each", hostBackFar, asked, answered)
	}
}

// TestReconcileStartReachableBeforeTakeReAdopts starts a controller while the remote host of a session reads reachable but
// is not yet ready to take work. The start pass passes over the host, and the controller reconciles it once it is ready,
// with no change of its reach.
func TestReconcileStartReachableBeforeTakeReAdopts(t *testing.T) {
	t.Parallel()
	rig := newReadyRig(t)
	rig.far.SetReady(false)
	second := rig.manager(t)
	t.Cleanup(func() { closeAndClear(t, second, rig.root, rig.id) })
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while %s is reachable and not ready: %v", hostBackFar, err)
	}

	// The start pass read the host's readiness and passed over it, and the host's watcher reads it again and waits for it.
	waittest.Until(t, nil, "the controller's watcher reads the readiness of "+hostBackFar, func() bool {
		return rig.far.readinessReads() >= 2
	})
	if asked, _ := rig.far.listings(); asked != 0 {
		t.Fatalf("the controller asked %s for its holders %d times before it was ready to take work, want none",
			hostBackFar, asked)
	}
	if slices.Contains(second.Live(), rig.id) {
		t.Fatalf("session %s is live before %s is ready to take work", rig.id, hostBackFar)
	}

	rig.far.SetReady(true)
	waittest.Until(t, nil, "the controller re-adopts the session on "+hostBackFar, func() bool {
		return slices.Contains(second.Live(), rig.id)
	})
	requireListedOnce(t, rig.far)
	requireProcessRunning(t, rig.pid)
}
