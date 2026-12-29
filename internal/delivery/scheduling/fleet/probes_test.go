package fleet_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestProbePinBesideLiveWork(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.Protected = size(1, 1, 0)
	y.join(h)
	y.enqueue(job("live", size(1, 1, 0)))
	r := admitted(t, y.round(), "live")
	y.launch(r)
	y.enqueue(job("pin", size(2, 4, 0), pinnedTo(h.ID)))
	check := func(label string, use fleet.Resources, ready bool) {
		t.Helper()
		y.report(fleet.Observation{
			Host: h.ID, Boot: r.Boot, Usage: map[int64]fleet.Resources{r.Ticket.Fence: use},
		})
		s := y.snapshot()
		p := y.Probes(s)
		if !p.Relevant(s.Hosts[0]) || p.ReadyPin(s.Hosts[0]) != ready {
			t.Fatalf("%s: want continued sampling and pin ready=%t, host %+v", label, ready, s.Hosts[0])
		}
	}
	use := size(1, 3, 0)
	check("exact fit", use, true)
	use.MilliCPU++
	check("overrun", use, false)
	use.MilliCPU--
	check("overrun ended", use, true)
	use.Memory++
	check("memory peak", use, false)
	check("memory still held", r.Held, false)
	if got := y.round(); len(got.Admitted) != 0 {
		t.Fatal("planner ignored held memory", got)
	}
}

func TestProbeQuietPinUsesLedgerThreshold(t *testing.T) {
	t.Parallel()
	y := newYard(t, func(p *fleet.Policy) { p.QuietMilliCPU = 500 })
	h := hostB()
	y.join(h)
	y.enqueue(job("pin", size(1, 1, 0), quiet, pinnedTo(h.ID)))
	o := y.seen[h.ID]
	o.Unmanaged.MilliCPU = y.policy.QuietMilliCPU + 1
	y.report(o)
	s := y.snapshot()
	if y.Probes(s).ReadyPin(s.Hosts[0]) {
		t.Fatal("noisy host skipped comparison")
	}
	o.Unmanaged.MilliCPU--
	y.report(o)
	s = y.snapshot()
	if !y.Probes(s).ReadyPin(s.Hosts[0]) {
		t.Fatal("quiet host delayed pin")
	}
	admitted(t, y.round(), "pin")
}

func TestProbePinBudgetHeadroom(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.MicrosPerHour = 600000
	y.join(h)
	for _, id := range []string{"a", "design", "z"} {
		y.must(y.SetBudget(t.Context(), id, 200000))
	}
	y.enqueue(job("live", size(2, 2, 0), chargeDesign))
	r := admitted(t, y.round(), "live")
	y.enqueue(job("pin", size(2, 2, 0), chargeDesign, pinnedTo(h.ID)))
	check := func(want bool) {
		t.Helper()
		s := y.snapshot()
		p := y.Probes(s)
		if p.Relevant(s.Hosts[0]) != want || p.ReadyPin(s.Hosts[0]) != want {
			t.Fatalf("probe and pin should agree on budget headroom=%t, %+v", want, s)
		}
	}
	check(true)
	y.must(y.SetBudget(t.Context(), "design", 2*r.CeilingMicros-1))
	check(false)
	y.must(y.SetBudget(t.Context(), "design", 2*r.CeilingMicros))
	h.BudgetMicros = 2*r.CeilingMicros - 1
	y.must(y.SetHost(t.Context(), h))
	check(false)
	h.BudgetMicros++
	y.must(y.SetHost(t.Context(), h))
	check(true)
	admitted(t, y.round(), "pin")
}

func TestProbePinUsesMeasuredStorageFromAnotherHost(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	source, target := hostA(), hostB()
	source.Capacity.Storage = 8 * gib
	source.Protected.Storage = 2 * gib
	target.Capacity.Storage = 6 * gib
	y.join(source, target)
	q := job("past", size(1, 1, 0), pinnedTo(source.ID))
	q.Workload = "suite"
	y.enqueue(q)
	r := admitted(t, y.round(), q.ID)
	y.launch(r)
	done := y.receipt(r, 0)
	done.Peak.Storage = 7 * gib
	_, err := y.Finish(t.Context(), done)
	y.must(err)
	_, err = y.Release(t.Context(), r.Ticket)
	y.must(err)

	// The planner caps the measured peak at the source's unprotected capacity.
	q.ID, q.Hosts = "pin", []string{target.ID}
	y.enqueue(q)
	o := y.seen[target.ID]
	o.Unmanaged.Storage = 1
	y.report(o)
	s := y.snapshot()
	p := y.Probes(s)
	if !p.Relevant(s.Hosts[1]) || p.ReadyPin(s.Hosts[1]) {
		t.Error("one byte short of measured storage, should keep sampling without skipping comparison")
	}
	if got := y.round(); len(got.Admitted) != 0 {
		t.Fatal("planner ignored measured storage", got)
	}
	o.Unmanaged.Storage = 0
	y.report(o)
	s = y.snapshot()
	if !y.Probes(s).ReadyPin(s.Hosts[1]) {
		t.Fatal("exact fit at source capacity should skip comparison")
	}
	if got := admitted(t, y.round(), q.ID).Held.Storage; got != target.Capacity.Storage {
		t.Fatalf("held %d bytes, want %d", got, target.Capacity.Storage)
	}
}
