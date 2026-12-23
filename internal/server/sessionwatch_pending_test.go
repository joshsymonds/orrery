package server_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The waits labels a card carries, as PendingEvent.waits names them.
const (
	cardFree  = "free"
	cardSpeak = "speak"
)

// The card tests' step, which eventEngine calls and which ends, and the id of the event of its end.
const (
	cardStep      = "step-card"
	cardStepEvent = "step:step-card"
)

// cardBrief is the brief of cardStep's end.
const cardBrief = "Return: First line...\nNot shown: return (22 bytes)\nReason: checks passed\n" +
	"More: step_result id step-card"

// addCardEvents writes eventEngine and the step cardStep, which eventEngine calls and which ends with two lines of
// result.
func addCardEvents(t *testing.T, s *store.Store) {
	t.Helper()
	addEngine(t, s)
	applyEngineOps(t, s,
		store.StepAdd{
			ID: cardStep, Agent: "implementer", Prompt: "do it", Caller: store.Caller{Session: eventEngine},
		},
		store.StepReturn{ID: cardStep, Result: "First line\nSecond line"},
		store.StepEnd{ID: cardStep, End: "done", Status: "passed", Reason: "checks passed"},
	)
}

// cardStepEnd is the card of cardStep's end, labeled waits.
func cardStepEnd(waits string) *orreryv1.PendingEvent {
	return &orreryv1.PendingEvent{
		Id:     cardStepEvent,
		Kind:   "step_end",
		Step:   cardStep,
		Agent:  "implementer",
		End:    "done",
		Status: "passed",
		Brief:  cardBrief,
		Waits:  waits,
	}
}

// wantPendingEvents fails the test unless the state of msg lists the pending events want, in order.
func wantPendingEvents(t *testing.T, msg *orreryv1.SessionsWatchConversationResponse, want ...*orreryv1.PendingEvent) {
	t.Helper()
	got := msg.GetState().GetPending()
	if len(got) != len(want) {
		t.Fatalf("pending events: got %v, want %v", got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("pending event %d: got %v, want %v", i, got[i], want[i])
		}
	}
}

// TestSessionWatchStepEventCardCarriesStepEnd serves the conversation of eventEngine, which called a step. Its first
// delta lists the step's end with the card fields, labeled free, and holds no second line of the step's result.
func TestSessionWatchStepEventCardCarriesStepEnd(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addCardEvents(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	msg := openSessionStream(t, client, sessionReq(eventEngine, 0, 0)).next(t)
	wantPendingEvents(t, msg, cardStepEnd(cardFree))
	if text := prototext.Format(msg); strings.Contains(text, "Second line") {
		t.Fatalf("the state holds the second line of the result:\n%s", text)
	}
}

// TestSessionWatchStepEventCardWaitsSpeakAfterOwnerInterrupt records an owner interrupt on eventEngine, which the
// pending event then labels speak, and an owner prompt after it, which labels it free again.
func TestSessionWatchStepEventCardWaitsSpeakAfterOwnerInterrupt(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addCardEvents(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), s, nil, 0))
	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantPendingEvents(t, stream.next(t), cardStepEnd(cardFree))

	applyEngineOps(t, s, store.EngineInterrupt{ID: eventEngine, Turning: false})
	wantPendingEvents(t, stream.nextDelta(t), cardStepEnd(cardSpeak))

	applyEngineOps(t, s, store.EnginePrompt{
		ID: eventEngine, Text: "carry on", Sender: store.PromptSenderOwner,
	})
	wantPendingEvents(t, stream.nextDelta(t), cardStepEnd(cardFree))
}

// TestSessionWatchStepEventCardDeliveredEventLeavesThePending marks the step's end delivered to eventEngine, as the
// deliverer does. The mark sends a delta whose pending list is empty.
func TestSessionWatchStepEventCardDeliveredEventLeavesThePending(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addCardEvents(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), s, nil, 0))
	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantPendingEvents(t, stream.next(t), cardStepEnd(cardFree))

	if err := s.MarkCallerEvent(t.Context(), cardStepEvent, eventEngine, time.Unix(eventAt, 0)); err != nil {
		t.Fatalf("MarkCallerEvent step end: %v", err)
	}
	wantPendingEvents(t, stream.nextDelta(t))
}
