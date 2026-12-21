package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// ErrStepNoTurn reports a hold of a step whose session has no turn running, so there is nothing to interrupt.
var ErrStepNoTurn = errors.New(
	"step has no turn running to hold; nudge it, and the words reach its next turn, or stop it",
)

// ErrStepHeld reports a hold of a step that is already held.
var ErrStepHeld = errors.New("step is already held; nudge it to resume it with your words, or stop it")

// ErrStepNotRunning reports an owner action on a step that has ended, or that no loop runs.
var ErrStepNotRunning = errors.New(
	"step is not running: it has ended or no loop runs it, so nothing reaches it; read its end with its status, " +
		"or start a new step")

// ErrStepGating reports a hold or a resume of a step that is running its gate, and tells a caller that delivers into
// the step to deliver later.
var ErrStepGating = errors.New(
	"step is running its gate and takes no hold or resume until the gate ends; a nudge waits for it, and a stop ends it",
)

// ErrStepNotLimited reports a resume of a step that no usage limit holds.
var ErrStepNotLimited = errors.New("step is not limited")

// stepResumePrompt is the owner's prompt a resume sends a limited step once its usage limit has reset.
const stepResumePrompt = "The usage limit has reset. Carry on with your task from where you stopped."

// resumeIDNamespace starts the parts every automatic resume's PromptID hashes, so the ids are this package's.
const resumeIDNamespace = "orrery-enginehost-resume"

// resumePromptID returns the PromptID of the automatic resume of the step id for the usage limit that resets at the unix
// second resets. It is the lowercase hex sha256 of the namespace, id and reset joined with NUL. The same inputs give the
// same id, so a resume stored under it is found again after a restart.
func resumePromptID(id string, resets int64) string {
	parts := []string{resumeIDNamespace, id, strconv.FormatInt(resets, 10)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// stepOwnerCall is an owner action handed to a run's loop. The loop runs act in its goroutine and sends act's error on
// reply, which is buffered so the loop never waits on the caller.
type stepOwnerCall struct {
	act   func(ctx context.Context) error
	reply chan error
}

// do runs act in the run's loop goroutine and returns its error. It returns ErrStepGating when the run is running its
// gate, or when a gate begins while do waits for the loop, since the loop takes no call during a gate. It returns
// ErrStepNotRunning once the run has ended, and ctx's error when ctx ends before the loop takes the action. Once the
// loop has taken it, do waits for the reply, which the loop always sends.
func (r *stepRun) do(ctx context.Context, act func(ctx context.Context) error) error {
	call := stepOwnerCall{act: act, reply: make(chan error, 1)}
	gateStart, gating := r.gateState()
	if gating {
		return ErrStepGating
	}
	select {
	case r.calls <- call:
	case <-gateStart:
		return ErrStepGating
	case <-r.ended:
		return ErrStepNotRunning
	case <-r.runDone:
		return ErrStepNotRunning
	case <-ctx.Done():
		return fmt.Errorf("owner action on step %s: %w", r.id, ctx.Err())
	}
	return <-call.reply
}

// hold interrupts the running turn and marks the run held. It runs in the loop goroutine. A held run refuses first, then
// a run with no turn running. An interrupt error is returned with the run unheld. A landed hold drops the nudges pending
// for the turn, the watchdog's and the owner's, so the held turn's end continues nothing, and stores the loop state in
// the held stage.
func (r *stepRun) hold(ctx context.Context) error {
	if r.held.Load() {
		return ErrStepHeld
	}
	if !r.watch.turnRunning() {
		return ErrStepNoTurn
	}
	if err := r.sessions.Interrupt(ctx, r.id); err != nil {
		return fmt.Errorf("interrupt step %s: %w", r.id, err)
	}
	r.nudge = ""
	r.ownerNudge = ""
	r.held.Store(true)
	r.setStage(store.StepStageHeld)
	r.saveLoop(ctx)
	return nil
}

// unhold clears the hold of the run and the escalation that holds it, if any. It runs in the loop goroutine.
func (r *stepRun) unhold() {
	r.held.Store(false)
	r.heldEnded = false
	r.escalated = ""
}

// signalHeldEnd wakes a ResumeEscalated that waits for the held turn to end. It never waits itself: a signal no one is
// waiting for is kept for the next wait.
func (r *stepRun) signalHeldEnd() {
	select {
	case r.heldEndSig <- struct{}{}:
	default:
	}
}

// deliverOwner sends text to the run as the owner's message. While the run's loop runs its gate, the words are queued
// beside it (queueOwner); otherwise the loop takes them (nudgeOwner). A gate that begins while the call waits for the loop
// queues them beside it. Nothing is refused for the state the step is in: only an ended step refuses, with
// ErrStepNotRunning.
func (r *stepRun) deliverOwner(ctx context.Context, text string) error {
	for {
		if r.queueOwner(ctx, text) {
			return nil
		}
		err := r.do(ctx, func(ctx context.Context) error { return r.nudgeOwner(ctx, text) })
		if !errors.Is(err, ErrStepGating) {
			return err
		}
	}
}

// nudgeOwner sends text to the run as the owner's message. It runs in the loop goroutine. A held run whose held turn has
// ended resumes with text at once. The words wait for the next turn, joined to any pending, when that turn is already
// coming: a held run's turn end, a limited run's resume, a turn end already pending with owner words, or a turn end
// handed to the run and not yet taken; each continues the step with them, the turn end in place of a round. A running
// turn is interrupted and its end is continued with text, in place of a round. A run with no turn running and none
// coming, such as one waiting for the steps it started, is continued with text at once, which starts its next turn. An
// interrupt error is returned and leaves nothing pending. A failed continue ends the step failed and is returned. Each
// landed change stores the loop state: a pending text when it is set, and the held state when a held run resumes, in the
// write of its prompt.
func (r *stepRun) nudgeOwner(ctx context.Context, text string) error {
	held := r.held.Load()
	switch {
	case held && r.heldEnded:
		r.unhold()
		return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderOwner})
	case held, r.limited, r.ownerNudge != "", len(r.returns) > 0:
		r.ownerNudge = joinNudges(r.ownerNudge, text)
		r.saveLoop(ctx)
		return nil
	case r.watch.turnRunning():
		if err := r.sessions.Interrupt(ctx, r.id); err != nil {
			return fmt.Errorf("interrupt step %s: %w", r.id, err)
		}
		r.ownerNudge = text
		r.saveLoop(ctx)
		return nil
	}
	return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderOwner})
}

// queueOwner queues text, the owner's words, beside a run whose loop is running its gate, and reports whether it did. The
// loop takes no call during a gate, so the words wait for the round the gate checks: once that round's return is stored,
// the step is continued with them in place of the round's outcome (see continueOwner). The loop state is stored with the
// words at once, so a restart during the gate keeps them (see restoreOwnerWords). It reads the loop state under gateMu,
// which orders it after every change the loop made before the gate began; the gate's own stage change is made under
// gateMu too (see commitGateStart). A run with no gate running queues nothing.
func (r *stepRun) queueOwner(ctx context.Context, text string) bool {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	if !r.gating {
		return false
	}
	r.afterRound = joinNudges(r.afterRound, text)
	r.putLoopLocked(ctx)
	return true
}

// putLoopLocked queues the loop state with Put, as saveLoop does, with gateMu held.
func (r *stepRun) putLoopLocked(ctx context.Context) {
	if err := r.writer.Put(ctx, r.id, r.loopStateLocked()); err != nil {
		r.logger.ErrorContext(ctx, "save loop state of step", "step", r.id, "err", err)
	}
}

// commitGateStart moves the loop into the gate stage and stores gate with the loop state, which a gate's Started does
// before the gate launches. The stage moves under gateMu, since queueOwner reads the loop state from the owner's
// goroutine while the gate runs. Words queued after the loop state was read and before this write was queued are stored
// ahead of it and overwritten by it, so the loop state is stored again after it whenever words are queued.
func (r *stepRun) commitGateStart(ctx context.Context, gate store.StepGate) error {
	r.gateMu.Lock()
	r.setStage(store.StepStageGate)
	loop := r.loopStateLocked()
	r.gateMu.Unlock()
	if err := r.writer.Commit(ctx, r.id, gate, loop); err != nil {
		return err
	}
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	if r.afterRound != "" {
		r.putLoopLocked(ctx)
	}
	return nil
}

// takeAfterRound returns the owner's words queued while the run's gate ran, and clears them. The write that continues
// the step with them stores the clear.
func (r *stepRun) takeAfterRound() string {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	words := r.afterRound
	r.afterRound = ""
	return words
}

// restoreOwnerWords restores the owner's words a re-adopted row stores. Words stored while the loop was in checks or its
// gate were queued while the gate ran, and wait for that round's outcome (see continueOwner); the words of any other stage
// are the next turn end's, as a nudge left them.
func (r *stepRun) restoreOwnerWords(row store.StepRow) {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	if row.LoopStage == store.StepStageChecks || row.LoopStage == store.StepStageGate {
		r.afterRound = row.LoopOwnerNudge
		return
	}
	r.ownerNudge = row.LoopOwnerNudge
}

// continueOwner continues the step with words, the owner's words that waited for round, the round its gate checked, once
// its return is stored. They take the place of the round's outcome, so no judge, send-back or end comes before the step
// hears them. A round with failed checks names them ahead of the words, so the step still learns what to fix. The words
// are new information, so the send clears the rounds sent back (see ownerSpoke) and adds none: the round is not compared
// with those before it, and the rounds after it are compared only with each other. It reports whether the run goes on.
func (r *stepRun) continueOwner(ctx context.Context, round int, checks []store.StepCheck, words string) bool {
	prompt := StepPrompt{Text: words, Sender: store.PromptSenderOwner}
	if failures := stepLoopFailures(checks); len(failures) > 0 {
		prompt.Text = joinNudges("Your return failed these checks:\n- "+strings.Join(failures, "\n- "), words)
		prompt.Round = round
	}
	return r.continueWith(ctx, prompt)
}

// resumeLimited sends the owner's resume prompt to a limited run, which respawns its released process in its session. It
// runs in the loop goroutine. A run that no limit holds refuses with ErrStepNotLimited. The prompt carries no PromptID.
func (r *stepRun) resumeLimited(ctx context.Context) error {
	if !r.limited {
		return ErrStepNotLimited
	}
	return r.resumeWith(ctx, StepPrompt{Text: stepResumePrompt, Sender: store.PromptSenderOwner})
}

// autoResumeLimited sends the automatic resume to a limited run for the limit that resets at resets. It runs in the loop
// goroutine. A run that no limit holds, or whose limit resets at another time, refuses with ErrStepNotLimited and sends
// nothing. The prompt carries the PromptID derived from the step and the reset.
func (r *stepRun) autoResumeLimited(ctx context.Context, resets time.Time) error {
	if !r.limited || r.limitResets.Unix() != resets.Unix() {
		return ErrStepNotLimited
	}
	return r.resumeWith(ctx, StepPrompt{
		Text: stepResumePrompt, Sender: store.PromptSenderEngine, PromptID: resumePromptID(r.id, resets.Unix()),
	})
}

// probeResumeLimited sends the automatic resume to a run held by a limit with no known reset, stored at since. It runs
// in the loop goroutine. A run that no limit holds, or whose limit names a reset, refuses with ErrStepNotLimited and
// sends nothing. The prompt carries the PromptID derived from the step and since, so each limit's resume is sent once.
func (r *stepRun) probeResumeLimited(ctx context.Context, since time.Time) error {
	if !r.limited || !r.limitResets.IsZero() {
		return ErrStepNotLimited
	}
	return r.resumeWith(ctx, StepPrompt{
		Text: stepResumePrompt, Sender: store.PromptSenderEngine, PromptID: resumePromptID(r.id, since.Unix()),
	})
}

// resumeWith sends prompt to a limited run, which respawns its released process in its session. It runs in the loop
// goroutine. Owner words queued while the run was limited follow the prompt's text in the same prompt, which is then the
// owner's, and the resume clears them and the rounds sent back (see ownerSpoke). A failed Continue ends the step failed, naming the continue fault. A
// sent resume clears the limit, moves the loop into turn, restarts an agent gate step's limit from now, so the wait for the
// reset never ends it overtime, and stores the loop state with the step's stored rate limit deleted and its due rows closed
// in one write. A resume that is stored wakes the caller events (see wakeCaller).
func (r *stepRun) resumeWith(ctx context.Context, prompt StepPrompt) error {
	// Pause skips limited rows. Keep the launch and clearing the limit
	// together so the pause sees either a held step or a stoppable one.
	release, err := admitStepModel(ctx, r.store, r.epic)
	if err != nil {
		return err
	}
	defer release()
	if r.ownerNudge != "" {
		prompt.Text = joinNudges(prompt.Text, r.ownerNudge)
		prompt.Sender = store.PromptSenderOwner
	}
	if err = r.sessions.Continue(ctx, r.id, prompt); err != nil {
		err = fmt.Errorf("continue step %s: %w", r.id, err)
		r.finishFault(ctx, store.StepFaultContinue, err.Error())
		return err
	}
	r.ownerSpoke(prompt)
	r.ownerNudge = ""
	r.limited = false
	r.limitKind, r.limitResets = "", time.Time{}
	r.setStage(store.StepStageTurn)
	if r.agentGate != nil {
		r.gateFrom = r.now()
	}
	// The limit's stored rate limit is cleared with the loop state, before the resumed turn's end is handled, so that
	// turn end does not read the old limit as its own.
	err = r.writer.Commit(ctx, r.id, store.EngineRateLimitCleared{ID: r.id}, store.StepDueResumesClosed{ID: r.id},
		r.loopState())
	if err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record resume of step %s: %v", r.id, err))
		return err
	}
	r.wakeCaller()
	return nil
}

// turnRunning reports whether a turn is running as the watch has seen its events.
func (w *stepWatch) turnRunning() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running
}

// Hold interrupts the running turn of the step with id and holds the step: it stays held until it is stopped or nudged,
// and the end of the held turn is no round. The hold runs in the step's loop. Hold returns ErrStepNoTurn when no turn is
// running, ErrStepHeld when the step is already held, ErrStepGating when the step is running its gate, and
// ErrStepNotRunning when the step has ended or has no loop. An id with no row returns an error matching store.ErrNoStep.
// An interrupt error is returned and leaves the step unheld.
func (s *Steps) Hold(ctx context.Context, id string) error {
	defer s.calls.enter()()
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	if run == nil {
		if _, err := s.Status(ctx, id); err != nil {
			return err
		}
		return ErrStepNotRunning
	}
	return run.do(ctx, run.hold)
}

// Held reports whether the step with id is held. A step with no loop is not held.
func (s *Steps) Held(id string) bool {
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	return run != nil && run.held.Load()
}

// Nudge sends text to the step with id as the owner's message, whatever state the step is in. A held step resumes with
// it. A running turn is interrupted and its end is continued with text in place of a round. A step with no turn running
// gets it with its next turn: the one already coming, a limited step's resume, or, when none is coming, a turn it starts
// at once. A step running its gate gets it once the gate's round is stored, in place of that round's outcome (see
// stepRun.deliverOwner). Nudge is no watchdog nudge, so the monitor's nudges are left as they are, and it does not replace
// the watchdog's pending text, which is continued ahead of the owner's. Nudge returns ErrEmptyPrompt for empty text, an
// error matching store.ErrNoStep for an id with no row, and ErrStepNotRunning when the step has ended or has no loop. An
// interrupt or continue error is returned.
func (s *Steps) Nudge(ctx context.Context, id, text string) error {
	defer s.calls.enter()()
	if text == "" {
		return ErrEmptyPrompt
	}
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.deliverOwner(ctx, text)
}

// Resume resumes the limited step with id: it sends the owner's prompt that the usage limit has reset, which respawns the
// step's released process in its session with --resume. The resume runs in the step's loop, as Hold does. Resume returns
// ErrStepNotLimited for a step that no limit holds, ErrStepNotRunning when the step has ended or has no loop, and
// ErrStepGating when the step is running its gate. An id with no row returns an error matching store.ErrNoStep. A
// Continue error ends the step failed and is returned.
func (s *Steps) Resume(ctx context.Context, id string) error {
	defer s.calls.enter()()
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, run.resumeLimited)
}

// AutoResume resumes the limited step with id for the usage limit that resets at resets, the reset a due row of the step
// names. It runs in the step's loop as Resume does, and sends the resume prompt under the PromptID derived from the step
// and resets. It returns ErrStepNotLimited, and sends nothing, when no limit holds the step or its limit resets at another
// time. A prompt of the step already stored under that PromptID is not sent again: the resume only clears the limit and
// closes the due rows. Its other errors are Resume's: an error matching ErrStepGating, ErrStepNotRunning or
// store.ErrNoStep is returned as Resume returns it.
func (s *Steps) AutoResume(ctx context.Context, id string, resets time.Time) error {
	defer s.calls.enter()()
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, func(ctx context.Context) error {
		return run.autoResumeLimited(ctx, resets)
	})
}

// ProbeResume resumes the step with id that a usage limit with no known reset, stored at since, holds, as AutoResume
// resumes one whose reset has passed. The due pass calls it once a limit reading shows the step's account usable again,
// or once the row's backoff has passed. It refuses as AutoResume does, with ErrStepNotLimited for a step that no such
// limit holds.
func (s *Steps) ProbeResume(ctx context.Context, id string, since time.Time) error {
	defer s.calls.enter()()
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, func(ctx context.Context) error {
		return run.probeResumeLimited(ctx, since)
	})
}

// ErrStepNotEscalated reports an escalation ruling on a step that no escalate verdict holds.
var ErrStepNotEscalated = errors.New(
	"step is not held by an escalation, so there is no ruling to carry out; read its status, or nudge or stop it",
)

// errEscalatedTurnEnding reports a ruling on an escalated step whose held turn has not ended. The ruling waits for that
// turn's end, so its prompt follows the turn. Steps.ResumeEscalated waits and asks again; no caller sees it.
var errEscalatedTurnEnding = errors.New("the held turn of the escalated step has not ended")

// ResumeEscalated resumes the step with id that an escalation holds: it clears the hold and the escalation, and sends text
// to the step's session as an engine prompt, which continues the same session. A held turn still ending is waited for, so
// the prompt follows its end, and ctx ends the wait. The resume runs in the step's loop, as Resume does. It returns
// ErrEmptyPrompt for empty text, ErrStepNotEscalated for a step no escalation holds, ErrStepNotRunning for a step that has
// ended or has no loop, and an error matching store.ErrNoStep for an id with no row.
func (s *Steps) ResumeEscalated(ctx context.Context, id, text string) error {
	defer s.calls.enter()()
	if text == "" {
		return ErrEmptyPrompt
	}
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	for {
		err = run.do(ctx, func(ctx context.Context) error { return run.resumeEscalated(ctx, text) })
		if !errors.Is(err, errEscalatedTurnEnding) {
			return err
		}
		select {
		case <-run.heldEndSig:
		case <-run.runDone:
			return ErrStepNotRunning
		case <-ctx.Done():
			return fmt.Errorf("resume step %s: %w", id, ctx.Err())
		}
	}
}

// EndEscalated ends the step with id that an escalation holds, once, with end `escalated` and the watch evidence it was held
// with as its reason, and stops its session as its end does. The end runs in the step's loop, as Hold does. It returns
// ErrStepNotEscalated for a step no escalation holds, ErrStepNotRunning for a step that has ended or has no loop, and an
// error matching store.ErrNoStep for an id with no row.
func (s *Steps) EndEscalated(ctx context.Context, id string) error {
	defer s.calls.enter()()
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, run.endEscalated)
}

// resumeEscalated sends text to the run an escalation holds, as an engine prompt, once its held turn has ended. It runs in
// the loop goroutine. A run no escalation holds refuses with ErrStepNotEscalated, and one whose held turn has not ended
// refuses with errEscalatedTurnEnding, so the caller waits for that end and asks again. The hold and the escalation are
// cleared in the write that stores the prompt, which continueStep makes.
func (r *stepRun) resumeEscalated(ctx context.Context, text string) error {
	if !r.held.Load() || r.escalated == "" {
		return ErrStepNotEscalated
	}
	if !r.heldEnded {
		return errEscalatedTurnEnding
	}
	r.unhold()
	return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderEngine})
}

// endEscalated ends the run an escalation holds, with end escalated and its evidence as the reason. It runs in the loop
// goroutine. A run no escalation holds refuses with ErrStepNotEscalated and ends nothing.
func (r *stepRun) endEscalated(ctx context.Context) error {
	if !r.held.Load() || r.escalated == "" {
		return ErrStepNotEscalated
	}
	r.finish(ctx, EndEscalated, "", r.escalated)
	return nil
}

// runOf returns the run of the step with id. It returns ErrStepNotRunning when the step has no loop, and an error matching
// store.ErrNoStep when no row has id.
func (s *Steps) runOf(ctx context.Context, id string) (*stepRun, error) {
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	if run != nil {
		return run, nil
	}
	if _, err := s.Status(ctx, id); err != nil {
		return nil, err
	}
	return nil, ErrStepNotRunning
}
