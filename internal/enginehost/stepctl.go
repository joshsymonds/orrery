package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepStoppedEnd is the end a step ended by Stop stores.
const stepStoppedEnd = "stopped"

// stepRestartedEnd is the end Reconcile stores on each open step row.
const stepRestartedEnd = "engine_restarted"

// Stop ends the step with id as stopped. A running loop is canceled, which kills its gate, and Stop waits for the loop
// to return before it reads the row, so the end is stored once. The step then ends through finish with a context that
// has not been canceled: its session is stopped and its worktree removed. A limited step's process was released for its
// limit, so finish stops no session for it. A step that has already ended is left as it is and Stop returns nil. An open
// row with no loop is ended the same way. An id with no row returns an error matching store.ErrNoStep.
func (s *Steps) Stop(ctx context.Context, id string) error {
	return s.stopStep(ctx, id, "")
}

// StopForPause records that the owner pause was already applied. A consumer
// may see this end for the first time after a subsequent resume.
func (s *Steps) StopForPause(ctx context.Context, id string) error {
	return s.stopStep(ctx, id, store.ChangePauseReason)
}

func (s *Steps) stopStep(ctx context.Context, id, reason string) error {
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
	run.finish(context.WithoutCancel(ctx), stepStoppedEnd, "", reason)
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
		id: row.ID, sessions: s.sessions, writer: s.writer, logger: s.logger, publish: s.publish, wake: s.stored,
		host: host, endDelegates: s.endDelegatesOf(row.Role, row.ReadOnly, row.Epic, row.Task, row.ID),
	}
	if row.Worktree != "" {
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
// holder of each step whose run could be rebuilt. Each run is rebuilt as Start builds one, from the row and from the turn
// end its session last stored. An agent gate step's gate is rebuilt by the Steps' ReadoptGate from the row. That turn
// end is read here, before the restarted holders hand anything over, so it is the turn end stored before the restart.
// The run is registered with adopter as its step's observer, and Reconcile starts its loop once adopter reports the step
// live, or at once for a limited row, which has no live session. A row whose run cannot be rebuilt, an agent gate step
// whose ReadoptGate does not rebuild its gate among them, is logged and left unregistered, so Reconcile ends it
// engine_restarted. It returns the error of reading the open rows.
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
		// A pause may have committed just before shutdown, before its
		// stop pass. Do not authorize replay of the holder's pending
		// prompts. Limited steps have no process and must keep their loop.
		release, checkErr := s.restartAdmission(ctx, &row)
		if errors.Is(checkErr, store.ErrChangePaused) || errors.Is(checkErr, ErrDelegate) {
			continue
		}
		if checkErr != nil {
			return fmt.Errorf("readopt step %s: %w", row.ID, checkErr)
		}
		release()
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

func (s *Steps) restartAdmission(ctx context.Context, row *store.StepRow) (func(), error) {
	// An Engineer end can commit before a shutdown interrupts the
	// cleanup of its delegates. Do not replay their pending prompts.
	if row.Caller != "" && row.Epic != "" && row.Unjudged && row.Role == "" {
		parent, err := s.store.StepAssignment(ctx, row.Caller, guidanceRoleImplementer)
		if err != nil {
			return nil, fmt.Errorf("restore delegate %s: %w", row.ID, err)
		}
		if parent.End != "" {
			row.End, row.Reason = stepStoppedEnd, delegateStopReason(parent.ID, parent.Reason)
			return nil, ErrDelegate
		}
	}
	if row.LoopLimited {
		return func() {}, nil
	}
	return admitStepModel(ctx, s.store, row.Epic)
}

// readoptRun rebuilds the run of an open step row as Start builds the run of a started step, restoring it from the turn
// end its session last stored. Its watch keeps the newest finished blocks the session stored, as the recent lines a
// live watch would have kept, so the monitor is never asked to judge a re-adopted step from an empty window. An agent
// gate step's gate is rebuilt by readoptAgentGate, and its run keeps the start its row stores. A read-only step's
// worktree is removed when the step ends. What the run needs from its host is rebuilt by the run itself, before it first
// checks a return (see readoptHostState): a named gate's grant, requested from the pools of the row's workspace, and its
// return check. So re-adopting asks no host anything, and orreryd's start, which re-adopts before a remote host can
// reach it, never waits on a host. It returns an error matching errStepAgentGateRestarted for an agent gate step that is
// not re-adopted, and an error when the turn end or the blocks cannot be read, or when the Steps' HOME is not absolute.
// Its haiku caller reads the folder's stamp at its first call (bindHaikuLazily), for the same reason.
func (s *Steps) readoptRun(ctx context.Context, row store.StepRow) (*stepRun, error) {
	var agent *gates.Gate
	var err error
	if stepRowRunsAgentGate(row) {
		agent, err = s.readoptAgentGate(ctx, row)
		if err != nil {
			return nil, err
		}
	}
	turn, found, err := s.store.StepTurn(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read turn end of step %s: %w", row.ID, err)
	}
	worked, err := s.store.StepWorked(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read whether step %s did work: %w", row.ID, err)
	}
	// resume takes a stored return up as an ordinary step's: it judges a done return and ends any other status
	// returned, so an agent gate's verdict on it, its fails results and its status, would never be read. Such a step is
	// not re-adopted.
	if agent != nil && found && turn.Returned {
		return nil, fmt.Errorf("%w: step %s stored its return before the restart", errStepAgentGateRestarted, row.ID)
	}
	host, err := s.rowHost(row)
	if err != nil {
		return nil, err
	}
	cfg := stepRunConfig{
		closing:    s.closing,
		id:         row.ID,
		schema:     row.Schema,
		doneValue:  row.DoneValue,
		sessions:   s.sessions,
		store:      s.store,
		writer:     s.writer,
		logger:     s.logger,
		host:       host,
		writing:    !row.ReadOnly,
		start:      row.Revision,
		owned:      row.Owned,
		unowned:    row.Unowned,
		unjudged:   row.Unjudged,
		gate:       row.Gate,
		gateLimit:  row.GateLimit,
		gateName:   row.GateName,
		gateSource: row.GateSource,
		pools:      s.pools,
		environ:    s.environ,
		prompt:     row.Prompt,
		now:        s.now,
		modelLimit: row.ModelLimit,
		stateDir:   s.gateStateDir,
		scope:      s.gateScope,
		restore:    &stepRestore{Row: row, Turn: turn, Found: found, Worked: worked},
		agentGate:  agent,
		checks:     s.checks,
		judgeBar:   s.judgeBarOf(row.ID, row.Task),
		judgeNotes: s.judgeNotesOf(row.ID, row.Task),
		escalation: s.escalationOf(row.ID, row.Epic, row.Task),
		unchanged:  s.unchanged,
		publish:    s.publish,
		wake:       s.stored,
		epic:       row.Epic,
		repository: upkeepRepoOf(row.ReadOnly, row.Workspace),
		upkeep:     s.upkeep,
		task:       row.Task,
		triageFlag: row.TriageGate,
		triage:     s.gateTriage,
		hostName:   row.Host,
		hostLoad:   s.hostLoad,
		live:       s.live,
		lost:       s.lost,
		hosts:      s.hosts,
		roots:      s.roots,
		holderWait: s.holderWaitOf(),

		role:           row.Role,
		promptBytes:    row.PromptBytes,
		promptSections: row.PromptSections,
		metrics:        s.metrics,
		endDelegates:   s.endDelegatesOf(row.Role, row.ReadOnly, row.Epic, row.Task, row.ID),
	}
	folder := readoptPlace(&cfg, row, host)
	cfg.hostState = s.readoptHostState(row, host)
	if bindErr := s.bindHaikuLazily(host, &cfg, folder); bindErr != nil {
		return nil, bindErr
	}
	blocks, err := s.store.StepBlocks(ctx, row.ID, watchRecentLen)
	if err != nil {
		return nil, fmt.Errorf("read recent blocks of step %s: %w", row.ID, err)
	}
	run := newStepRun(cfg)
	run.watch.seed(blocks, row.Verdicts)
	if agent != nil {
		// An agent gate's limit counts wall time from the step's start, which the row stores, so the run keeps it.
		run.started = row.Started
	}
	return run, nil
}

// readoptHostState returns what the run of row rebuilds from its host before it first checks a return: the grant of a
// named gate, requested from the pools of the row's workspace on host, and the return check the Steps' ReadoptCheck
// restores. A grant that cannot be bound, or a return check that cannot be restored, is its error.
func (s *Steps) readoptHostState(row store.StepRow, host hostexec.Host) func(context.Context) (stepHostState, error) {
	return func(ctx context.Context) (stepHostState, error) {
		var state stepHostState
		if HasTaskProofGate(row) && s.taskStages != nil {
			stages, err := s.taskStages(ctx)
			if err != nil {
				return stepHostState{}, fmt.Errorf("task gate of step %s: %w", row.ID, err)
			}
			state.taskStages = stages
		}
		if len(row.Gate) > 0 {
			grant, err := stepGrant(ctx, row.Host, host, row.Workspace, row.GateName, row.Gate,
				storedGrantNeeds(row.GateNeeds), stepGetenv(s.environ))
			if err != nil {
				return stepHostState{}, err
			}
			grant.Epic, grant.Ref, grant.Task = row.Epic, row.ID, row.Task
			state.grant = grant
		}
		if s.readoptCheck != nil {
			check, err := s.readoptCheck(ctx, row)
			if err != nil {
				return stepHostState{}, fmt.Errorf("return check of step %s: %w", row.ID, err)
			}
			state.returnCheck = check
		}
		return state, nil
	}
}

// readoptPlace sets cfg to run in the place row names on host, and returns the folder the step's calls are bound to. A
// read-only row runs in its worktree, which is removed when the step ends, and its checkout is compared with the state
// the row stores. Any other row runs in its workspace.
func readoptPlace(cfg *stepRunConfig, row store.StepRow, host hostexec.Host) string {
	if !row.ReadOnly {
		cfg.dir = row.Workspace
		return row.Workspace
	}
	cfg.dir = row.Worktree
	// A row started before the checkout was fingerprinted stores no state, so its return is not compared.
	cfg.checkout = stepCheckout{head: row.CheckoutHead, hash: row.CheckoutHash}
	cfg.cleanup = func(ctx context.Context) error {
		return removeStepWorktree(ctx, host, row.Workspace, row.Worktree)
	}
	return row.Worktree
}

// errStepAgentGateRestarted reports a step that runs an agent gate which Readopt does not re-adopt: the Steps has no
// ReadoptGate, the ReadoptGate returns no gate or one that is not the gate the step runs, or the step stored its return
// before the restart, whose verdict resume does not read. Such a step ends engine_restarted at a restart.
var errStepAgentGateRestarted = errors.New("enginehost: an agent gate step is not re-adopted")

// stepRowRunsAgentGate reports whether row is the row of a step that runs an agent gate: a named gate with no argv, as
// Start stores an agent gate's step.
func stepRowRunsAgentGate(row store.StepRow) bool {
	return row.GateName != "" && len(row.Gate) == 0 && !isTaskGate(row.GateSource)
}

// readoptAgentGate returns the agent gate of an agent gate step row, as the Steps' ReadoptGate rebuilds it. A nil
// ReadoptGate, a nil gate, and a gate that names no agent or whose name is not the row's gate name are refused with an
// error matching errStepAgentGateRestarted. An error from ReadoptGate is returned wrapped.
func (s *Steps) readoptAgentGate(ctx context.Context, row store.StepRow) (*gates.Gate, error) {
	if s.readoptGate == nil {
		return nil, fmt.Errorf("%w: step %s runs agent gate %s", errStepAgentGateRestarted, row.ID, row.GateName)
	}
	gate, err := s.readoptGate(ctx, row)
	if err != nil {
		return nil, fmt.Errorf("rebuild agent gate of step %s: %w", row.ID, err)
	}
	switch {
	case gate == nil:
		return nil, fmt.Errorf("%w: step %s rebuilt no gate for %s", errStepAgentGateRestarted, row.ID, row.GateName)
	case gate.Agent == "":
		return nil, fmt.Errorf("%w: step %s rebuilt gate %s names no agent", errStepAgentGateRestarted,
			row.ID, gate.Name)
	case gate.Name != row.GateName:
		return nil, fmt.Errorf("%w: step %s runs agent gate %s, rebuilt gate %s", errStepAgentGateRestarted,
			row.ID, row.GateName, gate.Name)
	}
	return gate, nil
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
		release, checkErr := s.restartAdmission(ctx, &row)
		if errors.Is(checkErr, ErrDelegate) {
			ended = append(ended, row)
			continue
		}
		if errors.Is(checkErr, store.ErrChangePaused) {
			row.End, row.Reason = stepStoppedEnd, store.ChangePauseReason
			ended = append(ended, row)
			continue
		}
		if checkErr != nil {
			return fmt.Errorf("reconcile step %s: %w", row.ID, checkErr)
		}
		if run != nil && (row.LoopLimited || adopter.StepLive(row.ID)) {
			// The loop outlives Reconcile, so it runs outside the start context (see startctx.Leave), and its host work
			// waits for the host as it does outside the start.
			s.runLoop(startctx.Leave(ctx), row.ID, run)
			release()
			continue
		}
		release()
		row.End = stepRestartedEnd
		ended = append(ended, row)
	}
	return s.endRestarted(ctx, ended)
}

// endRestarted ends the open rows of steps with no live loop as a restart leaves them: engine_restarted, all stored in one
// CommitAll so one ApplyEngine call carries every end. Then each row whose end was stored is published, has its worktree
// removed, its gate holder stopped and cleared, and its observer unregistered from the adopter when there is one. A row
// whose end is dropped is not cleaned up, the other rows still are, and the first dropped end is returned. No notice is
// sent for any row, whether or not it names an epic. A queueing failure returns its error with no cleanup. No session is
// stopped, since a restart leaves no session to stop.
func (s *Steps) endRestarted(ctx context.Context, rows []store.StepRow) error {
	groups := make([]SessionOps, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, SessionOps{
			ID:  row.ID,
			Ops: []store.EngineOp{store.StepEnd{ID: row.ID, End: row.End, Reason: row.Reason}},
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
		s.publish(ctx, row.ID)
		s.cleanRestartedStep(ctx, row, adopter)
	}
	return first
}

// cleanRestartedStep cleans up the row of a step endRestarted stored engine_restarted: its observer unregistered from
// adopter when there is one, at once, and then the steps it delegated to stopped (see endDelegatesOf), its worktree
// removed and its gate holder stopped and cleared, in a goroutine the caller does not wait on. Those run on the row's
// host, and Reconcile, which orreryd's start runs before a remote host can reach it, must not wait on a host. The goroutine is counted in s.calls until it returns, so the work is seen as under
// way until then, and in s.cleanups, which Close waits for. Its context is detached from the caller's cancellation and ends
// when Close begins, so Close does not wait on a host that cannot answer either; once Close has begun nothing is cleaned,
// and a worktree or holder left so stays on its host. A worktree or gate holder that cannot be removed or cleared is logged
// and the rest goes on, so one bad row never keeps the others open.
func (s *Steps) cleanRestartedStep(ctx context.Context, row store.StepRow, adopter StepAdopter) {
	if adopter != nil {
		adopter.ExpectStep(row.ID, nil)
	}
	endDelegates := s.endDelegatesOf(row.Role, row.ReadOnly, row.Epic, row.Task, row.ID)
	if row.Worktree == "" && row.GateHolder == "" && endDelegates == nil {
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
		if endDelegates != nil {
			endDelegates(cleanCtx, row.Reason)
		}
		s.removeRestartedStep(cleanCtx, row)
	}()
}

// removeRestartedStep removes the worktree of row, a restarted step's, and stops and clears its gate holder, on the host
// the row names (see cleanRestartedStep).
func (s *Steps) removeRestartedStep(ctx context.Context, row store.StepRow) {
	if row.Worktree != "" {
		if err := s.removeRowWorktree(ctx, row); err != nil {
			s.logger.WarnContext(ctx, "remove worktree of restarted step", "step", row.ID, "err", err)
		}
	}
	if row.GateHolder != "" {
		host, err := s.rowHost(row)
		if err == nil {
			err = gateEnd(ctx, host, row.GateHolder)
		}
		if err != nil {
			s.logger.WarnContext(ctx, "end gate of restarted step", "step", row.ID, "err", err)
		}
	}
}

// Close cancels every loop and waits until no loop is left, then waits until no purpose call and no restarted step's
// cleanup is under way. Without a
// gate scope the cancel kills any gate a loop is running. With one, each loop is canceled with errGateDetach, which
// leaves its gate running under its holder for a restarted Steps to re-adopt. Each step row stays open, for Reconcile to
// settle after a restart. Close first closes the Steps' closing channel, so a step that is ending as it closes does not
// wait on a host that cannot answer (see finishEnd), a purpose call or a restarted step's cleanup under way is cancelled,
// and no start asks for a purpose after it (see askStepPurpose, cleanRestartedStep).
func (s *Steps) Close() {
	s.EndStarts()
	if s.closing != nil {
		s.closeOnce.Do(func() { close(s.closing) })
	}
	defer s.calls.enter()()
	s.mu.Lock()
	var cause error
	if s.gateScope != "" {
		cause = errGateDetach
	}
	for len(s.loops) > 0 {
		for _, cancel := range s.causes {
			cancel(cause)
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
	if s.startsEnded != nil {
		s.startsOnce.Do(func() { close(s.startsEnded) })
	}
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

func admitStepModel(ctx context.Context, admission modelAdmission, epic string) (func(), error) {
	release, err := admission.AdmitModel(ctx, epic, store.ExistingStep)
	if err != nil {
		return nil, fmt.Errorf("step model admission: %w", err)
	}
	return release, nil
}
