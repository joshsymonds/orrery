package fleet_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func project(id string) func(*fleet.Request) {
	return func(q *fleet.Request) { q.Project, q.Design = id, q.ID }
}

func TestNewProjectUsesEnrolledFleet(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	b := hostB()
	b.Projects = nil
	y.join(hostA(), b)
	y.enqueue(job("public", size(4, 8, 0), project("new"), pinnedTo("a")),
		job("ordinary", size(4, 8, 0), project("new"), pinnedTo("b")))
	wantPlaced(t, y.round(), map[string]string{"ordinary": "b", "public": "a"})
}

func TestPackingUsesRemainingSpace(t *testing.T) {
	t.Parallel()
	for _, load := range []fleet.Resources{size(3, 1, 0), size(1, 7, 0)} {
		y := newYard(t)
		z := hostB()
		z.ID = "z"
		y.join(hostB(), z)
		y.enqueue(job("running", load, pinnedTo("z")))
		y.launch(admitted(t, y.round(), "running"))
		y.enqueue(job("fits", size(1, 1, 0)))
		wantPlaced(t, y.round(), map[string]string{"fits": "z"})
		y.enqueue(job("whole", size(4, 8, 0)))
		wantPlaced(t, y.round(), map[string]string{"whole": "b"})
	}
}

func TestProjectTurnsAcrossOperations(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.Projects = []string{"busy", "other"}
	y.join(h)
	for i := range 12 {
		y.enqueue(job(fmt.Sprint(i), size(2, 4, 0), project("busy")))
	}
	for minute := range 4 {
		id := fmt.Sprintf("other-%d", minute)
		y.enqueue(
			job(id, size(2, 4, 0), project("other")),
			job(fmt.Sprintf("more-%d", minute), size(2, 4, 0), project("busy")),
		)
		r := y.round()
		if len(r.Admitted) != 2 || placed(r)[id] != "b" {
			t.Fatalf("minute %d starts %v, want both projects and no idle CPUs", minute, placed(r))
		}
		for _, a := range r.Admitted {
			if wait := decision(
				t,
				r,
				a.Request.ID,
			).Waited; wait > time.Duration(minute)*time.Minute ||
				(a.Request.ID == id && wait != 0) {
				t.Fatal(a.Request.ID, wait)
			}
			y.launch(a)
		}
		y.pass(time.Minute)
		for _, a := range r.Admitted {
			y.finish(a, time.Minute)
		}
	}
}

func TestProjectPreferenceBreaksContention(t *testing.T) {
	t.Parallel()
	for _, reverse := range []bool{false, true} {
		y := newYard(t, offering)
		y.join(hostB())
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
		first, second := job("guest", size(4, 8, 0)), job("frame", size(4, 8, 0), project("frame"))
		if reverse {
			first, second = second, first
		}
		y.enqueue(first, second)
		r := y.round()
		wantPlaced(t, r, map[string]string{"frame": "b"})
		a := admitted(t, r, "frame")
		if !strings.Contains(a.Why, "prefer") || !strings.Contains(a.Why, "frame") {
			t.Fatal(a.Why)
		}
		y.launch(a)
		y.pass(time.Minute)
		y.finish(a, time.Minute)
		y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
		y.enqueue(job("more", size(4, 8, 0), project("frame")))
		r = y.round()
		wantPlaced(t, r, map[string]string{"guest": "b"})
		if d := decision(t, r, "guest"); d.Waited != time.Minute {
			t.Fatal(d)
		}
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "unprefer", "frame")))
		if got := y.snapshot().Settled[0].Why; got != a.Why {
			t.Fatal(got)
		}
	}
}

func TestPreferenceLeavesDeviceAvailable(t *testing.T) {
	t.Parallel()
	for _, gpu := range []int64{0, 1} {
		y := newYard(t)
		a := hostA()
		a.Slots = 1
		y.join(a, hostB())
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
		y.enqueue(job("other", size(4, 8, gpu)), job("frame", size(4, 8, 0), project("frame")))
		r := y.round()
		if gpu == 1 {
			wantPlaced(t, r, map[string]string{"other": "a", "frame": "b"})
			if strings.Contains(admitted(t, r, "frame").Why, "prefer") {
				t.Fatal(r.Admitted)
			}
		} else {
			wantPlaced(t, r, map[string]string{"other": "b", "frame": "a"})
		}
	}
}

func TestPreferredSoleFitIsNotATie(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
	y.enqueue(job("device", size(4, 8, 1), project("frame")))
	r := admitted(t, y.round(), "device")
	if strings.Contains(r.Why, "prefer") || !strings.Contains(r.Why, "only") {
		t.Fatal(r.Why)
	}
}

func TestPaidProjectBackfillAndLease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	h := hostB()
	h.Transient, h.ExpiresAt = true, epoch().Add(6*time.Minute)
	h.MicrosPerHour, h.BudgetMicros = 3600, 360
	y.join(h)
	y.must(y.ApplyPolicy(ctx, y.changeProject("b", "prefer", "sponsor")))
	y.must(y.SetBudget(ctx, "sponsor", 360))
	guest := job("guest", h.Capacity, project("guest"), lasting(time.Minute, time.Minute))
	guest.Budget = "guest"
	y.enqueue(guest)
	if d := decision(t, y.round(), "guest"); !slices.Contains(codes(d.Reasons), "b:budget") {
		t.Fatal(d)
	}
	y.must(y.SetBudget(ctx, "guest", 60))
	a := admitted(t, y.round(), guest.ID)
	y.launch(a)
	y.pass(time.Minute)
	y.finish(a, time.Minute)
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	guest.ID, guest.Design = "next", "next"
	y.must(y.SetBudget(ctx, "guest", 60))
	sponsor := job("long", h.Capacity, project("sponsor"), lasting(4*time.Minute, 5*time.Minute))
	sponsor.Cleanup, sponsor.Budget = time.Minute, "sponsor"
	y.enqueue(guest, sponsor)
	r := y.round()
	if !slices.Contains(codes(decision(t, r, "next").Reasons), "b:budget") ||
		!slices.Contains(codes(decision(t, r, "long").Reasons), "b:lifetime") {
		t.Fatal(r.Decisions)
	}
	sponsor.ID, sponsor.Limit = "fits", 4*time.Minute
	y.enqueue(sponsor)
	a = admitted(t, y.round(), "fits")
	if a.CeilingMicros != 300 || a.Request.Budget != "sponsor" {
		t.Fatal(a)
	}
	_, err := y.Launch(ctx, a.Ticket, a.Boot)
	y.must(err)
	y.pass(time.Second)
	// Transfer consumes the original limit. Probing cannot restart that clock.
	y.must(y.CheckStart(ctx, a.Ticket))
	y.must(y.BeginProbe(ctx, a.Ticket))
	_, err = y.Started(ctx, a.Ticket)
	y.must(err)
	y.pass(4*time.Minute - time.Second)
	_, err = y.Finish(ctx, y.receipt(a, 4*time.Minute-time.Second))
	y.must(err)
	y.pass(time.Minute)
	_, err = y.Release(ctx, a.Ticket)
	y.must(err)
	s := y.snapshot()
	if !s.At.Equal(h.ExpiresAt) || s.Budgets[0].SpentMicros != 60 || s.Budgets[1].SpentMicros != 239 {
		t.Fatal(s.At, s.Budgets)
	}
}

func TestProjectHostSelectionReason(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	z := hostB()
	z.ID = "z"
	y.join(hostB(), z)
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("z", "prefer", "frame")))
	y.enqueue(job("frame", z.Capacity, project("frame")))
	a := admitted(t, y.round(), "frame")
	if a.Host != "z" || !strings.Contains(a.Why, "prefer") {
		t.Fatal(a.Host, a.Why)
	}
}
