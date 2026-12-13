package enginehost

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Reconcile on boot and after committed decisions. Only a store outage needs
// timed recovery. A preparation failure wakes the Director with its cause.
func (s *deliveryService) runStarts(ctx context.Context, logger *slog.Logger) {
	for ctx.Err() == nil {
		var retry <-chan time.Time
		if err := s.drainStarts(ctx); err != nil && ctx.Err() == nil {
			if logger != nil {
				logger.ErrorContext(ctx, "reconcile accepted plans", "error", err)
			}
			retry = time.After(time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.store.DeliveryStartWake():
		case <-retry:
		}
	}
}

func (s *deliveryService) drainStarts(ctx context.Context) error {
	jobs, listErr := s.store.PendingDeliveryStarts(ctx)
	if listErr != nil {
		return fmt.Errorf("read pending starts: %w", listErr)
	}
	for _, job := range jobs {
		current, err := s.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: job.Contract})
		if err != nil {
			return fmt.Errorf("prepare %s: %w", job.Contract, err)
		}
		if current.State != store.DeliveryPreparing || current.GetPlan().GetRevision() != job.Plan {
			continue
		}
		director, err := s.store.DesignConversation(ctx, current.GetDesign())
		if err != nil {
			return fmt.Errorf("prepare %s: %w", job.Contract, err)
		}
		at := s.contracts.contracts.Now()
		rows, prepErr := s.prepareAdditions(ctx, current.Plan, nil, director, at)
		if ctx.Err() != nil {
			return fmt.Errorf("preparing %s: %w", job.Contract, ctx.Err())
		}
		if prepErr == nil {
			prepErr = s.store.FinishDeliveryStart(ctx, job, rows, nil, at)
		}
		if prepErr != nil {
			if err = s.store.FinishDeliveryStart(ctx, job, nil, prepErr, at); err != nil {
				return fmt.Errorf("record start failure for %s: %w", job.Contract, err)
			}
		}
	}
	return nil
}
