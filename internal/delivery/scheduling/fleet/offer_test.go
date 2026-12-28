package fleet_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

// spendOrWait leaves one job a choice between a priced host now and the free host in ten minutes. A second job that
// has only one sensible place keeps it from being the whole queue.
func spendOrWait(t *testing.T) *yard {
	t.Helper()
	y := newYard(t, offering)
	y.join(hostB())
	y.enqueue(job("running", size(4, 8, 0)))
	y.launch(admitted(t, y.round(), "running"))
	paid := fleet.Host{ID: "paid", Platform: "linux/amd64", Capacity: size(4, 8, 0), Projects: []string{"orrery"},
		MicrosPerHour: 300_000}
	y.join(hostA(), paid)
	y.must(y.SetBudget(t.Context(), "design", 1_000_000))
	y.enqueue(job("gpu", size(8, 12, 1)))
	y.enqueue(job("contested", size(4, 8, 0), func(r *fleet.Request) { r.Budget = "design" }))
	return y
}

func optionStarting(t *testing.T, o *fleet.Offer, request string, starts bool) fleet.Option {
	t.Helper()
	i := slices.IndexFunc(o.Options, func(x fleet.Option) bool {
		return starts == slices.ContainsFunc(x.Start, func(p fleet.Placement) bool { return p.Request == request })
	})
	if i < 0 {
		t.Fatalf("no option with %s started %t: %+v", request, starts, o.Options)
	}
	return o.Options[i]
}

func TestRoutinePlacementMakesNoOffer(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	y.join(hostA(), hostB())
	y.enqueue(job("test", size(4, 8, 0)), job("gpu", size(6, 12, 1)), job("extra", size(2, 4, 0)))
	if r := y.round(); r.Offer != nil || len(r.Admitted) != 3 {
		t.Errorf("round = %+v, want three starts and no offer", r)
	}
}

func TestTradeoffIsOfferedAndTheChoiceCarriedOut(t *testing.T) {
	t.Parallel()
	for _, spend := range []bool{true, false} {
		y := spendOrWait(t)
		r := y.round()
		wantPlaced(t, r, map[string]string{"gpu": "a"})
		if r.Offer == nil || decision(t, r, "contested").Action != fleet.ActionOffered {
			t.Fatalf("round = %+v, want an offer", r)
		}
		if n := len(r.Offer.Options); n < 2 || n > 4 || len(r.Offer.Contenders) != 1 {
			t.Errorf("offer = %+v", r.Offer)
		}
		if again := y.round(); again.Offer == nil || again.Offer.ID != r.Offer.ID || again.Epoch != r.Epoch {
			t.Errorf("an unanswered offer changed to %+v", again.Offer)
		}
		choice := fleet.Choice{Offer: r.Offer.ID, Option: optionStarting(t, r.Offer, "contested", spend).ID,
			Reason: "judged"}
		var first fleet.Reservation
		for attempt := range 2 {
			got, err := y.Choose(t.Context(), choice)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 1}[spend]; len(got) != want {
				t.Fatalf("choice admitted %+v, want %d", got, want)
			}
			if !spend {
				continue
			}
			a := got[0]
			if a.Request.ID != "contested" || a.Host != "paid" || !strings.Contains(a.Why, choice.Reason) {
				t.Errorf("choice admitted %s on %s with explanation %q", a.Request.ID, a.Host, a.Why)
			}
			if attempt == 0 {
				first = a
			} else if a.Ticket != first.Ticket || a.Why != first.Why {
				t.Errorf("replay returned %+v with %q, want %+v with %q", a.Ticket, a.Why, first.Ticket, first.Why)
			}
		}
		r = y.round()
		if r.Offer != nil || len(r.Admitted) != 0 {
			t.Errorf("the settled choice was reopened: %+v", r)
		}
		if !spend {
			d := decision(t, r, "contested")
			if !slices.Contains(codes(d.Reasons), "paid:declined") || !d.Earliest.Equal(epoch().Add(10*time.Minute)) {
				t.Errorf("declined work = %+v", d)
			}
		}
	}
}

func TestStaleAndInventedChoicesAreRefused(t *testing.T) {
	t.Parallel()
	y := spendOrWait(t)
	offer := y.round().Offer
	spend := optionStarting(t, offer, "contested", true).ID
	_, err := y.Choose(t.Context(), fleet.Choice{Offer: offer.ID, Option: "rm -rf"})
	wantErr(t, "an option that was not offered", err, fleet.ErrInvalid)
	y.must(y.Drain(t.Context(), "paid", time.Time{}))
	_, err = y.Choose(t.Context(), fleet.Choice{Offer: offer.ID, Option: spend})
	wantErr(t, "a choice after the host drained", err, fleet.ErrStale)
	if live := y.snapshot().Live; len(live) != 2 {
		t.Errorf("a refused choice left %+v", live)
	}
	// A new request can outrank the contested one, so the old plans no longer count even though they still fit.
	y = spendOrWait(t)
	offer = y.round().Offer
	y.enqueue(job("urgent", size(4, 8, 0), func(r *fleet.Request) { r.Priority = 5 }))
	_, err = y.Choose(t.Context(), fleet.Choice{Offer: offer.ID, Option: spend})
	wantErr(t, "a choice after urgent work arrived", err, fleet.ErrStale)
	// Aging observations alone also invalidate a start.
	y = spendOrWait(t)
	offer = y.round().Offer
	y.clock.advance(2 * time.Minute)
	_, err = y.Choose(t.Context(), fleet.Choice{Offer: offer.ID, Option: spend})
	wantErr(t, "a choice on an unobserved host", err, fleet.ErrStale)
}

func TestUnansweredOfferTakesTheDefault(t *testing.T) {
	t.Parallel()
	y := spendOrWait(t)
	first := y.round()
	if want := y.clock.now().Add(30 * time.Second); !first.NextWake.Equal(want) || !first.Offer.DecideBy.Equal(want) {
		t.Errorf("next wake = %v, decide by %v; want %v", first.NextWake, first.Offer.DecideBy, want)
	}
	// A material event replaces the offer. It does not extend the time allowed.
	y.pass(20 * time.Second)
	y.enqueue(job("later", size(8, 8, 0)))
	second := y.round()
	if second.Offer == nil || second.Offer.ID == first.Offer.ID || !second.Offer.DecideBy.Equal(first.Offer.DecideBy) {
		t.Fatalf("replacement offer = %+v", second.Offer)
	}
	y.pass(10 * time.Second)
	r := y.round()
	wantPlaced(t, r, map[string]string{"contested": "paid"})
	if r.Offer != nil {
		t.Errorf("an expired choice was offered again: %+v", r.Offer)
	}
}

func TestOfferIsBoundedForAChooser(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	b := hostB()
	b.MicrosPerHour = 60_000
	y.join(b, hostA())
	y.must(y.SetBudget(t.Context(), "design", 1_000_000_000))
	for i := range 200 {
		y.enqueue(job("job-"+string(rune('a'+i/26))+string(rune('a'+i%26)), size(int64(1+i%4), 1, 0),
			func(r *fleet.Request) { r.Budget = "design" }))
	}
	r := y.round()
	if len(r.Decisions) != 200 {
		t.Errorf("%d decisions for 200 requests", len(r.Decisions))
	}
	if r.Offer == nil {
		t.Fatal("no offer between spending and waiting")
	}
	data, err := json.Marshal(r.Offer)
	if err != nil || len(data) > 16<<10 || len(r.Offer.Contenders) > 10 || len(r.Offer.Options) > 4 {
		t.Errorf("offer of %d bytes, %d contenders and %d options: %v",
			len(data), len(r.Offer.Contenders), len(r.Offer.Options), err)
	}
}
