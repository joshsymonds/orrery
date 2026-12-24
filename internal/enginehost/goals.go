package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// Goals serializes decisions with dispatch. Prompt IDs survive lost acknowledgments.
type Goals struct {
	mu       sync.Mutex
	DB       *store.Store
	Manager  *Manager
	StateDir string
	Wake     func()
	Logger   *slog.Logger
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
	return store.GoalWrite{ID: g.Session, Version: g.Revision, Active: g.Open(), Data: data}, errors.Join(err)
}

func (c *Goals) save(ctx context.Context, g *goal.State, version int64) error {
	op, err := goalWrite(g, version)
	if err != nil {
		return err
	}
	return errors.Join(c.DB.ApplyEngine(ctx, []store.EngineOp{op}, time.Now()))
}

func (c *Goals) ApplyGoal(ctx context.Context, r *connect.Request[v1.ApplyGoalRequest]) (*connect.Response[v1.ApplyGoalResponse], error) {
	actor := r.Header().Get(protocol.HeaderSession)
	host := hostrelay.VerifiedSessionHost(ctx, r.Header(), actor)
	if host == "" || actor == "" {
		if err := peer.Authorize(ctx, c.StateDir, actor); err != nil {
			return nil, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
		}
	} else if row, err := c.DB.EngineSession(ctx, actor); err != nil || row.Host != host {
		return nil, errors.New("wrong session host")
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
	if actor != "" && actor != a.Session && actor != g.Caller {
		return nil, errors.New("target your own session or commissioned step")
	}
	if tool == "goal_get" {
		g.Receipts = nil
		return g, nil
	}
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
	if err = c.mutate(ctx, &g, row, actor, tool, a); err != nil {
		return nil, err
	}
	g.Receipts[key] = digest
	if err = c.save(ctx, &g, version); err != nil {
		return nil, err
	}
	c.Wake()
	g.Receipts = nil
	return g, nil
}

func (c *Goals) mutate(ctx context.Context, g *goal.State, row store.EngineRow, actor, tool string, a goal.Command) error {
	now := time.Now()
	g.Expire(now)
	if tool == "goal_update" {
		if actor != "" && actor != a.Session || a.Spec != (goal.Spec{}) {
			return errors.New("only report on your own goal")
		}
		if a.Status == "waiting" {
			step, err := c.DB.Step(ctx, a.Dependency)
			if err != nil || step.Caller != a.Session {
				return errors.New("name a step you commissioned")
			}
		}
		return errors.Join(g.Report(a, now))
	}
	if actor != "" && actor == a.Session {
		seq, words, err := c.DB.DesignInstruction(ctx, actor)
		if row.Kind != store.KindEngine || err != nil || seq <= g.Instruction || strings.TrimSpace(words) == "" || words != a.Instruction {
			return errors.New("quote the latest unused owner instruction verbatim or report with goal_update")
		}
		g.Instruction = seq
	}
	switch tool {
	case "goal_control":
		if actor != "" && actor != a.Session && a.Action == "extend" {
			return errors.New("ask the owner to extend delegated limits")
		}
		return errors.Join(g.Control(a, now))
	case "goal_set":
		if g.ID != "" {
			return errors.New("goal already established, use goal_control")
		}
		if row.Kind != store.KindEngine {
			return errors.New("commission a step goal at step_start")
		}
		cursor, err := c.DB.GoalCursor(ctx, a.Session)
		if err != nil {
			return fmt.Errorf("goal cursor: %w", err)
		}
		g.Cursor = cursor
		g.Ready = row.State != string(protocol.StateWorking)
		return errors.Join(g.Set(a.Session, "owner", a.Spec, now))
	default:
		return errors.New("unknown goal command")
	}
}

func (c *Goals) Pass(ctx context.Context, now time.Time) time.Time {
	ids, err := c.DB.GoalSessions(ctx, false)
	if err != nil {
		c.Logger.WarnContext(ctx, "list active goals", "err", err)
		return now.Add(time.Minute)
	}
	var next time.Time
	for _, id := range ids {
		due, e := c.reconcile(ctx, id, now)
		if e != nil {
			c.Logger.WarnContext(ctx, "reconcile goal", "session", id, "err", e)
			due = now.Add(time.Minute)
		}
		next = soonerOf(next, due)
	}
	return next
}

func (c *Goals) observe(ctx context.Context, g *goal.State, now time.Time) error {
	events, err := c.DB.GoalEvents(ctx, g.Session, g.Cursor)
	if err != nil {
		return fmt.Errorf("goal events: %w", err)
	}
	for _, e := range events {
		g.Cursor = e.Seq
		switch e.Kind {
		case "engine_interrupt":
			g.Change("paused", "owner interrupted", now)
		case "engine_prompt":
			g.Ready = false
		case "engine_turn_ended":
			var end struct {
				Failed      bool `json:"isError"`
				Interrupted bool `json:"ownerInterrupted"`
			}
			if err = json.Unmarshal([]byte(e.Payload), &end); err != nil {
				return fmt.Errorf("read turn: %w", err)
			}
			g.End(end.Failed, end.Interrupted, now)
		}
	}
	if g.Status == "waiting" {
		step, e := c.DB.Step(ctx, g.Dependency)
		if e != nil {
			return fmt.Errorf("dependency: %w", e)
		}
		if step.End != "" {
			g.Change("active", "received step "+g.Dependency+" "+step.End, now)
			g.Dependency = ""
			g.Ready = true
		}
	}
	return nil
}

func (c *Goals) reconcile(ctx context.Context, id string, now time.Time) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	g, err := c.load(ctx, id)
	if err != nil || !g.Open() {
		return time.Time{}, err
	}
	version, cursor := g.Revision, g.Cursor
	if !g.Expire(now) {
		if err = c.observe(ctx, &g, now); err != nil {
			return time.Time{}, err
		}
	}
	if g.Revision != version || cursor != g.Cursor {
		if err = c.save(ctx, &g, version); err != nil {
			return time.Time{}, err
		}
	}
	if !g.Open() {
		return time.Time{}, nil
	}
	if g.Status != "active" || !g.Ready {
		return g.Until, nil
	}
	return g.Until, c.dispatch(ctx, &g, now)
}

func (c *Goals) dispatch(ctx context.Context, g *goal.State, now time.Time) error {
	key := fmt.Sprintf("goal:%s:%d", g.ID, g.Continuations+1)
	text := g.Prompt(now)
	var err error
	if g.Caller == "owner" {
		err = c.Manager.DeliverCron(ctx, DeliverRequest{ID: g.Session, PromptID: key, Text: text})
	} else {
		err = c.Manager.Continue(ctx, g.Session, StepPrompt{PromptID: key, Text: text})
	}
	if errors.Is(err, ErrSessionBusy) {
		return nil
	}
	version := g.Revision
	if err != nil {
		g.Change("blocked", err.Error(), now)
	} else {
		g.Continuations++
		g.Ready = false
		g.Change("active", "continued", now)
	}
	return c.save(ctx, g, version)
}

func openingGoal(id, caller string, s *v1.GoalSpec, now time.Time) (store.GoalWrite, error) {
	if s == nil {
		return store.GoalWrite{}, nil
	}
	if caller == "" {
		return store.GoalWrite{}, errors.New("a delegated Goal needs a session caller")
	}
	var g goal.State
	err := g.Set(id, caller, goal.Spec{Objective: s.Objective, Duration: s.Duration, Deadline: s.Deadline, TokenBudget: s.TokenBudget, AtLimit: s.AtLimit}, now)
	if err != nil {
		return store.GoalWrite{}, fmt.Errorf("opening goal: %w", err)
	}
	return goalWrite(&g, 0)
}

func (c *Goals) holdStep(ctx context.Context, id string) bool {
	g, err := c.load(ctx, id)
	if err != nil {
		c.Logger.ErrorContext(ctx, "read step goal", "err", err)
		return true
	}
	if !g.Open() {
		return false
	}
	c.Wake()
	return true
}
