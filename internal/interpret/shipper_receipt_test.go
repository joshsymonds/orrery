package interpret

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperPeerHeldDuringEffect(t *testing.T) {
	for _, hold := range []string{"pause", "owner stop", "parked"} {
		t.Run(hold, func(t *testing.T) {
			w, tag := shippingTag(t)
			ctx := t.Context()
			owner := store.Maker{By: store.MakerOwner}
			switch hold {
			case "pause":
				if err := w.s.PauseEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
					t.Fatal(err)
				}
			case "owner stop", "parked":
				if _, err := w.s.StopEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
					t.Fatal(err)
				}
			}
			if hold == "parked" {
				w.pass()
				if w.flowOf(releaseSecondEpic).Epic.Phase != store.PhaseStopped {
					t.Fatal("peer did not park")
				}
			}
			if _, err := w.runner.releaseLaunch(ctx, tag); !errors.Is(err, proof.ErrStale) {
				t.Fatalf("hold must fence a new launch: %v", err)
			}
			// The already launched tag succeeded. Its receipt must not lift the hold.
			w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
			log := w.pass()
			for _, id := range []string{runEpic, releaseSecondEpic} {
				flow := w.flowOf(id)
				steps := releaseRunsOf(flow.Releases, store.ReleasePartStep)
				if len(steps) != 2 || !steps[1].Passed || steps[1].Head != tag.Revision ||
					flow.Epic.ReleaseTag != "v0.1.1" {
					t.Fatalf("%s lost the observed tag: %+v %s", id, steps, log)
				}
			}
			peer := w.flowOf(releaseSecondEpic)
			switch hold {
			case "pause":
				if !peer.Epic.Paused || peer.Epic.Phase != store.PhaseReleasing {
					t.Fatalf("cleared pause: %s", peer.Epic.Phase)
				}
				if err := w.s.ResumeEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
					t.Fatal(err)
				}
			case "owner stop", "parked":
				if peer.Epic.Phase != store.PhaseStopped || peer.Epic.ParkClass != store.ParkClassReleaseOwnerStop {
					t.Fatalf("lost owner stop: %s %s", peer.Epic.Phase, peer.Epic.ParkClass)
				}
				if err := w.s.ReleaseEpic(ctx, releaseSecondEpic, owner, runClock()); err != nil {
					t.Fatal(err)
				}
			}
			w.pass()
			if len(w.fakes.checks.calls) != 4 || w.flowOf(releaseSecondEpic).Epic.Phase != "released" ||
				w.flowOf(runEpic).Epic.Phase != "released" {
				t.Fatalf("resume should finish without another tag: %s", w.logs)
			}
		})
	}
}

func TestShipperTagFailureBelongsToPublisher(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	w.endCheck(tag.ID, 1, "", "tag refused")
	w.pass()
	peer := w.flowOf(releaseSecondEpic)
	if peer.Epic.Phase != store.PhaseReleasing || len(releaseRunsOf(peer.Releases, store.ReleasePartStep)) != 1 {
		t.Fatalf("copied publisher failure to peer: %s %s", peer.Epic.Phase, peer.Epic.Parked)
	}
	history, err := w.s.EpicHistory(ctx, releaseSecondEpic)
	if err != nil || !slices.ContainsFunc(history.Tells, func(tell store.EpicTell) bool {
		return strings.Contains(tell.Text, runEpic) && strings.Contains(tell.Text, "step 2")
	}) {
		t.Fatalf("peer has no reason for waiting: %+v %v", history.Tells, err)
	}
	if err := w.s.ReleaseEpic(ctx, runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	log := w.pass()
	if len(w.fakes.checks.calls) != 5 {
		t.Fatalf("publisher failed to retry: %s", log)
	}
	retry := w.fakes.checks.calls[4]
	if _, err := w.runner.releaseLaunch(ctx, retry); err != nil {
		t.Fatal(err)
	}
	w.endCheck(retry.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
	w.pass()
	for _, id := range []string{runEpic, releaseSecondEpic} {
		flow := w.flowOf(id)
		steps := releaseRunsOf(flow.Releases, store.ReleasePartStep)
		last := steps[len(steps)-1]
		if flow.Epic.Phase != "released" || !last.Passed || last.Attempt != flow.Runs[0].Attempt || last.Position != 2 {
			t.Fatalf("%s receipt under wrong attempt: %+v %s", id, steps, w.logs)
		}
	}
}

func TestShipperChangedPeerGetsNoCredit(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	peer := w.flowOf(releaseSecondEpic).Runs[0]
	if err := w.s.MarkCandidateStale(
		ctx,
		releaseSecondEpic,
		peer.Path,
		peer.Attempt,
		tag.Revision,
		"withdrawn",
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
	log := w.pass()
	if flow := w.flowOf(runEpic); flow.Epic.ReleaseTag != "v0.1.1" || flow.Epic.Phase != "released" {
		t.Fatalf("publisher lost tag: %s %s", flow.Epic.Phase, log)
	}
	if flow := w.flowOf(
		releaseSecondEpic,
	); flow.Epic.ReleaseTag != "" ||
		len(releaseRunsOf(flow.Releases, store.ReleasePartStep)) != 1 {
		t.Fatal("stale peer received publication credit")
	}
	if !slices.ContainsFunc(nodeTells(t, w.path), func(text string) bool {
		return strings.Contains(text, releaseSecondEpic) && strings.Contains(text, "step 2")
	}) {
		t.Fatal("no durable explanation of skipped recipient")
	}
}

func TestShipperReceiptIdentity(t *testing.T) {
	for _, change := range []string{"tag prefix", "tip", "occupied position", "publisher attempt"} {
		t.Run(change, func(t *testing.T) {
			w, tag := shippingTag(t)
			ctx := t.Context()
			d, err := w.s.Shipping(ctx, runEpic)
			if err != nil {
				t.Fatal(err)
			}
			rec := store.ReleaseRun{
				Part: store.ReleasePartStep, Position: 2, Attempt: w.flowOf(runEpic).Runs[0].Attempt,
				Step: tagKindStep().Step, Start: tag.Revision, Head: tag.Revision, Passed: true,
				Tag: "v0.1.1", Evidence: "tag v0.1.1 on origin peels to " + tag.Revision, At: runClock(),
			}
			switch change {
			case "tag prefix":
				other := tagKindStep()
				other.Params.Prefix = "other"
				if err = w.s.ReplaceReleaseSteps(
					ctx,
					releaseSecondEpic,
					[]store.EpicReleaseStep{pushMainStep(), other},
					releaseThen,
				); err != nil {
					t.Fatal(err)
				}
			case "tip":
				execStoreFile(t, w.path, "UPDATE epics SET stored_base='changed' WHERE id=$1", releaseSecondEpic)
			case "occupied position":
				failed := rec
				failed.Passed, failed.Tag, failed.Reason = false, "", "previous failure"
				if err = w.s.RecordRelease(ctx, releaseSecondEpic, failed); err != nil {
					t.Fatal(err)
				}
			case "publisher attempt":
				rec.Attempt++
			}
			err = w.s.RecordShipmentStep(ctx, d, rec)
			if change == "publisher attempt" {
				if !errors.Is(err, proof.ErrStale) || w.flowOf(runEpic).Epic.ReleaseTag != "" {
					t.Fatalf("accepted the wrong publisher attempt: %v", err)
				}
			} else if err != nil || w.flowOf(runEpic).Epic.ReleaseTag != rec.Tag {
				t.Fatalf("publisher lost its tag: %v", err)
			}
			flow := w.flowOf(releaseSecondEpic)
			if flow.Epic.ReleaseTag != "" || store.ReleaseProofs(flow)[1].State == store.ReleasePassed {
				t.Fatalf("credited a different %s", change)
			}
		})
	}
}
