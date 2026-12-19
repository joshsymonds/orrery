package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func chooseShipment(t *testing.T, w *releaseWorld, index int, members ...string) {
	t.Helper()
	calls := w.fakes.steps.calls
	if len(calls) != index+1 || calls[index].Role != "shipper" {
		t.Fatalf(
			"expected Shipper call %d, got %d starts, phase %s: %s %s",
			index+1,
			len(calls),
			w.flowOf(runEpic).Epic.Phase,
			w.flowOf(runEpic).Epic.Parked,
			w.logs,
		)
	}
	w.endStep(
		calls[index].ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": members, "reason": "select these reviewed contributions"},
	)
	w.pass()
}

func partialShipment(t *testing.T) (*releaseWorld, string, string, store.NodeCheck) {
	t.Helper()
	w, origin, _, tip := shippingPair(t)
	chooseShipment(t, w, 0, runEpic, releaseSecondEpic)
	if len(w.fakes.checks.calls) != 2 {
		t.Fatalf("missing gates: %s", w.logs)
	}
	var peer store.NodeCheck
	for _, c := range w.fakes.checks.calls {
		if err := w.s.SetNodeCheckGrant(t.Context(), c.ID, "grant-"+c.ID, "holder-"+c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := w.runner.releaseLaunch(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		if c.Epic == runEpic {
			w.endCheck(c.ID, 0, "passed", "")
		} else {
			peer = c
		}
	}
	w.pass()
	if len(releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartCandidate)) != 1 ||
		len(w.fakes.checks.calls) != 2 {
		t.Fatalf("publisher must wait at the combined candidate: %s", w.logs)
	}
	return w, origin, tip, peer
}

func TestShipperIsolatesFailedGate(t *testing.T) {
	w, origin, tip, peer := partialShipment(t)
	w.endCheck(peer.ID, 1, "", "interface conflicts")
	w.pass()
	if f := w.flowOf(releaseSecondEpic); f.Epic.Phase != store.PhaseStopped {
		t.Fatalf("missing gate refusal: %s", f.Epic.Phase)
	}
	chooseShipment(t, w, 1, runEpic)
	carryPush(t, w, 2, tip, 0)
	if w.flowOf(runEpic).Epic.Phase != "released" || nodeGit(t, origin, "rev-parse", "main") != tip ||
		w.flowOf(releaseSecondEpic).Epic.Phase != store.PhaseStopped {
		t.Fatalf("survivor did not publish alone: %s", w.logs)
	}
}

func TestShipperWithdrawsPartialMerge(t *testing.T) {
	w, origin, _, peer := partialShipment(t)
	mergeOriginCommit(t, origin, "neighbor.txt")
	w.pass()
	for _, id := range []string{runEpic, releaseSecondEpic} {
		f := w.flowOf(id)
		d, err := store.LastShipping(f.Releases)
		if err != nil || d.State != store.ShippingReturned || f.Runs[0].Result != "" || f.Runs[0].Revision != "" ||
			store.ReleaseGeneration(f.Releases, f.Runs[0].Attempt) != 1 {
			t.Fatalf("stale merge retained by %s: %s %v %s", id, d.State, err, w.logs)
		}
	}
	if _, err := w.runner.releaseLaunch(t.Context(), peer); err == nil {
		t.Fatal("withdrawn gate still launchable")
	}
	w.endCheck(peer.ID, 0, "late receipt", "")
	w.pass()
	if len(w.fakes.steps.calls) != 2 || len(w.fakes.checks.calls) != 2 {
		t.Fatalf("no fresh decision after late receipt: %s", w.logs)
	}
}

func TestShipperAdoptsRunningRelease(t *testing.T) {
	for _, when := range []string{"review", "pushed", "rename"} {
		t.Run(when, func(t *testing.T) {
			w := newReleaseWorld(t, nil)
			w.runner.ending = w.s
			mergeRemote(t, w.repo)
			tip := nodeEpicBranch(t, w.repo, "one")
			w.runner.reviewers = &releaseReviewers{}
			w.createReviewedEpic(defaultReleaseReviewer(t, true), pushMainStep(), tagKindStep())
			w.pass()
			review := w.fakes.steps.calls[0]
			w.endStep(review.ID, "done", "done", map[string]any{"status": "done"})
			if when == "pushed" {
				w.pass()
				nodeGit(t, w.repo, "push", "-q", "origin", tip+":refs/heads/main")
				w.endCheck(w.fakes.checks.calls[0].ID, 0, "pushed", "")
			}
			if when == "rename" {
				execStoreFile(t, w.path, "UPDATE epics SET title='Updated' WHERE id=$1", runEpic)
			} else {
				execStoreFile(t, w.path, "DELETE FROM epic_release_runs WHERE epic=$1 AND part='shipping'", runEpic)
			}
			w.pass()
			if when == "rename" {
				chooseShipment(t, w, 1, runEpic)
				calls := w.fakes.steps.calls
				if len(calls) != 3 || calls[2].Revision != tip || calls[2].ID == review.ID {
					t.Fatal("missing independent review of replacement")
				}
				w.endStep(calls[2].ID, "done", "done", map[string]any{"status": "done"})
				w.pass()
			}
			if when != "pushed" {
				carryPush(t, w, 0, tip, 0)
			}
			if checks := w.fakes.checks.calls; len(checks) != 2 || checks[1].Revision != tip ||
				checks[1].Argv[2] != tagKindStep().Kind {
				t.Fatalf(
					"expected exactly one push followed by tag, phase %s: %s",
					w.flowOf(runEpic).Epic.Phase,
					w.logs,
				)
			}
			if _, err := w.runner.releaseLaunch(t.Context(), w.fakes.checks.calls[1]); err != nil {
				t.Fatal(err)
			}
			w.endCheck(w.fakes.checks.calls[1].ID, 0, "tagged", "")
			w.pass()
			if f := w.flowOf(
				runEpic,
			); f.Epic.Phase != "released" ||
				len(releaseRunsOf(f.Releases, store.ReleasePartStep)) != 2 {
				t.Fatalf("failed to finish: %s %s", f.Epic.Phase, w.logs)
			}
		})
	}
}

func TestShipperPausedPublisherReleasesPeer(t *testing.T) {
	w, origin, _, gate := partialShipment(t)
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", runEpic)
	w.endCheck(gate.ID, 0, "passed", "")
	w.pass()
	chooseShipment(t, w, 1, releaseSecondEpic)
	peerTip := w.flowOf(releaseSecondEpic).Epic.StoredBase
	carryPush(t, w, 2, peerTip, 0)
	if w.flowOf(releaseSecondEpic).Epic.Phase != "released" || nodeGit(t, origin, "rev-parse", "main") != peerTip ||
		!w.flowOf(runEpic).Epic.Paused {
		t.Fatalf("failed to isolate paused publisher: %s", w.logs)
	}
}

func TestShipperLostPushKeepsSelectionDuringHold(t *testing.T) {
	w, _, first, second := shippingPair(t)
	head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
	w.pass()
	push := w.fakes.checks.calls[2]
	if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", releaseSecondEpic)
	endCheckWith(t, w.s, push.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
	w.pass()
	if d, err := w.s.Shipping(
		t.Context(),
		runEpic,
	); err != nil || d.State != store.ShippingSelected ||
		w.flowOf(runEpic).Epic.Phase != store.PhaseReleasing {
		t.Fatalf("lost push should wait for the held peer: %s %v %s", d.State, err, w.logs)
	}
	execStoreFile(t, w.path, "UPDATE epics SET paused=0 WHERE id=$1", releaseSecondEpic)
	w.pass()
	for _, id := range []string{runEpic, releaseSecondEpic} {
		f := w.flowOf(id)
		steps := releaseRunsOf(f.Releases, store.ReleasePartStep)
		if f.Epic.Phase != "released" || len(steps) != 1 || steps[0].Head != head || !steps[0].Passed ||
			len(w.fakes.checks.calls) != 3 {
			t.Fatalf("%s did not reconcile once: %s %+v %s", id, f.Epic.Phase, steps, w.logs)
		}
	}
}
