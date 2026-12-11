package grants

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
)

// startingRequest is fitRequest for the step gate that runs argv under the holder directory name, which declares the
// starting requirement starting.
func startingRequest(def pools.Pool, name string, starting Requirement, argv ...string) Request {
	req := fitRequest(def, name, argv...)
	req.Starting = starting
	return req
}

// TestStartingSizeUnmeasuredRequestSizedByStarting checks that a request whose command has no measured run is sized by
// its starting requirement. The box has 64 cores and no node agent, and each request declares 24 cores and 8 GiB, so two
// are granted and the third waits for cores, and the grant holds the declared size as a sized expectation on the box.
func TestStartingSizeUnmeasuredRequestSizedByStarting(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", Expectation{Machine: fitBox})
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4")
	starting := Requirement{Cores: 24, MemBytes: 8 << 30}
	declared := Expectation{
		PeakBytes: 8 << 30, CPUUsec: 24_000_000, WorkUsec: 1_000_000, Measured: true, Machine: fitBox,
	}

	first := fitQueue(t.Context(), t, b, ends, startingRequest(def, "a", starting, "remote-check"))
	wantRuns(t, b, "on the idle box, sized by its starting requirement", "a")
	if granted := first.next(t).Grant; granted == nil || granted.Expected != declared {
		t.Fatalf("grant = %+v, want the gate granted at its declared size %+v", granted, declared)
	}
	fitQueue(t.Context(), t, b, ends, startingRequest(def, "b", starting, "remote-check"))
	wantRuns(t, b, "with 24 of the box's 64 cores granted", "a", "b")
	fitQueue(t.Context(), t, b, ends, startingRequest(def, "c", starting, "remote-check"))
	wantRuns(t, b, "with 48 of the box's 64 cores granted", "a", "b")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitCores || waiter.Expected != declared {
		t.Fatalf("waiter = %+v, want it waiting for cores at %+v", waiter, declared)
	}
}

// TestStartingSizeMeasuredRequestIgnoresStarting checks that a request whose command has a measured run is judged by the
// measurement, and not by its starting requirement. Each request declares 48 cores, which would fill the box's 64 beside
// another, but its command was measured at 8 cores, so three are granted and each holds the measured size.
func TestStartingSizeMeasuredRequestIgnoresStarting(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	measured := boxGate(8, 1<<30)
	sizes.set("remote-check", measured)
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4")
	starting := Requirement{Cores: 48, MemBytes: 96 << 30}

	first := fitQueue(t.Context(), t, b, ends, startingRequest(def, "a", starting, "remote-check"))
	wantRuns(t, b, "on the idle box, judged by its measurement", "a")
	if granted := first.next(t).Grant; granted == nil || granted.Expected != measured {
		t.Fatalf("grant = %+v, want the gate granted at its measured size %+v", granted, measured)
	}
	fitQueue(t.Context(), t, b, ends, startingRequest(def, "b", starting, "remote-check"))
	fitQueue(t.Context(), t, b, ends, startingRequest(def, "c", starting, "remote-check"))
	wantRuns(t, b, "with 24 of the box's 64 cores granted by the measurement", "a", "b", "c")
}

// TestStartingSizeMeasuredRunReplacesStarting checks that a waiting request sized by its starting requirement is judged
// by the measurement once a run of its command is recorded. The first request holds 48 of the box's 64 cores, so the
// second, which declares 48 too, waits for cores. The run measures the command at 8 cores, which is what the second is
// judged by from then on, so it is granted beside the first, which keeps the size it was granted with.
func TestStartingSizeMeasuredRunReplacesStarting(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", Expectation{Machine: fitBox})
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	def := awakePool(t, "fleet", 2, "m1", "m2")
	starting := Requirement{Cores: 48, MemBytes: 8 << 30}
	argv := []string{"remote-check"}

	fitQueue(t.Context(), t, b, ends, startingRequest(def, "a", starting, argv...))
	wantRuns(t, b, "on the idle box, sized by its starting requirement", "a")
	second := fitQueue(t.Context(), t, b, ends, startingRequest(def, "b", starting, argv...))
	wantRuns(t, b, "while 48 of the box's 64 cores are granted", "a")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for cores", waiter)
	}

	sizes.set("remote-check", boxGate(8, 1<<30))
	b.CommandRecorded(fitProject, argv)
	granted := second.next(t).Grant
	if granted == nil || granted.Expected != boxGate(8, 1<<30) {
		t.Fatalf("grant = %+v, want the second gate granted at the measured %+v", granted, boxGate(8, 1<<30))
	}
	wantRuns(t, b, "once the measurement replaced the starting size", "a", "b")
}

// TestStartingSizeExpectationKeepsEveryAmount checks that a starting requirement becomes a sized expectation that carries
// each amount it declares: its cores as CPU time over one second of work, its memory as the peak, and its GPUs and video
// memory as declared. The machine the expectation names is kept, and a measured expectation is returned as it is.
func TestStartingSizeExpectationKeepsEveryAmount(t *testing.T) {
	starting := Requirement{Cores: 1.5, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30}
	got := startingOf(starting, Expectation{Machine: fitBox})
	want := Expectation{
		PeakBytes: 3 << 30, CPUUsec: 1_500_000, WorkUsec: 1_000_000, Measured: true, Machine: fitBox,
		GPU: 1, VRAMBytes: 8 << 30,
	}
	if got != want {
		t.Fatalf("startingOf = %+v, want %+v", got, want)
	}
	if cores := got.Cores(); cores != 1.5 {
		t.Fatalf("Cores of the sized expectation = %v, want 1.5", cores)
	}
	measured := boxGate(8, 1<<30)
	if got := startingOf(starting, measured); got != measured {
		t.Fatalf("startingOf of a measured expectation = %+v, want it as measured, %+v", got, measured)
	}
}
