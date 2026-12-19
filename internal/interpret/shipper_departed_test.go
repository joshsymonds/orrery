package interpret

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperDepartedPeerAfterPush(t *testing.T) {
	for _, departure := range []string{"shipped", "superseded", "replanned"} {
		t.Run(departure, func(t *testing.T) {
			w, tag := shippingTag(t)
			ctx := t.Context()
			owner := store.Maker{By: store.MakerOwner}
			if departure == "replanned" {
				peer := w.flowOf(releaseSecondEpic).Runs[0]
				err := w.s.ReplanReview(ctx, releaseSecondEpic, peer.Path,
					store.ReleaseRun{Attempt: peer.Attempt, Reason: "replace contribution"},
					store.NodeRun{Path: replanPlanAt(peer.Attempt), ID: "fix", Node: "fix", Kind: "plan"},
					store.NodeTrigger{ID: "release:fix", Cause: "replan"}, "replace contribution", runClock())
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var by string
				if departure == "superseded" {
					by = runEpic
				}
				if _, err := w.s.CloseEpic(
					ctx,
					releaseSecondEpic,
					departure,
					by,
					store.CloserOwner,
					owner,
					runClock(),
				); err != nil {
					t.Fatal(err)
				}
			}
			// Recovery must retain the published candidate through the lost tag
			// and admit the publisher at both selection and holder launch.
			endCheckWith(t, w.s, tag.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
			log := w.pass()
			if len(w.fakes.checks.calls) != 5 {
				t.Fatalf("no tag recovery after %s: %s", departure, log)
			}
			retry := w.fakes.checks.calls[4]
			if retry.Epic != runEpic || retry.Revision != tag.Revision || !slices.Equal(retry.Argv, tag.Argv) {
				t.Fatalf("changed publication: %+v", retry)
			}
			if _, err := w.runner.releaseLaunch(ctx, retry); err != nil {
				t.Fatalf("tag launch: %v", err)
			}
			w.endCheck(retry.ID, 0, "tag v0.1.1 on origin peels to "+retry.Revision, "")
			log = w.pass()
			if f := w.flowOf(runEpic); f.Epic.Phase != "released" || f.Epic.ReleaseTag != "v0.1.1" {
				t.Fatalf("publisher lost tag: %s %s", f.Epic.Phase, log)
			}
			peer := w.flowOf(releaseSecondEpic)
			if peer.Epic.ReleaseTag != "" || len(releaseRunsOf(peer.Releases, store.ReleasePartStep)) != 1 {
				t.Fatal("credited tag to departed contribution")
			}
			if !slices.ContainsFunc(nodeTells(t, w.path), func(text string) bool {
				return strings.Contains(text, releaseSecondEpic) && strings.Contains(text, "step 2")
			}) {
				t.Fatal("missing durable explanation of skipped tag")
			}
			selectAfterGroup(t, w, tag.Revision)
		})
	}
}

func selectAfterGroup(t *testing.T, w *releaseWorld, head string) {
	t.Helper()
	const third = "orrery-1a2b3c4/third"
	nodeGit(t, w.repo, "branch", "epic/third", head)
	w.createEpicOn(releaseFlow, head, third, store.PhaseClean, pushMainStep())
	w.pass()
	if len(w.fakes.steps.calls) == 2 {
		chooseShipment(t, w, 1, third)
	}
	d, err := w.s.Shipping(t.Context(), third)
	if err != nil || d.State != store.ShippingSelected || !slices.Equal(d.Members, []string{third}) {
		t.Fatalf("third Change did not take target: %+v %v %s", d, err, w.logs)
	}
}

func TestShipperFinalReceiptReleasesTargetDuringPause(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	owner := store.Maker{By: store.MakerOwner}
	if err := w.s.PauseEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	d, err := w.s.Shipping(ctx, runEpic)
	if err != nil {
		t.Fatal(err)
	}
	w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
	// The holder ended, but the outcome is not in the release journal yet.
	err = w.s.ReturnShipment(ctx, d, tag.Revision, "waiting Change", runClock())
	if !errors.Is(err, proof.ErrCheckRunning) {
		t.Fatalf("gave up target before the tag receipt: %v", err)
	}
	w.pass()
	if w.flowOf(runEpic).Epic.Phase != "released" {
		t.Fatalf("publisher did not land: %s", w.logs)
	}
	selectAfterGroup(t, w, tag.Revision)
	peer := w.flowOf(releaseSecondEpic)
	if !peer.Epic.Paused || peer.Epic.Phase != store.PhaseReleasing || peer.Epic.ReleaseTag != "v0.1.1" {
		t.Fatalf("lost paused peer or receipt: %s %s", peer.Epic.Phase, peer.Epic.ReleaseTag)
	}
	if err = w.s.ResumeEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	last, err := w.s.Shipping(ctx, releaseSecondEpic)
	if err != nil || last.ID != d.ID || last.State != store.ShippingSelected ||
		w.flowOf(releaseSecondEpic).Epic.Phase != "released" {
		t.Fatalf("peer did not land under the original selection: %+v %v %s", last, err, w.logs)
	}
}
