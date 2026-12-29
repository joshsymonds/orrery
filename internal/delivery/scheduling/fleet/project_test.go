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
			wait := decision(t, r, a.Request.ID).Waited
			want := time.Duration(minute) * time.Minute
			if a.Request.ID == id {
				want = 0
			}
			if wait != want {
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
		y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "unprefer", "frame")))
		wait := decision(t, y.round(), "guest")
		if !slices.ContainsFunc(
			wait.Reasons,
			func(r fleet.Reason) bool { return strings.Contains(r.Detail, "prefer") },
		) {
			t.Fatal(wait)
		}
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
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

func TestPreferenceLeavesDeviceDuringFlexibleBurst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		guestGPU, frameGPU int64
		wantStarts         int
		wantA              string
	}{
		{0, 0, 10, "frame"},
		{1, 0, 10, "guest"},
		{1, 1, 9, "frame"},
	} {
		y := newYard(t)
		a := hostA()
		a.Capacity = size(4, 8, 1)
		y.join(a)
		for _, id := range []string{"b", "c", "d"} {
			h := hostB()
			h.ID, h.Capacity = id, size(8, 16, 0)
			y.join(h)
		}
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
		y.enqueue(job("guest", size(4, 4, tc.guestGPU), project("guest")),
			job("frame", size(4, 4, tc.frameGPU), project("frame")))
		// With Frame on A and Guest waiting for the GPU, the eight
		// flexible jobs alone have 3^8 placements on the other hosts.
		for i := range 8 {
			small := job(fmt.Sprint(i), size(1, 1, 0), project("other"))
			if tc.frameGPU == 1 {
				// Put the flexible jobs first to exhaust the simultaneous
				// start search before resolving genuine GPU contention.
				urgentJob(&small)
			}
			y.enqueue(small)
		}
		if got := placed(y.round()); len(got) != tc.wantStarts || got[tc.wantA] != "a" {
			t.Errorf("%+v, got %v", tc, got)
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

func TestPlacedProjectRefusalSurvivesRestart(t *testing.T) {
	t.Parallel()
	for _, rule := range []struct{ action, project, detail string }{
		{"exclude", "frame", "owner excluded project frame"},
		{"only", "atlas", "owner permits only project atlas"},
	} {
		y := newYard(t)
		ctx := t.Context()
		h := hostB()
		h.ID = "builder"
		y.join(h, hostB())
		y.must(y.ApplyPolicy(ctx, y.changeProject(h.ID, rule.action, rule.project)))
		y.enqueue(job("run", h.Capacity, project("frame")))
		a := admitted(t, y.round(), "run")
		y.launch(a)
		y.must(y.ApplyPolicy(ctx, y.changeProject(h.ID, "un"+rule.action, rule.project)))
		y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
		why := y.snapshot().Live[0].Why
		if a.Host != "b" || why != a.Why || !strings.Contains(why, h.ID) || !strings.Contains(why, rule.detail) {
			t.Errorf("%s placed on %s with reason %q, restored %q", rule.action, a.Host, a.Why, why)
		}
	}
}

func TestPlacementIgnoresUnrelatedExclusion(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "exclude", "frame")))
	y.enqueue(job("device", size(4, 8, 1), project("frame")))
	a := admitted(t, y.round(), "device")
	if a.Host != "a" || strings.Contains(a.Why, "excluded") {
		t.Fatal(a.Host, a.Why)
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

// At 12,000 micros/hour, running commits 1000, sponsor needs 4000
// and a guest with independent funding would commit 500 more.
func TestPreferredWaiterKeepsSharedCap(t *testing.T) {
	t.Parallel()
	for _, limit := range []int64{5499, 5500} {
		y := newYard(t)
		ctx := t.Context()
		b := hostB()
		b.MicrosPerHour, b.BudgetMicros = 12000, limit
		b.Transient, b.ExpiresAt = true, epoch().Add(30*time.Minute)
		y.join(b)
		y.must(y.ApplyPolicy(ctx, y.changeProject("b", "prefer", "frame")))
		y.must(y.SetBudget(ctx, "running", 1000))
		y.must(y.SetBudget(ctx, "frame", 4000))
		y.must(y.SetBudget(ctx, "guest", 500))
		funded := func(q *fleet.Request) { q.Budget = q.Project }
		y.enqueue(job("run", size(2, 4, 0), project("running"), funded, lasting(10*time.Minute, 10*time.Minute)))
		run := admitted(t, y.round(), "run")
		y.launch(run)
		y.enqueue(job("guest", size(2, 4, 0), project("guest"), funded, lasting(5*time.Minute, 5*time.Minute)),
			job("sponsor", b.Capacity, project("frame"), funded))
		r := y.round()
		d := decision(t, r, "sponsor")
		if !d.Earliest.Equal(epoch().Add(10 * time.Minute)) {
			t.Fatalf("cap %d sponsor %v", limit, d)
		}
		if limit == 5499 {
			if !slices.Contains(codes(decision(t, r, "guest").Reasons), "b:held") {
				t.Fatal(r.Decisions)
			}
		} else {
			guest := admitted(t, r, "guest")
			y.launch(guest)
			y.pass(5 * time.Minute)
			y.finish(guest, 5*time.Minute)
		}
		y.pass(epoch().Add(10 * time.Minute).Sub(y.clock.now()))
		y.finish(run, 10*time.Minute)
		wantPlaced(t, y.round(), map[string]string{"sponsor": "b"})
	}
}

// Whole CPU and GiB allowances model the limits supplied by enrollment.
// No changes to any actual worker are needed.
func TestBusyFleetReturnsCapacity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	member := func(id string, percent int64) fleet.Host {
		h := hostB()
		h.ID, h.Capacity = id, size(21, 41, 0)
		h.Protected = size(21-21*percent/100, 41-41*percent/100, 0)
		return h
	}
	v, u, g := member("vermissian", 95), member("ultraviolet", 95), member("gnomon", 95)
	y.join(v, u, g)
	y.must(y.ApplyPolicy(ctx, y.policyChange(u.ID, "light", time.Time{})))
	y.enqueue(job("build", size(19, 38, 0), pinnedTo(v.ID)), job("session", size(19, 38, 0), pinnedTo(g.ID)))
	r := y.round()
	build, session := admitted(t, r, "build"), admitted(t, r, "session")
	y.launch(build)
	y.launch(session)
	g = member(g.ID, 50)
	y.must(y.SetHost(ctx, g))
	media := y.seen[u.ID]
	media.Unmanaged = size(6, 11, 0)
	y.report(media)
	y.enqueue(job("test", size(15, 30, 0)), job("interactive", size(10, 20, 0), pinnedTo(g.ID)))
	r = y.round()
	wantPlaced(t, r, map[string]string{"test": u.ID})
	y.launch(admitted(t, r, "test"))
	if d := decision(t, r, "interactive"); !slices.Contains(codes(d.Reasons), "gnomon:capacity") {
		t.Fatal(d)
	}
	y.pass(time.Minute)
	until := y.clock.now().Add(time.Minute)
	y.must(y.ApplyPolicy(ctx, y.policyChange(g.ID, "reserve", until)))
	y.finish(session, time.Minute)
	r = y.round()
	if !r.NextWake.Equal(until) || !slices.Contains(codes(decision(t, r, "interactive").Reasons), "gnomon:reserved") {
		t.Fatal(r.Decisions)
	}
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	y.pass(time.Minute)
	r = y.round()
	wantPlaced(t, r, map[string]string{"interactive": g.ID})
	if d := decision(t, r, "interactive"); d.Waited != 2*time.Minute {
		t.Fatal(d)
	}
	if len(y.snapshot().Live) != 3 {
		t.Fatal("reservation displaced running work")
	}
}

func TestWholeUnitShares(t *testing.T) {
	t.Parallel()
	for _, pct := range []int64{95, 50} {
		for _, extra := range []fleet.Resources{size(1, 0, 0), size(0, 1, 0)} {
			y := newYard(t)
			h := hostB()
			h.Capacity = size(21, 41, 0)
			cpu, mem := 21*pct/100, 41*pct/100
			h.Protected = size(21-cpu, 41-mem, 0)
			y.join(h)
			fit := size(cpu, mem, 0)
			over := fit
			over.MilliCPU += extra.MilliCPU
			over.Memory += extra.Memory
			y.enqueue(job("over", over), job("fits", fit))
			r := y.round()
			wantPlaced(t, r, map[string]string{"fits": "b"})
			if d := decision(
				t,
				r,
				"over",
			); d.Action != fleet.ActionBlocked ||
				!slices.Contains(codes(d.Reasons), "b:too_large") {
				t.Fatal(d)
			}
		}
	}
}

func TestProjectTurnSurvivesPackingAlternatives(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	for i := range 6 {
		y.enqueue(job(fmt.Sprint(i), size(1, 2, 0), project("busy"), lasting(time.Minute, time.Minute)))
	}
	y.enqueue(job("other", size(2, 4, 0), project("other")))
	r := y.round()
	if placed(r)["other"] != "b" || len(r.Admitted) != 3 {
		t.Fatalf("want both projects using all CPUs, got %v", placed(r))
	}
}

func TestPreferenceCannotDisplaceDeadline(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
	y.enqueue(
		job("preferred", size(4, 8, 0), project("frame")),
		job("urgent", size(4, 8, 0), func(q *fleet.Request) { q.Deadline = epoch().Add(q.Limit) }),
	)
	r := y.round()
	wantPlaced(t, r, map[string]string{"urgent": "b"})
	if decision(t, r, "urgent").Late {
		t.Fatal(r.Decisions)
	}
}

func TestPackingInterleavedTurns(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	y.join(hostB())
	short := lasting(time.Minute, time.Minute)
	y.enqueue(job("large", size(3, 6, 0), lasting(10*time.Minute, 10*time.Minute)),
		job("peer", size(2, 4, 0), project("other"), short),
		job("small", size(2, 4, 0), short))
	r := y.round()
	wantPlaced(t, r, map[string]string{"small": "b", "peer": "b"})
	if d := decision(t, r, "large"); !d.Earliest.Equal(epoch().Add(time.Minute)) {
		t.Fatal(d)
	}
}

func TestPackingAfterJointStarts(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	b, z := hostB(), hostB()
	b.Capacity = size(11, 22, 0)
	z.ID, z.Capacity = "z", b.Capacity
	y.join(b, z)
	for i := range 10 {
		y.enqueue(job(fmt.Sprint(i), size(1, 1, 0), pinnedTo("z")))
	}
	y.enqueue(job("last", size(1, 1, 0)), job("whole", size(11, 11, 0)))
	r := y.round()
	if len(r.Admitted) != 12 || placed(r)["last"] != "z" || placed(r)["whole"] != "b" {
		t.Fatal(placed(r))
	}
}

func TestPackingWithUnmanagedLoad(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	z := hostB()
	z.ID = "z"
	y.join(hostB(), z)
	o := y.seen["z"]
	o.Unmanaged = size(2, 0, 0)
	y.report(o)
	y.enqueue(job("fits", size(1, 4, 0)))
	y.launch(admitted(t, y.round(), "fits"))
	y.enqueue(job("whole", z.Capacity))
	wantPlaced(t, y.round(), map[string]string{"whole": "b"})
}

func urgentJob(q *fleet.Request) { q.Priority = 1 }

func TestPreferenceStaysOnItsWorker(t *testing.T) {
	t.Parallel()
	for _, preferred := range []string{"", "guest", "frame"} {
		y := newYard(t)
		z := hostB()
		z.ID = "z"
		y.join(hostB(), z)
		if preferred != "" {
			y.must(y.ApplyPolicy(t.Context(), y.changeProject("z", "prefer", preferred)))
		}
		if preferred == "guest" {
			y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
		}
		y.enqueue(job("first", z.Capacity, pinnedTo("z"), urgentJob, lasting(time.Minute, time.Minute)),
			job("guest", z.Capacity, project("guest")),
			job("frame", z.Capacity, project("frame")))
		winner := "guest"
		if preferred == "guest" {
			winner = "frame"
		}
		wantPlaced(t, y.round(), map[string]string{"first": "z", winner: "b"})
	}
}

func TestPreferenceInOversizedTurn(t *testing.T) {
	t.Parallel()
	for _, guestAt := range []int{2, 10} {
		for _, preferred := range []string{"", "a", "b"} {
			y := newYard(t)
			a := hostB()
			a.ID = "a"
			y.join(a, hostB())
			y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "alpha")))
			if preferred != "" {
				y.must(y.ApplyPolicy(t.Context(), y.changeProject(preferred, "prefer", "frame")))
			}
			y.enqueue(job("alpha", a.Capacity, pinnedTo("a"), project("alpha")))
			for i := 2; i <= 11; i++ {
				switch i {
				case guestAt:
					y.enqueue(job("guest", a.Capacity, pinnedTo("b"), project("guest")))
				case guestAt + 1:
					y.enqueue(job("frame", a.Capacity, project("frame")))
				default:
					id := fmt.Sprint(i)
					y.enqueue(job(id, a.Capacity, pinnedTo("a"), project(id)))
				}
			}
			winner := "guest"
			if preferred == "b" {
				winner = "frame"
			}
			got := placed(y.round())
			if len(got) != 2 || got["alpha"] != "a" || got[winner] != "b" {
				t.Errorf("guest position %d, frame preferred on %q: got %v, want alpha on a and %s on b",
					guestAt, preferred, got, winner)
			}
		}
	}
}

func TestLatePreferenceLeavesDeviceAvailable(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	a := hostA()
	a.Slots = 1
	y.join(a, hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
	for i := range 10 {
		id := fmt.Sprint(i)
		y.enqueue(job(id, size(4, 8, 1), project(id)))
	}
	y.enqueue(job("frame", size(4, 8, 0), project("frame")))
	wantPlaced(t, y.round(), map[string]string{"0": "a", "frame": "b"})
}

func TestPreferenceRequiresRoomForPeer(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
	y.enqueue(job("first", size(3, 1, 0), urgentJob), job("guest", size(2, 1, 0), project("guest")),
		job("frame", size(1, 1, 0), project("frame"), lasting(time.Minute, time.Minute)))
	r := y.round()
	wantPlaced(t, r, map[string]string{"first": "b", "frame": "b"})
	a := admitted(t, r, "frame")
	d := decision(t, r, "guest")
	if strings.Contains(a.Why, "prefer") ||
		slices.ContainsFunc(d.Reasons, func(r fleet.Reason) bool { return strings.Contains(r.Detail, "prefer") }) {
		t.Fatal(a.Why, d.Reasons)
	}
}

func TestPreferenceSurvivesPaidChoice(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	ctx := t.Context()
	b, z := hostB(), hostB()
	z.ID = "z"
	b.MicrosPerHour, z.MicrosPerHour = 12000, 12000
	y.join(b, z)
	y.must(y.SetBudget(ctx, "design", 4000))
	y.must(y.ApplyPolicy(ctx, y.changeProject("z", "prefer", "frame")))
	y.enqueue(job("run", b.Capacity, project("frame"), chargeDesign))
	o := y.round().Offer
	if o == nil {
		t.Fatal("missing paid choice")
	}
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	got, err := y.Choose(
		ctx,
		fleet.Choice{Offer: o.ID, Option: optionStarting(t, o, "run", true).ID, Reason: "start now"},
	)
	y.must(err)
	a := admitted(t, fleet.Round{Admitted: got}, "run")
	y.launch(a)
	y.must(y.ApplyPolicy(ctx, y.changeProject("z", "unprefer", "frame")))
	y.pass(time.Minute)
	y.finish(a, time.Minute)
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	if why := y.snapshot().Settled[0].Why; a.Host != "z" || why != a.Why || !strings.Contains(why, "start now") ||
		!strings.Contains(why, "preference for project frame") {
		t.Fatal(a.Host, why)
	}
}

func TestPinnedProjectDenialSurvivesSummary(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	for i := range 16 {
		h := hostB()
		h.ID = fmt.Sprintf("a%02d", i)
		y.join(h)
	}
	y.join(hostB())
	y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "exclude", "frame")))
	y.enqueue(job("frame", size(1, 1, 0), project("frame"), pinnedTo("b")))
	d := decision(t, y.round(), "frame")
	if d.Action != fleet.ActionBlocked || !slices.Contains(codes(d.Reasons), "b:project") {
		t.Fatal(d)
	}
}

func TestPreferredTurnAfterJointStarts(t *testing.T) {
	t.Parallel()
	for _, n := range []int{9, 10} {
		y := newYard(t)
		z := hostB()
		z.ID, z.Capacity = "z", size(10, 10, 0)
		y.join(hostB(), z)
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("b", "prefer", "frame")))
		for i := range n {
			y.enqueue(job(fmt.Sprint(i), size(1, 1, 0), urgentJob, pinnedTo("z")))
		}
		y.enqueue(job("guest", size(4, 8, 0)), job("frame", size(4, 8, 0), project("frame")))
		r := y.round()
		if len(r.Admitted) != n+1 || placed(r)["frame"] != "b" ||
			!strings.Contains(admitted(t, r, "frame").Why, "prefer") {
			t.Errorf("%d prior starts, got %v", n, placed(r))
		}
	}
}

// Tied pins leave Frame in joint search. Urgent pins move the whole
// contested turn to fill.
func (y *yard) enqueueWindowPins(n int64, tied bool, want map[string]string) {
	for i := range n {
		id := fmt.Sprint(i)
		rank := urgentJob
		if tied {
			rank = project(id)
		}
		y.enqueue(job(id, size(1, 1, 0), rank, pinnedTo("z")))
		want[id] = "z"
	}
}

func TestPreferenceLeavesFallbackDeviceAvailable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tied       bool
		frame, pin int64
	}{{true, 4, 1}, {false, 4, 1}, {true, 2, 3}, {false, 2, 3}} {
		t.Logf("tied pins %t, Frame CPUs %d", tc.tied, tc.frame)
		y := newYard(t)
		a, b, c, z := hostB(), hostB(), hostB(), hostB()
		a.ID, c.ID, z.ID = "a", "c", "z"
		b.Capacity.Devices = map[string]int64{"gpu": 1}
		c.Capacity.Devices = map[string]int64{"fpga": 1, "tpu": 1}
		z.Capacity = size(9, 9, 0)
		y.join(a, b, c, z)
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
		want := map[string]string{"frame": "c", "guest": "b", "pin-b": "b", "pin-a": "a"}
		y.enqueueWindowPins(9, tc.tied, want)
		// A smaller Frame fits beside either job on B, but not both.
		y.enqueue(job("frame", size(tc.frame, 1, 0), project("frame")),
			job("guest", size(2, 1, 1), project("guest")),
			job("pin-b", size(2, 1, 0), project("pin-b"), pinnedTo("b")),
			job("pin-a", size(tc.pin, 1, 0), project("pin-a"), pinnedTo("a")))
		wantPlaced(t, y.round(), want)
	}
}

func TestPreferenceRespectsDeviceWaiterHold(t *testing.T) {
	t.Parallel()
	for _, tied := range []bool{false, true} {
		t.Logf("tied pins %t", tied)
		y := newYard(t)
		a, z := hostA(), hostB()
		a.Capacity = size(4, 8, 1)
		z.ID, z.Capacity = "z", size(9, 9, 0)
		y.join(a, hostB(), z)
		y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
		want := map[string]string{"guest": "a", "frame": "b"}
		y.enqueueWindowPins(9, tied, want)
		// Beside Frame on A, pin fits now but its limit crosses Guest's
		// protected start at Frame's expected finish.
		y.enqueue(job("guest", size(4, 1, 1), project("guest")),
			job("frame", size(2, 1, 0), project("frame")),
			job("pin", size(1, 1, 0), project("pin"), pinnedTo("a")))
		r := y.round()
		wantPlaced(t, r, want)
		if d := decision(t, r, "pin"); !d.Earliest.Equal(r.At.Add(10 * time.Minute)) {
			t.Errorf("pin should wait for Guest to finish, got %v", d)
		}
	}
}

func TestPreferenceLeavesDeviceAfterJointStarts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pins int64
		tied bool
	}{{9, false}, {10, false}, {9, true}} {
		n := tc.pins
		for _, reverse := range []bool{false, true} {
			y := newYard(t)
			a, z := hostA(), hostB()
			a.Slots = 1
			if tc.tied {
				a.Capacity = size(4, 8, 1)
			}
			z.ID, z.Capacity = "z", size(n, n, 0)
			y.join(a, hostB(), z)
			y.must(y.ApplyPolicy(t.Context(), y.changeProject("a", "prefer", "frame")))
			want := map[string]string{"device": "a", "frame": "b"}
			y.enqueueWindowPins(n, tc.tied, want)
			first, second := job("device", size(4, 8, 1)), job("frame", size(4, 8, 0), project("frame"))
			if reverse {
				first, second = second, first
			}
			y.enqueue(first, second)
			r := y.round()
			wantPlaced(t, r, want)
			if why := admitted(t, r, "frame").Why; strings.Contains(why, "prefer") {
				t.Fatal(why)
			}
		}
	}
}
