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

// readyFar is the remote host the readiness tests run a session on. Its session runs for real under its holder, which a
// holderhost.Local runs. It embeds only the holderhost.Host interface, so it has no OpenGone and the Manager follows it as
// a remote host, not as a host that keeps its spools here (see spoolHost). Its reach and its readiness are the test's to set
// separately: SetReach follows the host's heartbeats, and SetReady the host's open Take. Its Sessions waits until the host
// is ready, as host work waits for its host.
type readyFar struct {
	holderhost.Host
	mu           sync.Mutex
	reachable    bool
	reachChanged chan struct{}
	ready        bool
	readyChanged chan struct{}
}

// newReadyFar returns a host that holds its holders under stateDir, reachable and ready.
func newReadyFar(sh, claude string, environ []string, stateDir string) *readyFar {
	return &readyFar{
		Host: holderhost.NewLocal(holderhost.LocalConfig{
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

// Ready reports the readiness the test set, and the channel that closes at the next SetReady.
func (h *readyFar) Ready() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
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

// Sessions answers the listing once the host is ready to take work. While the host is not ready the listing waits, and it
// returns with ctx's error when ctx ends first.
func (h *readyFar) Sessions(ctx context.Context) ([]string, error) {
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
	return h.Host.Sessions(ctx)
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
	m := newHostedManager(t, Config{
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

// requireSessionSpeaks checks that the session of the rig, adopted by second, takes a prompt and replies, so its output
// goes on once the host it runs on is up.
func (r readyRig) requireSessionSpeaks(t *testing.T, second *Manager) {
	t.Helper()
	if err := second.Say(t.Context(), SayRequest{ID: r.id, Text: "again"}); err != nil {
		t.Fatalf("Say to the adopted session on %s: %v", hostBackFar, err)
	}
	waitHistory(t, engineOf(second), r.path, r.id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	requireProcessRunning(t, r.pid)
}

// TestNodeUnreachableReachBeforeTakeReAdopts reconciles a controller while the remote host of a session is unreachable and
// not ready to take work, as a host that reads reachable before its Take opens. Reconcile does not wait on the host: the
// session is adopted at once, by its follow, and its output goes on once the host is reachable and takes work.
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
	waittest.Until(t, nil, "the controller adopts the session on "+hostBackFar, func() bool {
		return slices.Contains(second.Live(), rig.id)
	})
	requireProcessRunning(t, rig.pid)

	// The host reads reachable, and its Take opens with no further change of reach.
	rig.far.SetReach(true)
	rig.far.SetReady(true)
	rig.requireSessionSpeaks(t, second)
}

// TestReconcileStartReachableBeforeTakeReAdopts starts a controller while the remote host of a session reads reachable but
// is not yet ready to take work. Reconcile does not wait on the host: the session is adopted at once, and its output goes
// on once the host takes work.
func TestReconcileStartReachableBeforeTakeReAdopts(t *testing.T) {
	t.Parallel()
	rig := newReadyRig(t)
	rig.far.SetReady(false)
	second := rig.manager(t)
	t.Cleanup(func() { closeAndClear(t, second, rig.root, rig.id) })
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while %s is reachable and not ready: %v", hostBackFar, err)
	}
	waittest.Until(t, nil, "the controller adopts the session on "+hostBackFar, func() bool {
		return slices.Contains(second.Live(), rig.id)
	})
	requireProcessRunning(t, rig.pid)

	rig.far.SetReady(true)
	rig.requireSessionSpeaks(t, second)
}
