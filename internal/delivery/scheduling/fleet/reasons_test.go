package fleet_test

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestQueueDecisionSurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	y.join(hostB())
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "only", "frame")))
	request := job("queued", size(1, 1, 0))
	y.enqueue(request)
	before := y.snapshot()
	d := decision(t, y.round(), request.ID)
	if d.Action != fleet.ActionBlocked || !slices.Contains(codes(d.Reasons), "b:project") {
		t.Fatal(d)
	}
	version := y.snapshot().Version
	y.clock.advance(time.Second)
	y.round()
	if s := y.snapshot(); s.Version != version || s.Epoch != before.Epoch {
		t.Fatal("unchanged explanation rewrote the record or changed placement eligibility", s)
	}

	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "unonly", "frame")))
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	q := y.snapshot().Queue[0]
	if q.LastAction != d.Action || !slices.Equal(q.LastReasons, d.Reasons) {
		t.Fatal("lost the denial after the policy changed", q)
	}

	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "reserve", epoch().Add(time.Hour))))
	wait := decision(t, y.round(), request.ID)
	q = y.snapshot().Queue[0]
	if wait.Action != fleet.ActionWait || q.LastAction != wait.Action || !slices.Equal(q.LastReasons, wait.Reasons) {
		t.Fatal("new planning round did not replace the denial", q, wait)
	}
	_, err := y.Withdraw(ctx, request.ID)
	y.must(err)
	y.enqueue(request)
	if q = y.snapshot().Queue[0]; q.LastAction != "" || len(q.LastReasons) != 0 {
		t.Fatal("fresh enqueue inherited the withdrawn verdict", q)
	}
}

func TestShortLeaseDoesNotRewriteQueue(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.ExpiresAt = epoch().Add(5 * time.Minute)
	y.join(h)
	long := job("long", size(1, 1, 0), lasting(time.Minute, 10*time.Minute))
	cleanup := job("cleanup", size(1, 1, 0), lasting(time.Minute, 5*time.Minute))
	long.Hosts, cleanup.Hosts = []string{h.ID}, []string{h.ID}
	cleanup.Cleanup = time.Minute
	y.enqueue(long, cleanup)

	first := y.round()
	before := y.snapshot()
	y.clock.advance(time.Second)
	second := y.round()
	for _, id := range []string{long.ID, cleanup.ID} {
		d := decision(t, first, id)
		if d.Action != fleet.ActionBlocked || !slices.Equal(codes(d.Reasons), []string{"b:lifetime"}) {
			t.Fatal(d)
		}
		if next := decision(t, second, id); next.Action != d.Action || !slices.Equal(next.Reasons, d.Reasons) {
			t.Errorf("%s changed from %v to %v", id, d, next)
		}
	}
	if after := y.snapshot(); after.Version != before.Version || after.Epoch != before.Epoch {
		t.Errorf("unchanged lease advanced version %d to %d or epoch %d to %d",
			before.Version, after.Version, before.Epoch, after.Epoch)
	}

	h.ExpiresAt = y.clock.now().Add(cleanup.Limit + cleanup.Cleanup)
	y.must(y.SetHost(t.Context(), h))
	renewed := y.round()
	admitted(t, renewed, cleanup.ID)
	if d := decision(t, renewed, long.ID); d.Action != fleet.ActionBlocked {
		t.Fatal(d)
	}
}

func TestQueueVoidSupersedesEarlierDecision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	y.join(hostB())
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "only", "frame")))
	y.enqueue(job("waiting", size(1, 1, 0)))
	if d := decision(t, y.round(), "waiting"); d.Action != fleet.ActionBlocked {
		t.Fatal(d)
	}
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "unonly", "frame")))
	admitted(t, y.round(), "waiting")
	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "reserve", epoch().Add(time.Hour))))
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	q := y.snapshot().Queue[0]
	if q.LastAction != "" || len(q.LastReasons) != 0 || !slices.Contains(codes(q.LastVoid), "b:reserved") {
		t.Fatal("voided admission revived the earlier denial", q)
	}
}
