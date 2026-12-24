package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// newSteps builds the steps over st and h's manager and writer, with their worktrees under stateDir. Step sessions run in
// environ, and haiku writes each step's purpose. A step runs on hostName, the controller's own, unless its start or
// placement names another, which hosts resolves. Each stored end or hold wakes h's caller events and due pass.
func (h *sessionHost) newSteps(
	st *store.Store,
	opts options,
	stateDir string,
	environ []string,
	haiku *enginehost.Haiku,
	hostName string,
	hosts hostexec.Hosts,
	placement enginehost.HostPlacer,
	logger *slog.Logger,
) *enginehost.Steps {
	return enginehost.NewSteps(enginehost.StepsConfig{
		Sessions:        h.manager,
		Store:           st,
		Writer:          h.writer,
		Worktrees:       filepath.Join(stateDir, "step-worktrees"),
		Environ:         environ,
		Logger:          logger,
		Haiku:           haiku,
		Now:             time.Now,
		Stored:          h.stepStored,
		DeliveryAllowed: func(ctx context.Context, id string) bool { return h.delivery != nil && h.delivery.Allowed(ctx, id) },
		DeliveryStored: func(id string) {
			if h.delivery != nil {
				h.delivery.StepStored(id)
			}
		},
		Metrics:   opts.metrics,
		Host:      hostName,
		Hosts:     hosts,
		Placement: placement,
	})
}

// stepStored is the steps' Stored. It wakes the caller-event delivery, and then the due pass, since a step limit publishes
// its due row once the write that stores it has committed. It does not block.
func (h *sessionHost) stepStored() {
	if h.cron != nil {
		h.cron.Changed()
	}
	h.callerEvents.Wake()
	h.dueWake.Wake()
}

// readyHooks is what sweepOnReady adds its hook to: the fleetctl Keeper of opts.fleet.
type readyHooks interface {
	OnReady(fn func(host string))
}

// worktreeSweeper is what sweepOnReady sweeps a host's orphan step worktrees with. The Steps satisfies it.
type worktreeSweeper interface {
	SweepWorktrees(ctx context.Context, hostName string) (enginehost.WorktreeSweep, error)
}

// sweepOnReady sweeps the orphan step worktrees of a host each time the host becomes ready to take work, on a goroutine of
// its own, so the hook never blocks a Take. It does nothing when opts.fleet has no Keeper that takes the hook.
func sweepOnReady(ctx context.Context, opts options, sweeper worktreeSweeper, logger *slog.Logger) {
	if opts.fleet == nil {
		return
	}
	keeper, ok := opts.fleet.Keeper.(readyHooks)
	if !ok {
		return
	}
	keeper.OnReady(func(name string) {
		go sweepStepWorktrees(ctx, sweeper, name, logger)
	})
}

// sweepStepWorktrees sweeps the orphan step worktrees of host and logs what it did. The Steps logs each foreign entry it
// leaves, so this logs the counts, and the error of a sweep that fails.
func sweepStepWorktrees(ctx context.Context, sweeper worktreeSweeper, host string, logger *slog.Logger) {
	sweep, err := sweeper.SweepWorktrees(ctx, host)
	if err != nil {
		logger.WarnContext(ctx, "sweep step worktrees", "host", host, "removed", sweep.Removed, "kept", sweep.Kept,
			"foreign", len(sweep.Foreign), "err", err)
		return
	}
	logger.InfoContext(ctx, "swept step worktrees", "host", host, "removed", sweep.Removed, "kept", sweep.Kept,
		"foreign", len(sweep.Foreign))
}

// dueWakeRelay wakes the due pass that startDue sets it to. Until then a wake does nothing: the due pass's first pass,
// which covers every row, makes up for it. It is safe from any goroutine, never blocks, and takes only its own lock.
type dueWakeRelay struct {
	mu   sync.Mutex
	wake func()
}

// set makes wake the due pass's wake that Wake calls.
func (r *dueWakeRelay) set(wake func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wake = wake
}

// Wake calls the due pass's wake, or does nothing while none is set. The wake is called outside the lock.
func (r *dueWakeRelay) Wake() {
	r.mu.Lock()
	wake := r.wake
	r.mu.Unlock()
	if wake != nil {
		wake()
	}
}

// startDue resumes the due steps over st until stop, by the clock now, or time.Now when now is nil. It passes once when it
// starts, then on each wake of the due relay (see dueWakeRelay) and at each due row's moment. Its steps are the host's
// steps, which startSessions has re-adopted before it starts the pass. A probe row, a limit with no known reset, is
// resumed on the limit readings of the ledger beside st's store file, which getenv locates, and the account each row's
// step last sent a request with; when the store path does not resolve, each probe row waits for its backoff.
func (h *sessionHost) startDue(
	ctx context.Context, st *store.Store, now func() time.Time, getenv func(string) string, logger *slog.Logger,
) {
	if now == nil {
		now = time.Now
	}
	config := enginehost.DuePassConfig{Store: st, Steps: h.steps, Now: now, Logger: logger}
	if storePath, err := store.Path(getenv); err == nil {
		reader := ledger.NewReader(ledger.Path(storePath))
		config.Readings = reader
		config.Accounts = &enginehost.LedgerDueAccounts{Store: st, Ledger: reader}
	} else {
		logger.ErrorContext(ctx, "due pass: probe rows wait for their backoff", "err", err)
	}
	due := enginehost.NewDuePass(config)
	h.dueWake.set(due.Wake)
	var dueCtx context.Context
	dueCtx, h.stopDue = context.WithCancel(ctx)
	go func() {
		defer close(h.dueDone)
		due.Run(dueCtx)
	}()
}

// newCallerEvents builds the caller-event delivery over st as h.callerEvents. Its wake is the trigger of every caller
// event: the manager's EventWake, the steps' Stored, the store's OnCallerEvent, and a pane that is done. It is built
// before the manager and the steps, so the wake reaches it from the first stored end. Its one pass is the pending-work
// pass, which sends the end of each step its caller waits on (see enginehost.StepEndEvents).
// The pass sends through one CallerSender: a headless caller gets its event as a prompt through the manager, a pane
// caller gets it through the pane of its host (see enginehost.HostPaneWake): the controller's own pane through its
// node's agent in opts.paneAgents, as a remote host's is. A step caller gets the end of its step as a prompt while
// that step is open (see Steps.DeliverChildEnd), or is only marked when the step has ended. Neither depends on a
// router, since a caller event goes to its caller alone. The sender's Deliver and DeliverStep read h.manager and
// h.steps when they send, which is after startSessions has set them. When opts.callerEventPassed is not nil, it is
// called after each pass returns, and opts.callerEventTimer and opts.callerWakePane replace the retry timer and the
// controller's node's pane wake.
func (h *sessionHost) newCallerEvents(st *store.Store, opts options, logger *slog.Logger) {
	local := opts.callerWakePane
	if local == nil {
		local = controllerWakePane(opts)
	}
	sender := enginehost.NewCallerSender(enginehost.CallerSenderConfig{
		Deliver: func(ctx context.Context, req enginehost.DeliverRequest) error {
			if h.cron != nil && h.cron.Goals != nil {
				if skip, e := h.cron.Goals.Absorb(ctx, req, false); skip || e != nil {
					return errors.Join(e)
				}
			}
			return h.manager.Deliver(ctx, req)
		},
		DeliverStep: func(ctx context.Context, req enginehost.DeliverRequest) error {
			if h.cron != nil && h.cron.Goals != nil {
				if skip, e := h.cron.Goals.Absorb(ctx, req, false); skip || e != nil {
					return errors.Join(e)
				}
			}
			return h.steps.DeliverChildEnd(ctx, req)
		},
		WakePane:    enginehost.HostPaneWake(opts.orrery, local, opts.paneAgents),
		SessionHost: st.SessionHost,
		Store:       st,
		Now:         time.Now,
		Logger:      logger,
	})
	var pass enginehost.CallerPass = &enginehost.StepEndEvents{Store: st, Sender: sender}
	if opts.callerEventPassed != nil {
		pass = passedPass{pass: pass, passed: opts.callerEventPassed}
	}
	h.callerEvents = enginehost.NewCallerEvents(enginehost.CallerEventsConfig{
		Pass: pass, NewTimer: opts.callerEventTimer, Logger: logger,
	})
	st.OnCallerEvent(h.callerEvents.Wake)
}

// startCallerEvents runs h.callerEvents until shutdown, on one goroutine. Its Run makes one round at its start, then
// one on each wake and each retry of a failed round (see enginehost.CallerEvents). It is started after the reconcile,
// so no round runs before the rows are reconciled.
func (h *sessionHost) startCallerEvents(ctx context.Context) {
	var eventsCtx context.Context
	eventsCtx, h.stopCallerEvents = context.WithCancel(ctx)
	go func() {
		defer close(h.callerEventsDone)
		h.callerEvents.Run(eventsCtx)
	}()
}

// passedPass is a caller-event pass that calls passed after each run of pass returns.
type passedPass struct {
	pass   enginehost.CallerPass
	passed func()
}

// Pass runs the pass, then calls passed, and returns the pass's error.
func (p passedPass) Pass(ctx context.Context) error {
	err := p.pass.Pass(ctx)
	p.passed()
	if err != nil {
		return fmt.Errorf("caller event pass: %w", err)
	}
	return nil
}

// endStart publishes the caller-event wake of sessions on hub, and then ends the start's mark with start.Ready, so a pane
// that is done once the start is over wakes the delivery.
func endStart(start *startctx.Start, hub *relay, sessions *sessionHost) {
	publishCallerWake(&hub.callerWake, sessions)
	start.Ready()
}

// publishCallerWake stores the caller-event wake of host in holder, which wakeCallerOnDone calls. A nil host, or one
// that runs no caller-event delivery, stores nothing.
func publishCallerWake(holder *atomic.Pointer[func()], host *sessionHost) {
	if host == nil || host.callerEvents == nil {
		return
	}
	wake := host.callerEvents.Wake
	holder.Store(&wake)
}

// wakeCallerOnDone calls the caller-event wake that publishCallerWake holds, if any. A pane caller's applied state
// becoming done may let the event its pane held go, so a done of any host calls it. It does nothing while no wake is
// held, and the wake does not block.
func (r *relay) wakeCallerOnDone() {
	if fn := r.callerWake.Load(); fn != nil {
		(*fn)()
	}
}
