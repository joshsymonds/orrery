package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestBackgroundCommandUsesToolAction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		event   session.Event
		awaited bool
	}{
		{"command start", session.ToolCallStarted{ToolUseID: "exec", Name: "commandExecution", Action: session.ActionCommand}, true},
		{"command block", session.Block{Kind: session.BlockToolCall, ToolUseID: "exec", Name: "commandExecution", Action: session.ActionCommand}, true},
		{"MCP start", session.ToolCallStarted{ToolUseID: "exec", Name: "Bash", Action: session.ActionMCP}, false},
		{"MCP block", session.Block{Kind: session.BlockToolCall, ToolUseID: "exec", Name: "Bash", Action: session.ActionMCP}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			live := &liveSession{}
			live.noteTaskEvent(tc.event)
			live.noteTaskEvent(session.TaskStarted{ToolUseID: "exec", TaskType: "local_bash", TaskID: "task"})
			live.noteTaskEvent(
				session.BackgroundTasks{Tasks: []session.BackgroundTask{{TaskID: "task", TaskType: "local_bash"}}},
			)
			if live.awaited != tc.awaited {
				t.Fatalf("awaited = %v, want %v", live.awaited, tc.awaited)
			}
		})
	}
}

func TestDirectorLongCallNativeCommandOnReplay(t *testing.T) {
	t.Parallel()
	start := turnEpoch()
	rig := newBlockingRig(t, store.TurnBlocking{Calls: []store.TurnCall{{ToolUseID: "exec", At: start}}})
	sess, _ := newCallLongSession(t, "long-command", false)
	rig.clock.advance(time.Minute)
	opened := callStart("exec", "commandExecution")
	block := callInput("exec", opened.Name, `{"command":"make check"}`)
	opened.Action, block.Action = session.ActionCommand, session.ActionCommand
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "working"}, []session.Line{
		{Events: []session.Event{opened, block}},
	})
	rig.clock.advance(watchToolStuck - time.Minute)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig, store.EngineCallLong{
		ID: sess.live.id, ToolUseID: "exec", Tool: opened.Name, Label: "make check", Start: start,
	})
	rig.feed(t, sess, callResult("exec"), turnDone())
	settled(t, rig, sess.live.id)
	requireLongest(t, rig.onlyTurnEnd(t), store.BlockingCall{
		ToolUseID: "exec", Tool: opened.Name, Label: "make check", Start: start,
		Seconds: int64(watchToolStuck / time.Second), End: watchToolSucceeded,
	})
}
