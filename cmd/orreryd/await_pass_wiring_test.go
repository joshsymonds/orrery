package main

import (
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestAwaitPassWiringReadsOncePerSignal checks that a wait reads its condition once at its start and once per signal,
// and that it returns at the first wake after the condition holds. The condition holds only after the third signal. The
// test sends each signal once the read before it has landed, so each read sees the signals sent so far.
func TestAwaitPassWiringReadsOncePerSignal(t *testing.T) {
	const signals = 3
	wake := make(chan struct{}, 1)
	guard, stop := waittest.Guard(t)
	defer stop()
	var sent atomic.Int64
	reads := make(chan int64, signals+1)
	holds := func() bool {
		seen := sent.Load()
		reads <- seen
		return seen >= signals
	}
	returned := make(chan bool, 1)
	go func() { returned <- awaitSignal(wake, guard, holds) }()

	read := func(what string) int64 {
		t.Helper()
		select {
		case got := <-reads:
			return got
		case <-guard:
			t.Fatalf("%s never came: the guard fired first", what)
			return 0
		}
	}
	if got := read("the read at the start"); got != 0 {
		t.Fatalf("the read at the start saw %d signals, want 0", got)
	}
	for n := int64(1); n <= signals; n++ {
		sent.Store(n)
		select {
		case wake <- struct{}{}:
		case <-guard:
			t.Fatalf("signal %d was never taken: the guard fired first", n)
		}
		if got := read("the read after a signal"); got != n {
			t.Fatalf("the read after signal %d saw %d signals, want %d", n, got, n)
		}
	}

	select {
	case ok := <-returned:
		if !ok {
			t.Fatal("the wait ended at its guard, want it to end once the condition held")
		}
	case <-guard:
		t.Fatal("the wait did not end once the condition held")
	}
	select {
	case got := <-reads:
		t.Errorf("the wait read its condition again after it held, and saw %d signals", got)
	default:
	}
}

// TestAwaitPassWiringFailsAtGuardWithEpicState checks that a wait whose signal never comes fails when its guard fires,
// and that its failure names what it waited on and each epic's state. The guard is closed before the wait starts, and
// the wait's signal never comes.
func TestAwaitPassWiringFailsAtGuardWithEpicState(t *testing.T) {
	rig := startPassRig(t)
	silent := make(chan struct{})
	guard := make(chan time.Time)
	close(guard)
	if awaitSignal(silent, guard, func() bool { return false }) {
		t.Fatal("the wait held with no signal, want it to end at its guard")
	}

	const what = "the test's own signal"
	msg := rig.waitFailure(t, what)
	if !strings.Contains(msg, what) {
		t.Errorf("the failure %q does not name what the wait waited on, %q", msg, what)
	}
	for _, id := range slices.Concat(rig.controllers, slices.Collect(maps.Values(rig.remotes))) {
		if !strings.Contains(msg, id+" phase=") {
			t.Errorf("the failure %q does not name the state of epic %s", msg, id)
		}
	}
}
