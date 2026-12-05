package enginehost

import (
	"errors"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestFollowedHolderExitedOnItsOwnRecordsItsExit proves that a session on a remote host whose child ends on its own while no
// controller is attached is drained by the next controller as a spool's drain settles it: its row reads failed with the child's
// reason, not done, and its holder directory is cleared.
func TestFollowedHolderExitedOnItsOwnRecordsItsExit(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)

	first.Close()
	requireProcessRunning(t, pid)
	// The child is killed while no controller attaches to it, so its holder writes an exit record that says it ended on its own.
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	holderPath := holderDir(t, rig.fleet.StateDirs["b"], id)
	drained := "the killed session drained: its row failed, not live, and its holder directory gone"
	waitUntil(t, engineOf(second), drained, func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		if err != nil || row.State != "failed" || slices.Contains(second.Live(), id) {
			return false
		}
		_, statErr := os.Lstat(holderPath)
		return errors.Is(statErr, os.ErrNotExist)
	})
	history := historyOf(t, rig.path, id)
	if history.State != "failed" || !strings.HasPrefix(history.Reason, "signal: killed") {
		t.Fatalf("state after the drain = %q reason %q, want failed with a reason prefixed signal: killed",
			history.State, history.Reason)
	}
	if len(history.Unfinished) != 0 {
		t.Fatalf("session %s keeps %d unfinished text rows after the drain, want none", id, len(history.Unfinished))
	}
}
