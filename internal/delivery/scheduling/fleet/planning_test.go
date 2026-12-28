package fleet_test

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func pinnedTo(id string) func(*fleet.Request) {
	return func(q *fleet.Request) { q.Hosts = []string{id} }
}

func TestPlanningUnplaceableWaiterDoesNotConsumeProtection(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	a := hostB()
	a.ID = "a"
	y.join(a, hostB())
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Unmanaged: size(1, 0, 0)})
	y.enqueue(job("running", size(2, 4, 0), pinnedTo("b"), lasting(time.Minute, time.Minute)))
	running := admitted(t, y.round(), "running")
	y.launch(running)
	aged := func(q *fleet.Request) { q.Submitted = epoch().Add(-2 * time.Hour) }
	y.enqueue(job("stuck", size(4, 8, 0), pinnedTo("a"), aged), job("whole", size(4, 8, 0), pinnedTo("b"), aged),
		job("replacement", size(2, 4, 0), pinnedTo("b"), lasting(2*time.Minute, 2*time.Minute)))
	if d := decision(t, y.round(), "replacement"); !slices.Contains(codes(d.Reasons), "b:held") {
		t.Fatalf("replacement = %+v", d)
	}
	y.pass(time.Minute)
	y.finish(running, time.Minute)
	wantPlaced(t, y.round(), map[string]string{"whole": "b"})
}

func TestPlanningDelayedBackfillLaunch(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("running", size(2, 4, 0), lasting(10*time.Minute, 10*time.Minute)))
	running := admitted(t, y.round(), "running")
	y.launch(running)
	y.enqueue(
		job("head", size(4, 8, 0), func(q *fleet.Request) { q.Priority = 1 }),
		job(
			"short",
			size(2, 4, 0),
			lasting(9*time.Minute, 9*time.Minute),
			func(q *fleet.Request) { q.Cleanup = time.Minute },
		),
	)
	short := admitted(t, y.round(), "short")
	y.pass(90 * time.Second)
	_, err := y.Launch(t.Context(), short.Ticket, short.Boot)
	var refused *fleet.IneligibleError
	if !errors.As(err, &refused) || !slices.Contains(codes(refused.Reasons), "b:held") {
		t.Errorf("late dispatch = %v", err)
	}
	y.pass(8*time.Minute + 30*time.Second)
	y.finish(running, 10*time.Minute)
	wantPlaced(t, y.round(), map[string]string{"head": "b"})
}

func chargeDesign(q *fleet.Request) { q.Budget = "design" }

func TestPlanningEveryOfferedStartFitsSharedBudget(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	a, b := hostB(), hostB()
	a.ID = "a"
	a.MicrosPerHour, b.MicrosPerHour = 12000, 12000
	y.join(a, b)
	y.must(y.SetBudget(t.Context(), "design", 4000))
	y.enqueue(job("large", size(3, 1, 0), pinnedTo("a"), chargeDesign))
	for i := range 9 {
		y.enqueue(job(fmt.Sprint(i), size(2, 1, 0), pinnedTo("a"), chargeDesign))
	}
	y.enqueue(job("tail", size(1, 1, 0), pinnedTo("b"), chargeDesign))
	r := y.round()
	if r.Offer == nil {
		t.Fatal("missing choice between one and two starts")
	}
	// Each choice consumes the offer. Replay it from the same ledger, including common admissions.
	_, data, err := y.storage.Load(t.Context())
	y.must(err)
	var large, pair bool
	for _, opt := range r.Offer.Options {
		trial := newYard(t, offering)
		trial.must(trial.storage.Save(t.Context(), 1, data))
		got, err := trial.Choose(t.Context(), fleet.Choice{Offer: r.Offer.ID, Option: opt.ID})
		if err != nil {
			t.Fatalf("%s %v after %v: %v", opt.ID, opt.Start, placed(r), err)
		}
		want := map[string]string{}
		for _, p := range opt.Start {
			want[p.Request] = p.Host
		}
		wantPlaced(t, fleet.Round{Admitted: got}, want)
		large = large || want["large"] == "a"
		pair = pair || len(got) == 2 && got[0].Request.Need.MilliCPU == 2000 && got[1].Request.Need.MilliCPU == 2000
		// A four-CPU host costs 4000 micros for 20 minutes, or one micro per milliCPU.
		var cost int64
		for _, reservation := range slices.Concat(r.Admitted, got) {
			cost += reservation.Request.Need.MilliCPU
		}
		if committed := trial.snapshot().Budgets[0].CommittedMicros; committed != cost || cost > 4000 {
			t.Errorf("%s after %v: committed %d, want %d within 4000", opt.Summary, placed(r), committed, cost)
		}
	}
	if !large || !pair {
		t.Fatalf("want both large and a pair of two-CPU jobs, got %+v", r.Offer.Options)
	}
}

func TestPlanningCommonStartsCountOnce(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	a, b := hostA(), hostB()
	a.Capacity, b.Capacity = size(10, 16, 0), size(2, 8, 0)
	b.MicrosPerHour = 12000
	y.join(a, b)
	y.must(y.SetBudget(t.Context(), "design", 100000))
	for i := range 9 {
		y.enqueue(job(fmt.Sprint(i), size(1, 1, 0), pinnedTo("a"), func(q *fleet.Request) { q.Priority = 1 }))
	}
	y.enqueue(
		job("contested", size(2, 1, 0), chargeDesign),
		job(
			"tail",
			size(1, 1, 0),
			pinnedTo("a"),
			lasting(time.Minute, time.Minute),
			func(q *fleet.Request) { q.Priority = -1 },
		),
	)
	r := y.round()
	if r.Offer == nil || placed(r)["tail"] != "a" {
		t.Fatalf("offer %+v, admitted %v", r.Offer, placed(r))
	}
}

func TestPlanningWaitEndsOnEarlyRelease(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	y.join(hostB())
	due := func(after time.Duration) func(*fleet.Request) {
		return func(q *fleet.Request) { q.Deadline = epoch().Add(after) }
	}
	y.enqueue(job("first", size(4, 8, 0), lasting(10*time.Minute, 10*time.Minute), due(10*time.Minute)),
		job("second", size(4, 8, 0), lasting(3*time.Minute, 3*time.Minute), due(14*time.Minute)))
	o := y.round().Offer
	if o == nil {
		t.Fatal("missing deadline tradeoff")
	}
	got, err := y.Choose(t.Context(), fleet.Choice{Offer: o.ID, Option: optionStarting(t, o, "first", true).ID})
	y.must(err)
	y.launch(got[0])
	y.pass(time.Minute)
	y.finish(got[0], time.Minute)
	wantPlaced(t, y.round(), map[string]string{"second": "b"})
}

func TestPlanningChosenBackfillKeepsLaunchBoundary(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	b := hostB()
	b.MicrosPerHour = 12000
	y.join(b)
	y.must(y.SetBudget(t.Context(), "design", 100000))
	y.enqueue(job("running", size(2, 4, 0), chargeDesign))
	initial := y.round().Offer
	if initial == nil {
		t.Fatal("missing initial spend offer")
	}
	started, err := y.Choose(
		t.Context(),
		fleet.Choice{Offer: initial.ID, Option: optionStarting(t, initial, "running", true).ID},
	)
	y.must(err)
	y.launch(started[0])
	y.enqueue(job("head", size(4, 8, 0), chargeDesign, func(q *fleet.Request) { q.Priority = 1 }),
		job("short", size(2, 4, 0), chargeDesign, lasting(9*time.Minute, 9*time.Minute)))
	o := y.round().Offer
	if o == nil {
		t.Fatal("missing priced backfill offer")
	}
	got, err := y.Choose(t.Context(), fleet.Choice{Offer: o.ID, Option: optionStarting(t, o, "short", true).ID})
	y.must(err)
	y.pass(90 * time.Second)
	_, err = y.Launch(t.Context(), got[0].Ticket, got[0].Boot)
	var refused *fleet.IneligibleError
	if !errors.As(err, &refused) || !slices.Contains(codes(refused.Reasons), "b:held") {
		t.Fatalf("late chosen launch = %v", err)
	}
}

func TestPlanningBackfillPreservesBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		budget, host int64
		allow        bool
	}{
		{"shared", 5000, 0, false},
		{"host", 6000, 5000, false},
		{"exact", 5500, 5500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			b := hostB()
			b.MicrosPerHour, b.BudgetMicros = 12000, tc.host
			y.join(b)
			y.must(y.SetBudget(t.Context(), "design", tc.budget))
			// Running commits 1000, the waiter needs 4000 and the backfill costs 500.
			y.enqueue(job("running", size(2, 4, 0), chargeDesign, lasting(10*time.Minute, 10*time.Minute)))
			running := admitted(t, y.round(), "running")
			y.launch(running)
			y.enqueue(job("head", size(4, 8, 0), chargeDesign, func(q *fleet.Request) { q.Priority = 1 }),
				job("short", size(2, 4, 0), chargeDesign, lasting(5*time.Minute, 5*time.Minute)))
			r := y.round()
			if d := decision(t, r, "head"); !d.Earliest.Equal(epoch().Add(10 * time.Minute)) {
				t.Errorf("head = %+v", d)
			}
			if tc.allow {
				wantPlaced(t, r, map[string]string{"short": "b"})
			} else {
				wantPlaced(t, r, map[string]string{})
				if d := decision(t, r, "short"); !slices.Contains(codes(d.Reasons), "b:held") {
					t.Errorf("short = %+v", d)
				}
			}
			for _, a := range r.Admitted {
				y.launch(a)
				y.pass(5 * time.Minute)
				y.finish(a, 5*time.Minute)
			}
			y.pass(epoch().Add(10 * time.Minute).Sub(y.clock.now()))
			y.finish(running, 10*time.Minute)
			wantPlaced(t, y.round(), map[string]string{"head": "b"})
		})
	}
}

func TestPlanningCombinedBackfills(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("running", size(2, 4, 0), lasting(10*time.Minute, 10*time.Minute)))
	running := admitted(t, y.round(), "running")
	y.launch(running)
	y.enqueue(job("head", size(3, 6, 0), func(q *fleet.Request) { q.Priority = 2 }),
		job("first", size(1, 1, 0), lasting(time.Minute, 10*time.Minute), func(q *fleet.Request) {
			q.Priority, q.Cleanup = 1, time.Minute
		}),
		job("second", size(1, 1, 0)))
	r := y.round()
	wantPlaced(t, r, map[string]string{"first": "b"})
	if d := decision(t, r, "second"); !slices.Contains(codes(d.Reasons), "b:held") {
		t.Errorf("second = %+v", d)
	}
	wantPlaced(t, y.round(), map[string]string{})
	y.launch(admitted(t, r, "first"))
	wantPlaced(t, y.round(), map[string]string{})
	y.pass(10 * time.Minute)
	y.finish(running, 10*time.Minute)
	wantPlaced(t, y.round(), map[string]string{"head": "b"})
}

func TestPlanningPriorityAging(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(
		job(
			"fresh",
			size(4, 8, 0),
			func(q *fleet.Request) { q.Priority, q.Deadline = math.MaxInt, epoch().Add(10*time.Minute) },
		),
		job("waiting", size(4, 8, 0), func(q *fleet.Request) {
			q.Priority, q.Submitted = math.MaxInt, epoch().Add(-30*time.Minute)
		}),
	)
	wantPlaced(t, y.round(), map[string]string{"waiting": "b"})
}
