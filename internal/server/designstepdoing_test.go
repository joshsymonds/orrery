package server_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// doingLater is the unix second the doing tests write their doing lines at, a second after the store's own start.
// It comes from the store's own clock, so no test reads the wall clock.
const doingLater int64 = 1_700_000_501

// seedDoingStep stores the running research step id on design in st, as seedStepEndsStep does, with no end.
func seedDoingStep(t *testing.T, st *store.Store, design, id string) {
	t.Helper()
	seedStepEndsStep(t, st, design, stepEndsStep{id: id, kind: store.StepResearch})
}

// setDoing writes doing as the doing line of the step id, at the second doingLater.
func setDoing(t *testing.T, st *store.Store, id, doing string) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.DesignStepDoing{Step: id, Doing: doing},
	}, time.Unix(doingLater, 0)); err != nil {
		t.Fatalf("ApplyEngine doing %s: %v", id, err)
	}
}

// TestDesignStepDoingGetServesRunningStepsDoing checks that Designs.Get serves the doing line of a running design step
// as its DesignStep's doing, with the step still running.
func TestDesignStepDoingGetServesRunningStepsDoing(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design, step = "synthetic-doing-running", "step-doing-running"
	seedStepEndsDesign(t, st, design)
	seedDoingStep(t, st, design, step)
	setDoing(t, st, step, "Read push/send.go")

	got := stepEndsStepOf(t, st, path, design)
	if got.GetDoing() != "Read push/send.go" || got.GetEnded() != 0 || got.GetStatus() != "running" {
		t.Fatalf("step = %v, want the running step's doing %q and no end", got, "Read push/send.go")
	}
}

// TestDesignStepDoingGetServesNoDoingBeforeAToolCall checks that a running design step that has run no tool call yet
// serves no doing line, and that the line it serves once its first tool call writes one, so the empty line is the
// step's own and not a line the stage never serves.
func TestDesignStepDoingGetServesNoDoingBeforeAToolCall(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design, step = "synthetic-doing-none", "step-doing-none"
	seedStepEndsDesign(t, st, design)
	seedDoingStep(t, st, design, step)

	if got := stepEndsStepOf(t, st, path, design); got.GetDoing() != "" {
		t.Fatalf("doing = %q, want none before a tool call", got.GetDoing())
	}
	setDoing(t, st, step, "Read push/send.go")
	if got := stepEndsStepOf(t, st, path, design); got.GetDoing() != "Read push/send.go" {
		t.Fatalf("doing = %q, want %q once the first tool call writes it", got.GetDoing(), "Read push/send.go")
	}
}

// TestDesignStepDoingGetServesNoDoingOnceEnded checks that an ended design step serves no doing line, even one its row
// still holds, since the stage serves a doing line only while its step runs.
func TestDesignStepDoingGetServesNoDoingOnceEnded(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	const design, step = "synthetic-doing-ended", "step-doing-ended"
	seedStepEndsDesign(t, st, design)
	seedDoingStep(t, st, design, step)
	setDoing(t, st, step, "Grep func Send")
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepEnd{ID: step, End: "done", Status: "done", Reason: "returned"},
	}, time.Unix(stepEndsEnd, 0)); err != nil {
		t.Fatalf("ApplyEngine end %s: %v", step, err)
	}

	got := stepEndsStepOf(t, st, path, design)
	if got.GetDoing() != "" || got.GetStatus() != "done" {
		t.Fatalf("step = %v, want status done and no doing line once ended", got)
	}
}

// doingStepRow is the background row of the running design step id of design-activity, with activity as its activity
// and the words and start activityStepRow gives.
func doingStepRow(id, words, activity string, started int64) *orreryv1.BackgroundTask {
	row := activityStepRow(id, words, started)
	row.Activity = activity
	return row
}

// TestDesignStepDoingStreamRowCarriesActivity checks that the conversation's design-step row carries the step's doing
// line as its activity, and that each later tool call's doing line replaces it on the stream the next time the change
// feed wakes it. The row has no activity before the step's first tool call.
func TestDesignStepDoingStreamRowCarriesActivity(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	seedActivity(t, s)
	at := int64(eventAt)
	clock := newBgClock(at + 5)
	feed := &activityFeed{calls: make(chan *activityCall, 1)}
	stream := openSessionStream(t, activityWatchClient(t, path, clock, feed), sessionReq(eventEngine, 0, 0))
	call := <-feed.calls

	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        2,
		Reset_:     true,
		State: &orreryv1.ConversationState{
			Session: engineSession("idle"),
			Background: []*orreryv1.BackgroundTask{
				doingStepRow("step-research", "Does the cache hold entries?", "", at),
				bgAgentRow("running", "", at+1, 0),
				activityStepRow("step-discovery", "discovery · Find the gaps", at+2),
				activityStepRow("step-reproduce", "go test ./internal/cache", at+3),
			},
		},
	})

	clock.set(at + 6)
	bgApplyAt(t, s, at+6, store.DesignStepDoing{Step: "step-research", Doing: "Read push/send.go"})
	call.msgs <- &enginev1.ChangesWatchResponse{Seq: 3, Sessions: []string{eventEngine}}
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        2,
		State: &orreryv1.ConversationState{
			Session: engineSession("idle"),
			Background: []*orreryv1.BackgroundTask{
				doingStepRow("step-research", "Does the cache hold entries?", "Read push/send.go", at),
				bgAgentRow("running", "", at+1, 0),
				activityStepRow("step-discovery", "discovery · Find the gaps", at+2),
				activityStepRow("step-reproduce", "go test ./internal/cache", at+3),
			},
		},
	})

	clock.set(at + 7)
	bgApplyAt(t, s, at+7, store.DesignStepDoing{Step: "step-research", Doing: "Grep func Send"})
	call.msgs <- &enginev1.ChangesWatchResponse{Seq: 4, Sessions: []string{eventEngine}}
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        2,
		State: &orreryv1.ConversationState{
			Session: engineSession("idle"),
			Background: []*orreryv1.BackgroundTask{
				doingStepRow("step-research", "Does the cache hold entries?", "Grep func Send", at),
				bgAgentRow("running", "", at+1, 0),
				activityStepRow("step-discovery", "discovery · Find the gaps", at+2),
				activityStepRow("step-reproduce", "go test ./internal/cache", at+3),
			},
		},
	})
}

// TestDesignStepDoingFeedNamesTheDesignConversation checks that a write of a running design step's doing line names the
// design's working conversation on the session feed, the session its conversation stream follows, and nothing else, so
// the stream wakes on the write and re-reads the step.
func TestDesignStepDoingFeedNamesTheDesignConversation(t *testing.T) {
	t.Parallel()
	st, _ := openContractStore(t)
	const design, step = "synthetic-doing-feed", "step-doing-feed"
	seedStepEndsDesign(t, st, design)
	seedDoingStep(t, st, design, step)
	var named [][]string
	st.OnSessionEvents(func(_ int64, sessions []string) { named = append(named, sessions) })

	setDoing(t, st, step, "Read push/send.go")
	if len(named) != 1 || !slices.Equal(named[0], []string{designSession}) {
		t.Fatalf("sessions named by the doing write = %v, want [%s] once", named, designSession)
	}
}
