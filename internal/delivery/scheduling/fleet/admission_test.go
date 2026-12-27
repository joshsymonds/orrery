package fleet_test

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestAdmissionPriceChange(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostA()
	h.MicrosPerHour = 3600
	y.join(h)
	q := job("paid", size(4, 1, 0))
	q.Budget = "build"
	y.must(y.SetBudget(t.Context(), q.Budget, 10000))
	y.enqueue(q)
	r := admitted(t, y.round(), q.ID)
	h.MicrosPerHour = 7200
	y.must(y.SetHost(t.Context(), h))
	g, err := y.Launch(t.Context(), r.Ticket, r.Boot)
	var refused *fleet.IneligibleError
	if !errors.As(err, &refused) || g.First {
		t.Fatalf("old price granted %v, error %v", g.First, err)
	}
	if next := admitted(t, y.round(), q.ID); next.CeilingMicros != 1200 || next.Ticket == r.Ticket {
		t.Fatalf("replacement %+v", next)
	}
}

func TestAdmissionObservationOrder(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA())
	y.enqueue(job("live", size(1, 1, 0)))
	y.launch(admitted(t, y.round(), "live"))
	_, err := y.Observe(t.Context(), fleet.Observation{Host: "a", Boot: "unseen", At: epoch().Add(-time.Second)})
	wantErr(t, "delayed report from another boot", err, fleet.ErrStale)
	if len(y.snapshot().Live) != 1 {
		t.Fatal("older observation interrupted live work")
	}
	for i := range 10 {
		y.clock.advance(time.Second)
		y.report(fleet.Observation{Host: "a", Boot: strconv.Itoa(i)})
	}
	_, err = y.Observe(t.Context(), fleet.Observation{Host: "a", Boot: "a-boot-1", At: y.clock.now()})
	wantErr(t, "retired boot after ten replacements", err, fleet.ErrStale)
}

func TestAdmissionCostWrap(t *testing.T) {
	t.Parallel()
	for _, hourly := range []int64{math.MaxInt64, 18_446_744_073_710} {
		y := newYard(t)
		h := hostA()
		h.MicrosPerHour = hourly
		y.join(h)
		q := job("expensive", h.Capacity, quiet)
		q.Budget = "limited"
		y.must(y.SetBudget(t.Context(), q.Budget, 1))
		y.enqueue(q)
		if len(y.round().Admitted) > 0 {
			t.Errorf("admitted a third of an hour at %d micros/hour for one micro", hourly)
		}
	}
}

func TestStartAfterRateCut(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostA()
	h.MicrosPerHour = 3600
	y.join(h)
	q := job("pending", h.Capacity, quiet)
	q.Budget = "budget"
	y.must(y.SetBudget(t.Context(), q.Budget, 10000))
	y.enqueue(q)
	r := admitted(t, y.round(), q.ID)
	_, err := y.Launch(t.Context(), r.Ticket, r.Boot)
	y.must(err)
	h.MicrosPerHour, h.BudgetMicros = 3, 1
	y.must(y.SetHost(t.Context(), h))
	if y.CheckStart(t.Context(), r.Ticket) == nil {
		t.Fatal("old rate exceeds new budget")
	}
}
