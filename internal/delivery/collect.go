package delivery

import (
	"context"
	"errors"
	"fmt"
)

// Collect is called by the owner of a measurement. The host owns admission,
// live authorization, and capture. A completed observation confers no credit.
// Even if a recipient moves during execution, retain the actual result for
// other compatible claims. Review checks the current revision before use.
func Collect(
	ctx context.Context,
	l Ledger,
	claim Claim,
	measure func(context.Context, Measurement) (Observation, error),
) error {
	if l == nil || measure == nil {
		return ErrInvalid
	}
	a, err := l.Read(ctx, claim.Delivery, claim.ID, 0)
	if err != nil {
		return fmt.Errorf("read measurement request: %w", err)
	}
	if a.Claim != claim || a.Withdrawn {
		return ErrStale
	}
	if a.Observation != nil {
		if a.Observation.Measurement != claim.Measurement {
			return ErrStale
		}
		return nil
	}
	obs, err := measure(ctx, claim.Measurement)
	if err != nil {
		return fmt.Errorf("measure %s: %w", claim.Recipe, err)
	}
	if obs.Measurement != claim.Measurement {
		return ErrStale
	}
	return retain(ctx, l, claim, obs)
}

// Another admitted attempt may have completed first. A different capture
// must never replace an immutable observation.
func retain(ctx context.Context, l Ledger, claim Claim, obs Observation) error {
	err := l.Record(ctx, obs)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrStale) {
		return fmt.Errorf("record observation: %w", err)
	}
	current, readErr := l.Read(ctx, claim.Delivery, claim.ID, 0)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if current.Claim == claim && !current.Withdrawn && current.Observation != nil &&
		current.Observation.Measurement == claim.Measurement && current.Observation.Attempt != obs.Attempt {
		return nil
	}
	return fmt.Errorf("conflicting observation: %w", err)
}
