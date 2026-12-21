package planner

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// ReadoptCheck returns the return check a re-adopted step row is restored with. A row that is the step of a running
// planner turn gets the plan check of that turn's epic and its review, resolved by resolve, with the gaps the triggers it
// claimed give it, whether a standing wait holds the epic and the task parks its triggers woke, and any other row gets a
// nil check. A store error is returned.
func ReadoptCheck(
	st Store,
	resolve Resolver,
) func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
	return func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		turns, err := st.RunningTurns(ctx)
		if err != nil {
			return nil, fmt.Errorf("list running turns: %w", err)
		}
		for _, turn := range turns {
			if runningStepID(turn) != row.ID {
				continue
			}
			return readoptTurnCheck(ctx, st, resolve, turn, row.Schema)
		}
		return nil, nil
	}
}

// readoptTurnCheck returns the return check of turn, the running planner turn whose step is re-adopted, as ReadoptCheck
// describes it. A store error is returned.
func readoptTurnCheck(
	ctx context.Context, st Store, resolve Resolver, turn store.EpicTurn, schema string,
) (func(context.Context, json.RawMessage) []string, error) {
	epic, epicErr := st.Epic(ctx, turn.Epic)
	if epicErr != nil {
		return nil, fmt.Errorf("read epic %s: %w", turn.Epic, epicErr)
	}
	review, reviewErr := st.EpicReview(ctx, turn.Epic)
	if reviewErr != nil {
		return nil, fmt.Errorf("read review of epic %s: %w", turn.Epic, reviewErr)
	}
	_, waiting, waitErr := st.StandingWait(ctx, turn.Epic)
	if waitErr != nil {
		return nil, fmt.Errorf("read the standing wait of epic %s: %w", turn.Epic, waitErr)
	}
	triggers, triggersErr := st.TurnTriggers(ctx, turn.Epic, turn.Seq)
	if triggersErr != nil {
		return nil, fmt.Errorf("read triggers of turn %d of epic %s: %w", turn.Seq, turn.Epic, triggersErr)
	}
	return plannerCheck(epic, review, resolve, waiting, triggers, legacySchema(schema)), nil
}

// The saved caller schema, before the provider projection, identifies the
// original wire contract. An answer cannot opt itself into the old grammar.
func legacySchema(schema string) bool {
	var root struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	return schema == "" || (json.Unmarshal([]byte(schema), &root) == nil && root.Properties["outline"] != nil)
}
