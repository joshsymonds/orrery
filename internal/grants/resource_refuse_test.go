package grants

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// refuseState is a host read with cpus CPUs and 64 GiB of memory, all of it free, and no GPU.
func refuseState(cpus int) HostState {
	state := admitState(64*gib, 0)
	state.MemTotal = 64 * gib
	state.CPUs = cpus
	return state
}

// refuseSetup returns a broker on which the requesting host testHost and the fixed host placeFixed are heard with box and
// fixed as their states, and the fixed class of placeFixed is one of the request's routes. The request asks for expected
// of the command "refuse", from testHost, and it may run on testHost or placeFixed. The returned channel ends each sample.
func refuseSetup(t *testing.T, box, fixed HostState, expected Expectation) (*Broker, <-chan struct{}, Request) {
	t.Helper()
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, box)
	states.set(placeFixed, fixed)
	sizes := newFitSizes()
	sizes.set("refuse", expected)
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{placeFixed: nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(placeFixed)}, "")
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}
	return b, ends, placeRun(awakePool(t, "fleet", 4, "m1", "m2", "m3"), testHost, "a", "refuse", route)
}

// refuseExpectation is a measured expectation of one core and peak bytes of memory, which keeps gpu GPUs busy and holds
// vram bytes of video memory.
func refuseExpectation(peak int64, gpu float64, vram int64) Expectation {
	return Expectation{
		PeakBytes: peak, CPUUsec: 1_000_000, WorkUsec: 1_000_000, Measured: true, GPU: gpu, VRAMBytes: vram,
	}
}

// TestResourceRefusedGPURequestWithNoGPUAnywhere checks that a request for a GPU is refused when no machine it may run on
// has one, and that the refusal names the GPU the request requires and what each of the two machines provides, zero.
func TestResourceRefusedGPURequestWithNoGPUAnywhere(t *testing.T) {
	b, _, req := refuseSetup(t, refuseState(8), refuseState(16), refuseExpectation(admitPeak, 1, 0))
	c := start(t.Context(), b, req)
	c.next(t)
	want := "request refused: no machine fits the request: it requires cores 1, memory 300 bytes, GPUs 1 and VRAM 0 " +
		"bytes, and no machine it may run on provides that in total: box provides cores 8, memory 64 GiB, GPUs 0 and " +
		"VRAM 0 bytes; vermissian provides cores 16, memory 64 GiB, GPUs 0 and VRAM 0 bytes"
	if err := c.finish(t); err == nil || err.Error() != want {
		t.Fatalf("Acquire = %v, want the refusal %q", err, want)
	}
}

// TestResourceRefusedRequestLargerThanEveryMachinesMemory checks that a request for more memory than every machine it may
// run on has in total is refused, naming the memory it requires and the memory each machine provides.
func TestResourceRefusedRequestLargerThanEveryMachinesMemory(t *testing.T) {
	b, _, req := refuseSetup(t, refuseState(8), refuseState(16), refuseExpectation(200*gib, 0, 0))
	c := start(t.Context(), b, req)
	c.next(t)
	want := "request refused: no machine fits the request: it requires cores 1, memory 200 GiB, GPUs 0 and VRAM 0 " +
		"bytes, and no machine it may run on provides that in total: box provides cores 8, memory 64 GiB, GPUs 0 and " +
		"VRAM 0 bytes; vermissian provides cores 16, memory 64 GiB, GPUs 0 and VRAM 0 bytes"
	if err := c.finish(t); err == nil || err.Error() != want {
		t.Fatalf("Acquire = %v, want the refusal %q", err, want)
	}
}

// TestResourceRefusedRequestThatFitsAnIdleMachineWaits checks that a request which an idle machine could hold is not
// refused while the machines it may run on are busy: it waits for memory, with its call still queued.
func TestResourceRefusedRequestThatFitsAnIdleMachineWaits(t *testing.T) {
	busy := refuseState(8)
	busy.MemAvailable = 8 * gib
	fixed := refuseState(16)
	fixed.MemAvailable = 8 * gib
	b, ends, req := refuseSetup(t, busy, fixed, refuseExpectation(32*gib, 0, 0))
	c := start(t.Context(), b, req)
	c.next(t)
	awaitQuiet(b, ends)
	select {
	case err := <-c.result:
		t.Fatalf("Acquire returned %v, want the request queued: each machine holds it once idle", err)
	default:
	}
	if waiter := soleWaiter(t, b); waiter.Reason != WaitMemory {
		t.Fatalf("waiter = %+v, want it waiting for memory", waiter)
	}
}

// TestResourceRefusedHeldWhileAHostIsUnsampled checks that a request no known machine holds is refused only once every
// host it is read on has been sampled: while one is unsampled, a machine not yet heard may hold it, so it waits.
func TestResourceRefusedHeldWhileAHostIsUnsampled(t *testing.T) {
	hosts := []HostView{placeHosts(8, 32, 0)[0]}
	candidates := []Candidate{requestingCandidate()}
	unsampled := placeRequest("r1", gateRun("", 1*gib, 16), candidates...)
	unsampled.Unsampled = []string{"vermissian"}
	runAdmitCases(t, []admitCase{
		{
			name:    "a request that the one known machine cannot hold waits while another host it is read on is unsampled",
			pools:   placePool(),
			hosts:   hosts,
			waiting: []Waiting{unsampled},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitCores, Machine: "a"}}},
		},
		{
			name:    "the same request is refused once every host it is read on is sampled",
			pools:   placePool(),
			hosts:   hosts,
			waiting: []Waiting{placeRequest("r1", gateRun("", 1*gib, 16), candidates...)},
			want: Decision{Refused: []Refusal{{
				Request: "r1",
				Reason: "it requires cores 16, memory 1 GiB, GPUs 0 and VRAM 0 bytes, and no machine it may run on " +
					"provides that in total: a provides cores 8, memory 64 GiB, GPUs 0 and VRAM 0 bytes",
			}}},
		},
	})
}
