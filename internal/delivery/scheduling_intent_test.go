package delivery

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestWithdrawSubscriberCompletesCaptureWait(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	snap, err := f.ledger.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	q := snap.Queue[0].Request
	if q.Inputs[0].Bytes <= 0 {
		t.Error("missing source transfer size")
	}
	if q.SetupStorage < 2*q.Inputs[0].Bytes {
		t.Error("no storage reserved for setup")
	}
	s := f.state(t)
	a := s.attempt("second")
	if err := s.wait(
		s.invocation(a.Actor),
		&v1.Signal{Event: "capture:second", Detail: "need outcome"},
		false,
		&v1.ActResponse{Id: "wait"},
	); err != nil {
		t.Fatal(err)
	}
	cancelAttempt(a, stopped)
	if err := f.advanceAttempt(t.Context(), s, a); err != nil {
		t.Fatal(err)
	}
	saved := f.state(t)
	if !saved.Waits[len(saved.Waits)-1].Satisfied || saved.attempt("second").Ended == 0 ||
		saved.attempt("first").Ended != 0 {
		t.Fatal("detaching a subscriber must answer its wait and leave the producer running")
	}
}

func TestQueueUpdatesNumericDetails(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	a := &v1.CommandAttempt{
		Id:        "q",
		Execution: "q",
		Status:    status(pending, "queued", "q", 1),
		Placement: &v1.ProcessPlacement{Outcome: ranHere},
	}
	snap := fleet.Snapshot{Queue: []fleet.Queued{{Request: fleet.Request{ID: "q", Design: "d"}}}}
	for _, code := range []fleet.ReasonCode{fleet.ReasonCapability, fleet.ReasonBudget, fleet.ReasonQuiet} {
		for _, detail := range []string{"value 1.0", "value 2.0"} {
			c.publishRound(
				fleet.Round{
					Decisions: []fleet.Decision{
						{
							Action:  fleet.ActionBlocked,
							Request: "q",
							Reasons: []fleet.Reason{{Host: "h", Code: code, Detail: detail}},
						},
					},
				},
				snap,
			)
			c.showQueue(a)
			if !strings.Contains(a.Placement.Reason, detail) || !strings.Contains(a.Status.Condition.Reason, detail) {
				t.Errorf("%s still shows %s", code, a.Placement.Reason)
			}
		}
	}
}

func TestOutputPathSet(t *testing.T) {
	for _, paths := range [][]string{{"a/b", "a.", "a"}, {"a/b", "a/b"}} {
		if distinctOutputs(paths) == nil {
			t.Fatal(paths)
		}
	}
	if err := distinctOutputs([]string{"a/b", "a.", "a/other"}); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyReusableCommandsIgnored(t *testing.T) {
	p := &v1.SchedulingPolicy{Reusable: []*v1.ReusableCommand{
		{Argv: []string{"true"}}, {Argv: []string{"true"}}, {FreshSeconds: -1},
	}}
	if err := checkPolicy(p); err != nil {
		t.Fatal(err)
	}
}

func TestJoinLaunchTerms(t *testing.T) {
	f := claimedPair(t)
	ctx := t.Context()
	for id, q := range map[string]*v1.Schedule{
		"limited":    {MaxMicros: 1},
		"repeatable": {Repeatable: true},
	} {
		q.Cpus, q.MemoryMib, q.Reuse = 1, 512, true
		if _, err := f.capture(
			ctx,
			f.Controller,
			engineer,
			id,
			&v1.Capture{Argv: []string{"true"}, Schedule: q},
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	if s.attempt("second").Placement.Outcome != joinedRun {
		t.Fatal("lost compatible join")
	}
	for _, id := range []string{"limited", "repeatable"} {
		if p := s.attempt(id).Placement; p.Outcome != ranHere {
			t.Errorf("%s can inherit incompatible launch terms: %v", id, p)
		}
	}
}

type heldChoice struct{ calls chan context.Context }

func (h heldChoice) Call(ctx context.Context, _, _ string) (json.RawMessage, error) {
	h.calls <- ctx
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSupersededChoiceStops(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	h := heldChoice{make(chan context.Context, 2)}
	c.Scheduler = h
	ctx, cancel := context.WithCancel(t.Context())
	defer c.wg.Wait()
	defer cancel()
	offer := func(id string) *fleet.Offer {
		cpu := fleet.Resources{MilliCPU: 1000}
		return &fleet.Offer{
			ID: id, DecideBy: c.now().Add(time.Minute), Default: "a",
			Contenders: []fleet.Contender{{Request: "job", Need: cpu}},
			Hosts:      []fleet.HostBrief{{Host: "a", Free: cpu}, {Host: "b", Free: cpu}},
			Options: []fleet.Option{
				{ID: "a", Start: []fleet.Placement{{Request: "job", Host: "a"}}},
				{ID: "b", Start: []fleet.Placement{{Request: "job", Host: "b"}}},
			},
		}
	}
	c.ask(ctx, offer("first"))
	guard, stop := waittest.Guard(t)
	defer stop()
	var old context.Context
	select {
	case old = <-h.calls:
	case <-guard:
		t.Fatal("Scheduler never received the first offer")
	}
	c.ask(ctx, offer("next"))
	if old.Err() == nil {
		t.Fatal("stale call still active")
	}
}

func TestSharedEvidenceBudget(t *testing.T) {
	o := &order{Schedule: &v1.Schedule{}}
	if slack := inputsOf(o, "").Limits.OutputBytes - outputLimit; slack < capture.MaxText {
		t.Fatalf("a full artifact leaves %d bytes for the worker log, want at least %d", slack, capture.MaxText)
	}
}

// Fleet recovery can precede Design reconciliation. The subscription list
// can still contain consumers that no longer have authority to launch.
func TestRecoveredDispatchNeedsLiveConsumer(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	s := f.state(t)
	run := s.attempt("first").Execution
	check := func(want bool) {
		t.Helper()
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
		if got, err := f.wantedElsewhere(ctx, "another", run); err != nil || got != want {
			t.Errorf("generation %d, execution %s, wanted %v, want %v: %v", s.Generation, s.Execution, got, want, err)
		}
	}
	s.Execution = paused
	check(false)
	s.Execution = active
	s.Generation++
	check(false)
	s.Generation--
	cancelAttempt(s.attempt("first"), stopped)
	check(true)
	cancelAttempt(s.attempt("second"), stopped)
	check(false)
}

func TestIdleFleetGrants(t *testing.T) {
	f, s, _ := pendingRevocation(t)
	ctx := t.Context()
	h := fleet.Host{ID: "worker", Platform: "linux", Capacity: resources(1, 1, 0, nil)}
	if err := f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		if _, err := f.placeRound(ctx); err != nil {
			t.Fatal(err)
		}
		view, err := f.fleetView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := view.Hosts[0].Projects; got != want {
			t.Errorf("idle host reports %d projects, want %d", got, want)
		}
	}
	check(1)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestScheduleDuration(t *testing.T) {
	t.Parallel()
	q := &v1.Schedule{Cpus: 1, MemoryMib: 1, Seconds: int64((time.Duration(1<<63-1) - cleanupTime) / time.Second)}
	if err := checkSchedule(q); err != nil {
		t.Fatal(err)
	}
	q.Seconds++
	if checkSchedule(q) == nil {
		t.Fatal("accepted a limit that overflows with cleanup")
	}
}
