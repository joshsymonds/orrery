package interpret

import (
	"path/filepath"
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

// TestAfterReleaseLandingNotMovedByLaterRelease: an epic lands when its first release ends done. A later release of the
// same epic, which ends released at a later time, leaves that landing where it is: the phase moves on, the landing does
// not. The later release is started by putting the epic back in releasing, since an owner's release of a released epic
// is refused, and then ending it as its release does.
func TestAfterReleaseLandingNotMovedByLaterRelease(t *testing.T) {
	t.Parallel()
	w := newLandingWorld(t, filepath.Join(t.TempDir(), "no-repository"))
	w.createEpic(runEpic, store.PhaseClean)
	w.pass()
	if landed := w.flowOf(runEpic).Epic.Landing; !landed.Equal(runClock()) {
		t.Fatalf("landing after the first release = %v, want %v", landed, runClock())
	}

	execStoreFile(t, w.path, "UPDATE epics SET phase = $1 WHERE id = $2", store.PhaseReleasing, runEpic)
	epic, err := w.s.Epic(t.Context(), runEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", runEpic, err)
	}
	later := runClock().Add(time.Hour)
	ending := Action{
		Kind: ActWork, Work: kinds.ActEnding, Outcome: phaseReleased, Output: kinds.EndingBody(phaseReleased, nil, nil),
	}
	if err = w.runner.endEpic(t.Context(), epic, ending, later); err != nil {
		t.Fatalf("endEpic of the later release: %v", err)
	}

	after := w.flowOf(runEpic).Epic
	if after.Phase != phaseReleased {
		t.Fatalf("epic phase after the later release = %q, want released", after.Phase)
	}
	if !after.Landing.Equal(runClock()) {
		t.Errorf("landing after the later release = %v, want the first landing, %v", after.Landing, runClock())
	}
}
