package enginehost

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestPendingWorkHoldsCallerEndDirectorReceivesEndAsPrompt checks that a headless Director caller receives the end of
// its step through the pass as a prompt whose id is the step's event, once, and that the event is marked under it.
func TestPendingWorkHoldsCallerEndDirectorReceivesEndAsPrompt(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	addCallerEngineRow(t, s, "director")
	endCallerStep(t, s, store.StepAdd{
		ID: callerStepID, Agent: "implementer", Prompt: "do it", Caller: store.EpicCaller{Session: "director"},
	}, "all green")
	log := &deliveryLog{}
	pass := stepEndPass(deliverSender(t, s, log.deliver), s)

	passStep(t, pass)
	want := []DeliverRequest{{ID: "director", Text: wantStepEndBlock("all green"), PromptID: callerStepEvent}}
	if !reflect.DeepEqual(log.requests, want) {
		t.Fatalf("deliveries = %+v, want %+v", log.requests, want)
	}
	if !eventMarked(t, s, "director") {
		t.Fatalf("step end not marked under the Director after its delivery")
	}
	passStep(t, pass)
	if len(log.requests) != 1 {
		t.Fatalf("deliveries after a later pass = %d, want the one delivery", len(log.requests))
	}
}

// TestPendingWorkHoldsCallerEndPaneReceivesEndAsKeys checks that a pane caller receives the end of its step through the
// pass as the keys of its block, sent to the pane it named, and that the event is marked once the keys are sent.
func TestPendingWorkHoldsCallerEndPaneReceivesEndAsKeys(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	const server, pane = "-S /tmp/tmux-1000/orrery", "%7"
	if err := s.SyncPane(t.Context(), server, store.Pane{ID: "orrery-1", Pane: pane}, fixedClock()); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	endCallerStep(t, s, store.StepAdd{
		ID: callerStepID, Agent: "implementer", Prompt: "do it", Caller: store.EpicCaller{Server: server, Pane: pane},
	}, "all green")
	var woken []string
	sender := NewCallerSender(CallerSenderConfig{
		Deliver: func(context.Context, DeliverRequest) error {
			t.Error("a pane caller received a headless delivery")
			return nil
		},
		WakePane: func(_ context.Context, _, gotServer, gotPane, text string) (bool, error) {
			if gotServer != server || gotPane != pane {
				t.Errorf("WakePane to %q %q, want %q %q", gotServer, gotPane, server, pane)
			}
			woken = append(woken, text)
			return true, nil
		},
		Store: s,
		Now:   fixedClock,
	})
	pass := stepEndPass(sender, s)

	passStep(t, pass)
	if len(woken) != 1 || woken[0] != wantStepEndBlock("all green") {
		t.Fatalf("keys sent to the pane = %q, want the step end block once", woken)
	}
	if !eventMarked(t, s, "orrery-1") {
		t.Fatalf("step end not marked under the pane after its keys were sent")
	}
	passStep(t, pass)
	if len(woken) != 1 {
		t.Fatalf("keys sent after a later pass = %d, want the one send", len(woken))
	}
}

// TestPendingWorkHoldsCallerEndStepCallerReceivesPrompt checks that a step caller receives the end of its step through
// the pass as a prompt of the step it started, whose id is the step's event, and that the event is marked once it is
// sent.
func TestPendingWorkHoldsCallerEndStepCallerReceivesPrompt(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	stepCaller := store.EngineAdd{ID: "step-caller", Dir: t.TempDir(), State: "working", Kind: store.KindStep}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{stepCaller}, fixedClock()); err != nil {
		t.Fatalf("ApplyEngine add step caller: %v", err)
	}
	endCallerStep(t, s, store.StepAdd{
		ID: callerStepID, Agent: "implementer", Prompt: "do it", Caller: store.EpicCaller{Session: "step-caller"},
	}, "all green")
	log := &deliveryLog{}
	sender := NewCallerSender(CallerSenderConfig{
		Deliver: func(context.Context, DeliverRequest) error {
			t.Error("a step caller received a headless delivery")
			return nil
		},
		DeliverStep: log.deliver,
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			t.Error("a step caller was woken as a pane")
			return false, nil
		},
		Store: s,
		Now:   fixedClock,
	})

	passStep(t, stepEndPass(sender, s))
	want := []DeliverRequest{{ID: "step-caller", Text: wantStepEndBlock("all green"), PromptID: callerStepEvent}}
	if !reflect.DeepEqual(log.requests, want) {
		t.Fatalf("step deliveries = %+v, want %+v", log.requests, want)
	}
	if !eventMarked(t, s, "step-caller") {
		t.Fatalf("step end not marked under the step caller after its prompt was sent")
	}
}

// TestPendingWorkHoldsCallerEndRefusedEndSentOnceAtLaterRound checks that an end whose step refuses it, because the
// step is busy or held, or because its gate runs, holds the end with no error and no mark, and that a later round
// sends it once: the rounds that follow the refusals send nothing more, and mark the event only on the round that
// sent it. Steps.DeliverChildEnd returns ErrSessionBusy for a step that is busy or held, and ErrStepGating for one
// whose gate runs.
func TestPendingWorkHoldsCallerEndRefusedEndSentOnceAtLaterRound(t *testing.T) {
	t.Parallel()
	for _, refusal := range []struct {
		name string
		err  error
	}{
		{name: "busy_or_held", err: ErrSessionBusy},
		{name: "gating", err: ErrStepGating},
	} {
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openStore(t)
			stepCaller := store.EngineAdd{ID: "step-caller", Dir: t.TempDir(), State: "working", Kind: store.KindStep}
			if err := s.ApplyEngine(t.Context(), []store.EngineOp{stepCaller}, fixedClock()); err != nil {
				t.Fatalf("ApplyEngine add step caller: %v", err)
			}
			endCallerStep(t, s, store.StepAdd{
				ID:     callerStepID,
				Agent:  "implementer",
				Prompt: "do it",
				Caller: store.EpicCaller{Session: "step-caller"},
			}, "all green")
			log := &deliveryLog{refusals: []error{refusal.err, refusal.err}}
			sender := NewCallerSender(CallerSenderConfig{
				Deliver: func(context.Context, DeliverRequest) error {
					t.Error("a step caller received a headless delivery")
					return nil
				},
				DeliverStep: log.deliver,
				WakePane: func(context.Context, string, string, string, string) (bool, error) {
					t.Error("a step caller was woken as a pane")
					return false, nil
				},
				Store: s,
				Now:   fixedClock,
			})
			pass := stepEndPass(sender, s)

			// The first two rounds find the step refusing the end: each holds it, with no error and no mark.
			for round := 1; round <= 2; round++ {
				passStep(t, pass)
				if eventMarked(t, s, "step-caller") {
					t.Fatalf("step end marked in round %d, while its step refused it", round)
				}
			}
			// The third round finds the step free, and sends the end once.
			passStep(t, pass)
			if !eventMarked(t, s, "step-caller") {
				t.Fatalf("step end not marked by the round that found its step free")
			}
			// Later rounds send nothing more.
			passStep(t, pass)
			passStep(t, pass)

			want := []DeliverRequest{
				{ID: "step-caller", Text: wantStepEndBlock("all green"), PromptID: callerStepEvent},
				{ID: "step-caller", Text: wantStepEndBlock("all green"), PromptID: callerStepEvent},
				{ID: "step-caller", Text: wantStepEndBlock("all green"), PromptID: callerStepEvent},
			}
			if !reflect.DeepEqual(log.requests, want) {
				t.Fatalf("step deliveries = %d, want the three attempts of the refused and the free rounds: %+v",
					len(log.requests), log.requests)
			}
		})
	}
}
