package interpret

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// sourceProjectFile is the path of the project file the source tests commit, which the release reads at a candidate.
const sourceProjectFile = ".orrery/project.toml"

// The lines the source tests expect a refused step's reason to hold: a stored step's refusal names its kind, and a
// project file's names the key of the step it refuses too.
const (
	sourceStoredRefusal = `kind: kind "pin-flake" is no longer one of the engine's: ` +
		`kind command runs the project's own deploy commands`
	sourceFileRefusal = `release.steps[0].kind: kind "update" is no longer one of the engine's: ` +
		`kind command runs the project's own deploy commands`
)

// sourceCommand returns a command step of the source tests, named name, whose check and run argv name it, so that each
// step's argv is its own.
func sourceCommand(name string) store.EpicReleaseStep {
	return store.EpicReleaseStep{
		Step: name + " step", Target: name + " target", Undo: name + " undo", Kind: releasestep.KindCommand,
		Params: releasestep.Params{
			Check: []string{name + "-check", releasestep.CandidateSlot},
			Run:   []string{name + "-run", releasestep.CandidateSlot},
		},
	}
}

// removedStep returns a step of kind, a kind the engine no longer carries out, as a step stored before the engine
// dropped it holds it: with its text and no parameters.
func removedStep(kind string) store.EpicReleaseStep {
	return store.EpicReleaseStep{Step: kind + " step", Target: kind + " target", Undo: kind + " undo", Kind: kind}
}

// withSource returns steps, each with source as its source, as an epic stored from that source holds them.
func withSource(source string, steps ...store.EpicReleaseStep) []store.EpicReleaseStep {
	out := make([]store.EpicReleaseStep, 0, len(steps))
	for _, step := range steps {
		step.Source = source
		out = append(out, step)
	}
	return out
}

// sourceCheck returns the check the command step at position of the source tests starts as at candidate, with its argv
// and limit as the step's parameters give them.
func sourceCheck(w *releaseWorld, position int, step store.EpicReleaseStep, candidate string) store.NodeCheck {
	return store.NodeCheck{
		ID: w.stepID(position), Epic: runEpic, Path: releaseNodePath, Revision: candidate,
		Argv:  releasestep.Argv(releasestep.KindCommand, step.Params, candidate, "Release the epic"),
		Limit: int64(releasestep.Limit(releasestep.KindCommand, step.Params).Seconds()),
	}
}

// projectFile returns a project file holding steps as its release steps: a [[release.steps]] table for each, with the
// step's text, target, undo and kind, and the argv its check and run name.
func projectFile(steps ...store.EpicReleaseStep) string {
	var b strings.Builder
	for _, step := range steps {
		fmt.Fprintf(&b, "[[release.steps]]\nstep = %s\ntarget = %s\nundo = %s\nkind = %s\n",
			strconv.Quote(step.Step), strconv.Quote(step.Target), strconv.Quote(step.Undo), strconv.Quote(step.Kind))
		if step.Params.Branch != "" {
			fmt.Fprintf(&b, "branch = %s\n", strconv.Quote(step.Params.Branch))
		}
		if step.Params.Prefix != "" {
			fmt.Fprintf(&b, "prefix = %s\n", strconv.Quote(step.Params.Prefix))
		}
		if step.Params.On != "" {
			fmt.Fprintf(&b, "on = %s\n", strconv.Quote(step.Params.On))
		}
		if len(step.Params.Check) > 0 {
			fmt.Fprintf(&b, "check = %s\n", tomlStrings(step.Params.Check))
		}
		if len(step.Params.Run) > 0 {
			fmt.Fprintf(&b, "run = %s\n", tomlStrings(step.Params.Run))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// tomlStrings returns items as a TOML array of strings.
func tomlStrings(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, strconv.Quote(item))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// commitSourceFile commits text as the project file of the checked out branch of repo, or an empty commit when text is
// "".
func commitSourceFile(t *testing.T, repo, text string) {
	t.Helper()
	if text == "" {
		nodeGit(t, repo, "commit", "-q", "--allow-empty", "-m", "epic work")
		return
	}
	nodeWrite(t, repo, sourceProjectFile, text)
	nodeGit(t, repo, "add", sourceProjectFile)
	nodeGit(t, repo, "commit", "-q", "-m", "project file")
}

// newSourceWorld returns a release world. Its repository's main holds mainFile as the project file, unless mainFile is
// "", and origin holds main. The epic's branch commits tipFile on top of main, so the branch is one commit ahead of
// origin and its tip is the candidate, and main is checked out again.
func newSourceWorld(t *testing.T, mainFile, tipFile string) *releaseWorld {
	t.Helper()
	w := newReleaseWorld(t, &recordingEnding{})
	if mainFile != "" {
		commitSourceFile(t, w.repo, mainFile)
	}
	mergeRemote(t, w.repo)
	nodeGit(t, w.repo, "checkout", "-q", "-b", nodeBranchName)
	commitSourceFile(t, w.repo, tipFile)
	nodeGit(t, w.repo, "checkout", "-q", "main")
	return w
}

// pushSourceProject commits text as the project file of origin's main from a clone of origin, so the scratch
// repository's own branches do not move, and returns the commit it made.
func pushSourceProject(t *testing.T, origin, text string) string {
	t.Helper()
	clone := t.TempDir()
	nodeGit(t, clone, "clone", "-q", origin, ".")
	commitSourceFile(t, clone, text)
	nodeGit(t, clone, "push", "-q", "origin", "main")
	return nodeGit(t, clone, "rev-parse", "HEAD")
}

// TestReleaseKindsGenericProjectStepsReadAtCandidate: an epic whose steps came from the project file runs the steps its
// candidate's project file holds, not the ones stored. The candidate's file differs from the base's, whether the
// candidate is the epic's tip, which holds the file, or the merge the release integrator made of origin's main into a
// tip behind it, which holds origin's file. The first check runs the candidate's argv, and the stored steps are
// replaced by the candidate's.
func TestReleaseKindsGenericProjectStepsReadAtCandidate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		behind bool
	}{
		{name: "at the target", behind: false},
		{name: "behind the target", behind: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stored, read := sourceCommand("base"), sourceCommand("candidate")
			var w *releaseWorld
			if tc.behind {
				w = newSourceWorld(t, projectFile(stored), "")
				pushSourceProject(t, nodeGit(t, w.repo, "remote", "get-url", "origin"), projectFile(read))
			} else {
				w = newSourceWorld(t, projectFile(stored), projectFile(read))
			}
			w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, stored)...)
			if tc.behind {
				activateMerge(w, nodeGit(t, w.repo, "rev-parse", nodeBranchName))
			}
			w.pass()
			candidate := runAt(t, w.s, releaseNodePath).Revision
			if tc.behind {
				candidate = w.integrateClean(w.integratorID())
				w.pass()
			}

			wantSteps := withSource(store.ReleaseSourceProject, read)
			if got := w.flowOf(runEpic).Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
				t.Errorf("release steps = %+v, want the candidate's %+v", got, wantSteps)
			}
			wantCheck := []store.NodeCheck{sourceCheck(w, 1, read, candidate)}
			if !reflect.DeepEqual(w.fakes.checks.calls[btoi(tc.behind):], wantCheck) {
				t.Errorf("check starts = %+v, want the candidate's step %+v", w.fakes.checks.calls, wantCheck)
			}
		})
	}
}

// TestReleaseKindsGenericContractStepsKept: an epic whose steps came from its contract keeps them, even when the
// candidate's project file holds other steps. The first check runs the stored step's argv, and the steps stay as
// stored.
func TestReleaseKindsGenericContractStepsKept(t *testing.T) {
	t.Parallel()
	stored := sourceCommand("stored")
	w := newSourceWorld(t, projectFile(sourceCommand("base")), projectFile(sourceCommand("candidate")))
	w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceContract, stored)...)
	w.pass()

	candidate := runAt(t, w.s, releaseNodePath).Revision
	wantSteps := withSource(store.ReleaseSourceContract, stored)
	if got := w.flowOf(runEpic).Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
		t.Errorf("release steps = %+v, want the contract's %+v kept", got, wantSteps)
	}
	wantCheck := []store.NodeCheck{sourceCheck(w, 1, stored, candidate)}
	if !reflect.DeepEqual(w.fakes.checks.calls, wantCheck) {
		t.Errorf("check starts = %+v, want the contract's step %+v", w.fakes.checks.calls, wantCheck)
	}
}

// TestReleaseKindsGenericLegacyRemovedKindTakesProjectFile: a step stored before sources were kept, under a kind the
// engine no longer carries out, makes its epic take the project file's steps. Its candidate's steps replace the stored
// ones, and the first check runs the candidate's argv.
func TestReleaseKindsGenericLegacyRemovedKindTakesProjectFile(t *testing.T) {
	t.Parallel()
	read := sourceCommand("candidate")
	w := newSourceWorld(t, "", projectFile(read))
	w.createEpic(runEpic, store.PhaseClean, removedStep("pin-flake"))
	w.pass()

	candidate := runAt(t, w.s, releaseNodePath).Revision
	wantSteps := withSource(store.ReleaseSourceProject, read)
	if got := w.flowOf(runEpic).Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
		t.Errorf("release steps = %+v, want the candidate's %+v", got, wantSteps)
	}
	wantCheck := []store.NodeCheck{sourceCheck(w, 1, read, candidate)}
	if !reflect.DeepEqual(w.fakes.checks.calls, wantCheck) {
		t.Errorf("check starts = %+v, want the candidate's step %+v", w.fakes.checks.calls, wantCheck)
	}
}

// TestReleaseKindsGenericLegacyOtherKeepsSteps: a step stored before sources were kept, under a kind the engine still
// carries out, keeps its steps even when the candidate's project file holds others. The first check runs the stored
// argv.
func TestReleaseKindsGenericLegacyOtherKeepsSteps(t *testing.T) {
	t.Parallel()
	stored := sourceCommand("stored")
	w := newSourceWorld(t, projectFile(sourceCommand("base")), projectFile(sourceCommand("candidate")))
	w.createEpic(runEpic, store.PhaseClean, stored)
	w.pass()

	candidate := runAt(t, w.s, releaseNodePath).Revision
	wantSteps := []store.EpicReleaseStep{stored}
	if got := w.flowOf(runEpic).Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
		t.Errorf("release steps = %+v, want the stored %+v kept", got, wantSteps)
	}
	wantCheck := []store.NodeCheck{sourceCheck(w, 1, stored, candidate)}
	if !reflect.DeepEqual(w.fakes.checks.calls, wantCheck) {
		t.Errorf("check starts = %+v, want the stored step %+v", w.fakes.checks.calls, wantCheck)
	}
}

// TestReleaseKindsGenericContractRemovedKindStops: a contract's step under a kind the engine no longer carries out is
// refused at its start. The release records its first step failed with the refusal, and it stops there, without a
// check.
func TestReleaseKindsGenericContractRemovedKindStops(t *testing.T) {
	t.Parallel()
	w := newSourceWorld(t, "", "")
	w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceContract, removedStep("pin-flake"))...)
	w.pass()
	w.pass()

	run := runAt(t, w.s, releaseNodePath)
	flow := w.flowOf(runEpic)
	want := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 1, Attempt: run.Attempt, Step: removedStep("pin-flake").Step,
		Start: run.Revision, Reason: sourceStoredRefusal, At: runClock(),
	}
	if got := releaseRunsOf(flow.Releases, store.ReleasePartStep); !reflect.DeepEqual(got, []store.ReleaseRun{want}) {
		t.Errorf("step runs = %+v, want the one step refused: %+v", got, want)
	}
	if flow.Epic.Phase != store.PhaseStopped {
		t.Errorf("epic phase = %q, want stopped at the refused step", flow.Epic.Phase)
	}
	if len(w.fakes.checks.calls) != 0 {
		t.Errorf("check starts = %+v, want none for a refused step", w.fakes.checks.calls)
	}
}

// TestReleaseKindsGenericCandidateRemovedKindStops: a candidate whose project file names a kind the engine no longer
// carries out refuses the release at the candidate. The release stops for the planner with the file's refusal, and the
// steps stored stay as they were, with no check started.
func TestReleaseKindsGenericCandidateRemovedKindStops(t *testing.T) {
	t.Parallel()
	stored := sourceCommand("stored")
	w := newSourceWorld(t, projectFile(stored), projectFile(removedStep("update")))
	w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, stored)...)
	w.pass()
	w.pass()

	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != store.PhaseStopped || flow.Epic.ParkClass != store.ParkClassReleaseStep ||
		flow.Epic.Parked != sourceFileRefusal {
		t.Errorf("epic phase %q class %q parked %q, want stopped at a release step with the file's refusal",
			flow.Epic.Phase, flow.Epic.ParkClass, flow.Epic.Parked)
	}
	wantSteps := withSource(store.ReleaseSourceProject, stored)
	if got := flow.Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
		t.Errorf("release steps = %+v, want the stored %+v kept", got, wantSteps)
	}
	if got := releaseRunsOf(flow.Releases, store.ReleasePartCandidate); len(got) != 0 {
		t.Errorf("candidate runs = %+v, want none recorded for a refused candidate", got)
	}
	if len(w.fakes.checks.calls) != 0 {
		t.Errorf("check starts = %+v, want none for a refused candidate", w.fakes.checks.calls)
	}
}

// TestReleaseKindsGenericEngineSwapCarriesOn: a release whose earlier steps ran under the engine before the change
// carries on by the candidate's steps from its position. Steps 1 to 4 passed under the removed kinds the stored steps
// held, and step 5 starts as the candidate's command step, with its argv. Steps 1 to 4 stay met at their positions.
func TestReleaseKindsGenericEngineSwapCarriesOn(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		sourceCommand("one"), sourceCommand("two"), sourceCommand("three"), sourceCommand("four"),
		sourceCommand("five"),
	}
	w := newSourceWorld(t, "", projectFile(steps...))
	w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, steps...)...)
	w.pass()
	run := runAt(t, w.s, releaseNodePath)

	// The engine before the change stored steps 3 and 4 under the kinds it no longer carries out, and its step 5 with
	// an argv of its own. Steps 1 to 4 passed at the candidate under that engine.
	before := []store.EpicReleaseStep{
		steps[0], steps[1], removedStep("pin-flake"), removedStep("update"), sourceCommand("five-before"),
	}
	ctx := w.t.Context()
	if err := w.s.ReplaceReleaseSteps(ctx, runEpic, before, releaseThen); err != nil {
		t.Fatalf("ReplaceReleaseSteps: %v", err)
	}
	met := make([]store.ReleaseRun, 0, 4)
	for position := range int64(4) {
		passed := store.ReleaseRun{
			Part: store.ReleasePartStep, Position: position + 1, Attempt: run.Attempt, Step: before[position].Step,
			Start: run.Revision, Head: run.Revision, End: releaseDone, Passed: true, At: runClock(),
		}
		if err := w.s.RecordRelease(ctx, runEpic, passed); err != nil {
			t.Fatalf("RecordRelease step %d: %v", position+1, err)
		}
		met = append(met, passed)
	}
	w.pass()

	flow := w.flowOf(runEpic)
	if got := releaseRunsOf(flow.Releases, store.ReleasePartStep); !reflect.DeepEqual(got, met) {
		t.Errorf("step runs = %+v, want steps 1 to 4 still met as %+v", got, met)
	}
	wantCheck := sourceCheck(w, 5, steps[4], run.Revision)
	if len(w.fakes.checks.calls) != 2 || !reflect.DeepEqual(w.fakes.checks.calls[1], wantCheck) {
		t.Errorf("check starts = %+v, want step 5 started as the candidate's %+v", w.fakes.checks.calls, wantCheck)
	}
	wantSteps := withSource(store.ReleaseSourceProject, steps...)
	if got := flow.Epic.ReleaseSteps; !reflect.DeepEqual(got, wantSteps) {
		t.Errorf("release steps = %+v, want the candidate's %+v", got, wantSteps)
	}
}

// unreadHosts is the hosts of a release whose epic's host cannot answer a git call, as a host whose build is older than
// the controller's cannot answer the controller's host work during the release that updates it. The controller's own
// host, skewController, answers every call.
type unreadHosts struct{}

// Host returns the controller's own host as a Local, and any other name as a Local whose git calls fail.
func (unreadHosts) Host(name string) (hostexec.Host, error) {
	if name == skewController {
		return hostexec.NewLocal(), nil
	}
	return unreadHost{Local: hostexec.NewLocal()}, nil
}

// unreadHost is a Local whose git calls fail.
type unreadHost struct {
	*hostexec.Local
}

// Git fails with a host that cannot carry the call out.
func (unreadHost) Git(context.Context, hostexec.GitCall) ([]byte, error) {
	return nil, errors.New("this build cannot carry out work h1")
}

// TestReleaseStepStartKeepsStoredStepsWhenTheHostCannotRead: a release whose candidate's steps were read when the
// candidate was recorded goes on by those stored steps when a step's start cannot read them again on the epic's host, as
// a release that updates its controller before its hosts meets at its hosts step. Step 5 does not run on the
// controller, so its start reads on the epic's host alone, though the controller answers; the release goes on by the
// stored steps, nothing stops it, and the runner logs why it kept them.
func TestReleaseStepStartKeepsStoredStepsWhenTheHostCannotRead(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		sourceCommand("one"), sourceCommand("two"), sourceCommand("three"), sourceCommand("four"),
		sourceCommand("five"),
	}
	w := newSourceWorld(t, "", projectFile(steps...))
	w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, steps...)...)
	w.pass()
	run := runAt(t, w.s, releaseNodePath)

	ctx := w.t.Context()
	for position := range int64(4) {
		passed := store.ReleaseRun{
			Part: store.ReleasePartStep, Position: position + 1, Attempt: run.Attempt, Step: steps[position].Step,
			Start: run.Revision, Head: run.Revision, End: releaseDone, Passed: true, At: runClock(),
		}
		if err := w.s.RecordRelease(ctx, runEpic, passed); err != nil {
			t.Fatalf("RecordRelease step %d: %v", position+1, err)
		}
	}
	w.runner.hosts = unreadHosts{}
	w.runner.controller = skewController
	w.pass()

	flow := w.flowOf(runEpic)
	if flow.Epic.Phase == store.PhaseStopped {
		t.Fatalf("release stopped, want it to go on by its stored steps")
	}
	wantCheck := sourceCheck(w, 5, steps[4], run.Revision)
	if len(w.fakes.checks.calls) != 2 || !reflect.DeepEqual(w.fakes.checks.calls[1], wantCheck) {
		t.Errorf("check starts = %+v, want step 5 started as the stored %+v", w.fakes.checks.calls, wantCheck)
	}
	if !strings.Contains(w.logs.String(), "release goes on by its stored steps") {
		t.Errorf("logs = %q, want the line naming why the release kept its stored steps", w.logs.String())
	}
}
