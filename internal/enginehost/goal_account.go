package enginehost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// A mixed answer is one unit for accounting and progress, even if its
// first write is independent. Merely queueing another prompt does not make
// it part of that answer.
type goalTurns struct {
	goalID    string
	cursor    int64
	claimed   []string
	pending   map[string]int64
	delegated bool
	prompts   map[string]bool
	answers   map[string]bool
	usage     map[string]string
	running   []string
	queued    []string
	tracked   bool
}

func (t *goalTurns) owns(write string) bool {
	return t.delegated || t.prompts[write]
}

func (t *goalTurns) answered(answer sql.NullString) bool {
	return t.delegated || t.answers[answer.String]
}

func (t *goalTurns) group(writes []string) bool {
	if !slices.ContainsFunc(writes, t.owns) {
		return false
	}
	for _, id := range writes {
		t.usage[id] = writes[0]
	}
	return true
}

// setOwnerGoal pins a quoted instruction before later controls can advance
// Instruction. Direct owner commands carry no conversation write.
func (c *Goals) setOwnerGoal(ctx context.Context, g *goal.State, actor string, a goal.Command, now time.Time) error {
	if err := g.Set(a.Session, goalOwner, a.Spec, now); err != nil {
		return errors.Join(err)
	}
	if actor == "" {
		return nil
	}
	write, err := c.DB.GoalInstructionWrite(ctx, g.Session, g.Instruction)
	if err != nil {
		return fmt.Errorf("resolve goal opener: %w", err)
	}
	g.WorkWrites = []string{write}
	return nil
}

// goalTurnIndex is a disposable projection under Goals.mu. The observation
// cursor can lag accounting, so keep the projection's own high water mark.
// Only owned answers and unresolved writes survive between reads.
type goalTurnIndex map[string]*goalTurns

func (c *Goals) goalTurns(ctx context.Context, g *goal.State, claimed ...string) (goalTurns, error) {
	if g.Caller != goalOwner {
		// The step is commissioned together with its Goal. This includes
		// the opening brief and bounded check retries.
		return goalTurns{delegated: true}, nil
	}
	if claimed == nil {
		claimed = g.WorkWrites
	}
	if c.turnIndex == nil {
		c.turnIndex = make(goalTurnIndex)
	}
	t := c.turnIndex[g.Session]
	if t == nil || t.goalID != g.ID || !t.extendClaims(claimed) {
		var err error
		t, err = c.startGoalTurns(ctx, g, claimed)
		if err != nil {
			return goalTurns{}, err
		}
	}
	rows, err := c.DB.GoalTurnDelta(ctx, g.Session, t.cursor, slices.Collect(maps.Keys(t.pending)))
	if err != nil {
		return goalTurns{}, fmt.Errorf("read goal turn changes: %w", err)
	}
	delete(c.turnIndex, g.Session)
	if advanceErr := t.advance(rows); advanceErr != nil {
		return goalTurns{}, advanceErr
	}
	if g.Open() || g.Settling && needsStop(g) {
		c.turnIndex[g.Session] = t
	}
	return *t, nil
}

// Normally a report adds one running write. If the claim was rolled back
// or the answer already passed this cursor, rebuild from committed records.
func (t *goalTurns) extendClaims(claimed []string) bool {
	n := len(t.claimed)
	if len(claimed) < n || !slices.Equal(t.claimed, claimed[:n]) {
		return false
	}
	for _, id := range claimed[n:] {
		if _, ok := t.pending[id]; !ok {
			return false
		}
	}
	for _, id := range claimed[n:] {
		t.prompts[id] = true
	}
	t.claimed = claimed
	return true
}

func (c *Goals) startGoalTurns(ctx context.Context, g *goal.State, claimed []string) (*goalTurns, error) {
	revision := strings.TrimPrefix(g.ID, g.Session+"-")
	rows, err := c.DB.GoalTurnWrites(ctx, g.Session, revision)
	if err != nil {
		return nil, fmt.Errorf("read goal turns: %w", err)
	}
	t := &goalTurns{
		goalID: g.ID, claimed: claimed, pending: make(map[string]int64),
		prompts: make(map[string]bool), answers: make(map[string]bool), usage: make(map[string]string),
	}
	for _, id := range claimed {
		t.prompts[id] = true
	}
	for _, row := range rows {
		t.cursor = row.Seq
		if row.WriteID == "" {
			continue
		}
		t.pending[row.WriteID] = row.PromptSeq
		opening := row.Opening
		// Before launch markers and pinned instructions, the verified
		// instruction sequence is the only evidence for a carried opener.
		if row.Unmarked && revision == "1" && g.Instruction != 0 && g.Instruction < row.Seq {
			opening = row.PromptSeq == g.Instruction
		}
		if opening {
			t.prompts[row.WriteID] = true
		}
	}
	return t, nil
}

func (t *goalTurns) advance(rows []store.GoalTurnDeltaRow) error {
	// Refresh starts, including changes to the holder without a new event.
	for _, id := range t.running {
		delete(t.usage, id)
	}
	t.running = nil
	t.queued = nil
	for _, row := range rows {
		t.cursor = max(t.cursor, row.Seq)
		t.tracked = row.Tracked
		if row.Answered.Valid {
			if err := t.end(row.Answered.String); err != nil {
				return err
			}
		} else if row.WriteID != "" {
			t.prompt(row)
		}
	}
	answered := func(id string) bool { return t.pending[id] == 0 }
	t.running = slices.DeleteFunc(t.running, answered)
	t.queued = slices.DeleteFunc(t.queued, answered)
	slices.SortFunc(t.running, func(a, b string) int { return cmp.Compare(t.pending[a], t.pending[b]) })
	// Only the answer can establish a mixed charge. Exhausting a budget
	// on a provisional group cannot be undone when the answer arrives.
	for _, id := range t.running {
		if t.owns(id) {
			t.usage[id] = id
		}
	}
	return nil
}

func (t *goalTurns) prompt(row store.GoalTurnDeltaRow) {
	if row.State == store.PromptDiscarded || row.State == store.PromptCancelled {
		delete(t.pending, row.WriteID)
		delete(t.prompts, row.WriteID)
		return
	}
	if (row.Sender == store.PromptSenderCron || row.Sender == store.PromptSenderEvent) &&
		strings.HasPrefix(row.PromptID, "goal:"+t.goalID+":") {
		t.prompts[row.WriteID] = true
	}
	if row.Seq != 0 {
		t.pending[row.WriteID] = row.Seq
	}
	// Launch changes the holder without appending a prompt event. Keep
	// historical ownership for answers but never infer a live turn from
	// another holder's start or a reconciled native write.
	if t.pending[row.WriteID] <= row.PromptsFrom && !row.Carried {
		return
	}
	switch row.State {
	case store.PromptStarted:
		t.running = append(t.running, row.WriteID)
	case "", store.PromptQueued:
		t.queued = append(t.queued, row.WriteID)
	}
}

func (t *goalTurns) end(answer string) error {
	var ids []string
	if err := json.Unmarshal([]byte(answer), &ids); err != nil {
		return fmt.Errorf("read answered writes: %w", err)
	}
	if t.group(ids) {
		t.answers[answer] = true
	}
	for _, id := range ids {
		delete(t.pending, id)
	}
	return nil
}

// claimGoalTurn is called while accepting a worker report. An otherwise
// independent turn doing explicit Goal work now belongs to it too. Prefer
// a started write. A provider report can outrun the start receipt on the
// holder stream. Before the first start, the oldest queued write for
// this holder leads the turn. Later prompts may still be waiting behind
// it. Only a start or answer can charge its usage.
func (c *Goals) claimGoalTurn(ctx context.Context, g *goal.State, claimed []string) ([]string, error) {
	if g.Caller != goalOwner {
		return claimed, nil
	}
	if m := c.Manager; m != nil {
		live, err := m.live(g.Session)
		if err != nil {
			return claimed, nil
		}
		live.order.Lock()
		defer live.order.Unlock()
		if !m.goalTurnRunning(live) {
			return claimed, nil
		}
	}
	turns, err := c.goalTurns(ctx, g, claimed...)
	if err != nil || slices.ContainsFunc(turns.running, turns.owns) {
		return claimed, err
	}
	if len(turns.running) > 0 {
		return append(claimed, turns.running[0]), nil
	}
	if c.Manager != nil && len(turns.queued) > 0 {
		first := slices.MinFunc(
			turns.queued,
			func(a, b string) int { return cmp.Compare(turns.pending[a], turns.pending[b]) },
		)
		if !turns.owns(first) {
			return append(claimed, first), nil
		}
	}
	return claimed, nil
}

func (m *Manager) goalTurnRunning(live *liveSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[live.id] == live && live.turning && !live.interrupting && !live.closing && !live.exited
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
	usage, err := c.Manager.nativeUsage.GoalTurnUsage(
		ctx,
		g.Session,
		g.Started.UnixMilli(),
		turns.usage,
		turns.running...)
	return usage, errors.Join(err)
}

func (t *goalTurns) ownedStarts() []string {
	var started []string
	for _, id := range t.running {
		if t.owns(id) {
			started = append(started, id)
		}
	}
	return started
}

var errGoalStartPending = errors.New("waiting for Goal start receipt")

// live.order serializes the recorded turn boundaries, but the driver can
// already be processing a later turn. Only send for an owned write the
// driver still recognizes in its current turn.
func (c *Goals) interruptGoal(ctx context.Context, g *goal.State, claimed ...string) error {
	m := c.Manager
	defer m.calls.enter()()
	live, err := m.live(g.Session)
	if err == nil {
		live.order.Lock()
		defer live.order.Unlock()
		if !m.goalTurnRunning(live) {
			return nil
		}
	}
	turns, err := c.goalTurns(ctx, g, claimed...)
	if err != nil {
		return err
	}
	started := turns.ownedStarts()
	if live != nil && len(started) != 0 {
		sent, interruptErr := m.interruptGoalTurn(ctx, live, started)
		if sent || interruptErr != nil {
			return interruptErr
		}
	}
	// Retry while an owned write may still be active, including during
	// attachment or while the manager catches up with the driver.
	if g.Settling && (live != nil || turns.tracked) &&
		(len(started) > 0 || slices.ContainsFunc(turns.queued, turns.owns)) {
		return errGoalStartPending
	}
	return nil
}

func (m *Manager) interruptGoalTurn(ctx context.Context, live *liveSession, started []string) (bool, error) {
	if err := m.declineLocked(context.WithoutCancel(ctx), live); err != nil {
		return false, fmt.Errorf("decline goal request: %w", err)
	}
	sent, err := live.sess.InterruptTurn(started)
	if err != nil {
		return false, fmt.Errorf("interrupt goal: %w", err)
	}
	if sent {
		m.setInterrupting(live, true)
	}
	return sent, nil
}
