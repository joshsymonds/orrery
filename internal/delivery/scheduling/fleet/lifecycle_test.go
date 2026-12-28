package fleet_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestLaunchRechecksTheHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code   fleet.ReasonCode
		change func(*yard)
	}{
		{fleet.ReasonStale, func(y *yard) { y.clock.advance(61 * time.Second) }},
		{fleet.ReasonLaunchBy, func(y *yard) { y.pass(2 * time.Minute) }},
		{fleet.ReasonNoise, func(y *yard) {
			y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Unmanaged: size(1, 0, 0)})
		}},
		{fleet.ReasonTrust, func(y *yard) { y.must(y.SetHost(y.t.Context(), hostA())) }},
		{fleet.ReasonPlacementOff, func(y *yard) { y.must(y.SetPlacement(y.t.Context(), false)) }},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			h := hostA()
			h.Trust = []string{"bindings"}
			y.join(h)
			y.enqueue(job("suite", size(1, 1, 0), quiet, func(r *fleet.Request) { r.Trust = []string{"bindings"} }))
			a := admitted(t, y.round(), "suite")
			tc.change(y)
			_, err := y.Launch(t.Context(), a.Ticket, a.Boot)
			var refused *fleet.IneligibleError
			if !errors.As(err, &refused) || !slices.Contains(codes(refused.Reasons), "a:"+string(tc.code)) &&
				!slices.Contains(codes(refused.Reasons), ":"+string(tc.code)) {
				t.Fatalf("launch = %v, want a refusal for %s", err, tc.code)
			}
			s := y.snapshot()
			if len(s.Live) != 0 || len(s.Queue) != 1 || s.Queue[0].Voided != 1 || s.Totals.Launches != 0 {
				t.Errorf("after the refusal: live %+v, queue %+v", s.Live, s.Queue)
			}
			_, err = y.Launch(t.Context(), a.Ticket, a.Boot)
			wantErr(t, "launch on the voided ticket", err, fleet.ErrFenced)
		})
	}
}

func TestRebootFencesOldAdmissions(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA(), hostB())
	y.enqueue(job("started", size(8, 1, 0)), job("reserved", size(4, 1, 0)))
	r := y.round()
	started, reserved := admitted(t, r, "started"), admitted(t, r, "reserved")
	y.launch(started)
	y.pass(time.Minute)
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-2"})
	y.report(fleet.Observation{Host: "b", Boot: "b-boot-2"})

	s := y.snapshot()
	if len(s.Live) != 0 || len(s.Queue) != 1 || s.Queue[0].Request.ID != "reserved" {
		t.Fatalf("after the reboot: live %+v, queue %+v", s.Live, s.Queue)
	}
	if got := s.Settled; len(got) != 1 || got[0].Phase != fleet.Interrupted || got[0].Outcome != fleet.OutcomeUnknown {
		t.Errorf("the started execution settled as %+v, want interrupted with an unknown outcome", got)
	}
	_, err := y.Launch(t.Context(), reserved.Ticket, reserved.Boot)
	wantErr(t, "launch for the old boot", err, fleet.ErrFenced)
	_, err = y.Finish(t.Context(), y.receipt(started, time.Minute))
	wantErr(t, "a late receipt", err, fleet.ErrFenced)
	_, err = y.Observe(t.Context(), fleet.Observation{Host: "a", Boot: "a-boot-1", At: y.clock.now()})
	wantErr(t, "a report from the old boot", err, fleet.ErrStale)
	again := admitted(t, y.round(), "reserved")
	if again.Ticket.Fence <= reserved.Ticket.Fence || again.Boot != "b-boot-2" {
		t.Errorf("replacement %+v does not supersede %+v", again.Ticket, reserved.Ticket)
	}
	_, err = y.Launch(t.Context(), again.Ticket, "b-boot-1")
	var refused *fleet.IneligibleError
	if !errors.As(err, &refused) || !slices.Equal(codes(refused.Reasons), []string{"b:rebooted"}) {
		t.Errorf("launch naming another boot = %v", err)
	}
}

func TestObservationsCannotRunBackwards(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA())
	earlier := y.clock.now().Add(-time.Second)
	_, err := y.Observe(t.Context(), fleet.Observation{Host: "a", Boot: "a-boot-1", At: earlier})
	wantErr(t, "an older report", err, fleet.ErrStale)
	_, err = y.Observe(t.Context(), fleet.Observation{Host: "a", Boot: "a-boot-1", At: earlier.Add(time.Hour)})
	wantErr(t, "a report from the future", err, fleet.ErrInvalid)
	_, err = y.Observe(t.Context(), fleet.Observation{Host: "stranger", Boot: "x", At: y.clock.now()})
	wantErr(t, "a report from an unknown host", err, fleet.ErrUnknown)
}

func TestCapacityIsHeldThroughCleanup(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.enqueue(job("first", size(4, 8, 0)), job("second", size(4, 8, 0)))
	a := admitted(t, y.round(), "first")
	y.launch(a)
	_, err := y.Release(t.Context(), a.Ticket)
	wantErr(t, "release before the receipt", err, fleet.ErrInvalid)
	y.pass(time.Minute)
	if _, err = y.Finish(t.Context(), y.receipt(a, time.Minute)); err != nil {
		t.Fatal(err)
	}
	if r := y.round(); len(r.Admitted) != 0 {
		t.Errorf("admitted %+v during cleanup", r.Admitted)
	}
	if _, err = y.Release(t.Context(), a.Ticket); err != nil {
		t.Fatal(err)
	}
	wantPlaced(t, y.round(), map[string]string{"second": "b"})
}

func TestPhysicalLaunchIsAccountedOnce(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.MicrosPerHour = 600_000
	y.join(h)
	y.must(y.SetBudget(t.Context(), "monthly", 1_000_000))
	request := job("paid", size(2, 2, 0), func(r *fleet.Request) { r.Budget = "monthly" })
	y.enqueue(request, request)
	a := admitted(t, y.round(), "paid")
	// Half the host for the 20-minute limit.
	if a.CeilingMicros != 100_000 {
		t.Errorf("ceiling = %d, want 100000", a.CeilingMicros)
	}
	y.pass(time.Minute)
	y.launch(a)
	g, err := y.Launch(t.Context(), a.Ticket, a.Boot)
	if err != nil || g.First {
		t.Errorf("a repeated launch = %+v, %v; want the existing grant", g, err)
	}
	y.enqueue(request)
	y.pass(6 * time.Minute)
	done := y.receipt(a, 6*time.Minute)
	done.CPUTime, done.TransferBytes = 9*time.Minute, 7
	for range 2 {
		if _, err = y.Finish(t.Context(), done); err != nil {
			t.Fatal(err)
		}
	}
	contrary := done
	contrary.Outcome = fleet.OutcomeFailed
	_, err = y.Finish(t.Context(), contrary)
	wantErr(t, "a contradictory receipt", err, fleet.ErrConflict)
	for range 2 {
		if _, err = y.Release(t.Context(), a.Ticket); err != nil {
			t.Fatal(err)
		}
		if _, err = y.Finish(t.Context(), done); err != nil {
			t.Fatal(err)
		}
	}
	y.enqueue(request)
	s := y.snapshot()
	want := fleet.Totals{Launches: 1, Succeeded: 1, CostMicros: 30_000, TransferBytes: 7, QueueTime: time.Minute,
		RunTime: 6 * time.Minute, CPUTime: 9 * time.Minute}
	if s.Totals != want {
		t.Errorf("totals = %+v, want %+v", s.Totals, want)
	}
	if len(s.Queue) != 0 || s.Budgets[0].SpentMicros != 30_000 || s.Budgets[0].CommittedMicros != 0 {
		t.Errorf("queue %+v, budgets %+v", s.Queue, s.Budgets)
	}
	if n, pruneErr := y.Prune(t.Context(), y.clock.now().Add(time.Second)); n != 1 || pruneErr != nil {
		t.Errorf("Prune = %d, %v", n, pruneErr)
	}
	if s = y.snapshot(); s.Totals != want || len(s.Settled) != 0 || s.Budgets[0].SpentMicros != 30_000 {
		t.Errorf("pruning changed the account: %+v, %+v", s.Totals, s.Budgets)
	}
	_, err = y.Finish(t.Context(), done)
	wantErr(t, "a receipt after pruning", err, fleet.ErrFenced)
}

func TestReusedIDWithOtherContentIsRefused(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.enqueue(job("same", size(1, 1, 0)))
	wantErr(t, "a different request", y.Enqueue(t.Context(), job("same", size(2, 1, 0))), fleet.ErrConflict)
	for name, change := range map[string]func(*fleet.Request){
		"no id":       func(r *fleet.Request) { r.ID = "" },
		"no project":  func(r *fleet.Request) { r.Project = "" },
		"no platform": func(r *fleet.Request) { r.Platform = "" },
		"no limit":    func(r *fleet.Request) { r.Limit = 0 },
		"no cpu":      func(r *fleet.Request) { r.Need.MilliCPU = 0 },
		"negative":    func(r *fleet.Request) { r.Need.Devices = map[string]int64{"gpu": -1} },
		"future":      func(r *fleet.Request) { r.Submitted = epoch().Add(time.Hour) },
	} {
		wantErr(t, name, y.Enqueue(t.Context(), job("bad", size(1, 1, 0), change)), fleet.ErrInvalid)
	}
}

func TestWithdrawBeforeAndAfterLaunch(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA())
	y.enqueue(job("queued", size(1, 1, 0)))
	if live, err := y.Withdraw(t.Context(), "queued"); live != nil || err != nil {
		t.Errorf("withdraw queued = %+v, %v", live, err)
	}
	y.enqueue(job("reserved", size(8, 1, 0)))
	a := admitted(t, y.round(), "reserved")
	if live, err := y.Withdraw(t.Context(), "reserved"); live != nil || err != nil {
		t.Errorf("withdraw reserved = %+v, %v", live, err)
	}
	_, err := y.Launch(t.Context(), a.Ticket, a.Boot)
	wantErr(t, "launch after withdrawal", err, fleet.ErrFenced)
	y.enqueue(job("launched", size(8, 1, 0)))
	a = admitted(t, y.round(), "launched")
	y.launch(a)
	// The process must be stopped first. Its capacity stays held until then.
	live, err := y.Withdraw(t.Context(), "launched")
	if err != nil || live == nil || live.Ticket != a.Ticket || len(y.snapshot().Live) != 1 {
		t.Errorf("withdraw launched = %+v, %v", live, err)
	}
}

func TestQuietSuiteReportsContamination(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA())
	y.enqueue(job("suite", size(1, 1, 0), quiet))
	y.pass(time.Minute)
	a := admitted(t, y.round(), "suite")
	y.launch(a)
	y.enqueue(job("competitor", size(1, 1, 0)))
	if r := y.round(); len(r.Admitted) != 0 {
		t.Errorf("admitted %+v beside a quiet suite", r.Admitted)
	}
	y.pass(time.Minute)
	if got := y.snapshot().Live[0].Interference; got != nil {
		t.Errorf("a quiet host reported interference %+v", got)
	}
	began := y.clock.now()
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1", Unmanaged: size(3, 2, 0), Detail: "make -j3"})
	y.clock.advance(90 * time.Second)
	y.report(fleet.Observation{Host: "a", Boot: "a-boot-1"})
	got, err := y.Finish(t.Context(), y.receipt(a, 150*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	seen := got.Interference
	if seen == nil || seen.Count != 1 || !seen.First.Equal(began) || seen.Worst.MilliCPU != 3000 ||
		seen.Detail != "make -j3" || seen.Unobserved != 90*time.Second {
		t.Fatalf("interference = %+v", seen)
	}
	if _, err = y.Release(t.Context(), a.Ticket); err != nil {
		t.Fatal(err)
	}
	if totals := y.snapshot().Totals; totals.Contaminated != 1 || totals.QueueTime != time.Minute ||
		totals.RunTime != 150*time.Second {
		t.Errorf("totals = %+v, want queue and run time apart", totals)
	}
}

// Memory that other programs hold does not disturb a quiet run while the run has what it reserved.
func TestQuietRunToleratesMemoryInUse(t *testing.T) {
	t.Parallel()
	for name, protected := range map[string]int64{"protected": 2, "unprotected": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			h := hostB()
			h.Protected = size(0, protected, 0)
			y.join(h)
			idle := func(memory int64) {
				y.report(fleet.Observation{Host: "b", Boot: "b-boot-1", Unmanaged: size(0, memory, 0)})
			}
			idle(5)
			y.enqueue(job("suite", size(1, 4, 0), quiet))
			if got := codes(decision(t, y.round(), "suite").Reasons); !slices.Equal(got, []string{"b:capacity"}) {
				t.Errorf("suite without room for its memory = %v", got)
			}
			idle(1)
			a := admitted(t, y.round(), "suite")
			y.launch(a)
			y.clock.advance(30 * time.Second)
			idle(4)
			if got := y.snapshot().Live[0].Interference; got != nil {
				t.Errorf("idle programs count as interference: %+v", got)
			}
			y.clock.advance(30 * time.Second)
			idle(6)
			got := y.snapshot().Live[0].Interference
			if got == nil || got.Count != 1 || got.Worst.Memory != 6*gib {
				t.Errorf("interference = %+v once the reserved memory is taken", got)
			}
		})
	}
}

func TestDrainEmptiesAHost(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostA())
	y.enqueue(job("running", size(4, 1, 0)))
	running := admitted(t, y.round(), "running")
	y.launch(running)
	y.enqueue(job("reserved", size(1, 1, 0)))
	reserved := admitted(t, y.round(), "reserved")
	y.must(y.Drain(t.Context(), "a", y.clock.now().Add(5*time.Minute)))
	_, err := y.Launch(t.Context(), reserved.Ticket, reserved.Boot)
	wantErr(t, "launch on a draining host", err, fleet.ErrFenced)
	r := y.round()
	if got := codes(
		decision(t, r, "reserved").Reasons,
	); len(r.Admitted) != 0 ||
		!slices.Equal(got, []string{"a:draining"}) {
		t.Errorf("placement on a draining host = %v", got)
	}
	wantErr(t, "removal of a busy host", y.RemoveHost(t.Context(), "a"), fleet.ErrBusy)
	if s := y.snapshot().Hosts[0]; !s.Draining || s.Drained {
		t.Errorf("host = %+v, want it draining", s)
	}
	y.finish(running, time.Minute)
	if s := y.snapshot().Hosts[0]; !s.Drained {
		t.Errorf("host = %+v, want it drained", s)
	}
	y.must(y.Resume(t.Context(), "a"))
	wantPlaced(t, y.round(), map[string]string{"reserved": "a"})
}

func TestTransientMemberJoinsWithinItsGrantAndIsInterrupted(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.join(hostB())
	y.must(y.SetBudget(t.Context(), "design", 400_000))
	spend := func(r *fleet.Request) { r.Budget = "design" }
	y.enqueue(job("local", size(4, 8, 0)))
	y.launch(admitted(t, y.round(), "local"))
	y.enqueue(job("backlog", size(4, 8, 0), spend), job("private", size(1, 1, 0), spend,
		func(r *fleet.Request) { r.Trust = []string{"bindings"} }),
		job("expensive", size(8, 8, 0), spend, lasting(time.Hour, 2*time.Hour)))

	elastic := fleet.Host{
		ID:            "elastic",
		Platform:      "linux/amd64",
		Capacity:      size(8, 16, 0),
		Projects:      []string{"orrery"},
		Transient:     true,
		MicrosPerHour: 300_000,
		InterruptPPM:  50_000,
	}
	wantErr(t, "membership without an end", y.SetHost(t.Context(), elastic), fleet.ErrInvalid)
	elastic.ExpiresAt = epoch().Add(6 * time.Hour)
	wantErr(t, "a priced member without a budget", y.SetHost(t.Context(), elastic), fleet.ErrInvalid)
	elastic.BudgetMicros = 500_000
	y.join(elastic)

	r := y.round()
	wantPlaced(t, r, map[string]string{"backlog": "elastic"})
	if got := codes(decision(t, r, "private").Reasons); !slices.Contains(got, "elastic:trust") {
		t.Errorf("private = %v", got)
	}
	if got := codes(decision(t, r, "expensive").Reasons); !slices.Contains(got, "elastic:budget") {
		t.Errorf("expensive = %v", got)
	}
	a := admitted(t, r, "backlog")
	y.launch(a)
	y.pass(3 * time.Minute)
	lost, err := y.Interrupt(t.Context(), "elastic", a.Boot)
	if err != nil || len(lost) != 1 || lost[0].Ticket != a.Ticket || lost[0].Phase != fleet.Interrupted {
		t.Fatalf("Interrupt = %+v, %v", lost, err)
	}
	// Half the host for three minutes, charged once however often the loss is reported.
	if lost, err = y.Interrupt(t.Context(), "elastic", a.Boot); err != nil || len(lost) != 1 {
		t.Errorf("repeated Interrupt = %+v, %v", lost, err)
	}
	if s := y.snapshot(); s.Totals.Interrupted != 1 || s.Totals.CostMicros != 7_500 {
		t.Errorf("totals = %+v", s.Totals)
	}
	retry := job("backlog/2", size(4, 8, 0), spend, func(r *fleet.Request) { r.Submitted = a.Request.Submitted })
	y.enqueue(retry)
	r = y.round()
	if d := decision(t, r, "backlog/2"); d.Waited != 3*time.Minute || len(r.Admitted) != 0 {
		t.Errorf("replacement = %+v, want it waiting at its original age", d)
	}
	y.must(y.RemoveHost(t.Context(), "elastic"))
}

func TestSharedBudgetIsCommittedOnce(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.MicrosPerHour = 600_000
	other := h
	other.ID = "c"
	y.join(h, other)
	y.must(y.SetBudget(t.Context(), "small", 250_000))
	spend := func(r *fleet.Request) { r.Budget = "small" }
	// Each may cost 200000. Only one fits the budget although both hosts are free.
	y.enqueue(job("one", size(4, 1, 0), spend), job("two", size(4, 1, 0), spend))
	r := y.round()
	d := decision(t, r, "two")
	if len(r.Admitted) != 1 || d.Action != fleet.ActionWait ||
		!slices.Contains(codes(d.Reasons), "c:budget_committed") {
		t.Errorf("round = %+v", r)
	}
	y.launch(r.Admitted[0])
	y.pass(time.Minute)
	y.finish(r.Admitted[0], time.Minute)
	if got := y.round(); len(got.Admitted) != 1 {
		t.Errorf("the released commitment was not reused: %+v", got.Decisions)
	}
}

func TestTransferIsNotALaunch(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.MicrosPerHour = 600_000
	y.join(h)
	y.must(y.SetBudget(t.Context(), "monthly", 1_000_000))
	y.enqueue(job("transfer", size(2, 2, 0), func(r *fleet.Request) { r.Budget = "monthly" }))
	a := admitted(t, y.round(), "transfer")
	_, err := y.Launch(t.Context(), a.Ticket, a.Boot)
	y.must(err)
	y.pass(time.Minute)
	if s := y.snapshot(); s.Totals.Launches != 0 || s.Budgets[0].CommittedMicros != 100_000 {
		t.Errorf("transfer: %+v %+v", s.Totals, s.Budgets)
	}
	r := y.receipt(a, 0)
	r.Outcome = fleet.OutcomeStopped
	_, err = y.Finish(t.Context(), r)
	y.must(err)
	_, err = y.Release(t.Context(), a.Ticket)
	y.must(err)
	if s := y.snapshot(); s.Totals.Launches != 0 || s.Totals.CostMicros != 0 || s.Budgets[0].SpentMicros != 0 ||
		s.Budgets[0].CommittedMicros != 0 {
		t.Errorf("cancel: %+v %+v", s.Totals, s.Budgets)
	}
}

func TestInterruptBeforeAcknowledgment(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.MicrosPerHour = 600000
	y.join(h)
	ctx := t.Context()
	y.must(y.SetBudget(ctx, "monthly", 100000))
	y.enqueue(job("unanswered", size(2, 2, 0), func(q *fleet.Request) { q.Budget = "monthly" }))
	a := admitted(t, y.round(), "unanswered")
	_, err := y.Launch(ctx, a.Ticket, a.Boot)
	y.must(err)
	y.pass(time.Minute)
	_, err = y.Interrupt(ctx, h.ID, a.Boot)
	y.must(err)
	if s := y.snapshot(); s.Totals.Launches != 0 || s.Budgets[0].CommittedMicros != 100000 {
		t.Error("lost hold", s.Totals, s.Budgets)
	}
	for range 2 {
		_, err = y.Acknowledge(ctx, a.Ticket, epoch())
		y.must(err)
	}
	if s := y.snapshot(); s.Totals.Launches != 1 || s.Budgets[0].CommittedMicros != 0 || s.Totals.CostMicros != 5000 {
		t.Error(s.Totals, s.Budgets)
	}
}
