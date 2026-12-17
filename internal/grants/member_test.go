package grants

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMemberDecision(t *testing.T) {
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
	if err := b.DecideMembers(ctx, []MemberDecision{deny}); err == nil {
		t.Fatal("old denial reused")
	}
	wait := MemberDecision{Token: offer.Token, Choice: "wait", Seconds: 17, Reason: "another job finishing"}
	if err := b.DecideMembers(ctx, []MemberDecision{wait}); err != nil {
		t.Fatal(err)
	}
	if len(b.MemberOffers()) != 0 || len(storedGrants(t, s)) != 0 {
		t.Fatal("deferred request became runnable")
	}
	timers.fireAfter(t, 17*time.Second)
	next := b.MemberOffers()
	if len(next) != 1 || next[0].Token == offer.Token {
		t.Fatal("deferral did not refresh the offer")
	}
	offer = next[0]
	approve := MemberDecision{Token: offer.Token, Choice: "approve", Place: 1, Reason: "free"}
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
