package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrDeliveryAuthority reports a session without a current role on this Plan.
var ErrDeliveryAuthority = errors.New("use the design's working conversation or a running orchestrator of this plan")

// checkDeliveryAuthority rechecks the identities established by the daemon under the writer lock. Neither
// Continue nor the end of an orchestrator step changes the agreement or plan revision, and either can happen
// while the daemon is preparing remote checkouts. A callerless owner can still be carrying stale steering rows.
func checkDeliveryAuthority(
	ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, actor, session string, rows []ChangeRow,
) error {
	queries := sqlcgen.New(db)
	working, err := readDesignConversation(ctx, queries, current.GetDesign())
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Steerer != "" && row.Steerer != working {
			return &WorkingConversationError{
				Contract: current.GetContract(),
				Design:   current.GetDesign(),
				Session:  row.Steerer,
				Working:  working,
			}
		}
	}
	if actor == SourceOrchestrator {
		return checkDeliveryOrchestrator(ctx, queries, session, current)
	}
	if session != "" && session != working {
		return &WorkingConversationError{
			Contract: current.GetContract(),
			Design:   current.GetDesign(),
			Session:  session,
			Working:  working,
		}
	}
	return nil
}

// CheckDeliveryOrchestrator verifies the controller-assigned step role and its live membership before any
// preparation. The write performs this same check against its own snapshot.
func (s *Store) CheckDeliveryOrchestrator(ctx context.Context, session string, current *v1.DeliveryRecord) error {
	return checkDeliveryOrchestrator(ctx, sqlcgen.New(s.read), session, current)
}

func checkDeliveryOrchestrator(
	ctx context.Context,
	queries *sqlcgen.Queries,
	session string,
	current *v1.DeliveryRecord,
) error {
	step, err := requireStep(ctx, queries, session)
	if errors.Is(err, ErrNoStep) {
		return ErrDeliveryAuthority
	}
	if err != nil {
		return fmt.Errorf("check orchestration step: %w", err)
	}
	if step.Role != SourceOrchestrator || step.EndValue != "" || current.GetAcceptedPlan() == 0 {
		return ErrDeliveryAuthority
	}
	if !slices.ContainsFunc(
		current.GetPlan().GetChanges(),
		func(change *v1.DeliveryChange) bool { return change.GetId() == step.Epic },
	) {
		return ErrDeliveryAuthority
	}
	return nil
}
