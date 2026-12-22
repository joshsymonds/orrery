package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// PlanOutcomeAssigned records a Director assignment with no planning step.
const PlanOutcomeAssigned = "assigned"

func (turn EpicTurn) Assigned() bool {
	return turn.Seq == 1 && turn.State == "succeeded" && turn.Step == "" && turn.Outcome == PlanOutcomeAssigned
}

// Assignment reads only the current accepted Change specification. A proposal
// cannot commission work. A superseded revision cannot supply an assignment.
func (s *Store) Assignment(ctx context.Context, change string) (*enginev1.EngineerAssignment, error) {
	var body string
	err := s.read.QueryRowContext(ctx, `SELECT p.body FROM delivery_changes d
 JOIN delivery_plans p ON p.contract=d.contract AND p.revision=d.revision
 WHERE d.change_id=$1 AND d.revision=(SELECT MAX(revision) FROM delivery_plans WHERE contract=d.contract)`, change).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read assignment for %s: %w", change, err)
	}
	var plan v1.DeliveryPlan
	if err = protojson.Unmarshal([]byte(body), &plan); err != nil {
		return nil, fmt.Errorf("read assignment plan: %w", err)
	}
	for _, c := range plan.GetChanges() {
		if c.GetId() == change {
			spec, decodeErr := DeliverySpecification(c)
			if decodeErr != nil {
				return nil, decodeErr
			}
			return spec.GetAssignment(), nil
		}
	}
	return nil, fmt.Errorf("change %s missing from its accepted plan", change)
}
