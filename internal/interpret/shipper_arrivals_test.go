package interpret

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperContinuousArrivals(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	first := w.fakes.steps.calls[0]
	// Lose all in-memory timing and peer state while the call is still open.
	cfg := nodeConfig(w.s, w.fakes)
	cfg.StateDir, cfg.Getenv = w.state, releaseRoles(t)
	proofStages := w.runner.proofStages
	w.runner = New(cfg)
	w.runner.proofStages = proofStages
	w.fakes.steps.wake = w.runner.Wake
	// A later arrival can sort ahead of the original host within the same second.
	for _, name := range []string{"another", "third", "fourth"} {
		w.createEpic("orrery-1a2b3c4/"+name, store.PhaseClean, tagStep())
		w.pass()
		if n := len(w.fakes.steps.calls); n != 1 {
			t.Errorf("started %d sessions while first judgment was open", n)
		}
	}
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{first.Epic}, "reason": "unblock older work"},
	)
	log := w.pass()
	d, err := w.s.Shipping(t.Context(), first.Epic)
	if err != nil || d.State != store.ShippingSelected || d.ID != first.ID {
		t.Fatalf("arrivals starved original selection: %+v %v %s", d, err, log)
	}
}

func TestShipperWaitScope(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.runner.afterFunc = func(time.Duration, func()) {}
	w.pass()
	first := w.fakes.steps.calls[0]
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "wait for shared interface",
			"reconsider": runClock().Add(time.Hour).Unix(),
		},
	)
	w.pass()
	const other = "orrery-1a2b3c4/pipeline"
	w.createEpic(other, "building", tagStep())
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", other)
	w.pass()
	execStoreFile(t, w.path, "UPDATE epics SET stored_base='later',phase='reviewing' WHERE id=$1", other)
	w.pass()
	if n := len(w.fakes.steps.calls); n != 1 {
		t.Errorf("pipeline progress reopened wait: %d sessions", n)
	}
	head := mergeOriginCommit(t, nodeGit(t, w.repo, "remote", "get-url", "origin"), "movement")
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, head) {
		t.Fatalf("changed Git head failed to reopen wait: %d sessions", len(calls))
	}
}

func TestShipperSoloWithPipeline(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	const other = "orrery-1a2b3c4/pipeline"
	w.createEpic(other, "building", tagStep())
	execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", other)
	log := w.pass()
	if len(w.fakes.steps.calls) != 0 || len(w.fakes.checks.calls) != 1 {
		t.Fatalf("standing authority for sole ready contributor did not apply: %s", log)
	}
}

func TestShipperUnfinishedDirectionChange(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	first := w.fakes.steps.calls[0]
	if err := w.s.SetShippingInstruction(
		t.Context(),
		runEpic,
		"wait for interface",
		time.Time{},
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if n := len(w.fakes.steps.calls); n != 1 {
		t.Errorf("started a second judgment before original ended: %d", n)
	}
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{first.Epic}, "reason": "ship"},
	)
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, "wait for interface") || calls[1].Role != "shipper" {
		t.Fatalf("did not replace obsolete judgment after completion: %d sessions", len(calls))
	}
}

// The overlap Journey has a second, active writer on the same target.
// Standing authority alone does not answer whether to wait for that work.
func TestShipperApproachingWork(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	const other = "orrery-1a2b3c4/pipeline"
	w.createEpic(other, "building", tagStep())
	// This release-only fixture has no writer to drive. Leave its
	// approaching row in progress while the publisher sees its changes.
	passPublisher := func() {
		w.runner.settle(func() {
			w.runner.passEpics(t.Context(), []store.ChangeRow{w.flowOf(runEpic).Epic})
		})
	}
	if queue, err := w.s.ShippingQueue(
		t.Context(),
		runEpic,
		runClock(),
	); err != nil || len(queue) != 2 || queue[0].Blocked ||
		queue[1].Blocked {
		t.Fatalf("want two active contributions: %+v %v", queue, err)
	}
	passPublisher()
	calls := w.fakes.steps.calls
	if len(calls) != 1 || calls[0].Role != "shipper" || !strings.Contains(calls[0].Prompt, "ready=false") ||
		!calls[0].Unjudged ||
		calls[0].ReturnCheck == nil {
		t.Fatalf("want one checked timing judgment for active overlap, got %d starts", len(calls))
	}
	execStoreFile(t, w.path, "UPDATE epics SET stored_base='new',phase='reviewing' WHERE id=$1", other)
	passPublisher()
	w.endStep(
		calls[0].ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{runEpic}, "reason": "ship while writer finishes"},
	)
	passPublisher()
	if len(w.fakes.steps.calls) != 1 || len(w.fakes.checks.calls) != 1 {
		t.Fatalf("pipeline progress discarded a valid answer: %s", w.logs)
	}
}

func TestShipperRechecksOriginalOffer(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"hold", "tip", "head", "new member", "wait"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			w := twoReleaseWorld(t)
			w.pass()
			first := w.fakes.steps.calls[0]
			members := []string{releaseSecondEpic}
			reconsider := int64(0)
			switch event {
			case "hold":
				execStoreFile(t, w.path, "UPDATE epics SET paused=1 WHERE id=$1", releaseSecondEpic)
			case "tip":
				execStoreFile(t, w.path, "UPDATE epics SET stored_base='replacement' WHERE id=$1", releaseSecondEpic)
			case "head":
				mergeOriginCommit(t, nodeGit(t, w.repo, "remote", "get-url", "origin"), "dependency")
			case "new member", "wait":
				const other = "orrery-1a2b3c4/arrival"
				w.createEpic(other, store.PhaseClean, tagStep())
				members = []string{other}
				if event == "wait" {
					members = []string{}
					reconsider = runClock().Add(time.Hour).Unix()
				}
			}
			answer := map[string]any{"status": "done", "members": members, "reason": "reviewed offer"}
			if reconsider != 0 {
				answer["reconsider"] = reconsider
			}
			w.endStep(first.ID, "done", "done", answer)
			log := w.pass()
			calls := w.fakes.steps.calls
			if len(calls) != 2 || calls[1].Role != "shipper" || calls[1].ID == first.ID ||
				len(w.fakes.checks.calls) != 0 {
				t.Fatalf("obsolete or unoffered choice accepted: %d calls %s", len(calls), log)
			}
		})
	}
}

// The queue need never be free of new registrations. A finished selection
// can land before a later clean Change has even resolved its destination.
func TestShipperDuringHandoff(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	first := w.fakes.steps.calls[0]
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{runEpic}, "reason": "release older work"},
	)
	w.createEpic("orrery-1a2b3c4/another", store.PhaseClean, tagStep())
	const registering = "orrery-1a2b3c4/registering"
	w.createEpic(registering, store.PhaseReleasing, tagStep())
	w.startRelease(registering)
	flow := w.flowOf(first.Epic)
	act := Action{Path: releaseNodePath, Run: flow.Runs[0]}
	if _, err := w.runner.selectShipment(t.Context(), flow.Epic, act, runClock()); err != nil {
		t.Fatal(err)
	}
	d, err := w.s.Shipping(t.Context(), runEpic)
	if err != nil || d.State != store.ShippingSelected || d.ID != first.ID {
		t.Fatalf("a later unregistered Change blocked the finished selection: %+v %v", d, err)
	}
}
