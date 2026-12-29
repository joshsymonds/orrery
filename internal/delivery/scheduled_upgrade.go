package delivery

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	scanned    bool
	pending    bool
	missing    map[string]bool
	profiles   time.Time
}

func (s *scheduledStorage) LoadFleetParts(
	ctx context.Context,
	active, history int64,
) (int64, int64, []byte, []byte, error) {
	if !s.scanned {
		projects := map[string]string{}
		missing := map[string]bool{}
		profiles := s.profileTime()
		pending := false
		project := func(key string) string {
			if !legacyProject(key) {
				return key
			}
			if id, ok := projects[key]; ok {
				return id
			}
			id, readable := s.controller.resolveProject(key)
			if !readable {
				missing[key] = true
			}
			projects[key] = id
			pending = pending || key == id
			return id
		}
		if err := s.upgrade(ctx, project); err != nil {
			return 0, 0, nil, nil, err
		}
		s.scanned, s.profiles, s.missing = true, profiles, missing
		s.pending = pending
	}
	return s.ledgerStorage.LoadFleetParts(ctx, active, history)
}

// PendingProjects avoids building an index on ledgers that finished upgrading.
func (s *scheduledStorage) PendingProjects() bool { return s.pending }

// Published approvals replace their profile by rename. Use the directory
// timestamp as a hint to revisit history, never to authorize a project.
func (s *scheduledStorage) profileTime() time.Time {
	if info, err := os.Stat(filepath.Join(s.controller.root, "profiles")); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// RecoverProjects retries active approvals on each read, independently of
// profile publication: the checkout itself may have been restored.
func (s *scheduledStorage) RecoverProjects(ctx context.Context, active []string, history bool) (bool, error) {
	if !history {
		s.missing = nil
	}
	resolved := map[string]string{}
	retry := func(key string) {
		if id := s.controller.scheduledProject(key); id != key {
			resolved[key] = id
		}
	}
	for _, key := range active {
		retry(key)
	}
	profiles := s.profiles
	if len(s.missing) != 0 {
		profiles = s.profileTime()
		if !profiles.Equal(s.profiles) {
			for key := range s.missing {
				retry(key)
			}
		}
	}
	if len(resolved) != 0 {
		if err := s.applyProjects(ctx, resolved); err != nil {
			return false, err
		}
	}
	s.profiles = profiles
	s.pending = len(active) != 0 || len(s.missing) != 0
	return len(resolved) != 0, nil
}

// A recovered project may also appear in history. Move all its accounts
// together without resolving unrelated worktrees again.
func (s *scheduledStorage) applyProjects(ctx context.Context, resolved map[string]string) error {
	err := s.upgrade(ctx, func(key string) string {
		if id, ok := resolved[key]; ok {
			return id
		}
		return key
	})
	if err != nil {
		return err
	}
	for key := range resolved {
		delete(s.missing, key)
	}
	return nil
}

func (s *scheduledStorage) upgrade(ctx context.Context, project func(string) string) error {
	l := fleet.New(s.ledgerStorage, fleet.DefaultPolicy(), s.controller.now)
	if err := l.UpgradeIdentities(ctx, project, scheduledPayer); err != nil {
		return fmt.Errorf("upgrade scheduler identities: %w", err)
	}
	return nil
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
	id, _ := c.resolveProject(key)
	return id
}

func (c *Controller) resolveProject(key string) (string, bool) {
	if !legacyProject(key) {
		return key, true
	}
	var env v1.ProjectEnvironment
	if readPrivate(profilePath(c.root, key), &env) != nil {
		return key, false
	}
	if (env.Host == c.host || env.CheckoutId != "") && sourceKey(&env) == key {
		if project := c.placementProject(&env); project != "" {
			return project, true
		}
	}
	return key, true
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
