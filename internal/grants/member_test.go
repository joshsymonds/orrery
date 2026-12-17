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
	b.memberAdmission = true
	b.hosts = map[string]HostProcesses{testHost: nil}
	wakes := make(chan FleetWake, 8)
	b.OnFleetWake(func(w FleetWake) { wakes <- w })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := awakePool(t, "p", 1, "m")
	submit := func() (*call, MemberOffer) {
		t.Helper()
		c := start(ctx, b, request("a", p, 1))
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
	if err := c.finish(t); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "busy") {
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
