package interpret

import (
	"context"
	"slices"
	"sync"
	"testing"
)

// epicsTold is a store listener a wake test adds beside the runner's Wake. It records each call, and signals the test
// once per call. The signal never blocks the write that made the call: the calls it records are what the test checks.
type epicsTold struct {
	mu     sync.Mutex
	calls  [][]string
	signal chan struct{}
}

// record logs a call of the listener with epics, then signals.
func (t *epicsTold) record(epics []string) {
	t.mu.Lock()
	t.calls = append(t.calls, slices.Clone(epics))
	t.mu.Unlock()
	select {
	case t.signal <- struct{}{}:
	default:
	}
}

// take returns the calls recorded since the last take.
func (t *epicsTold) take() [][]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	calls := t.calls
	t.calls = nil
	return calls
}

// TestEpicsChangedListenersWakeTheFlowBesideAnother: the runner's Wake and a second listener are both subscribed. A
// store write that moves epic A is told to the second listener, and it wakes the runner's pass for A alone, which
// reads A's flow and not B's.
func TestEpicsChangedListenersWakeTheFlowBesideAnother(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	flowWakeCreate(t, s, flowWakeA)
	flowWakeCreate(t, s, flowWakeB)
	rig := newFlowWakeRig(t, s)
	rig.runner.passSettled(ctx)
	rig.start()
	rig.awaitPass()
	told := &epicsTold{signal: make(chan struct{}, 1)}
	s.ListenEpicsChanged(told.record)
	readsA, readsB := rig.reads.flowWakeReads(flowWakeA), rig.reads.flowWakeReads(flowWakeB)

	if err := s.SetEpicBranch(ctx, flowWakeA, "created"); err != nil {
		t.Fatalf("SetEpicBranch: %v", err)
	}
	<-told.signal
	rig.awaitPass()
	rig.stop()
	if got, want := told.take(), [][]string{{flowWakeA}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("second listener calls = %q, want %q", got, want)
	}
	if got := rig.reads.flowWakeReads(flowWakeA) - readsA; got != 1 {
		t.Errorf("reads of A's flow = %d, want 1", got)
	}
	if got := rig.reads.flowWakeReads(flowWakeB) - readsB; got != 0 {
		t.Errorf("reads of B's flow = %d, want none", got)
	}
	if got := rig.passCount.Load(); got != 2 {
		t.Errorf("passes = %d, want the start pass and one pass", got)
	}
}
