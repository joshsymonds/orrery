package enginehost

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// turnEpoch is the clock reading the turn blocking tests start at. Every time in them is invented from it.
func turnEpoch() time.Time { return time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC) }

// blockingApplier records every batch of ops the writer applies. It applies nothing: a test reads what the manager wrote.
type blockingApplier struct {
	mu    sync.Mutex
	calls [][]store.EngineOp
}

func (a *blockingApplier) ApplyEngine(_ context.Context, ops []store.EngineOp, _ time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, ops)
	return nil
}

// turnEnds returns the turn ends the writer has applied so far, in order.
func (a *blockingApplier) turnEnds() []store.EngineTurnEnded {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ends []store.EngineTurnEnded
	for _, ops := range a.calls {
		for _, op := range ops {
			if end, ok := op.(store.EngineTurnEnded); ok {
				ends = append(ends, end)
			}
		}
	}
	return ends
}

// blockingStore is the invented store a re-adoption reads: the stored blocking state of any session, and no prompts. Its other
// methods are the nil Store's, so a call to one of them fails the test.
type blockingStore struct {
	Store
	state store.TurnBlocking
}

func (st blockingStore) NoticePrompts(context.Context, string) ([]store.NoticePrompt, error) {
	return nil, nil
}

func (st blockingStore) StoredBlocking(context.Context, string) (store.TurnBlocking, error) {
	return st.state, nil
}

func (st blockingStore) HolderPrompts(context.Context, string) ([]store.HolderPrompt, error) {
	return nil, nil
}

func (st blockingStore) LaunchPrompts(context.Context, string) ([]store.HolderPrompt, error) {
	return nil, nil
}

// blockingRig is a manager over an invented store, on a fake clock that starts at turnEpoch, whose writer records its ops.
type blockingRig struct {
	m     *Manager
	clock *sessionClock
	ops   *blockingApplier
}

// newBlockingRig returns a rig whose store holds state for any re-adopted session.
func newBlockingRig(t *testing.T, state store.TurnBlocking) blockingRig {
	t.Helper()
	applier := &blockingApplier{}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	clock := newSessionClock(turnEpoch())
	m := NewManager(Config{
		Writer:    writer,
		Now:       clock.Now,
		AfterFunc: clock.AfterFunc,
		Store:     blockingStore{state: state},
		Notifier:  &fakeSink{},
	})
	t.Cleanup(m.Close)
	return blockingRig{m: m, clock: clock, ops: applier}
}

// blockingSession is a session of a rig: a step when its live session is a step, else a conversation. Its process has no output,
// so the test records its lines itself (see feed).
type blockingSession struct {
	live *liveSession
	rec  *recorder
}

// newBlockingSession returns a session named id, a step when step is set.
func newBlockingSession(t *testing.T, id string, step bool) blockingSession {
	t.Helper()
	sess, _, err := session.Readopt(t.Context(), &fakeProcess{}, session.ReadoptOptions{})
	if err != nil {
		t.Fatalf("readopt fake session: %v", err)
	}
	t.Cleanup(func() {
		if err := sess.Stop(); err != nil {
			t.Errorf("stop fake session: %v", err)
		}
	})
	live := &liveSession{
		id:       id,
		sess:     &session.Attached{Driver: sess, Harness: "claude"},
		step:     step,
		requests: map[string]struct{}{},
	}
	return blockingSession{live: live, rec: newRecorder(id)}
}

// feed records events as one line of sess, as the pump records a line.
func (rig blockingRig) feed(t *testing.T, sess blockingSession, events ...session.Event) {
	t.Helper()
	rig.m.recordLine(t.Context(), sess.live, sess.rec, session.Line{Events: events}, "")
}

// readopt primes sess as a re-adoption whose row is row and whose replay is lines (see Manager.prime).
func (rig blockingRig) readopt(
	t *testing.T,
	sess blockingSession,
	row store.EngineRow,
	lines []session.Line,
) {
	t.Helper()
	if _, err := rig.m.prime(
		t.Context(),
		sess.live,
		sess.rec,
		&readoption{row: row, lines: lines},
	); err != nil {
		t.Fatalf("prime session %s: %v", sess.live.id, err)
	}
}

// answered closes the request requestID of sess, as the owner's answer does once the session accepts it (see
// Manager.Answer).
func (rig blockingRig) answered(sess blockingSession, requestID string) {
	rig.m.closeRequest(sess.live, requestID)
}

// onlyTurnEnd returns the turn end the writer applied, and fails unless exactly one was applied.
func (rig blockingRig) onlyTurnEnd(t *testing.T) store.EngineTurnEnded {
	t.Helper()
	ends := rig.ops.turnEnds()
	if len(ends) != 1 {
		t.Fatalf("turn ends applied = %d, want 1", len(ends))
	}
	return ends[0]
}

// requireBlocked fails unless end records seconds of blocked time.
func requireBlocked(t *testing.T, end store.EngineTurnEnded, seconds int64) {
	t.Helper()
	if end.BlockedSeconds != seconds {
		t.Fatalf("blockedSeconds = %d, want %d", end.BlockedSeconds, seconds)
	}
}

// requireLongest fails unless end's longest call is want.
func requireLongest(t *testing.T, end store.EngineTurnEnded, want store.BlockingCall) {
	t.Helper()
	got := end.Longest
	if got == nil {
		t.Fatalf("longest = nil, want %+v", want)
	}
	if got.ToolUseID != want.ToolUseID || got.Tool != want.Tool || got.Label != want.Label ||
		!got.Start.Equal(want.Start) || got.Seconds != want.Seconds || got.End != want.End {
		t.Fatalf("longest = %+v, want %+v", *got, want)
	}
}

// Invented events. A call's input is its tool_call block's input, and a subagent's events carry the parent it runs under.

const (
	bashInput     = `{"command":"make check","description":"run the checks"}`
	readInput     = `{"file_path":"/work/main.go"}`
	questionInput = `{"questions":[{"question":"Which way?","options":[{"label":"left"},{"label":"right"}]}]}`
)

func callStart(id, name string) session.ToolCallStarted {
	return session.ToolCallStarted{ToolUseID: id, Name: name}
}

func subCallStart(parent, id, name string) session.ToolCallStarted {
	return session.ToolCallStarted{ToolUseID: id, Name: name, ParentToolUseID: parent}
}

func callInput(id, name, input string) session.Block {
	return session.Block{
		Kind:      session.BlockToolCall,
		Role:      "assistant",
		ToolUseID: id,
		Name:      name,
		Input:     json.RawMessage(input),
	}
}

func subCallInput(parent, id, name, input string) session.Block {
	return session.Block{
		Kind:            session.BlockToolCall,
		Role:            "assistant",
		ToolUseID:       id,
		Name:            name,
		Input:           json.RawMessage(input),
		ParentToolUseID: parent,
	}
}

func callResult(id string) session.Block {
	return session.Block{
		Kind:      session.BlockToolResult,
		Role:      "user",
		ToolUseID: id,
		Content:   json.RawMessage(`"ok"`),
	}
}

func subCallResult(parent, id string) session.Block {
	return session.Block{
		Kind:            session.BlockToolResult,
		Role:            "user",
		ToolUseID:       id,
		Content:         json.RawMessage(`"ok"`),
		ParentToolUseID: parent,
	}
}

func turnDone() session.TurnEnded {
	return session.TurnEnded{Subtype: "success", Result: "done"}
}

func questionRequest(requestID, toolUseID string) session.Request {
	return session.Request{
		Kind:      session.RequestQuestion,
		RequestID: requestID,
		ToolUseID: toolUseID,
		ToolName:  "AskUserQuestion",
		Input:     json.RawMessage(questionInput),
	}
}

func permissionRequest(requestID, toolUseID string) session.Request {
	return session.Request{
		Kind:      session.RequestPermission,
		RequestID: requestID,
		ToolUseID: toolUseID,
		ToolName:  "Bash",
		Input:     json.RawMessage(bashInput),
	}
}

// blockingSessionKinds returns the two kinds of engine session a turn's blocking is recorded for.
func blockingSessionKinds() []struct {
	name string
	step bool
} {
	return []struct {
		name string
		step bool
	}{{"conversation", false}, {"step", true}}
}

func TestTurnBlockingLongestCallBlocksTheTurn(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			rig := newBlockingRig(t, store.TurnBlocking{})
			sess := newBlockingSession(t, "blocking-"+kind.name, kind.step)
			rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
			rig.clock.advance(7 * time.Minute)
			rig.feed(
				t,
				sess,
				callResult("bash"),
				callStart("read", "Read"),
				callInput("read", "Read", readInput),
			)
			rig.clock.advance(time.Minute)
			rig.feed(t, sess, callResult("read"), turnDone())

			end := rig.onlyTurnEnd(t)
			requireBlocked(t, end, 480)
			requireLongest(t, end, store.BlockingCall{
				ToolUseID: "bash",
				Tool:      "Bash",
				Label:     "make check",
				Start:     turnEpoch(),
				Seconds:   420,
				End:       "succeeded",
			})
			if !end.Long {
				t.Errorf(
					"long = false, want true: the longest call ran 420 seconds, past the stuck-tool limit",
				)
			}
		})
	}
}

func TestTurnBlockingTwoCallsOpenTogetherCountOnce(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			rig := newBlockingRig(t, store.TurnBlocking{})
			sess := newBlockingSession(t, "blocking-together-"+kind.name, kind.step)
			rig.feed(t, sess, callStart("bash", "Bash"), callStart("read", "Read"),
				callInput("bash", "Bash", bashInput), callInput("read", "Read", readInput))
			rig.clock.advance(3 * time.Minute)
			rig.feed(t, sess, callResult("bash"), callResult("read"), turnDone())

			end := rig.onlyTurnEnd(t)
			requireBlocked(t, end, 180)
			requireLongest(t, end, store.BlockingCall{
				ToolUseID: "bash",
				Tool:      "Bash",
				Label:     "make check",
				Start:     turnEpoch(),
				Seconds:   180,
				End:       "succeeded",
			})
		})
	}
}

func TestTurnBlockingSubAgentCallAddsNothing(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			rig := newBlockingRig(t, store.TurnBlocking{})
			sess := newBlockingSession(t, "blocking-subagent-"+kind.name, kind.step)
			rig.feed(
				t,
				sess,
				callStart("read", "Read"),
				callInput("read", "Read", readInput),
				subCallStart(
					"agent",
					"sub",
					"Bash",
				),
				subCallInput("agent", "sub", "Bash", bashInput),
			)
			rig.clock.advance(time.Minute)
			rig.feed(t, sess, callResult("read"))
			rig.clock.advance(4 * time.Minute)
			rig.feed(t, sess, subCallResult("agent", "sub"), turnDone())

			end := rig.onlyTurnEnd(t)
			requireBlocked(t, end, 60)
			requireLongest(t, end, store.BlockingCall{
				ToolUseID: "read",
				Tool:      "Read",
				Label:     readInput,
				Start:     turnEpoch(),
				Seconds:   60,
				End:       "succeeded",
			})
		})
	}
}

func TestTurnBlockingCallOpenAtTurnEndIsInterrupted(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			rig := newBlockingRig(t, store.TurnBlocking{})
			sess := newBlockingSession(t, "blocking-interrupted-"+kind.name, kind.step)
			rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
			rig.clock.advance(6 * time.Minute)
			rig.feed(t, sess, turnDone())

			end := rig.onlyTurnEnd(t)
			requireBlocked(t, end, 360)
			requireLongest(t, end, store.BlockingCall{
				ToolUseID: "bash",
				Tool:      "Bash",
				Label:     "make check",
				Start:     turnEpoch(),
				Seconds:   360,
				End:       "interrupted",
			})
		})
	}
}

func TestTurnBlockingUnansweredQuestionIsNotBlocked(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess := newBlockingSession(t, "blocking-question", false)
	rig.feed(
		t,
		sess,
		callStart("ask", "AskUserQuestion"),
		callInput("ask", "AskUserQuestion", questionInput),
		questionRequest("req-1", "ask"),
	)
	rig.clock.advance(time.Hour)
	rig.answered(sess, "req-1")
	rig.feed(t, sess, callResult("ask"), turnDone())

	end := rig.onlyTurnEnd(t)
	requireBlocked(t, end, 0)
	requireLongest(t, end, store.BlockingCall{
		ToolUseID: "ask",
		Tool:      "AskUserQuestion",
		Label:     questionInput,
		Start:     turnEpoch(),
		Seconds:   0,
		End:       "succeeded",
	})
	if end.Long {
		t.Errorf("long = true, want false: the question's call ran no time")
	}
}

func TestTurnBlockingPermissionWaitIsNotBlocked(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess := newBlockingSession(t, "blocking-permission", false)
	rig.feed(
		t,
		sess,
		callStart("bash", "Bash"),
		callInput("bash", "Bash", bashInput),
		permissionRequest("perm-1", "bash"),
	)
	rig.clock.advance(10 * time.Minute)
	rig.answered(sess, "perm-1")
	rig.clock.advance(2 * time.Minute)
	rig.feed(t, sess, callResult("bash"), turnDone())

	end := rig.onlyTurnEnd(t)
	requireBlocked(t, end, 120)
	requireLongest(t, end, store.BlockingCall{
		ToolUseID: "bash",
		Tool:      "Bash",
		Label:     "make check",
		Start:     turnEpoch(),
		Seconds:   120,
		End:       "succeeded",
	})
}

func TestTurnBlockingStepRequestNeverPauses(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess := newBlockingSession(t, "blocking-step-request", true)
	// A step's request is denied as it arrives, so the call it waits on runs on: its ten minutes count.
	rig.feed(
		t,
		sess,
		callStart("bash", "Bash"),
		callInput("bash", "Bash", bashInput),
		permissionRequest("perm-1", "bash"),
	)
	rig.clock.advance(10 * time.Minute)
	rig.feed(t, sess, callResult("bash"), turnDone())

	end := rig.onlyTurnEnd(t)
	requireBlocked(t, end, 600)
	requireLongest(t, end, store.BlockingCall{
		ToolUseID: "bash",
		Tool:      "Bash",
		Label:     "make check",
		Start:     turnEpoch(),
		Seconds:   600,
		End:       "succeeded",
	})
}

func TestTurnBlockingStepReplayedRequestNeverPauses(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess := newBlockingSession(t, "blocking-step-replay", true)
	// The step's request was denied before the re-adoption, so its replay shows it open. The call it waits on still counts.
	lines := []session.Line{{Events: []session.Event{
		callStart(
			"bash",
			"Bash",
		),
		callInput("bash", "Bash", bashInput),
		permissionRequest("perm-1", "bash"),
	}}}
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "working"}, lines)
	rig.clock.advance(10 * time.Minute)
	rig.feed(t, sess, callResult("bash"), turnDone())

	end := rig.onlyTurnEnd(t)
	requireBlocked(t, end, 600)
	requireLongest(t, end, store.BlockingCall{
		ToolUseID: "bash",
		Tool:      "Bash",
		Label:     "make check",
		Start:     turnEpoch(),
		Seconds:   600,
		End:       "succeeded",
	})
}

func TestTurnBlockingTurnWithNoCallStoresNeither(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			rig := newBlockingRig(t, store.TurnBlocking{})
			sess := newBlockingSession(t, "blocking-none-"+kind.name, kind.step)
			rig.feed(
				t,
				sess,
				session.Block{Kind: session.BlockText, Role: "assistant", Text: "All done."},
				turnDone(),
			)

			end := rig.onlyTurnEnd(t)
			if end.Longest != nil {
				t.Fatalf(
					"longest = %+v, want none: the turn had no main-conversation call",
					*end.Longest,
				)
			}
			requireBlocked(t, end, 0)
		})
	}
}

func TestTurnBlockingReadoptedCallCountsFromStoredStart(t *testing.T) {
	t.Parallel()
	for _, kind := range blockingSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			start := turnEpoch()
			rig := newBlockingRig(
				t,
				store.TurnBlocking{Calls: []store.TurnCall{{ToolUseID: "bash", At: start}}},
			)
			sess := newBlockingSession(t, "blocking-readopted-call-"+kind.name, kind.step)
			// The call's block was stored at start. The session is re-adopted three minutes later, mid-call, and the call ends
			// four minutes after that.
			rig.clock.advance(3 * time.Minute)
			lines := []session.Line{{Events: []session.Event{
				callStart("bash", "Bash"), callInput("bash", "Bash", bashInput),
			}}}
			rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "working"}, lines)
			rig.clock.advance(4 * time.Minute)
			rig.feed(t, sess, callResult("bash"), turnDone())

			end := rig.onlyTurnEnd(t)
			requireBlocked(t, end, 420)
			requireLongest(t, end, store.BlockingCall{
				ToolUseID: "bash",
				Tool:      "Bash",
				Label:     "make check",
				Start:     start,
				Seconds:   420,
				End:       "succeeded",
			})
		})
	}
}

func TestTurnBlockingReadoptedUnansweredQuestionStoresZero(t *testing.T) {
	t.Parallel()
	start := turnEpoch()
	rig := newBlockingRig(t, store.TurnBlocking{
		Calls:    []store.TurnCall{{ToolUseID: "ask", At: start}},
		Requests: []store.TurnRequest{{RequestID: "req-1", ToolUseID: "ask", At: start}},
	})
	sess := newBlockingSession(t, "blocking-readopted-question", false)
	// The question was asked at start and is still unanswered an hour later, when the session is re-adopted.
	rig.clock.advance(time.Hour)
	lines := []session.Line{{Events: []session.Event{
		callStart("ask", "AskUserQuestion"), callInput("ask", "AskUserQuestion", questionInput),
		questionRequest("req-1", "ask"),
	}}}
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "waiting"}, lines)
	rig.answered(sess, "req-1")
	rig.feed(t, sess, callResult("ask"), turnDone())

	end := rig.onlyTurnEnd(t)
	requireBlocked(t, end, 0)
	requireLongest(t, end, store.BlockingCall{
		ToolUseID: "ask",
		Tool:      "AskUserQuestion",
		Label:     questionInput,
		Start:     start,
		Seconds:   0,
		End:       "succeeded",
	})
}

func TestTurnBlockingStoredReadsSinceTurnEnd(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	const id = "blocking-stored"
	addSessions(t, st, id)
	at := func(seconds int64) time.Time { return time.Unix(seconds, 0) }
	apply := func(seconds int64, ops ...store.EngineOp) {
		t.Helper()
		if err := st.ApplyEngine(t.Context(), ops, at(seconds)); err != nil {
			t.Fatalf("apply events at %d: %v", seconds, err)
		}
	}
	// A call stored before the newest turn end is not part of the running turn. The subagent's block, the text, the refused
	// request and the events of the running turn's calls are read as the replay reads them.
	apply(100, store.EngineBlock{ID: id, Kind: "tool_call", ToolUseID: "earlier", Name: "Bash"})
	apply(200, store.EngineTurnEnded{ID: id})
	apply(
		300,
		store.EngineBlock{ID: id, Kind: "tool_call", ToolUseID: "open", Name: "Bash"},
		store.EngineBlock{
			ID:              id,
			Kind:            "tool_call",
			ToolUseID:       "sub",
			Name:            "Bash",
			ParentToolUseID: "open",
		},
		store.EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "working"},
		store.EngineRequest{ID: id, Kind: "question", RequestID: "req-1", ToolUseID: "open"},
		store.EngineRequest{
			ID:        id,
			Kind:      "permission",
			RequestID: "req-refused",
			ToolUseID: "open",
			Refused:   true,
		},
		store.EngineCallLong{
			ID:        id,
			ToolUseID: "open",
			Tool:      "Bash",
			Label:     "make check",
			Start:     at(300),
		},
	)

	got, err := st.StoredBlocking(t.Context(), id)
	if err != nil {
		t.Fatalf("StoredBlocking: %v", err)
	}
	if len(got.Calls) != 1 || got.Calls[0].ToolUseID != "open" || !got.Calls[0].At.Equal(at(300)) {
		t.Fatalf("calls = %+v, want only the running turn's open call at 300", got.Calls)
	}
	if len(got.Requests) != 1 || got.Requests[0].RequestID != "req-1" ||
		got.Requests[0].ToolUseID != "open" ||
		!got.Requests[0].At.Equal(at(300)) {
		t.Fatalf("requests = %+v, want only the unrefused request req-1 at 300", got.Requests)
	}
	if len(got.Long) != 1 || got.Long[0] != "open" {
		t.Fatalf("long calls = %v, want [open]", got.Long)
	}
}
