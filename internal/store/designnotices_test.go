package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// designNoticeDesign is the design the design notice tests are about, made in designEventSession.
const designNoticeDesign = "design-one"

// seedDesignNoticeStore returns a migrated store with the working conversation of designNoticeDesign: a sessions row
// for designEventSession and a design made in it.
func seedDesignNoticeStore(t *testing.T) (*Store, string) {
	t.Helper()
	s, path := openDesignLogStore(t)
	addDesignSession(t, s, designEventSession)
	createDesignOne(t, s, designEventSession)
	return s, path
}

// askDesignNoticeQuestion logs question seq of designNoticeDesign as asked at designLogStart+seq, so its engine_design
// event lands in the working conversation.
func askDesignNoticeQuestion(t *testing.T, s *Store, seq int64) {
	t.Helper()
	if err := s.AppendDesignLog(t.Context(), DesignLogLine{
		Design: designNoticeDesign, At: designLogStart + seq, Maker: LogMakerOwner, What: "asked",
		IDs: []string{fmt.Sprintf("Q%d", seq)}, Words: "Which store?",
	}); err != nil {
		t.Fatalf("AppendDesignLog asked Q%d: %v", seq, err)
	}
}

// TestDesignNoticePassStoreTellsEachKeyOnce checks that a design notice key is listed once it is marked told, that
// marking it again keeps one row, and that the keys come back in key order.
func TestDesignNoticePassStoreTellsEachKeyOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openDesignLogStore(t)
	question := DesignNoticeKey{Design: designNoticeDesign, DesignQuestion: "Q1"}
	contract := DesignNoticeKey{Design: designNoticeDesign, DesignContract: "contract-one"}

	told, err := s.DesignNoticesTold(ctx)
	if err != nil {
		t.Fatalf("DesignNoticesTold: %v", err)
	}
	if len(told) != 0 {
		t.Fatalf("told before any mark = %v, want none", told)
	}
	for _, key := range []DesignNoticeKey{contract, question, question} {
		if err = s.MarkDesignNoticeTold(ctx, key, time.Unix(designLogStart, 0)); err != nil {
			t.Fatalf("MarkDesignNoticeTold %+v: %v", key, err)
		}
	}

	told, err = s.DesignNoticesTold(ctx)
	if err != nil {
		t.Fatalf("DesignNoticesTold: %v", err)
	}
	if want := []DesignNoticeKey{question, contract}; !reflect.DeepEqual(told, want) {
		t.Fatalf("told = %v, want %v", told, want)
	}
}

// TestDesignNoticePassStoreQuestionMessageIsAskedEvent checks that DesignQuestionMessage returns the seq of the
// engine_design event that logged each question as asked, and 0 for a question nobody asked.
func TestDesignNoticePassStoreQuestionMessageIsAskedEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := seedDesignNoticeStore(t)
	askDesignNoticeQuestion(t, s, 1)
	if err := s.AppendDesignLog(ctx, DesignLogLine{
		Design: designNoticeDesign, At: designLogStart + 5, Maker: LogMakerOwner, What: "answered",
		IDs: []string{"Q1"}, Words: "Keep the scout",
	}); err != nil {
		t.Fatalf("AppendDesignLog answered: %v", err)
	}
	askDesignNoticeQuestion(t, s, 2)

	events := designTranscriptEvents(t, path, designEventSession)
	if len(events) != 3 {
		t.Fatalf("engine_design events = %d, want 3: asked Q1, answered Q1, asked Q2", len(events))
	}
	if got, want := mustQuestionMessage(t, s, 1), events[0].Seq; got != want {
		t.Fatalf("message of Q1 = %d, want the asked event %d", got, want)
	}
	if got, want := mustQuestionMessage(t, s, 2), events[2].Seq; got != want {
		t.Fatalf("message of Q2 = %d, want the asked event %d", got, want)
	}
	if got := mustQuestionMessage(t, s, 3); got != 0 {
		t.Fatalf("message of Q3 = %d, want 0: nobody asked it", got)
	}
}

// TestDesignNoticePassStoreMessageIsZeroWithoutConversation checks that a message is 0 when its design names no working
// conversation with a sessions row, and when no design has the id.
func TestDesignNoticePassStoreMessageIsZeroWithoutConversation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openDesignLogStore(t)
	if err := s.CreateDesign(ctx, Design{
		ID: "design-orphan", Title: "Orphan", Conversation: "session-gone", Created: designLogTime(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	if err := s.AppendDesignLog(ctx, DesignLogLine{
		Design: "design-orphan", At: designLogStart, Maker: LogMakerOwner, What: "asked", IDs: []string{"Q1"},
		Words: "Which store?",
	}); err != nil {
		t.Fatalf("AppendDesignLog: %v", err)
	}

	if got := mustQuestionMessage(t, s, 1); got != 0 {
		t.Fatalf("question message with no sessions row = %d, want 0", got)
	}
	got, err := s.DesignContractMessage(ctx, "design-missing", "contract-one")
	if err != nil || got != 0 {
		t.Fatalf("contract message of a missing design = %d, %v; want 0, nil", got, err)
	}
}

// TestDesignNoticePassStoreContractMessageIsNewestWritingCall checks that DesignContractMessage returns the seq of the
// newest tool call that writes the contract, and skips calls that write another contract, calls that are not contract
// tools, and results.
func TestDesignNoticePassStoreContractMessageIsNewestWritingCall(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := seedDesignNoticeStore(t)
	at := time.Unix(designLogStart, 0)
	ops := []EngineOp{
		EngineBlock{ID: designEventSession, Kind: "tool_call", ToolUseID: "t1",
			Name: "mcp__orrery__contract_propose", Input: `{"id":"contract-one"}`},
		EngineBlock{ID: designEventSession, Kind: "tool_call", ToolUseID: "t2",
			Name: "mcp__orrery__contract_propose", Input: `{"id":"contract-two"}`},
		EngineBlock{ID: designEventSession, Kind: "tool_call", ToolUseID: "t3",
			Name: "mcp__orrery__other_tool", Input: `{"id":"contract-two"}`},
		EngineBlock{ID: designEventSession, Kind: "tool_result", ToolUseID: "t1",
			Name: "mcp__orrery__contract_propose", Input: `{"id":"contract-one"}`},
		EngineBlock{ID: designEventSession, Kind: "tool_call", ToolUseID: "t4",
			Name: "mcp__orrery__contract_revise", Input: `{"id":"contract-one"}`},
	}
	if err := s.ApplyEngine(ctx, ops, at); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	blocks := engineBlockSeqs(t, path, designEventSession)
	if len(blocks) != len(ops) {
		t.Fatalf("engine_block events = %d, want %d", len(blocks), len(ops))
	}

	if got, want := mustContractMessage(t, s, "contract-one"), blocks[4]; got != want {
		t.Fatalf("message of contract-one = %d, want its revision %d", got, want)
	}
	if got, want := mustContractMessage(t, s, "contract-two"), blocks[1]; got != want {
		t.Fatalf("message of contract-two = %d, want its proposal %d", got, want)
	}
	if got := mustContractMessage(t, s, "contract-three"); got != 0 {
		t.Fatalf("message of contract-three = %d, want 0: nothing wrote it", got)
	}
}

// TestDesignNoticePassStoreShippedEpicPhase checks which epic phases ShippedEpicPhase reports as shipped.
func TestDesignNoticePassStoreShippedEpicPhase(t *testing.T) {
	t.Parallel()
	shipped := map[string]bool{
		"released": true, "done": true, "closed_shipped": true,
		"accepted": false, "held": false, "closed_abandoned": false, "": false,
	}
	for phase, want := range shipped {
		if got := ShippedEpicPhase(phase); got != want {
			t.Fatalf("ShippedEpicPhase(%q) = %t, want %t", phase, got, want)
		}
	}
}

// mustQuestionMessage returns DesignQuestionMessage of question seq of designNoticeDesign, failing the test on error.
func mustQuestionMessage(t *testing.T, s *Store, seq int64) int64 {
	t.Helper()
	message, err := s.DesignQuestionMessage(t.Context(), designNoticeDesign, seq)
	if err != nil {
		t.Fatalf("DesignQuestionMessage Q%d: %v", seq, err)
	}
	return message
}

// mustContractMessage returns DesignContractMessage of contract of designNoticeDesign, failing the test on error.
func mustContractMessage(t *testing.T, s *Store, contract string) int64 {
	t.Helper()
	message, err := s.DesignContractMessage(t.Context(), designNoticeDesign, contract)
	if err != nil {
		t.Fatalf("DesignContractMessage %s: %v", contract, err)
	}
	return message
}

// engineBlockSeqs returns the seqs of the engine_block events of session, oldest first, read through the Reader of path.
func engineBlockSeqs(t *testing.T, path, session string) []int64 {
	t.Helper()
	history, err := NewReader(path).EngineHistory(t.Context(), session, 0, 1000)
	if err != nil {
		t.Fatalf("EngineHistory of %s: %v", session, err)
	}
	var seqs []int64
	for _, event := range history.Events {
		if event.Kind == EventEngineBlock {
			seqs = append(seqs, event.Seq)
		}
	}
	return seqs
}
