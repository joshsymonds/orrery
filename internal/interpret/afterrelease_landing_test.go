package interpret

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// newLandingWorld returns a release world over repo whose runner ends epics through the store itself, so an ending
// writes the epic's phase and its landing as the store does, and the landing reads back through EpicFlow.
func newLandingWorld(t *testing.T, repo string) *releaseWorld {
	t.Helper()
	w := newReleaseWorldIn(t, nil, repo)
	w.runner.ending = w.s
	return w
}

// TestAfterReleaseLandingAtDone: a clean epic with no release steps ends done at once, and its landing is the time it
// ended done. Before the pass the epic has no landing.
func TestAfterReleaseLandingAtDone(t *testing.T) {
	t.Parallel()
	w := newLandingWorld(t, filepath.Join(t.TempDir(), "no-repository"))
	w.createEpic(runEpic, store.PhaseClean)
	if landed := w.flowOf(runEpic).Epic.Landing; !landed.IsZero() {
		t.Fatalf("landing of the clean epic = %v, want none before it ends", landed)
	}
	w.pass()

	epic := w.flowOf(runEpic).Epic
	if epic.Phase != phaseDone {
		t.Fatalf("epic phase = %q, want done", epic.Phase)
	}
	if !epic.Landing.Equal(runClock()) {
		t.Errorf("landing = %v, want the time the epic ended done, %v", epic.Landing, runClock())
	}
}

// TestAfterReleaseLandingAtRelease: an epic whose release runs its one step and then its judge lands when the judge
// passes and the release ends released. Until the judge returns, the epic is releasing and has no landing.
func TestAfterReleaseLandingAtRelease(t *testing.T) {
	t.Parallel()
	w := newLandingWorld(t, mergeRepo(t))
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()
	w.finishStep(1, "tagged main")
	w.pass()
	if epic := w.flowOf(runEpic).Epic; epic.Phase != store.PhaseReleasing || !epic.Landing.IsZero() {
		t.Fatalf("before the judge returns: phase %q and landing %v, want releasing with no landing",
			epic.Phase, epic.Landing)
	}

	w.endStep(w.judgeID(), "done", "done", map[string]any{
		"status": "done", "released": true, "uncovered": []string{},
	})
	w.pass()
	epic := w.flowOf(runEpic).Epic
	if epic.Phase != phaseReleased {
		t.Fatalf("epic phase = %q, want released", epic.Phase)
	}
	if !epic.Landing.Equal(runClock()) {
		t.Errorf("landing = %v, want the time the release ended, %v", epic.Landing, runClock())
	}
}

// A later release must keep the first landing even when it has steps and fresh deployment proof.
func TestAfterReleaseLandingNotMovedByLaterRelease(t *testing.T) {
	t.Parallel()
	w := newLandingWorld(t, mergeRepo(t))
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean)

	// End the step-free release without consuming the workflow node needed for the later release.
	done := Action{
		Kind:    ActWork,
		Work:    kinds.ActEnding,
		Outcome: phaseDone,
		Output:  kinds.EndingBody(phaseDone, nil, nil),
	}
	if err := w.runner.endEpic(t.Context(), w.flowOf(runEpic).Epic, done, runClock()); err != nil {
		t.Fatal(err)
	}
	if first := w.flowOf(runEpic).Epic; first.Phase != phaseDone || !first.Landing.Equal(runClock()) {
		t.Fatalf("first phase %q and landing %v, want done at %v", first.Phase, first.Landing, runClock())
	}

	// The owner cannot reopen a done epic. Reopen just the phase here and let the runner
	// select the candidate, run the step and prove the later release.
	later := runClock().Add(time.Hour)
	w.runner.now = func() time.Time { return later }
	steps := []store.EpicReleaseStep{tagStep()}
	if err := w.s.ReplaceReleaseSteps(t.Context(), runEpic, steps, releaseThen); err != nil {
		t.Fatal(err)
	}
	w.pinRelease(runEpic)
	if err := w.s.EndEpic(t.Context(), runEpic, store.PhaseClean, "", nil, later); err != nil {
		t.Fatal(err)
	}
	if log := w.pass(); log != "" {
		t.Fatal(log)
	}
	w.started(w.stepID(1))
	head := w.finishStep(1, "tagged main")
	w.pass()
	w.endStep(w.judgeID(), "done", "done", map[string]any{
		"status": "done", "released": true, "uncovered": []string{},
	})
	if log := w.pass(); log != "" {
		t.Fatal(log)
	}
	if !slices.ContainsFunc(w.ledger.requests, func(req ReleaseRequest) bool {
		return req.AfterRelease && req.Candidate == head
	}) {
		t.Fatalf("want deployment proof for %s, got %+v", head, w.ledger.requests)
	}

	after := w.flowOf(runEpic).Epic
	if after.Phase != phaseReleased || !after.PhaseAt.Equal(later) {
		t.Fatalf("later phase %q at %v, want released at %v", after.Phase, after.PhaseAt, later)
	}
	if !after.Landing.Equal(runClock()) {
		t.Errorf("landing after the later release = %v, want the first landing, %v", after.Landing, runClock())
	}
}
