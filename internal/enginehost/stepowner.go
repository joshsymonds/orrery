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

// do runs act in the run's loop goroutine and returns its error. It returns ErrStepNotRunning once the run has ended,
// and ctx's error when ctx ends before the loop takes the action. Once the loop has taken it, do waits for the reply,
// which the loop always sends.
func (r *stepRun) do(ctx context.Context, act func(ctx context.Context) error) error {
	call := stepOwnerCall{act: act, reply: make(chan error, 1)}
	select {
	case r.calls <- call:
	case <-r.ended:
		return ErrStepNotRunning
	case <-r.runDone:
		return ErrStepNotRunning
	case <-ctx.Done():
		return fmt.Errorf("owner action on step %s: %w", r.id, ctx.Err())
	}
	return <-call.reply
}

// hold interrupts the running turn and marks the run held. It runs in the loop goroutine. A held run refuses first,
// then a run with no turn running. An interrupt error is returned with the run unheld. A landed hold drops the owner's
// words pending for the turn, so the held turn's end continues nothing, and stores the loop state in the held stage.
func (r *stepRun) hold(ctx context.Context) error {
	if r.held.Load() {
		return ErrStepHeld
	}
	if !r.turning.Load() {
		return ErrStepNoTurn
	}
	if err := r.sessions.Interrupt(ctx, r.id); err != nil {
		return fmt.Errorf("interrupt step %s: %w", r.id, err)
	}
	r.ownerNudge = ""
	r.held.Store(true)
	r.setStage(store.StepStageHeld)
	r.saveLoop(ctx)
	return nil
}

// unhold clears the hold of the run. It runs in the loop goroutine.
func (r *stepRun) unhold() {
	r.held.Store(false)
	r.heldEnded = false
}

// nudgeOwner sends text to the run as the owner's message. It runs in the loop goroutine. A held run whose held turn has
// ended resumes with text at once. The words wait for the next turn, joined to any pending, when that turn is already
// coming: a held run's turn end, a limited run's resume, a turn end already pending with owner words, or a turn end
// handed to the run and not yet taken; each continues the step with them, the turn end in place of a round. A running
// turn is interrupted and its end is continued with text, in place of a round. A run with no turn running and none
// coming, such as one waiting for the steps it started, is continued with text at once, which starts its next turn. An
// interrupt error is returned and leaves nothing pending. A failed continue ends the step failed and is returned. Each
// landed change stores the loop state: a pending text when it is set, and the held state when a held run resumes, in the
// write of its prompt. A delivery execution that may not continue takes no words, and its running turn is not
// interrupted for them (see refuseContinuation).
func (r *stepRun) nudgeOwner(ctx context.Context, text string) error {
	if !r.mayContinue(ctx) {
		return r.refuseContinuation(ctx)
	}
	held := r.held.Load()
	switch {
	case held && r.heldEnded:
		r.unhold()
		return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderOwner})
	case held, r.limited, r.ownerNudge != "", len(r.returns) > 0:
		r.ownerNudge = joinNudges(r.ownerNudge, text)
		r.saveLoop(ctx)
		return nil
	case r.turning.Load():
		if err := r.sessions.Interrupt(ctx, r.id); err != nil {
			return fmt.Errorf("interrupt step %s: %w", r.id, err)
		}
		r.ownerNudge = text
		r.saveLoop(ctx)
		return nil
	}
	return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderOwner})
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
// goroutine. Owner words queued while the run was limited follow the prompt's text in the same prompt, which is then
// the owner's, and the resume clears them and the rounds sent back (see ownerSpoke). A failed Continue ends the step
// failed, naming the continue fault. A sent resume clears the limit, moves the loop into turn, and stores the loop
// state with the step's stored rate limit deleted and its due rows closed in one write. A resume that is stored wakes
// the caller events (see wakeCaller). A delivery execution that may not continue is ended instead, with its process
// left stopped (see refuseContinuation).
func (r *stepRun) resumeWith(ctx context.Context, prompt StepPrompt) error {
	if !r.mayContinue(ctx) {
		return r.refuseContinuation(ctx)
	}
	if r.ownerNudge != "" {
		prompt.Text = joinNudges(prompt.Text, r.ownerNudge)
		prompt.Sender = store.PromptSenderOwner
	}
	if err := r.sessions.Continue(ctx, r.id, prompt); err != nil {
		err = fmt.Errorf("continue step %s: %w", r.id, err)
		r.finishFault(ctx, store.StepFaultContinue, err.Error())
		return err
	}
	r.ownerSpoke(prompt)
	r.ownerNudge = ""
	r.limited = false
	r.limitKind, r.limitResets = "", time.Time{}
	r.setStage(store.StepStageTurn)
	// The limit's stored rate limit is cleared with the loop state, before the resumed turn's end is handled, so that
	// turn end does not read the old limit as its own.
	err := r.writer.Commit(ctx, r.id, store.EngineRateLimitCleared{ID: r.id}, store.StepDueResumesClosed{ID: r.id},
		r.loopState())
	if err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record resume of step %s: %v", r.id, err))
		return err
	}
	r.wakeCaller()
	return nil
}

// Hold interrupts the running turn of the step with id and holds the step: it stays held until it is stopped or nudged,
// and the end of the held turn is no round. The hold runs in the step's loop. Hold returns ErrStepNoTurn when no turn
// is running, ErrStepHeld when the step is already held, and ErrStepNotRunning when the step has ended or has no loop.
// An id with no row returns an error matching store.ErrNoStep. An interrupt error is returned and leaves the step
// unheld.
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
// gets it with its next turn: the one already coming, a limited step's resume, or, when none is coming, a turn it
// starts at once. Nudge returns ErrEmptyPrompt for empty text, an error matching store.ErrNoStep for an id with no row,
// and ErrStepNotRunning when the step has ended or has no loop. An interrupt or continue error is returned.
func (s *Steps) Nudge(ctx context.Context, id, text string) error {
	defer s.calls.enter()()
	if text == "" {
		return ErrEmptyPrompt
	}
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, func(ctx context.Context) error { return run.nudgeOwner(ctx, text) })
}

// Resume resumes the limited step with id: it sends the owner's prompt that the usage limit has reset, which respawns
// the step's released process in its session with --resume. The resume runs in the step's loop, as Hold does. Resume
// returns ErrStepNotLimited for a step that no limit holds, and ErrStepNotRunning when the step has ended or has no
// loop. An id with no row returns an error matching store.ErrNoStep. A Continue error ends the step failed and is
// returned.
func (s *Steps) Resume(ctx context.Context, id string) error {
	defer s.calls.enter()()
	run, err := s.runOf(ctx, id)
	if err != nil {
		return err
	}
	return run.do(ctx, run.resumeLimited)
}

// AutoResume resumes the limited step with id for the usage limit that resets at resets, the reset a due row of the
// step names. It runs in the step's loop as Resume does, and sends the resume prompt under the PromptID derived from
// the step and resets. It returns ErrStepNotLimited, and sends nothing, when no limit holds the step or its limit
// resets at another time. A prompt of the step already stored under that PromptID is not sent again: the resume only
// clears the limit and closes the due rows. Its other errors are Resume's: an error matching ErrStepNotRunning or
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
