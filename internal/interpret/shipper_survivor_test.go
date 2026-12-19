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
			// A delayed return of the old decision cannot revoke the new one.
			if err = w.s.ReturnShipment(ctx, group, tag.Revision, "late return", runClock()); err != nil {
				t.Fatal(err)
			}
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
	for _, change := range []string{"withdrawn", "changed effect"} {
		t.Run(change, func(t *testing.T) {
			w, tag := shippingTag(t)
			ctx := t.Context()
			n := w.flowOf(releaseSecondEpic).Runs[0]
			var err error
			if change == "withdrawn" {
				err = w.s.MarkCandidateStale(
					ctx,
					releaseSecondEpic,
					n.Path,
					n.Attempt,
					tag.Revision,
					change,
					runClock(),
				)
			} else {
				other := tagKindStep()
				other.Params.Prefix = "other"
				err = w.s.ReplaceReleaseSteps(
					ctx,
					releaseSecondEpic,
					[]store.EpicReleaseStep{pushMainStep(), other},
					releaseThen,
				)
			}
			if err != nil {
				t.Fatal(err)
			}
			w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
			w.pass()
			peer := w.flowOf(releaseSecondEpic)
			if peer.Epic.Phase != store.PhaseStopped || peer.Epic.ParkClass != store.ParkClassReleaseStep ||
				!strings.Contains(peer.Epic.Parked, runEpic) || !strings.Contains(peer.Epic.Parked, "step 2") {
				t.Fatalf(
					"missing planner stop for the skipped receipt: %s %q %s",
					peer.Epic.Phase,
					peer.Epic.Parked,
					w.logs,
				)
			}
			if peer.Epic.ReleaseTag != "" || len(releaseRunsOf(peer.Releases, store.ReleasePartStep)) != 1 ||
				len(w.fakes.checks.calls) != 4 || w.flowOf(runEpic).Epic.Phase != "released" {
				t.Fatal("lost the publisher's landing or replayed or credited the missed tag")
			}
			selectAfterGroup(t, w, tag.Revision)
		})
	}
}

func TestShipperDepartedPublisherUnsettledEffect(t *testing.T) {
	for _, tc := range []struct{ departure, effect string }{
		{"close", "push"}, {"close", "tag"}, {"replan", "tag"},
		{"resume then close", "push"}, {"resume then close", "tag"},
	} {
		t.Run(tc.departure+" during "+tc.effect, func(t *testing.T) {
			var w *releaseWorld
			var check store.NodeCheck
			ctx := t.Context()
			if tc.effect == "push" {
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
			owner := store.Maker{By: store.MakerOwner}
			if tc.departure != "close" {
				n := w.flowOf(runEpic).Runs[0]
				if err = w.s.StopRelease(ctx, runEpic, n.Path, n.Attempt, "interrupted", runClock()); err != nil {
					t.Fatal(err)
				}
			}
			if tc.departure == "replan" {
				err = w.s.RetryEpic(ctx, runEpic, owner, runClock())
			} else {
				if tc.departure == "resume then close" {
					if err = w.s.ReleaseEpic(ctx, runEpic, owner, runClock()); err != nil {
						t.Fatal(err)
					}
				}
				_, err = w.s.CloseEpic(ctx, runEpic, "shipped", "", store.CloserOwner, owner, runClock())
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, state := range []string{"running", "lost"} {
				if state == "lost" {
					endCheckWith(t, w.s, check.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
				}
				err = w.s.ReturnShipment(ctx, d, check.Revision, "publisher left", runClock())
				if !errors.Is(err, proof.ErrCheckRunning) {
					t.Fatalf("%s %s must still fence the target: %v", state, tc.effect, err)
				}
				peer, err := w.s.Shipping(ctx, releaseSecondEpic)
				if err != nil || peer.State != store.ShippingSelected || peer.ID != d.ID {
					t.Fatalf("lost group with an unresolved effect: %+v %v", peer, err)
				}
			}
		})
	}
}

func TestShipperHeldSurvivorYieldsTarget(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	owner := store.Maker{By: store.MakerOwner}
	w.endCheck(tag.ID, 1, "", "tag refused")
	w.pass()
	if err := w.s.PauseEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	if err := w.s.RetryEpic(ctx, runEpic, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	selectAfterGroup(t, w, tag.Revision)
	if !w.flowOf(releaseSecondEpic).Epic.Paused {
		t.Fatal("return lifted the survivor's hold")
	}
	if err := w.s.ResumeEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if d, err := w.s.Shipping(ctx, releaseSecondEpic); err != nil || d.State != store.ShippingWaiting {
		t.Fatalf("resume displaced the third Change: %+v %v", d, err)
	}
}
