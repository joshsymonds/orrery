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

// ErrStepNoTurn reports a hold of a step whose session has no turn running.
var ErrStepNoTurn = errors.New("step has no turn running")

// ErrStepHeld reports a hold of a step that is already held.
var ErrStepHeld = errors.New("step is held")

// ErrStepNotRunning reports an owner action on a step that has ended.
var ErrStepNotRunning = errors.New("step is not running")

// ErrStepGating reports an owner action on a step that is running its gate.
var ErrStepGating = errors.New("step is running its gate")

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

// nudgeOwner sends text to the run as the owner's message. It runs in the loop goroutine. A held run resumes with text:
// at once when its held turn has already ended, and at that turn end otherwise, where the end is no round. A running turn
// is interrupted and its end is continued with text, in place of a round. A run with no turn running and not held
// refuses with ErrStepNoTurn. Text sent while a nudge is already pending joins it. An interrupt error is returned and
// leaves nothing pending. A failed continue ends the step failed and is returned. Each landed change stores the loop
// state: a pending text when it is set, and the held state when a held run resumes, in the write of its prompt.
func (r *stepRun) nudgeOwner(ctx context.Context, text string) error {
	if r.held.Load() {
		if !r.heldEnded {
			r.ownerNudge = joinNudges(r.ownerNudge, text)
			r.saveLoop(ctx)
			return nil
		}
		r.held.Store(false)
		r.heldEnded = false
		return r.continueStep(ctx, StepPrompt{Text: text, Sender: store.PromptSenderOwner})
	}
	if !r.watch.turnRunning() {
		return ErrStepNoTurn
	}
	if r.ownerNudge != "" {
		r.ownerNudge = joinNudges(r.ownerNudge, text)
		r.saveLoop(ctx)
		return nil
	}
	if err := r.sessions.Interrupt(ctx, r.id); err != nil {
		return fmt.Errorf("interrupt step %s: %w", r.id, err)
	}
	r.ownerNudge = text
	r.saveLoop(ctx)
	return nil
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

// probeResumeLimited sends the automatic resume to a run held by a limit with no known reset, stored at since. It runs in
// the loop goroutine. A run that no limit holds, or whose limit names a reset, refuses with ErrStepNotLimited and sends
// nothing. The prompt carries the PromptID derived from the step and since, so each limit's resume is sent once.
func (r *stepRun) probeResumeLimited(ctx context.Context, since time.Time) error {
	if !r.limited || !r.limitResets.IsZero() {
		return ErrStepNotLimited
	}
	return r.resumeWith(ctx, StepPrompt{
		Text: stepResumePrompt, Sender: store.PromptSenderEngine, PromptID: resumePromptID(r.id, since.Unix()),
	})
}

// resumeWith sends prompt to a limited run, which respawns its released process in its session. It runs in the loop
// goroutine. A failed Continue ends the step failed. A
// sent resume clears the limit, moves the loop into turn, restarts an agent gate step's limit from now, so the wait for the
// reset never ends it overtime, and stores the loop state with the step's stored rate limit deleted and its due rows closed
// in one write. A resume that is stored wakes the caller events (see wakeCaller).
func (r *stepRun) resumeWith(ctx context.Context, prompt StepPrompt) error {
	if err := r.sessions.Continue(ctx, r.id, prompt); err != nil {
		err = fmt.Errorf("continue step %s: %w", r.id, err)
		r.finish(ctx, stepLoopEndFailed, "", err.Error())
		return err
	}
	r.limited = false
	r.limitKind, r.limitResets = "", time.Time{}
	r.setStage(store.StepStageTurn)
	if r.agentGate != nil {
		r.gateFrom = r.now()
	}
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

// Nudge sends text to the step with id as the owner's message. A held step resumes with it. A running turn is
// interrupted and its end is continued with text in place of a round, and it is refused with ErrStepNoTurn when no turn
// is running. A step running its gate refuses with ErrStepGating at once. Nudge does not spend the watchdog's one nudge
// or replace its pending text; a pending watchdog text is continued ahead of the owner's. Nudge returns ErrEmptyPrompt for
// empty text, an error matching store.ErrNoStep for an id with no row, and ErrStepNotRunning when the step has ended or
// has no loop. An interrupt or continue error is returned.
func (s *Steps) Nudge(ctx context.Context, id, text string) error {
	defer s.calls.enter()()
	if text == "" {
		return ErrEmptyPrompt
	}
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	if run == nil {
		if _, err := s.Status(ctx, id); err != nil {
			return err
		}
		return ErrStepNotRunning
	}
	return run.do(ctx, func(ctx context.Context) error {
		return run.nudgeOwner(ctx, text)
	})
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
