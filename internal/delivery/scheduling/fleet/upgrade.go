package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// UpgradeIdentities moves legacy names to their stable equivalents in one
// ledger transaction. Both mappings must be idempotent and preserve unknown
// names. No ticket, probe, receipt or physical launch changes ownership.
func (l *Ledger) UpgradeIdentities(ctx context.Context, project, payer func(string) string) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		u := identityUpgrade{project: project, payer: payer}
		u.mergeBudgets(s)
		for id, fence := range s.LastTurn {
			if key := project(id); key != id {
				s.LastTurn[key] = max(s.LastTurn[key], fence)
				delete(s.LastTurn, id)
				u.changed = true
			}
		}
		for _, e := range s.Queue {
			u.request(&e.Request, &e.OriginalBudget)
		}
		for _, records := range []map[string]*holding{s.Live, s.Unanswered} {
			for _, r := range records {
				u.request(&r.Request, &r.OriginalBudget)
				u.rename(&r.Entry.OriginalBudget, payer)
			}
		}
		if err := u.history(s); err != nil {
			return err
		}
		if u.changed {
			s.Epoch++
			s.Offer = nil
		}
		return nil
	})
}

type identityUpgrade struct {
	project, payer func(string) string
	changed        bool
}

func (u *identityUpgrade) rename(id *string, canonical func(string) string) bool {
	if *id == "" {
		return false
	}
	key := canonical(*id)
	if key == *id {
		return false
	}
	*id = key
	u.changed = true
	return true
}

func (u *identityUpgrade) request(q *Request, original *string) bool {
	changed := u.rename(&q.Project, u.project)
	changed = u.rename(&q.Budget, u.payer) || changed
	return u.rename(original, u.payer) || changed
}

// Spend survives pruning. Move the counters themselves, never reconstruct
// them from receipts or add limits together. A current limit takes precedence
// over stale ones. Otherwise retain the lowest until the next policy refresh.
func (u *identityUpgrade) mergeBudgets(s *state) {
	merged := map[string]*budget{}
	for id, b := range s.Budgets {
		key := u.payer(id)
		if id == key {
			continue
		}
		if dest := s.Budgets[key]; dest != nil {
			dest.Spent = addCost(dest.Spent, b.Spent)
		} else if dest = merged[key]; dest != nil {
			dest.Limit = min(dest.Limit, b.Limit)
			dest.Spent = addCost(dest.Spent, b.Spent)
		} else {
			merged[key] = b
		}
		delete(s.Budgets, id)
		u.changed = true
	}
	for id, b := range merged {
		s.Budgets[id] = b
	}
}

func (u *identityUpgrade) history(s *state) error {
	for id := range s.Settled {
		r, _, err := s.history(id)
		if err != nil {
			return err
		}
		if !u.request(&r.Request, &r.OriginalBudget) {
			continue
		}
		data, err := json.Marshal(r)
		if err != nil {
			return fmt.Errorf("upgrade settled %s: %w", id, err)
		}
		s.editHistory()[id] = data
	}
	return nil
}

// Only active requests need immediate recovery when a source reappears.
// Index them once per committed version, so settling or withdrawing the
// final request stops the retries even if another controller wrote it.
type projectRecovery interface {
	PendingProjects() bool
	UnresolvedProject(string) bool
	RecoverProjects(context.Context, []string, bool) (bool, error)
}

func (r *record) recoverProjects(ctx context.Context, parts Parts, u projectRecovery) (*record, error) {
	if r.projects == nil {
		s, err := r.state()
		if err != nil {
			return nil, err
		}
		keys := map[string]bool{}
		for _, e := range s.Queue {
			keys[e.Request.Project] = true
		}
		for _, records := range []map[string]*holding{s.Live, s.Unanswered} {
			for _, h := range records {
				keys[h.Request.Project] = true
			}
		}
		r.projects = []string{}
		for key := range keys {
			if u.UnresolvedProject(key) {
				r.projects = append(r.projects, key)
			}
		}
	}
	changed, err := u.RecoverProjects(ctx, r.projects, len(r.settled) != 0)
	if err != nil {
		return nil, fmt.Errorf("recover fleet projects: %w", err)
	}
	if changed {
		return loadParts(ctx, parts, r)
	}
	return r, nil
}
