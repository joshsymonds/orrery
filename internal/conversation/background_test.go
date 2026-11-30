package conversation

import (
	"os"
	"reflect"
	"testing"
)

// bgUse returns an assistant line at second s, in which the call id of the tool name runs with input.
func bgUse(s int, id, name, input string) string {
	return `{"type":"assistant","timestamp":"` + stampAt(s) + `","message":{"content":[{"type":"tool_use",` +
		`"id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
}

// bgResult returns a user line at second s, in which the call id returns with toolUseResult.
func bgResult(s int, id, toolUseResult string) string {
	return `{"type":"user","timestamp":"` + stampAt(s) + `","toolUseResult":` + toolUseResult +
		`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id +
		`","content":"synthetic result"}]}}`
}

// bgNotify returns a task-notification line at second s, which reports the task id with status.
func bgNotify(s int, id, status string) string {
	content := "<task-notification><task-id>" + id + "</task-id><status>" + status +
		"</status><summary>synthetic</summary></task-notification>"
	return `{"type":"user","timestamp":"` + stampAt(s) + `","promptSource":"system",` +
		`"origin":{"kind":"task-notification"},"message":{"role":"user","content":"` + content + `"}}`
}

// bgFlagged returns line with the flag set to true, which is a field of a transcript line.
func bgFlagged(flag, line string) string {
	return `{"` + flag + `":true,` + line[1:]
}

// bgTasks feeds lines to a new tracker in order, and returns the tasks it has.
func bgTasks(lines ...string) []BackgroundTask {
	var tracker Background
	for _, line := range lines {
		tracker.Feed([]byte(line))
	}
	return tracker.Tasks()
}

// sizeOf returns the size of the file at path.
func sizeOf(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat transcript: %v", err)
	}
	return info.Size()
}

// bgAppend appends text to the file at path.
func bgAppend(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	if _, err := file.WriteString(text); err != nil {
		t.Fatalf("append transcript: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}
}

func TestPaneBackgroundStartsAndEnds(t *testing.T) {
	got := bgTasks(
		bgUse(1, "toolu_shell", "Bash", `{"command":"synthetic watch","run_in_background":true}`),
		bgResult(2, "toolu_shell", `{"stdout":"","backgroundTaskId":"synthetic_shell"}`),
		bgUse(3, "toolu_agent", "Agent",
			`{"description":"synthetic agent","subagent_type":"synthetic-type","run_in_background":true}`),
		bgResult(4, "toolu_agent", `{"isAsync":true,"status":"async_launched","agentId":"synthetic_agent"}`),
		bgUse(5, "toolu_task", "Task", `{"description":"synthetic task","run_in_background":true}`),
		bgResult(6, "toolu_task", `{"isAsync":true,"agentId":"synthetic_task"}`),
		bgNotify(7, "synthetic_agent", "completed"),
		bgNotify(8, "synthetic_shell", "killed"),
	)
	want := []BackgroundTask{
		{
			ID: "synthetic_shell", ToolUseID: "toolu_shell", Description: "synthetic watch", Type: "shell",
			Status: "stopped", Started: unixAt(1), Ended: unixAt(8),
		},
		{
			ID: "synthetic_agent", ToolUseID: "toolu_agent", Description: "synthetic agent", Type: "agent",
			SubagentType: "synthetic-type", Status: "done", Started: unixAt(3), Ended: unixAt(7),
		},
		{
			ID: "synthetic_task", ToolUseID: "toolu_task", Description: "synthetic task", Type: "agent",
			Status: "running", Started: unixAt(5),
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tasks() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestPaneBackgroundStatuses(t *testing.T) {
	cases := []struct {
		notified string
		status   string
		ended    int64
	}{
		{notified: "completed", status: "done", ended: unixAt(3)},
		{notified: "failed", status: "failed", ended: unixAt(3)},
		{notified: "killed", status: "stopped", ended: unixAt(3)},
		{notified: "stopped", status: "stopped", ended: unixAt(3)},
		{notified: "running", status: "running"},
		{notified: "synthetic-unknown", status: "running"},
	}
	for _, tc := range cases {
		t.Run(tc.notified, func(t *testing.T) {
			got := bgTasks(
				bgUse(1, "toolu_1", "Bash", `{"command":"synthetic","run_in_background":true}`),
				bgResult(2, "toolu_1", `{"backgroundTaskId":"synthetic_1"}`),
				bgNotify(3, "synthetic_1", tc.notified),
			)
			want := []BackgroundTask{{
				ID: "synthetic_1", ToolUseID: "toolu_1", Description: "synthetic", Type: "shell",
				Status: tc.status, Started: unixAt(1), Ended: tc.ended,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Tasks() =\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

func TestPaneBackgroundIgnoresOtherLines(t *testing.T) {
	got := bgTasks(
		bgUse(1, "toolu_fg", "Bash", `{"command":"ls"}`),
		bgResult(2, "toolu_fg", `{"backgroundTaskId":"synthetic_fg"}`),
		bgUse(3, "toolu_read", "Read", `{"file_path":"synthetic","run_in_background":true}`),
		bgUse(4, "toolu_none", "Bash", `{"command":"synthetic","run_in_background":true}`),
		bgResult(5, "toolu_none", `{"stdout":""}`),
		bgFlagged("isSidechain", bgUse(6, "toolu_side", "Bash", `{"command":"synthetic","run_in_background":true}`)),
		bgFlagged("isSidechain", bgResult(7, "toolu_side", `{"backgroundTaskId":"synthetic_side"}`)),
		bgFlagged("isMeta", bgUse(8, "toolu_meta", "Bash", `{"command":"synthetic","run_in_background":true}`)),
		bgUse(9, "toolu_bg", "Bash", `{"command":"synthetic bg","run_in_background":true}`),
		bgResult(10, "toolu_bg", `{"backgroundTaskId":"synthetic_bg"}`),
		bgUse(11, "toolu_dup", "Bash", `{"command":"synthetic bg","run_in_background":true}`),
		bgResult(12, "toolu_dup", `{"backgroundTaskId":"synthetic_bg"}`),
		`{"type":"user","timestamp":"`+stampAt(13)+`","message":{"role":"user","content":"`+
			`<task-notification><task-id>synthetic_bg</task-id><status>completed</status></task-notification>"}}`,
		bgNotify(14, "synthetic_nobody", "completed"),
	)
	want := []BackgroundTask{{
		ID: "synthetic_bg", ToolUseID: "toolu_bg", Description: "synthetic bg", Type: "shell",
		Status: "running", Started: unixAt(9),
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tasks() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestPaneBackgroundAdvanceReadsAppendedLines(t *testing.T) {
	path := writeTranscript(t,
		bgUse(1, "toolu_1", "Bash", `{"command":"synthetic","run_in_background":true}`),
		bgResult(2, "toolu_1", `{"backgroundTaskId":"synthetic_1"}`),
	)
	var tracker Background
	size := sizeOf(t, path)
	if err := tracker.Advance(path, size); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if tracker.offset != size {
		t.Fatalf("offset = %d, want %d", tracker.offset, size)
	}
	if got := tracker.Tasks(); len(got) != 1 || got[0].Status != "running" {
		t.Fatalf("Tasks() after the first read = %+v, want one running task", got)
	}

	bgAppend(t, path, bgNotify(3, "synthetic_1", "completed")+"\n")
	size = sizeOf(t, path)
	if err := tracker.Advance(path, size); err != nil {
		t.Fatalf("Advance after an append: %v", err)
	}
	if tracker.offset != size {
		t.Fatalf("offset = %d, want %d", tracker.offset, size)
	}
	want := []BackgroundTask{{
		ID: "synthetic_1", ToolUseID: "toolu_1", Description: "synthetic", Type: "shell",
		Status: "done", Started: unixAt(1), Ended: unixAt(3),
	}}
	if got := tracker.Tasks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Tasks() after the append =\n%+v\nwant\n%+v", got, want)
	}
}

func TestPaneBackgroundAdvanceRejectsBadOffsets(t *testing.T) {
	path := writeTranscript(t,
		bgUse(1, "toolu_1", "Bash", `{"command":"synthetic","run_in_background":true}`),
	)
	complete := sizeOf(t, path)
	bgAppend(t, path, `{"type":"user","timestamp":`)
	partial := sizeOf(t, path)

	var tracker Background
	if err := tracker.Advance(path, partial); err == nil {
		t.Fatal("Advance to a size that ends inside a line succeeded, want an error")
	}
	if tracker.offset != complete {
		t.Fatalf("offset after the partial line = %d, want %d", tracker.offset, complete)
	}
	if err := tracker.Advance(path, partial+1); err == nil {
		t.Fatal("Advance past the end of the transcript succeeded, want an error")
	}
	if err := tracker.Advance(path, complete); err != nil {
		t.Fatalf("Advance to the line end: %v", err)
	}
	if err := tracker.Advance(path, 0); err == nil {
		t.Fatal("Advance backward succeeded, want an error")
	}
}
