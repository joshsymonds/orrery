package planner

import (
	"context"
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

// An interruption after acknowledging the phase and before sending its
// detailed tell must leave an independent delivery for the next pass.
func TestOrdinaryDeliveryStoppedChangeKeepsItsRecoveryTell(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", store.PlannerTurnResult{Outcome: "wait"})
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	deliver := &fakeCallerDeliver{}
	events := func() *EpicCallerEvents {
		return ordinaryEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t)))
	}
	parkRoundStop(t, s, 1)
	entry := store.EpicAttention{Epic: runnerEpicID, Phase: store.PhaseStopped, PendingReleaseStop: true}
	if err := events().attend(ctx, entry); err != nil {
		t.Fatal(err)
	}
	requireMarked(t, s, store.EpicPhaseEvent(runnerEpicID, store.PhaseStopped), "creator")
	if len(deliver.delivered) != 0 {
		t.Fatalf("redundant phase wake: %+v", deliver.delivered)
	}
	pending, err := s.UndeliveredTells(ctx)
	if err != nil || len(pending) != 1 || pending[0].Text != chainRoundReason(1) {
		t.Fatalf("missing pending release reason: %+v, %v", pending, err)
	}
	if err := events().sendTells(ctx, runnerEpicID, pending); err != nil {
		t.Fatal(err)
	}
	if err := events().sendTells(ctx, runnerEpicID, pending); err != nil {
		t.Fatal(err)
	}
	if len(deliver.delivered) != 1 || deliver.delivered[0].Text != tellText(runnerEpicID, pending[0]) {
		t.Fatalf("lost or repeated reason: %+v", deliver.delivered)
	}
}
