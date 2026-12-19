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
	l Evidence,
	claim Claim,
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
	obs, err := measure(ctx, claim.Measurement)
	if err != nil {
		return fmt.Errorf("measure %s: %w", claim.Recipe, err)
	}
	if obs.Measurement != claim.Measurement {
		return ErrStale
	}
	if _, err = verified(ctx, l, obs); err != nil {
		return err
	}
	return retain(ctx, l, claim, obs)
}

// Another admitted attempt may have completed first. A different capture
// must never replace an immutable observation.
func retain(ctx context.Context, l Evidence, claim Claim, obs Observation) error {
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
	if current.Claim.Equal(claim) && !current.Withdrawn && current.Observation != nil &&
		current.Observation.Measurement == claim.Measurement && current.Observation.Attempt != obs.Attempt {
		_, checkErr := verified(ctx, l, *current.Observation)
		return checkErr
	}
	return fmt.Errorf("conflicting observation: %w", err)
}
