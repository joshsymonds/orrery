package delivery

import (
	"context"
	"fmt"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

// Direct dispatch checks this restriction in addition to its own grants.
// Read only the durable ledger. Callers may already hold publication locks.
func (c *Controller) checkPrivateHost(ctx context.Context, projectID, host string) error {
	if projectID == "" || host == "" {
		return fleet.ErrFenced
	}
	s, err := c.ledger.Active(ctx)
	if err != nil {
		return fmt.Errorf("read private input restrictions: %w", err)
	}
	rule, ok := s.PrivateHosts[projectID]
	if !ok {
		return nil
	}
	for _, m := range s.Hosts {
		if m.Host.ID == host && rule.Allows(m.Host) && !m.Host.Unavailable {
			return nil
		}
	}
	return fmt.Errorf("%w: owner restricted private inputs to the enrolled %s", fleet.ErrFenced, rule.Host)
}
