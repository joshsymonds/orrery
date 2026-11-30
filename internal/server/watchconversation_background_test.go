package server_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// paneBgAt returns the time of second s on 2026-11-09 at 10:00 UTC, which the transcripts of these tests stamp their
// lines with.
func paneBgAt(s int) time.Time {
	return time.Date(2026, time.November, 9, 10, 0, s, 0, time.UTC)
}

// paneBgStart returns a transcript line at second s, in which the assistant calls the tool name with the call id and
// input, with its newline.
func paneBgStart(s int, id, name, input string) string {
	return `{"type":"assistant","timestamp":"` + paneBgAt(s).Format(time.RFC3339) +
		`","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input +
		`}]}}` + "\n"
}

// paneBgResult returns a transcript line at second s, in which the call id returns with toolUseResult, with its
// newline.
func paneBgResult(s int, id, toolUseResult string) string {
	return `{"type":"user","timestamp":"` + paneBgAt(s).Format(time.RFC3339) + `","toolUseResult":` + toolUseResult +
		`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id +
		`","content":"synthetic result"}]}}` + "\n"
}

// paneBgNotify returns a task-notification line at second s, which ends the task id with status, with its newline.
func paneBgNotify(s int, id, status string) string {
	content := "<task-notification><task-id>" + id + "</task-id><status>" + status +
		"</status><summary>synthetic</summary></task-notification>"
	return `{"type":"user","timestamp":"` + paneBgAt(s).Format(time.RFC3339) + `","promptSource":"system",` +
		`"origin":{"kind":"task-notification"},"message":{"role":"user","content":"` + content + `"}}` + "\n"
}

// paneBgTranscript writes a transcript to a new file in t.TempDir and returns its path. Its first line is the synthetic
// opening prompt, and lines follow it.
func paneBgTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	text := `{"type":"user","message":{"role":"user","content":"` + synthOrigin + `"}}` + "\n" + strings.Join(lines, "")
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return path
}

// paneBgRow returns the background row of state for the task id, or nil when state carries none.
func paneBgRow(state *orreryv1.ConversationState, id string) *orreryv1.BackgroundTask {
	for _, row := range state.GetBackground() {
		if row.GetId() == id {
			return row
		}
	}
	return nil
}

// awaitPaneBgRow reads the stream until a state carries the task id with status, and returns its row. It has no
// deadline of its own.
func awaitPaneBgRow(t *testing.T, stream *convStream, id, status string) *orreryv1.BackgroundTask {
	t.Helper()
	for {
		row := paneBgRow(stream.next(t).GetState(), id)
		if row != nil && row.GetStatus() == status {
			return row
		}
	}
}

func TestPaneBackgroundServesRunningAndEnded(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := paneBgTranscript(t,
		paneBgStart(1, "toolu_running", "Agent",
			`{"description":"synthetic running agent","subagent_type":"synthetic-worker","run_in_background":true}`),
		paneBgResult(2, "toolu_running", `{"isAsync":true,"status":"async_launched","agentId":"synthetic-running"}`),
		paneBgStart(3, "toolu_ended", "Agent",
			`{"description":"synthetic ended agent","subagent_type":"synthetic-reviewer","run_in_background":true}`),
		paneBgResult(4, "toolu_ended", `{"isAsync":true,"status":"async_launched","agentId":"synthetic-ended"}`),
		paneBgNotify(5, "synthetic-ended", "completed"),
	)
	pane := conversationPane(t, tmux, liveOptions(path))
	client := panesClient(t, convHandler(t, tmux, nil))
	// Limit 2 keeps only the newest two items, so the running agent's start is not among them: its row comes from the
	// whole transcript.
	first := openConversation(t, client, &orreryv1.WatchConversationRequest{Pane: pane, Limit: 2}).next(t)

	want := []*orreryv1.BackgroundTask{
		{
			Id: "synthetic-running", ToolUseId: "toolu_running", Description: "synthetic running agent", Type: "agent",
			SubagentType: "synthetic-worker", Status: "running", Started: paneBgAt(1).Unix(),
		},
		{
			Id: "synthetic-ended", ToolUseId: "toolu_ended", Description: "synthetic ended agent", Type: "agent",
			SubagentType: "synthetic-reviewer", Status: "done", Started: paneBgAt(3).Unix(), Ended: paneBgAt(5).Unix(),
		},
	}
	got := first.GetState().GetBackground()
	if len(got) != len(want) {
		t.Fatalf("background has %d tasks, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("background[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestPaneBackgroundFollowsAppendedEnd(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := paneBgTranscript(t,
		paneBgStart(1, "toolu_agent", "Agent", `{"description":"synthetic agent","run_in_background":true}`),
		paneBgResult(2, "toolu_agent", `{"isAsync":true,"status":"async_launched","agentId":"synthetic-agent"}`),
	)
	pane := conversationPane(t, tmux, liveOptions(path))
	client := panesClient(t, convHandler(t, tmux, nil))
	stream := openConversation(t, client, &orreryv1.WatchConversationRequest{Pane: pane, Limit: 2})

	row := paneBgRow(stream.next(t).GetState(), "synthetic-agent")
	if row == nil || row.GetStatus() != "running" || row.GetEnded() != 0 {
		t.Fatalf("first background row = %v, want the agent running with no end", row)
	}

	appendTranscript(t, path, paneBgNotify(3, "synthetic-agent", "failed"))
	row = awaitPaneBgRow(t, stream, "synthetic-agent", "failed")
	if row.GetEnded() != paneBgAt(3).Unix() {
		t.Fatalf("ended row = %v, want an end at second 3", row)
	}
}

func TestPaneBackgroundResumeReadsFromStart(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := paneBgTranscript(t,
		paneBgStart(1, "toolu_shell", "Bash", `{"command":"synthetic watch","run_in_background":true}`),
		paneBgResult(2, "toolu_shell", `{"stdout":"","backgroundTaskId":"synthetic-shell"}`),
	)
	pane := conversationPane(t, tmux, liveOptions(path))
	client := panesClient(t, convHandler(t, tmux, nil))
	id := filepath.Base(path)
	held := openConversation(t, client, &orreryv1.WatchConversationRequest{Pane: pane, Limit: 2}).next(t).GetSeq()

	appendTranscript(t, path, paneBgNotify(3, "synthetic-shell", "completed"))
	resumed := openConversation(t, client, &orreryv1.WatchConversationRequest{
		Pane: pane, Limit: 2, Transcript: id, After: held,
	}).next(t)
	if resumed.GetReset_() {
		t.Fatal("resume reset the stream, want a plain delta")
	}
	row := paneBgRow(resumed.GetState(), "synthetic-shell")
	if row == nil || row.GetStatus() != "done" || row.GetStarted() != paneBgAt(1).Unix() ||
		row.GetEnded() != paneBgAt(3).Unix() {
		t.Fatalf("resumed row = %v, want the shell started at second 1 and done at second 3", row)
	}
}
