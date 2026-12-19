package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperResumeDoesNotTakeNeighboursTarget(t *testing.T) {
	for _, pushed := range []bool{false, true} {
		name := "review"
		if pushed {
			name = "tag"
		}
		t.Run(name, func(t *testing.T) {
			w := newReleaseWorld(t, nil)
			w.runner.ending = w.s
			mergeRemote(t, w.repo)
			tip := nodeEpicBranch(t, w.repo, "one")
			nodeGit(t, w.repo, "branch", releaseSecondBranch, tip)
			w.runner.reviewers = &releaseReviewers{}
			w.createReviewedEpic(defaultReleaseReviewer(t, true), pushMainStep(), tagKindStep())
			w.pass()
			review := w.fakes.steps.calls[0]
			w.endStep(review.ID, "done", "done", map[string]any{"status": "done"})
			next := 0
			if pushed {
				w.pass()
				carryPush(t, w, 0, tip, 0)
				w.endCheck(w.fakes.checks.calls[1].ID, 1, "", "tag unavailable")
				w.pass()
				next = 2
			} else {
				n := runAt(t, w.s, releaseNodePath)
				if err := w.s.StopRelease(
					t.Context(),
					runEpic,
					n.Path,
					n.Attempt,
					"interrupted before publication",
					runClock(),
				); err != nil {
					t.Fatal(err)
				}
			}
			if w.flowOf(runEpic).Epic.Phase != store.PhaseStopped {
				t.Fatal("expected stopped release")
			}
			w.createEpic(releaseSecondEpic, store.PhaseClean, pushMainStep(), tagKindStep())
			w.pass()
			chooseShipment(t, w, 1, releaseSecondEpic)
			carryPush(t, w, next, tip, 0)
			tag := w.fakes.checks.calls[next+1]
			if tag.Epic != releaseSecondEpic || tag.Argv[2] != tagKindStep().Kind {
				t.Fatal("neighbour did not reach tag")
			}
			if err := w.s.ReleaseEpic(t.Context(), runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
				t.Fatal(err)
			}
			w.pass()
			if _, err := w.runner.releaseLaunch(t.Context(), tag); err != nil {
				t.Fatalf("resume displaced the publisher before tag: %v", err)
			}
			if d, err := w.s.Shipping(
				t.Context(),
				runEpic,
			); err != nil || d.State == store.ShippingSelected ||
				d.Reason == "" {
				t.Fatalf("missing durable wait: %+v %v", d, err)
			}
			if len(w.fakes.checks.calls) != next+2 {
				t.Fatal("overlapping effects")
			}
			w.endCheck(tag.ID, 0, "tagged", "")
			w.pass()
			if w.flowOf(releaseSecondEpic).Epic.Phase != "released" {
				t.Fatalf("neighbour failed: %s", w.logs)
			}
			if !pushed {
				calls := w.fakes.steps.calls
				if len(calls) < 3 {
					t.Fatalf("no review or fresh choice: %s", w.logs)
				}
				if calls[2].Role != "shipper" {
					w.endStep(calls[2].ID, "done", "done", map[string]any{"status": "done"})
					w.pass()
				}
			}
			calls := w.fakes.steps.calls
			if calls[len(calls)-1].Role == "shipper" && len(calls) > 2 {
				chooseShipment(t, w, len(calls)-1, runEpic)
			}
			if !pushed {
				calls = w.fakes.steps.calls
				if calls[len(calls)-1].Role != "shipper" && len(w.fakes.checks.calls) == next+2 {
					w.endStep(calls[len(calls)-1].ID, "done", "done", map[string]any{"status": "done"})
					w.pass()
				}
				carryPush(t, w, next+2, tip, 0)
				next++
			}
			checks := w.fakes.checks.calls
			if len(checks) != next+3 || checks[next+2].Epic != runEpic || checks[next+2].Argv[2] != tagKindStep().Kind {
				t.Fatalf("resumed wrong step: %d calls, %s", len(checks), w.logs)
			}
			w.endCheck(checks[next+2].ID, 0, "tagged", "")
			w.pass()
			if w.flowOf(runEpic).Epic.Phase != "released" {
				t.Fatalf("resumed Change failed: %s", w.logs)
			}
		})
	}
}

func TestShipperPreservesUnsettledPush(t *testing.T) {
	w, _, first, second := shippingPair(t)
	head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
	w.pass()
	d, err := w.s.Shipping(t.Context(), runEpic)
	if err != nil {
		t.Fatal(err)
	}
	push := w.fakes.checks.calls[2]
	if _, err = w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"running", "unrecorded", "recorded"} {
		switch stage {
		case "unrecorded":
			nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
			w.endCheck(push.ID, 0, "pushed", "")
		case "recorded":
			w.runner.ending = &recordingEnding{}
			w.pass()
			if len(releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)) != 1 {
				t.Fatal("missing push")
			}
		}
		if err = w.s.ReturnShipment(t.Context(), d, head, "stale caller", runClock()); err == nil {
			t.Fatalf("%s push allowed withdrawal", stage)
		}
		for _, id := range d.Members {
			f := w.flowOf(id)
			current, readErr := store.LastShipping(f.Releases)
			if readErr != nil || current.State != store.ShippingSelected || f.Runs[0].Revision != head {
				t.Fatalf("%s lost candidate while %s", id, stage)
			}
		}
	}
}
