package grants

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
)

// assertRuled checks that e is the ruling want, sent alone: no grant, no stop and no position.
func assertRuled(t *testing.T, e Event, want RunStop) {
	t.Helper()
	if e.Ruled == nil || *e.Ruled != want || e.Grant != nil || len(e.Stop) != 0 {
		t.Fatalf("event = %+v, want the ruling %+v alone", e, want)
	}
}

// exceptionalRun is a granted run of project a holding the only member of a pool of cap 1, with a request of project b
// queued behind it. endHolder and endBehind end the two calls, as their contexts do.
type exceptionalRun struct {
	holder    *call
	endHolder context.CancelFunc
	grant     *Grant
	behind    *call
	endBehind context.CancelFunc
}

// startExceptionalRun starts the run of project a on b, granted the member of p, and the request of project b behind it.
func startExceptionalRun(t *testing.T, b *Broker, p pools.Pool) exceptionalRun {
	t.Helper()
	holderCtx, endHolder := context.WithCancel(t.Context())
	holder := start(holderCtx, b, request("a", p, 1))
	if e := holder.next(t); e.Position != 1 {
		t.Fatalf("holder event = %+v, want position 1", e)
	}
	grant := holder.next(t).Grant
	if grant == nil {
		t.Fatal("holder got no grant")
	}
	behindCtx, endBehind := context.WithCancel(t.Context())
	behind := start(behindCtx, b, request("b", p, 1))
	if e := behind.next(t); e.Position != 1 {
		t.Fatalf("behind event = %+v, want position 1 while the run holds the member", e)
	}
	return exceptionalRun{holder: holder, endHolder: endHolder, grant: grant, behind: behind, endBehind: endBehind}
}

// rulingOf returns the ruling that stops the granted run with grant id, or nil when none does.
func rulingOf(b *Broker, id string) *RunStop {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.holderLocked(id).ruling
}

// TestExceptionalRunChoicesStopRerunsAtItsPlace checks a ruling that reruns the run on its own host. The call receives
// the ruling alone, and once the call ends the request is requeued at its place, ahead of the request behind it. Its
// client's reclaim is granted a new grant of the same member, and the request behind it still waits.
func TestExceptionalRunChoicesStopRerunsAtItsPlace(t *testing.T) {
	b := brokerWatched(t, openStore(t), nil, nil, newExitFakes())
	p := awakePool(t, "p", 1, "m1")
	run := startExceptionalRun(t, b, p)
	ruling := RunStop{Grant: run.grant.ID, Reason: "past its failure point"}
	if err := b.StopRun(ruling); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	assertRuled(t, run.holder.next(t), ruling)

	run.endHolder()
	if err := run.holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if got := queuedProjects(b); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("queued = %v, want the rerun request ahead of the request behind it", got)
	}

	reclaimCtx, endReclaim := context.WithCancel(t.Context())
	reclaim := start(reclaimCtx, b, Request{Project: "a", ClientPID: 4242, GrantID: run.grant.ID})
	if e := reclaim.next(t); e.Position != 1 {
		t.Fatalf("reclaim event = %+v, want position 1, the rerun request's old place", e)
	}
	regranted := reclaim.next(t).Grant
	if regranted == nil || regranted.ID == run.grant.ID || !slices.Equal(regranted.Members, run.grant.Members) {
		t.Fatalf("reclaim got %+v, want a new grant of %+v", regranted, run.grant.Members)
	}
	if got := queuedProjects(b); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("queued = %v after the reclaim is granted, want only the request behind it", got)
	}

	endReclaim()
	if err := reclaim.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaim Acquire = %v, want context.Canceled", err)
	}
	run.endBehind()
	if err := run.behind.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("behind Acquire = %v, want context.Canceled", err)
	}
}

// TestExceptionalRunChoicesStopMovesToHost checks a ruling that moves the run to a host. The call receives the ruling
// naming that host, and nothing is requeued: the call's members are freed when it ends, the request behind it is granted
// them, and a reclaim of the old grant finds no grant.
func TestExceptionalRunChoicesStopMovesToHost(t *testing.T) {
	s := openStore(t)
	b := brokerWatched(t, s, nil, nil, newExitFakes())
	p := awakePool(t, "p", 1, "m1")
	run := startExceptionalRun(t, b, p)
	ruling := RunStop{Grant: run.grant.ID, Host: otherHost, Reason: "move past its disaster point"}
	if err := b.StopRun(ruling); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	assertRuled(t, run.holder.next(t), ruling)

	run.endHolder()
	if err := run.holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if got := queuedProjects(b); len(got) != 0 {
		t.Fatalf("queued = %v after the moved run ended, want nothing requeued", got)
	}
	granted := run.behind.next(t).Grant
	if granted == nil || !slices.Equal(granted.Members, run.grant.Members) {
		t.Fatalf("request behind got %+v, want the member the moved run freed, %+v", granted, run.grant.Members)
	}
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != granted.ID {
		t.Fatalf("stored grants = %+v, want only the grant %s of the request behind", rows, granted.ID)
	}

	reclaimCtx, endReclaim := context.WithCancel(t.Context())
	reclaim := start(reclaimCtx, b, Request{Project: "a", ClientPID: 4242, GrantID: run.grant.ID})
	if err := reclaim.finish(t); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("reclaim of the moved run = %v, want ErrNoGrant", err)
	}
	endReclaim()
	run.endBehind()
	if err := run.behind.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("behind Acquire = %v, want context.Canceled", err)
	}
}

// TestExceptionalRunChoicesStopEnds checks a ruling that ends the run. The call receives the ruling with End set, nothing
// is requeued, the member is freed for the request behind, and the stored grant is gone.
func TestExceptionalRunChoicesStopEnds(t *testing.T) {
	s := openStore(t)
	b := brokerWatched(t, s, nil, nil, newExitFakes())
	p := awakePool(t, "p", 1, "m1")
	run := startExceptionalRun(t, b, p)
	ruling := RunStop{Grant: run.grant.ID, End: true, Reason: "ended past its disaster point"}
	if err := b.StopRun(ruling); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	assertRuled(t, run.holder.next(t), ruling)

	run.endHolder()
	if err := run.holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if got := queuedProjects(b); len(got) != 0 {
		t.Fatalf("queued = %v after the ended run ended, want nothing requeued", got)
	}
	granted := run.behind.next(t).Grant
	if granted == nil || !slices.Equal(granted.Members, run.grant.Members) {
		t.Fatalf("request behind got %+v, want the member the ended run freed, %+v", granted, run.grant.Members)
	}
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != granted.ID {
		t.Fatalf("stored grants = %+v, want only the grant %s of the request behind", rows, granted.ID)
	}

	reclaimCtx, endReclaim := context.WithCancel(t.Context())
	reclaim := start(reclaimCtx, b, Request{Project: "a", ClientPID: 4242, GrantID: run.grant.ID})
	if err := reclaim.finish(t); !errors.Is(err, ErrNoGrant) {
		t.Fatalf("reclaim of the ended run = %v, want ErrNoGrant", err)
	}
	endReclaim()
	run.endBehind()
	if err := run.behind.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("behind Acquire = %v, want context.Canceled", err)
	}
}

// TestExceptionalRunChoicesStopRefusesNotRunning checks what StopRun refuses. A grant id no granted run has is refused
// with ErrNotRunning, and so is a run a rerun requeued, which is no longer granted. A grant already stopping is left as
// it is and returns nil, so the first ruling is the one its call receives. After Close StopRun returns ErrClosed.
func TestExceptionalRunChoicesStopRefusesNotRunning(t *testing.T) {
	b := brokerWatched(t, openStore(t), nil, nil, newExitFakes())
	p := awakePool(t, "p", 1, "m1")
	run := startExceptionalRun(t, b, p)
	if err := b.StopRun(RunStop{Grant: "no-such-grant"}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("StopRun of an unknown grant = %v, want ErrNotRunning", err)
	}

	first := RunStop{Grant: run.grant.ID, Reason: "first ruling"}
	if err := b.StopRun(first); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	if err := b.StopRun(RunStop{Grant: run.grant.ID, Host: otherHost, Reason: "second ruling"}); err != nil {
		t.Fatalf("StopRun of a grant already stopping = %v, want nil", err)
	}
	if got := rulingOf(b, run.grant.ID); got == nil || *got != first {
		t.Fatalf("ruling of the stopping grant = %+v, want the first ruling %+v", got, first)
	}
	assertRuled(t, run.holder.next(t), first)

	run.endHolder()
	if err := run.holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	if err := b.StopRun(first); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("StopRun of a requeued run = %v, want ErrNotRunning", err)
	}

	b.Close()
	if err := b.StopRun(first); !errors.Is(err, ErrClosed) {
		t.Fatalf("StopRun after Close = %v, want ErrClosed", err)
	}
	run.endBehind()
	if err := run.behind.finish(t); !errors.Is(err, ErrClosed) {
		t.Fatalf("behind Acquire after Close = %v, want ErrClosed", err)
	}
}
