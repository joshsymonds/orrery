package server_test

import (
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// blockingToolUseID, blockingTool and blockingLabel are the long call the blocking tests run. It opened at
	// blockingStart, five minutes before eventAt.
	blockingToolUseID = "toolu-long"
	blockingTool      = "Bash"
	blockingLabel     = "sleep 900"
	blockingStart     = eventAt - 300
)

// callFixture is the fields of one blocking call, which the store and the wire carry alike.
type callFixture struct {
	toolUseID string
	tool      string
	label     string
	start     int64
	seconds   int64
	end       string
}

// storeCall returns the call as the store records it in a turn end or an engine_call_long.
func (c callFixture) storeCall() *store.BlockingCall {
	return &store.BlockingCall{
		ToolUseID: c.toolUseID, Tool: c.tool, Label: c.label, Start: time.Unix(c.start, 0),
		Seconds: c.seconds, End: c.end,
	}
}

// wireCall returns the call as a stream or Sessions.Blocking carries it.
func (c callFixture) wireCall() *orreryv1.BlockingCall {
	return &orreryv1.BlockingCall{
		ToolUseId: c.toolUseID, Tool: c.tool, Label: c.label, Start: c.start, Seconds: c.seconds, End: c.end,
	}
}

// openLongCall is the long call while it is open, as the engine notices it: its start, with no seconds or end yet.
func openLongCall() callFixture {
	return callFixture{toolUseID: blockingToolUseID, tool: blockingTool, label: blockingLabel, start: blockingStart}
}

// endedLongCall is the long call once it has ended: it ran 300 seconds, from blockingStart to eventAt, and succeeded.
func endedLongCall() callFixture {
	return callFixture{
		toolUseID: blockingToolUseID, tool: blockingTool, label: blockingLabel, start: blockingStart,
		seconds: 300, end: "succeeded",
	}
}

// blockingCallOp is the engine_call_long of the long call of eventEngine.
func blockingCallOp() store.EngineCallLong {
	return store.EngineCallLong{
		ID: eventEngine, ToolUseID: blockingToolUseID, Tool: blockingTool, Label: blockingLabel,
		Start: time.Unix(blockingStart, 0),
	}
}

// turnEnd is the turn end of session id with blocked seconds, its longest call, whether that call was long, and whether
// the owner's interrupt ended the turn.
func turnEnd(id string, blocked int64, longest *store.BlockingCall, long, interrupted bool) store.EngineTurnEnded {
	return store.EngineTurnEnded{
		ID: id, Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
		BlockedSeconds: blocked, Longest: longest, Long: long, OwnerInterrupted: interrupted,
	}
}

// blockingState is the state of eventEngine in state, carrying blocking as its open call. A working session carries
// eventAt as its turn_since, as the write that set it working stamped it.
func blockingState(state string, blocking *orreryv1.BlockingCall) *orreryv1.ConversationState {
	st := &orreryv1.ConversationState{Session: engineSession(state), Blocking: blocking}
	if state == "working" {
		st.TurnSince = eventAt
	}
	return st
}

// workingWithCall writes eventEngine working with its long call open, and returns its stream opened at seq 0, whose
// first delta is a reset that carries the open call.
func workingWithCall(t *testing.T) (*store.Store, *sessionStream) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, store.EngineSet{ID: eventEngine, Changes: store.EngineChanges{State: optional("working")}})
	applyEngineOps(t, s, blockingCallOp())
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), s, nil, 0))
	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        3,
		Reset_:     true,
		State:      blockingState("working", openLongCall().wireCall()),
	})
	return s, stream
}

// wantBlocking fails the test unless Sessions.Blocking answers id with want.
func wantBlocking(
	t *testing.T,
	client orreryv1connect.SessionsClient,
	id string,
	want *orreryv1.SessionsBlockingResponse,
) {
	t.Helper()
	resp, err := client.Blocking(t.Context(), connect.NewRequest(&orreryv1.SessionsBlockingRequest{Id: id}))
	if err != nil {
		t.Fatalf("Blocking %s: %v", id, err)
	}
	if !proto.Equal(resp.Msg, want) {
		t.Fatalf("Blocking %s: got %v, want %v", id, resp.Msg, want)
	}
}

// writeBlockingTurns writes three turns of session id at eventAt+100, +200 and +300, oldest first: a long turn that
// blocked 42 seconds, a turn whose longest call of 7 seconds was not long, and a long turn that blocked 300 seconds. It
// returns the response Sessions.Blocking answers for them, whose total is 349 blocked seconds.
func writeBlockingTurns(t *testing.T, s *store.Store, id string) *orreryv1.SessionsBlockingResponse {
	t.Helper()
	first := callFixture{"toolu-1", "Bash", "go test ./...", eventAt + 40, 42, "succeeded"}
	second := callFixture{"toolu-2", "Read", "a.go", eventAt + 190, 7, "succeeded"}
	third := callFixture{"toolu-3", "Bash", "sleep 900", eventAt + 10, 300, "failed"}
	applyEngineOpsAt(t, s, eventAt+100, turnEnd(id, 42, first.storeCall(), true, false))
	applyEngineOpsAt(t, s, eventAt+200, turnEnd(id, 7, second.storeCall(), false, false))
	applyEngineOpsAt(t, s, eventAt+300, turnEnd(id, 300, third.storeCall(), true, false))
	return &orreryv1.SessionsBlockingResponse{
		Turns: []*orreryv1.BlockingTurn{
			{Ended: eventAt + 100, BlockedSeconds: 42, Longest: first.wireCall(), Long: true},
			{Ended: eventAt + 200, BlockedSeconds: 7, Longest: second.wireCall(), Long: false},
			{Ended: eventAt + 300, BlockedSeconds: 300, Longest: third.wireCall(), Long: true},
		},
		BlockedSeconds: 349,
	}
}

// TestServeBlockingEventsWatchSendsBlockingEvents writes a long call of eventEngine and the turn that ended with it.
// Watch sends the call as an engine_call_long, and the turn end with its blocked seconds, longest call and long flag.
func TestServeBlockingEventsWatchSendsBlockingEvents(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, blockingCallOp())
	applyEngineOps(t, s, turnEnd(eventEngine, 300, endedLongCall().storeCall(), true, false))
	events := orreryv1connect.NewEventsClient(guardedHTTPClient(), startServer(t, path, nil))

	at := int64(eventAt)
	w := openWatch(t, events, 0)
	wantMessage(t, w.next(t), &orreryv1.WatchResponse{
		Seq: 1, SessionId: eventEngine, At: at,
		Event: &orreryv1.WatchResponse_EngineAdded{EngineAdded: &orreryv1.EngineAdded{Dir: "/a", State: "idle"}},
	})
	wantMessage(t, w.next(t), &orreryv1.WatchResponse{
		Seq: 2, SessionId: eventEngine, At: at,
		Event: &orreryv1.WatchResponse_EngineCallLong{EngineCallLong: &orreryv1.EngineCallLong{
			ToolUseId: blockingToolUseID, Tool: blockingTool, Label: blockingLabel, Start: blockingStart,
		}},
	})
	wantMessage(t, w.next(t), &orreryv1.WatchResponse{
		Seq: 3, SessionId: eventEngine, At: at,
		Event: &orreryv1.WatchResponse_EngineTurnEnded{EngineTurnEnded: &orreryv1.EngineTurnEnded{
			Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user",
			BlockedSeconds: 300, Longest: endedLongCall().wireCall(), Long: true,
		}},
	})
}

// TestServeBlockingStateGainsCallAtEngineCallLong opens a working session's stream with no call, then writes the long
// call. The next delta carries the call as the state's blocking call.
func TestServeBlockingStateGainsCallAtEngineCallLong(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, store.EngineSet{ID: eventEngine, Changes: store.EngineChanges{State: optional("working")}})
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), s, nil, 0))
	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        2,
		Reset_:     true,
		State:      blockingState("working", nil),
	})

	applyEngineOps(t, s, blockingCallOp())
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        3,
		State:      blockingState("working", openLongCall().wireCall()),
	})
}

// TestServeBlockingStateClearsAtToolResult ends the long call with its tool result. The next delta carries the result
// item and a state with no blocking call.
func TestServeBlockingStateClearsAtToolResult(t *testing.T) {
	t.Parallel()
	s, stream := workingWithCall(t)

	applyEngineOps(t, s, store.EngineBlock{
		ID: eventEngine, Kind: "tool_result", Role: "user", MessageID: "msg-2", ToolUseID: blockingToolUseID,
		Name: blockingTool, Content: "done",
	})
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        4,
		Items:      []*orreryv1.ConversationItem{{Kind: "result", Time: eventAt, Id: blockingToolUseID, Text: "done"}},
		State:      blockingState("working", nil),
	})
}

// TestServeBlockingStateClearsAtTurnEnd ends the turn the long call ran in, with a turn end that carries no call. The
// next delta carries a state with no blocking call.
func TestServeBlockingStateClearsAtTurnEnd(t *testing.T) {
	t.Parallel()
	s, stream := workingWithCall(t)

	applyEngineOps(t, s, turnEnd(eventEngine, 0, nil, false, false))
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        4,
		State:      blockingState("working", nil),
	})
}

// TestServeBlockingStateClearsAtExit ends a session that has a long call open by its exit, a state change to stopped or
// failed. The next delta carries a state with no blocking call.
func TestServeBlockingStateClearsAtExit(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stopped", "failed"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s, stream := workingWithCall(t)

			applyEngineOps(t, s, store.EngineSet{ID: eventEngine, Changes: store.EngineChanges{State: optional(state)}})
			wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
				Transcript: eventEngine,
				Seq:        4,
				State:      blockingState(state, nil),
			})
		})
	}
}

// TestServeBlockingBlockedItemOnlyForLongTurns writes a turn that was not long, a long turn and a turn with no call. The
// stream's first delta carries one item, the blocked item of the long turn, stamped with its time.
func TestServeBlockingBlockedItemOnlyForLongTurns(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	short := callFixture{"toolu-short", "Read", "a.go", eventAt - 10, 7, "succeeded"}
	applyEngineOps(t, s, turnEnd(eventEngine, 7, short.storeCall(), false, false))
	applyEngineOps(t, s, turnEnd(eventEngine, 300, endedLongCall().storeCall(), true, false))
	applyEngineOps(t, s, turnEnd(eventEngine, 0, nil, false, false))
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        4,
		Reset_:     true,
		Oldest:     3,
		Items: []*orreryv1.ConversationItem{{
			Kind: "blocked", Time: eventAt, Tool: blockingTool, Input: blockingLabel, Id: blockingToolUseID,
			Seconds: 300, BlockedSeconds: 300,
		}},
		State: &orreryv1.ConversationState{Session: engineSession("idle")},
	})
}

// TestServeBlockingInterruptedLongTurnShowsBoth writes a long turn that the owner's interrupt ended. The stream's first
// delta carries its blocked item, then its interrupted item.
func TestServeBlockingInterruptedLongTurnShowsBoth(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, turnEnd(eventEngine, 300, endedLongCall().storeCall(), true, true))
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        2,
		Reset_:     true,
		Oldest:     2,
		Items: []*orreryv1.ConversationItem{
			{Kind: "blocked", Time: eventAt, Tool: blockingTool, Input: blockingLabel, Id: blockingToolUseID,
				Seconds: 300, BlockedSeconds: 300},
			{Kind: "interrupted", Time: eventAt},
		},
		State: &orreryv1.ConversationState{Session: engineSession("idle")},
	})
}

// TestServeBlockingOlderServesBlockedItem writes a long turn and pages back from past it. The page holds its blocked
// item and no more items.
func TestServeBlockingOlderServesBlockedItem(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, turnEnd(eventEngine, 300, endedLongCall().storeCall(), true, false))
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	resp, err := client.Older(t.Context(), connect.NewRequest(&orreryv1.SessionsOlderRequest{
		Id: eventEngine, Before: 1000,
	}))
	if err != nil {
		t.Fatalf("Older: %v", err)
	}
	want := []*orreryv1.ConversationItem{{
		Kind: "blocked", Time: eventAt, Tool: blockingTool, Input: blockingLabel, Id: blockingToolUseID,
		Seconds: 300, BlockedSeconds: 300,
	}}
	if !sameItems(resp.Msg.GetItems(), want) || resp.Msg.GetMore() {
		t.Fatalf("page items = %v, want %v with no more", resp.Msg.GetItems(), want)
	}
}

// TestServeBlockingSessionsBlockingConversationTurnsOldestFirst writes three turns of a conversation. Sessions.Blocking
// answers them oldest first, with the total of their blocked seconds.
func TestServeBlockingSessionsBlockingConversationTurnsOldestFirst(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	want := writeBlockingTurns(t, s, eventEngine)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	wantBlocking(t, client, eventEngine, want)
}

// TestServeBlockingSessionsBlockingStepTurnsOldestFirst writes three turns of a step session, which Sessions.Blocking
// answers the same way a conversation's turns are answered.
func TestServeBlockingSessionsBlockingStepTurnsOldestFirst(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	applyEngineOps(t, s, store.EngineAdd{ID: stepSessionName, Dir: "/a", State: "idle", Kind: store.KindStep})
	want := writeBlockingTurns(t, s, stepSessionName)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	wantBlocking(t, client, stepSessionName, want)
}

// TestServeBlockingSessionsBlockingUnknownIDNotFound asks for the turns of an id with no session row. The call answers
// not_found.
func TestServeBlockingSessionsBlockingUnknownIDNotFound(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	openEventStore(t, path)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	_, err := client.Blocking(t.Context(), connect.NewRequest(&orreryv1.SessionsBlockingRequest{Id: "no-such-session"}))
	wantCode(t, err, connect.CodeNotFound)
}

// TestServeBlockingSessionsBlockingPreChangeTurnsHaveNoBlocking stores a turn end written before blocking was recorded,
// which carries none of the blocking keys. Sessions.Blocking answers it with no blocked seconds and no longest call.
func TestServeBlockingSessionsBlockingPreChangeTurnsHaveNoBlocking(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	insertRawEvent(t, path, store.EventEngineTurnEnded,
		`{"subtype":"success","isError":false,"terminalReason":"done","result":"ok","origin":"user"}`)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	wantBlocking(t, client, eventEngine, &orreryv1.SessionsBlockingResponse{
		Turns: []*orreryv1.BlockingTurn{{Ended: eventAt}},
	})
}
