package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepStoppedEnd is the end a step ended by Stop stores.
const stepStoppedEnd = "stopped"

// stepRestartedEnd is the end Reconcile stores on each open step row whose session is not live.
const stepRestartedEnd = "engine_restarted"

// Stop ends the step with id as stopped. A running loop is canceled, and Stop waits for the loop to return before it
// reads the row, so the end is stored once. The step then ends through finish with a context that has not been
// canceled: its session is stopped and its worktree removed. A limited step's process was released for its limit, so
// finish stops no session for it. A step that has already ended is left as it is and Stop returns nil. An open row with
// no loop is ended the same way. An id with no row returns an error matching store.ErrNoStep.
func (s *Steps) Stop(ctx context.Context, id string) error {
	defer s.calls.enter()()
	s.mu.Lock()
	cancel, run := s.loops[id], s.runs[id]
	s.mu.Unlock()
	if run != nil {
		cancel()
		<-run.runDone
	}
	row, err := s.Status(ctx, id)
	if err != nil {
		return err
	}
	if row.End != "" {
		return nil
	}
	if run == nil {
		run, err = s.rowRun(row)
		if err != nil {
			return err
		}
	}
	run.limitReleased = row.LoopLimited
	run.finish(context.WithoutCancel(ctx), stepStoppedEnd, "", "")
	return nil
}

// rowRun returns a stepRun for an open step row with no loop, so Stop can end it through finish. Its host is the host the
// row names, and its cleanup removes the row's worktree on that host when the row has one. It returns an error when the
// row's host is not one Steps resolves.
func (s *Steps) rowRun(row store.StepRow) (*stepRun, error) {
	host, err := s.rowHost(row)
	if err != nil {
		return nil, err
	}
	cfg := stepRunConfig{
		goals:    s.Goals,
		closing:  s.closing,
		id:       row.ID,
		sessions: s.sessions,
		writer:   s.writer,
		logger:   s.logger,
		now:      s.now,
		wake:     s.afterStore(row.ID, row.DoneValue),
		host:     host,
	}
	if row.Worktree != "" && !controllerCheckout(row) {
		cfg.cleanup = func(ctx context.Context) error {
			return s.removeRowWorktree(ctx, row)
		}
	}
	return newStepRun(cfg), nil
}

// rowHost returns the Host the step row names, which is the host its git and worktrees run on. A name Hosts resolves to
// no Host is an error matching hostexec.ErrUnknownHost.
func (s *Steps) rowHost(row store.StepRow) (hostexec.Host, error) {
	return s.hostNamed(row.Host)
}

// removeRowWorktree removes the worktree of row on the host row names.
func (s *Steps) removeRowWorktree(ctx context.Context, row store.StepRow) error {
	host, err := s.rowHost(row)
	if err != nil {
		return err
	}
	return removeStepWorktree(ctx, host, row.Workspace, row.Worktree)
}

// Readopt registers each open step row with adopter before the manager's Reconcile runs, so the manager re-adopts the
// holder of each step whose run could be rebuilt. Each run is rebuilt as Start builds one, from the row and from the
// turn end its session last stored. That turn end is read here, before the restarted holders hand anything over, so it
// is the turn end stored before the restart. The run is registered with adopter as its step's observer, and Reconcile
// starts its loop once adopter reports the step live, or at once for a limited row, which has no live session. A row
// whose run cannot be rebuilt is logged and left unregistered, so Reconcile ends it engine_restarted. It returns the
// error of reading the open rows.
func (s *Steps) Readopt(ctx context.Context, adopter StepAdopter) error {
	defer s.calls.enter()()
	open, err := s.store.OpenSteps(ctx)
	if err != nil {
		return fmt.Errorf("readopt steps: %w", err)
	}
	s.mu.Lock()
	s.adopter = adopter
	s.mu.Unlock()
	for _, row := range open {
		run, rebuildErr := s.readoptRun(ctx, row)
		if rebuildErr != nil {
			s.logger.ErrorContext(ctx, "re-adopt step", "step", row.ID, "err", rebuildErr)
			continue
		}
		adopter.ExpectStep(row.ID, run)
		s.mu.Lock()
		s.adopted[row.ID] = run
		s.mu.Unlock()
	}
	return nil
}

// readoptRun rebuilds the run of an open step row as Start builds the run of a started step, restoring it from the turn
// end its session last stored. A read-only step's worktree is removed when the step ends. Re-adopting asks no host
// anything, so orreryd's start, which re-adopts before a remote host can reach it, never waits on a host. It returns an
// error when the turn end cannot be read, or when the row's host is not one Steps resolves.
func (s *Steps) readoptRun(ctx context.Context, row store.StepRow) (*stepRun, error) {
	turn, found, err := s.store.StepTurn(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read turn end of step %s: %w", row.ID, err)
	}
	worked, err := s.store.StepWorked(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read whether step %s did work: %w", row.ID, err)
	}
	host, err := s.rowHost(row)
	if err != nil {
		return nil, err
	}
	doneValue, delivery := deliveryDone(row.DoneValue)
	cfg := stepRunConfig{
		goals:          s.Goals,
		closing:        s.closing,
		id:             row.ID,
		schema:         row.Schema,
		doneValue:      doneValue,
		delivery:       delivery,
		prompt:         row.Prompt,
		sessions:       s.sessions,
		store:          s.store,
		writer:         s.writer,
		logger:         s.logger,
		now:            s.now,
		wake:           s.afterStore(row.ID, row.DoneValue),
		host:           host,
		writing:        !row.ReadOnly,
		start:          row.Revision,
		owned:          row.Owned,
		restore:        &stepRestore{Row: row, Turn: turn, Found: found, Worked: worked},
		promptBytes:    row.PromptBytes,
		promptSections: row.PromptSections,
		metrics:        s.metrics,

		deliveryAllowed: s.deliveryAllowed,
	}
	readoptPlace(&cfg, row, host)
	return newStepRun(cfg), nil
}

// readoptPlace sets cfg to run in the place row names on host. A read-only row runs in its worktree, which is removed
// when the step ends, and its checkout is compared with the state the row stores. Any other row runs in its workspace.
func readoptPlace(cfg *stepRunConfig, row store.StepRow, host hostexec.Host) {
	if !row.ReadOnly {
		cfg.dir = row.Workspace
		return
	}
	cfg.dir = row.Worktree
	// A row started before the checkout was fingerprinted stores no state, so its return is not compared.
	cfg.checkout = stepCheckout{head: row.CheckoutHead, hash: row.CheckoutHash}
	if controllerCheckout(row) {
		return
	}
	cfg.cleanup = func(ctx context.Context) error {
		return removeStepWorktree(ctx, host, row.Workspace, row.Worktree)
	}
}

// Reconcile settles the open step rows that have no loop in this Steps, as a restart leaves them. A row Readopt registered
// whose step its adopter reports live, or whose row is limited, starts its loop. Each other such row is ended by
// endRestarted, in one write. A Steps Readopt did not run for has no adopter, so it unregisters nothing. A row whose loop
// is running is left alone. It returns the first read or write error.
func (s *Steps) Reconcile(ctx context.Context) error {
	defer s.calls.enter()()
	open, err := s.store.OpenSteps(ctx)
	if err != nil {
		return fmt.Errorf("reconcile steps: %w", err)
	}
	var ended []store.StepRow
	for _, row := range open {
		s.mu.Lock()
		_, live := s.loops[row.ID]
		run := s.adopted[row.ID]
		delete(s.adopted, row.ID)
		adopter := s.adopter
		s.mu.Unlock()
		if live {
			continue
		}
		if run != nil && (row.LoopLimited || adopter.StepLive(row.ID)) {
			// The loop outlives Reconcile, so it runs outside the start context (see startctx.Leave), and its host work
			// waits for the host as it does outside the start.
			s.runLoop(startctx.Leave(ctx), row.ID, run)
			continue
		}
		ended = append(ended, row)
	}
	return s.endRestarted(ctx, ended)
}

// endRestarted ends the open rows of steps with no live loop as a restart leaves them: engine_restarted, all stored in
// one CommitAll so one ApplyEngine call carries every end. Then the caller events are woken for each row whose end was
// stored, its worktree is removed, and its observer is unregistered from the adopter when there is one. A row whose end
// is dropped is not cleaned up, the other rows still are, and the first dropped end is returned. No notice is sent for
// any row. A queueing failure returns its error with no cleanup. No session is stopped, since a restart leaves no
// session to stop.
func (s *Steps) endRestarted(ctx context.Context, rows []store.StepRow) error {
	groups := make([]SessionOps, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, SessionOps{
			ID:  row.ID,
			Ops: []store.EngineOp{store.StepEnd{ID: row.ID, End: stepRestartedEnd}},
		})
	}
	errs, err := s.writer.CommitAll(ctx, groups)
	if err != nil {
		return fmt.Errorf("reconcile steps: %w", err)
	}
	s.mu.Lock()
	adopter := s.adopter
	s.mu.Unlock()
	var first error
	for i, row := range rows {
		if errs[i] != nil {
			if first == nil {
				first = fmt.Errorf("reconcile step %s: %w", row.ID, errs[i])
			}
			continue
		}
		if wake := s.afterStore(row.ID, row.DoneValue); wake != nil {
			wake()
		}
		s.cleanRestartedStep(ctx, row, adopter)
	}
	return first
}

// cleanRestartedStep cleans up the row of a step endRestarted stored engine_restarted: its observer unregistered from
// adopter when there is one, at once, and then its worktree removed in a goroutine the caller does not wait on. That
// runs on the row's host, and Reconcile, which orreryd's start runs before a remote host can reach it, must not wait on
// a host. The goroutine is counted in s.calls until it returns, so the work is seen as under way until then, and in
// s.cleanups, which Close waits for. Its context is detached from the caller's cancellation and ends when Close begins,
// so Close does not wait on a host that cannot answer either; once Close has begun nothing is cleaned, and a worktree
// left so stays on its host. A worktree that cannot be removed is logged, so one bad row never keeps the others open.
func (s *Steps) cleanRestartedStep(ctx context.Context, row store.StepRow, adopter StepAdopter) {
	if adopter != nil {
		adopter.ExpectStep(row.ID, nil)
	}
	if row.Worktree == "" {
		return
	}
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	s.cleanups.Add(1)
	s.mu.Unlock()
	done := s.calls.enter()
	go func() {
		defer done()
		defer s.cleanups.Done()
		cleanCtx, cancel := cancelOnClose(startctx.Leave(context.WithoutCancel(ctx)), s.closing)
		defer cancel()
		if err := s.removeRowWorktree(cleanCtx, row); err != nil {
			s.logger.WarnContext(cleanCtx, "remove worktree of restarted step", "step", row.ID, "err", err)
		}
	}()
}

// BeginClose cancels step loops before the session manager detaches holders.
// An in-flight prompt can need that detach to unblock. Close joins the loops.
func (s *Steps) BeginClose() {
	s.EndStarts()
	s.closeOnce.Do(func() { close(s.closing) })
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cancel := range s.loops {
		cancel()
	}
}

// Close cancels every loop and waits until no loop is left, then waits until no purpose call and no restarted step's
// cleanup is under way. Each step row stays open, for Reconcile to settle after a restart. Close first closes the
// Steps' closing channel, so a step that is ending as it closes does not wait on a host that cannot answer (see
// finishEnd), a purpose call or a restarted step's cleanup under way is cancelled, and no start asks for a purpose
// after it (see askStepPurpose, cleanRestartedStep).
func (s *Steps) Close() {
	s.BeginClose()
	defer s.calls.enter()()
	s.mu.Lock()
	for len(s.loops) > 0 {
		for _, cancel := range s.loops {
			cancel()
		}
		s.idle.Wait()
	}
	s.mu.Unlock()
	s.purposes.Wait()
	s.cleanups.Wait()
}

// EndStarts ends the host work that failed starts still do to clean up, so a caller that waits for its starts before it
// calls Close does not wait on a host that cannot answer. The loops of started steps, and their cleanup, go on until
// Close.
func (s *Steps) EndStarts() {
	s.startsOnce.Do(func() { close(s.startsEnded) })
}

// cancelOnClose returns a context of ctx that is also cancelled once closing closes, and the func that cancels it, which
// the caller calls once it is done with the context. A nil closing never closes.
func cancelOnClose(ctx context.Context, closing <-chan struct{}) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if closing == nil {
		return ctx, cancel
	}
	go func() {
		select {
		case <-closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func controllerCheckout(row store.StepRow) bool {
	_, delivery := deliveryDone(row.DoneValue)
	return delivery && row.Workspace == row.Worktree
}
