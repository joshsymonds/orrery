package releasestep

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// flakeURL is the url a test's pin-flake step sets the orrery input to.
const flakeURL = "github:joshsymonds/orrery/" + TagSlot

// flakeText is a flake.nix whose orrery input names tag, in the form of the owner's flake: the url line inside inputs,
// beside a follows line of the same input.
func flakeText(tag string) string {
	return "{\n  inputs = {\n    nixpkgs.url = \"github:NixOS/nixpkgs/nixos-unstable\";\n" +
		"    orrery.url = \"github:joshsymonds/orrery/" + tag + "\";\n" +
		"    orrery.inputs.nixpkgs.follows = \"nixpkgs\";\n  };\n  outputs = _: { };\n}\n"
}

// lockText is a flake.lock that locks the orrery input of a flake at rev, the commit of tag.
func lockText(tag, rev string) string {
	return fmt.Sprintf(`{
  "nodes": {
    "nixpkgs": {"locked": {"rev": "0000000000000000000000000000000000000000", "type": "github"}},
    "orrery": {
      "inputs": {"nixpkgs": ["nixpkgs"]},
      "locked": {"owner": "joshsymonds", "repo": "orrery", "rev": %q, "type": "github"},
      "original": {"owner": "joshsymonds", "ref": %q, "repo": "orrery", "type": "github"}
    },
    "root": {"inputs": {"nixpkgs": "nixpkgs", "orrery": "orrery"}}
  },
  "root": "root",
  "version": 7
}
`, rev, tag)
}

// withFlake gives the world a flake repository: a bare origin, and the owner's checkout of it on main at
// <home>/nix-config, whose flake pins the orrery input to tag at rev.
func (w *world) withFlake(tag, rev string) {
	w.t.Helper()
	w.flakeOrigin = w.t.TempDir()
	gitIn(w.t, w.flakeOrigin, "init", "-q", "--bare", "-b", "main")
	w.flake = filepath.Join(w.t.TempDir(), "nix-config")
	if err := os.Mkdir(w.flake, 0o750); err != nil {
		w.t.Fatalf("make the flake checkout: %v", err)
	}
	gitIn(w.t, w.flake, "init", "-q", "-b", "main")
	for _, pair := range [][2]string{
		{"user.name", "Test"}, {"user.email", "test@example.invalid"}, {"commit.gpgsign", "false"},
	} {
		gitIn(w.t, w.flake, "config", pair[0], pair[1])
	}
	gitIn(w.t, w.flake, "remote", "add", Remote, w.flakeOrigin)
	writeFile(w.t, w.flake, flakeNix, flakeText(tag))
	writeFile(w.t, w.flake, flakeLock, lockText(tag, rev))
	gitIn(w.t, w.flake, "add", flakeNix, flakeLock)
	gitIn(w.t, w.flake, "commit", "-q", "-m", "flake")
	gitIn(w.t, w.flake, "push", "-q", "-u", Remote, "main")
}

// flakeMain returns the commit the flake origin's main names.
func (w *world) flakeMain() string {
	w.t.Helper()
	return gitIn(w.t, w.flakeOrigin, "rev-parse", "refs/heads/main")
}

// pinParams are the parameters of a pin-flake step on the world's flake, named from the home directory.
func (w *world) pinParams() Params {
	return Params{Branch: "main", Prefix: "v", Flake: "~/" + filepath.Base(w.flake), Input: "orrery", URL: flakeURL}
}

// fakeNixUpdate makes the machine's `nix flake update orrery` lock the orrery input at the commit origin's tag peels
// to, the tag the flake.nix in its directory names. before runs first on each call, with the call's number from 1.
func (w *world) fakeNixUpdate(before func(n int)) {
	var calls atomic.Int32
	w.machine.nix = func(dir string, argv []string) error {
		if !slices.Equal(argv, []string{"nix", "flake", "update", "orrery"}) {
			return fmt.Errorf("%w: unexpected %q", errFake, argv)
		}
		if before != nil {
			before(int(calls.Add(1)))
		}
		text, err := os.ReadFile(filepath.Join(dir, flakeNix))
		if err != nil {
			return err
		}
		url, err := inputURL(string(text), "orrery")
		if err != nil {
			return err
		}
		tag := url[strings.LastIndex(url, "/")+1:]
		rev, err := gitTry(w.origin, "rev-parse", "refs/tags/"+tag+"^{commit}")
		if err != nil {
			return fmt.Errorf("%w: %s", err, rev)
		}
		return os.WriteFile(filepath.Join(dir, flakeLock), []byte(lockText(tag, rev)), 0o600)
	}
}

// TestPinFlakeNewerPinHoldsAndChangesNothing: origin's main of the flake already pins a tag newer than the candidate's
// that contains it, locked at that tag's commit, so the step runs nothing and pushes nothing.
func TestPinFlakeNewerPinHoldsAndChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.commit("change.txt")
	later := w.commit("later.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.originTag("v0.1.2", later)
	w.withFlake("v0.1.2", later)
	before := w.flakeMain()

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, `sets orrery.url to "github:joshsymonds/orrery/v0.1.2"`,
		"tag v0.1.2 peels to "+later+", which contains candidate "+candidate, "locks orrery at "+later,
		"nothing was done")
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
	if runs := w.machine.runs(); len(runs) != 0 {
		t.Errorf("the step ran %v, want nothing", runs)
	}
}

// TestPinFlakePinsNewestTagOnOriginWithoutTouchingCheckout: the flake pins an older tag, and the owner's checkout is
// on another session's branch with uncommitted work in it: a changed flake.nix and flake.lock, a staged new file and
// an untracked one. The step pins the newest tag that contains the candidate in a temporary worktree at origin's main,
// commits only flake.nix and flake.lock, and pushes the commit to the flake origin's main, so none of that work is in
// the pin. The checkout's branch, its commits, its local main, its index and its files are as they were, and no
// worktree is left.
func TestPinFlakePinsNewestTagOnOriginWithoutTouchingCheckout(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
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

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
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
	runs := w.machine.runs()
	if len(runs) != 1 || runs[0].dir == w.flake {
		t.Errorf("nix ran %v, want once, in a temporary worktree", runs)
	}
	if _, err := os.Stat(runs[0].dir); !os.IsNotExist(err) {
		t.Errorf("the temporary worktree %s is still there: %v", runs[0].dir, err)
	}
}

// TestPinFlakeOriginMovedBeforePushPinsAgain: the flake origin's main moves while the pin is made, so origin refuses
// the push, and the step starts again from the fetch and pins on the moved main.
func TestPinFlakeOriginMovedBeforePushPinsAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	var moved string
	w.fakeNixUpdate(func(n int) {
		if n == 1 {
			moved = cloneCommit(t, w.flakeOrigin, "host.nix")
		}
	})

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitHeld)
	pin := w.flakeMain()
	if got := gitIn(t, w.flakeOrigin, "rev-parse", pin+"^"); got != moved {
		t.Fatalf("the pin's parent = %s, want the moved main %s", got, moved)
	}
	if got := gitIn(t, w.flakeOrigin, "log", "-1", "--format=%s", pin); got != "orrery: pin v0.1.1" {
		t.Errorf("the pin's message = %q", got)
	}
	wantOut(t, "stdout", res.stdout, "moved from", "to "+moved, "so the step starts again")
	if runs := w.machine.runs(); len(runs) != 2 {
		t.Errorf("nix ran %d times, want 2: %v", len(runs), runs)
	}
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left:\n%s", got)
	}
}

// TestPinFlakeWithNoTagFailsTagFirst: no tag on origin contains the candidate, so the step fails and says the tag step
// comes first.
func TestPinFlakeWithNoTagFailsTagFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.withFlake("v0.1.0", w.base)
	before := w.flakeMain()

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "contains candidate "+candidate+": the tag step comes first")
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
}

// TestPinFlakeOriginMovingSixTimesStillPins: the flake origin's main moves while each of the first six pins is made, so
// origin refuses each push with its branch moved, and the step starts again each time, past any fixed count, and pushes
// the seventh pin on the last move.
func TestPinFlakeOriginMovingSixTimesStillPins(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	var moved string
	w.fakeNixUpdate(func(n int) {
		if n <= 6 {
			moved = cloneCommit(t, w.flakeOrigin, fmt.Sprintf("host-%d.nix", n))
		}
	})

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitHeld)
	pin := w.flakeMain()
	if got := gitIn(t, w.flakeOrigin, "rev-parse", pin+"^"); got != moved {
		t.Fatalf("the pin's parent = %s, want the last moved main %s", got, moved)
	}
	if got := strings.Count(res.stdout, "so the step starts again; the push was refused: "); got != 6 {
		t.Errorf("the step started again %d times naming the refusal, want 6:\n%s", got, res.stdout)
	}
	if runs := w.machine.runs(); len(runs) != 7 {
		t.Errorf("nix ran %d times, want 7: %v", len(runs), runs)
	}
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left:\n%s", got)
	}
}

// TestPinFlakeRefusedWithBranchUnmovedEndsWithoutRetry: origin refuses the pin's push and its main names the commit the
// pin was made on, so nothing on origin moved, and the step fails with origin's refusal after that one pin.
func TestPinFlakeRefusedWithBranchUnmovedEndsWithoutRetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	w.fakeNixUpdate(nil)
	before := w.flakeMain()
	runs := countingHook(t, w.flake, "exit 1\n")

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of the pin to main")
	if got := hookRuns(t, runs); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
	if runs := w.machine.runs(); len(runs) != 1 {
		t.Errorf("nix ran %d times, want 1: %v", len(runs), runs)
	}
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
}

// TestPinFlakeDoneContextEndsThePins: the flake origin's main moves while every pin is made, and the step's context is
// done once it has read the moved branch after the first refusal, so the step makes no further pin, says why, and
// leaves no worktree.
func TestPinFlakeDoneContextEndsThePins(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	w.fakeNixUpdate(func(n int) { cloneCommit(t, w.flakeOrigin, fmt.Sprintf("host-%d.nix", n)) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	git := &cancelAfterRefusal{next: "rev-parse", cancel: cancel}

	res := w.runStepWith(ctx, git, KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin main of "+w.flake+" moved during each pin until the step was stopped: "+
		context.Canceled.Error())
	if git.pushes != 1 {
		t.Errorf("pushes = %d, want 1", git.pushes)
	}
	if runs := w.machine.runs(); len(runs) != 1 {
		t.Errorf("nix ran %d times, want 1: %v", len(runs), runs)
	}
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left:\n%s", got)
	}
}

// TestPinFlakeRefusalForAnotherReasonEndsThoughTheBranchMoved: the flake origin's main moves while the pin is made, and
// origin's push is refused by a hook, not as a non-fast-forward. The step reads that as origin's reason, not as a move
// to wait out, and fails with it after one pin.
func TestPinFlakeRefusalForAnotherReasonEndsThoughTheBranchMoved(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	w.fakeNixUpdate(func(n int) {
		if n == 1 {
			cloneCommit(t, w.flakeOrigin, "host-1.nix")
		}
	})
	runs := countingHook(t, w.flake, "echo 'refused by policy' >&2\nexit 1\n")

	res := w.runStep(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of the pin to main", "refused by policy")
	if strings.Contains(res.stdout, "so the step starts again") {
		t.Errorf("the step started again on a refusal that is no non-fast-forward:\n%s", res.stdout)
	}
	if got := hookRuns(t, runs); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
}

// TestPinFlakeStoppedBySIGTERMRemovesItsWorktree: the step's holder sends SIGTERM while the pin's nix update runs, as
// it does when the step's limit passes. The step ends as a done context ends it: the update stops, the pin's temporary
// worktree is removed, and the step fails naming the cancellation. The test sends SIGTERM to its own process, which the
// step's signal context catches, so it does not run in parallel with any other test whose step would catch it too.
func TestPinFlakeStoppedBySIGTERMRemovesItsWorktree(t *testing.T) {
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.withFlake("v0.1.0", w.base)
	before := w.flakeMain()
	w.machine.nixCtx = func(ctx context.Context, _ string, _ []string) error {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}

	res := w.runOnSignals(KindPinFlake, w.pinParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, context.Canceled.Error())
	if got := gitIn(t, w.flake, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the flake has worktrees left after SIGTERM:\n%s", got)
	}
	if got := w.flakeMain(); got != before {
		t.Errorf("flake origin main = %s, want it left at %s", got, before)
	}
}
