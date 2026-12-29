package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/peer"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const wakeWhen = "wake_when"
const goalOwner = "owner"
const goalCancelled = "cancelled"
const goalControl = "goal_control"
const goalResume = "resume"
const goalBlocked = "blocked"
const goalActive = "active"
const goalLimited = "limited"
const goalWaiting = "waiting"

// Goals serializes decisions with dispatch. Prompt IDs survive lost acknowledgments.
type Goals struct {
	// Step registration and ordinary delivery acquire this before mu.
	// Provider I/O may retain stepDelivery, but never needs to retain mu.
	stepDelivery sync.Mutex
	turnIndex    goalTurnIndex
	mu           sync.Mutex
	wakeCache    map[string]wakeSchedule
	Now          func() time.Time
	CommandPass  func() WakeCommandRead
	CommandScope func(context.Context, string, string) (bool, error)
	Command      func(context.Context, string, string) (string, time.Time, error)
	Design       func(context.Context, string, string) (string, bool, bool, error)
	DeliverEvent func(context.Context, DeliverRequest) error
	WakeCaller   func()
	DB           *store.Store
	Manager      *Manager
	StateDir     string
	Wake         func()
	Logger       *slog.Logger
	Steps        *Steps
}

func (c *Goals) load(ctx context.Context, id string) (goal.State, error) {
	var g goal.State
	b, err := c.DB.Goal(ctx, id)
	if len(b) > 0 && err == nil {
		err = json.Unmarshal(b, &g)
	}
	return g, errors.Join(err)
}

func goalWrite(g *goal.State, version int64) (store.GoalWrite, error) {
	g.Revision = version + 1
	data, err := json.Marshal(g)
	return store.GoalWrite{
		ID:      g.Session,
		Version: g.Revision,
		Active:  g.Open() || g.Settling,
		Launch:  version == 0 && !g.Ready,
		Resumed: g.Resumed,
		Data:    data,
	}, errors.Join(
		err,
	)
}

func (c *Goals) save(ctx context.Context, g *goal.State, version int64) error {
	op, err := goalWrite(g, version)
	if err != nil {
		return err
	}
	ops := []store.EngineOp{op}
	if g.Status == goalWaiting && g.WakeID != "" {
		w, e := c.readWake(ctx, g.Session, wakeExplicit, g.WakeID)
		if e != nil {
			return e
		}
		if w != nil && w.Goal == "" && w.Status == wakePending {
			w.Goal = g.ID
			bind, bindErr := w.write(false)
			if bindErr != nil {
				return bindErr
			}
			ops = append(ops, bind)
		}
	}
	if g.Settling && g.Status == goalLimited && g.Caller != goalOwner {
		partial, e := c.partialReturn(ctx, g.Session)
		if e != nil {
			return e
		}
		if partial.ID != "" {
			ops = append(ops, partial)
		}
	}
	return c.commitGoal(ctx, g, ops)
}

// Preserve a validated non-success return with the limit decision. Stop still
// records the terminal end. No check retry may commission more work at a bound.
func (c *Goals) partialReturn(ctx context.Context, id string) (store.StepReturn, error) {
	// recordLine writes usage before it commits the turn carrying that usage.
	// Join that write before reading the partial result. A legitimately
	// unfinished turn still stops without waiting for another provider event.
	if live, err := c.Manager.live(id); err == nil {
		live.order.Lock()
		defer live.order.Unlock()
	}
	turn, found, err := c.DB.StepTurn(ctx, id)
	if err != nil {
		return store.StepReturn{}, fmt.Errorf("read partial turn: %w", err)
	}
	if !found || turn.Returned || turn.Output == "" {
		return store.StepReturn{}, nil
	}
	row, err := c.DB.Step(ctx, id)
	if err != nil {
		return store.StepReturn{}, fmt.Errorf("read partial step: %w", err)
	}
	var head stepReturnHead
	value := json.RawMessage(turn.Output)
	valid := validateReturn(row.Schema, value) == nil && json.Unmarshal(value, &head) == nil
	if row.End != "" || !valid ||
		head.Status == row.DoneValue {
		return store.StepReturn{}, nil
	}
	return store.StepReturn{
		ID:     id,
		Result: turn.Output,
		Checks: []store.StepCheck{stepLoopSchemaRecord(row.LoopRound+1, nil)},
	}, nil
}

// ApplyGoal checks the socket peer before accepting a command.
func (c *Goals) ApplyGoal(
	ctx context.Context,
	r *connect.Request[v1.ApplyGoalRequest],
) (*connect.Response[v1.ApplyGoalResponse], error) {
	actor := r.Header().Get(protocol.HeaderSession)
	host := hostrelay.VerifiedSessionHost(ctx, r.Header(), actor)
	if host == "" || actor == "" {
		if err := peer.Authorize(ctx, c.StateDir, actor); err != nil {
			return nil, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
		}
	} else if row, err := c.DB.EngineSession(ctx, actor); err != nil || row.Host != host {
		return nil, errors.New("wrong session host")
	}
	switch r.Msg.Tool {
	case wakeWhen, "wake_inspect", "wake_cancel":
		return c.wakeRPC(ctx, actor, r.Msg)
	}
	var a goal.Command
	decoder := json.NewDecoder(strings.NewReader(r.Msg.Arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&a); err != nil {
		return nil, fmt.Errorf("goal arguments: %w", err)
	}
	if a.Session == "" {
		a.Session = actor
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	result, err := c.apply(ctx, actor, r.Msg.Tool, a)
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	b, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("goal response: %w", err)
	}
	return connect.NewResponse(&v1.ApplyGoalResponse{Result: string(b)}), nil
}

func (c *Goals) list(ctx context.Context, actor string) ([]goal.State, error) {
	ids, err := c.DB.GoalSessions(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("list goals: %w", err)
	}
	out := []goal.State{}
	for _, id := range ids {
		g, e := c.load(ctx, id)
		if e != nil {
			return nil, e
		}
		if actor == "" || actor == id || actor == g.Caller {
			g.History = nil
			g.Receipts = nil
			out = append(out, g)
		}
	}
	return out, nil
}

func (c *Goals) apply(ctx context.Context, actor, tool string, a goal.Command) (any, error) {
	if tool == "goal_list" {
		return c.list(ctx, actor)
	}
	row, err := c.DB.EngineSession(ctx, a.Session)
	if err != nil {
		return nil, fmt.Errorf("target session: %w", err)
	}
	g, err := c.load(ctx, a.Session)
	if err != nil {
		return nil, err
	}
	if actor != a.Session && !visible(actor, &g) {
		return nil, errors.New("target your own session or commissioned step")
	}
	if tool == "goal_get" {
		g.Receipts = nil
		return g, nil
	}
	return c.writeCommand(ctx, actor, tool, a, row, g)
}

func (c *Goals) writeCommand(
	ctx context.Context,
	actor, tool string,
	a goal.Command,
	row store.EngineRow,
	g goal.State,
) (any, error) {
	if strings.TrimSpace(a.Operation) == "" {
		return nil, errors.New("supply a stable operationId")
	}
	data, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encode command: %w", err)
	}
	digest := fmt.Sprintf("%s:%x", tool, sha256.Sum256(data))
	key := actor + "/" + a.Operation
	if prior, ok := g.Receipts[key]; ok {
		if prior != digest {
			return nil, errors.New("operationId already used with different arguments")
		}
		g.Receipts = nil
		return g, nil
	}
	version := g.Revision
	if a.Expected != 0 && a.Expected != version {
		return nil, errors.New("revision changed, use goal_get")
	}
	if mutateErr := c.mutate(ctx, &g, row, actor, tool, a); mutateErr != nil {
		return nil, mutateErr
	}
	g.Receipts[key] = digest
	g.Resumed = tool == goalControl && a.Action == goalResume
	if tool == goalControl {
		g.Settling = needsStop(&g)
	}
	if saveErr := c.save(ctx, &g, version); saveErr != nil {
		return nil, saveErr
	}
	c.afterCommand(ctx, &g, tool, a)
	g.History = nil
	g.Receipts = nil
	return g, nil
}

func (c *Goals) afterCommand(ctx context.Context, g *goal.State, tool string, a goal.Command) {
	if g.Settling && tool == goalControl {
		if err := c.settle(ctx, g, c.now()); err != nil {
			c.Logger.WarnContext(ctx, "stop cancelled Goal", "err", err)
		}
	}
	if tool == goalControl && a.Action == goalResume {
		c.Manager.allowGoal(g.Session)
	}
	c.Wake()
}

func (c *Goals) mutate(
	ctx context.Context,
	g *goal.State,
	row store.EngineRow,
	actor, tool string,
	a goal.Command,
) error {
	now := time.Now()
	expired := g.Expire(now)
	if expired {
		g.Settling = true
	}
	if tool == "goal_update" {
		return c.report(ctx, g, actor, a, now)
	}
	if err := c.authorize(ctx, g, row, actor, a); err != nil {
		return err
	}
	switch tool {
	case goalControl:
		if actor != "" && actor != a.Session && (a.Action == "extend" || a.Action == "amend") {
			return errors.New("ask the owner to extend delegated limits")
		}
		// Apply older interrupts before the explicit owner decision. Leave
		// dependency and timer evaluation to the next scheduler pass.
		if a.Action == goalResume && g.Open() {
			if err := c.observeEvents(ctx, g, now); err != nil {
				return err
			}
		}
		return errors.Join(g.Control(a, now))
	case "goal_set":
		return c.establish(ctx, g, row, actor, a, now)
	default:
		return errors.New("unknown goal command")
	}
}

func (c *Goals) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Pass reconciles open executions and returns their earliest deadline.
func (c *Goals) Pass(ctx context.Context, now time.Time) time.Time {
	ids, err := c.DB.GoalSessions(ctx, false)
	if err != nil {
		c.Logger.WarnContext(ctx, "list active goals", "err", err)
		return c.now().Add(callerEventRetry)
	}
	next, wakeErr := c.passWakes(ctx, now)
	if wakeErr != nil {
		c.Logger.WarnContext(ctx, "reconcile wakes", "err", wakeErr)
	}
	retry := wakeErr != nil
	for _, id := range ids {
		due, e := c.reconcile(ctx, id, c.now())
		if e != nil {
			c.Logger.WarnContext(ctx, "reconcile goal", "session", id, "err", e)
			retry = true
		}
		next = soonerOf(next, due)
	}
	if retry {
		next = soonerOf(next, c.now().Add(callerEventRetry))
	}
	return next
}

func (c *Goals) observe(ctx context.Context, g *goal.State, now time.Time) error {
	if err := c.observeEvents(ctx, g, now); err != nil {
		return err
	}
	return c.receive(ctx, g, now)
}

func (c *Goals) observeEvents(ctx context.Context, g *goal.State, now time.Time) error {
	events, err := c.DB.GoalEvents(ctx, g.Session, g.Cursor)
	if err != nil {
		return fmt.Errorf("goal events: %w", err)
	}
	turns, err := c.goalTurns(ctx, g, g.WorkWrites...)
	if err != nil {
		return err
	}
	observeContinuation(g, turns, now)
	for _, e := range events {
		g.Cursor = e.Seq
		switch e.Kind {
		case "engine_interrupt":
			g.Change("paused", "owner interrupted", now)
		case "engine_prompt":
			if !turns.owns(e.WriteID) {
				continue
			}
			if e2 := observePrompt(g, turns, e.WriteID, e.Payload, now); e2 != nil {
				return e2
			}
		case "engine_turn_ended":
			var end struct {
				Failed      bool `json:"isError"`
				Interrupted bool `json:"ownerInterrupted"`
			}
			if err = json.Unmarshal([]byte(e.Payload), &end); err != nil {
				return fmt.Errorf("read turn: %w", err)
			}
			if end.Interrupted || turns.answered(e.Answered) && (!end.Failed || g.Caller == goalOwner) {
				g.End(end.Failed, end.Interrupted, now)
			}
		}
	}
	return nil
}

func (c *Goals) receive(ctx context.Context, g *goal.State, now time.Time) error {
	if g.Status != goalWaiting {
		return nil
	}
	state := "timer"
	if g.Dependency != "" {
		step, e := c.DB.Step(ctx, g.Dependency)
		if e != nil {
			return fmt.Errorf("dependency: %w", e)
		}
		if step.End != "" {
			g.Received = append(g.Received, g.Dependency)
			g.Wake("received step "+g.Dependency+" "+step.End, now)
			return nil
		}
		state = "step " + g.Dependency + " running"
		if step.LoopHeld {
			state = "step " + g.Dependency + " held"
		}
		if step.LoopLimited {
			state = "step " + g.Dependency + " limited"
		}
	}
	if g.WakeID != "" {
		w, e := c.readWake(ctx, g.Session, wakeExplicit, g.WakeID)
		if e != nil {
			return e
		}
		if w == nil {
			return errors.New("missing Goal wake")
		}
		if w.Status != wakePending {
			return c.receiveDecision(ctx, g, w, now)
		}
		// Only the scheduler may settle an explicit wait at its deadline.
		// A pending record can be a stale snapshot after a failed read.
		return nil
	}
	if !g.ReconsiderAt.IsZero() && !now.Before(g.ReconsiderAt) {
		g.Wake("reconsider: "+state, now)
	}
	return nil
}

func (c *Goals) reconcile(ctx context.Context, id string, now time.Time) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	g, err := c.load(ctx, id)
	if err == nil && g.Settling {
		return c.settleDue(ctx, &g, now)
	}
	if err != nil || !g.Open() {
		return time.Time{}, err
	}
	version, cursor := g.Revision, g.Cursor
	if updateErr := c.advance(ctx, &g, now); updateErr != nil {
		return time.Time{}, updateErr
	}
	g.Settling = needsStop(&g)
	if g.Revision != version || cursor != g.Cursor {
		if saveErr := c.save(ctx, &g, version); saveErr != nil {
			return time.Time{}, saveErr
		}
	}
	if !g.Open() {
		if g.Settling {
			return c.settleDue(ctx, &g, now)
		}
		return time.Time{}, nil
	}
	// A settled Director decision can still be held for access. Keep its
	// finite fallback even after it leaves the open schedule list.
	if g.Status == goalWaiting && (g.WakeID == "" || now.Before(g.ReconsiderAt)) {
		return soonerOf(g.Until, g.ReconsiderAt), nil
	}
	if !c.ready(&g) {
		return g.Until, nil
	}
	return g.Until, c.dispatch(ctx, &g, now)
}

func (c *Goals) dispatch(ctx context.Context, g *goal.State, now time.Time) error {
	if ctx.Err() != nil {
		return errors.Join(ctx.Err())
	}
	// The reporting turn may have finished between the usage snapshot and
	// the idle check. Observe its committed usage before spending another turn.
	version := g.Revision
	if err := c.account(ctx, g, now); err != nil {
		return err
	}
	// Accounting can itself cross the wall limit.
	now = c.now()
	g.Expire(now)
	if !g.Open() {
		g.Settling = needsStop(g)
		if err := c.save(ctx, g, version); err != nil {
			return err
		}
		return c.settle(ctx, g, now)
	}
	err := c.deliverContinuation(ctx, g, now)
	if errors.Is(err, ErrSessionBusy) || errors.Is(err, errReceiptRead) {
		if g.Revision != version {
			if saveErr := c.save(ctx, g, version); saveErr != nil {
				return saveErr
			}
		}
		if errors.Is(err, errReceiptRead) {
			return err
		}
		return nil
	}
	if err != nil {
		g.Change(goalBlocked, err.Error(), now)
	} else {
		// Track the queued write even when its start has yet to arrive.
		if e := c.observe(ctx, g, now); e != nil {
			return e
		}
	}
	return c.save(ctx, g, version)
}

func (c *Goals) deliverContinuation(ctx context.Context, g *goal.State, now time.Time) error {
	// A turn with a provisional charge still occupies the remaining
	// allowance until its answer resolves the competing reports.
	if g.TokenBudget > 0 && g.Tokens+g.Allocated >= g.TokenBudget {
		return ErrSessionBusy
	}
	req := DeliverRequest{ID: g.Session, PromptID: nextGoalPrompt(g), Text: g.Prompt(now)}
	if g.Caller == goalOwner {
		return c.Manager.deliverGoal(ctx, req)
	}
	return c.Steps.DeliverChildEnd(ctx, req)
}

func nextGoalPrompt(g *goal.State) string {
	return fmt.Sprintf("goal:%s:%d", g.ID, g.Continuations+1)
}

func openingGoal(id, caller string, s *v1.GoalSpec, now time.Time) (store.GoalWrite, error) {
	if s == nil {
		return store.GoalWrite{}, nil
	}
	if caller == "" {
		return store.GoalWrite{}, errors.New("a delegated Goal needs a session caller")
	}
	var g goal.State
	err := g.Set(
		id,
		caller,
		goal.Spec{
			Objective:   s.Objective,
			Duration:    s.Duration,
			Deadline:    s.Deadline,
			TokenBudget: s.TokenBudget,
			AtLimit:     s.AtLimit,
		},
		now,
	)
	if err != nil {
		return store.GoalWrite{}, fmt.Errorf("opening goal: %w", err)
	}
	return goalWrite(&g, 0)
}

func (c *Goals) report(ctx context.Context, g *goal.State, actor string, a goal.Command, now time.Time) error {
	if actor != "" && actor != a.Session || a.Spec != (goal.Spec{}) {
		return errors.New("only report on your own goal")
	}
	if a.Status == goalWaiting {
		if err := c.validateGoalWait(ctx, g.Session, a); err != nil {
			return err
		}
	}
	if err := g.Report(a, now); err != nil {
		return fmt.Errorf("goal report: %w", err)
	}
	// Late evidence may arrive while an interrupt needs retrying, or
	// be the first observation of expiry. Preserve that stop and never
	// adopt an independent turn just because it supplied late evidence.
	if g.Status == goalLimited || g.Status == goalCancelled {
		return nil
	}
	g.Settling = g.Status == "complete"
	// An owner tool call with an explicit target has no reporting turn.
	if actor == "" {
		return nil
	}
	var err error
	g.WorkWrites, err = c.claimGoalTurn(ctx, g, g.WorkWrites)
	return err
}

func (c *Goals) validateGoalWait(ctx context.Context, session string, a goal.Command) error {
	if a.Dependency != "" {
		step, err := c.DB.Step(ctx, a.Dependency)
		if err != nil || step.Caller != a.Session {
			return errors.New("name a step you commissioned")
		}
	}
	if a.WakeID != "" {
		w, e := c.readWake(ctx, session, wakeExplicit, a.WakeID)
		if e != nil || w == nil || w.Status != wakePending || w.Goal != "" {
			return errors.New("select a pending wake from this session")
		}
	}
	return nil
}

func visible(actor string, g *goal.State) bool {
	return actor == "" || actor == g.Session || actor == g.Caller
}

func (m *Manager) goalBusy(id string) bool {
	// recordLine clears turning before it commits the answer. Do not
	// admit a continuation until accounting can see the finished turn.
	m.mu.Lock()
	live := m.sessions[id]
	m.mu.Unlock()
	if live == nil {
		return false
	}
	live.order.Lock()
	defer live.order.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id] != live || live.turning || live.sending > 0 || live.interrupting || live.closing
}

func (c *Goals) account(ctx context.Context, g *goal.State, now time.Time) error {
	usage, err := c.goalUsage(ctx, g, g.WorkWrites...)
	if err != nil {
		return fmt.Errorf("goal usage: %w", err)
	}
	// Usage may arrive without another session event. Reservations read
	// the saved snapshot and must see the same remaining allowance.
	if g.Tokens != usage.Tokens || g.Requests != usage.Requests || g.Incomplete != usage.Incomplete ||
		(g.Billed == nil) != (usage.Billed == nil) || g.Billed != nil && *g.Billed != *usage.Billed {
		g.Revision++
	}
	g.Tokens, g.Requests, g.Billed, g.Incomplete = usage.Tokens, usage.Requests, usage.Billed, usage.Incomplete
	if g.Open() && g.TokenBudget > 0 && g.Tokens-usage.ProvisionalTokens+g.Allocated >= g.TokenBudget {
		g.Change(goalLimited, "token budget exhausted", now)
	}
	return nil
}

func needsStop(g *goal.State) bool {
	return g.Status == goalLimited || g.Status == goalCancelled && g.Reason != "step ended"
}

func (c *Goals) stopLimited(ctx context.Context, g *goal.State) error {
	if g.Caller != goalOwner {
		return c.Steps.Stop(ctx, g.Session)
	}
	return c.interruptGoal(ctx, g, g.WorkWrites...)
}

// Absorb consumes redundant wakes when the Goal already owns the corresponding continuation.
func (c *Goals) Absorb(ctx context.Context, req DeliverRequest, cron bool) (bool, error) {
	g, err := c.load(ctx, req.ID)
	if err != nil || g.ID == "" {
		if err == nil && protocol.DeliverySession(req.ID) && !c.permitted(ctx, req.ID) {
			return true, nil
		}
		return false, err
	}
	if !cron && g.Open() && g.Dependency != "" && req.PromptID == "step:"+g.Dependency {
		return true, nil
	}
	for _, id := range g.Received {
		if req.PromptID == "step:"+id {
			return true, nil
		}
	}
	if cron {
		return false, nil
	}
	return c.retiredChild(ctx, &g, req.PromptID)
}
func (c *Goals) retiredChild(ctx context.Context, g *goal.State, key string) (bool, error) {
	if strings.HasPrefix(key, "step:") {
		child, e := c.load(ctx, strings.TrimPrefix(key, "step:"))
		if e != nil {
			return false, e
		}
		if child.Parent != "" && (child.Parent != g.ID || !g.Open()) {
			return true, nil
		}
	}
	return false, nil
}

func isGoalCommand(text string) bool {
	name, _, _ := strings.Cut(text, " ")
	return name == "/goal"
}

func (s *service) goalCommand(ctx context.Context, m *v1.SayRequest) (*connect.Response[v1.SayResponse], error) {
	if s.ownerPeer == nil || !s.ownerPeer(ctx) {
		return nil, errors.New("use an authenticated owner client")
	}
	arg := strings.TrimSpace(strings.TrimPrefix(m.Text, "/goal"))
	verb, value, _ := strings.Cut(arg, " ")
	a := goal.Command{Session: m.Id, Operation: m.PromptId}
	tool := goalControl
	switch verb {
	case "", "get":
		tool = "goal_get"
	case "set":
		tool = "goal_set"
		a.Objective = value
	case "pause", "cancel", goalResume:
		a.Action = verb
	case "extend":
		a.Action = verb
		a.Duration = value
	default:
		return nil, errors.New("use /goal set OBJECTIVE, pause, resume, extend DURATION or cancel")
	}
	s.goals.mu.Lock()
	defer s.goals.mu.Unlock()
	if _, err := s.goals.apply(ctx, "", tool, a); err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	return connect.NewResponse(&v1.SayResponse{}), nil
}

func (c *Goals) authorize(ctx context.Context, g *goal.State, row store.EngineRow, actor string, a goal.Command) error {
	if actor != "" && actor == a.Session {
		seq, words, err := c.DB.DesignInstruction(ctx, actor)
		if row.Kind != store.KindEngine || err != nil || seq <= g.Instruction || strings.TrimSpace(words) == "" ||
			words != a.Instruction {
			return errors.New("quote the latest unused owner instruction verbatim or report with goal_update")
		}
		g.Instruction = seq
	}
	return nil
}

func amendGoal(g *goal.State, a goal.Command, now time.Time) error {
	if strings.TrimSpace(a.Objective) == "" {
		return errors.New("supply the new objective")
	}
	if a.Duration != "" || a.Deadline != "" || a.TokenBudget != 0 {
		return errors.New("use extend for bounds")
	}
	g.Objective = a.Objective
	if a.AtLimit != "" {
		g.AtLimit = a.AtLimit
	}
	g.Change(g.Status, "objective amended", now)
	return nil
}

func (m *Manager) allowGoal(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.quiet, id)
}

func (s *Steps) prepareGoal(ctx context.Context, start StepStart, step *StepSession) error {
	if start.Goal == nil {
		return nil
	}
	opening, err := openingGoal(step.ID, start.Caller.Session, start.Goal, s.now())
	if err != nil {
		return err
	}
	var g goal.State
	if err = json.Unmarshal(opening.Data, &g); err != nil {
		return fmt.Errorf("step goal: %w", err)
	}
	if e := s.checkParentGoal(ctx, start, &g, step); e != nil {
		return e
	}
	opening, err = goalWrite(&g, 0)
	if err != nil {
		return err
	}
	step.Ops = append(step.Ops, opening)
	step.Prompt += "\n\n" + g.Prompt(
		s.now(),
	) + " After explicit completion also return the required structured step result."
	return nil
}

func (c *Goals) retire(ctx context.Context, g *goal.State, now time.Time) error {
	if g.Caller == goalOwner {
		return nil
	}
	if protocol.DeliverySession(g.Caller) && !c.permitted(ctx, g.Caller) {
		g.Change(goalCancelled, "parent mandate closed", now)
		return nil
	}
	step, err := c.DB.Step(ctx, g.Session)
	if err != nil {
		return fmt.Errorf("goal step: %w", err)
	}
	if step.End != "" {
		g.Change(goalCancelled, "step ended", now)
		return nil
	}
	parent, err := c.load(ctx, g.Caller)
	if err != nil {
		return err
	}
	parent.Expire(now)
	if g.Parent != "" && (parent.ID != g.Parent || !parent.Open()) {
		g.Change(goalCancelled, "parent goal closed", now)
		return nil
	}
	row, err := c.DB.EngineSession(ctx, g.Caller)
	if err != nil {
		return fmt.Errorf("parent execution: %w", err)
	}
	if row.State == stateStopped {
		g.Change(goalCancelled, "parent stopped", now)
	}
	if row.Kind == store.KindStep {
		caller, e := c.DB.Step(ctx, g.Caller)
		if e != nil {
			return fmt.Errorf("caller step: %w", e)
		}
		if caller.End != "" {
			g.Change(goalCancelled, "parent step ended", now)
		}
	}
	return nil
}

func (s *Steps) checkParentGoal(ctx context.Context, start StepStart, g *goal.State, step *StepSession) error {
	if s.Goals == nil {
		return nil
	}
	parent, e := s.Goals.load(ctx, start.Caller.Session)
	if e != nil {
		return e
	}
	if !parent.Open() {
		return nil
	}
	g.Parent = parent.ID
	parent.Expire(s.now())
	if parent.Status != goalActive ||
		!parent.Until.IsZero() && (g.Until.IsZero() || g.Until.After(parent.Until)) {
		return errors.New("stay inside the caller's active work window")
	}
	if parent.TokenBudget > 0 &&
		(g.TokenBudget == 0 || g.TokenBudget >= parent.TokenBudget-parent.Tokens-parent.Allocated) {
		return errors.New("leave tokens for the caller inside its remaining budget")
	}
	if parent.TokenBudget > 0 {
		version := parent.Revision
		parent.Allocated += g.TokenBudget
		parent.Change(parent.Status, "allocated tokens to "+g.Session, s.now())
		reservation, err := goalWrite(&parent, version)
		if err != nil {
			return err
		}
		step.Ops = append(step.Ops, reservation)
	}
	return nil
}

func (c *Goals) advance(ctx context.Context, g *goal.State, now time.Time) error {
	if retireErr := c.retire(ctx, g, now); retireErr != nil {
		return retireErr
	}
	if g.Open() && !g.Expire(now) {
		if accountErr := c.account(ctx, g, now); accountErr != nil {
			return accountErr
		}
		if g.Open() {
			if observeErr := c.observe(ctx, g, now); observeErr != nil {
				return observeErr
			}
		}
	}
	return nil
}

func (s *stepService) admitGoalStart(ctx context.Context, r *connect.Request[v1.StartStepRequest]) error {
	actor := r.Header().Get(protocol.HeaderSession)
	if r.Msg.Goal == nil {
		return s.ready(actor)
	}
	if s.goals == nil || actor == "" {
		return errors.New("commission Goals from a verified session")
	}
	host := hostrelay.VerifiedSessionHost(ctx, r.Header(), actor)
	if host == "" {
		if err := peer.Authorize(ctx, s.goals.StateDir, actor); err != nil {
			return fmt.Errorf("verify commissioner: %w", err)
		}
	} else if row, err := s.goals.DB.EngineSession(ctx, actor); err != nil || row.Host != host {
		return errors.New("wrong commissioner host")
	}
	if !protocol.DeliverySession(actor) {
		return s.ready(actor)
	}
	return s.admitInvestigation(ctx, actor, r.Msg)
}

func (s *stepService) admitInvestigation(ctx context.Context, actor string, m *v1.StartStepRequest) error {
	if protocol.DeliveryRoleHint(actor) != "Director" || !m.ReadOnly ||
		m.Goal.Duration == "" && m.Goal.Deadline == "" ||
		!s.goals.permitted(ctx, actor) {
		return errors.New("only an active Director may commission a bounded read-only investigation")
	}
	parent, err := s.goals.DB.Step(ctx, actor)
	if err != nil || parent.Workspace != m.Workspace {
		return errors.New("use the Director's commissioned workspace")
	}
	return nil
}

func (c *Goals) permitted(ctx context.Context, actor string) bool {
	return c.Steps.deliveryAllowed != nil && c.Steps.deliveryAllowed(ctx, actor)
}

// A start receipt can arrive without another event waking the scheduler.
func (c *Goals) settleDue(ctx context.Context, g *goal.State, now time.Time) (time.Time, error) {
	err := c.settle(ctx, g, now)
	if err == nil && g.Settling && needsStop(g) {
		return c.now().Add(callerEventRetry), nil
	}
	return time.Time{}, err
}

func (c *Goals) settle(ctx context.Context, g *goal.State, now time.Time) error {
	// Closing the mandate and stopping its turn span a store commit
	// and a provider call. Keep the closed Goal selectable until both succeed.
	version := g.Revision // Final usage may also change the in-memory revision.
	var err error
	switch {
	case needsStop(g):
		err = c.stopLimited(ctx, g)
	case c.Manager.goalBusy(g.Session):
		return nil
	default:
		err = c.account(ctx, g, now)
	}
	if errors.Is(err, errGoalStartPending) {
		return nil
	}
	if err != nil {
		return err
	}
	delete(c.turnIndex, g.Session)
	g.Settling = false
	return c.save(ctx, g, version)
}

func (c *Goals) establish(
	ctx context.Context,
	g *goal.State,
	row store.EngineRow,
	actor string,
	a goal.Command,
	now time.Time,
) error {
	if actor != "" && actor != a.Session {
		return errors.New("only the owner may change a delegated objective")
	}
	if g.Open() {
		return amendGoal(g, a, now)
	}
	if g.Settling && needsStop(g) {
		return errors.New("the previous Goal is still stopping, retry goal_set after settlement")
	}
	if row.Kind != store.KindEngine {
		return errors.New("commission a step goal at step_start")
	}
	if managed, e := c.DB.ManagedGoals(ctx, a.Session); e != nil || !managed {
		return errors.New(
			"cannot verify the prior provider’s Goal settings. Retire any native Goal in its original harness, then migrate explicitly with session start --goal in a fresh session",
		)
	}
	cursor, err := c.DB.GoalCursor(ctx, a.Session)
	if err != nil {
		return fmt.Errorf("goal cursor: %w", err)
	}
	g.Cursor = cursor
	g.Ready = true
	return c.setOwnerGoal(ctx, g, actor, a, now)
}
func (c *Goals) ready(g *goal.State) bool {
	return g.Status == goalActive && g.Ready && g.QueuedWrite == "" && !c.Manager.goalBusy(g.Session) &&
		!c.Manager.waitingAttach(g.Session)
}

// A queued owner continuation can still be discarded. Retain the write
// across cursor advances and restarts until a start or answer consumes it.
func observeContinuation(g *goal.State, turns goalTurns, now time.Time) {
	id := g.QueuedWrite
	if id == "" {
		return
	}
	if turns.owns(id) && turns.pending[id] != 0 && !slices.Contains(turns.running, id) {
		return
	}
	g.QueuedWrite = ""
	if !turns.owns(id) {
		g.Revision++
		return
	}
	g.Continuations++
	g.Ready = false
	g.Change(g.Status, "continued", now)
}

func observePrompt(g *goal.State, turns goalTurns, write, payload string, now time.Time) error {
	var prompt struct {
		ID     string `json:"promptId"`
		Sender string `json:"sender"`
	}
	if err := json.Unmarshal([]byte(payload), &prompt); err != nil {
		return fmt.Errorf("read prompt: %w", err)
	}
	if (prompt.Sender == store.PromptSenderCron || prompt.Sender == store.PromptSenderEvent) &&
		prompt.ID == nextGoalPrompt(g) {
		g.QueuedWrite = write
		observeContinuation(g, turns, now)
		return nil
	}
	g.Ready = false
	return nil
}
