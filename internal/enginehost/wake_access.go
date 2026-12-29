package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

// Goal prompts require the idle claim and failed-session guard of cron.
// Like other events, they are owed again after a pre-start discard.
func (m *Manager) deliverGoal(ctx context.Context, req DeliverRequest) error {
	defer m.calls.enter()()
	return m.deliverKeyed(ctx, req, store.PromptSenderEvent, func(ctx context.Context, r DeliverRequest) error {
		return m.deliverTo(ctx, r, store.PromptSenderEvent, m.claimCron, m.admitCron)
	})
}

// The Goal history and future prompts can outlive Director access. Keep
// private outcomes behind wake_inspect even when receipt is authorized.
func (c *Goals) receiveDecision(ctx context.Context, g *goal.State, w *wakeSchedule, now time.Time) error {
	reason := "wake " + w.ID + " " + w.Status + " " + w.Reason
	if len(w.Scoped) > 0 || w.designWon() {
		allowed, err := c.canDisclose(ctx, w)
		if err != nil {
			return err
		}
		if !allowed {
			if !g.ReconsiderAt.IsZero() && !now.Before(g.ReconsiderAt) {
				g.Wake("reconsider: Director result unavailable", now)
			}
			return nil
		}
		reason = "inspect wake " + w.ID + " with wake_inspect"
	}
	g.Wake(reason, now)
	return nil
}

func (w *wakeSchedule) designWon() bool {
	return w.DesignID != "" && w.Reason == "Design "+w.DesignID+" changed"
}

func (c *Goals) canDisclose(ctx context.Context, w *wakeSchedule) (bool, error) {
	d, err := c.designTrigger(ctx, w)
	if err != nil || d.revoked || (d.paused || d.mandatory) && w.designWon() {
		return false, err
	}
	visible, err := c.visibleResults(ctx, w)
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return false, nil
	}
	return len(visible) == len(w.Results), err
}

// Re-adoption can happen long after enqueue. Check the stored decision
// before transmitting an unapplied write, without taking Goals.mu (the
// scheduler may itself be waiting for this holder).
func (m *Manager) allowQueuedWake(ctx context.Context, id string, p store.HolderPrompt) (bool, error) {
	kind, key, ok := strings.Cut(p.EventID, ":")
	if !ok || kind != wakeExplicit && kind != wakeCommand {
		return true, nil
	}
	if m.goals == nil {
		return false, errors.New("wake controller unavailable")
	}
	w, err := m.goals.readWake(ctx, id, kind, key)
	if err != nil {
		return false, err
	}
	if w != nil && w.Status != wakeCancelled {
		allowed, e := m.goals.canDisclose(ctx, w)
		if e != nil || allowed {
			return allowed, e
		}
	}
	// The decision stays open. The next scheduler pass can redact, retry
	// after resume, or withdraw and release independent results.
	op := store.EnginePromptState{ID: id, WriteID: p.WriteID, State: store.PromptDiscarded}
	if err = m.writer.Commit(ctx, id, op); err != nil {
		return false, fmt.Errorf("discard withdrawn wake: %w", err)
	}
	m.goals.Wake()
	return false, nil
}
