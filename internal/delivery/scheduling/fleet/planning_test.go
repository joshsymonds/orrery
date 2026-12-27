package fleet_test

import (
	"errors"
	"fmt"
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
	opt := optionStarting(t, r.Offer, "large", false)
	got, err := y.Choose(t.Context(), fleet.Choice{Offer: r.Offer.ID, Option: opt.ID})
	if err != nil || len(got) != 2 {
		t.Fatalf("admitted %v then chose %v: %v", placed(r), got, err)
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
