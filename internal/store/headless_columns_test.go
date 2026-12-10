package store

import (
	"context"
	"testing"
	"time"
)

// headlessT0 is the time of the first write of the headless column tests, in unix seconds.
const headlessT0 = 1_700_000_000

// headlessSession is the engine session the column tests write, and the one headlessColumnsOf reads.
const headlessSession = "e1"

// headlessColumns holds the four sessions columns that carry the headless listing's values.
type headlessColumns struct {
	LatestReply     string
	NewestReplyAt   int64
	FirstPromptText string
	LatestRequestID string
}

// headlessColumnsOf returns the four columns of headlessSession's row.
func headlessColumnsOf(t *testing.T, s *Store) headlessColumns {
	t.Helper()
	row := engineRowOf(t, s, headlessSession)
	return headlessColumns{
		LatestReply: row.LatestReply, NewestReplyAt: row.NewestReplyAt,
		FirstPromptText: row.FirstPromptText, LatestRequestID: row.LatestRequestID,
	}
}

// applyHeadless applies ops at now and fails the test on an error.
func applyHeadless(t *testing.T, s *Store, now time.Time, ops ...EngineOp) {
	t.Helper()
	if err := s.ApplyEngine(context.Background(), ops, now); err != nil {
		t.Fatalf("ApplyEngine at %d: %v", now.Unix(), err)
	}
}

func TestHeadlessColumnsWrittenByApplyEngine(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	t0 := time.Unix(headlessT0, 0)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	const id = "e1"

	applyHeadless(t, s, t0, EngineAdd{ID: id, Dir: "/a", State: "working"})
	if got, want := headlessColumnsOf(t, s), (headlessColumns{}); got != want {
		t.Fatalf("columns of a new session: got %+v, want %+v", got, want)
	}

	applyHeadless(t, s, t0,
		EnginePrompt{ID: id, Text: "first prompt"},
		EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "reply one"},
		EngineRequest{ID: id, Kind: "permission", RequestID: "r1", ToolName: "Bash"},
	)
	want := headlessColumns{LatestReply: "reply one", NewestReplyAt: headlessT0,
		FirstPromptText: "first prompt", LatestRequestID: "r1"}
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns after the first writes: got %+v, want %+v", got, want)
	}

	// A second prompt leaves the first prompt, and a later reply and request replace the latest reply and request.
	applyHeadless(t, s, t1,
		EnginePrompt{ID: id, Text: "second prompt"},
		EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "reply two"},
		EngineRequest{ID: id, Kind: "permission", RequestID: "r2", ToolName: "Bash"},
	)
	want = headlessColumns{LatestReply: "reply two", NewestReplyAt: t1.Unix(),
		FirstPromptText: "first prompt", LatestRequestID: "r2"}
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns after the second writes: got %+v, want %+v", got, want)
	}

	applyHeadless(t, s, t2, EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "reply three"})
	want = headlessColumns{LatestReply: "reply three", NewestReplyAt: t2.Unix(),
		FirstPromptText: "first prompt", LatestRequestID: "r2"}
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns after the third reply: got %+v, want %+v", got, want)
	}

	// A request written at an earlier time than the newest reply takes the request id, and the newest reply time stays.
	applyHeadless(t, s, t1, EngineRequest{ID: id, Kind: "permission", RequestID: "r3", ToolName: "Bash"})
	want = headlessColumns{LatestReply: "reply three", NewestReplyAt: t2.Unix(),
		FirstPromptText: "first prompt", LatestRequestID: "r3"}
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns after a request earlier than the newest reply: got %+v, want %+v", got, want)
	}
}

func TestHeadlessColumnsWrittenIgnoreSubagentUserAndRefusedWrites(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	t0 := time.Unix(headlessT0, 0)
	later := t0.Add(2 * time.Minute)
	const id = "e1"

	applyHeadless(t, s, t0,
		EngineAdd{ID: id, Dir: "/a", State: "working"},
		EnginePrompt{ID: id, Text: "first prompt"},
		EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "reply"},
		EngineRequest{ID: id, Kind: "permission", RequestID: "r1", ToolName: "Bash"},
	)
	before := headlessColumnsOf(t, s)
	wantBefore := headlessColumns{LatestReply: "reply", NewestReplyAt: headlessT0,
		FirstPromptText: "first prompt", LatestRequestID: "r1"}
	if before != wantBefore {
		t.Fatalf("columns before the ignored writes: got %+v, want %+v", before, wantBefore)
	}

	// Each write below is later than the newest reply, so a write that moved the columns would show it.
	applyHeadless(t, s, later,
		EngineBlock{ID: id, Kind: "text", Role: "assistant", ParentToolUseID: "toolu_sub", Text: "subagent reply"},
		EngineBlock{ID: id, Kind: "text", Role: "user", Text: "user text"},
		EngineBlock{ID: id, Kind: "thinking", Role: "assistant", Text: "thinking"},
		EngineRequest{ID: id, Kind: "permission", RequestID: "r-refused", ToolName: "Bash", Refused: true},
	)
	if got := headlessColumnsOf(t, s); got != before {
		t.Fatalf("columns after subagent, user and refused writes: got %+v, want %+v", got, before)
	}
}

func TestHeadlessColumnsWrittenKeptAfterEventPrune(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	t0 := time.Unix(headlessT0, 0)
	const id = "e1"

	applyHeadless(t, s, t0,
		EngineAdd{ID: id, Dir: "/a", State: "working"},
		EnginePrompt{ID: id, Text: "first prompt"},
		EngineBlock{ID: id, Kind: "text", Role: "assistant", Text: "reply"},
		EngineRequest{ID: id, Kind: "permission", RequestID: "r1", ToolName: "Bash"},
	)
	want := headlessColumns{LatestReply: "reply", NewestReplyAt: headlessT0,
		FirstPromptText: "first prompt", LatestRequestID: "r1"}

	// A write at the retention edge keeps the session, and its events at t0 fall out of the retention window.
	applyHeadless(t, s, t0.Add(EventRetention), EngineSet{ID: id, Changes: EngineChanges{Seen: strOf("later")}})
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns before the prune: got %+v, want %+v", got, want)
	}
	if n := eventsAt(t, s, id, t0.Unix()); n == 0 {
		t.Fatalf("session %s has no event at t0 before the prune, so the prune removes nothing", id)
	}

	ctx := context.Background()
	if err := s.SyncServer(ctx, "", "-L a", nil, t0.Add(EventRetention+time.Hour)); err != nil {
		t.Fatalf("SyncServer: %v", err)
	}
	if err := s.Prune(ctx, t0.Add(EventRetention+time.Hour)); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if n := eventsAt(t, s, id, t0.Unix()); n != 0 {
		t.Fatalf("session %s has %d events at t0 after the prune, want 0", id, n)
	}
	if got := headlessColumnsOf(t, s); got != want {
		t.Fatalf("columns after the prune: got %+v, want %+v", got, want)
	}
}

// eventsAt counts the events of session id at the unix second at.
func eventsAt(t *testing.T, s *Store, id string, at int64) int {
	t.Helper()
	n := 0
	for _, event := range eventsOf(t, s) {
		if event.SessionID == id && event.At == at {
			n++
		}
	}
	return n
}
