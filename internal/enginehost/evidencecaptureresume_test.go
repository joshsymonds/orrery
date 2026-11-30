package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// resumeTestAt returns the time n seconds after the start of the resume test's clock, which is when the nth capture of the test
// is created. Each capture is created a second after the one before it.
func resumeTestAt(n int) time.Time {
	return time.Unix(1700000000, 0).Add(time.Duration(n) * time.Second)
}

// resumeTestCaptures returns a Captures over rig and st, whose clock is clock, and which Close ends at cleanup. It settles no
// briefs, since no capture of the resume test answers one, and its timers fire at once.
func resumeTestCaptures(t *testing.T, rig captureTestRig, st captureTestStore, clock *turnsClock) *Captures {
	t.Helper()
	c := NewCaptures(CapturesConfig{
		Store: st, Steps: rig.steps, Deliver: rig.deliveries.deliver, Pools: rig.pools, Environ: rig.environ,
		StateDir: rig.stateDir, GateStateDir: rig.gateRoot, GateScope: rig.scope, Now: clock.now, NewTimer: turnsTimer,
	})
	t.Cleanup(c.Close)
	return c
}

// resumeTestRow stores a running capture of the test's epic at commit of repo, created at created, with argv and the files it
// keeps.
func resumeTestRow(
	t *testing.T,
	st captureTestStore,
	id, repo, commit string,
	created time.Time,
	argv, files []string,
) {
	t.Helper()
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: id, Epic: captureTestEpic, Repository: repo, Step: captureTestStep, Role: captureRoleStep,
		Runner: localRunnerName, Commit: commit, Argv: argv, Files: files, Limit: 60, Created: created,
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", id, err)
	}
}

// resumeTestUngranted is the argv of a capture of the resume test that runs from the start. It logs its start with whether
// held.txt is in its worktree, and whether the ignored build/kept.o is, then waits for its release fifo, then logs its end.
func resumeTestUngranted(log, release, n string) []string {
	return []string{"/bin/sh", "-c", fmt.Sprintf(
		"echo start-%s $(if [ -e held.txt ]; then echo held; else echo clean; fi)"+
			" $(if [ -e build/kept.o ]; then echo kept; else echo none; fi) >> %s\nread _ < %s\necho end-%s >> %s",
		n, log, release, n, log,
	)}
}

// resumeTestHolding is the argv of the granted capture of the first case. It leaves held.txt in its worktree, and the ignored
// build/kept.o, logs its start, waits for its release fifo, then logs its end.
func resumeTestHolding(log, release, n string) []string {
	return []string{"/bin/sh", "-c", fmt.Sprintf(
		"echo held > held.txt\nmkdir -p build\necho kept > build/kept.o\n"+
			"echo start-%s >> %s\nread _ < %s\necho end-%s >> %s",
		n, log, release, n, log,
	)}
}

// resumeTestKeeping is the argv of a legacy capture of the second case. It writes out.txt in its worktree, which it keeps, logs
// its start, waits for its release fifo, then logs its end.
func resumeTestKeeping(log, release, n string) []string {
	return []string{"/bin/sh", "-c", fmt.Sprintf(
		"echo kept-%s > out.txt\necho start-%s >> %s\nread _ < %s\necho end-%s >> %s",
		n, n, log, release, n, log,
	)}
}

// resumeStarted counts the captures of the resume test that have logged a start, among those whose names begin with prefix.
func resumeStarted(t *testing.T, log, prefix string) int {
	t.Helper()
	n := 0
	for _, line := range turnsLog(t, log) {
		if strings.HasPrefix(line, "start-"+prefix) {
			n++
		}
	}
	return n
}

// resumeStartLine returns the line capture n logged at its start, or "" while it has not started.
func resumeStartLine(t *testing.T, log, n string) string {
	t.Helper()
	for _, line := range turnsLog(t, log) {
		if strings.HasPrefix(line, "start-"+n+" ") {
			return line
		}
	}
	return ""
}

// resumeRequireStart fails the test unless capture n logged its start as want, once it has started. A start that differs fails at
// once, rather than waiting on a line that will not come.
func resumeRequireStart(t *testing.T, c *Captures, log, n, want string) {
	t.Helper()
	waittest.UntilIdle(t, c.workFinished, n+" starts", func() bool { return resumeStartLine(t, log, n) != "" })
	if got := resumeStartLine(t, log, n); got != "start-"+n+" "+want {
		t.Fatalf("start of %s = %q, want %q", n, got, "start-"+n+" "+want)
	}
}

// resumeTestDetach starts a capture's gate through launch, as a restart's capture left it: launch runs the gate and calls started
// once its grant holds. The test waits until the gate has logged its start in log and its grant is stored, then detaches the
// gate, which keeps running under its holder for Resume to readopt. launch must return an error matching errGateDetach.
func resumeTestDetach(
	t *testing.T,
	st captureTestStore,
	clock *turnsClock,
	id, log string,
	launch func(ctx context.Context, started func(context.Context, string, string) error) (store.EvidenceCapture, error),
) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	started := func(startCtx context.Context, grant, holder string) error {
		return st.SetCaptureGrant(startCtx, id, grant, holder, clock.now())
	}
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		_, err = launch(ctx, started)
	}()
	waittest.Until(t, done, "the gate of "+id+" starts and its grant is stored", func() bool {
		return turnsLogHas(t, log, "start-"+id) && captureTestStored(t, st, id).Grant != ""
	})
	cancel(errGateDetach)
	<-done
	if !errors.Is(err, errGateDetach) {
		t.Fatalf("detaching the gate of %s: %v, want errGateDetach", id, err)
	}
}

// TestCaptureResumeTakesTurns checks that Resume takes each worktree's running captures through its turn queue. A capture with a
// grant readopts its gate and holds its worktree's turn ahead of the captures with none. Those take their turns one at a time in
// stored order, and a capture at another commit takes its turn beside them. A captured worktree is never reset or removed while a
// gate runs in it. A capture an earlier build left in a worktree of its own is readopted there, and its worktree is removed at its
// end, while a capture with no grant waits behind it. The gates are the test's own scripts, held on fifos, and the scope and the
// grants are fakes, so the test waits on no clock.
func TestCaptureResumeTakesTurns(t *testing.T) {
	t.Parallel()
	t.Run("a readopted gate holds its turn first, then the rest take theirs in stored order", func(t *testing.T) {
		t.Parallel()
		repo := stepGitTestRepo(t)
		first := stepGitTestCommit(t, repo, map[string]string{"marker": "first\n", ".gitignore": "build/\n"})
		second := stepGitTestCommit(t, repo, map[string]string{"marker": "second\n"})
		st := captureTestStore{Store: epicTestStore(t)}
		captureTestSeed(t, st, repo, first)
		rig := captureTestNewRig(t, st, fakeSystemdRunPath(t))
		clock := &turnsClock{at: resumeTestAt(0)}
		seed := resumeTestCaptures(t, rig, st, clock)
		row, host, err := seed.epicOn(t.Context(), captureTestEpic)
		if err != nil {
			t.Fatalf("epic %s: %v", captureTestEpic, err)
		}
		key := captureTurnKey{host: row.Host, repository: repo, commit: first}
		worktrees := filepath.Join(rig.stateDir, "evidence-worktrees")
		firstWorktree := captureWorktreePath(worktrees, repo, first)
		secondWorktree := captureWorktreePath(worktrees, repo, second)

		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		release := func(n string) string { return filepath.Join(dir, "release-"+n) }
		names := []string{"G", "SC1", "SC2"}
		for i := 1; i <= 12; i++ {
			names = append(names, fmt.Sprintf("U%d", i))
		}
		for _, n := range names {
			turnsFIFO(t, release(n))
			evidenceCloseEndHolder(t, rig.gateRoot, n)
		}

		// The two captures at the second commit are created first, and the twelve at the first commit after them, with the
		// granted one last. The twelve without a grant are stored in reverse, so the queue must order them by creation.
		resumeTestRow(t, st, "SC1", repo, second, resumeTestAt(1), resumeTestUngranted(log, release("SC1"), "SC1"), nil)
		resumeTestRow(t, st, "SC2", repo, second, resumeTestAt(2), resumeTestUngranted(log, release("SC2"), "SC2"), nil)
		for i := 12; i >= 1; i-- {
			name := fmt.Sprintf("U%d", i)
			resumeTestRow(
				t,
				st,
				name,
				repo,
				first,
				resumeTestAt(2+i),
				resumeTestUngranted(log, release(name), name),
				nil,
			)
		}
		grantedArgv := resumeTestHolding(log, release("G"), "G")
		resumeTestRow(t, st, "G", repo, first, resumeTestAt(15), grantedArgv, nil)
		resumeTestDetach(t, st, clock, "G", log, func(
			ctx context.Context,
			started func(context.Context, string, string) error,
		) (store.EvidenceCapture, error) {
			item := evidence.Item{Capture: grantedArgv, Limit: 60}
			return seed.captures.onHost(row.Host, host).run(ctx, repo, first, "G", item, started)
		})
		evidenceCloseEndHolder(t, rig.gateRoot, "G")
		grantG := captureTestStored(t, st, "G").Grant

		// A restart takes the captures up. Once the first capture at the second commit runs, the only requests to the pool are
		// the readopted gate's reclaim and that one: no capture at the first commit asks for a member while the readopted gate runs.
		before := len(rig.pools.requested())
		c := resumeTestCaptures(t, rig, st, clock)
		if err = c.Resume(t.Context()); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		waittest.UntilIdle(
			t,
			c.workFinished,
			"the readopted gate and the first capture at the second commit run",
			func() bool {
				return resumeStartLine(t, log, "SC1") != "" && len(rig.pools.requested())-before == 2
			},
		)
		resumeRequireStart(t, c, log, "SC1", "clean none")
		resumed := rig.pools.requested()[before:]
		if !slices.ContainsFunc(resumed, func(req grants.Request) bool { return req.GrantID == grantG }) {
			t.Fatalf("pool requests after Resume = %+v, want the readopted gate's reclaim of %s", resumed, grantG)
		}
		if n := resumeStarted(t, log, "U"); n != 0 {
			t.Fatalf("%d captures at the first commit started while the readopted gate runs, want none", n)
		}
		if n := turnsWaiting(c, key); n != 12 {
			t.Fatalf(
				"captures queued at the first commit while the readopted gate runs = %d, want the twelve without a grant",
				n,
			)
		}
		if _, err = os.Stat(filepath.Join(firstWorktree, "held.txt")); err != nil {
			t.Fatalf("worktree of the first commit while the readopted gate runs: %v, want its file kept", err)
		}
		if _, err = os.Stat(secondWorktree); err != nil {
			t.Fatalf("worktree of the second commit while its capture runs: %v", err)
		}

		// The first capture at the second commit ends, and the second takes that commit's turn, while the readopted gate still
		// runs.
		turnsRelease(t, release("SC1"))
		resumeRequireStart(t, c, log, "SC2", "clean none")
		turnsRelease(t, release("SC2"))
		waittest.UntilIdle(t, c.workFinished, "SC2 ends", func() bool { return turnsLogHas(t, log, "end-SC2") })

		// The readopted gate ends, and the twelve take the turn at the first commit one at a time, in stored order. Each finds
		// the worktree it was readopted in as it was left: the ignored file stays, and the tracked and untracked changes are reset.
		turnsRelease(t, release("G"))
		waittest.UntilIdle(
			t,
			c.workFinished,
			"the readopted gate ends",
			func() bool { return turnsLogHas(t, log, "end-G") },
		)
		for i := 1; i <= 12; i++ {
			name := fmt.Sprintf("U%d", i)
			resumeRequireStart(t, c, log, name, "clean kept")
			if n := resumeStarted(t, log, "U"); n != i {
				t.Fatalf("%d captures at the first commit started with %s running, want %d", n, name, i)
			}
			if n := turnsWaiting(c, key); n != 12-i {
				t.Fatalf("captures queued behind %s = %d, want %d", name, n, 12-i)
			}
			if _, err = os.Stat(firstWorktree); err != nil {
				t.Fatalf("worktree of the first commit while %s runs: %v, want it kept", name, err)
			}
			turnsRelease(t, release(name))
			waittest.UntilIdle(t, c.workFinished, name+" ends", func() bool { return turnsLogHas(t, log, "end-"+name) })
		}

		// Every capture is delivered, and the worktree of each commit is removed once nothing needs it.
		captureTestDelivered(t, c, rig.deliveries, 15)
		want := []string{"start-G", "start-SC1 clean none", "end-SC1", "start-SC2 clean none", "end-SC2", "end-G"}
		for i := 1; i <= 12; i++ {
			want = append(want, fmt.Sprintf("start-U%d clean kept", i), fmt.Sprintf("end-U%d", i))
		}
		if got := turnsLog(t, log); !slices.Equal(got, want) {
			t.Fatalf("log = %q, want %q", got, want)
		}
		for _, id := range []string{"G", "SC1", "SC2", "U1", "U12"} {
			if state := captureTestStored(t, st, id).State; state != "ended" {
				t.Fatalf("capture %s state = %q, want ended", id, state)
			}
		}
		for _, path := range []string{firstWorktree, secondWorktree} {
			if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("worktree %s after every capture ended: %v, want it removed", path, err)
			}
		}
	})

	t.Run("captures an earlier build left in worktrees of their own are readopted there", func(t *testing.T) {
		t.Parallel()
		repo := stepGitTestRepo(t)
		commit := stepGitTestCommit(t, repo, map[string]string{"marker": "head\n"})
		st := captureTestStore{Store: epicTestStore(t)}
		captureTestSeed(t, st, repo, commit)
		rig := captureTestNewRig(t, st, fakeSystemdRunPath(t))
		clock := &turnsClock{at: resumeTestAt(0)}
		seed := resumeTestCaptures(t, rig, st, clock)
		row, host, err := seed.epicOn(t.Context(), captureTestEpic)
		if err != nil {
			t.Fatalf("epic %s: %v", captureTestEpic, err)
		}
		key := captureTurnKey{host: row.Host, repository: repo, commit: commit}
		worktrees := filepath.Join(rig.stateDir, "evidence-worktrees")
		shared := captureWorktreePath(worktrees, repo, commit)

		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		release := func(n string) string { return filepath.Join(dir, "release-"+n) }
		legacy := func(id string) string { return filepath.Join(worktrees, id) }
		ids := []string{"L1", "L2"}
		for _, n := range append([]string{"U0"}, ids...) {
			turnsFIFO(t, release(n))
			evidenceCloseEndHolder(t, rig.gateRoot, n)
		}

		// The ungranted capture is created first, so only the grant puts the two legacy captures ahead of it. Each legacy
		// capture's gate runs in the worktree of its own under its id, as an earlier build started it, with its grant stored, and is
		// detached.
		resumeTestRow(t, st, "U0", repo, commit, resumeTestAt(1), resumeTestUngranted(log, release("U0"), "U0"), nil)
		for i, id := range ids {
			argv := resumeTestKeeping(log, release(id), id)
			resumeTestRow(t, st, id, repo, commit, resumeTestAt(i+2), argv, []string{"out.txt"})
			resumeTestDetach(t, st, clock, id, log, func(
				ctx context.Context,
				started func(context.Context, string, string) error,
			) (store.EvidenceCapture, error) {
				if addErr := addStepWorktree(ctx, host, repo, legacy(id), commit); addErr != nil {
					return store.EvidenceCapture{}, addErr
				}
				on := seed.captures.onHost(row.Host, host)
				item := evidence.Item{Capture: argv, Limit: 60, Artifacts: []string{"out.txt"}}
				req, reqErr := on.captureGrantRequest(ctx, legacy(id), id, item)
				if reqErr != nil {
					return store.EvidenceCapture{}, reqErr
				}
				_, runErr := runGrantedGate(
					ctx,
					seed.captures.pools,
					req,
					on.captureGate(legacy(id), id, item, started),
				)
				return store.EvidenceCapture{}, runErr
			})
			evidenceCloseEndHolder(t, rig.gateRoot, id)
		}
		grantL1 := captureTestStored(t, st, "L1").Grant
		grantL2 := captureTestStored(t, st, "L2").Grant

		// A restart readopts the first. It holds the commit's turn, and the second and the ungranted capture wait behind it.
		before := len(rig.pools.requested())
		c := resumeTestCaptures(t, rig, st, clock)
		if err = c.Resume(t.Context()); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		waittest.UntilIdle(t, c.workFinished, "the first legacy gate is readopted", func() bool {
			return len(rig.pools.requested())-before == 1
		})
		if got := rig.pools.requested()[before].GrantID; got != grantL1 {
			t.Fatalf("first reclaim = %q, want the first legacy grant %q", got, grantL1)
		}
		if n := turnsWaiting(c, key); n != 2 {
			t.Fatalf(
				"captures queued behind the first legacy capture = %d, want the second legacy and the ungranted one",
				n,
			)
		}
		for _, id := range ids {
			if _, err = os.Lstat(legacy(id)); err != nil {
				t.Fatalf("own worktree of %s while the first runs: %v, want it where the gate runs", id, err)
			}
		}
		if _, err = os.Lstat(shared); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("worktree of the commit while legacy captures run: %v, want none, since they never take it", err)
		}

		// The first ends and its worktree is removed. The second is then readopted in its own worktree, which is kept until it
		// ends, and the ungranted capture still waits.
		turnsRelease(t, release("L1"))
		waittest.UntilIdle(t, c.workFinished, "the second legacy gate is readopted once the first ends", func() bool {
			return len(rig.pools.requested())-before == 2
		})
		if got := rig.pools.requested()[before+1].GrantID; got != grantL2 {
			t.Fatalf("second reclaim = %q, want the second legacy grant %q", got, grantL2)
		}
		if _, err = os.Lstat(legacy("L1")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("own worktree of L1 after it ended: %v, want it removed", err)
		}
		if _, err = os.Lstat(legacy("L2")); err != nil {
			t.Fatalf("own worktree of L2 while it runs: %v, want it kept", err)
		}
		if n := resumeStarted(t, log, "U"); n != 0 {
			t.Fatalf("%d ungranted captures started while the second legacy capture runs, want none", n)
		}

		// The second ends, and the ungranted capture takes the commit's turn and runs from the start.
		turnsRelease(t, release("L2"))
		resumeRequireStart(t, c, log, "U0", "clean none")
		turnsRelease(t, release("U0"))
		captureTestDelivered(t, c, rig.deliveries, 3)
		want := []string{"start-L1", "start-L2", "end-L1", "end-L2", "start-U0 clean none", "end-U0"}
		if got := turnsLog(t, log); !slices.Equal(got, want) {
			t.Fatalf("log = %q, want %q", got, want)
		}
		for _, id := range ids {
			stored := captureTestStored(t, st, id)
			if stored.State != "ended" || len(stored.Artifacts) != 1 || stored.Artifacts[0].State != artifactKept {
				t.Fatalf(
					"capture %s = state %q artifacts %+v, want ended with out.txt kept",
					id,
					stored.State,
					stored.Artifacts,
				)
			}
			data, readErr := rig.blobs().read(stored.Artifacts[0].Blob)
			if readErr != nil {
				t.Fatalf("read out.txt of capture %s: %v", id, readErr)
			}
			if wantKept := "kept-" + id + "\n"; string(data) != wantKept {
				t.Fatalf("capture %s kept %q, want its own %q from its worktree", id, data, wantKept)
			}
			if _, err = os.Lstat(legacy(id)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("own worktree of %s after it ended: %v, want it removed", id, err)
			}
		}
		if _, err = os.Lstat(shared); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("worktree of the commit after every capture ended: %v, want it removed", err)
		}
	})
}
