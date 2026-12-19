package interpret

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperInstructionReconsidersWait(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 {
		t.Fatalf("initial decisions %d", len(calls))
	}
	w.endStep(calls[0].ID, "done", "done", map[string]any{"status": "done", "members": []string{}, "reason": "await review", "reconsider": runClock().Unix() + 600})
	w.pass()
	w.pass()
	if err := w.s.SetShippingInstruction(t.Context(), releaseSecondEpic, "expedite", time.Time{}, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	w.pass()
	calls = w.fakes.steps.calls
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, "expedite") || !calls[1].ReadOnly {
		t.Fatalf("want one fresh read-only decision including the direction, got %d calls", len(calls))
	}
}

func TestShipperDoesNotReplaySupersededInstructions(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	for _, id := range []string{runEpic, releaseSecondEpic} {
		for _, text := range []string{"obsolete direction", "group these"} {
			if err := w.s.SetShippingInstruction(t.Context(), id, text, time.Time{}, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 || strings.Contains(calls[0].Prompt, "obsolete direction") || strings.Count(calls[0].Prompt, "group these") != 2 {
		t.Fatal("Shipper should receive exactly one active instruction per contribution")
	}
}
