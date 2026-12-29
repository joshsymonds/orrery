package fleet_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func wantPlaced(t *testing.T, r fleet.Round, want map[string]string) {
	t.Helper()
	if got := placed(r); !maps.Equal(got, want) {
		t.Errorf("placed %v, want %v; decisions %+v", got, want, r.Decisions)
	}
}

func TestPackingFixtureInEveryOrder(t *testing.T) {
	t.Parallel()
	test, gpu, extra := job("test", size(4, 8, 0)), job("gpu", size(6, 12, 1)), job("extra", size(2, 4, 0))
	for _, order := range [][]fleet.Request{
		{test, gpu}, {gpu, test}, {test, gpu, extra}, {extra, test, gpu}, {extra, gpu, test}, {gpu, extra, test},
	} {
		y := newYard(t)
		y.join(hostA(), hostB())
		want := map[string]string{"test": "b", "gpu": "a"}
		for _, r := range order {
			y.enqueue(r)
			y.clock.advance(time.Second)
			if r.ID == "extra" {
				want["extra"] = "a"
			}
		}
		wantPlaced(t, y.round(), want)
	}
}

func TestQuietTestExcludesOnlyItsOwnHost(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.enqueue(job("test", size(4, 8, 0), quiet), job("gpu", size(6, 12, 1)), job("extra", size(2, 4, 0)))
	wantPlaced(t, y.round(), map[string]string{"test": "b", "gpu": "a", "extra": "a"})
	y.enqueue(job("next", size(1, 1, 0)))
	d := decision(t, y.round(), "next")
	want := []string{"a:capacity", "b:capacity", "b:quiet"}
	if got := codes(d.Reasons); d.Action != fleet.ActionWait || !slices.Equal(got, want) {
		t.Errorf("next = %s %v, want full hosts with b reserved quiet", d.Action, got)
	}
}

func TestQuietHostExcludesTheThirdRequestAndSaysWhy(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.enqueue(job("test", size(4, 8, 0)), job("gpu", size(6, 12, 1), quiet), job("extra", size(2, 4, 0)))
	r := y.round()
	wantPlaced(t, r, map[string]string{"test": "b", "gpu": "a"})
	d := decision(t, r, "extra")
	if got := codes(d.Reasons); d.Action != fleet.ActionWait || !slices.Equal(got, []string{"a:quiet", "b:capacity"}) {
		t.Errorf("extra = %s %v, want a wait for the quiet host and the full one", d.Action, got)
	}
	if want := epoch().Add(10 * time.Minute); !d.Earliest.Equal(want) {
		t.Errorf("extra earliest = %v, want %v", d.Earliest, want)
	}
	// Whole-host work also waits for a host that is merely in use.
	y = newYard(t)
	y.join(hostB())
	y.enqueue(job("small", size(1, 1, 0)))
	y.round()
	y.enqueue(job("suite", size(1, 1, 0), quiet))
	if got := codes(decision(t, y.round(), "suite").Reasons); !slices.Equal(got, []string{"b:quiet"}) {
		t.Errorf("quiet suite beside running work = %v", got)
	}
}

func TestChosenWaitIsVisibleBeforeNextRound(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	b := hostB()
	b.MicrosPerHour = 12000
	y.join(b)
	y.must(y.SetBudget(t.Context(), "design", 4000))
	y.enqueue(job("run", b.Capacity, chargeDesign))
	r := y.round()
	if r.Offer == nil || decision(t, r, "run").Action != fleet.ActionOffered {
		t.Fatal("missing paid choice")
	}
	wait := optionStarting(t, r.Offer, "run", false)
	choice := fleet.Choice{Offer: r.Offer.ID, Option: wait.ID, Reason: "save the budget"}
	_, err := y.Choose(t.Context(), choice)
	y.must(err)

	check := func(l *fleet.Ledger) {
		t.Helper()
		s, err := l.Active(t.Context())
		y.must(err)
		if s.Offer != nil || len(s.Live) != 0 || len(s.Queue) != 1 {
			t.Fatalf("expected one queued request and no open offer, got %+v", s)
		}
		q := s.Queue[0]
		want := []fleet.Reason{{Code: fleet.ReasonDeclined, Host: b.ID, Detail: q.DeclinedWhy}}
		if !slices.Equal(q.Declined, []string{b.ID}) || !strings.Contains(q.DeclinedWhy, choice.Reason) ||
			q.LastAction != fleet.ActionWait || !slices.Equal(q.LastReasons, want) {
			t.Errorf("got %s %+v, want wait for %+v", q.LastAction, q.LastReasons, want)
		}
	}
	check(y.Ledger)
	check(fleet.New(y.storage, y.policy, y.clock.now))
}

func TestChosenOrderingExplainsWaitWithoutDecliningHost(t *testing.T) {
	t.Parallel()
	y := newYard(t, offering)
	b := hostB()
	y.join(b)
	y.enqueue(
		job("first", b.Capacity, lasting(10*time.Minute, 10*time.Minute), func(q *fleet.Request) {
			q.Deadline = epoch().Add(10 * time.Minute)
		}),
		job("second", b.Capacity, lasting(3*time.Minute, 3*time.Minute), func(q *fleet.Request) {
			q.Deadline = epoch().Add(14 * time.Minute)
		}),
	)
	o := y.round().Offer
	if o == nil {
		t.Fatal("missing deadline tradeoff")
	}
	choice := fleet.Choice{Offer: o.ID, Option: optionStarting(t, o, "first", true).ID, Reason: "meet both deadlines"}
	_, err := y.Choose(t.Context(), choice)
	y.must(err)
	q := y.snapshot().Queue[0]
	if q.Request.ID != "second" || len(q.Declined) != 0 || q.LastAction != fleet.ActionWait ||
		len(q.LastReasons) != 1 || q.LastReasons[0].Code != fleet.ReasonHeld ||
		!strings.Contains(q.LastReasons[0].Detail, choice.Reason) {
		t.Errorf("second request should wait behind the chosen start, got %+v", q)
	}
}

func TestHardConstraintsBlockVisibly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code    fleet.ReasonCode
		host    func(*fleet.Host)
		request func(*fleet.Request)
	}{
		{fleet.ReasonPlatform, nil, func(r *fleet.Request) { r.Platform = "darwin/arm64" }},
		{fleet.ReasonProject, nil, nil},
		{fleet.ReasonTrust, nil, func(r *fleet.Request) { r.Trust = []string{"private-bindings"} }},
		{fleet.ReasonCapability, nil, func(r *fleet.Request) { r.Capabilities = []string{"kvm"} }},
		{fleet.ReasonIsolation, nil, func(r *fleet.Request) { r.Isolation = "vm" }},
		{fleet.ReasonPinned, nil, func(r *fleet.Request) { r.Hosts = []string{"laptop"} }},
		{fleet.ReasonTooLarge, nil, func(r *fleet.Request) { r.Need.MilliCPU = 8001 }},
		{fleet.ReasonTooLarge, nil, func(r *fleet.Request) { r.Need.Storage = 1 }},
		{fleet.ReasonTooLarge, nil, func(r *fleet.Request) { r.Need.Devices = map[string]int64{"gpu": 2} }},
		{fleet.ReasonTooLarge, func(h *fleet.Host) { h.Protected = size(6, 1, 0) }, nil},
		{
			fleet.ReasonInterruptible, func(h *fleet.Host) { h.InterruptPPM = 1 },
			func(r *fleet.Request) { r.NonRepeatable = true },
		},
		{fleet.ReasonLifetime, func(h *fleet.Host) { h.ExpiresAt = epoch().Add(20 * time.Minute) },
			func(r *fleet.Request) { r.Cleanup = time.Second }},
		{fleet.ReasonBudget, func(h *fleet.Host) { h.MicrosPerHour = 1 }, nil},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			h, r := hostA(), job("job", size(4, 8, 0))
			if tc.host != nil {
				tc.host(&h)
			}
			if tc.request != nil {
				tc.request(&r)
			}
			y.join(h)
			if tc.code == fleet.ReasonProject {
				y.must(y.ApplyPolicy(t.Context(), y.changeProject(h.ID, "exclude", r.Project)))
			}
			y.enqueue(r)
			got := y.round()
			d := decision(t, got, "job")
			if len(got.Admitted) != 0 || d.Action != fleet.ActionBlocked ||
				!slices.Contains(codes(d.Reasons), "a:"+string(tc.code)) {
				t.Errorf("decision = %+v, want blocked by %s", d, tc.code)
			}
			if !got.NextWake.IsZero() {
				t.Errorf("blocked work asks to be woken at %v", got.NextWake)
			}
		})
	}
}

func TestSlotsProtectionAndUnmanagedUseLimitAdmission(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostA()
	h.Protected = size(2, 2, 0)
	y.join(h)
	// Unmanaged use within the protected share costs nothing. Use above it does.
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Unmanaged: size(2, 1, 0)})
	y.enqueue(job("six", size(6, 1, 0)))
	wantPlaced(t, y.round(), map[string]string{"six": "a"})

	y = newYard(t)
	y.join(h)
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Unmanaged: size(3, 1, 0)})
	y.enqueue(job("six", size(6, 1, 0)))
	if got := codes(decision(t, y.round(), "six").Reasons); !slices.Equal(got, []string{"a:capacity"}) {
		t.Errorf("six beside unmanaged use = %v", got)
	}

	y = newYard(t)
	h.Slots = 1
	y.join(h)
	y.enqueue(job("one", size(1, 1, 0)), job("two", size(1, 1, 0)))
	r := y.round()
	if got := codes(decision(t, r, "two").Reasons); len(r.Admitted) != 1 || !slices.Equal(got, []string{"a:slots"}) {
		t.Errorf("second job on a one-slot host = %v", got)
	}
}

// use reports what a run takes of its host's processors.
func (y *yard) use(r fleet.Reservation, cpus int64) bool {
	y.t.Helper()
	changed, err := y.Observe(y.t.Context(), fleet.Observation{Host: r.Host, Boot: r.Boot, At: y.clock.now(),
		Usage: map[int64]fleet.Resources{r.Ticket.Fence: {MilliCPU: cpus * 1000}}})
	y.must(err)
	return changed
}

func TestOverrunIsNeverOfferedOrTakenFromTheProtectedShare(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostA()
	h.Protected = size(3, 0, 0)
	y.join(h)
	y.enqueue(job("greedy", size(1, 1, 0)))
	greedy := admitted(t, y.round(), "greedy")
	y.launch(greedy)
	if !y.use(greedy, 4) {
		t.Error("three processors of overrun do not call for a round")
	}
	// Five of eight processors are Orrery's and greedy uses four of them.
	if free := y.snapshot().Hosts[0].Free.MilliCPU; free != 1000 {
		t.Errorf("%d milli-CPU free beside an overrun, want 1000", free)
	}
	y.enqueue(job("large", size(4, 1, 0)))
	r := y.round()
	d := decision(t, r, "large")
	if got := codes(d.Reasons); len(r.Admitted) != 0 || !slices.Equal(got, []string{"a:capacity"}) {
		t.Errorf("large beside an overrun = %v, admitted %v", got, placed(r))
	}
	if !d.Earliest.Equal(y.clock.now().Add(greedy.Request.Expected)) {
		t.Errorf("large is expected at %v, want the end of the run that is in the way", d.Earliest)
	}
	if !y.use(greedy, 1) {
		t.Error("the end of an overrun does not call for a round")
	}
	wantPlaced(t, y.round(), map[string]string{"large": "a"})
}

func TestRacingControllersCannotOverbookTheLastSlot(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	const racers = 8
	for i := range racers {
		y.enqueue(job(fmt.Sprintf("job-%d", i), size(4, 8, 0),
			func(r *fleet.Request) { r.Design = fmt.Sprintf("design-%d", i) }))
	}
	var wg sync.WaitGroup
	rounds := make([]fleet.Round, racers)
	errs := make([]error, racers)
	for i := range racers {
		controller := fleet.New(y.storage, y.policy, y.clock.now)
		wg.Go(func() { rounds[i], errs[i] = controller.Schedule(t.Context()) })
	}
	wg.Wait()
	total := 0
	for i := range racers {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		total += len(rounds[i].Admitted)
	}
	if live := y.snapshot().Live; total != 1 || len(live) != 1 {
		t.Errorf("%d admissions and %d live reservations for one slot", total, len(live))
	}
}

func TestBackfillCannotDelayTheHeadOfTheQueue(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("running", size(2, 4, 0), lasting(10*time.Minute, 10*time.Minute)))
	y.launch(admitted(t, y.round(), "running"))
	y.enqueue(job("head", size(4, 8, 0), func(r *fleet.Request) { r.Priority = 1 }))
	y.enqueue(job("long", size(2, 4, 0), lasting(5*time.Minute, time.Hour)))
	y.enqueue(job("short", size(2, 4, 0), lasting(5*time.Minute, 9*time.Minute)))
	r := y.round()
	wantPlaced(t, r, map[string]string{"short": "b"})
	if d := decision(t, r, "head"); !d.Earliest.Equal(epoch().Add(10*time.Minute)) || d.EarliestHost != "b" {
		t.Errorf("head = %+v, want an estimated start on b in ten minutes", d)
	}
	if got := codes(decision(t, r, "long").Reasons); !slices.Contains(got, "b:held") {
		t.Errorf("long = %v, want it kept off the held capacity", got)
	}
	if want := epoch().Add(2 * time.Minute); !r.NextWake.Equal(want) {
		t.Errorf("next wake = %v, want the launch limit of the new admission at %v", r.NextWake, want)
	}
}

// A low-priority whole-host job competes with an endless supply of small urgent ones.
func TestAgedJobIsEventuallyServed(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("whole", size(4, 8, 0)))
	running := map[string]fleet.Reservation{}
	ends := map[string]time.Time{}
	for i := range 120 {
		for _, half := range []string{"x", "y"} {
			y.enqueue(job(fmt.Sprintf("small-%d-%s", i, half), size(2, 4, 0), lasting(7*time.Minute, 7*time.Minute),
				func(r *fleet.Request) { r.Priority = 100 }))
		}
		for _, a := range y.round().Admitted {
			if a.Request.ID == "whole" {
				if waited := y.clock.now().Sub(epoch()); waited < 7*time.Minute || waited > time.Hour+7*time.Minute {
					t.Errorf("whole-host job served after %v", waited)
				}
				return
			}
			y.launch(a)
			running[a.Request.ID], ends[a.Request.ID] = a, y.clock.now().Add(7*time.Minute)
		}
		y.pass(time.Minute)
		for id, a := range running {
			if !ends[id].After(y.clock.now()) {
				y.finish(a, 7*time.Minute)
				delete(running, id)
			}
		}
	}
	t.Error("the aged job was never served")
}

// Every run here takes twice its share, so the host is never free of overrun while anything runs.
func TestAgedQuietJobIsServedDespiteOverrun(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("suite", size(1, 1, 0), quiet))
	overrun := false
	running := map[string]fleet.Reservation{}
	ends := map[string]time.Time{}
	for i := range 120 {
		y.enqueue(job(fmt.Sprintf("small-%d", i), size(1, 1, 0), lasting(7*time.Minute, 7*time.Minute),
			func(r *fleet.Request) { r.Priority = 1 }))
		busy := 2 * len(running)
		round := y.round()
		for _, a := range round.Admitted {
			if a.Request.ID == "suite" {
				if !overrun || busy != 0 || len(round.Admitted) != 1 {
					t.Fatalf(
						"suite at minute %d after overrun=%t, busy CPUs=%d, admitted=%v",
						i,
						overrun,
						busy,
						placed(round),
					)
				}
				return
			}
			if busy++; busy > 4 {
				t.Fatalf("%s was admitted to a host with four processors in use", a.Request.ID)
			}
			y.launch(a)
			running[a.Request.ID], ends[a.Request.ID] = a, y.clock.now().Add(7*time.Minute)
		}
		y.clock.advance(time.Minute)
		for id, a := range running {
			if !ends[id].After(y.clock.now()) {
				y.finish(a, 7*time.Minute)
				delete(running, id)
			}
		}
		o := fleet.Observation{Host: "b", Boot: "b-boot-1", Usage: map[int64]fleet.Resources{}}
		for _, a := range running {
			o.Usage[a.Ticket.Fence] = size(2, 0, 0)
		}
		y.report(o)
		if !overrun && len(running) > 0 {
			overrun = y.snapshot().Hosts[0].OverrunMilliCPU > 0
		}
	}
	t.Error("the aged quiet job was never served")
}

func TestWaitingRaisesPriorityBeforeStarvation(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	whole := func(id string, priority int) fleet.Request {
		return job(id, size(4, 8, 0), lasting(40*time.Minute, time.Hour),
			func(r *fleet.Request) { r.Priority = priority })
	}
	y.enqueue(whole("running", 0))
	a := admitted(t, y.round(), "running")
	y.launch(a)
	y.enqueue(whole("patient", 0))
	y.clock.advance(40 * time.Minute)
	y.report(y.seen["b"])
	y.enqueue(whole("newcomer", 1))
	y.finish(a, 40*time.Minute)
	r := y.round()
	wantPlaced(t, r, map[string]string{"patient": "b"})
	if decision(t, r, "patient").Aged {
		t.Error("patient was served by starvation protection, which this test does not cover")
	}
}

func TestPlacementPrefersOrdinaryHostsAndLocalInputs(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.enqueue(job("plain", size(1, 1, 0)))
	wantPlaced(t, y.round(), map[string]string{"plain": "b"})

	y = newYard(t)
	near, far := hostB(), hostB()
	near.ID, near.BytesPerSecond, far.BytesPerSecond = "z", 1<<20, 1<<20
	y.join(far, near)
	y.report(fleet.Observation{Host: "z", Boot: "z-boot-1", Cached: []string{"sha256:closure"}})
	y.enqueue(job("cached", size(1, 1, 0), func(r *fleet.Request) {
		r.Inputs = []fleet.Input{{Digest: "sha256:closure", Bytes: gib}}
	}))
	wantPlaced(t, y.round(), map[string]string{"cached": "z"})
}

// moved is what a controller lists for a request: the source, which is sent for every run, and the closure of the
// project's tools, whose size is not known.
func moved(r *fleet.Request) {
	r.Workload = "suite"
	r.Inputs = []fleet.Input{{Digest: "sha256:pack", Bytes: 40 << 20}, {Digest: "sha256:tools", Bytes: 1}}
}

// afterRunOn runs the suite on z, which then has the tools and that transfer rate, and enrolls an equal host a.
func afterRunOn(t *testing.T, rateZ, rateA int64) *yard {
	t.Helper()
	y := newYard(t)
	a, z := hostB(), hostB()
	a.ID, z.ID = "a", "z"
	y.join(z)
	y.enqueue(job("seed", size(4, 8, 0), moved))
	seed := admitted(t, y.round(), "seed")
	y.launch(seed)
	y.pass(time.Minute)
	y.finish(seed, time.Minute)
	z.BytesPerSecond, a.BytesPerSecond = rateZ, rateA
	y.must(y.SetHost(t.Context(), z))
	y.report(fleet.Observation{Host: "z", Boot: "z-boot-1", Cached: []string{"sha256:tools"}})
	y.join(a)
	return y
}

func TestToolsDecideBetweenHostsOfEqualSpeed(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	for name, tc := range map[string]struct {
		rateZ, rateA int64
		want         string
	}{
		"neither rate is known":                 {0, 0, "z"},
		"the rate of a is not known":            {10 * mib, 0, "z"},
		"the rate of z is not known":            {0, 10 * mib, "z"},
		"a is faster by a fraction of a second": {10 * mib, 11 * mib, "z"},
		"a is faster by many seconds":           {mib, 40 * mib, "a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := afterRunOn(t, tc.rateZ, tc.rateA)
			y.enqueue(job("again", size(4, 8, 0), moved))
			wantPlaced(t, y.round(), map[string]string{"again": tc.want})
		})
	}
}

func TestAnUnknownRateDoesNotKeepWorkWaiting(t *testing.T) {
	t.Parallel()
	y := afterRunOn(t, 10<<20, 0)
	y.enqueue(job("again", size(4, 8, 0), moved), job("beside", size(4, 8, 0), moved))
	r := y.round()
	got := placed(r)
	hosts := []string{got["again"], got["beside"]}
	slices.Sort(hosts)
	if len(r.Admitted) != 2 || !slices.Equal(hosts, []string{"a", "z"}) {
		t.Errorf("want both jobs on distinct hosts, got %+v", r.Decisions)
	}
}

// Work that could run on either host leaves the one with the tools to the work that needs them.
func TestToolsDecideAcrossRequestsPlacedTogether(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	a, b := hostB(), hostB()
	a.ID = "a"
	y.join(a, b)
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Cached: []string{"sha256:tools"}})
	y.enqueue(job("anywhere", size(4, 8, 0)), job("suite", size(4, 8, 0), moved))
	wantPlaced(t, y.round(), map[string]string{"anywhere": "b", "suite": "a"})
}

func TestDesignsShareEqualPriorityCapacity(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	for i := range 4 {
		y.enqueue(job(fmt.Sprintf("busy-%d", i), size(2, 4, 0), func(r *fleet.Request) { r.Design = "busy" }))
	}
	y.clock.advance(time.Second)
	y.enqueue(job("late", size(2, 4, 0), func(r *fleet.Request) { r.Design = "other" }))
	if got := placed(y.round()); len(got) != 2 || got["late"] != "b" {
		t.Errorf("placed %v, want one from each Design", got)
	}
}

func TestMeasurementsReplaceDeclaredEstimates(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	suite := func(r *fleet.Request) { r.Workload = "suite" }
	for i := range 3 {
		y.enqueue(job(fmt.Sprintf("past-%d", i), size(4, 4, 0), suite))
		a := admitted(t, y.round(), fmt.Sprintf("past-%d", i))
		y.launch(a)
		y.pass(3 * time.Minute)
		done := y.receipt(a, 3*time.Minute)
		done.Peak = fleet.Resources{Memory: 6 * gib}
		if _, err := y.Finish(t.Context(), done); err != nil {
			t.Fatal(err)
		}
		if _, err := y.Release(t.Context(), a.Ticket); err != nil {
			t.Fatal(err)
		}
	}
	y.enqueue(job("now", size(4, 4, 0), suite), job("next", size(4, 4, 0)))
	r := y.round()
	if held := admitted(t, r, "now").Held; held.Memory != 6*gib {
		t.Errorf("held %d bytes, want the measured peak", held.Memory)
	}
	if d := decision(t, r, "next"); !d.Earliest.Equal(y.clock.now().Add(3 * time.Minute)) {
		t.Errorf("next is estimated in %v, want the measured three minutes", d.Earliest.Sub(y.clock.now()))
	}
}

// A measured peak can include memory a run did not need, such as cached files. A host that finished a run can take the
// next one.
func TestMeasuredPeakCannotBlockItsOwnHost(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.Protected = size(0, 2, 0)
	y.join(h)
	suite := func(r *fleet.Request) { r.Workload = "suite" }
	y.enqueue(job("past", size(1, 1, 0), suite))
	a := admitted(t, y.round(), "past")
	y.launch(a)
	done := y.receipt(a, time.Minute)
	done.Peak = fleet.Resources{Memory: 7 * gib}
	_, err := y.Finish(t.Context(), done)
	y.must(err)
	_, err = y.Release(t.Context(), a.Ticket)
	y.must(err)
	y.enqueue(job("now", size(1, 1, 0), suite))
	if held := admitted(t, y.round(), "now").Held; held.Memory != 6*gib {
		t.Errorf("held %d bytes, want all that the host offers", held.Memory)
	}
}

func TestPlacementCanBeDisabledWithoutLosingWork(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.enqueue(job("inflight", size(1, 1, 0)))
	a := admitted(t, y.round(), "inflight")
	y.launch(a)
	y.enqueue(job("waiting", size(1, 1, 0)))
	y.must(y.SetPlacement(t.Context(), false))
	r := y.round()
	if d := decision(t, r, "waiting"); len(r.Admitted) != 0 ||
		!slices.Equal(codes(d.Reasons), []string{":placement_off"}) {
		t.Errorf("disabled placement = %+v", r)
	}
	y.finish(a, time.Minute)
	if s := y.snapshot(); len(s.Settled) != 1 || len(s.Queue) != 1 {
		t.Errorf("settled %d, queued %d; want the history and the queue intact", len(s.Settled), len(s.Queue))
	}
	y.must(y.SetPlacement(t.Context(), true))
	wantPlaced(t, y.round(), map[string]string{"waiting": "b"})
}

func TestOnlyRelevantHostsCanDelayPlanning(t *testing.T) {
	t.Parallel()
	h := hostB()
	q := job("queued", size(4, 8, 0))
	snap := fleet.Snapshot{At: epoch(), Queue: []fleet.Queued{{Request: q}}}
	if !snap.Relevant(fleet.HostStatus{Host: h}) {
		t.Fatal("ignored delayed feasible host")
	}
	h.Projects = []string{"elsewhere"}
	if !snap.Relevant(fleet.HostStatus{Host: h}) {
		t.Fatal("old membership blocked probing")
	}
	if snap.Relevant(fleet.HostStatus{Host: h, Owner: fleet.OwnerPolicy{Only: "elsewhere"}}) {
		t.Fatal("waited for an excluded project")
	}
	h = hostB()
	snap.Queue[0].Request.Need = size(6, 12, 1)
	if snap.Relevant(fleet.HostStatus{Host: h}) {
		t.Fatal("waited for an undersized host")
	}
}

func TestMeasuredPeaksAcrossHosts(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	a, b := hostA(), hostB()
	a.Capacity.Storage, b.Capacity.Storage = 8*gib, 16*gib
	// The combined peak fits neither host, and clipping it to either capacity still overestimates demand.
	peaks := map[string]fleet.Resources{
		a.ID: {Memory: 12 * gib, Storage: 5 * gib},
		b.ID: {Memory: 6 * gib, Storage: 14 * gib},
	}
	y.join(a, b)
	pair := func(prefix string) fleet.Round {
		for _, h := range []fleet.Host{a, b} {
			q := job(prefix+h.ID, size(1, 1, 0))
			q.Workload, q.Hosts = "suite", []string{h.ID}
			y.enqueue(q)
		}
		return y.round()
	}
	first := pair("past-")
	for _, h := range []fleet.Host{a, b} {
		r := admitted(t, first, "past-"+h.ID)
		y.launch(r)
		done := y.receipt(r, time.Minute)
		done.Peak = peaks[h.ID]
		_, err := y.Finish(t.Context(), done)
		y.must(err)
		_, err = y.Release(t.Context(), r.Ticket)
		y.must(err)
	}
	repeat := pair("repeat-")
	for _, h := range []fleet.Host{a, b} {
		held := admitted(t, repeat, "repeat-"+h.ID).Held
		want := peaks[h.ID]
		if held.Memory != want.Memory || held.Storage != want.Storage {
			t.Errorf("%s held %+v, want memory %d and storage %d", h.ID, held, want.Memory, want.Storage)
		}
	}
}
