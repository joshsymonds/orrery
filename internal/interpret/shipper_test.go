package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperWaitBeforeCandidate(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	log := w.pass()
	for _, id := range []string{runEpic, releaseSecondEpic} {
		flow := w.flowOf(id)
		if len(releaseRunsOf(flow.Releases, store.ReleasePartCandidate)) != 0 || flow.Runs[0].Result != "" {
			t.Fatalf("%s prepared before selection: %+v %s", id, flow.Releases, log)
		}
	}
	calls := w.fakes.steps.calls
	if len(calls) != 1 || !calls[0].ReadOnly || !strings.Contains(calls[0].Prompt, releaseSecondEpic) || !strings.Contains(calls[0].Prompt, runEpic) {
		t.Fatalf("want one Shipper decision, got %+v %s", calls, log)
	}
	w.endStep(calls[0].ID, "done", "done", map[string]any{"status": "done", "members": []string{}, "reason": "await interface", "reconsider": runClock().Unix() + 600})
	w.pass()
	w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatal("reopened a wait without an event")
	}
}
