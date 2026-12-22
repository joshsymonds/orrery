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
	return w, origin, map[string]string{runEpic: second, releaseSecondEpic: first}
}

// Which gate ends first is chance. A refusal waits for the peer's verdict on
// the same commit and stops only its own Change when the peer's gates pass.
func TestGroupFailureWaitsForPeerVerdict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		exit  int
		phase string
	}{{"peer refuses", 1, store.PhaseReleasing}, {"peer passes", 0, store.PhaseStopped}} {
		t.Run(tc.name, func(t *testing.T) {
			w, _, _ := launchGroupGates(t)
			first, second := w.fakes.checks.calls[0], w.fakes.checks.calls[1]
			w.endCheck(first.ID, 1, "", interactionFailure)
			w.pass()
			if f := w.flowOf(first.Epic); f.Epic.Phase != store.PhaseReleasing || len(w.fakes.steps.calls) != 1 {
				t.Fatalf("settled before the peer's verdict: %s %s", f.Epic.Phase, f.Epic.Parked)
			}
			w.endCheck(second.ID, tc.exit, "", interactionFailure)
			w.pass()
			if f := w.flowOf(first.Epic); f.Epic.Phase != tc.phase {
				t.Fatalf("refused Change is %s, want %s: %s", f.Epic.Phase, tc.phase, f.Epic.Parked)
			}
			if calls := w.fakes.steps.calls; len(calls) != 2 || calls[1].Role != "shipper" {
				t.Fatalf("no fresh Shipper judgment: %s", w.logs)
			}
		})
	}
}

// The interaction belongs to neither contribution. Both gates refuse the
// same commit, so the Shipper has to see the failure and choose again.
func TestGroupFailureReturnsToShipper(t *testing.T) {
	w, origin, tips := launchGroupGates(t)
	before := nodeGit(t, origin, "rev-parse", "main")
	combined := w.fakes.checks.calls[0].Revision
	for _, c := range slices.Clone(w.fakes.checks.calls) {
		w.endCheck(c.ID, 1, "", strings.Repeat("irrelevant", 3000)+"\n"+interactionFailure)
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
	if strings.Count(calls[1].Prompt, interactionFailure) != 1 ||
		strings.Contains(calls[1].Prompt, strings.Repeat("irrelevant", 500)) {
		t.Error("Shipper received duplicate or unbounded command output")
	}
	for id := range tips {
		d, err := store.LastShipping(w.flowOf(id).Releases)
		if err != nil || strings.Count(d.Reason, interactionFailure) != 1 ||
			strings.Contains(d.Reason, strings.Repeat("irrelevant", 500)) {
			t.Error("duplicate or unbounded logs in shipping queue")
		}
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

// The merge step and Git revision survive a change in Director. Receipts
// issued to the old Director cannot be presented as a current refusal.
func TestGroupFailureObsoleteAgreement(t *testing.T) {
	w, _, _ := launchGroupGates(t)
	for _, c := range w.fakes.checks.calls {
		w.endCheck(c.ID, 1, "", interactionFailure)
	}
	ledger, ok := w.runner.proofStages.StageService.(shippingLedger)
	if !ok {
		t.Fatal("missing shipping ledger")
	}
	ledger.spec.Actor = "successor"
	w.pass()
	for _, c := range w.fakes.steps.calls[1:] {
		if c.Role == "shipper" && strings.Contains(c.Prompt, interactionFailure) {
			t.Fatal("previous Director's receipts reported as a fresh group refusal")
		}
	}
	if len(w.fakes.checks.calls) != 2 {
		t.Fatal("stale receipts triggered replacement gates")
	}
}

// Restart after the first refusal. The startup pass must recover that
// Change's interest in the second gate without another selection or tick.
func TestGroupFailureRestartWake(t *testing.T) {
	w, _, _ := launchGroupGates(t)
	first, peer := w.fakes.checks.calls[0], w.fakes.checks.calls[1]
	w.endCheck(first.ID, 1, "", interactionFailure)
	w.pass()
	cfg := nodeConfig(w.s, w.fakes)
	cfg.Ending, cfg.StateDir, cfg.Getenv = w.s, w.state, releaseRoles(t)
	fresh := New(cfg)
	fresh.proofStages, fresh.steps, fresh.logger = w.runner.proofStages, w.ordered, w.runner.logger
	w.fakes.steps.wake = fresh.Wake
	fresh.passDrives(t.Context())
	drain := func() {
		for range settlePasses {
			woken := fresh.takeWoken()
			if len(woken) == 0 {
				return
			}
			fresh.passEpics(t.Context(), fresh.openWoken(t.Context(), woken))
			waitDrives(fresh)
		}
		t.Fatal("peer wakes never settled")
	}
	drain()
	w.endCheck(peer.ID, 0, "passed", "")
	open := fresh.openWoken(t.Context(), []string{peer.Epic})
	if !slices.ContainsFunc(open, func(e store.ChangeRow) bool { return e.ID == first.Epic }) {
		t.Fatalf("wait for %s's verdict did not survive restart: %s", peer.Epic, w.logs)
	}
	fresh.Wake([]string{peer.Epic})
	drain()
	if w.flowOf(first.Epic).Epic.Phase != store.PhaseStopped {
		t.Fatalf("did not isolate failed Change after peer passed: %s", w.logs)
	}
}

// A pause after a pass cannot turn a single refusal into a joint failure.
func TestGroupFailureAfterPassingPeerPaused(t *testing.T) {
	w, _, _, failed := partialShipment(t)
	if err := w.s.PauseEpic(t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	w.endCheck(failed.ID, 1, "", interactionFailure)
	w.pass()
	if !w.flowOf(runEpic).Epic.Paused || w.flowOf(failed.Epic).Epic.Phase != store.PhaseStopped {
		t.Fatalf("did not preserve the peer's hold and isolate the refusal: %s", w.logs)
	}
}
