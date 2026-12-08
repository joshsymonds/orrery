package interpret

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkRequirement returns the Requirement R1 the after-release tests check, whose item is marked after_release when marked
// is set and not otherwise.
func checkRequirement(marked bool) store.EpicRequirement {
	return store.EpicRequirement{ID: "R1", Text: "the release ships", Item: evidence.Item{
		Capture: []string{"scripts/check"}, Limit: 60, Artifacts: []string{}, Supplied: []string{},
		Conclusion: "the release ships", Judge: "a judge", AfterRelease: marked,
	}}
}

// newCheckWorld returns a replan world whose clean epic runs replanFlow with one judged release step, its plan ended, and
// R1 marked after_release or not. Its Ending is the store, so an ending writes the epic's phase and landing as the store
// does.
func newCheckWorld(t *testing.T, marked bool) replanWorld {
	t.Helper()
	w := newReleaseWorld(t, nil)
	w.runner.ending = w.s
	plans := &fakePlanner{known: []string{runEpic}}
	w.runner.planner = plans
	w.requirements = []store.EpicRequirement{checkRequirement(marked)}
	base := nodeGit(t, w.repo, "rev-parse", "main")
	mergeRemote(t, w.repo)
	tip := nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpicOn(replanFlow, base, runEpic, store.PhaseClean, tagStep())
	plan := store.NodeRun{Path: "plan", ID: store.NodeRunID(runEpic, "plan", 0, "start"), Node: "plan", Kind: kindPlan}
	if err := w.s.StartNodes(t.Context(), runEpic, []store.NodeRun{plan}, nil, runClock()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := w.s.EndNodes(t.Context(), runEpic, []store.NodeEnd{{Path: "plan", Outcome: "complete"}}, runClock()); err != nil {
		t.Fatalf("EndNodes: %v", err)
	}
	return replanWorld{conflictWorld: conflictWorld{releaseWorld: w, tip: tip}, planner: plans}
}

// afterReleaseCheckID returns the id of the after-release check of requirement at the release run's current attempt, as
// the executor derives it.
func (w replanWorld) afterReleaseCheckID(requirement string) string {
	w.t.Helper()
	run := runAt(w.t, w.s, releaseNodePath)
	return store.NodeWorkID(run.ID, run.Attempt, "after release "+requirement)
}

// judgeReleased ends the release judge as its step does, which holds the release and leaves nothing uncovered, and passes.
func (w replanWorld) judgeReleased() {
	w.t.Helper()
	w.endStep(w.judgeID(), "done", "done", map[string]any{
		"status": "done", "released": true, "uncovered": []string{},
	})
	w.pass()
}

// judgeReleasedWithCheck carries the release of w to its after-release check: the step is finished, the judge passes, and
// the pass starts the check of R1. It returns the candidate the check runs at.
func (w replanWorld) judgeReleasedWithCheck() string {
	w.t.Helper()
	w.pass()
	w.finishStep(1, "tagged main")
	w.pass()
	w.judgeReleased()
	return w.started(w.stepID(1)).Revision
}

// endCheckRun ends the evidence run id as its capture and judge do: the capture is taken, and the judge rules verdict for
// reason, passing or not.
func (w replanWorld) endCheckRun(id string, verdict store.EvidenceVerdict) {
	w.t.Helper()
	if err := w.s.RecordEvidenceCapture(w.t.Context(), id, store.EvidenceCapture{At: runClock()}); err != nil {
		w.t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
	if err := w.s.RecordEvidenceVerdict(w.t.Context(), id, verdict); err != nil {
		w.t.Fatalf("RecordEvidenceVerdict %s: %v", id, err)
	}
}

// TestAfterReleaseCheckHoldsEndsReleased: a judged release with a marked Requirement does not end when its judge passes.
// The pass that the judge's pass leaves starts the Requirement's check at the released commit, and writes the epic's
// landing at once, while the epic stays releasing. The epic ends released only once the check's evidence run holds, and
// its record keeps that run as the evidence.
func TestAfterReleaseCheckHoldsEndsReleased(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	candidate := w.judgeReleasedWithCheck()

	checkID := w.afterReleaseCheckID("R1")
	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != store.PhaseReleasing {
		t.Fatalf("epic phase = %q, want releasing while its check runs", flow.Epic.Phase)
	}
	if !flow.Epic.Landing.Equal(runClock()) {
		t.Errorf("landing = %v, want the time the steps ended, %v", flow.Epic.Landing, runClock())
	}
	want := evidenceCall{id: checkID, epic: runEpic, item: "R1", revision: candidate, phase: evidence.PhaseGreen,
		retried: true}
	if !reflect.DeepEqual(w.fakes.evidence.calls, []evidenceCall{want}) {
		t.Fatalf("evidence calls = %+v, want the check %+v", w.fakes.evidence.calls, want)
	}

	w.pass()
	if len(w.fakes.evidence.calls) != 1 || w.flowOf(runEpic).Epic.Phase != store.PhaseReleasing {
		t.Fatalf("while the check runs: calls %d, want 1, and the epic still releasing", len(w.fakes.evidence.calls))
	}

	nodeEndEvidence(t, w.s, checkID)
	w.pass()
	flow = w.flowOf(runEpic)
	if flow.Epic.Phase != phaseReleased {
		t.Fatalf("epic phase = %q, want released once the check holds", flow.Epic.Phase)
	}
	records := releaseRunsOf(flow.Releases, store.ReleasePartAfterRelease)
	if len(records) != 1 || !records[0].Passed || records[0].Evidence != checkID || records[0].Head != candidate {
		t.Errorf("after-release records = %+v, want one passed record of %s at %s", records, checkID, candidate)
	}
}

// TestAfterReleaseCheckFailsStops: a check whose evidence run does not hold stops the release with the judge's findings as
// its reason, which wakes the planner as any release stop does. The epic does not end released.
func TestAfterReleaseCheckFailsStops(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()

	const finding = "R1 is not in the tag"
	w.endCheckRun(w.afterReleaseCheckID("R1"), store.EvidenceVerdict{
		Verdict: evidence.VerdictFails, Reason: finding, Passed: false, At: runClock(),
	})
	w.pass()

	reason := w.requireStopped(finding, 0)
	if !strings.Contains(reason, "after-release check of R1") {
		t.Errorf("stop reason = %q, want it to name the after-release check of R1", reason)
	}
	if phase := w.flowOf(runEpic).Epic.Phase; phase == phaseReleased {
		t.Errorf("epic phase = %q, want it not released", phase)
	}
}

// TestAfterReleaseCheckRunsAgainAfterFix: a check that failed stops the release, and the release that runs again after
// the planner's fix checks the Requirement afresh at its new attempt, with a new evidence run. The run that failed stays
// listed, and the fresh run's holding ends the release released.
func TestAfterReleaseCheckRunsAgainAfterFix(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()
	first := w.afterReleaseCheckID("R1")
	w.endCheckRun(first, store.EvidenceVerdict{
		Verdict: evidence.VerdictFails, Reason: "R1 is not in the tag", Passed: false, At: runClock(),
	})
	w.pass()
	w.requireStopped("R1 is not in the tag", 0)

	w.replanFromStop()
	w.pass()
	w.finishStep(1, "tagged main after the fix")
	w.pass()
	w.judgeReleased()

	second := w.afterReleaseCheckID("R1")
	if second == first {
		t.Fatalf("check id after the fix = %s, want a new run of the check", second)
	}
	if got := len(w.fakes.evidence.calls); got != 2 || w.fakes.evidence.calls[1].id != second {
		t.Fatalf("evidence calls = %+v, want the fresh check started after the fix", w.fakes.evidence.calls)
	}
	if _, err := w.s.EvidenceRun(t.Context(), first); err != nil {
		t.Errorf("failed run %s is no longer listed: %v", first, err)
	}

	nodeEndEvidence(t, w.s, second)
	w.pass()
	if phase := w.flowOf(runEpic).Epic.Phase; phase != phaseReleased {
		t.Fatalf("epic phase = %q, want released once the fresh check holds", phase)
	}
}

// TestAfterReleaseCheckUnmarkedEndsAsToday: a Requirement that is not marked after_release starts no check, so a judged
// release ends released at the pass its judge passes, as it did before the checks existed.
func TestAfterReleaseCheckUnmarkedEndsAsToday(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, false)
	w.judgeReleasedWithCheck()

	if calls := w.fakes.evidence.calls; len(calls) != 0 {
		t.Errorf("evidence calls = %+v, want none for an unmarked Requirement", calls)
	}
	if phase := w.flowOf(runEpic).Epic.Phase; phase != phaseReleased {
		t.Errorf("epic phase = %q, want released at the pass the judge passed", phase)
	}
}

// refusingItemEvidence is the evidence service of a world that refuses every run it is asked for, as it refuses a revision
// that does not resolve.
type refusingItemEvidence struct {
	*fakeEvidence
}

// RunItem refuses the run for good, and stores nothing.
func (refusingItemEvidence) RunItem(
	context.Context, string, string, string, string, string, bool,
) (store.EvidenceRun, error) {
	return store.EvidenceRun{}, fmt.Errorf("%w: revision does not resolve", enginehost.ErrEvidenceRefused)
}

// TestAfterReleaseCheckRefusedStops: a check the evidence service refuses for good does not wait forever on a run that
// will never exist. It is recorded as a failed check, and the release stops with the refusal as its reason.
func TestAfterReleaseCheckRefusedStops(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.runner.evidence = refusingItemEvidence{w.fakes.evidence}
	w.judgeReleasedWithCheck()

	w.requireStopped("the after-release check of R1 did not start", 0)
	records := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartAfterRelease)
	if len(records) != 1 || records[0].Passed || records[0].Evidence != "" {
		t.Errorf("after-release records = %+v, want one failed record with no evidence run", records)
	}
}
