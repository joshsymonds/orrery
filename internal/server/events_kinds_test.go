package server_test

import (
	"path/filepath"
	"testing"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/store"
)

func TestEngineEventKindsWatchServesTypedMembers(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s,
		store.EngineInterrupt{ID: eventEngine, Turning: true},
		store.EngineTask{
			ID: eventEngine, TaskID: "task-1", ToolUseID: "toolu-1", Description: "scan", Type: "agent",
			SubagentType: "explore", Status: "running", LastTool: "Grep", Summary: "searching",
		},
		store.EngineTurnEnded{
			ID: eventEngine, Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
			OwnerInterrupted: true,
		},
	)
	events := vadav1connect.NewEventsClient(guardedHTTPClient(), startServer(t, path, nil))

	at := int64(eventAt)
	want := []*vadav1.WatchResponse{
		{Seq: 1, SessionId: eventEngine, At: at, Event: &vadav1.WatchResponse_EngineAdded{
			EngineAdded: &vadav1.EngineAdded{Dir: "/a", State: "idle"},
		}},
		{Seq: 2, SessionId: eventEngine, At: at, Event: &vadav1.WatchResponse_EngineInterrupt{
			EngineInterrupt: &vadav1.EngineInterrupt{Turning: true},
		}},
		{Seq: 3, SessionId: eventEngine, At: at, Event: &vadav1.WatchResponse_EngineTask{
			EngineTask: &vadav1.EngineTask{
				TaskId: "task-1", ToolUseId: "toolu-1", Description: "scan", Type: "agent",
				SubagentType: "explore", Status: "running", LastTool: "Grep", Summary: "searching",
			},
		}},
		{Seq: 4, SessionId: eventEngine, At: at, Event: &vadav1.WatchResponse_EngineTurnEnded{
			EngineTurnEnded: &vadav1.EngineTurnEnded{
				Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user", OwnerInterrupted: true,
			},
		}},
	}
	w := openWatch(t, events, 0)
	for _, wantMsg := range want {
		wantMessage(t, w.next(t), wantMsg)
	}
}
