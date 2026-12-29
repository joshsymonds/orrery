package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

const (
	wakePending   = "pending"
	wakeFired     = "fired"
	wakeCancelled = "cancelled"
	wakeExplicit  = "wake"
	wakeCommand   = "command"
	wakeDigest    = "digest"
	wakeRecovery  = "recovery"
)

// A wakeSchedule owns a stable prompt ID. Keep it live through enqueue: a holder
// can discard a queued write. After start, only inspection and retries read it.
type wakeView struct {
	wake.Request
	Status  string        `json:"status"`
	Reason  string        `json:"reason,omitempty"`
	Results []wake.Result `json:"results,omitempty"`
}
type wakeSchedule struct {
	wakeView
	Actor    string          `json:"actor"`
	Kind     string          `json:"kind"`
	Goal     string          `json:"goal,omitempty"`
	Design   string          `json:"design,omitempty"`
	After    int64           `json:"after,omitempty"`
	Scoped   map[string]bool `json:"scopedCommands,omitempty"`
	progress *wakeProgress
	version  int64
	held     []string
}

func wakeKey(actor, kind, id string) string {
	return fmt.Sprintf("wake/%x/%s/%x", sha256.Sum256([]byte(actor)), kind, sha256.Sum256([]byte(id)))
}

func (c *Goals) readWake(ctx context.Context, actor, kind, id string) (*wakeSchedule, error) {
	key := wakeKey(actor, kind, id)
	v, b, err := c.DB.SchedulingRecord(ctx, key)
	if err == nil && v == 0 {
		v, b, err = c.DB.SchedulingRecord(ctx, "settled/"+key)
	}
	if err != nil || v == 0 {
		return nil, errors.Join(err)
	}
	return decodeWake(v, b)
}

func decodeWake(version int64, b []byte) (*wakeSchedule, error) {
	w := &wakeSchedule{version: version}
	if err := json.Unmarshal(b, w); err != nil {
		return nil, fmt.Errorf("read wake: %w", err)
	}
	w.held = w.holdSteps(false)
	return w, nil
}

func (c *Goals) openWakes(ctx context.Context) ([]*wakeSchedule, error) {
	return c.listWakes(ctx, "", nil)
}

func (c *Goals) actorWakes(ctx context.Context, actor string) ([]*wakeSchedule, error) {
	return c.listWakes(ctx, actor, nil)
}

// The scheduler holds mu. A cached snapshot is immutable, including its
// slices. Each pass replaces results on its own copy and reuses a snapshot
// only if the store returns the same version. Drop closed rows immediately.
func (c *Goals) listWakes(ctx context.Context, actor string, cache map[string]wakeSchedule) ([]*wakeSchedule, error) {
	prefix := "wake/"
	if actor != "" {
		prefix += fmt.Sprintf("%x/", sha256.Sum256([]byte(actor)))
	}
	versions := make(map[string]int64, len(cache))
	for k, v := range cache {
		versions[k] = v.version
	}
	rows, err := c.DB.OpenWakes(ctx, prefix, versions)
	if err != nil {
		return nil, fmt.Errorf("open wakes: %w", err)
	}
	out := make([]*wakeSchedule, 0, len(rows))
	for _, row := range rows {
		w := cache[row.Key]
		if w.version != row.Version {
			value, e := decodeWake(row.Version, row.Data)
			if e != nil {
				return nil, e
			}
			w = *value
			if cache != nil {
				cache[row.Key] = w
			}
		}
		delete(versions, row.Key)
		out = append(out, &w)
	}
	for key := range versions {
		delete(cache, key)
	}
	return out, nil
}

// A Director can lose access between evaluation and prompt start. Delay
// permanent receipts for all members until that decision is consumed.
func (w *wakeSchedule) revocable() bool {
	return w.DesignID != "" || len(w.Scoped) > 0
}

// At registration, reserve ordinary step delivery. When a Design trigger
// can still be withdrawn, retain only the terminal members of its decision
// until the prompt starts. Later completions are immediately independent.
func (w *wakeSchedule) holdSteps(finish bool) []string {
	if finish || w.Kind != wakeExplicit {
		return nil
	}
	if w.Status == wakePending {
		return w.Steps
	}
	if !w.revocable() {
		return nil
	}
	var held []string
	for _, r := range w.Results {
		if id, ok := strings.CutPrefix(r.Ref, "step:"); ok && r.Terminal {
			held = append(held, id)
		}
	}
	return held
}

func (w *wakeSchedule) coverage(op *store.WakeWrite) {
	held := w.holdSteps(op.Finished)
	if w.version == 0 {
		op.Hold = held
	} else if len(held) != len(w.held) {
		keep := make(map[string]bool, len(held))
		for _, id := range held {
			keep[id] = true
		}
		for _, id := range w.held {
			if !keep[id] {
				op.Release = append(op.Release, id)
			}
		}
	}
	if w.Status == wakePending || w.Status == wakeCancelled ||
		(w.revocable() || w.Kind == wakeCommand) && !op.Finished {
		return
	}
	for _, r := range w.Results {
		if r.Terminal {
			op.Results = append(op.Results, r.Ref)
		}
	}
}

func (w *wakeSchedule) write(finish bool) (store.WakeWrite, error) {
	b, err := json.Marshal(w)
	if err != nil {
		return store.WakeWrite{}, fmt.Errorf("encode wake: %w", err)
	}
	op := store.WakeWrite{
		Session:  w.Actor,
		Key:      wakeKey(w.Actor, w.Kind, w.ID),
		Version:  w.version + 1,
		Data:     b,
		Finished: finish,
	}
	w.coverage(&op)
	return op, nil
}

func (c *Goals) saveWake(
	ctx context.Context,
	w *wakeSchedule,
	now time.Time,
	finish bool,
	extra ...store.EngineOp,
) error {
	if !finish && w.Status != wakePending && w.After == 0 {
		after, e := c.DB.GoalCursor(ctx, w.Actor)
		if e != nil {
			return fmt.Errorf("wake cursor: %w", e)
		}
		w.After = after
	}
	op, err := w.write(finish)
	if err != nil {
		return err
	}
	if err = c.DB.ApplyEngine(ctx, append(extra, op), now); err != nil {
		return fmt.Errorf("commit wake: %w", err)
	}
	w.held = w.holdSteps(finish)
	w.version++
	return nil
}

func (c *Goals) wakeRPC(
	ctx context.Context,
	actor string,
	msg *v1.ApplyGoalRequest,
) (*connect.Response[v1.ApplyGoalResponse], error) {
	var r wake.Request
	d := json.NewDecoder(strings.NewReader(msg.Arguments))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		return nil, errors.New("supply one wake request")
	}
	if msg.Tool == wakeWhen && len(r.Steps) > 0 {
		c.stepDelivery.Lock()
		defer c.stepDelivery.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out, err := c.wakeAction(ctx, actor, msg.Tool, r)
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("wake response: %w", err)
	}
	return connect.NewResponse(&v1.ApplyGoalResponse{Result: string(b)}), nil
}

func (c *Goals) wakeAction(ctx context.Context, actor, tool string, r wake.Request) (any, error) {
	register := tool == wakeWhen
	if err := c.authorizeWake(ctx, actor, register, r); err != nil {
		return nil, err
	}
	now := time.Now()
	if register {
		return c.registerWake(ctx, actor, r, now)
	}
	if !reflect.DeepEqual(r, wake.Request{ID: r.ID}) {
		return nil, errors.New("supply only the wake id")
	}
	if tool == "wake_cancel" {
		return c.cancelWake(ctx, actor, r.ID, now)
	}
	return c.inspectWake(ctx, actor, r.ID)
}

// A stored decision may predate a pause or transfer. Its reason can name
// a command and its outcome too. Keep the durable decision for resume.
func (c *Goals) visibleWake(ctx context.Context, w *wakeSchedule) (wakeView, error) {
	v := w.wakeView
	results, err := c.visibleResults(ctx, w)
	if err != nil && connect.CodeOf(err) != connect.CodePermissionDenied {
		return wakeView{}, err
	}
	if len(results) != len(v.Results) {
		v.Results = results
		if v.Reason != "" && v.Status != wakeCancelled {
			v.Reason = "Director command result unavailable"
		}
	}
	return v, nil
}

func (c *Goals) inspectWake(ctx context.Context, actor, id string) (any, error) {
	if id != "" {
		w, e := c.readWake(ctx, actor, wakeExplicit, id)
		if w == nil && e == nil {
			w, e = c.readWake(ctx, actor, wakeDigest, id)
		}
		if e != nil || w == nil {
			return nil, errors.New("unknown wake id")
		}
		return c.visibleWake(ctx, w)
	}
	return c.inspectWakes(ctx, actor)
}

func (c *Goals) inspectWakes(ctx context.Context, actor string) (map[string]any, error) {
	ws, err := c.actorWakes(ctx, actor)
	if err != nil {
		return nil, err
	}
	views := []wakeView{}
	for _, w := range ws {
		if w.Actor == actor && w.Kind == wakeExplicit && w.Status == wakePending {
			view, e := c.visibleWake(ctx, w)
			if e != nil {
				return nil, e
			}
			views = append(views, view)
		}
	}
	out := map[string]any{"waits": views}
	debt, e := c.readWake(ctx, actor, wakeRecovery, wakeRecovery)
	if e != nil {
		return nil, e
	}
	if debt != nil {
		out["recovery"] = debt.wakeView
	}
	held, e := c.cronRecovery(ctx, actor)
	if e != nil {
		return nil, e
	}
	if len(held) > 0 {
		out["cronRecovery"] = held
	}
	return out, nil
}

func digestID(id string) bool {
	sum, ok := strings.CutPrefix(id, "steps-")
	if !ok || len(sum) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(sum)
	return err == nil && strings.ToLower(sum) == sum
}

func (c *Goals) registerWake(ctx context.Context, actor string, r wake.Request, now time.Time) (wakeView, error) {
	if err := wake.Validate(r); err != nil {
		return wakeView{}, fmt.Errorf("wake: %w", err)
	}
	// Match the omitempty representation used by durable requests.
	if len(r.Commands) == 0 {
		r.Commands = nil
	}
	if len(r.Steps) == 0 {
		r.Steps = nil
	}
	prior, err := c.readWake(ctx, actor, wakeExplicit, r.ID)
	if err != nil {
		return wakeView{}, err
	}
	if prior != nil {
		if !reflect.DeepEqual(prior.Request, r) {
			return wakeView{}, errors.New("wake id already used with other arguments")
		}
		return c.visibleWake(ctx, prior)
	}
	// Protect both registration orders while preserving retries of existing IDs.
	if digestID(r.ID) {
		return wakeView{}, errors.New("wake id reserved for a step digest")
	}
	w := &wakeSchedule{Actor: actor, Kind: wakeExplicit, wakeView: wakeView{Request: r, Status: wakePending}}
	if r.DesignID != "" {
		fingerprint, allowed, _, e := c.Design(ctx, actor, r.DesignID)
		if e != nil || !allowed {
			return wakeView{}, errors.New("select a Design you direct")
		}
		w.Design = fingerprint
	}
	if scopeErr := c.commandScopes(ctx, w); scopeErr != nil {
		return wakeView{}, scopeErr
	}
	results, err := c.wakeResults(ctx, w)
	if err != nil {
		return wakeView{}, err
	}
	w.Results = results
	ops, err := c.bindGoal(ctx, w, now)
	if err != nil {
		return wakeView{}, err
	}
	if saveErr := c.saveWake(ctx, w, now, false, ops...); saveErr != nil {
		return wakeView{}, saveErr
	}
	c.rememberProgress(w)
	c.Wake()
	return w.wakeView, nil
}

func (c *Goals) cancelWake(ctx context.Context, actor, id string, now time.Time) (wakeView, error) {
	w, err := c.readWake(ctx, actor, wakeExplicit, id)
	if err != nil {
		return wakeView{}, err
	}
	if w == nil {
		return wakeView{}, errors.New("unknown wake id")
	}
	if w.Status != wakePending {
		return c.visibleWake(ctx, w)
	}
	if len(w.Steps) > 0 {
		if e := c.refreshPendingSteps(ctx, w); e != nil {
			return wakeView{}, e
		}
	}
	w.Status, w.Reason = wakeCancelled, "wait cancelled"
	if saveErr := c.saveWake(ctx, w, now, true); saveErr != nil {
		return wakeView{}, saveErr
	}
	c.Wake()
	if c.WakeCaller != nil {
		c.WakeCaller()
	}
	return c.visibleWake(ctx, w)
}

// CommandPending registers only the original asynchronous obligation. A
// recovered submission and a later command read cannot create a second one.
func (c *Goals) CommandPending(ctx context.Context, actor, operation string) error {
	if actor == "" || protocol.DeliverySession(actor) {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prior, err := c.readWake(ctx, actor, wakeCommand, operation)
	if prior != nil || err != nil {
		return err
	}
	w := &wakeSchedule{
		Actor:    actor,
		Kind:     wakeCommand,
		wakeView: wakeView{Request: wake.Request{ID: operation, Commands: []string{operation}}, Status: wakePending},
	}
	if scopeErr := c.commandScopes(ctx, w); scopeErr != nil {
		return scopeErr
	}
	if saveErr := c.saveWake(ctx, w, time.Now(), false); saveErr != nil {
		return saveErr
	}
	c.Wake()
	return nil
}

func (c *Goals) authorizeWake(ctx context.Context, actor string, register bool, r wake.Request) error {
	if actor == "" || protocol.DeliverySession(actor) {
		return errors.New("use a conversation or an ordinary step that can yield")
	}
	row, err := c.DB.EngineSession(ctx, actor)
	if err != nil {
		return fmt.Errorf("wake session: %w", err)
	}
	switch row.Kind {
	case store.KindEngine:
		if register {
			return c.authorizeConversationWake(ctx, actor, r)
		}
	case store.KindStep:
		step, e := c.DB.Step(ctx, actor)
		if e != nil || step.End != "" {
			return errors.New("use an open ordinary step")
		}
	default:
		return errors.New("this session cannot yield")
	}
	return nil
}

// Legacy conversations can group their own ordinary completions. Only
// asynchronous commands have a delivery obligation. Its settled record
// also identifies the operation on retries and late registration.
func (c *Goals) authorizeConversationWake(ctx context.Context, actor string, r wake.Request) error {
	group := len(r.Steps)+len(r.Commands) > 0 && r.DesignID == "" && r.At == "" && r.ReconsiderAt == ""
	if group && len(r.Commands) == 0 {
		return nil
	}
	managed, err := c.DB.ManagedGoals(ctx, actor)
	if err != nil || !managed && !group {
		return errors.New("use a managed conversation")
	}
	if managed {
		return nil
	}
	for _, id := range r.Commands {
		w, e := c.readWake(ctx, actor, wakeCommand, id)
		if e != nil {
			return e
		}
		if w == nil {
			return errors.New("select your asynchronous commands")
		}
	}
	return nil
}

func (c *Goals) bindGoal(ctx context.Context, w *wakeSchedule, now time.Time) ([]store.EngineOp, error) {
	if w.ReconsiderAt == "" {
		return nil, nil
	}
	g, e := c.load(ctx, w.Actor)
	if e != nil {
		return nil, e
	}
	version := g.Revision
	if g.Status != goalActive || g.Expire(now) {
		return nil, errors.New("reconsiderAt needs an active Goal")
	}
	if e = g.Report(goal.Command{Status: goalWaiting, WakeID: w.ID, ReconsiderAt: w.ReconsiderAt}, now); e != nil {
		return nil, fmt.Errorf("goal wait: %w", e)
	}
	g.WorkWrites, e = c.claimGoalTurn(ctx, &g, g.WorkWrites)
	if e != nil {
		return nil, e
	}
	op, e := goalWrite(&g, version)
	if e != nil {
		return nil, e
	}
	w.Goal = g.ID
	return []store.EngineOp{op}, nil
}

// Remember which immutable results still require a live authorization check.
func (c *Goals) commandScopes(ctx context.Context, w *wakeSchedule) error {
	if c.CommandScope == nil {
		return nil
	}
	for _, id := range w.Commands {
		scoped, err := c.CommandScope(ctx, w.Actor, id)
		if err != nil {
			return fmt.Errorf("command scope: %w", err)
		}
		if scoped {
			if w.Scoped == nil {
				w.Scoped = make(map[string]bool)
			}
			w.Scoped[id] = true
		}
	}
	return nil
}
