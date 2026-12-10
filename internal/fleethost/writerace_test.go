package fleethost_test

import (
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// removal is a (host, id) pair: the agent of host has removed the records of the Work id.
type removal struct {
	host, id string
}

// removalRecorder keeps each removal that its fleet's agents tell it, and wakes a waiter whenever one is told.
type removalRecorder struct {
	mu   sync.Mutex
	told []removal
	// wake holds one token from a tell until a waiter takes it, so a waiter that checks the recorder and then waits never misses a
	// removal told in between.
	wake chan struct{}
}

// tell keeps the removal of the Work id on host, and wakes a waiter without blocking.
func (r *removalRecorder) tell(host, id string) {
	r.mu.Lock()
	r.told = append(r.told, removal{host: host, id: id})
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// has reports whether the recorder has been told of want.
func (r *removalRecorder) has(want removal) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.told, want)
}

// snapshot returns the removals the recorder has been told of, in the order it was told them.
func (r *removalRecorder) snapshot() []removal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.told)
}

// recorders holds the removalRecorder of each fleet that startRecorded starts, by the fleet.
var recorders sync.Map

// startRecorded starts the fleet that opts configures, as fleettest.StartWith does, with opts.RecordsRemoved set to a recorder
// that awaitRecordsRemoved reads. The recorder is forgotten when tb ends.
func startRecorded(tb testing.TB, opts fleettest.Options, agents ...string) *fleettest.Fleet {
	tb.Helper()
	rec := &removalRecorder{wake: make(chan struct{}, 1)}
	opts.RecordsRemoved = rec.tell
	fleet := fleettest.StartWith(tb, opts, agents...)
	recorders.Store(fleet, rec)
	tb.Cleanup(func() { recorders.Delete(fleet) })
	return fleet
}

// awaitRecordsRemoved waits until the agent of host has removed the records of the Work id, which it does once the controller has
// stored the Work's Result: the agent tells the fleet's recorder so once the Report of the Result returns. It fails t at the guard,
// naming the host, the id and the removals told so far.
func awaitRecordsRemoved(t *testing.T, fleet *fleettest.Fleet, host, id string) {
	t.Helper()
	recorded, ok := recorders.Load(fleet)
	if !ok {
		t.Fatal("the fleet was not started by startRecorded, so no recorder is told of its removals")
	}
	rec := recorded.(*removalRecorder)
	want := removal{host: host, id: id}
	guard, stop := waittest.Guard(t)
	defer stop()
	for !rec.has(want) {
		select {
		case <-rec.wake:
		case <-guard:
			t.Fatalf("the agent of host %s never removed the records of work %s; the removals told so far: %+v",
				host, id, rec.snapshot())
		}
	}
}

// TestStdinWriteOnceControllerRestartRace checks that a write the controller hands to the agent again, after the agent has carried it
// out, settled it and removed its records, is not applied to the child a second time. Such a delivery is what a Take that listed the
// write before its Result was stored makes. The test settles prompt 1, waits for the agent to remove the write's records, hands the
// write to the agent again, and checks that the agent carries it out no more and that the child reads each write once, in order.
// The child's stdout comes once for each line it reads, so after prompt 2 the test reads the stdout line of prompt 2, which comes
// after any line that was read twice.
func TestStdinWriteOnceControllerRestartRace(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "controller-restart-race"
	sess := launchFollowed(t, fleet, id)
	prompt(t, sess, 1)
	readLines(t, sess, 2)

	settled := fleet.LastDelivered(t, "b", "write")
	if settled == nil {
		t.Fatal("the controller handed no write to the agent")
	}
	awaitRecordsRemoved(t, fleet, "b", settled.GetId())
	carried := fleet.CarryOuts(t, "b", "write")

	fleet.Redeliver(t, "b", settled)
	fleet.AwaitResults(t, "b", settled.GetId(), 2)
	if got := fleet.CarryOuts(t, "b", "write"); got != carried {
		t.Fatalf("the agent carried out the settled write %s again: %d write carry-outs, want %d",
			settled.GetId(), got, carried)
	}

	prompt(t, sess, 2)
	readLines(t, sess, 1)
	requireStdin(t, stdin, writeIDs(2)...)
}

// TestStdinWriteOnceControllerRestartRaceResent checks the same as TestStdinWriteOnceControllerRestartRace for a write whose Result
// the controller refused on its first Report. The agent carries the write out and holds its Result; the Result is settled later, when
// the agent sends it again before its next Take stream opens. The test lets prompt 1 settle, refuses the first Report of prompt 2,
// releases the Results, and drops the Take, so the agent settles prompt 2 before the stream opens again. It then hands the settled
// write to the agent again, and checks that the agent carries it out no more and that the child reads each write once, in order.
func TestStdinWriteOnceControllerRestartRaceResent(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "controller-restart-race-resent"
	sess := launchFollowed(t, fleet, id)
	prompt(t, sess, 1)
	readLines(t, sess, 2)

	fleet.HoldResults(t, "b")
	sent := make(chan error, 1)
	go sendPrompts(t, fleet, sess, 2, 2, sent)
	fleet.AwaitRefusedKind(t, "b", "write", 1)
	settled := fleet.LastDelivered(t, "b", "write")
	if settled == nil {
		t.Fatal("the controller handed no write to the agent")
	}
	fleet.ReleaseResults(t, "b")
	fleet.DropTake(t, "b")
	awaitPrompts(t, sent)
	awaitRecordsRemoved(t, fleet, "b", settled.GetId())
	carried := fleet.CarryOuts(t, "b", "write")
	readLines(t, sess, 1)

	fleet.Redeliver(t, "b", settled)
	fleet.AwaitResults(t, "b", settled.GetId(), 2)
	if got := fleet.CarryOuts(t, "b", "write"); got != carried {
		t.Fatalf("the agent carried out the settled write %s again: %d write carry-outs, want %d",
			settled.GetId(), got, carried)
	}

	prompt(t, sess, 3)
	readLines(t, sess, 1)
	requireStdin(t, stdin, writeIDs(3)...)
}
