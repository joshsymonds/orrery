package interpret

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

const interactionFailure = "FAIL TestInteraction"

func launchGroupGates(t *testing.T) (*releaseWorld, string, map[string]string) {
	t.Helper()
	w, origin, first, second := shippingPair(t)
	chooseShipment(t, w, 0, runEpic, releaseSecondEpic)
	if len(w.fakes.checks.calls) != 2 || w.fakes.checks.calls[0].Revision != w.fakes.checks.calls[1].Revision {
		t.Fatalf("expected one combined commit with a gate per Change: %s", w.logs)
	}
	for _, c := range w.fakes.checks.calls {
		if err := w.s.SetNodeCheckGrant(t.Context(), c.ID, "grant-"+c.ID, "holder-"+c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := w.runner.releaseLaunch(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	return w, origin, map[string]string{runEpic: first, releaseSecondEpic: second}
}

// The interaction belongs to neither contribution. Both gates refuse the
// same commit, so the Shipper has to see the failure and choose again.
func TestGroupFailureReturnsToShipper(t *testing.T) {
	w, origin, tips := launchGroupGates(t)
	before := nodeGit(t, origin, "rev-parse", "main")
	combined := w.fakes.checks.calls[0].Revision
	for _, c := range slices.Clone(w.fakes.checks.calls) {
		w.endCheck(c.ID, 1, "", interactionFailure)
	}
	w.pass()
	for id := range tips {
		f := w.flowOf(id)
		if f.Epic.Phase != store.PhaseReleasing ||
			len(releaseRunsOf(f.Releases, store.ReleasePartCandidate)) != 0 ||
			len(releaseRunsOf(f.Releases, store.ReleasePartStep)) != 0 {
			t.Errorf("%s is %s after a shared failure: %s", id, f.Epic.Phase, f.Epic.Parked)
		}
	}
	calls := w.fakes.steps.calls
	if len(calls) != 2 || calls[1].Role != "shipper" {
		t.Fatalf("no fresh Shipper judgment after the interaction failed, %d starts: %s", len(calls), w.logs)
	}
	for _, fact := range []string{combined, interactionFailure} {
		if !strings.Contains(calls[1].Prompt, fact) {
			t.Errorf("the Shipper is not told %q:\n%s", fact, calls[1].Prompt)
		}
	}
	if got := nodeGit(t, origin, "rev-parse", "main"); got != before {
		t.Fatalf("failed group moved main to %s", got)
	}
	chooseShipment(t, w, 1, releaseSecondEpic)
	carryPush(t, w, 2, tips[releaseSecondEpic], 0)
	if w.flowOf(releaseSecondEpic).Epic.Phase != "released" ||
		nodeGit(t, origin, "rev-parse", "main") != tips[releaseSecondEpic] {
		t.Fatalf("the chosen contribution did not publish alone: %s", w.logs)
	}
}
