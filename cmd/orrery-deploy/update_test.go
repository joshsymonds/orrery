package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/buildinfo"
)

// updateUnits are the units an update's check reads in a test.
func updateUnits() []string {
	return []string{"orreryd", "orrery-serve"}
}

// updateWorld is a world with a flake whose owner's checkout is on main, and a candidate on origin's main.
func updateWorld(t *testing.T) (*world, string) {
	t.Helper()
	w := newWorld(t)
	candidate := w.commit("change.txt")
	w.pushMain()
	w.originTag("v0.1.0", candidate)
	w.withFlake("v0.1.0", candidate)
	return w, candidate
}

// updateArgs is the command line of an update in mode for candidate, on the world's flake: origin's main, both units,
// and the run argv `update --quiet` after --.
func updateArgs(w *world, mode, candidate string) []string {
	args := []string{
		"update", mode, "-candidate", candidate, "-branch", "main", "-flake", "~/" + filepath.Base(w.flake),
	}
	for _, unit := range updateUnits() {
		args = append(args, "-unit", unit)
	}
	return append(args, "--", "update", "--quiet")
}

// updateRunUnit makes name an active unit whose main process pid runs the build of commit, at store path hash.
func updateRunUnit(w *world, name string, pid int, hash, commit string) {
	out := "/nix/store/" + hash + "-orrery-0.0.0"
	w.machine.units[name] = fakeUnit{state: "active", pid: pid}
	w.machine.links[fmt.Sprintf("/proc/%d/exe", pid)] = out + "/bin/" + name
	w.machine.files[out+"/"+buildinfo.CommitFile] = commit + "\n"
}

// updateRunBuild makes both units run the build of commit, with pids from first and store path hash.
func updateRunBuild(w *world, first int, hash, commit string) {
	for i, name := range updateUnits() {
		updateRunUnit(w, name, first+i, hash, commit)
	}
}

// updateFakeUpdate makes the machine's update command switch both units to the build of commit, and returns the
// commands it ran. A commit of "" leaves the units as they were.
func updateFakeUpdate(w *world, commit string) *[]call {
	var ran []call
	w.machine.update = func(dir string, argv []string) error {
		ran = append(ran, call{dir: dir, argv: slices.Clone(argv)})
		if commit != "" {
			updateRunBuild(w, 300, "newbuild", commit)
		}
		return nil
	}
	return &ran
}

// TestOrreryReleaseStepsUpdateCheckHoldsWhenUnitsRunCandidate: both units run a build of a commit that contains the
// candidate, one the repository has to fetch from origin first, so check exits 0 and names both units' builds. It runs
// no update and moves no checkout.
func TestOrreryReleaseStepsUpdateCheckHoldsWhenUnitsRunCandidate(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	newer := cloneCommit(t, w.origin, "newer.txt")
	updateRunBuild(w, 100, "aaaa", newer)
	cloneCommit(t, w.flakeOrigin, "host.nix")
	head := gitIn(t, w.flake, "rev-parse", "HEAD")
	ran := updateFakeUpdate(w, "")

	res := w.run(updateArgs(w, modeCheck, candidate)...)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout,
		"unit orreryd is active, pid 100, exe /nix/store/aaaa-orrery-0.0.0/bin/orreryd, built from "+newer+
			", which contains candidate "+candidate,
		"unit orrery-serve is active, pid 101")
	if len(*ran) != 0 {
		t.Errorf("the update command ran %v, want not at all", *ran)
	}
	if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != head {
		t.Errorf("the checkout's HEAD = %s, want it left at %s", got, head)
	}
}

// TestOrreryReleaseStepsUpdateCheckFailsOnBuildWithoutCandidate: both units run the build of a commit that does not
// contain the candidate, so check exits 1, naming the build that lacks it, and runs nothing.
func TestOrreryReleaseStepsUpdateCheckFailsOnBuildWithoutCandidate(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunBuild(w, 100, "oldbuild", w.base)
	ran := updateFakeUpdate(w, "")

	res := w.run(updateArgs(w, modeCheck, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stdout", res.stdout,
		"unit orreryd is active, pid 100, exe /nix/store/oldbuild-orrery-0.0.0/bin/orreryd, built from "+w.base)
	wantOut(t, "stderr", res.stderr, "unit orreryd: build commit "+w.base+" does not contain candidate "+candidate)
	if len(*ran) != 0 {
		t.Errorf("the update command ran %v, want not at all", *ran)
	}
}

// TestOrreryReleaseStepsUpdateRunFastForwardsAndRuns: the units run an older build and the owner's checkout is behind
// origin's main, with only an untracked file beside its committed work, which no flake build reads, so run
// fast-forwards the checkout, runs the update's argv in it, and finds both units run the candidate.
func TestOrreryReleaseStepsUpdateRunFastForwardsAndRuns(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunBuild(w, 100, "oldbuild", w.base)
	ahead := cloneCommit(t, w.flakeOrigin, "host.nix")
	writeFile(t, w.flake, "notes.txt", "the owner's untracked notes\n")
	ran := updateFakeUpdate(w, candidate)

	res := w.run(updateArgs(w, modeRun, candidate)...)
	wantCode(t, res, exitHeld)
	if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != ahead {
		t.Errorf("the checkout's HEAD = %s, want origin's main %s", got, ahead)
	}
	if len(*ran) != 1 || (*ran)[0].dir != w.flake || !slices.Equal((*ran)[0].argv, []string{"update", "--quiet"}) {
		t.Errorf("the update command ran %v, want `update --quiet` once in %s", *ran, w.flake)
	}
	wantOut(t, "stdout", res.stdout, "fast-forwarded "+w.flake+" main", "ran update --quiet in "+w.flake,
		"unit orreryd is active, pid 300, exe /nix/store/newbuild-orrery-0.0.0/bin/orreryd, built from "+candidate,
		"unit orrery-serve is active, pid 301, exe /nix/store/newbuild-orrery-0.0.0/bin/orrery-serve")
}

// TestOrreryReleaseStepsUpdateRefusesDivergedCheckout: the owner's checkout has a commit origin's main lacks and
// origin's main one the checkout lacks, so run fails, saying the checkout must be rebased, and runs nothing.
func TestOrreryReleaseStepsUpdateRefusesDivergedCheckout(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunBuild(w, 100, "oldbuild", w.base)
	cloneCommit(t, w.flakeOrigin, "host.nix")
	local := commitFile(t, w.flake, "local.nix", "local\n")
	ran := updateFakeUpdate(w, candidate)

	res := w.run(updateArgs(w, modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "has diverged from origin main", "must be rebased onto origin main first")
	if len(*ran) != 0 {
		t.Errorf("the update command ran %v, want not at all", *ran)
	}
	if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != local {
		t.Errorf("the checkout's HEAD = %s, want it left at %s", got, local)
	}
}

// TestOrreryReleaseStepsUpdateRefusesCheckoutOffBranch: the owner's checkout is on a branch other than -branch, behind
// origin's main, so run fails naming the branch it is on and the one it must be on, and neither moves the checkout nor
// runs the update.
func TestOrreryReleaseStepsUpdateRefusesCheckoutOffBranch(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunBuild(w, 100, "oldbuild", w.base)
	cloneCommit(t, w.flakeOrigin, "host.nix")
	gitIn(t, w.flake, "checkout", "-q", "-b", "scratch")
	head := gitIn(t, w.flake, "rev-parse", "HEAD")
	ran := updateFakeUpdate(w, candidate)

	res := w.run(updateArgs(w, modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "is on scratch, not branch main, and the step switches no checkout")
	if len(*ran) != 0 {
		t.Errorf("the update command ran %v, want not at all", *ran)
	}
	if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != head {
		t.Errorf("the checkout's HEAD = %s, want it left at %s", got, head)
	}
	if got := gitIn(t, w.flake, "symbolic-ref", "--short", "HEAD"); got != "scratch" {
		t.Errorf("the checkout is on %s, want it left on scratch", got)
	}
}

// TestOrreryReleaseStepsUpdateCheckoutHoldingOtherWorkIsLeftUnbuilt: origin's main is ahead of the owner's checkout,
// which holds work that is not committed on main: a change to a tracked file and a staged new file, or a branch another
// session checked out. run fails naming what is in the way, and neither fast-forwards, switches nor builds the
// checkout.
func TestOrreryReleaseStepsUpdateCheckoutHoldingOtherWorkIsLeftUnbuilt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, flake string)
		want  string
	}{
		{
			name: "uncommitted changes on main",
			setup: func(t *testing.T, flake string) {
				t.Helper()
				writeFile(t, flake, flakeNix, flakeText("v9.9.9"))
				writeFile(t, flake, "host.nix", "another session's host\n")
				gitIn(t, flake, "add", "host.nix")
			},
			want: "has uncommitted changes to flake.nix, host.nix, which a fast-forward would carry and update " +
				"--quiet would build",
		},
		{
			name: "another branch",
			setup: func(t *testing.T, flake string) {
				t.Helper()
				gitIn(t, flake, "switch", "-q", "-c", "feature")
			},
			want: "is on feature, not branch main, and the step switches no checkout",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, candidate := updateWorld(t)
			updateRunBuild(w, 100, "oldbuild", w.base)
			cloneCommit(t, w.flakeOrigin, "host-2.nix")
			tc.setup(t, w.flake)
			head := gitIn(t, w.flake, "rev-parse", "HEAD")
			branch := gitIn(t, w.flake, "symbolic-ref", "HEAD")
			status := gitIn(t, w.flake, "status", "--porcelain")
			ran := updateFakeUpdate(w, candidate)

			res := w.run(updateArgs(w, modeRun, candidate)...)
			wantCode(t, res, exitFailed)
			wantOut(t, "stderr", res.stderr, "the checkout of "+w.flake+" ", tc.want, "then run the step again")
			if len(*ran) != 0 {
				t.Errorf("the update command ran %v, want not at all", *ran)
			}
			if got := gitIn(t, w.flake, "rev-parse", "HEAD"); got != head {
				t.Errorf("the checkout's HEAD = %s, want it left at %s", got, head)
			}
			if got := gitIn(t, w.flake, "symbolic-ref", "HEAD"); got != branch {
				t.Errorf("the checkout is on %s, want it left on %s", got, branch)
			}
			if got := gitIn(t, w.flake, "status", "--porcelain"); got != status {
				t.Errorf("the checkout's status = %q, want it left as %q", got, status)
			}
		})
	}
}

// TestOrreryReleaseStepsUpdateRunFailsWhenAUnitStaysOnOlderBuild: the update's argv runs, and a unit still runs a build
// of a commit that does not contain the candidate, so run fails after the step and says so.
func TestOrreryReleaseStepsUpdateRunFailsWhenAUnitStaysOnOlderBuild(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunBuild(w, 100, "oldbuild", w.base)
	ran := updateFakeUpdate(w, "")

	res := w.run(updateArgs(w, modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	if len(*ran) != 1 {
		t.Errorf("the update command ran %v, want once", *ran)
	}
	wantOut(t, "stderr", res.stderr, "the postcondition does not hold after the step")
	wantOut(t, "stdout", res.stdout,
		"unit orreryd is active, pid 100, exe /nix/store/oldbuild-orrery-0.0.0/bin/orreryd")
}

// TestOrreryReleaseStepsUpdateRunFailsOnInactiveUnitOrBuildWithNoCommit: a unit that is not active, and one whose build
// records no commit, do not meet the postcondition, and an update that does not change them leaves run failed.
func TestOrreryReleaseStepsUpdateRunFailsOnInactiveUnitOrBuildWithNoCommit(t *testing.T) {
	t.Parallel()
	w, candidate := updateWorld(t)
	updateRunUnit(w, "orreryd", 100, "dirty", "")
	updateFakeUpdate(w, "")

	res := w.run(updateArgs(w, modeRun, candidate)...)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, `share/orrery/commit holds "", not a full commit id`,
		"unit orrery-serve is not active with a main process")
}
