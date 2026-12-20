package planner

import (
	"context"
	"errors"
	"html"
	"strings"
	"testing"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type directorBlueprintStore struct {
	*store.Store
	err error
}

func (s *directorBlueprintStore) FulfillmentBlueprints(
	_ context.Context,
	contract, event string,
) (store.BlueprintContext, error) {
	if contract != "agreement" || event != "delivery:agreement:3" {
		return store.BlueprintContext{}, errors.New("wrong fulfillment identity")
	}
	return store.BlueprintContext{Contract: contract, Version: 3, Plan: 5, Original: 2,
		Blueprints: []*enginev1.DesignBlueprint{{Id: "checkout", Revision: 3, Scenarios: []*enginev1.BlueprintScenario{
			{Id: "cart", Requirements: []string{"R1", "R2"}, OwnerJudgment: true},
			{Id: "payment", Requirements: []string{"R3"}, Simulated: "offline gateway"},
			{Id: "receipt", Open: "future decision"},
		}}},
	}, s.err
}

func TestBlueprintDirectorCombinedWake(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	addCallerEngine(t, s, contractEventConversation, store.KindEngine)
	deliver := &fakeCallerDeliver{}
	projection := &directorBlueprintStore{Store: s, err: errors.New("agreement read failed")}
	pass := NewEpicCallerEvents(
		EpicCallerEventsConfig{Store: projection, Sender: callerSenderOver(s, deliver.deliver, noWake(t))},
	)
	event := store.DesignEvent{
		ID:        "delivery:agreement:3",
		Recipient: store.CallerSession{ID: contractEventConversation, Kind: store.KindEngine, State: "idle"},
		Line: store.DesignLogLine{
			Design: designEventDesign,
			Maker:  store.LogMakerOrreryd,
			What:   "delivery",
			IDs: []string{
				"agreement",
			},
			Words: "Verify combined delivery. " + strings.Repeat("detail ", decisionTextRunes),
		},
	}
	if err := pass.sendDesign(ctx, event); !errors.Is(err, projection.err) || len(deliver.delivered) != 0 {
		t.Fatalf("sent without the agreed context: %v, %v", err, deliver.delivered)
	}
	projection.err = nil
	if err := pass.sendDesign(ctx, event); err != nil || len(deliver.delivered) != 1 {
		t.Fatalf("combined wake: %v, %v", err, deliver.delivered)
	}
	text := html.UnescapeString(deliver.delivered[0].Text)
	for _, want := range []string{"Verify combined delivery.", "## Accepted Blueprints",
		`plan_get {"contract":"agreement","version":3,"plan":5,"part":"blueprint","key":"checkout"}`,
		"cart[R1,R2,owner]", "payment[R3,simulated]", "receipt[open]", "omission", "immaterial",
		"owner observation", "after-release", "fails", "undetermined", "plan_decide judge", "proof_get"} {
		if !strings.Contains(text, want) {
			t.Errorf("combined wake lacks %q: %s", want, text)
		}
	}
}
