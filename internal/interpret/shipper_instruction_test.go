package interpret

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperInstructionReconsidersWait(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 {
		t.Fatalf("initial decisions %d", len(calls))
	}
	w.endStep(
		calls[0].ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "await review",
			"reconsider": runClock().Unix() + 600,
		},
	)
	w.pass()
	w.pass()
	if err := w.s.SetShippingInstruction(
		t.Context(),
		releaseSecondEpic,
		"expedite",
		time.Time{},
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	w.pass()
	calls = w.fakes.steps.calls
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, "expedite") || !calls[1].ReadOnly {
		t.Fatalf("want one fresh read-only decision including the direction, got %d calls", len(calls))
	}
}

func TestShipperDoesNotReplaySupersededInstructions(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	for _, id := range []string{runEpic, releaseSecondEpic} {
		for _, text := range []string{"obsolete direction", "group these"} {
			if err := w.s.SetShippingInstruction(
				t.Context(),
				id,
				text,
				time.Time{},
				store.Maker{By: store.MakerOwner},
				runClock(),
			); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 || strings.Contains(calls[0].Prompt, "obsolete direction") ||
		strings.Count(calls[0].Prompt, "group these") != 2 {
		t.Fatal("Shipper should receive exactly one active instruction per contribution")
	}
}

func TestShipperReopensWhenFirstLaunchDeniedAfterCorrection(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, nil, pushMainStep())
	w.pass()
	check := w.fakes.checks.calls[0]
	if err := w.s.SetShippingInstruction(
		t.Context(),
		runEpic,
		"bundle with interface",
		time.Time{},
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	_, err := w.runner.releaseLaunch(t.Context(), check)
	if err == nil {
		t.Fatal("launched after owner correction")
	}
	endCheckWith(t, w.s, check.ID, store.NodeCheckEnd{NotRun: err.Error()})
	log := w.pass()
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "bundle with interface") ||
		len(w.fakes.checks.calls) != 1 {
		t.Fatalf(
			"after correction: %d decisions, %d launches, phase %s %s",
			len(calls),
			len(w.fakes.checks.calls),
			w.flowOf(runEpic).Epic.Phase,
			log,
		)
	}
}

func TestShipperInstructionExpiry(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	now := runClock().UTC()
	until := now.Add(time.Hour)
	w.runner.now = func() time.Time { return now }
	var delay time.Duration
	var fire func()
	w.runner.afterFunc = func(d time.Duration, f func()) { delay, fire = d, f }
	if err := w.s.SetShippingInstruction(
		t.Context(),
		runEpic,
		"wait for shared release",
		until,
		store.Maker{By: store.MakerOwner},
		now,
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	first := w.fakes.steps.calls[0]
	for _, word := range []string{"wait for shared release", "owner", now.Format(time.RFC3339), until.Format(time.RFC3339)} {
		if !strings.Contains(first.Prompt, word) {
			t.Errorf("missing active direction or attribution %q", word)
		}
	}
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "waiting",
			"reconsider": now.Add(2 * time.Hour).Unix(),
		},
	)
	w.pass()
	if fire == nil || delay != time.Hour {
		t.Fatalf("want expiry timer, got %s", delay)
	}
	// A reconstructed runner has no timers. Redriving the persisted wait must re-arm it.
	now = now.Add(time.Minute)
	fire = nil
	w.runner.shippingTimers = nil
	w.pass()
	if fire == nil || delay != 59*time.Minute || len(w.fakes.steps.calls) != 1 {
		t.Fatalf("failed to restore deadline %s", delay)
	}
	now = until
	fire()
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || strings.Contains(calls[1].Prompt, "wait for shared release") {
		t.Fatal("expiry did not remove guidance and wake a fresh decision")
	}
}

func TestShipperDiscardsDecisionOnClear(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	owner := store.Maker{By: store.MakerOwner}
	if err := w.s.SetShippingInstruction(t.Context(), runEpic, "rush", time.Time{}, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	first := w.fakes.steps.calls[0]
	if err := w.s.SetShippingInstruction(t.Context(), runEpic, "", time.Time{}, owner, runClock()); err != nil {
		t.Fatal(err)
	}
	w.endStep(
		first.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{runEpic}, "reason": "rush", "reconsider": 0},
	)
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || strings.Contains(calls[1].Prompt, "rush") || len(w.fakes.checks.calls) != 0 {
		t.Fatal("stale judgment was used after owner clear")
	}
}

func TestShipperInstructionExpiresAfterPush(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before receipt", "after receipt", "lost receipt"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			instructionExpiresAfterPush(t, when)
		})
	}
}

func instructionExpiresAfterPush(t *testing.T, when string) {
	t.Helper()
	w := newKindWorld(t, nil, pushMainStep(), tagKindStep())
	w.runner.ending = w.s
	now := runClock().UTC()
	until := now.Add(time.Hour)
	w.runner.now = func() time.Time { return now }
	owner := store.Maker{By: store.MakerOwner}
	if err := w.s.SetShippingInstruction(t.Context(), runEpic, "ship this first", until, owner, now); err != nil {
		t.Fatal(err)
	}
	w.pass()
	chooseShipment(t, w, 0, runEpic)
	push := w.fakes.checks.calls[0]
	if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	nodeGit(t, w.repo, "push", "-q", "origin", push.Revision+":refs/heads/main")
	if when == "lost receipt" {
		endCheckWith(t, w.s, push.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
	} else {
		w.endCheck(push.ID, 0, "pushed", "")
	}
	if when == "after receipt" {
		w.pass()
		queue, err := w.s.ShippingQueue(t.Context(), runEpic, now)
		if err != nil || len(queue) != 1 || queue[0].Direction.Text != "" {
			t.Fatalf("consumed instruction still affects subsequent selection: %v %+v", err, queue)
		}
	}
	now = until
	log := w.pass()
	checks := w.fakes.checks.calls
	if len(checks) != 2 || checks[1].Revision != push.Revision || checks[1].Argv[2] != tagKindStep().Kind {
		t.Fatalf("expiry after the push stranded the release: %s %s", w.flowOf(runEpic).Epic.Parked, log)
	}
	if _, err := w.runner.releaseLaunch(t.Context(), checks[1]); err != nil {
		t.Fatal(err)
	}
	w.endCheck(checks[1].ID, 0, "tagged", "")
	w.pass()
	if w.flowOf(runEpic).Epic.Phase != "released" || len(w.fakes.steps.calls) != 1 {
		t.Fatal("expiry must not repeat the decision after publication")
	}
}

func TestShipperGroupInstructionExpiresAfterPush(t *testing.T) {
	t.Parallel()
	w, _, first, second := pendingPair(t, tagKindStep())
	now := runClock().UTC()
	until := now.Add(time.Hour)
	w.runner.now = func() time.Time { return now }
	owner := store.Maker{By: store.MakerOwner}
	if err := w.s.SetShippingInstruction(
		t.Context(),
		releaseSecondEpic,
		"ship together",
		until,
		owner,
		now,
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if calls := w.fakes.steps.calls; len(calls) != 1 || !strings.Contains(calls[0].Prompt, "ship together") {
		t.Fatal("missing peer direction at selection")
	}
	ids := []string{runEpic, releaseSecondEpic}
	head := passShippingGates(t, w, ids, first, second)
	w.pass()
	push := w.fakes.checks.calls[2]
	if _, err := w.runner.releaseLaunch(t.Context(), push); err != nil {
		t.Fatal(err)
	}
	nodeGit(t, w.repo, "push", "-q", "origin", head+":refs/heads/main")
	w.endCheck(push.ID, 0, "pushed", "")
	now = until
	w.pass()
	if len(w.fakes.checks.calls) != 4 || len(w.fakes.steps.calls) != 1 {
		t.Fatalf("expected just the tag after expiry: %s", w.logs)
	}
	tag := w.fakes.checks.calls[3]
	if _, err := w.runner.releaseLaunch(t.Context(), tag); err != nil {
		t.Fatal(err)
	}
	w.endCheck(tag.ID, 0, "tag v0.1.1 on origin peels to "+head, "")
	w.pass()
	for _, id := range ids {
		flow := w.flowOf(id)
		if flow.Epic.Phase != "released" || len(releaseRunsOf(flow.Releases, store.ReleasePartStep)) != 2 {
			t.Fatalf("missing grouped release for %s: %s", id, flow.Epic.Parked)
		}
	}
}
