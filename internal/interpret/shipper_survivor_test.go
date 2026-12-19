package interpret

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperDepartedPublisherAfterPush(t *testing.T) {
	for _, departure := range []string{"replanned", "closed"} {
		t.Run(departure, func(t *testing.T) {
			w, tag := shippingTag(t)
			ctx := t.Context()
			owner := store.Maker{By: store.MakerOwner}
			w.endCheck(tag.ID, 1, "", "tag refused")
			w.pass()
			group, err := w.s.Shipping(ctx, releaseSecondEpic)
			if err != nil || group.State != store.ShippingSelected ||
				w.flowOf(runEpic).Epic.Phase != store.PhaseStopped {
				t.Fatalf("expected the group to await publisher recovery: %+v %v", group, err)
			}
			if departure == "replanned" {
				err = w.s.RetryEpic(ctx, runEpic, owner, runClock())
			} else {
				_, err = w.s.CloseEpic(ctx, runEpic, "shipped", "", store.CloserOwner, owner, runClock())
			}
			if err != nil {
				t.Fatal(err)
			}
			w.pass()
			wait, err := w.s.Shipping(ctx, releaseSecondEpic)
			if err != nil || wait.State != store.ShippingWaiting || !strings.Contains(wait.Reason, "step 2") {
				t.Fatalf("survivor did not yield the target: %s %q %v %s", wait.State, wait.Reason, err, w.logs)
			}
			chooseShipment(t, w, 1, releaseSecondEpic)
			if len(w.fakes.checks.calls) != 5 {
				t.Fatalf("no solo tag: %s %s", w.flowOf(releaseSecondEpic).Epic.Parked, w.logs)
			}
			retry := w.fakes.checks.calls[4]
			if retry.Epic != releaseSecondEpic || retry.Revision != tag.Revision ||
				!slices.Equal(retry.Argv, tag.Argv) {
				t.Fatalf("changed the published candidate or effect: %+v", retry)
			}
			if _, err = w.runner.releaseLaunch(ctx, retry); err != nil {
				t.Fatalf("solo launch: %v", err)
			}
			w.endCheck(retry.ID, 0, "tag v0.1.1 on origin peels to "+retry.Revision, "")
			w.pass()
			peer := w.flowOf(releaseSecondEpic)
			last, err := store.LastShipping(peer.Releases)
			if err != nil || last.ID == group.ID || !slices.Equal(last.Members, []string{releaseSecondEpic}) ||
				peer.Epic.Phase != "released" || peer.Epic.ReleaseTag != "v0.1.1" || w.flowOf(runEpic).Epic.ReleaseTag != "" {
				t.Fatalf("expected only the survivor to land with the new tag: %+v %v %s", last, err, w.logs)
			}
		})
	}
}

func TestShipperSurvivorMissedFinalReceipt(t *testing.T) {
	w, tag := shippingTag(t)
	n := w.flowOf(releaseSecondEpic).Runs[0]
	if err := w.s.MarkCandidateStale(
		t.Context(),
		releaseSecondEpic,
		n.Path,
		n.Attempt,
		tag.Revision,
		"withdrawn",
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
	w.pass()
	peer := w.flowOf(releaseSecondEpic)
	if peer.Epic.Phase != store.PhaseStopped || peer.Epic.ParkClass != store.ParkClassReleaseStep ||
		!strings.Contains(peer.Epic.Parked, runEpic) || !strings.Contains(peer.Epic.Parked, "step 2") {
		t.Fatalf("missing planner stop for the skipped receipt: %s %q %s", peer.Epic.Phase, peer.Epic.Parked, w.logs)
	}
	if peer.Epic.ReleaseTag != "" || len(releaseRunsOf(peer.Releases, store.ReleasePartStep)) != 1 ||
		len(w.fakes.checks.calls) != 4 || w.flowOf(runEpic).Epic.Phase != "released" {
		t.Fatal("lost the publisher's landing or replayed or credited the missed tag")
	}
	selectAfterGroup(t, w, tag.Revision)
}

func TestShipperClosedPublisherUnsettledEffect(t *testing.T) {
	for _, effect := range []string{"push", "tag"} {
		t.Run(effect, func(t *testing.T) {
			var w *releaseWorld
			var check store.NodeCheck
			ctx := t.Context()
			if effect == "push" {
				world, _, first, second := shippingPair(t)
				w = world
				passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
				w.pass()
				check = w.fakes.checks.calls[2]
				if _, err := w.runner.releaseLaunch(ctx, check); err != nil {
					t.Fatal(err)
				}
			} else {
				w, check = shippingTag(t)
			}
			d, err := w.s.Shipping(ctx, runEpic)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.s.CloseEpic(
				ctx,
				runEpic,
				"shipped",
				"",
				store.CloserOwner,
				store.Maker{By: store.MakerOwner},
				runClock(),
			); err != nil {
				t.Fatal(err)
			}
			for _, state := range []string{"running", "lost"} {
				if state == "lost" {
					endCheckWith(t, w.s, check.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
				}
				if err = w.s.ReturnShipment(
					ctx,
					d,
					check.Revision,
					"publisher closed",
					runClock(),
				); !errors.Is(
					err,
					proof.ErrCheckRunning,
				) {
					t.Fatalf("%s %s must still fence the target: %v", state, effect, err)
				}
				peer, err := w.s.Shipping(ctx, releaseSecondEpic)
				if err != nil || peer.State != store.ShippingSelected || peer.ID != d.ID {
					t.Fatalf("lost group with an unresolved effect: %+v %v", peer, err)
				}
			}
		})
	}
}
