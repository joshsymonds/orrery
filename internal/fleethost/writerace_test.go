package fleethost_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
)

// awaitRecordsRemoved waits until the agent of host has removed the started and done files of the Work id, which it does once the
// controller has stored the Work's Result. The agent removes them after the Report of the Result returns, which the test cannot see,
// so the test looks at the files until they are gone, and yields between looks.
func awaitRecordsRemoved(t *testing.T, fleet *fleettest.Fleet, host, id string) {
	t.Helper()
	for _, dir := range []string{"started", "done"} {
		path := filepath.Join(fleet.StateDirs[host], "fleet", dir, id)
		for {
			_, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				t.Fatalf("stat the record %s: %v", path, err)
			}
			runtime.Gosched()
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
