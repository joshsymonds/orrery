package fleet_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestForecastRequiresUncommittedBudget(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	a, b := hostB(), hostB()
	a.ID = "a"
	a.MicrosPerHour, b.MicrosPerHour = 600000, 600000
	y.join(a, b)
	y.must(y.SetBudget(t.Context(), "design", 200000))
	y.enqueue(job("one", size(4, 8, 0), chargeDesign), job("two", size(4, 8, 0), chargeDesign))
	r := y.round()
	d := decision(t, r, "two")
	if !d.Earliest.IsZero() || !slices.Contains(codes(d.Reasons), "b:budget_committed") || !r.NextWake.After(r.At) {
		t.Fatalf("decision %+v, next wake %v", d, r.NextWake)
	}
}

func TestForecastUsesSelectedHostsDeadlineEstimate(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	a := hostB()
	a.ID = "a"
	y.join(a, hostB())
	workload := func(q *fleet.Request) { q.Workload = "measured" }
	for _, host := range []string{"a", "b"} {
		took := time.Minute
		if host == "b" {
			took = 8 * time.Minute
		}
		for i := range 3 {
			id := fmt.Sprintf("%s-%d", host, i)
			y.enqueue(job(id, size(4, 8, 0), pinnedTo(host), workload))
			r := admitted(t, y.round(), id)
			y.launch(r)
			y.pass(took)
			y.finish(r, took)
		}
	}
	y.enqueue(
		job("long", size(4, 8, 0), pinnedTo("a")),
		job("short", size(4, 8, 0), pinnedTo("b"), lasting(time.Minute, time.Minute)),
	)
	for _, r := range y.round().Admitted {
		y.launch(r)
	}
	y.enqueue(
		job(
			"waiting",
			size(4, 8, 0),
			workload,
			chargeDesign,
			func(q *fleet.Request) { q.Deadline = y.clock.now().Add(5 * time.Minute) },
		),
	)
	d := decision(t, y.round(), "waiting")
	if !d.Late || d.EarliestHost != "b" || !d.Earliest.Equal(y.clock.now().Add(time.Minute)) {
		t.Fatalf("waiting = %+v", d)
	}

	// Give the chooser a paid start. The waiting option must predict the same miss.
	paid := hostB()
	paid.ID, paid.MicrosPerHour = "paid", 12000
	y.join(paid)
	y.must(y.SetBudget(t.Context(), "design", 100000))
	o := y.round().Offer
	if o == nil {
		t.Fatal("missing spend or wait offer")
	}
	if m := optionStarting(t, o, "waiting", false).Metrics; m.Late != 1 || m.TotalWait != time.Minute {
		t.Fatalf("wait metrics = %+v", m)
	}
}

func TestForecastLongLimitWithTransfer(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.BytesPerSecond = 1
	y.join(h)
	limit := time.Duration(1<<63-1) - time.Minute
	q := job("long", h.Capacity, lasting(0, limit))
	q.Priority = 1
	q.Inputs = []fleet.Input{{Digest: "missing", Bytes: 120}}
	y.enqueue(q, job("later", h.Capacity))
	r := y.round()
	if d := decision(t, r, "later"); !d.Earliest.Equal(r.At.Add(limit)) {
		t.Fatalf("transfer wrapped forecast: %+v", d)
	}
}
