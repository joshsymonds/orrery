package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// errLateAddStopped is what a paused add returns when the test has stopped waiting for it, so that it cannot outlive the
// test.
var errLateAddStopped = errors.New("the test stopped waiting for the paused add")

// lateAddMaxStarts is how many starts under one id a caller makes at most before one of them must return a running step.
const lateAddMaxStarts = 2

// lateAddOld is the host of the controller that sends a start's git worktree add and then restarts. The first git
// worktree add it is asked to make is held: it reaches sent when it arrives, and runs in git only once the test closes
// release. Its answer is then lost, as a restart loses it: the call returns errNodeRestarted, and from then on the host is
// away, so the controller's calls return errNodeAway.
type lateAddOld struct {
	hostexec.Host

	sent    chan struct{}
	release chan struct{}
	landed  chan struct{}
	once    sync.Once

	mu    sync.Mutex
	taken bool
	away  bool
}

// Git holds the first git worktree add until the test releases it, then runs it and loses its answer. Every other call
// runs on the local host, except that each call after the held add returns errNodeAway.
func (h *lateAddOld) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.mu.Lock()
	away := h.away
	held := !h.taken && lateAddIsWorktreeAdd(call)
	if held {
		h.taken = true
	}
	h.mu.Unlock()
	switch {
	case away:
		return nil, errNodeAway
	case held:
		close(h.sent)
		<-h.release
		_, err := h.Host.Git(ctx, call)
		h.mu.Lock()
		h.away = true
		h.mu.Unlock()
		close(h.landed)
		return nil, errors.Join(errNodeRestarted, err)
	}
	return h.Host.Git(ctx, call)
}

// Lstat describes path on the local host, or returns errNodeAway once the held add has run.
func (h *lateAddOld) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	h.mu.Lock()
	away := h.away
	h.mu.Unlock()
	if away {
		return nil, errNodeAway
	}
	return h.Host.Lstat(ctx, path)
}

// let releases the held add to run. It is safe to call more than once.
func (h *lateAddOld) let() {
	h.once.Do(func() { close(h.release) })
}

// pausedAdds is the host of the controller that starts under the id after the restart. Each git worktree add it is asked
// to make pauses on arrival: it sends on arrived, then runs only once the test sends on proceed. Closing stop ends a
// pause the test stopped waiting in.
type pausedAdds struct {
	hostexec.Host

	arrived chan struct{}
	proceed chan struct{}
	stop    chan struct{}
}

// Git pauses a git worktree add until the test lets it run. Every other call runs on the local host at once.
func (h *pausedAdds) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if lateAddIsWorktreeAdd(call) {
		select {
		case h.arrived <- struct{}{}:
		case <-h.stop:
			return nil, errLateAddStopped
		}
		select {
		case <-h.proceed:
		case <-h.stop:
			return nil, errLateAddStopped
		}
	}
	return h.Host.Git(ctx, call)
}

// lateAddHosts resolves every name to host.
type lateAddHosts struct {
	host hostexec.Host
}

// Host returns the host every name resolves to.
func (h lateAddHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// lateAddIsWorktreeAdd reports whether call is a git worktree add.
func lateAddIsWorktreeAdd(call hostexec.GitCall) bool {
	return slices.Equal(call.Args[:min(2, len(call.Args))], []string{"worktree", "add"})
}

// lateAddRig is one step start under an id, with an old controller's add for that id held. The new controller is the
// fixture's Steps. The old one is a second Steps over the same store, sessions and worktrees, which is what a restart
// leaves behind.
type lateAddRig struct {
	f        *stepStartFixture
	old      *lateAddOld
	next     *pausedAdds
	id       string
	repo     string
	revision string
	wt       string
	start    StepStart
	oldDone  chan struct{}
	oldErr   error
}

// newLateAddRig starts the old controller's start under the id and returns once that start's git worktree add is held. The
// start is read-only, of a repository at its base commit. The test's cleanup lets any held add go and waits for the old
// controller's start to return, so no git work outlives the test.
func newLateAddRig(t *testing.T) *lateAddRig {
	t.Helper()
	local := hostexec.NewLocal()
	old := &lateAddOld{
		Host: local, sent: make(chan struct{}), release: make(chan struct{}), landed: make(chan struct{}),
	}
	next := &pausedAdds{
		Host: local, arrived: make(chan struct{}), proceed: make(chan struct{}), stop: make(chan struct{}),
	}
	f := newStepStartFixtureOn(t, lateAddHosts{host: next})
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	const id = "fedcba9876543210fedcba9876543210"
	start := stepStartReadOnly(repo, revision)
	start.ID = id
	r := &lateAddRig{
		f: f, old: old, next: next, id: id, repo: repo, revision: revision,
		wt: filepath.Join(f.worktrees, id), start: start, oldDone: make(chan struct{}),
	}
	t.Cleanup(func() {
		close(next.stop)
		old.let()
		<-r.oldDone
	})

	// The old controller shares the new one's store, sessions and worktrees, so its start is configured alike.
	oldSteps := NewSteps(StepsConfig{
		Sessions:     f.steps.sessions,
		Store:        f.steps.store,
		Writer:       f.steps.writer,
		Worktrees:    f.steps.worktrees,
		Environ:      f.steps.environ,
		Logger:       f.steps.logger,
		GateStateDir: f.steps.gateStateDir,
		Hosts:        lateAddHosts{host: old},
	})
	go func() {
		_, r.oldErr = oldSteps.Start(t.Context(), start)
		close(r.oldDone)
	}()
	<-old.sent
	return r
}

// startUntilRunning makes starts under the id, as a caller does when a start fails, until one returns a running step. It
// logs how many starts that took. before, when it is set, runs with the number of the start and of its add within it,
// before that add runs. It fails the test when lateAddMaxStarts starts have not returned a running step.
func (r *lateAddRig) startUntilRunning(t *testing.T, before func(start, add int)) {
	t.Helper()
	for start := 1; start <= lateAddMaxStarts; start++ {
		id, err := r.runStart(t, start, before)
		if err == nil {
			if id != r.id {
				t.Fatalf("start %d returned id %q, want %q", start, id, r.id)
			}
			t.Logf("start %d under %s returned a running step", start, r.id)
			return
		}
		t.Logf("start %d under %s failed: %v", start, r.id, err)
	}
	t.Fatalf("no start under %s returned a running step in %d starts", r.id, lateAddMaxStarts)
}

// runStart makes start n under the id on the new controller, in a goroutine, and answers each git worktree add the start
// makes: before runs with the add's number, then the add proceeds. It returns the start's id and error once it returns.
func (r *lateAddRig) runStart(t *testing.T, n int, before func(start, add int)) (string, error) {
	t.Helper()
	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, err := r.f.steps.Start(t.Context(), r.start)
		done <- result{id: id, err: err}
	}()
	for add := 1; ; add++ {
		select {
		case <-r.next.arrived:
			if before != nil {
				before(n, add)
			}
			r.next.proceed <- struct{}{}
		case res := <-done:
			return res.id, res.err
		}
	}
}

// landLate lets the old controller's held add run in git, and returns once it has.
func (r *lateAddRig) landLate() {
	r.old.let()
	<-r.old.landed
}

// finish lets the late add land if the test has not yet, then checks that the old controller's start was cut by its
// restart, and that the running step's worktree is intact at the requested commit.
func (r *lateAddRig) finish(t *testing.T) {
	t.Helper()
	r.landLate()
	<-r.oldDone
	if !errors.Is(r.oldErr, errNodeRestarted) {
		t.Errorf("the restarted controller's start = %v, want it to wrap %v", r.oldErr, errNodeRestarted)
	}
	row, err := r.f.steps.Status(t.Context(), r.id)
	if err != nil {
		t.Fatalf("Status of the running step: %v", err)
	}
	if row.End != "" || row.Worktree != r.wt {
		t.Errorf("row worktree %q end %q, want %q and a step that runs", row.Worktree, row.End, r.wt)
	}
	if head := stepGitTestRun(t, r.wt, "rev-parse", "HEAD"); head != r.revision {
		t.Errorf("worktree HEAD = %s, want the revision %s", head, r.revision)
	}
	if status := stepGitTestRun(t, r.wt, "status", "--porcelain"); status != "" {
		t.Errorf("worktree has changes %q, want none", status)
	}
	if got, readErr := os.ReadFile(filepath.Join(r.wt, "README")); readErr != nil || string(got) != "base\n" {
		t.Errorf("README in the worktree = %q, %v, want the base commit's", got, readErr)
	}
}

// A late add that lands before the new start's add is there when the new start's first add runs. That add fails on it,
// the new start clears it, and the second add succeeds, so the id runs in one start.
func TestStepLateAddNoLoopBeforeTheNewAdd(t *testing.T) {
	t.Parallel()
	r := newLateAddRig(t)
	landed := false
	r.startUntilRunning(t, func(start, add int) {
		if start == 1 && add == 1 {
			landed = true
			r.landLate()
		}
	})
	if !landed {
		t.Fatal("the new start made no first add, so the late add did not land before it")
	}
	r.finish(t)
}

// A late add that lands between the new start's clear and its second add is what the second add meets. The first add
// must meet a worktree an earlier start left at the path, as a cut start's does (see TestStepWorktreeFreshAfterACutStart),
// since with nothing there the first add would succeed and the clear would never run. The second add fails on the late
// add, so the first start fails, and the next start clears the late add's worktree and runs.
func TestStepLateAddNoLoopBetweenClearAndSecondAdd(t *testing.T) {
	t.Parallel()
	r := newLateAddRig(t)
	stepGitTestRun(t, r.repo, "worktree", "add", "--detach", r.wt, r.revision)
	landed := false
	r.startUntilRunning(t, func(start, add int) {
		if start == 1 && add == 2 {
			landed = true
			r.landLate()
		}
	})
	if !landed {
		t.Fatal("the new start made no second add, so the late add did not land between the clear and it")
	}
	r.finish(t)
}

// A late add that lands after the new start's add succeeded finds the path taken. The new start's worktree is the one
// that was added, so the late add fails, and the running step's worktree must be left as it is.
func TestStepLateAddNoLoopAfterTheNewAddSucceeded(t *testing.T) {
	t.Parallel()
	r := newLateAddRig(t)
	r.startUntilRunning(t, nil)
	r.finish(t)
}
