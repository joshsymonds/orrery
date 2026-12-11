package interpret

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestReleaseStepLostAtRestartReruns: a kind step whose check was lost at a restart is started again under the id of its
// rerun, at the revision the first check ran at. No release run is recorded for the loss, so the step is not failed.
func TestReleaseStepLostAtRestartReruns(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep(), tagKindStep())
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	if len(w.fakes.checks.calls) != 1 {
		t.Fatalf("check starts = %+v, want the first step's check", w.fakes.checks.calls)
	}

	lost := store.NodeCheckEnd{NotRun: store.LostAtRestart}
	if err := w.s.EndNodeCheck(w.t.Context(), w.stepID(1), lost, runClock()); err != nil {
		w.t.Fatalf("end check %s as lost at a restart: %v", w.stepID(1), err)
	}
	w.pass()

	rerun := workID(t, w.s, releaseNodePath, "release 1 rerun")
	if len(w.fakes.checks.calls) != 2 {
		t.Fatalf("check starts = %+v, want the first check and its rerun", w.fakes.checks.calls)
	}
	got := w.fakes.checks.calls[1]
	if got.ID != rerun || got.Revision != candidate {
		t.Errorf("rerun check = %s at %s, want %s at %s", got.ID, got.Revision, rerun, candidate)
	}
	want := w.fakes.checks.calls[0]
	want.ID = rerun
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rerun check = %+v, want the first check's command under the rerun's id %+v", got, want)
	}
	if runs := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep); len(runs) != 0 {
		t.Errorf("step runs = %+v, want none recorded for a check lost at a restart", runs)
	}
}
