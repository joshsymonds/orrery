package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// CallerListings returns the listings of the steps the session caller names started, as StepStore.CallerStepListings
// returns them. A caller that resolves to no sessions row started no steps, so it has no listings and no error. A read
// error is returned wrapped.
func (s *Steps) CallerListings(ctx context.Context, caller store.Caller) ([]store.StepListing, error) {
	id, found, err := s.store.CallerSession(ctx, caller)
	if err != nil {
		return nil, fmt.Errorf("resolve caller of step listing: %w", err)
	}
	if !found {
		return nil, nil
	}
	listings, err := s.store.CallerStepListings(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list caller steps: %w", err)
	}
	return listings, nil
}
