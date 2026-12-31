package delivery

import (
	"context"
	"reflect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Read the decision and its version together. The same transaction that
// saves the agreement checks this version, including an absent policy.
func (c *Controller) submissionSnapshot(
	ctx context.Context, repository string, checkout *v1.ProjectCheckout,
) (repositoryRecord, error) {
	if checkout.GetRepository() != repository {
		checkout = nil
	}
	id, err := c.repositoryID(ctx, repository, checkout)
	if err != nil {
		return repositoryRecord{}, err
	}
	return c.readRepository(ctx, id)
}

// Timing and destination permissions must describe the same decision. Each
// source must still agree with the snapshot that supplies selection terms.
func (s *state) dispatchPublication(
	ctx context.Context, l *lane, m *v1.ShippingMember, r *v1.Release,
) error {
	p, err := s.controller.submissionDefaults(ctx, s.agreement().Repository, s.Checkout)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(p, l.defaults) {
		return stale("repository terms changed during authorization; recheck the Release")
	}
	return s.releasePolicy(p, m, r)
}
