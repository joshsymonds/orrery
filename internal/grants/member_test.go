package grants

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMemberDecision(t *testing.T) {
	t.Run("next page", memberNextPage)
	b, s := newBroker(t)
	var timers retryTimers
	b.afterFunc = timers.arm
	b.host = "controller"
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{testHost: nil}
	wakes := make(chan FleetWake, 8)
	b.OnFleetWake(func(w FleetWake) { wakes <- w })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := awakePool(t, "p", 1, "m")
	submit := func() (*call, MemberOffer) {
		t.Helper()
		c := start(ctx, b, fromHost("a", p, testHost))
		if e := c.next(t); e.Position != 1 {
			t.Fatalf("first event %+v", e)
		}
		select {
		case <-wakes:
		case e := <-c.events:
			t.Fatalf("ran before Warden: %+v", e)
		case <-time.After(3 * time.Second):
			t.Fatal("no Warden wake")
		}
		offers := b.MemberOffers()
		if len(offers) != 1 || len(offers[0].Places) != 1 || offers[0].Places[0].Machine != testHost {
			t.Fatalf("offers %+v", offers)
		}
		return c, offers[0]
	}
	c, offer := submit()
	if len(storedGrants(t, s)) != 0 {
		t.Fatal("stored before decision")
	}
	deny := MemberDecision{Token: offer.Token, Choice: "deny", Reason: "busy"}
	if err := b.DecideMembers(ctx, []MemberDecision{deny}); err != nil {
		t.Fatal(err)
	}
	if err := c.finish(
		t,
	); !errors.Is(err, ErrRefused) || !errors.Is(err, ErrMemberDenied) ||
		!strings.Contains(err.Error(), "busy") {
		t.Fatalf("denial: %v", err)
	}
	c, offer = submit()
	if err := b.DecideMembers(ctx, []MemberDecision{deny}); !errors.Is(err, ErrStaleMemberOffer) {
		t.Fatalf("old denial should be stale: %v", err)
	}
	invalid := MemberDecision{Token: offer.Token, Choice: "approve", Place: 2, Reason: "not offered"}
	err := b.DecideMembers(ctx, []MemberDecision{deny, invalid})
	rejected, ok := errors.AsType[*InvalidMemberDecisionError](err)
	if !ok || rejected.Index != 1 || errors.Is(err, ErrStaleMemberOffer) {
		t.Fatalf("stale token masked invalid decision on a live offer: %v", err)
	}
	b.RetainMemberRejection([]string{offer.Token}, "missing ruling")
	b.RetainMemberRejection([]string{deny.Token}, "obsolete")
	pending := b.FleetBoard().First[0]
	if pending.Reason != WaitWarden || AdmitWaives(pending.Reason) ||
		!strings.Contains(pending.MemberRejection, "missing ruling") || b.MemberOffers()[0].Token != offer.Token {
		t.Fatalf("rejection changed authority or stale feedback replaced it: %+v", pending)
	}
	wait := MemberDecision{Token: offer.Token, Choice: "wait", Seconds: 17, Reason: "another job finishing"}
	if err := b.DecideMembers(ctx, []MemberDecision{wait}); err != nil {
		t.Fatal(err)
	}
	if len(b.MemberOffers()) != 0 || len(storedGrants(t, s)) != 0 {
		t.Fatal("deferred request became runnable")
	}
	if b.FleetBoard().First[0].MemberRejection != "" {
		t.Fatal("accepted deferral kept rejection")
	}
	// A new measurement cannot authorize a launch or shorten the wait.
	b.mu.Lock()
	b.waiting[0].expected.PeakBytes++
	b.settleLocked(ctx)
	b.mu.Unlock()
	if len(b.MemberOffers()) != 0 {
		t.Fatal("remeasurement canceled Warden deferral")
	}
	timers.fireAfter(t, 17*time.Second)
	next := b.MemberOffers()
	if len(next) != 1 || next[0].Token == offer.Token || next[0].Expected.PeakBytes != offer.Expected.PeakBytes+1 {
		t.Fatal("deferral did not refresh the offer")
	}
	b.RetainMemberRejection([]string{offer.Token}, "late rejection")
	if b.FleetBoard().First[0].MemberRejection != "" {
		t.Fatal("fresh offer inherited rejection")
	}
	offer = next[0]
	approve := MemberDecision{Token: offer.Token, Choice: "local_required", Place: 1, Reason: "free"}
	if err := b.DecideMembers(ctx, []MemberDecision{approve}); err != nil {
		t.Fatal(err)
	}
	if c.next(t).Grant == nil || len(storedGrants(t, s)) != 1 {
		t.Fatal("no durable grant")
	}
	cancel()
	c.finish(t)
}

func TestMemberControllerIsNotWorker(t *testing.T) {
	b, _ := newBroker(t)
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{testHost: nil}
	if b.memberRequest(&waiter{}) || b.memberRequest(&waiter{req: Request{Host: testHost}}) {
		t.Fatal("controller selected as a member")
	}
}

func TestMemberReconnectRefreshesOffer(t *testing.T) {
	b := brokerWatched(t, openStore(t), nil, nil, newExitFakes())
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{"member": nil}
	b.OnFleetWake(func(FleetWake) {})
	entry := &waiter{
		id:     "old",
		req:    Request{Host: "member", ClientPID: 4242, GrantID: "existing"},
		review: memberReview{token: "prior"},
	}
	b.waiting = []*waiter{entry}
	if err := b.leave(t.Context(), entry, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !entry.unattached || entry.review.token != "" {
		t.Fatal("unattached stream kept its offer")
	}
	b.unwatchLocked(entry)
	entry.unattached = false
	b.settleLocked(t.Context())
	if entry.review.token == "" || entry.review.token == "prior" {
		t.Fatal("no fresh offer on reconnect")
	}
}

// The earlier request's timer expires before Warden takes its next
// page. The unseen request must still get its turn.
func memberNextPage(t *testing.T) {
	b, _ := newBroker(t)
	b.memberAdmission = true
	b.OnFleetWake(func(FleetWake) {})
	first := &waiter{id: "first", reason: WaitWarden}
	second := &waiter{id: "second", reason: WaitWarden}
	b.mu.Lock()
	b.waiting = []*waiter{first, second}
	b.notifyMembersLocked()
	first.review.token = ""
	first.review.deferred = "timer"
	first.review.stop = func() bool { return true }
	b.mu.Unlock()
	b.revisit(first, "timer")
	offers := b.MemberOffers()
	b.mu.Lock()
	b.waiting = nil
	b.mu.Unlock()
	if len(offers) != 2 || offers[0].RequestID != "second" || offers[1].RequestID != "first" {
		t.Fatalf("deferred work jumped ahead of an outstanding offer: %v", offers)
	}
}

func TestMemberReleaseWake(t *testing.T) {
	b, _ := newBroker(t)
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{testHost: nil}
	b.OnFleetWake(func(FleetWake) {})
	b.mu.Lock()
	defer b.mu.Unlock()
	w := &waiter{req: Request{Host: testHost}, reason: WaitWarden}
	b.waiting = []*waiter{w}
	defer func() { b.waiting = nil }()
	w.review.stop = func() bool { return true }
	w.review.deferred = "timer"
	b.memberRoomLocked("other")
	if w.review.stop == nil {
		t.Fatal("unrelated release woke waiter")
	}
	b.memberRoomLocked(testHost)
	b.notifyMembersLocked()
	if w.review.stop != nil || w.review.token == "" || w.review.approved != 0 {
		t.Fatal("release must ask Warden again")
	}
	b.memberRoomLocked(testHost)
	if !w.review.changed {
		t.Fatal("release during a ruling was lost")
	}
}

func TestAfterRelease(t *testing.T) {
	b, _ := newBroker(t)
	b.host = "controller"
	b.hosts = map[string]HostProcesses{testHost: nil}
	b.memberAdmission = true
	b.OnFleetWake(func(FleetWake) {})
	var timers retryTimers
	b.afterFunc = timers.arm
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := awakePool(t, "p", 2, "one", "two")
	firstCtx, stop := context.WithCancel(ctx)
	defer stop()
	first := start(firstCtx, b, fromHost("a", p, testHost))
	first.next(t)
	d := MemberDecision{Choice: "local_fast", Place: 1, Reason: "tiny", Token: b.MemberOffers()[0].Token}
	if err := b.DecideMembers(ctx, []MemberDecision{d}); err != nil {
		t.Fatal(err)
	}
	held := first.next(t).Grant
	if held == nil {
		t.Fatal("no first grant")
	}
	second := start(ctx, b, fromHost("b", p, testHost))
	second.next(t)
	offers := b.MemberOffers()
	if len(offers) != 1 || offers[0].Places[0].AfterGrant != held.ID {
		t.Fatalf("missing condition %+v", offers)
	}
	d = MemberDecision{Choice: "after_release", Place: 1, Seconds: 60, Reason: "when free", Token: offers[0].Token}
	if err := b.DecideMembers(ctx, []MemberDecision{d}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	if len(b.waiting) != 1 {
		b.mu.Unlock()
		t.Fatal("ran early")
	}
	b.freeLocked(&Grant{ID: "unrelated", releasedHost: testHost})
	if b.waiting[0].review.approved != 0 {
		b.mu.Unlock()
		t.Fatal("unrelated grant activated approval")
	}
	b.mu.Unlock()
	stop()
	first.finish(t)
	if second.next(t).Grant == nil {
		t.Fatal("condition did not grant")
	}
	cancel()
	second.finish(t)
}

func TestMemberRejectionCauses(t *testing.T) {
	b, _ := newBroker(t)
	b.host = "controller"
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{testHost: nil}
	for _, tc := range []struct {
		choice  string
		seconds int
		remote  bool
		place   Candidate
		want    string
	}{
		{memberAfter, 5, false, Candidate{}, "after_release condition"},
		{memberFast, 0, true, Candidate{}, "remote-only"},
		{memberRequired, 0, false, Candidate{Machine: testHost, Address: "private"}, "origin candidate"},
	} {
		t.Run(tc.choice, func(t *testing.T) {
			w := &waiter{id: "request", req: Request{Host: testHost, RemoteOnly: tc.remote},
				review: memberReview{token: "offer", places: []Candidate{tc.place}}}
			b.mu.Lock()
			b.waiting = []*waiter{w}
			b.mu.Unlock()
			d := MemberDecision{Token: "offer", Choice: tc.choice, Place: 1, Reason: "private", Seconds: tc.seconds}
			err := b.DecideMembers(t.Context(), []MemberDecision{d})
			rejected, ok := errors.AsType[*InvalidMemberDecisionError](err)
			if !ok || !strings.Contains(rejected.Error(), tc.want) || strings.Contains(err.Error(), "private") {
				t.Errorf("rejection = %v, want %q without private fields", err, tc.want)
			}
			b.mu.Lock()
			b.waiting = nil
			b.mu.Unlock()
		})
	}
}
