package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// verifyingReason is the judge's reason the verifying tests give an after-release check that cannot be told yet: the
// running system has not yet done what the check reads.
const verifyingReason = "the running system has not yet pushed the tag the check reads"

// undeterminedVerdict is the verdict of an after-release check's evidence run whose judge rules it cannot be told yet.
func undeterminedVerdict() store.EvidenceVerdict {
	return store.EvidenceVerdict{
		Verdict: evidence.VerdictUndetermined, Reason: verifyingReason, Passed: false, At: runClock(),
	}
}

// verifyCheck ends the after-release check of w undetermined and passes, so the judged release of w verifies.
func (w replanWorld) verifyCheck() {
	w.t.Helper()
	w.endCheckRun(w.afterReleaseCheckID(), undeterminedVerdict())
	w.pass()
}

// resumeOwner resumes the verifying release of w as the owner's ReleaseEpic does.
func (w replanWorld) resumeOwner() {
	w.t.Helper()
	if err := w.s.ReleaseEpic(w.t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		w.t.Fatalf("ReleaseEpic: %v", err)
	}
}

// resumePlanner carries out the planner's resume_release of the verifying release of w.
func (w replanWorld) resumePlanner() {
	w.t.Helper()
	w.carryTurn(w.plannerTurn(nil, store.EpicActionInput{
		Kind: store.ActionResumeRelease, Reason: "the tag can be read now",
	}))
}

// TestAfterReleaseVerifyingUndetermined: an after-release check its judge rules undetermined leaves the judged release
// verifying, not stopped. The epic parks nothing, its release run keeps running, and its record keeps the judge's reason
// and the undetermined end. The planner is woken with the reason in a verifying trigger, and no further check starts.
func TestAfterReleaseVerifyingUndetermined(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()
	w.verifyCheck()

	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != store.PhaseVerifying {
		t.Fatalf("epic phase = %q, want verifying while its check is undetermined", flow.Epic.Phase)
	}
	if flow.Epic.Parked != "" {
		t.Errorf("parked = %q, want no park: a verifying release is not a stop", flow.Epic.Parked)
	}
	if run := runAt(t, w.s, releaseNodePath); run.State != store.NodeRunning {
		t.Errorf("release run state = %q, want running while the epic verifies", run.State)
	}
	records := releaseRunsOf(flow.Releases, store.ReleasePartAfterRelease)
	if len(records) != 1 || records[0].Passed || records[0].End != store.ReleaseEndUndetermined ||
		!strings.Contains(records[0].Reason, verifyingReason) {
		t.Errorf("after-release records = %+v, want one unpassed record ended undetermined with the judge's reason",
			records)
	}
	causes := triggerCauses(t, w.s, "verifying:")
	if len(causes) != 1 || !strings.Contains(causes[0], verifyingReason) {
		t.Errorf("verifying triggers = %q, want one whose cause carries the judge's reason", causes)
	}

	w.pass()
	if calls := len(w.fakes.evidence.calls); calls != 1 {
		t.Errorf("evidence calls = %d, want the one undetermined check only: a verifying epic starts no check", calls)
	}
}

// TestAfterReleaseVerifyingResumeReadsAgain: resume_release of a verifying release reads its checks again. The planner's
// resume runs the release at its next attempt, its judge runs again, and the check starts a new evidence run at that
// attempt, which ends the release released once it holds. The undetermined read stays recorded beside it.
func TestAfterReleaseVerifyingResumeReadsAgain(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()
	first := w.afterReleaseCheckID()
	w.verifyCheck()

	w.resumePlanner()
	w.pass()
	if phase := w.flowOf(runEpic).Epic.Phase; phase != store.PhaseReleasing {
		t.Fatalf("epic phase = %q after resume_release, want releasing", phase)
	}
	if run := runAt(t, w.s, releaseNodePath); run.State != store.NodeRunning || run.Attempt != 1 {
		t.Fatalf("release run = %+v after resume_release, want running at attempt 1", run)
	}

	w.judgeReleased()
	second := w.afterReleaseCheckID()
	if second == first {
		t.Fatalf("check id = %s after the resume, want a new run of the check", second)
	}
	if calls := w.fakes.evidence.calls; len(calls) != 2 || calls[1].id != second || calls[1].item != "R1" {
		t.Fatalf("evidence calls = %+v, want the check of R1 read again at attempt 1", calls)
	}

	nodeEndEvidence(t, w.s, second)
	w.pass()
	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != phaseReleased {
		t.Fatalf("epic phase = %q, want released once the fresh check holds", flow.Epic.Phase)
	}
	records := releaseRunsOf(flow.Releases, store.ReleasePartAfterRelease)
	if len(records) != 2 || records[0].Passed || records[0].End != store.ReleaseEndUndetermined || !records[1].Passed {
		t.Errorf("after-release records = %+v, want the undetermined read, then the passed one", records)
	}
}

// TestAfterReleaseVerifyingFailThenFixHolds: a verifying release whose resumed check fails stops like any failed check,
// with the judge's findings as its reason. The fix that follows runs the release again, and the epic ends released only
// once its check holds, so a failed read does not end the verifying.
func TestAfterReleaseVerifyingFailThenFixHolds(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()
	w.verifyCheck()
	w.resumeOwner()
	w.pass()
	w.judgeReleased()

	const finding = "R1 is not in the tag"
	w.endCheckRun(w.afterReleaseCheckID(), store.EvidenceVerdict{
		Verdict: evidence.VerdictFails, Reason: finding, Passed: false, At: runClock(),
	})
	w.pass()
	if reason := w.requireStopped(finding, 1); !strings.Contains(reason, "after-release check of R1") {
		t.Errorf("stop reason = %q, want it to name the after-release check of R1", reason)
	}

	w.replanFromStop()
	w.pass()
	w.finishStep(1, "tagged main after the fix")
	w.pass()
	w.judgeReleased()
	nodeEndEvidence(t, w.s, w.afterReleaseCheckID())
	w.pass()
	if phase := w.flowOf(runEpic).Epic.Phase; phase != phaseReleased {
		t.Fatalf("epic phase = %q, want released once the fix's check holds", phase)
	}
}

// TestAfterReleaseVerifyingCountsAsReleased: a landed verifying epic counts as released for a wait's epic condition, and
// for a predecessor that ships. It is not live, so the stall check reads it as waiting on the engine's next read, not as
// stalled. The landing stands while it verifies.
func TestAfterReleaseVerifyingCountsAsReleased(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.judgeReleasedWithCheck()
	w.verifyCheck()

	flow := w.flowOf(runEpic)
	phase := flow.Epic.Phase
	if phase != store.PhaseVerifying {
		t.Fatalf("epic phase = %q, want verifying", phase)
	}
	if flow.Epic.Landing.IsZero() {
		t.Errorf("landing = %v, want the epic landed while it verifies", flow.Epic.Landing)
	}
	if !waitHolds(phase) {
		t.Errorf("waitHolds(%s) = false, want an epic condition on a landed verifying epic to hold", phase)
	}
	if !store.ShippedPhase(phase) {
		t.Errorf("ShippedPhase(%s) = false, want a predecessor that is verifying to count as shipped", phase)
	}
	if store.LivePhase(phase) {
		t.Errorf("LivePhase(%s) = true, want a verifying epic not live, so no stall is read in it", phase)
	}
}
