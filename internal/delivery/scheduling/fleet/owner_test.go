package fleet_test

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func (y *yard) policyChange(host, action string, until time.Time) fleet.PolicyChange {
	y.t.Helper()
	for _, h := range y.snapshot().Hosts {
		if h.Host.ID == host {
			return fleet.PolicyChange{
				Host:     host,
				Action:   action,
				Until:    until,
				Revision: h.Owner.Revision,
				Message:  host + action + until.String(),
			}
		}
	}
	y.t.Fatal("missing host", host)
	return fleet.PolicyChange{}
}

func TestOwnerReservationRecovers(t *testing.T) {
	t.Parallel()
	for _, drain := range []bool{false, true} {
		y := newYard(t)
		ctx := t.Context()
		b := hostB()
		b.Projects = nil
		y.join(hostA(), b)
		y.must(y.ApplyPolicy(ctx, y.changeProject("b", "exclude", "orrery")))
		y.enqueue(job("existing", size(1, 1, 0)), job("waiting", size(1, 1, 0)))
		first := y.round()
		y.launch(admitted(t, first, "existing"))
		y.must(y.ApplyPolicy(ctx, y.policyChange("a", "light", time.Time{})))
		until := epoch().Add(3 * time.Hour)
		change := y.policyChange("a", "reserve", until)
		y.must(y.ApplyPolicy(ctx, change))
		y.must(y.ApplyPolicy(ctx, change))
		if drain {
			y.must(y.Drain(ctx, "a", time.Time{}))
		}
		if live := y.snapshot().Live; len(live) != 1 || live[0].Phase != fleet.Running ||
			live[0].Request.ID != "existing" {
			t.Fatal(live)
		}
		y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
		y.clock.advance(until.Sub(y.clock.now()) - time.Millisecond)
		for _, o := range y.seen {
			y.report(o)
		}
		r := y.round()
		reasons := codes(decision(t, r, "waiting").Reasons)
		if !r.NextWake.Equal(until) || len(r.Admitted) != 0 || !slices.Contains(reasons, "a:reserved") ||
			!slices.Contains(reasons, "b:project") {
			t.Fatal(r, reasons)
		}
		y.pass(time.Millisecond)
		r = y.round()
		if drain {
			if len(r.Admitted) != 0 || !slices.Contains(codes(decision(t, r, "waiting").Reasons), "a:draining") {
				t.Fatal(r)
			}
			y.must(y.Resume(ctx, "a"))
			r = y.round()
		}
		wantPlaced(t, r, map[string]string{"waiting": "a"})
		if h := y.snapshot().Hosts[0]; !h.Owner.Light || !h.Owner.ReservedUntil.IsZero() {
			t.Fatal(h)
		}
	}
}

func TestOwnerLightFallbackAndCancellation(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	ctx := t.Context()
	alt := hostB()
	alt.ID = "c"
	y.join(hostB(), alt)
	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "light", time.Time{})))
	y.enqueue(job("ordinary", size(4, 1, 0)))
	wantPlaced(t, y.round(), map[string]string{"ordinary": "c"})
	y.report(fleet.Observation{Host: "b", Boot: "b-boot-1", Unmanaged: size(2, 1, 0)})
	y.enqueue(job("heavy", size(3, 1, 0)), job("small", size(1, 1, 0), lasting(time.Second, time.Second)))
	r := y.round()
	wantPlaced(t, r, map[string]string{"small": "b"})
	if !slices.Contains(codes(decision(t, r, "heavy").Reasons), "b:capacity") {
		t.Fatal(r)
	}
	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "reserve", epoch().Add(time.Hour))))
	cancel := y.policyChange("b", "cancel", time.Time{})
	y.must(y.Drain(ctx, "b", time.Time{}))
	y.must(y.ApplyPolicy(ctx, cancel))
	if h := y.snapshot().Hosts[0]; !h.Owner.Light || !h.Draining || !h.Owner.ReservedUntil.IsZero() {
		t.Fatal(h)
	}
	y.must(y.Resume(ctx, "b"))
	wantPlaced(t, y.round(), map[string]string{"small": "b"})
	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "reserve", epoch().Add(2*time.Hour))))
	wantErr(t, "stale cancellation", y.ApplyPolicy(ctx, cancel), fleet.ErrStale)
}

func TestOwnerReservationVoidsChooserFallback(t *testing.T) {
	t.Parallel()
	y := spendOrWait(t)
	offer := y.round().Offer
	choice := fleet.Choice{Offer: offer.ID, Option: offer.Default, Reason: "fallback"}
	y.must(y.ApplyPolicy(t.Context(), y.policyChange("paid", "reserve", epoch().Add(time.Hour))))
	_, err := y.Choose(t.Context(), choice)
	wantErr(t, "stale default", err, fleet.ErrStale)
	y.pass(y.policy.DecideWithin)
	r := y.round()
	if len(r.Admitted) != 0 || !slices.Contains(codes(decision(t, r, "contested").Reasons), "paid:reserved") {
		t.Fatal(r)
	}
}

func (y *yard) changeProject(host, action, projectID string) fleet.PolicyChange {
	y.t.Helper()
	c := y.policyChange(host, action, time.Time{})
	c.Project = projectID
	c.Message += projectID
	return c
}

func TestProjectRulesRecoverAndFence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	y.join(hostB())
	y.must(y.ApplyPolicy(ctx, y.policyChange("b", "light", time.Time{})))
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "prefer", "frame")))
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "exclude", "third")))
	y.enqueue(job("active", size(1, 1, 0)), job("pending", size(1, 1, 0)), job("held", size(1, 1, 0), pinnedTo("b")))
	r := y.round()
	a := admitted(t, r, "active")
	pending := admitted(t, r, "pending")
	_, err := y.Launch(ctx, a.Ticket, a.Boot)
	y.must(err)
	_, err = y.Launch(ctx, pending.Ticket, pending.Boot)
	y.must(err)
	y.must(y.BeginProbe(ctx, a.Ticket))
	only := y.changeProject("b", "only", "frame")
	wantErr(t, "uncertain start", y.ApplyPolicy(ctx, only), fleet.ErrBusy)
	_, err = y.Started(ctx, a.Ticket)
	y.must(err)
	y.must(y.ApplyPolicy(ctx, only))
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	y.must(y.ApplyPolicy(ctx, only))
	wantErr(t, "only excluded", y.ApplyPolicy(ctx, y.changeProject("b", "only", "third")), fleet.ErrInvalid)
	wantErr(t, "exclude exclusive", y.ApplyPolicy(ctx, y.changeProject("b", "exclude", "frame")), fleet.ErrInvalid)
	wantErr(t, "clear wrong project", y.ApplyPolicy(ctx, y.changeProject("b", "unonly", "other")), fleet.ErrStale)
	wantErr(t, "transfer", y.CheckTransfer(ctx, "b", "orrery"), fleet.ErrFenced)
	y.must(y.CheckTransfer(ctx, "b", "frame"))
	if y.BeginProbe(ctx, pending.Ticket) == nil || y.CheckStart(ctx, pending.Ticket) == nil {
		t.Fatal("allowed launch after hard restriction")
	}
	live := y.snapshot().Live
	phases := make(map[fleet.Ticket]fleet.Phase, len(live))
	for _, reservation := range live {
		phases[reservation.Ticket] = reservation.Phase
	}
	if len(live) != 2 || phases[a.Ticket] != fleet.Running || phases[pending.Ticket] != fleet.Launched {
		t.Fatalf("got %d live %v, want %v running and %v launched", len(live), phases, a.Ticket, pending.Ticket)
	}
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "only", "other")))
	wantErr(t, "stale replacement", y.ApplyPolicy(ctx, only), fleet.ErrStale)
	wantErr(t, "previous exclusive", y.CheckTransfer(ctx, "b", "frame"), fleet.ErrFenced)
	y.must(y.CheckTransfer(ctx, "b", "other"))
	d := decision(t, y.round(), "held")
	if d.Action != fleet.ActionBlocked || !slices.Contains(codes(d.Reasons), "b:project") {
		t.Fatal(d)
	}
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "unonly", "other")))
	p := y.snapshot().Hosts[0].Owner
	if !p.Light || !slices.Equal(p.Preferred, []string{"frame"}) || p.ProjectReason("third") == nil {
		t.Fatal(p)
	}
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "unprefer", "frame")))
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "unexclude", "third")))
	p = y.snapshot().Hosts[0].Owner
	if len(p.Preferred)+len(p.Excluded) != 0 || !p.Light {
		t.Fatal(p)
	}
	wantPlaced(t, y.round(), map[string]string{"held": "b"})
}
