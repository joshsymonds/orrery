package enginehost

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// goneTrailing is the length of the line claude writes after a turn's result, a command_lifecycle of the turn's command,
// which the row's consumed offset covers and its replay-from, set at the result line's end, does not.
const goneTrailing = 201

// followsOf returns how many follow Works the controller has queued for session id on b, settled or not.
func followsOf(t *testing.T, rig reattachRig, id string) int {
	t.Helper()
	n := 0
	for _, item := range rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_FOLLOW) {
		work := &fleetv1.Work{}
		if err := proto.Unmarshal(item.Work, work); err != nil {
			t.Fatalf("decode follow item %d: %v", item.ID, err)
		}
		if work.GetFollow().GetSession() == id {
			n++
		}
	}
	return n
}

// startGone starts a session on b with prompt, waits until ready reports its row as the test needs it, closes the controller,
// which leaves the holder running, and then stops and clears the holder on b, as a holder lost while no controller ran. It
// returns the session's id and its row as the controller left it.
func startGone(
	t *testing.T,
	rig reattachRig,
	prompt string,
	ready func(store.EngineRow) bool,
) (string, store.EngineRow) {
	t.Helper()
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: prompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitUntil(t, engineOf(first), "the session's row as the test needs it", func() bool {
		row, readErr := rig.s.EngineSession(t.Context(), id)
		return readErr == nil && ready(row)
	})
	pid := fakePID(t, dir)
	first.Close()
	holders := rig.fleet.Holders["b"]
	if err = holders.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	requireGone(t, pid)
	if err = holders.Clear(t.Context(), id); err != nil {
		t.Fatalf("Clear of the session on b: %v", err)
	}
	requireDirGone(t, holderDir(t, rig.fleet.StateDirs["b"], id))
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	return id, row
}

// TestGoneIdleHolderUntracksQuietly restarts the controller over a session that was done, idle between turns, when its holder
// went missing on b. The session lost nothing: its holder held an idle claude, which the next Say resumes. So the restart keeps
// its row done with its reason, tells the owner nothing and untracks the row, and the restart after it queues no follow of it.
// The row's consumed offset may stand at its replay-from, or past it by the line claude writes after a turn's result; the
// latter's replay ends early on the gone holder's settled follow, whose word the adoption reads (see replayErr).
func TestGoneIdleHolderUntracksQuietly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		trailing int64
	}{
		{name: "consumed at replay-from", trailing: 0},
		{name: "consumed past replay-from", trailing: goneTrailing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newReattachRig(t)
			id, row := startGone(t, rig, nodePrompt, func(row store.EngineRow) bool { return row.State == "done" })
			if tc.trailing > 0 {
				if err := rig.writer.Commit(t.Context(), id,
					store.EngineConsumed{ID: id, Consumed: row.Consumed + tc.trailing}); err != nil {
					t.Fatalf("store the trailing line's consumed offset: %v", err)
				}
			}

			sink := &fakeSink{}
			second := rig.managerNotifying(t, sink)
			if err := second.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile of the new controller: %v", err)
			}
			waittest.Until(t, nil, "the session's row untracked", func() bool {
				after, err := rig.s.EngineSession(t.Context(), id)
				return err == nil && !after.Tracked
			})
			after, err := rig.s.EngineSession(t.Context(), id)
			if err != nil {
				t.Fatalf("read session %s: %v", id, err)
			}
			if after.State != "done" || after.Reason != row.Reason {
				t.Fatalf(
					"session %s is %q with reason %q, want it kept done with reason %q",
					id,
					after.State,
					after.Reason,
					row.Reason,
				)
			}
			if slices.Contains(second.Live(), id) {
				t.Fatalf("session %s is live with its holder gone: live %v", id, second.Live())
			}
			if got := sink.got(); len(got) != 0 {
				t.Fatalf("notices of an idle session whose holder is gone = %+v, want none", got)
			}
			second.Close()

			followed := followsOf(t, rig, id)
			third := rig.manager(t)
			if err = third.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile of the third controller: %v", err)
			}
			if n := followsOf(t, rig, id) - followed; n != 0 {
				t.Fatalf("the restart after the untrack queued %d follows of session %s, want none", n, id)
			}
		})
	}
}

// TestGoneBusyHolderLostAndResumed restarts the controller over a session whose turn was running when its holder went missing
// on b. Its replay ends on the gone holder's settled follow, as a running turn's consumed offset stands past its replay-from.
// The session is recorded lost, with a reason that says its host reported no holder, and it is resumed at once, as a pump's loss
// is (see resumeLost): the owner is told it was resumed, and the resume prompt is sent to a new holder.
func TestGoneBusyHolderLostAndResumed(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	id, _ := startGone(t, rig, "HANG", func(row store.EngineRow) bool {
		return row.State == "working" && row.ClaudeSession != "" && row.Consumed > row.ReplayFrom
	})

	sink := &fakeSink{}
	second := rig.managerNotifying(t, sink)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	waittest.Until(t, nil, "the resume prompt sent to session "+id, func() bool {
		prompts, err := rig.s.HolderPrompts(t.Context(), id)
		return err == nil &&
			slices.ContainsFunc(prompts, func(p store.HolderPrompt) bool { return p.Text == resumePrompt })
	})
	waittest.Until(t, nil, "the owner told the loss was resumed", func() bool {
		return slices.ContainsFunc(sink.got(), func(n Notice) bool {
			return n.Session == id && n.State == stateLost && strings.Contains(n.Body, "reported no holder") &&
				strings.HasSuffix(n.Body, "; resumed it")
		})
	})
}
