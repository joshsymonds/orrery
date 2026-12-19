package delivery

import (
	"context"
	"fmt"
)

// Attempt identifies the command authorized to produce one measurement.
type Attempt struct {
	ID       string
	Producer string
}

// Collector persists the exclusive command identity before running it.
type Collector interface {
	Evidence
	Start(context.Context, Claim, int64, Attempt) error
}

// Collect is called by the owner of a measurement. The host owns admission,
// live authorization, and capture. A completed observation confers no credit.
// Even if a recipient moves during execution, retain the actual result for
// other compatible claims. Review checks the current revision before use.
func Collect(
	ctx context.Context,
	l Collector,
	claim Claim,
	attempt Attempt,
	measure func(context.Context, Measurement) (Observation, error),
) error {
	if l == nil || measure == nil || !claim.ValidAssignment() {
		return ErrInvalid
	}
	a, err := l.Read(ctx, claim.Delivery, claim.ID, 0)
	if err != nil {
		return fmt.Errorf("read measurement request: %w", err)
	}
	if !a.Claim.Equal(claim) || a.Withdrawn {
		return ErrStale
	}
	if a.Observation != nil {
		if a.Observation.Measurement != claim.Measurement {
			return ErrStale
		}
		_, err = verified(ctx, l, *a.Observation)
		return err
	}
	if a.Started != nil {
		return fmt.Errorf("attempt %q: %w", a.Started.ID, ErrStarted)
	}
	if err = l.Start(ctx, claim, a.Revision, attempt); err != nil {
		return fmt.Errorf("start %s: %w", claim.Recipe, err)
	}
	obs, err := measure(ctx, claim.Measurement)
	if err != nil {
		return fmt.Errorf("measure %s: %w", claim.Recipe, err)
	}
	if obs.Measurement != claim.Measurement || obs.Attempt != attempt.ID || obs.Producer != attempt.Producer {
		return ErrStale
	}
	return Complete(ctx, l, obs)
}

// Complete can finish a recovered command without re-launching it. The
// ledger accepts only the original attempt, producer and measurement.
// A conflict is visible to the caller, even if another result is present.
func Complete(ctx context.Context, l Evidence, obs Observation) error {
	if l == nil {
		return ErrInvalid
	}
	if _, err := verified(ctx, l, obs); err != nil {
		return err
	}
	if err := l.Record(ctx, obs); err != nil {
		return fmt.Errorf("record observation: %w", err)
	}
	return nil
}
