package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetRulingConfig selects the independent admission driver. The broker owns
// the queue and incident storage. The driver owns judge invocation, not grants.
type FleetRulingConfig struct {
	Queue     fleet.RulingQueue
	Incidents fleet.Incidents
	Judge     fleet.Judge // optional replacement for Steps, e.g. a recording judge
	CanShed   bool        // only with a fenced stop adapter behind Apply
	Capacity  bool        // authorize existing class launch and retirement controls
	// Guidance resolves a project to its trusted repository. Never take paths from a model or diagnostic.
	Guidance func(project string) (GuidanceSource, bool)
}

// JudgeFleet calls only the configured judge. Even a successful batch is a
// proposal: the broker must compare and commit it before any effect. Discard
// partial returns on failure, including a return for a different board.
func (f *FleetWarden) JudgeFleet(ctx context.Context, board fleet.BoardPage) (fleet.Batch, error) {
	cfg := f.cfg.Rulings
	if cfg == nil || cfg.Queue == nil || cfg.Incidents == nil || cfg.Judge == nil {
		return fleet.Batch{}, fleet.ErrRulingsUnavailable
	}
	batch, err := cfg.Judge(ctx, board, cfg.Queue)
	if err != nil {
		return fleet.Batch{}, fmt.Errorf("judge fleet snapshot %q: %w", board.Snapshot.ID, err)
	}
	if board.Snapshot.ID == "" || batch.Snapshot != board.Snapshot {
		return fleet.Batch{}, fleet.ErrStaleRuling
	}
	return batch, nil
}

// FleetRuled checks construction, not availability. Command gates must see
// the same mode as their underlying broker and keep using Acquire so that
// the command's queue and placement observers still receive its events.
func FleetRuled(pools PoolCommands) bool {
	selected, ok := pools.(interface{ Ruled() bool })
	return ok && selected.Ruled()
}

func (q *commandQueue) Ruled() bool { return FleetRuled(q.PoolCommands) }

// Notify is the post-commit nudge. It never reads the broker synchronously.
func (f *FleetWarden) Notify(ctx context.Context, lane fleet.Lane) {
	f.Wake(ctx, grants.FleetWake{Why: string(lane), At: f.cfg.Now()})
}

// Only rejoin open steps. Never replay a completed capacity effect after a crash.
func (f *FleetWarden) resumeRuling(ctx context.Context) error {
	if f.cfg.Store != nil && f.cfg.Steps != nil {
		rows, err := f.cfg.Store.OpenSteps(ctx)
		if err != nil {
			return fmt.Errorf("find open fleet step: %w", err)
		}
		for _, row := range rows {
			if isFleetDecision(row) {
				f.mu.Lock()
				if !f.closed {
					f.resume = &row
					f.driveLocked(ctx)
				}
				f.mu.Unlock()
				return nil
			}
		}
	}
	return f.wakeDue(ctx)
}

func (f *FleetWarden) wakeDue(ctx context.Context) error {
	if f.cfg.Rulings.Incidents == nil {
		return fleet.ErrRulingsUnavailable
	}
	pending, err := f.cfg.Rulings.Incidents.Pending(ctx)
	if err != nil {
		return fmt.Errorf("pending fleet reasons: %w", err)
	}
	for _, reason := range pending {
		if !reason.Due.After(f.cfg.Now()) {
			f.Notify(ctx, reason.Lane)
			break
		}
	}
	return nil
}

const fleetPageSize = 16

// Follow the immutable cursor, not the broker's current head. Selection and guidance
// span all projects, including those that don't fit on the first page.
func (f *FleetWarden) fleetView(ctx context.Context, first fleet.BoardPage) (*fleetView, error) {
	if first.Snapshot.ID == "" {
		return nil, fleet.ErrStaleRuling
	}
	view := &fleetView{BoardPage: first}
	seen := make(map[string]bool)
	for view.Next != "" {
		if seen[view.Next] {
			return nil, errors.New("repeated fleet snapshot cursor")
		}
		seen[view.Next] = true
		page, err := f.cfg.Rulings.Queue.FleetPage(ctx, fleet.PageRequest{
			Snapshot: first.Snapshot, Cursor: view.Next, Limit: fleetPageSize,
		})
		if err != nil {
			return nil, fmt.Errorf("read fleet detail: %w", err)
		}
		if page.Snapshot != first.Snapshot {
			return nil, fleet.ErrStaleRuling
		}
		view.Waiting = append(view.Waiting, page.Waiting...)
		view.Running = append(view.Running, page.Running...)
		view.Leases = append(view.Leases, page.Leases...)
		view.OperatorHolds = append(view.OperatorHolds, page.OperatorHolds...)
		view.Holds = append(view.Holds, page.Holds...)
		view.Reasons = append(view.Reasons, page.Reasons...)
		view.Signals = append(view.Signals, page.Signals...)
		view.Next = page.Next
	}
	return view, nil
}

func isFleetDecision(row store.StepRow) bool {
	return row.Task == fleetWardenTask && row.Role == fleetWardenStepRole && strings.HasPrefix(row.Prompt, fleetHeader)
}

func (f *FleetWarden) restoreView(ctx context.Context, row store.StepRow) (*fleetView, error) {
	var pin fleetPin
	line, _, _ := strings.Cut(strings.TrimPrefix(row.Prompt, fleetHeader), "\n")
	if err := json.Unmarshal([]byte(line), &pin); err != nil {
		return nil, fmt.Errorf("read stored fleet pin: %w", err)
	}
	if f.cfg.Rulings == nil || f.cfg.Rulings.Queue == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	page, err := f.cfg.Rulings.Queue.FleetPage(ctx, fleet.PageRequest{Snapshot: pin.Ref, Limit: fleetPageSize})
	if err != nil {
		return nil, fmt.Errorf("recover fleet snapshot: %w", err)
	}
	if pin.Ref != page.Snapshot {
		return nil, fleet.ErrStaleRuling
	}
	view, err := f.fleetView(ctx, page)
	if err != nil {
		return nil, err
	}
	view.pin = pin
	if pin.Capacity != "" {
		if f.cfg.Broker == nil {
			return nil, fleet.ErrRulingsUnavailable
		}
		current, capacity := f.choicePin(f.cfg.Broker.FleetBoard())
		if current.Capacity != pin.Capacity {
			return nil, fleet.ErrStaleRuling
		}
		view.capacity = capacity
	}
	return view, nil
}

// ReadoptCheck restores the step's detail reader and checks from its durable pin.
// The consuming driver independently checks the final row, even on re-adoption.
func (f *FleetWarden) ReadoptCheck(
	ctx context.Context,
	row store.StepRow,
) (func(context.Context, json.RawMessage) []string, error) {
	if !isFleetDecision(row) {
		return nil, errors.New("not a pinned fleet ruling step")
	}
	view, err := f.restoreView(ctx, row)
	if err != nil {
		return nil, err
	}
	return f.decisionCheck(view), nil
}

func (f *FleetWarden) driveRuling(ctx context.Context, work fleetWork) {
	if err := f.rule(ctx, work); err != nil && ctx.Err() == nil {
		f.recoverRuling(ctx, err)
	}
}

// The injected judge and real step meet at exactly the same validation and
// commit boundary. No attempt to salvage part of a refused batch.
func (f *FleetWarden) rule(ctx context.Context, work fleetWork) error {
	cfg := f.cfg.Rulings
	if cfg.Queue == nil || cfg.Incidents == nil {
		return fleet.ErrRulingsUnavailable
	}
	if work.resume != nil {
		view, err := f.restoreView(ctx, *work.resume)
		if err != nil {
			return err
		}
		if finishErr := f.finishRuling(ctx, work.resume.ID, view); finishErr != nil {
			return finishErr
		}
		return f.wakeDue(ctx)
	}
	// Drain the nudge, not the reasons. An arrival during model work
	// must get a new wake even if this snapshot goes stale or times out.
	if _, err := cfg.Incidents.Pending(ctx); err != nil {
		return fmt.Errorf("drain fleet incidents: %w", err)
	}
	first, err := cfg.Queue.Snapshot(ctx, fleetPageSize)
	if err != nil {
		return fmt.Errorf("fleet snapshot unavailable: %w", err)
	}
	view, err := f.fleetView(ctx, first)
	if err != nil {
		return err
	}
	if cfg.Judge != nil {
		batch, judgeErr := f.JudgeFleet(ctx, first)
		if judgeErr != nil {
			return fmt.Errorf("judge unavailable or failed: %w", judgeErr)
		}
		return f.applyDecision(ctx, view, batch)
	}
	step, err := f.startOn(ctx, work, view)
	if err != nil {
		return fmt.Errorf("judge unavailable: %w", err)
	}
	return f.finishRuling(ctx, step, view)
}

func (f *FleetWarden) finishRuling(ctx context.Context, step string, view *fleetView) error {
	row, err := f.await(ctx, step)
	if err != nil {
		return err
	}
	if row.ID != step || row.End != stepLoopEndDone {
		return fmt.Errorf("fleet step %s failed or gave no decision (%s)", step, row.End)
	}
	answer, err := f.decodeDecision(view, json.RawMessage(row.Result))
	if err != nil {
		return fmt.Errorf("invalid fleet response: %w", err)
	}
	if applyErr := f.applyDecision(ctx, view, answer.Batch); applyErr != nil {
		return applyErr
	}
	if answer.Choice != nil {
		if refused := f.finishChoice(context.WithoutCancel(ctx), row, *answer.Choice); refused != "" {
			return fmt.Errorf("fleet %s refused: %w", answer.Choice.Choice, errors.New(refused))
		}
	}
	return nil
}

func (f *FleetWarden) applyDecision(ctx context.Context, view *fleetView, batch fleet.Batch) error {
	if err := f.checkBatch(view, batch); err != nil {
		return fmt.Errorf("invalid batch: %w", err)
	}
	effects, err := f.cfg.Rulings.Queue.Apply(ctx, batch)
	if err != nil {
		return fmt.Errorf("fleet batch refused: %w", err)
	}
	if len(effects.Changed) != 0 {
		return fmt.Errorf("fleet facts changed: %s: %s", effects.Changed[0].Code, effects.Changed[0].Summary)
	}
	if view.needsLook(batch) {
		f.recoverRuling(ctx, errors.New("pending fleet demand or uncovered wake reasons"))
	}
	return nil
}

// Keep transport, launcher and model error payloads out of the durable board.
// Stale comparisons and the public Changed diagnostics are safe to describe.
func recoverySummary(cause error) string {
	if errors.Is(cause, fleet.ErrStaleRuling) {
		return "stale fleet ruling refused; read a new snapshot"
	}
	if inner := errors.Unwrap(cause); inner != nil {
		return fleetExcerpt(strings.TrimSuffix(cause.Error(), ": "+inner.Error()))
	}
	return fleetExcerpt(cause.Error())
}

// Incidents owns the durable clock. A failed write leaves the original demand
// unacknowledged and also arms a local nudge while the store is unavailable.
func (f *FleetWarden) recoverRuling(ctx context.Context, cause error) {
	ctx = context.WithoutCancel(ctx)
	f.cfg.Logger.WarnContext(ctx, "fleet needs another look", "err", cause)
	id, err := newSessionID()
	if err == nil && f.cfg.Rulings.Incidents != nil {
		now := f.cfg.Now()
		err = f.cfg.Rulings.Incidents.Raise(ctx, fleet.Reason{
			ID: id, IncidentID: id, Lane: fleet.Distress, Raised: now, Due: now.Add(evidenceSubscribeRetry),
			Cause: "fleet ruling recovery", Explanation: recoverySummary(cause),
		})
		if err == nil {
			return
		}
	}
	f.cfg.Logger.ErrorContext(ctx, "cannot persist fleet recovery look", "err", err)
	f.lookAfter(ctx, int(evidenceSubscribeRetry/time.Second))
}

// RuledControllerConfig is an explicit construction path, not a deployment
// switch. Broker.Store is both the grant store and ruling journal. Resolve,
// Reoffer and shell lookup are trusted controller ports, not RPC parameters.
type RuledControllerConfig struct {
	Broker    grants.Config
	Inventory fleet.FreshInventory
	Ingress   FleetIngress
	Shell     ShellPools
	Shed      FleetShed
	PreStart  func(context.Context, fleet.Use) error
	Driver    FleetWardenConfig
	Watchdog  WardenConfig
	Steps     StepsConfig
	Checks    NodeChecksConfig
	Commands  CommandRunsConfig
	cutover   *fleetCutover
}

// RuledController exposes the shared ports to the listener, build runner,
// capture and evidence services. The caller owns the store and sessions.
type RuledController struct {
	closeRecovery func()
	transportOnce sync.Once
	Broker        *grants.Broker
	Managed       *FleetIngress
	Shell         *ShellPools
	Fleet         *FleetWarden
	Watchdog      *Warden
	Steps         *Steps
	Checks        *NodeChecks
	Commands      *CommandRuns
	Live          *LiveRuns
}

// The broker can report process and launcher events before the step drivers
// have resumed. These wakes, unlike journal notifications, have no durable
// inbox to drain. Publish the receiver and forward the backlog in order.
type controllerRelay[T any] struct {
	mu      sync.Mutex
	send    func(T)
	pending []T
}

func (r *controllerRelay[T]) wake(event T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.send == nil {
		r.pending = append(r.pending, event)
		return
	}
	r.send(event)
}

func (r *controllerRelay[T]) connect(send func(T)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.send = send
	for _, event := range r.pending {
		send(event)
	}
	r.pending = nil
}

// OpenRuledController publishes no ingress until restoration and timer
// recovery succeed. Neither restoration nor the caller waits for the judge.
func OpenRuledController(ctx context.Context, cfg RuledControllerConfig) (*RuledController, error) {
	st, clk := cfg.Broker.Store, cfg.Broker.Clock
	if st == nil || clk == nil || cfg.Ingress.Binder == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	controller := &RuledController{Managed: &cfg.Ingress, Shell: &cfg.Shell}
	var processes controllerRelay[grants.WardenWake]
	var launches controllerRelay[grants.FleetWake]
	var driver atomic.Pointer[FleetWarden]
	canShed := cfg.Shed.Lookup != nil && cfg.Shed.Keep != nil
	rc := &grants.RulingConfig{
		Journal:   st,
		Binder:    cfg.Ingress.Binder,
		Inventory: cfg.Inventory,
		PreStart:  cfg.PreStart,
		Notify: func(ctx context.Context, lane fleet.Lane) {
			// Earlier reasons are already committed; Resume drains them once.
			if f := driver.Load(); f != nil {
				f.Notify(ctx, lane)
			}
		},
	}
	cfg.Shell.configureClients(rc, cfg.Broker.Host)
	if canShed {
		rc.Stop, rc.Current = cfg.Shed.Stop, cfg.Shed.Current
	}
	cfg.Broker.Rulings = rc
	cfg.Broker.Now, cfg.Broker.AfterFunc = clk.Now, clk.AfterFunc
	cfg.Broker.Wake = processes.wake
	broker := grants.NewBroker(cfg.Broker)
	controller.Broker = broker
	broker.OnFleetWake(launches.wake)
	if cfg.cutover != nil {
		if err := cfg.cutover.bind(ctx, controller, rc); err != nil {
			broker.Close()
			return nil, err
		}
	}
	if err := broker.Restore(ctx); err != nil {
		controller.closeBroker()
		return nil, fmt.Errorf("restore ruled broker: %w", err)
	}
	controller.Managed.PoolCommands, controller.Shell.PoolCommands, controller.Shell.Now = broker, broker, clk.Now
	controller.Live = NewLiveRuns(broker.ReportMachine)
	controller.Live.ReportStalls(broker.ReportStall)
	cfg.Commands.Store, cfg.Commands.Pools, cfg.Commands.Live, cfg.Commands.Now = st, controller.Managed, controller.Live, clk.Now
	controller.Commands = NewCommandRuns(cfg.Commands)
	if cfg.cutover != nil {
		if recovery, ok := cfg.cutover.recovery.(interface{ CloseRecovery() }); ok {
			controller.closeRecovery = recovery.CloseRecovery
		}
		if err := cfg.cutover.restore(ctx, controller, &cfg); err != nil {
			controller.closeBroker()
			return nil, err
		}
	}
	cfg.Checks.Store, cfg.Checks.Pools, cfg.Checks.Live = st, controller.Managed, controller.Live
	cfg.Checks.Now, cfg.Checks.After = clk.Now, clk.After
	controller.Checks = NewNodeChecks(cfg.Checks)
	controller.wireSteps(cfg)
	if err := controller.Watchdog.Resume(ctx); err != nil {
		controller.Close()
		return nil, fmt.Errorf("resume process watchdog: %w", err)
	}
	driver.Store(controller.Fleet)
	if err := controller.Fleet.Resume(ctx); err != nil {
		controller.Close()
		return nil, fmt.Errorf("resume ruled fleet: %w", err)
	}
	processes.connect(func(w grants.WardenWake) { controller.Watchdog.Wake(ctx, w) })
	launches.connect(func(w grants.FleetWake) { controller.Fleet.Wake(ctx, w) })
	return controller, nil
}

func (c *RuledController) wireSteps(cfg RuledControllerConfig) {
	st, clk := cfg.Broker.Store, cfg.Broker.Clock
	steps := cfg.Steps
	steps.Store, steps.Pools, steps.Checks, steps.Live, steps.Now = st, c.Managed, c.Checks, c.Live, clk.Now
	steps.NewTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
		ch := make(chan time.Time, 1)
		return ch, clk.AfterFunc(d, func() { ch <- clk.Now() })
	}
	steps.ReadoptCheck = func(ctx context.Context, row store.StepRow) (check func(context.Context, json.RawMessage) []string, err error) {
		if isFleetDecision(row) {
			return c.Fleet.ReadoptCheck(ctx, row)
		}
		if cfg.Steps.ReadoptCheck != nil {
			return cfg.Steps.ReadoptCheck(ctx, row)
		}
		return check, nil // No return check for other steps unless supplied.
	}
	c.Steps = NewSteps(steps)
	driver, watch := cfg.Driver, cfg.Watchdog
	rules := FleetRulingConfig{}
	if driver.Rulings != nil {
		rules = *driver.Rulings
	}
	rules.Queue, rules.Incidents, rules.CanShed = c.Broker, controllerIncidents{
		c.Broker,
	}, cfg.Broker.Rulings.Stop != nil
	driver.Rulings, driver.Broker, driver.Store = &rules, c.Broker, st
	driver.Now, driver.After = clk.Now, clk.After
	if driver.Steps == nil && steps.Sessions != nil {
		driver.Steps = c.Steps
	}
	c.Fleet = NewFleetWarden(driver)
	watch.Broker, watch.Fleet, watch.Live, watch.Commands, watch.Store = c.Broker, c.Broker, c.Live, c.Commands, st
	watch.Now, watch.After = clk.Now, clk.After
	if watch.Steps == nil {
		watch.Steps = c.Steps
	}
	c.Watchdog = NewWarden(watch)
}

// A driver already reading the journal doesn't need a second notification
// from its own drain (in particular on startup with several ready lanes).
type controllerIncidents struct{ *grants.Broker }

func (i controllerIncidents) Pending(ctx context.Context) ([]fleet.Reason, error) {
	pending, err := i.DrainFleet(ctx)
	if err != nil {
		return nil, fmt.Errorf("drain pending fleet reasons: %w", err)
	}
	return pending, nil
}

// Close quiesces both judges before releasing their shared ports.
func (c *RuledController) Close() {
	c.Watchdog.Close()
	c.Fleet.Close()
	c.closeBroker()
	c.Steps.Close()
	c.Checks.Close()
}

func (c *RuledController) closeBroker() {
	c.CloseTransport()
	c.Broker.Close()
}

// CloseTransport ends the proof binding, the recovery's local subscriptions and the transport's local observers. It
// never cancels or releases a remote attempt, and it runs once however often it is called, so a shutdown that runs
// again closes nothing twice. It leaves the broker open, which its owner closes.
func (c *RuledController) CloseTransport() {
	c.transportOnce.Do(func() {
		if binding := c.Managed.proof; binding != nil {
			binding.stop()
		}
		if c.closeRecovery != nil {
			c.closeRecovery()
		}
		if c.Managed.Transport != nil {
			c.Managed.Transport.Close()
		}
	})
}
