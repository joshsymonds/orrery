package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

// stalePin makes the world's flake pin v0.1.0, which contains no candidate, while origin's v0.1.1 contains the
// candidate it returns: the world a pin moves.
func (w *world) stalePin() string {
	w.t.Helper()
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	return candidate
}

// heldPin makes origin's v0.1.1 at a candidate and v0.1.2 at a later commit that contains it, and the world's flake pin
// v0.1.2 locked at later: the postcondition holds. It returns the candidate and the later commit.
func (w *world) heldPin() (candidate, later string) {
	w.t.Helper()
	candidate = w.commit("change.txt")
	later = w.commit("later.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.originTag("v0.1.2", later)
	w.withFlake("v0.1.2", later)
	return candidate, later
}

// TestOrreryReleaseStepsPinCheckHoldsForNewestContainingTag: the flake's origin branch pins the newest tag that
// contains the candidate, locked at that tag's commit, so check exits 0, shows the facts that show it, and changes
// nothing.
func TestOrreryReleaseStepsPinCheckHoldsForNewestContainingTag(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate, later := w.heldPin()
	before := w.flakeMain()

	res := w.run(w.pinArgs(modeCheck, candidate)...)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout,
		`sets orrery.url to "github:joshsymonds/orrery/v0.1.2"`,
		"tag v0.1.2 peels to "+later+", which contains candidate "+candidate,
		"locks orrery at "+later)
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
	if len(w.machine.calls) != 0 {
		t.Errorf("check ran %v, want nothing", w.machine.calls)
	}
}

// TestOrreryReleaseStepsPinCheckFailsWhenItNamesNoContainingTag: the flake pins a tag that does not contain the
// candidate, so check exits 1: the facts on stdout, and on stderr why the pin does not hold.
func TestOrreryReleaseStepsPinCheckFailsWhenItNamesNoContainingTag(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()

	res := w.run(w.pinArgs(modeCheck, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stdout", res.stdout, `sets orrery.url to "github:joshsymonds/orrery/v0.1.0"`)
	wantOut(t, "stderr", res.stderr, "names no v* version tag that contains candidate "+candidate)
	if len(w.machine.calls) != 0 {
		t.Errorf("check ran %v, want nothing", w.machine.calls)
	}
}

// TestOrreryReleaseStepsPinRunDoesNothingWhenItHolds: the postcondition already holds, so run carries nothing out: it
// runs no command, pushes nothing and says so.
func TestOrreryReleaseStepsPinRunDoesNothingWhenItHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate, _ := w.heldPin()
	before := w.flakeMain()

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "the postcondition held before the step, so nothing was done")
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
	if len(w.machine.calls) != 0 {
		t.Errorf("run ran %v, want nothing", w.machine.calls)
	}
}

// TestOrreryReleaseStepsPinRunPushesThePin: the flake pins an older tag, and the owner's checkout is on another
// session's branch with uncommitted work in it: a changed flake.nix and flake.lock, a staged new file and an untracked
// one. run pins the newest tag that contains the candidate in a temporary worktree at origin's main, commits only
// flake.nix and flake.lock, and pushes the commit to the flake origin's main, so none of that work is in the pin. The
// checkout's branch, its commits, its local main, its index and its files are as they were, and no worktree is left.
func TestOrreryReleaseStepsPinRunPushesThePin(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()
	gitIn(t, w.flake, "switch", "-q", "-c", "feature")
	commitFile(t, w.flake, "feature.nix", "another session's feature\n")
	writeFile(t, w.flake, flakeNix, flakeText("v0.0.9"))
	writeFile(t, w.flake, flakeLock, lockText("v0.0.9", w.base))
	writeFile(t, w.flake, "staged.nix", "another session's staged file\n")
	gitIn(t, w.flake, "add", "staged.nix")
	writeFile(t, w.flake, "notes.txt", "the owner's untracked notes\n")
	head := gitIn(t, w.flake, "rev-parse", "HEAD")
	localMain := gitIn(t, w.flake, "rev-parse", "refs/heads/main")
	status := gitIn(t, w.flake, "status", "--porcelain")
	diff := gitIn(t, w.flake, "diff", "HEAD")
	before := w.flakeMain()
	w.fakeNixUpdate(nil)

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitHeld)
	pin := w.flakeMain()
	if got := gitIn(t, w.flakeOrigin, "rev-parse", pin+"^"); got != before {
		t.Fatalf("the pin's parent = %s, want origin's main %s", got, before)
	}
	if got := gitIn(t, w.flakeOrigin, "log", "-1", "--format=%s", pin); got != "orrery: pin v0.1.1" {
		t.Errorf("the pin's message = %q, want %q", got, "orrery: pin v0.1.1")
	}
	if got := gitIn(t, w.flakeOrigin, "diff", "--name-only", before, pin); got != "flake.lock\nflake.nix" {
		t.Errorf("the pin changes %q, want only flake.lock and flake.nix", got)
	}
	if got := gitIn(t, w.flakeOrigin, "show", pin+":"+flakeNix); got != strings.TrimSpace(flakeText("v0.1.1")) {
		t.Errorf("the pinned flake.nix =\n%s\nwant only the url line changed", got)
	}
	wantOut(t, "stdout", res.stdout, "pushed "+pin+" (orrery: pin v0.1.1)", "locks orrery at "+candidate)
	if got := gitIn(t, w.flake, "symbolic-ref", "HEAD"); got != "refs/heads/feature" {
		t.Errorf("the checkout is on %s, want it left on refs/heads/feature", got)
	}
	if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != head {
		t.Errorf("the checkout's HEAD = %s, want it left at %s", got, head)
	}
	if got := gitIn(t, w.flake, "rev-parse", "refs/heads/main"); got != localMain {
		t.Errorf("the checkout's main = %s, want it left at %s", got, localMain)
	}
	if got := gitIn(t, w.flake, "status", "--porcelain"); got != status {
		t.Errorf("the checkout's status = %q, want it left as %q", got, status)
	}
	if got := gitIn(t, w.flake, "diff", "HEAD"); got != diff {
		t.Errorf("the checkout's changes =\n%s\nwant them left as\n%s", got, diff)
	}
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left:\n%s", got)
	}
	if len(w.machine.calls) != 1 || w.machine.calls[0].dir == w.flake {
		t.Fatalf("nix ran %v, want once, in a temporary worktree", w.machine.calls)
	}
	if _, err := os.Stat(w.machine.calls[0].dir); !os.IsNotExist(err) {
		t.Errorf("the temporary worktree %s is still there: %v", w.machine.calls[0].dir, err)
	}
}

// TestOrreryReleaseStepsPinNeverForcePushes: origin's branch moves while the pin is made, so origin refuses the first
// push. The pin goes again as a plain push: no push the program runs names a force, and the commit origin's branch
// gained stays in its history.
func TestOrreryReleaseStepsPinNeverForcePushes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()
	var moved string
	w.fakeNixUpdate(func(n int) {
		if n == 1 {
			moved = cloneCommit(t, w.flakeOrigin, "host.nix")
		}
	})
	pushes := &pushRecorder{}

	res := w.runWith(t.Context(), pushes, w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitHeld)
	if len(pushes.pushes) != 2 {
		t.Fatalf("pushes = %q, want the refused push and the one after the fetch", pushes.pushes)
	}
	for _, push := range pushes.pushes {
		for _, arg := range push {
			if arg == "-f" || arg == "--mirror" || strings.HasPrefix(arg, "--force") || strings.HasPrefix(arg, "+") {
				t.Errorf("push %q forces, with %q", push, arg)
			}
		}
	}
	if _, err := gitTry(w.flakeOrigin, "merge-base", "--is-ancestor", moved, "refs/heads/main"); err != nil {
		t.Errorf("origin's moved commit %s is not in its branch's history: %v", moved, err)
	}
}

// TestOrreryReleaseStepsPinRetriesWhileOriginMoves: origin's branch moves while each of the first six pins is made, so
// origin refuses each push with its branch moved. The pin starts again each time, past any fixed count, and is pushed
// on the seventh, on top of the last move.
func TestOrreryReleaseStepsPinRetriesWhileOriginMoves(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()
	var moved string
	w.fakeNixUpdate(func(n int) {
		if n <= 6 {
			moved = cloneCommit(t, w.flakeOrigin, fmt.Sprintf("host-%d.nix", n))
		}
	})

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitHeld)
	pin := w.flakeMain()
	if got := gitIn(t, w.flakeOrigin, "rev-parse", pin+"^"); got != moved {
		t.Fatalf("the pin's parent = %s, want the last moved main %s", got, moved)
	}
	if got := strings.Count(res.stdout, "so the pin starts again; the push was refused: "); got != 6 {
		t.Errorf("the pin started again %d times naming the refusal, want 6:\n%s", got, res.stdout)
	}
	if got := len(w.machine.calls); got != 7 {
		t.Errorf("nix ran %d times, want 7: %v", got, w.machine.calls)
	}
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left:\n%s", got)
	}
}

// TestOrreryReleaseStepsPinRefusalWithOriginUnmovedFails: origin refuses the pin's push as a non-fast-forward, but its
// branch did not move, so there is no move to wait out: the pin fails with origin's refusal after one push.
func TestOrreryReleaseStepsPinRefusalWithOriginUnmovedFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()
	w.fakeNixUpdate(nil)
	before := w.flakeMain()
	pushes := countingHook(t, w.flake, "echo '! [rejected]        HEAD -> main (non-fast-forward)' >&2\nexit 1\n")

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of the pin to main", "(non-fast-forward)")
	if got := hookRuns(t, pushes); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
	if got := len(w.machine.calls); got != 1 {
		t.Errorf("nix ran %d times, want 1: %v", got, w.machine.calls)
	}
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
}

// TestOrreryReleaseStepsPinRefusalForAnotherReasonFailsWhenMoved: origin's branch moves while the pin is made, and
// origin refuses the push for another reason, a hook's. That refusal is not a move to wait out: the pin fails with
// origin's reason after one push.
func TestOrreryReleaseStepsPinRefusalForAnotherReasonFailsWhenMoved(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.stalePin()
	w.fakeNixUpdate(func(n int) {
		if n == 1 {
			cloneCommit(t, w.flakeOrigin, "host-1.nix")
		}
	})
	pushes := countingHook(t, w.flake, "echo 'refused by policy' >&2\nexit 1\n")

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of the pin to main", "refused by policy")
	if strings.Contains(res.stdout, "starts again") {
		t.Errorf("the pin started again on a refusal that is no non-fast-forward:\n%s", res.stdout)
	}
	if got := hookRuns(t, pushes); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
}

// TestOrreryReleaseStepsPinWithNoContainingTagFailsTagFirst: no tag on origin contains the candidate, so the pin fails
// before it reads the flake, and says the tag step comes first.
func TestOrreryReleaseStepsPinWithNoContainingTagFailsTagFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.withFlake("v0.1.0", w.base)
	before := w.flakeMain()

	res := w.run(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "contains candidate "+candidate+": the tag step comes first")
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
	if len(w.machine.calls) != 0 {
		t.Errorf("run ran %v, want nothing", w.machine.calls)
	}
}

// TestOrreryReleaseStepsPinStoppedBySIGTERMRemovesItsWorktree: a signal stops the pin while its nix update runs. The
// update stops, the pin's temporary worktree is removed, and the pin fails naming the cancellation. The test sends
// SIGTERM to its own process, which the program's signal context catches, so it is not parallel: no other test's
// program is running to catch it.
func TestOrreryReleaseStepsPinStoppedBySIGTERMRemovesItsWorktree(t *testing.T) {
	w := newWorld(t)
	candidate := w.stalePin()
	before := w.flakeMain()
	w.machine.nix = func(ctx context.Context, _ string, _ []string) error {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}

	res := w.runOnSignals(w.pinArgs(modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, context.Canceled.Error())
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left after SIGTERM:\n%s", got)
	}
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
	if len(w.machine.calls) != 1 {
		t.Fatalf("nix ran %v, want once", w.machine.calls)
	}
	if _, err := os.Stat(w.machine.calls[0].dir); !os.IsNotExist(err) {
		t.Errorf("the temporary worktree %s is still there after SIGTERM: %v", w.machine.calls[0].dir, err)
	}
}
