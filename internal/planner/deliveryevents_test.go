package planner

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryDeliveryStore is the real store, as the private ordinary delivery sees it: every epic is a Change of a
// delivery and every contract is a delivery agreement.
type ordinaryDeliveryStore struct {
	*store.Store
}

func (ordinaryDeliveryStore) OrdinaryDeliveryMember(context.Context, string) (bool, error) {
	return true, nil
}

func (ordinaryDeliveryStore) OrdinaryDeliveryAgreement(context.Context, string) (bool, error) {
	return true, nil
}

func ordinaryEventsOver(s *store.Store, sender *enginehost.CallerSender) *EpicCallerEvents {
	return NewEpicCallerEvents(EpicCallerEventsConfig{Store: ordinaryDeliveryStore{s}, Sender: sender})
}

func requireMarked(t *testing.T, s *store.Store, event, session string) {
	t.Helper()
	if marked, err := s.CallerEventMarked(t.Context(), event, session); err != nil || !marked {
		t.Fatalf("event %s of %s marked = %v, %v; want it finished", event, session, marked, err)
	}
}

func TestOrdinaryDeliveryShippedChangeFinishesItsPhaseEventUnprompted(t *testing.T) {
	t.Parallel()
	for _, c := range callerEpicEventCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
			plannedCallerEpic(t, s, "creator", c.plan)
			addCallerEngine(t, s, "creator", store.KindEngine)
			recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
			if err := c.reach(ctx, s); err != nil {
				t.Fatalf("reach %s: %v", c.name, err)
			}
			deliver := &fakeCallerDeliver{}
			passEpics(ctx, t, ordinaryEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))
			passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

			var want []enginehost.DeliverRequest
			if c.name != "release" && c.name != "end" {
				want = []enginehost.DeliverRequest{{ID: "creator", Text: c.block, PromptID: c.event}}
			}
			if !reflect.DeepEqual(deliver.delivered, want) {
				t.Fatalf("delivered = %+v, want %+v", deliver.delivered, want)
			}
			requireMarked(t, s, c.event, "creator")
		})
	}
}

func TestOrdinaryDeliveryGappedChangeStillPromptsItsSteerer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", store.PlannerTurnResult{Outcome: "wait"})
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	if err := s.EndEpic(ctx, runnerEpicID, store.PhaseStopped, "stopped it", nil, claimedAt()); err != nil {
		t.Fatalf("EndEpic stopped: %v", err)
	}
	deliver := &fakeCallerDeliver{}
	passEpics(ctx, t, ordinaryEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))
	event := store.EpicPhaseEvent(runnerEpicID, store.PhaseStopped)
	if len(deliver.delivered) != 1 || deliver.delivered[0].PromptID != event {
		t.Fatalf("delivered = %+v, want the stop event %s", deliver.delivered, event)
	}
}

func TestOrdinaryDeliveryOwnerAcceptFinishesUnpromptedAndOtherChangesStillReachTheWriter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	addCallerEngine(t, s, contractEventConversation, store.KindEngine)
	addCallerEngine(t, s, contractEventReader, store.KindEngine)
	proposeContractEvents(t, s)
	deliver := &fakeCallerDeliver{}
	pass := ordinaryEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t)))

	owner := store.ContractChange{Session: "", Words: "Accept the synthetic contract", At: contractEventAt + 100}
	if err := s.AcceptContract(ctx, contractEventID, owner); err != nil {
		t.Fatalf("AcceptContract by the owner: %v", err)
	}
	passEpics(ctx, t, pass)
	if len(deliver.delivered) != 0 {
		t.Fatalf("delivered after the owner's accept = %+v, want none", deliver.delivered)
	}
	requireMarked(t, s, store.ContractStateEvent(contractEventID, 2), contractEventConversation)

	aside := store.ContractChange{Session: contractEventReader, Words: "Set it aside", At: contractEventAt + 110}
	if err := s.SetAsideContract(ctx, contractEventID, aside); err != nil {
		t.Fatalf("SetAsideContract by another session: %v", err)
	}
	passEpics(ctx, t, pass)
	if len(deliver.delivered) != 1 || deliver.delivered[0].PromptID != store.ContractStateEvent(contractEventID, 3) {
		t.Fatalf("delivered after the set aside = %+v, want the set aside only", deliver.delivered)
	}
}

// A real release stop queues its park reason and its phase in one write.
func stoppedDelivery(t *testing.T) (*store.Store, store.SteererTell) {
	t.Helper()
	ctx, at := t.Context(), claimedAt()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", store.PlannerTurnResult{Outcome: "wait"})
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	if err := s.EndEpic(ctx, runnerEpicID, store.PhaseClean, "clean", nil, at); err != nil {
		t.Fatal(err)
	}
	if err := s.StartRelease(ctx, runnerEpicID, at); err != nil {
		t.Fatal(err)
	}
	run := store.NodeRun{Path: "release", ID: "id-release", Node: "release", Kind: "release", Attempt: 1}
	if err := s.StartNodes(ctx, runnerEpicID, []store.NodeRun{run}, nil, at); err != nil {
		t.Fatal(err)
	}
	if err := s.StopRelease(ctx, runnerEpicID, run.Path, 1, "failed on merged tree", at); err != nil {
		t.Fatal(err)
	}
	pending, err := s.UndeliveredTells(ctx)
	if err != nil || len(pending) != 1 || pending[0].Text != "failed on merged tree" {
		t.Fatalf("missing pending release reason: %+v, %v", pending, err)
	}
	return s, pending[0]
}

func TestOrdinaryDeliveryStoppedChangeKeepsItsRecoveryTell(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tell := stoppedDelivery(t)
	deliver := &fakeCallerDeliver{err: enginehost.ErrSessionBusy}
	queue := func(ctx context.Context, req enginehost.DeliverRequest) error {
		if err := deliver.deliver(ctx, req); err != nil {
			return err
		}
		id := fmt.Sprintf("queued-%d", len(deliver.delivered))
		return s.ApplyEngine(ctx, []store.EngineOp{
			store.EnginePrompt{
				ID:       req.ID,
				Text:     req.Text,
				PromptID: req.PromptID,
				Sender:   store.PromptSenderEvent,
				WriteID:  id,
			},
			store.EnginePromptState{ID: req.ID, WriteID: id, State: store.PromptQueued},
		}, claimedAt())
	}
	pass := func() { passEpics(ctx, t, ordinaryEventsOver(s, callerSenderOver(s, queue, noWake(t)))) }
	pass()
	requireMarked(t, s, store.EpicPhaseEvent(runnerEpicID, store.PhaseStopped), "creator")
	deliver.err = nil
	pass()
	pass()
	want := enginehost.DeliverRequest{
		ID:       "creator",
		Text:     tellText(runnerEpicID, tell),
		PromptID: store.EpicTellEvent(runnerEpicID, tell.Seq),
	}
	if len(deliver.delivered) != 1 || !reflect.DeepEqual(deliver.delivered[0], want) {
		t.Fatalf("lost or repeated stop: %+v", deliver.delivered)
	}
	// A queued prompt can be discarded after delivery but before a turn begins.
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineUnstartedDiscard{ID: "creator"},
	}, claimedAt()); err != nil {
		t.Fatal(err)
	}
	pass()
	pass()
	if len(deliver.delivered) != 2 || !reflect.DeepEqual(deliver.delivered[1], want) {
		t.Fatalf("discarded prompt was not recovered once: %+v", deliver.delivered)
	}
}

func TestOrdinaryDeliveryStoppedChangeDefaultKeepsBothPrompts(t *testing.T) {
	t.Parallel()
	s, tell := stoppedDelivery(t)
	deliver := &fakeCallerDeliver{}
	for range 2 {
		passEpics(t.Context(), t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))
	}
	if len(deliver.delivered) != 2 ||
		deliver.delivered[0].PromptID != store.EpicPhaseEvent(runnerEpicID, store.PhaseStopped) ||
		deliver.delivered[1].PromptID != store.EpicTellEvent(runnerEpicID, tell.Seq) {
		t.Fatalf("unexpected default prompts: %+v", deliver.delivered)
	}
}

// The Director handoff is an observation boundary. It must not consume
// the independent planner trigger that can repair the failed merge.
func TestOrdinaryDeliveryStoppedChangeLeavesPlannerRecovery(t *testing.T) {
	t.Parallel()
	s, _ := stoppedDelivery(t)
	deliver := &fakeCallerDeliver{}
	passEpics(t.Context(), t, ordinaryEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))
	if _, err := s.ClaimTurn(t.Context(), runnerEpicID, claimedAt()); err != nil {
		t.Fatalf("could not claim recovery after the handoff: %v", err)
	}
}
