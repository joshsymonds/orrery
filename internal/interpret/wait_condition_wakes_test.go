package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The epics and the ref of the ref condition tests. refsHost is the host the epics live on, which the tests map to the
// local host, and refsNoCommit is a commit id no repository of the tests holds.
const (
	refsWaiter   = "orrery-5a6b7c8/wait-refs"
	refsOther    = "orrery-5a6b7c8/wait-other"
	refsHost     = "refs-host"
	refsRef      = "refs/heads/main"
	refsFor      = "main"
	refsNoCommit = "0123456789abcdef0123456789abcdef01234567"
)

// refsTally counts an event a test waits for: each pass the runner makes, and each reading a read wrote to the store.
// await returns once the count has reached n, so a test that awaits each event in turn sees the store as that event left
// it.
type refsTally struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

// newRefsTally returns a tally at zero.
func newRefsTally() *refsTally {
	tally := &refsTally{}
	tally.cond = sync.NewCond(&tally.mu)
	return tally
}

// add counts one event.
func (t *refsTally) add() {
	t.mu.Lock()
	t.n++
	t.mu.Unlock()
	t.cond.Broadcast()
}

// await waits until the tally has counted n events.
func (t *refsTally) await(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.n < n {
		t.cond.Wait()
	}
}

// refsStore is the store a ref test gives the runner: a WakeWait that has returned counts a reading, so a test waits for
// the reading a read wrote. The ref tests name no epic condition, so every WakeWait is a reading.
type refsStore struct {
	Store
	reads *refsTally
}

// WakeWait writes the reading through the store, then counts it.
func (s refsStore) WakeWait(
	ctx context.Context, epic string, seq int64, condition int, sight string, wake bool, at time.Time,
) error {
	err := s.Store.WakeWait(ctx, epic, seq, condition, sight, wake, at)
	s.reads.add()
	return err
}

// refsRig is a runner over a real store with a fake clock, a counting host and no planner work, whose passes and
// readings are tallied.
type refsRig struct {
	clock  *flowWakeClock
	runner *Runner
	passes *refsTally
	reads  *refsTally
	s      *store.Store
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// newRefsRig returns a rig over s, with refs as its WaitRefs and hosts as its hosts. Its clock is at runClock.
func newRefsRig(t *testing.T, s *store.Store, hosts hostexec.Hosts, refs WaitRefs) *refsRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rig := &refsRig{
		clock: &flowWakeClock{now: runClock()}, passes: newRefsTally(), reads: newRefsTally(), s: s,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	rig.runner = New(Config{
		Store: refsStore{Store: s, reads: rig.reads}, Planner: &fakePlanner{}, Builder: &fakeBuilder{},
		Hosts: hosts, WaitRefs: refs, Now: rig.clock.Now, Passed: rig.passes.add,
	})
	return rig
}

// start wires the store's epic changes to the runner's wakes, then starts Run.
func (r *refsRig) start() {
	r.s.ListenEpicsChanged(r.runner.Wake)
	go func() {
		r.runner.Run(r.ctx)
		close(r.done)
	}()
}

// stop cancels the flow and waits for Run to return.
func (r *refsRig) stop() {
	r.cancel()
	<-r.done
}

// wake wakes the runner for epic, as a store write that moves it does.
func (r *refsRig) wake(epic string) {
	r.runner.Wake([]string{epic})
}

// refsRoots lists the roots a ref test gives its host, as an agent lists them.
type refsRoots []string

// Roots returns the roots.
func (r refsRoots) Roots(context.Context) ([]string, error) {
	return r, nil
}

// refsGitHost is the local host a ref test gives the runner. It counts the git runs on it, by the directory each runs in,
// and the fetches among them.
type refsGitHost struct {
	hostexec.Host
	mu      sync.Mutex
	inDir   map[string]int
	fetches int
}

// Git counts the run, and the run when it fetches, then runs it on the local host.
func (h *refsGitHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.mu.Lock()
	h.inDir[call.Dir]++
	if len(call.Args) > 0 && call.Args[0] == "fetch" {
		h.fetches++
	}
	h.mu.Unlock()
	return h.Host.Git(ctx, call)
}

// runsIn returns how many git runs the host has run in dir.
func (h *refsGitHost) runsIn(dir string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.inDir[dir]
}

// fetchCount returns how many fetches the host has run.
func (h *refsGitHost) fetchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fetches
}

// refsCountedHost returns a counting local host for a test.
func refsCountedHost() *refsGitHost {
	return &refsGitHost{Host: hostexec.NewLocal(), inDir: map[string]int{}}
}

// refsHeld is the WaitRefs of the held-origin test: each read enters, then blocks until the test releases it, and then
// holds the condition.
type refsHeld struct {
	entered chan struct{}
	release chan struct{}
}

// Read marks the read as entered, waits for the release, and reports that the condition holds.
func (h refsHeld) Read(context.Context, store.ChangeRow, store.WaitCondition) (RefSight, error) {
	h.entered <- struct{}{}
	<-h.release
	return RefSight{Holds: true, Detail: "refs/heads/main at x contains y"}, nil
}

// refsOpenStore opens a migrated store file for one ref test, and returns the store with the file's path.
func refsOpenStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(context.Background(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s, path
}

// refsCreate stores epic on refsHost at runPhase, with the built-in workflow.
func refsCreate(t *testing.T, s *store.Store, epic string) {
	t.Helper()
	if err := s.CreateEpic(context.Background(), store.ChangeRow{
		ID: epic, Repository: runRepo, Base: runBase, Title: "Refs " + epic, Phase: runPhase, Host: refsHost,
		Created: runClock(), Changed: runClock(), Workflow: builtinPin(t),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", epic, err)
	}
}

// refsSeedWait writes the standing wait of refsWaiter, with until as its conditions, as a planner turn's wait action
// stores it (see waitCondSeed): seq 1, a check of 30 minutes and a max of 2 hours from runClock.
func refsSeedWait(t *testing.T, path string, until []store.WaitCondition) {
	t.Helper()
	encoded, err := json.Marshal(until)
	if err != nil {
		t.Fatalf("encode until: %v", err)
	}
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open the store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the store file: %v", err)
		}
	}()
	start := runClock().Unix()
	if _, err = pgtest.ExecContext(t.Context(), db,
		`INSERT INTO epic_waits
		(epic, seq, words, until, decision, start, check_every, max_wait, next_check, deadline, state)
		VALUES ($1, 1, $2, $3, 'action-1-0', $4, 1800, 7200, $5, $6, 'standing')`,
		refsWaiter, refsFor, string(encoded), start, start+1800, start+7200,
	); err != nil {
		t.Fatalf("insert the standing wait of %s: %v", refsWaiter, err)
	}
}

// refsGit runs git in dir, with a fixed author and no signing, and fails the test when git fails. It returns git's output
// without its surrounding space.
func refsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=orrery", "GIT_AUTHOR_EMAIL=orrery@example.test",
		"GIT_COMMITTER_NAME=orrery", "GIT_COMMITTER_EMAIL=orrery@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// refsInit makes a repository on branch main at dir, and returns dir.
func refsInit(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	refsGit(t, dir, "init", "-q", "-b", "main")
	return dir
}

// refsCommit writes content to path in the repository at dir, commits it with msg, and returns the commit's id.
func refsCommit(t *testing.T, dir, path, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	refsGit(t, dir, "add", "--", path)
	refsGit(t, dir, "commit", "-q", "-m", msg)
	return refsGit(t, dir, "rev-parse", "HEAD")
}

// refsRootDir makes the empty root of a test under base, and returns it.
func refsRootDir(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(base, "roots")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}
	return root
}

// refsClone clones origin into a checkout named checkout under root, and returns the checkout's path.
func refsClone(t *testing.T, origin, root string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}
	checkout := filepath.Join(root, "checkout")
	refsGit(t, root, "clone", "-q", origin, checkout)
	return checkout
}

// refsRefs returns the branches, remote-tracking refs and tags of the checkout, each with its commit, as for-each-ref
// lists them.
func refsRefs(t *testing.T, checkout string) string {
	t.Helper()
	return refsGit(t, checkout, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/remotes",
		"refs/tags")
}

// refsWaitTriggers returns the wait triggers of refsWaiter that its wakes wrote, the ones whose ids begin wait:, in the
// order the store lists them.
func refsWaitTriggers(t *testing.T, s *store.Store) []store.EpicTrigger {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), refsWaiter)
	if err != nil {
		t.Fatalf("EpicHistory of %s: %v", refsWaiter, err)
	}
	var out []store.EpicTrigger
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, "wait:") {
			out = append(out, trigger)
		}
	}
	return out
}

// refsWantWake checks that the waiter has exactly one wake, wait:1:1, pending with the cause want, and that its standing
// wait has counted that one wake.
func refsWantWake(t *testing.T, s *store.Store, want string) {
	t.Helper()
	got := refsWaitTriggers(t, s)
	if len(got) != 1 || got[0].ID != "wait:1:1" || got[0].State != "pending" || got[0].Cause != want {
		t.Fatalf("wait triggers of %s = %+v, want one pending wait:1:1 with cause %q", refsWaiter, got, want)
	}
	wait, found, err := s.StandingWait(context.Background(), refsWaiter)
	if err != nil || !found {
		t.Fatalf("StandingWait of %s = found %t, error %v, want it standing", refsWaiter, found, err)
	}
	if wait.Wakes != 1 {
		t.Errorf("wakes of the standing wait = %d, want 1", wait.Wakes)
	}
}

// refsWantCause is the cause of the wake a holding reading of the refs test's condition gives, at the deadline two hours
// after runClock, which the wake's read at runClock leaves 2 hours to.
func refsWantCause(checkout, reading string) string {
	return fmt.Sprintf(
		`Waiting for %q, and its condition {repository: %s, ref: %s} %s. 2h0m0s left to the deadline.`,
		refsFor, checkout, refsRef, reading)
}

// TestWaitConditionWakesOnRefs checks that a standing wait whose condition is a ref reads origin only at its moments: when
// the wait is stored, when a check of the wait has moved its check count, on the pass after a release step passes or an
// epic reaches a phase that holds a wait, and at orreryd's start. A read goes to origin through a checkout under the
// roots, on a goroutine of its own, and a reading that holds the condition, or that the condition could not be read at,
// wakes the planner once.
func TestWaitConditionWakesOnRefs(t *testing.T) {
	t.Parallel()

	// contains_holds: the origin's main contains the commit the condition names, so the read at start wakes the planner
	// with the ref and its commit.
	t.Run("contains_holds", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		c1 := refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: c1}})
		git := refsCountedHost()
		hosts := hostexec.Map{refsHost: git}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		rig.stop()
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s contains %s", c1, c1)))
		if fetches := git.fetchCount(); fetches != 1 {
			t.Errorf("fetches = %d, want the one read at start", fetches)
		}
	})

	// path_holds: the origin's main has an entry at the path, a directory, so the read at start wakes the planner.
	t.Run("path_holds", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		c1 := refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Path: "docs"}})
		hosts := hostexec.Map{refsHost: refsCountedHost()}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		rig.stop()
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s holds path docs", c1)))
	})

	// path_text_holds: a file with the text not in it holds nothing, so the read at start wakes nothing. Once the origin's
	// main holds the text, a check of the wait reads it again, and that reading wakes the planner.
	t.Run("path_text_holds", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{
			{Repository: checkout, Ref: refsRef, Path: "docs/a.md", Text: "shipped"},
		})
		hosts := hostexec.Map{refsHost: refsCountedHost()}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		if got := refsWaitTriggers(t, s); len(got) != 0 {
			t.Fatalf("wait triggers of %s before the text is on origin = %+v, want none", refsWaiter, got)
		}
		c2 := refsCommit(t, origin, "docs/a.md", "shipped\n", "two")
		if _, _, err := s.CheckWait(ctx, refsWaiter, 1, runClock()); err != nil {
			t.Fatalf("CheckWait: %v", err)
		}
		rig.passes.await(3)
		rig.reads.await(2)
		rig.passes.await(4)
		rig.stop()
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s holds path docs/a.md with text \"shipped\"", c2)))
	})

	// no_ref_moves: the read fetches origin's main into a wait ref of the checkout, and leaves every branch, remote-tracking
	// ref and tag of the checkout where it was, including the tag origin gained.
	t.Run("no_ref_moves", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		refsGit(t, origin, "tag", "v1")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		before := refsRefs(t, checkout)
		c2 := refsCommit(t, origin, "docs/a.md", "shipped\n", "two")
		refsGit(t, origin, "tag", "v2")
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: c2}})
		hosts := hostexec.Map{refsHost: refsCountedHost()}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		rig.stop()
		if after := refsRefs(t, checkout); after != before {
			t.Errorf("branches, remote-tracking refs and tags after the read = %q, want %q", after, before)
		}
		if got := refsGit(t, checkout, "rev-parse", "refs/orrery/wait/refs/heads/main"); got != c2 {
			t.Errorf("wait ref of main = %s, want origin's main %s", got, c2)
		}
	})

	// reads_counted_over_ten_wakes: a condition no origin holds is read at start and not again across ten wakes that name
	// the wait, and a release step passing on another epic is the one moment that reads it again.
	t.Run("reads_counted_over_ten_wakes", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsCreate(t, s, refsOther)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: refsNoCommit}})
		git := refsCountedHost()
		hosts := hostexec.Map{refsHost: git}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		for i := 1; i <= 10; i++ {
			rig.wake(refsWaiter)
			rig.passes.await(2 + i)
		}
		if fetches := git.fetchCount(); fetches != 1 {
			t.Fatalf("fetches over ten wakes with no moment = %d, want the one read at start", fetches)
		}
		run := store.ReleaseRun{
			Part: "release", Position: 1, Attempt: 1, Step: "publish", Start: "a", Head: runBase, End: runBase,
			Passed: true, At: runClock(),
		}
		if err := s.RecordRelease(ctx, refsOther, run); err != nil {
			t.Fatalf("RecordRelease of %s: %v", refsOther, err)
		}
		rig.passes.await(13)
		rig.reads.await(2)
		rig.stop()
		if fetches := git.fetchCount(); fetches != 2 {
			t.Errorf("fetches after another epic's release step passed = %d, want one more", fetches)
		}
	})

	// held_origin_does_not_hold_pass: a read that does not answer does not hold a pass. Passes end, and a later wake passes,
	// while the read is still held; once origin answers, the reading wakes the planner.
	t.Run("held_origin_does_not_hold_pass", func(t *testing.T) {
		t.Parallel()
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{
			{Repository: "/held/checkout", Ref: refsRef, Contains: refsNoCommit},
		})
		held := refsHeld{entered: make(chan struct{}, 1), release: make(chan struct{})}
		rig := newRefsRig(t, s, hostexec.Map{refsHost: hostexec.NewLocal()}, held)
		rig.start()
		rig.passes.await(1)
		<-held.entered
		rig.wake(refsWaiter)
		rig.passes.await(2)
		close(held.release)
		rig.reads.await(1)
		rig.passes.await(3)
		rig.stop()
		refsWantWake(t, s, fmt.Sprintf(
			`Waiting for %q, and its condition {repository: /held/checkout, ref: %s} holds: refs/heads/main at x contains y. 2h0m0s left to the deadline.`,
			refsFor,
			refsRef,
		))
	})

	// outside_roots_wakes_once: a checkout outside the roots is refused before git runs, so the read wakes the planner once
	// with the failure, and no git runs for the wait afterwards, though its check moves.
	t.Run("outside_roots_wakes_once", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		c1 := refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, filepath.Join(base, "outside"))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: c1}})
		git := refsCountedHost()
		hosts := hostexec.Map{refsHost: git}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{refsRootDir(t, base)},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		if _, _, err := s.CheckWait(ctx, refsWaiter, 1, runClock()); err != nil {
			t.Fatalf("CheckWait: %v", err)
		}
		rig.passes.await(3)
		rig.stop()
		if runs := git.runsIn(checkout); runs != 0 {
			t.Errorf("git runs in a checkout outside the roots = %d, want none", runs)
		}
		got := refsWaitTriggers(t, s)
		if len(got) != 1 || got[0].ID != "wait:1:1" || !strings.Contains(got[0].Cause, "cannot be read:") ||
			!strings.Contains(got[0].Cause, "not a folder under a root") {
			t.Errorf(
				"wait triggers of %s = %+v, want the one wait:1:1 that says the condition cannot be read",
				refsWaiter,
				got,
			)
		}
	})

	// read_at_check: a condition the origin does not yet hold is read at start and not again, so the check of the wait
	// is the moment that reads it, and the merge that the check finds wakes the planner with the commit that holds it.
	t.Run("read_at_check", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		refsGit(t, origin, "switch", "-q", "-c", "side")
		c2 := refsCommit(t, origin, "docs/side.md", "side\n", "side")
		refsGit(t, origin, "switch", "-q", "main")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: c2}})
		git := refsCountedHost()
		hosts := hostexec.Map{refsHost: git}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		if got := refsWaitTriggers(t, s); len(got) != 0 {
			t.Fatalf("wait triggers of %s before main holds the commit = %+v, want none", refsWaiter, got)
		}
		refsGit(t, origin, "merge", "--ff-only", "-q", "side")
		if _, _, err := s.CheckWait(ctx, refsWaiter, 1, runClock()); err != nil {
			t.Fatalf("CheckWait: %v", err)
		}
		rig.passes.await(3)
		rig.reads.await(2)
		rig.passes.await(4)
		rig.stop()
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s contains %s", c2, c2)))
		if fetches := git.fetchCount(); fetches != 2 {
			t.Errorf("fetches = %d, want the read at start and the read at the check", fetches)
		}
	})

	// read_at_start: a wait stored before orreryd starts is read at its start, with no other event, and the reading that
	// holds the condition wakes the planner.
	t.Run("read_at_start", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		c1 := refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Path: "docs/a.md"}})
		git := refsCountedHost()
		hosts := hostexec.Map{refsHost: git}
		rig := newRefsRig(t, s, hosts, NewRefReader(hosts, map[string]hostrepo.RootLister{
			refsHost: refsRoots{filepath.Join(base, "roots")},
		}))
		rig.start()
		rig.passes.await(1)
		rig.reads.await(1)
		rig.passes.await(2)
		rig.stop()
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s holds path docs/a.md", c1)))
		if fetches := git.fetchCount(); fetches != 1 {
			t.Errorf("fetches = %d, want the one read at start", fetches)
		}
	})
}
