package fleethost_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleettest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestSessionOutputPushedUnderLoad checks that the agent of a host never carries out again a host-work Work it has answered, when the
// controller hands the Work over once more. A controller hands a Work over again when a Take claimed it before its Result was stored,
// and the agent then holds no record of it. Carrying out a follow again starts a second tender on its holder, which cuts the tender
// that runs, and carrying out a write again applies it a second time.
func TestSessionOutputPushedUnderLoad(t *testing.T) {
	t.Parallel()
	t.Run("StaleFollow", func(t *testing.T) {
		t.Parallel()
		// A settled follow is answered, and not carried out again, when it is handed over once more. The follow of the session is
		// settled by a second attach to its holder, which cuts the tender the agent runs for it, so the follow fails and the controller
		// queues the follow again. Once the new follow runs, the settled one is handed over, and the test checks that the agent answers
		// it and carries out no follow, and that the child's output reaches the session once, in order.
		rec := newRemovalRecorder()
		fleet := followFleetRecorded(t, rec)
		const id = "stale-follow"
		sess := launchFollowed(t, fleet, id)
		settled := fleet.LastDelivered(t, "b", "follow")
		if settled == nil || settled.GetFollow().GetSession() != id {
			t.Fatalf("the launch handed no follow of %s to the agent: %v", id, settled)
		}
		prompt(t, sess, 1)
		before := readLines(t, sess, 2)

		dir := filepath.Join(fleet.StateDirs["b"], "holders", id)
		conn, _, err := holder.AttachLive(t.Context(), dir, 0)
		if err != nil {
			t.Fatalf("attach the holder: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		fleet.AwaitResults(t, "b", settled.GetId(), 1)
		awaitRecordsRemoved(t, rec, "b", settled.GetId())
		fleet.AwaitFollowDeliveries(t, "b", id, 2)

		// The write of prompt 2 waits for a tender of the session, so it is answered once the new follow runs. The follows carried out
		// are counted after that, so each of them is counted before the settled one is handed over.
		prompt(t, sess, 2)
		middle := readLines(t, sess, 1)
		carried := fleet.CarryOuts(t, "b", "follow")

		fleet.Redeliver(t, "b", settled)
		fleet.AwaitHandledAgain(t, "b", settled.GetId(), "follow", 1, carried)
		if got := fleet.CarryOuts(t, "b", "follow"); got != carried {
			t.Fatalf("the agent carried out the settled follow %s again: %d follow carry-outs, want %d",
				settled.GetId(), got, carried)
		}

		prompt(t, sess, 3)
		after := readLines(t, sess, 1)
		if before[0].Start != 0 {
			t.Fatalf("the session's first line starts at %d, want 0", before[0].Start)
		}
		lines := append(append(before, middle...), after...)
		requireOnce(t, lines, before[0].Start, int64(len(followStdout(4))))
	})

	t.Run("WriteInWindow", func(t *testing.T) {
		t.Parallel()
		// A write whose Result the agent has sent is answered, and not applied, when the controller hands it over again in the window in
		// which the agent still holds its run: after the Result is sent and the write's records are removed, and before the run ends. The
		// test holds the agent in that window through AfterSettle, hands the settled write over there, and then sends a write of its own.
		// The agent handles the Works of a Take in order, so the copy is answered before the second write is, and the test checks that the
		// copy was answered and that the child reads each write once, in order.
		windowed := make(chan *fleetv1.Work, 1)
		release := make(chan struct{})
		var once, releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
		fleet, stdin := windowFleet(t, func(work *fleetv1.Work) {
			if work.GetWrite().GetWriteId() != promptID(1) {
				return
			}
			once.Do(func() {
				windowed <- work
				<-release
			})
		})
		// The window is released when the test ends, so a failing test does not leave the agent's run waiting when the fleet stops.
		t.Cleanup(closeRelease)
		const id = "write-in-window"
		sess := launchFollowed(t, fleet, id)
		prompt(t, sess, 1)
		readLines(t, sess, 2)

		settled := <-windowed
		carried := fleet.CarryOuts(t, "b", "write")
		fleet.Redeliver(t, "b", settled)
		prompt(t, sess, 2)
		answered := fleet.ResultsOf(t, "b", settled.GetId())
		closeRelease()
		if answered != 2 {
			t.Fatalf("the settled write %s has %d Results stored, want 2: "+
				"the copy handed over in the window was not answered", settled.GetId(), answered)
		}
		if got := fleet.CarryOuts(t, "b", "write"); got != carried+1 {
			t.Fatalf("the agent carried out %d writes since the copy was handed over, want 1: "+
				"the settled write was carried out again", got-carried)
		}
		readLines(t, sess, 1)
		requireStdin(t, stdin, writeIDs(2)...)
	})
}

// windowFleet starts a fleet of the one agent b, whose sessions run the child of writeChildScript, with afterSettle as the agent's
// AfterSettle. It returns the fleet with the file the child appends its stdin to.
func windowFleet(t *testing.T, afterSettle func(*fleetv1.Work)) (*fleettest.Fleet, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(writeChildScript), 0o700)
	stdin := filepath.Join(t.TempDir(), "stdin")
	fleet := startRecorded(t, newRemovalRecorder(), fleettest.Options{
		Shell:       sh,
		Claude:      claude,
		Environ:     []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), stdinEnv + "=" + stdin},
		AfterSettle: afterSettle,
	}, "b")
	return fleet, stdin
}
