package store

import (
	"context"
	"testing"
	"time"
)

func TestEngineTurnBlockingKeys(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ops := []EngineOp{
		EngineAdd{ID: "e1", Dir: "/a", State: "working"},
		EngineTurnEnded{ID: "e1", Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
			BlockedSeconds: 42, Long: true, Longest: &BlockingCall{
				ToolUseID: "toolu-1", Tool: "Bash", Label: "go test ./...", Start: time.Unix(1_700_000_100, 0),
				Seconds: 42, End: "succeeded",
			}},
		EngineTurnEnded{ID: "e1", Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
			Longest: &BlockingCall{
				ToolUseID: "toolu-2", Tool: "Read", Label: "a.go", Start: time.Unix(1_700_000_200, 0),
			}},
		EngineTurnEnded{ID: "e1", Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
			BlockedSeconds: 7},
	}
	if err := s.ApplyEngine(context.Background(), ops, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	assertEngineEvents(t, s, engineNowAt(), []wantEngineEvent{
		{"e1", EventEngineAdded, map[string]any{"dir": "/a", "state": "working"}},
		{"e1", EventEngineTurnEnded, map[string]any{
			"subtype": "success", "isError": false, "terminalReason": "done", "result": "ok", "origin": "user",
			"blockedSeconds": float64(42), "long": true,
			"longest": map[string]any{
				"toolUseId": "toolu-1", "tool": "Bash", "label": "go test ./...", "start": float64(1_700_000_100),
				"seconds": float64(42), "end": "succeeded",
			},
		}},
		{"e1", EventEngineTurnEnded, map[string]any{
			"subtype": "success", "isError": false, "terminalReason": "done", "result": "ok", "origin": "user",
			"blockedSeconds": float64(0),
			"longest": map[string]any{
				"toolUseId": "toolu-2", "tool": "Read", "label": "a.go", "start": float64(1_700_000_200),
				"seconds": float64(0), "end": "",
			},
		}},
		{"e1", EventEngineTurnEnded, map[string]any{
			"subtype": "success", "isError": false, "terminalReason": "done", "result": "ok", "origin": "user",
		}},
	})
}

func TestEngineCallLongStored(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ops := []EngineOp{
		EngineAdd{ID: "e1", Dir: "/a", State: "working"},
		EngineCallLong{ID: "e1", ToolUseID: "toolu-3", Tool: "Bash", Label: "sleep 900",
			Start: time.Unix(1_700_000_300, 0)},
	}
	if err := s.ApplyEngine(context.Background(), ops, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	assertEngineEvents(t, s, engineNowAt(), []wantEngineEvent{
		{"e1", EventEngineAdded, map[string]any{"dir": "/a", "state": "working"}},
		{"e1", "engine_call_long", map[string]any{
			"toolUseId": "toolu-3", "tool": "Bash", "label": "sleep 900", "start": float64(1_700_000_300),
		}},
	})
}
