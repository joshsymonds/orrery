package enginehost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// A mixed answer is one unit for accounting and progress, even if its
// first write is independent. Merely queueing another prompt does not make
// it part of that answer.
type goalTurns struct {
	delegated bool
	prompts   map[string]bool
	answers   map[string]bool
	usage     map[string]string
	running   []string
}

func (t goalTurns) owns(write string) bool {
	return t.delegated || t.prompts[write]
}

func (t goalTurns) answered(answer sql.NullString) bool {
	return t.delegated || t.answers[answer.String]
}

func (t goalTurns) group(writes []string) bool {
	if !slices.ContainsFunc(writes, t.owns) {
		return false
	}
	for _, id := range writes {
		t.usage[id] = writes[0]
	}
	return true
}

func goalPrompt(opening bool, sender, promptID, goalID string) bool {
	if opening && (sender == "" || sender == store.PromptSenderOwner) {
		return true
	}
	return (sender == store.PromptSenderCron || sender == store.PromptSenderEvent) &&
		strings.HasPrefix(promptID, "goal:"+goalID+":")
}

func (c *Goals) goalTurns(ctx context.Context, g *goal.State, claimed ...string) (goalTurns, error) {
	if g.Caller != goalOwner {
		// The step is commissioned together with its Goal. This includes
		// the opening brief and bounded check retries.
		return goalTurns{delegated: true}, nil
	}
	t := goalTurns{prompts: make(map[string]bool), answers: make(map[string]bool), usage: make(map[string]string)}
	for _, id := range claimed {
		t.prompts[id] = true
	}
	revision := strings.TrimPrefix(g.ID, g.Session+"-")
	rows, err := c.DB.GoalTurnWrites(ctx, g.Session, revision)
	if err != nil {
		return t, fmt.Errorf("read goal turns: %w", err)
	}
	// Only the opener can be adopted at establishment. Other owner
	// prompts may be queued behind it and answered by a later turn.
	opening := true
	for _, row := range rows {
		if row.Answered.Valid {
			var ids []string
			if err = json.Unmarshal([]byte(row.Answered.String), &ids); err != nil {
				return t, fmt.Errorf("read answered writes: %w", err)
			}
			t.answers[row.Answered.String] = t.group(ids)
			t.running = slices.DeleteFunc(t.running, func(id string) bool { return slices.Contains(ids, id) })
			continue
		}
		if row.WriteID == "" || row.State == store.PromptDiscarded || row.State == store.PromptCancelled {
			continue
		}
		if goalPrompt(opening && row.Opening, row.Sender, row.PromptID, g.ID) {
			t.prompts[row.WriteID] = true
		}
		opening = false
		if row.State == store.PromptStarted {
			t.running = append(t.running, row.WriteID)
		}
	}
	t.group(t.running)
	return t, nil
}

// claimGoalTurn is called while accepting a worker report. An otherwise
// independent turn doing explicit Goal work now belongs to it too. Retain
// one started write as evidence, never a prompt merely waiting in the queue.
func (c *Goals) claimGoalTurn(ctx context.Context, g *goal.State, claimed []string) ([]string, error) {
	turns, err := c.goalTurns(ctx, g, claimed...)
	if err != nil || len(turns.running) == 0 || slices.ContainsFunc(turns.running, turns.owns) {
		return claimed, err
	}
	return append(claimed, turns.running[0]), nil
}

func (c *Goals) goalUsage(ctx context.Context, g *goal.State, claimed ...string) (ledger.Consumption, error) {
	if g.Caller != goalOwner {
		usage, err := c.Manager.nativeUsage.GoalUsage(ctx, g.Session, g.Started.UnixMilli())
		return usage, errors.Join(err)
	}
	turns, err := c.goalTurns(ctx, g, claimed...)
	if err != nil {
		return ledger.Consumption{}, err
	}
	usage, err := c.Manager.nativeUsage.GoalTurnUsage(ctx, g.Session, g.Started.UnixMilli(), turns.usage)
	return usage, errors.Join(err)
}

// interruptGoal serializes the ownership check and plain interrupt with
// turn boundaries and incoming prompts. A Goal limit must not quiet the
// whole conversation or cancel the owner's queue.
func (c *Goals) interruptGoal(ctx context.Context, g *goal.State, claimed ...string) error {
	m := c.Manager
	defer m.calls.enter()()
	live, err := m.live(g.Session)
	if err != nil {
		return nil
	}
	live.order.Lock()
	defer live.order.Unlock()
	m.mu.Lock()
	running := m.sessions[g.Session] == live && live.turning && !live.interrupting && !live.closing
	m.mu.Unlock()
	if !running {
		return nil
	}
	turns, err := c.goalTurns(ctx, g, claimed...)
	if err != nil || !slices.ContainsFunc(turns.running, turns.owns) {
		return err
	}
	if err = m.declineLocked(context.WithoutCancel(ctx), live); err != nil {
		return fmt.Errorf("decline goal request: %w", err)
	}
	m.setInterrupting(live, true)
	if err = live.sess.Interrupt(); err != nil {
		m.setInterrupting(live, false)
		return fmt.Errorf("interrupt goal: %w", err)
	}
	return nil
}
