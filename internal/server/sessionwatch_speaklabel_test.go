package server_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The step whose end is the caller event the speak-label tests leave owed to their session, and the event's id.
const (
	speakStep  = "step-speak"
	speakEvent = "step:step-speak"
)

// speakSession is the id the speak-label tests start their session with, so the notice sink can tell the session's
// notices from any other notice.
const speakSession = "5e1f0a9c2b7d4e6f8a3c1b0d9e7f2a4c"

// speakBrief is the brief of speakStep's end.
const speakBrief = "Return: First line...\nNot shown: return (22 bytes)\nReason: checks passed\n" +
	"More: step_result id step-speak"

// speakPending is the one pending event of the speak-label tests, labeled waits.
func speakPending(waits string) *orreryv1.PendingEvent {
	return &orreryv1.PendingEvent{
		Id:     speakEvent,
		Kind:   "step_end",
		Step:   speakStep,
		Agent:  "implementer",
		End:    "done",
		Status: "passed",
		Brief:  speakBrief,
		Waits:  waits,
	}
}

// addSpeakStepEnd writes speakStep, called by session, with its return and its end, so its end is owed to session.
func addSpeakStepEnd(t *testing.T, s *store.Store, session string) {
	t.Helper()
	applyEngineOps(t, s,
		store.StepAdd{
			ID: speakStep, Agent: "implementer", Prompt: "do it", Caller: store.Caller{Session: session},
		},
		store.StepReturn{ID: speakStep, Result: "First line\nSecond line"},
		store.StepEnd{ID: speakStep, End: "done", Status: "passed", Reason: "checks passed"},
	)
}

// speakFixedClock is the clock the speak-label tests give the writer and the manager, so every stored time is known.
func speakFixedClock() time.Time { return time.Unix(eventAt, 0) }

// speakNotices is the NoticeSink of the speak-label tests. Its Notify closes done once, on the first done notice of
// speakSession. The manager sends a turn's end only after the writer has committed it, so the close means the store
// holds the first turn's end. Changed and Seen do nothing.
type speakNotices struct {
	once sync.Once
	done chan struct{}
}

// Notify closes done on the first done notice of speakSession.
func (n *speakNotices) Notify(_ context.Context, notice enginehost.Notice) {
	if notice.Session == speakSession && notice.State == "done" {
		n.once.Do(func() { close(n.done) })
	}
}

// Changed does nothing.
func (n *speakNotices) Changed(_ context.Context, _ string) {}

// Seen does nothing.
func (n *speakNotices) Seen(_ context.Context, _ string, _ time.Time) {}

// TestSpeakLabelOwnerSayEndsWaitsSpeak runs one headless session on the fake claude, owes it a caller event, and has
// the owner interrupt it and then Say to it through the manager that writes the store the session stream reads. The
// stream labels the pending event speak after the interrupt, and free again after the owner's Say.
//
// The test's only waits are the first turn's done notice and the stream's messages. Only a Manager with a live session
// under orrery holder reaches the production Manager.Say, so the test costs one orrery build per package run, shared
// through TestMain, and one fake-Claude session.
func TestSpeakLabelOwnerSayEndsWaitsSpeak(t *testing.T) {
	r := startWaitsRun(t, "start")
	r.waitFirstTurnEnd(t)
	addSpeakStepEnd(t, r.s, speakSession)
	stream := r.openStream(t)
	wantPendingEvents(t, stream.next(t), speakPending(cardFree))

	if _, err := r.m.OwnerInterrupt(t.Context(), speakSession); err != nil {
		t.Fatalf("OwnerInterrupt: %v", err)
	}
	wantPendingEvents(t, stream.nextDelta(t), speakPending(cardSpeak))

	say := enginehost.SayRequest{ID: speakSession, Text: "owner words", PromptID: "p-owner"}
	if err := r.m.Say(t.Context(), say); err != nil {
		t.Fatalf("Say: %v", err)
	}
	wantPendingEvents(t, stream.nextDelta(t), speakPending(cardFree))
}
