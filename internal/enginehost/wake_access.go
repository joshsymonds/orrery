package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/protocol"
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

// Older controllers sent Goal continuations as cron. HolderPrompts only
// exposes event IDs, so recover those IDs by sender for unapplied writes.
// An owner can choose a matching prompt ID without becoming a Goal.
func (m *Manager) legacyGoalIDs(
	ctx context.Context,
	live *liveSession,
	prompts []store.HolderPrompt,
) (map[string]string, error) {
	var ids []string
	for _, p := range prompts {
		if p.EventID == "" && !live.sess.Applied(p.WriteID) {
			ids = append(ids, p.WriteID)
		}
	}
	legacy := make(map[string]string)
	if len(ids) == 0 {
		return legacy, nil
	}
	writes, err := m.store.PromptsOfWrites(ctx, live.id, ids)
	if err != nil {
		return nil, fmt.Errorf("identify queued Goal prompts: %w", err)
	}
	for _, w := range writes {
		if w.Sender == store.PromptSenderCron && strings.HasPrefix(w.PromptID, "goal:") {
			legacy[w.WriteID] = w.PromptID
		}
	}
	return legacy, nil
}

// Re-adoption can happen long after enqueue. Check the stored decision
// before transmitting an unapplied write, without taking Goals.mu (the
// scheduler may itself be waiting for this holder).
func (m *Manager) allowQueuedWake(ctx context.Context, id string, p store.HolderPrompt, legacy string) (bool, error) {
	if legacy != "" {
		p.EventID = legacy
	}
	kind, key, ok := strings.Cut(p.EventID, ":")
	if !ok || kind != wakeExplicit && kind != wakeCommand && kind != "goal" {
		return true, nil
	}
	if m.goals == nil {
		return false, errors.New("wake controller unavailable")
	}
	if kind == "goal" {
		return m.allowQueuedGoal(ctx, id, p, legacy != "")
	}
	w, err := m.goals.readWake(ctx, id, kind, key)
	if err != nil || w == nil || w.Status == wakeCancelled {
		return false, err
	}
	return m.goals.canDisclose(ctx, w)
}

func (m *Manager) allowQueuedGoal(ctx context.Context, id string, p store.HolderPrompt, legacy bool) (bool, error) {
	g, err := m.goals.load(ctx, id)
	if err != nil || g.Status != goalActive || g.Settling || m.resumeHeld(id) {
		return false, err
	}
	if g.Expire(m.goals.now()) || g.TokenBudget > 0 && g.Tokens+g.Allocated >= g.TokenBudget {
		return false, nil
	}
	// A crash may precede the save of QueuedWrite. Delegated Goals and
	// older controllers count a continuation at dispatch, before start.
	if g.QueuedWrite != "" && g.QueuedWrite != p.WriteID {
		return false, nil
	}
	if p.EventID == nextGoalPrompt(&g) {
		return true, nil
	}
	counted := (legacy || g.Caller != goalOwner) && g.Continuations > 0
	return counted && p.EventID == fmt.Sprintf("goal:%s:%d", g.ID, g.Continuations), nil
}

// record marks a conversation working before transmitting. That mark is
// provisional only when the holder owes no answer and replay shows no turn.
func (re *readoption) idleWithoutPrompts(live *liveSession) bool {
	if live.step || !live.turning || re.row.State != string(protocol.StateWorking) || re.row.Held ||
		len(live.requests) != 0 || live.sess.UnansweredPrompts() != 0 {
		return false
	}
	return !slices.ContainsFunc(re.lines, func(line session.Line) bool {
		return slices.ContainsFunc(line.Events, opensTurn)
	})
}

// Commit the idle transition with the last discard. Otherwise another
// restart could inherit a working row with no prompt left to settle it.
func (m *Manager) discardQueuedWake(ctx context.Context, live *liveSession, write string, idle bool) error {
	ops := []store.EngineOp{store.EnginePromptState{ID: live.id, WriteID: write, State: store.PromptDiscarded}}
	if idle {
		done := string(protocol.StateDone)
		ops = append(ops, store.EngineSet{ID: live.id, Changes: store.EngineChanges{State: &done}})
	}
	if err := m.writer.Commit(ctx, live.id, ops...); err != nil {
		return fmt.Errorf("discard withdrawn wake: %w", err)
	}
	if idle {
		m.setTurning(live, false)
	}
	m.goals.Wake()
	return nil
}
