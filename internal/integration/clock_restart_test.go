package integration_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// clearDeadlineLog is the text a clear of a holder carries when it ends on its bound, clearTimeout.
const clearDeadlineLog = "context deadline exceeded"

// TestClockOrrerydRestart proves that orreryd stops and restarts as the kill tests stop and restart it without waiting
// out a wait on the real clock. The first half runs on the wall clock, as the kill tests' first orreryd does: it runs a
// step to done and stops with exit 0. Origin retires a done step's session before the stop, so the stop clears no
// holder for that step and logs no `clear holder` line for it; no such line may carry clearTimeout's text, so the stop
// waited out no clearTimeout. The restart runs on the test's driven clock and keeps a grant of the controller's own
// host, whose watch of its holder waits remotePoll on that clock before it asks the host. Its sockets come up while the
// test holds the clock still, and the host is asked only once the test advances the clock by that wait.
func TestClockOrrerydRestart(t *testing.T) {
	t.Parallel()
	r := newStepReadoptRig(t)
	// The turn returns at once and the gate is the next thing the step runs, as in the gate test.
	stepReadoptTouch(t, r.turnRelease)
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	id := r.startStep(t)
	t.Cleanup(func() { clearHolder(t, filepath.Join(r.stateDir, "holders", id)) })
	t.Cleanup(func() { clearHolder(t, r.gateHolder(t, id)) })
	waitUntil(t, func() bool { return gateRunCount(t, r.gateRuns) > 0 })
	stepReadoptTouch(t, r.gateRelease)
	r.requireDone(t, r.awaitEnd(t, daemon, id))
	// Step end precedes session stop. Keep the node serving while the manager clears the holder.
	r.f.waitForHistory(t, id, func(h store.EngineHistory) bool { return h.State == "stopped" })
	t.Logf("step session stopped before first shutdown: %s", id)

	wantExit(t, daemon.stop(t), 0)
	for line := range strings.Lines(daemon.stderr.String()) {
		if strings.Contains(line, `msg="clear holder"`) && strings.Contains(line, clearDeadlineLog) {
			t.Fatalf("orreryd's stop waited out clearTimeout on a holder: %s", strings.TrimSpace(line))
		}
	}
	t.Logf("orreryd stopped with no clear of a holder ending on clearTimeout")

	// The restart keeps a grant of the controller's own host, and the watch of that grant's holder asks the host.
	seedControllerGrant(t, r.f)
	driver := newClockDriver(t)
	args := []string{
		"-L",
		r.f.server,
		"--socket",
		r.f.socket,
		"--claude",
		r.f.fakeClaude,
		"--sessions",
		"--session-shell",
		r.f.shell,
		"--holder-scope",
		r.scope,
	}
	restarted := startBinary(t, "orreryd", clockEnv(r.f.env, driver), args...)
	restarted.waitForListener(t, r.f.socket)
	restarted.waitForStoreOpen(t)
	restarted.waitForListener(t, r.f.sessions)

	// The wait ends at once when orreryd exits, so a restart that fails does not leave the test waiting on the clock.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-restarted.done
		cancel()
	}()
	if err := driver.AwaitWaitOf(ctx, remotePoll); err != nil {
		t.Fatalf("restarted orreryd armed no wait of %v on the test clock: %v; stderr %q",
			remotePoll, err, restarted.stderr.String())
	}
	held := driver.Now()
	st, err := store.Open(t.Context(), r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close store: %v", closeErr)
		}
	})
	if asks := holderAsks(t, st); asks != 0 {
		t.Fatalf("restarted orreryd asked its host %d times while the test held its clock at %v, want none", asks, held)
	}
	t.Logf("restarted orreryd's watch of the grant armed a wait of %v, and its host is asked nothing while the test "+
		"holds its clock at %v", remotePoll, held)
	if err = driver.Advance(remotePoll); err != nil {
		t.Fatalf("advance the test clock past the wait: %v", err)
	}
	waitUntil(t, func() bool { return holderAsks(t, st) > 0 })
	t.Logf("restarted orreryd asked its host once the test advanced its clock to %v", driver.Now())
	// The first daemon may have stopped before delivering the step end.
	// Let the restart finish that delivery while the node can still answer
	// the caller's launch, before shutdown closes the session socket.
	waitUntil(t, func() bool {
		marked, readErr := st.CallerEventMarked(t.Context(), "step:"+id, r.caller)
		if readErr != nil {
			t.Fatalf("read step end delivery: %v", readErr)
		}
		return marked
	})
	wantExit(t, restarted.stop(t), 0)
}

// holderAsks returns how many HolderAlive items the controller's host holds in st: the record each ask of a holder that
// orreryd's keeper makes of that host leaves in the host's inbox.
func holderAsks(t *testing.T, st *store.Store) int {
	t.Helper()
	items, err := st.InboxItemsOfKind(t.Context(), testHost, fleetv1.WorkKind_WORK_KIND_HOLDER_ALIVE)
	if err != nil {
		t.Fatalf("list HolderAlive items of %s: %v", testHost, err)
	}
	return len(items)
}
