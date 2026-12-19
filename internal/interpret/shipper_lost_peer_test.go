package interpret

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func leaveDuringPush(t *testing.T, w *releaseWorld, replan bool) {
	t.Helper()
	ctx := t.Context()
	if replan {
		peer := w.flowOf(releaseSecondEpic).Runs[0]
		err := w.s.ReplanReview(
			ctx,
			releaseSecondEpic,
			peer.Path,
			store.ReleaseRun{Attempt: peer.Attempt, Reason: "replace contribution"},
			store.NodeRun{
				Path: replanPlanAt(peer.Attempt),
				ID:   "fix",
				Node: "fix",
				Kind: "plan",
			},
			store.NodeTrigger{ID: "release:fix", Cause: "replan"},
			"replace contribution",
			runClock(),
		)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := w.s.CloseEpic(
		ctx,
		releaseSecondEpic,
		"shipped",
		"",
		store.CloserOwner,
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
}

func TestShipperLostPushWithoutPeer(t *testing.T) {
	for _, mode := range []string{"closed", "replanned", "closed absent", "replanned absent"} {
		t.Run(mode, func(t *testing.T) {
			w, _, first, second := shippingPair(t, tagKindStep())
			head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
			w.pass()
			push := w.fakes.checks.calls[2]
			if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
				t.Fatal(err)
			}
			absent := strings.Contains(mode, "absent")
			if !absent {
				nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
			}
			leaveDuringPush(t, w, strings.HasPrefix(mode, "replanned"))
			endCheckWith(t, w.s, push.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
			log := w.pass()
			steps := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
			if len(releaseRunsOf(w.flowOf(releaseSecondEpic).Releases, store.ReleasePartStep)) != 0 {
				t.Fatal("departed peer received credit")
			}
			if absent {
				if len(steps) != 0 || len(w.fakes.checks.calls) != 3 || len(w.fakes.steps.calls) != 2 {
					t.Fatalf("must reopen selection on observed absence: %s %+v", log, steps)
				}
				return
			}
			if len(steps) != 1 || !steps[0].Passed || !strings.Contains(steps[0].Evidence, "Reconciled") ||
				len(w.fakes.checks.calls) != 4 {
				t.Fatalf("no reconciled push and tag: %s %+v", log, steps)
			}
			if !slices.ContainsFunc(
				nodeTells(t, w.path),
				func(s string) bool { return strings.Contains(s, releaseSecondEpic) && strings.Contains(s, "step 1") },
			) {
				t.Fatal("missing skipped peer explanation")
			}
			tag := w.fakes.checks.calls[3]
			if tag.Argv[2] != tagKindStep().Kind || tag.Revision != head {
				t.Fatal("repeated the wrong effect")
			}
			if _, err := w.runner.releaseLaunch(t.Context(), tag); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestShipperActivePostconditionsKeepTarget(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	d, err := w.s.Shipping(ctx, runEpic)
	if err != nil {
		t.Fatal(err)
	}
	receipt := store.ReleaseRun{Part: store.ReleasePartStep, Position: 2, Attempt: w.flowOf(runEpic).Runs[0].Attempt,
		Step: tagKindStep().Step, Start: tag.Revision, Head: tag.Revision, Passed: true, Tag: "v0.1.1",
		Evidence: "tag v0.1.1 on origin peels to " + tag.Revision, At: runClock()}
	if err = w.s.RecordShipmentStep(ctx, d, receipt); err != nil {
		t.Fatal(err)
	}
	const third = "orrery-1a2b3c4/third"
	w.createEpicOn(releaseFlow, tag.Revision, third, store.PhaseClean, pushMainStep())
	queue, err := w.s.ShippingQueue(ctx, third, runClock())
	if err != nil ||
		!slices.ContainsFunc(queue, func(e store.ShippingEntry) bool { return e.Last.ID == d.ID && e.Ready() }) {
		t.Fatalf("active postconditions lost their destination: %v %+v", err, queue)
	}
}
