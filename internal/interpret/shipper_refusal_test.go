package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperReopensDeniedOrDisplacedPush(t *testing.T) {
	for _, reason := range []string{"denied", "lost", "lease"} {
		t.Run(reason, func(t *testing.T) {
			w, origin, first, second := shippingPair(t)
			head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
			w.pass()
			push := w.fakes.checks.calls[2]
			switch reason {
			case "denied":
				execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", releaseSecondEpic)
				_, err := w.runner.releaseLaunch(t.Context(), push)
				if err == nil {
					t.Fatal("held peer allowed launch")
				}
				endCheckWith(t, w.s, push.ID, store.NodeCheckEnd{NotRun: err.Error()})
			case "lost":
				mergeOriginCommit(t, origin, "neighbor.txt")
				endCheckWith(t, w.s, push.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
			case "lease":
				mergeOriginCommit(t, origin, "neighbor.txt")
				carryPush(t, w, 2, head, 1)
			}
			w.pass()
			if f := w.flowOf(
				runEpic,
			); f.Epic.Phase != store.PhaseReleasing || len(w.fakes.steps.calls) != 2 || len(w.fakes.checks.calls) != 3 ||
				len(releaseRunsOf(f.Releases, store.ReleasePartStep)) != 0 {
				t.Fatalf(
					"want fresh choice without crediting the push, got phase %s and %d starts: %s",
					f.Epic.Phase,
					len(w.fakes.steps.calls),
					w.logs,
				)
			}
		})
	}
}
