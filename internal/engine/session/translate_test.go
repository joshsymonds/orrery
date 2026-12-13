package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fixtureLines returns the stdout lines of the named capture fixture. It reads the file by path, so
// this package never imports the capture package.
func fixtureLines(t *testing.T, name string) [][]byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "capture", "testdata", name+".out.ndjson"))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var lines [][]byte
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) > 0 {
			lines = append(lines, line)
		}
	}
	return lines
}

// translateLines feeds lines through one translator in order and returns every event they produce.
func translateLines(t *testing.T, tr *translator, lines ...string) []Event {
	t.Helper()
	events := make([]Event, 0, len(lines))
	for _, line := range lines {
		events = append(events, tr.translate([]byte(line))...)
	}
	return events
}

// requireEvents fails the test unless got equals want.
func requireEvents(t *testing.T, got, want []Event) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events =\n%#v\nwant\n%#v", got, want)
	}
}

func TestFixturesTranslateWithoutUnknown(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"interrupt", "mode-change", "permission-allow", "permission-deny", "question", "two-turns",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := newTranslator()
			events := 0
			for number, line := range fixtureLines(t, name) {
				for _, event := range tr.translate(line) {
					events++
					if unknown, ok := event.(Unknown); ok {
						t.Errorf("line %d: Unknown: %v\n%s", number+1, unknown.Err, unknown.Line)
					}
				}
			}
			if events == 0 {
				t.Errorf("fixture %s translated to no events", name)
			}
		})
	}
}

func TestTwoTurnsFixtureSequence(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	lines := fixtureLines(t, "two-turns")
	got := make([]Event, 0, len(lines))
	for _, line := range lines {
		got = append(got, tr.translate(line)...)
	}
	kinds := make([]string, 0, len(got))
	for _, event := range got {
		kinds = append(kinds, fmt.Sprintf("%T", event))
	}
	// The two command_lifecycle lines before each turn's init line and the one after the first turn's end translate to
	// Lifecycle events. Each turn opens with its own init line: Started, then its text delta, text block and turn end.
	wantKinds := []string{
		"session.Lifecycle", "session.Lifecycle",
		"session.Started", "session.TextDelta", "session.Block", "session.TurnEnded",
		"session.Lifecycle", "session.Lifecycle", "session.Lifecycle",
		"session.Started", "session.TextDelta", "session.Block", "session.TurnEnded",
		"session.Lifecycle",
	}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("event kinds =\n%q\nwant\n%q", kinds, wantKinds)
	}
	turnStarts := []int{2, 9}
	answeredByTurn := [][]string{{"uuid_1"}, {"uuid_15"}}
	for number, messageID := range []string{"msg_1", "msg_2"} {
		base := turnStarts[number]
		started, ok := got[base].(Started)
		if !ok || started.SessionID != "session_1" || started.PermissionMode != "default" {
			t.Errorf("turn %d start = %#v, want Started for session_1 in default mode", number+1, got[base])
		}
		if !reflect.DeepEqual(started.Agents, []string{"redacted"}) {
			t.Errorf("turn %d start agents = %#v, want the fixture's [redacted]", number+1, started.Agents)
		}
		delta, ok := got[base+1].(TextDelta)
		if !ok || delta.MessageID != messageID || delta.Index != 0 || delta.ParentToolUseID != "" {
			t.Errorf("turn %d delta = %#v, want text delta for %s at index 0", number+1, got[base+1], messageID)
		}
		block, ok := got[base+2].(Block)
		if !ok || block.Kind != BlockText || block.Role != "assistant" || block.MessageID != messageID {
			t.Errorf("turn %d block = %#v, want assistant text block for %s", number+1, got[base+2], messageID)
		}
		ended, ok := got[base+3].(TurnEnded)
		if !ok || ended.Subtype != "success" || ended.IsError {
			t.Errorf("turn %d end = %#v, want successful TurnEnded", number+1, got[base+3])
		}
		if !reflect.DeepEqual(ended.Answered, answeredByTurn[number]) {
			t.Errorf("turn %d answered = %#v, want %#v", number+1, ended.Answered, answeredByTurn[number])
		}
	}
}

func TestStartedCarriesInitModel(t *testing.T) {
	t.Parallel()
	got := translateLines(t, newTranslator(),
		`{"type":"system","subtype":"init","session_id":"session_1","model":"example-effective-model"}`,
		`{"type":"system","subtype":"init","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		Started{SessionID: "session_1", Model: "example-effective-model"},
		Started{SessionID: "session_1"},
	})
}

func TestStartedCarriesInitAgents(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"system","subtype":"init","session_id":"session_1","permissionMode":"default","agents":["claude","feature-dev:code-reviewer"]}`,
		`{"type":"system","subtype":"init","session_id":"session_1","permissionMode":"default"}`,
	)
	requireEvents(t, got, []Event{
		Started{
			SessionID:      "session_1",
			PermissionMode: "default",
			Agents:         []string{"claude", "feature-dev:code-reviewer"},
		},
		Started{SessionID: "session_1", PermissionMode: "default"},
	})
}

func TestStartedCarriesInitTools(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"system","subtype":"init","session_id":"session_1","permissionMode":"default","tools":["Read","StructuredOutput"]}`,
		`{"type":"system","subtype":"init","session_id":"session_1","permissionMode":"default","tools":[]}`,
	)
	requireEvents(t, got, []Event{
		Started{SessionID: "session_1", PermissionMode: "default", Tools: []string{"Read", "StructuredOutput"}},
		Started{SessionID: "session_1", PermissionMode: "default", Tools: []string{}},
	})
}

func TestInterleavedSubagentStreamsKeepTheirMessage(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_main","type":"message","role":"assistant","content":[]}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_sub","type":"message","role":"assistant","content":[]}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"main first"}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"sub first"}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_inner","name":"Read","input":{}}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"main pondering"}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"sig-made-up"}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"main second"}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":2,"delta":{"type":"thinking_delta","thinking":"sub pondering"}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"sub second"}},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TextDelta{MessageID: "msg_main", Index: 0, Text: "main first"},
		TextDelta{MessageID: "msg_sub", Index: 0, ParentToolUseID: "toolu_task", Text: "sub first"},
		ToolCallStarted{
			MessageID:       "msg_sub",
			Index:           1,
			ParentToolUseID: "toolu_task",
			ToolUseID:       "toolu_inner",
			Name:            "Read",
		},
		ThinkingDelta{MessageID: "msg_main", Index: 1, Text: "main pondering"},
		TextDelta{MessageID: "msg_main", Index: 0, Text: "main second"},
		ThinkingDelta{MessageID: "msg_sub", Index: 2, ParentToolUseID: "toolu_task", Text: "sub pondering"},
		TextDelta{MessageID: "msg_sub", Index: 3, ParentToolUseID: "toolu_task", Text: "sub second"},
	})
}

func TestClaudeToolActions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		action ToolAction
	}{
		{"Bash", ActionCommand},
		{"Edit", ActionEdit},
		{"Write", ActionEdit},
		{"MultiEdit", ActionEdit},
		{"NotebookEdit", ActionEdit},
		{"mcp__example__Bash", ActionMCP},
		{"Read", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			block := `{"type":"tool_use","id":"toolu_1","name":"` + tc.name + `","input":{}}`
			got := translateLines(t, newTranslator(),
				`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":`+block+`}}`,
				`{"type":"assistant","message":{"id":"msg_1","role":"assistant","content":[`+block+`]}}`,
			)
			requireEvents(t, got, []Event{
				ToolCallStarted{ToolUseID: "toolu_1", Name: tc.name, Action: tc.action},
				Block{Kind: BlockToolCall, Role: "assistant", MessageID: "msg_1", ToolUseID: "toolu_1",
					Name: tc.name, Action: tc.action, Input: json.RawMessage(`{}`)},
			})
		})
	}
}

func TestAssistantLineBlocksKeepOrderAndDropSignature(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(t, tr,
		`{"type":"assistant","message":{"id":"msg_asst","type":"message","role":"assistant","content":[`+
			`{"type":"text","text":"alpha words"},`+
			`{"type":"thinking","thinking":"beta thought","signature":"sig-made-up"},`+
			`{"type":"tool_use","id":"toolu_bash","name":"Bash","input":{"command":"ls"}}]},`+
			`"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		Block{
			Kind:            BlockText,
			Role:            "assistant",
			MessageID:       "msg_asst",
			ParentToolUseID: "toolu_task",
			Text:            "alpha words",
		},
		Block{
			Kind:            BlockThinking,
			Role:            "assistant",
			MessageID:       "msg_asst",
			ParentToolUseID: "toolu_task",
			Text:            "beta thought",
		},
		Block{
			Kind: BlockToolCall, Role: "assistant", MessageID: "msg_asst", ParentToolUseID: "toolu_task",
			ToolUseID: "toolu_bash", Name: "Bash", Action: ActionCommand, Input: json.RawMessage(`{"command":"ls"}`),
		},
	})
}

func TestUserLineBlocks(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"user","message":{"role":"user","content":"hello there"},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"typed words"}]},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bash","content":"listing made up","is_error":true}]},"parent_tool_use_id":"toolu_task","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		Block{Kind: BlockText, Role: "user", Text: "hello there"},
		Block{Kind: BlockText, Role: "user", Text: "typed words"},
		Block{
			Kind: BlockToolResult, Role: "user", ParentToolUseID: "toolu_task", ToolUseID: "toolu_bash",
			Content: json.RawMessage(`"listing made up"`), IsError: true,
		},
	})
}

func TestTurnEndedSubtypes(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","terminal_reason":"completed","origin":{"kind":"task_notification"},"session_id":"session_1"}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_streaming","origin":{"kind":"peer"},"errors":["made-up failure"],"session_id":"session_1"}`,
		`{"type":"result","subtype":"error_max_turns","is_error":true,"errors":[],"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TurnEnded{Subtype: "success", TerminalReason: "completed", Result: "all done", Origin: "task_notification"},
		TurnEnded{
			Subtype:        "error_during_execution",
			IsError:        true,
			TerminalReason: "aborted_streaming",
			Origin:         "peer",
			Error:          "made-up failure",
		},
		TurnEnded{Subtype: "error_max_turns", IsError: true},
	})
}

func TestUnknownLinesDoNotStopTranslation(t *testing.T) {
	t.Parallel()
	badLines := []string{
		`this is not json`,
		`{"type":"made_up_message","session_id":"session_1"}`,
		`{"type":"assistant","message":"a string where a message belongs","parent_tool_use_id":null}`,
		`{"type":"assistant","message":{"id":"msg_odd","role":"assistant","content":[{"type":"server_tool_use","id":"toolu_web","name":"web_search"}]},"parent_tool_use_id":null}`,
		`{"type":"system","subtype":"made_up_subtype","session_id":"session_1"}`,
	}
	tr := newTranslator()
	lines := append([]string{}, badLines...)
	lines = append(
		lines,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_after","type":"message","role":"assistant","content":[]}},"parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"after the unknowns"}},"parent_tool_use_id":null,"session_id":"session_1"}`,
	)
	got := translateLines(t, tr, lines...)
	if len(got) != len(badLines)+1 {
		t.Fatalf("got %d events, want %d: %#v", len(got), len(badLines)+1, got)
	}
	for index, line := range badLines {
		unknown, ok := got[index].(Unknown)
		if !ok {
			t.Fatalf("event %d = %#v, want Unknown", index, got[index])
		}
		if !bytes.Equal(unknown.Line, []byte(line)) {
			t.Errorf("event %d Line = %q, want %q", index, unknown.Line, line)
		}
		if unknown.Err == nil {
			t.Errorf("event %d Unknown has no Err", index)
		}
	}
	requireEvents(t, got[len(badLines):], []Event{
		TextDelta{MessageID: "msg_after", Index: 0, Text: "after the unknowns"},
	})
}

func TestControlEnvelopesAndNonInitSystemYieldNothing(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"control_response","response":{"subtype":"success","request_id":"req_1"}}`,
		`{"type":"system","subtype":"status","status":"requesting","session_id":"session_1"}`,
		`{"type":"command_lifecycle","command_uuid":"uuid_1","state":"queued","session_id":"session_1"}`,
		`{"type":"user","isReplay":true,"message":{"role":"user","content":"replayed words"},"parent_tool_use_id":null,"uuid":"uuid_2","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{Lifecycle{CommandUUID: "uuid_1", State: LifecycleQueued}})
}

func TestTurnEndedCarriesStructuredOutput(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","structured_output":{"status":"done","note":"ok"},"terminal_reason":"completed","session_id":"session_1"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","structured_output":null,"terminal_reason":"completed","session_id":"session_1"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","terminal_reason":"completed","session_id":"session_1"}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["made-up failure"],"structured_output":{"status":"done"},"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TurnEnded{
			Subtype:          "success",
			TerminalReason:   "completed",
			Result:           "all done",
			StructuredOutput: json.RawMessage(`{"status":"done","note":"ok"}`),
		},
		TurnEnded{Subtype: "success", TerminalReason: "completed", Result: "all done"},
		TurnEnded{Subtype: "success", TerminalReason: "completed", Result: "all done"},
		TurnEnded{Subtype: "error_during_execution", IsError: true, Error: "made-up failure"},
	})
}

func TestUndeclaredResultSubtypeEndsTurn(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"result","subtype":"error_future","is_error":true,"terminal_reason":"future_reason","errors":["made-up failure"],"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TurnEnded{Subtype: "error_future", IsError: true, TerminalReason: "future_reason", Error: "made-up failure"},
	})
}

func TestTurnEndedCarriesAnsweredUUIDs(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","terminal_reason":"completed","user_message_uuids":["u1","u2"],"session_id":"session_1"}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["made-up failure"],"user_message_uuids":["u1","u2"],"session_id":"session_1"}`,
		`{"type":"result","subtype":"error_future","is_error":true,"errors":["made-up failure"],"user_message_uuids":["u3"],"session_id":"session_1"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"all done","terminal_reason":"completed","session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TurnEnded{Subtype: "success", Result: "all done", TerminalReason: "completed", Answered: []string{"u1", "u2"}},
		TurnEnded{
			Subtype: "error_during_execution", IsError: true, Answered: []string{"u1", "u2"}, Error: "made-up failure",
		},
		TurnEnded{Subtype: "error_future", IsError: true, Answered: []string{"u3"}, Error: "made-up failure"},
		TurnEnded{Subtype: "success", Result: "all done", TerminalReason: "completed"},
	})
}
