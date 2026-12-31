package delivery

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
)

// Direct dispatch checks this restriction in addition to its own grants.
// Read only the durable ledger. Callers may already hold publication locks.
func (c *Controller) checkPrivateHost(ctx context.Context, projectID, host string) error {
	_, err := c.privateRule(ctx, projectID, host)
	return err
}

func (c *Controller) privateRule(ctx context.Context, projectID, host string) (fleet.PrivateHost, error) {
	if projectID == "" || host == "" {
		return fleet.PrivateHost{}, fleet.ErrFenced
	}
	s, err := c.ledger.Active(ctx)
	if err != nil {
		return fleet.PrivateHost{}, fmt.Errorf("read private input restrictions: %w", err)
	}
	rule, ok := s.PrivateHosts[projectID]
	if !ok {
		return rule, nil
	}
	for _, m := range s.Hosts {
		if m.Host.ID == host && rule.Allows(m.Host) && !m.Host.Unavailable {
			return rule, nil
		}
	}
	return rule, fmt.Errorf("%w: owner restricted private inputs to the enrolled %s", fleet.ErrFenced, rule.Host)
}

func (p *profile) private() bool {
	return p != nil && len(p.Files)+len(p.Values) != 0
}

// Direct grants can predate enrollment. When the host is enrolled, verify
// the connection that will carry the values and files. Never allow a
// restricted host to fall back to a name-only grant after removal.
func (c *Controller) withPrivateTarget(
	ctx context.Context, j *job, target commandTarget, send func(context.Context) error,
) error {
	host := j.Attempt.Host
	m, err := c.member(ctx, host)
	if err == nil {
		pinned, cancel, failure := c.pinTarget(ctx, host, target)
		if failure != nil {
			return failure
		}
		defer cancel()
		ctx = pinned
		want := m.Target
		// Direct work has no earlier boot reservation. Check the observed
		// boot against the current inventory, as at scheduled admission.
		want.Boot, err = target.identity(ctx, want, "")
		if err != nil {
			return fmt.Errorf("withheld private inputs: %w", err)
		}
		if check := c.verifyStart(ctx, m, want, want.Boot, true); check != nil {
			return check
		}
	} else if !errors.Is(err, fleet.ErrUnknown) {
		return err
	}

	// The probe can block. Recheck both the grant and the owner's latest
	// restriction before sending anything over that same connection.
	if !c.currentBindings(j.Profile.Public) {
		return errors.New("private inputs changed before transfer")
	}
	rule, err := c.privateRule(ctx, projectOf(j.Profile.Public), host)
	if err != nil {
		return err
	}
	// Predecessor ledger entries have no membership digest. For those
	// entries the roster root verified above is the enrolled identity.
	if rule.Host != "" && (m.Target.Root == "" || rule.Membership != "" && rule.Membership != m.membership()) {
		return fmt.Errorf("withheld private inputs: %w", transport.ErrTarget)
	}
	return send(ctx)
}
