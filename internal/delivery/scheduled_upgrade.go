package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The controller can serve owner edits and resume probes before the first
// placement round. Upgrade before even the first ledger read. The outer
// Ledger serializes loads and retries on failure. The migration uses the
// unwrapped storage so its CAS includes both active and settled accounts.
type scheduledStorage struct {
	ledgerStorage
	controller *Controller
	pending    []string // nil before the initial scan, empty when complete
}

func (s *scheduledStorage) LoadFleetParts(
	ctx context.Context,
	active, history int64,
) (int64, int64, []byte, []byte, error) {
	if s.needsUpgrade() {
		projects := map[string]string{}
		pending := []string{}
		project := func(key string) string {
			if id, ok := projects[key]; ok {
				return id
			}
			id := s.controller.scheduledProject(key)
			projects[key] = id
			if id == key && legacyProject(key) {
				pending = append(pending, key)
			}
			return id
		}
		l := fleet.New(s.ledgerStorage, fleet.DefaultPolicy(), s.controller.now)
		if err := l.UpgradeIdentities(ctx, project, scheduledPayer); err != nil {
			return 0, 0, nil, nil, fmt.Errorf("upgrade scheduler identities: %w", err)
		}
		s.pending = pending
	}
	return s.ledgerStorage.LoadFleetParts(ctx, active, history)
}

// Keep serving unrelated work while an approval is unavailable. After the
// initial scan, revisit the ledger only when a missing identity resolves.
func (s *scheduledStorage) needsUpgrade() bool {
	if s.pending == nil {
		return true
	}
	for _, key := range s.pending {
		if s.controller.scheduledProject(key) != key {
			return true
		}
	}
	return false
}

// UnresolvedProject identifies pre-upgrade keys left in the loaded ledger.
// Only the controller storage knows the legacy naming convention.
func (*scheduledStorage) UnresolvedProject(key string) bool {
	return legacyProject(key)
}

func legacyProject(key string) bool {
	return strings.HasPrefix(key, "source-") && filepath.Base(key) == key
}

// Older orders used the approved worktree key as the project. A replacement
// at the same path cannot supply identity for the old checkout.
func (c *Controller) scheduledProject(key string) string {
	if !legacyProject(key) {
		return key
	}
	var env v1.ProjectEnvironment
	if readPrivate(profilePath(c.root, key), &env) == nil && (env.Host == c.host || env.CheckoutId != "") &&
		sourceKey(&env) == key {
		if project := c.placementProject(&env); project != "" {
			return project
		}
	}
	return key
}

// Follow the actual bearer, which can differ from the submitting Design.
func scheduledPayer(id string) string {
	source, design, ok := strings.Cut(id, "/")
	if ok && isPlan(design) {
		return budgetOf(source, design)
	}
	return id
}

// CheckStart and BeginProbe enforce the ledger identity. An old flight can
// still name a worktree and a per-operation payer. Recover the same ticket
// before refreshing its budget, including a subscriber's transferred charge.
func (c *Controller) dispatchRequest(ctx context.Context, r fleet.Reservation) (fleet.Request, error) {
	q := r.Request
	if q.Project != policyKey(q) && q.Budget == scheduledPayer(q.Budget) {
		return q, nil
	}
	current, ok, err := c.ledger.Lookup(ctx, q.ID)
	if err != nil {
		return fleet.Request{}, fmt.Errorf("recover dispatch identity: %w", err)
	}
	if !ok || current.Ticket != r.Ticket || policyKey(current.Request) != policyKey(q) ||
		current.Request.Budget != scheduledPayer(current.Request.Budget) {
		return fleet.Request{}, fleet.ErrFenced
	}
	return current.Request, nil
}
