package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/promptsize"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/telemetry"
)

// StepPrompt is a prompt sent to a step session as its next message. Sender is who sent it, which the engine stores with
// it: brief, engine or owner. Round is the round of a send-back, and zero when the prompt carries none. PromptID is the
// client-chosen id of the prompt, and empty when it carries none. Loop, when set, is the step's loop state, stored in
// the one write that stores the prompt, so a restart never finds the one without the other.
type StepPrompt struct {
	After    int64
	Text     string
	Sender   string
	Round    int
	PromptID string
	Loop     *store.StepLoop
}

// fileContinuer checks the directory of a respawned step on its host (see Manager.continueWithFiles).
type fileContinuer interface {
	continueWithFiles(ctx context.Context, id string, prompt StepPrompt, files hostexec.Files) error
}

// hostSessions continues a step through its host when the sessions can check the directory there.
type hostSessions struct {
	stepSessions
	host hostexec.Host
}

// Continue sends prompt to the session as its next message, through the run's host when the session names files.
func (h hostSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	var err error
	if fc, ok := h.stepSessions.(fileContinuer); ok {
		err = fc.continueWithFiles(ctx, id, prompt, h.host)
	} else {
		err = h.stepSessions.Continue(ctx, id, prompt)
	}
	if err != nil {
		return fmt.Errorf("continue step %s through its host: %w", id, err)
	}
	return nil
}

// stepSessions is what a step run drives: its session starts, is interrupted, takes a follow-up message, is released, and
// stops. Manager satisfies it.
type stepSessions interface {
	StartStep(ctx context.Context, step StepSession) error
	Interrupt(ctx context.Context, id string) error
	Continue(ctx context.Context, id string, prompt StepPrompt) error
	// Release stops the process of a live step without ending the step, so a later Continue respawns it.
	Release(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
}

// The ends a step run stores.
const (
	stepLoopEndDone         = "done"
	stepLoopEndReturned     = "returned"
	stepLoopEndChecksFailed = "checks_failed"
	stepLoopEndFailed       = "failed"
)

// The names of the checks a step loop stores with each return. stepLoopTurnName is the check a round whose turn ended
// in error with no structured return fails in place of the schema check (see checkReturn).
const (
	stepLoopSchemaName = "schema"
	stepLoopTurnName   = "turn"
)

// stepLoopBuffer is the capacity of the returns and exits channels. A send waits only while the buffer is full.
const stepLoopBuffer = 8

// apiErrorRateLimit is the API error an assistant message carries on a turn that hit a usage limit.
const apiErrorRateLimit = "rate_limit"

// The terminal reasons of a turn Claude Code ends because it refused the step's prompt as too long, and the number of
// the prompt's largest sections a refusal names (see promptRefused).
const (
	terminalBlockingLimit = "blocking_limit"
	terminalPromptTooLong = "prompt_too_long"
	refusalSectionCount   = 5
)

// stepRunConfig is what a stepRun is built from. A writing step may change its worktree: its done return is checked
// with commitChecks against start and owned in dir on host. A read-only step runs in dir too, and each of its returns
// is compared with checkout, the state its checkout was in at its start; a moved checkout fails the return, which is
// sent back to restore it. A read-only step's done return passes on its schema check alone. A nil cleanup has nothing
// to run. The run reads now as its clock, time.Now when now is nil. prompt is the step's first prompt. wake is called
// once each stored end or usage-limit hold, after each prompt the run sends its session and after each resume of a
// limited run, and when a busy loop becomes available to a waiting sender. A nil wake does nothing.
type stepRunConfig struct {
	goals *Goals
	// closing closes when the Steps that runs the step's loop closes. A step's end bounds its work on its host by it, so
	// a shutdown never waits on a host that cannot answer (see finishEnd). Nil never closes: a run with no loop, which an
	// explicit Stop ends, is bounded by its caller's context alone.
	closing   <-chan struct{}
	id        string
	schema    string
	doneValue string
	// delivery marks a delivery execution (see StepStart.DeliveryID), whose every valid return ends it (see
	// settleDelivery).
	delivery bool
	// deliveryAllowed is StepsConfig.DeliveryAllowed, asked before each prompt of a delivery execution (see mayContinue).
	// Nil allows every one.
	deliveryAllowed func(ctx context.Context, id string) bool

	prompt   string
	sessions stepSessions
	store    StepStore
	writer   *Writer
	logger   *slog.Logger
	cleanup  func(context.Context) error
	now      func() time.Time
	wake     func()

	host     hostexec.Host
	writing  bool
	dir      string
	checkout stepCheckout
	start    string
	owned    []string

	// restore, when set, is the state a re-adopted step resumes from. run takes it up before it takes any return or
	// exit.
	restore *stepRestore
	// promptBytes and promptSections are the prompt's size as the row stores it: Steps.Start stores what it measured, and
	// a re-adopted run reads the row. A refused prompt is named by them (see promptRefused).
	promptBytes    int64
	promptSections []store.PromptSection
	// metrics counts each prompt a turn refuses (see promptRefused). A nil metrics counts none.
	metrics *telemetry.Daemon
}

// stepRestore is the state a re-adopted step resumes from: its row as the store holds it, and the turn end its session
// last ended after its last prompt. Turn is that turn end when Found is set, and Found is what store.StepTurn returns:
// unset means the turn the last prompt started is still running. Worked is whether the session did work, as
// store.StepWorked reports it.
type stepRestore struct {
	Row    store.StepRow
	Turn   store.StepTurnEnd
	Found  bool
	Worked bool
}

// stepRun runs one step's loop. Each return is one round: it is checked and stored with its checks, and a failing
// return is sent back to the session by Continue, until a round fails as one before it did (see retry). A passing
// return ends the step done when its status is doneValue and returned otherwise. Exited ends it failed.
type stepRun struct {
	stepRunConfig

	returns chan session.TurnEnded
	exits   chan string

	// A failed read leaves the last turn undecided. Only run arms and consumes
	// its retry. A later prompt or turn supersedes it, as on re-adoption.
	afterReadError func(time.Duration) <-chan time.Time
	retryAt        <-chan time.Time
	replay         func() bool
	// An automatic prompt must not supersede a final return awaiting a Goal read.
	retryFinal bool
	// restarting is set before an exit that ends the step engine_restarted is handed to exits (see ExitedRestarted), so that run ends
	// the step engine_restarted once it takes that exit.
	restarting atomic.Bool
	// turning is set while a turn of the session runs. Event sets and clears it on the session's goroutine, and resume
	// sets it for a re-adopted step whose last prompt has no stored turn end.
	turning atomic.Bool
	// ownerNudge is the owner's text the next turn end is continued with, whatever that turn end is. It is set by a landed
	// owner nudge and cleared by the next turn end.
	ownerNudge string
	// heldEnded is set when a held run's turn end has been handled, so an owner nudge continues the step at once.
	heldEnded bool
	// rateLimit is set when the session hands the run an assistant message that carries the rate limit error. Event sets it
	// on the session's goroutine, and the next turn end clears it.
	rateLimit atomic.Bool
	// worked is set once the session did work: the run is handed a block that is work (see blockIsWork), or a re-adopted
	// run resumes from a session that stored some (see resume). A turn refused its prompt as too long before any work is
	// no round (see promptRefused). Event sets it on the session's goroutine, and it is never cleared.
	worked atomic.Bool
	// limited is set once a turn has ended on a usage limit. A limited run spends nothing and ignores its exits. limitKind
	// and limitResets are the kind and reset the limit was stored with, empty and zero when unknown.
	limited     bool
	limitKind   string
	limitResets time.Time
	// limitReleased is set by Steps.Stop when the step's stored row is limited: its process was released for the limit, so
	// finish stops no session. Nothing else sets it, since a failed resume may leave a respawned process live.
	limitReleased bool
	// round is the number of the step's latest stored round. A turn end that is no continuation is the next round, which
	// checkReturn checks, and it becomes round once its return is stored, so round is always the round the store holds.
	round int
	// stage is the stage the loop is in, and stageFrom the clock reading it started at. setStage moves both, and every
	// loop-state write stores them.
	stage     string
	stageFrom time.Time
	// failures are the rounds the loop sent back for their failed checks since the last round that passed its checks, or
	// since the owner's words last reached the step, each with its repeat key (see repeatKey), oldest first. A failed
	// round whose key is one of theirs repeats that round, which ends the step checks_failed (see retry).
	failures []store.StepLoopFailure
	// ended is closed once finish has acted.
	ended chan struct{}
	// runDone is closed when run returns, so Return and Exited never wait on a run that will not drain them.
	runDone chan struct{}
	// Owner actions wait for cleanup. Automatic deliveries release the scheduler before host cleanup.
	calls      chan stepOwnerCall
	deliveries chan stepDelivery
	// redeliver asks the loop to wake senders when it can take an event again.
	redeliver chan struct{}
	// held is set when a hold lands. A held run's turn ends are no round. Run sets it and Steps.Held reads it.
	held atomic.Bool
	once sync.Once
}

// newStepRun returns a stepRun built from cfg that is not running. Call run to start it. cfg's host is required and has
// no default: it is the host the step's git and worktrees run on. Every caller passes the host its row or start names,
// so a run is never built to run on this machine by default.
func newStepRun(cfg stepRunConfig) *stepRun {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.sessions != nil {
		cfg.sessions = hostSessions{stepSessions: cfg.sessions, host: cfg.host}
	}
	return &stepRun{
		stepRunConfig: cfg,
		stage:         store.StepStageTurn,
		stageFrom:     cfg.now(),
		returns:       make(chan session.TurnEnded, stepLoopBuffer),
		exits:         make(chan string, stepLoopBuffer),
		ended:         make(chan struct{}),
		runDone:       make(chan struct{}),
		calls:         make(chan stepOwnerCall),
		deliveries:    make(chan stepDelivery),
		redeliver:     make(chan struct{}, 1),

		afterReadError: time.After,
	}
}

// Event notes whether a turn of the session runs, marks the session worked at a block that is work (see blockIsWork),
// and notes an assistant message that carries the rate limit error for the next turn end. It does not wait on the loop.
func (r *stepRun) Event(event session.Event) {
	switch ev := event.(type) {
	case session.Started:
		r.turning.Store(true)
	case session.TurnEnded, session.Exited:
		r.turning.Store(false)
	case session.AssistantError:
		if ev.Error == apiErrorRateLimit {
			r.rateLimit.Store(true)
		}
	case session.Block:
		if blockIsWork(ev) {
			r.worked.Store(true)
		}
	}
}

// Done reports whether the structured return of ended has the step's done value, or, for a delivery execution, is any
// valid return, so work the step left running holds none of them back. It reads only the step's fixed config, so the
// manager may call it under its lock.
func (r *stepRun) Done(ended session.TurnEnded) bool {
	if r.delivery {
		if r.schema == "" {
			return !ended.IsError
		}
		return validateReturn(r.schema, ended.StructuredOutput) == nil
	}
	var head struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(ended.StructuredOutput, &head) == nil && head.Status == r.doneValue
}

// Return hands the structured return of the session's ended turn to run. It returns once run has queued it, the step has
// ended, or run has returned.
func (r *stepRun) Return(ended session.TurnEnded) {
	select {
	case r.returns <- ended:
	case <-r.ended:
	case <-r.runDone:
	}
}

// Exited hands the session's exit to run with its reason. It returns once run has queued it, the step has ended, or
// run has returned.
func (r *stepRun) Exited(reason string) {
	select {
	case r.exits <- reason:
	case <-r.ended:
	case <-r.runDone:
	}
}

// ExitedRestarted hands the session's exit to run with its reason, as Exited does, but ends the step engine_restarted rather than
// failed: its process ended while its restart waited for its holder (see exitObserver). restarting is set before the exit is handed
// over, so run reads it once it has taken the exit.
func (r *stepRun) ExitedRestarted(reason string) {
	r.restarting.Store(true)
	r.Exited(reason)
}

// run handles returns, exits and owner actions until the step ends or ctx ends. A run with a restore takes it up first.
// A ctx that ends stores no end.
func (r *stepRun) run(ctx context.Context) {
	defer close(r.runDone)
	if r.restore != nil && !r.resume(ctx, *r.restore) {
		return
	}
	for !isClosed(r.ended) {
		redeliver := r.redeliver
		if r.pendingReturn() {
			redeliver = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-redeliver:
			r.wakeCaller()
		case <-r.retryAt:
			if !r.replayRead() {
				return
			}
		case reason := <-r.exits:
			if !r.exitReceived(ctx, reason) {
				return
			}
		case call := <-r.calls:
			call.reply <- call.act(ctx)
		case call := <-r.deliveries:
			r.deliver(ctx, call)
		case ended := <-r.returns:
			if !r.turnEnded(ctx, ended) {
				return
			}
		}
	}
}

// exited handles the session's exit with its reason. A limited run ignores it, since its process was released; an exit that
// ExitedRestarted handed over ends the step engine_restarted, and any other exit ends the step failed. It reports whether the
// run goes on.
func (r *stepRun) exited(ctx context.Context, reason string) bool {
	if r.limited {
		return true
	}
	if r.restarting.Load() {
		r.finish(ctx, stepRestartedEnd, "", reason)
		return false
	}
	r.finish(ctx, stepLoopEndFailed, "", reason)
	return false
}

// exitReceived handles the session's exit with its reason once the turn ends queued before it are handled, so a
// process that exits right after its limit turn leaves the step limited. It reports whether the run goes on.
func (r *stepRun) exitReceived(ctx context.Context, reason string) bool {
	return r.takeQueuedReturns(ctx) && r.exited(ctx, reason)
}

// takeQueuedReturns handles, in order, the turn ends already queued on returns, so that an exit taken after them comes
// after their turn ends. run picks at random between a queued turn end and a queued exit, so this keeps a process that
// exits right after its limit turn limited. It reports whether the run goes on.
func (r *stepRun) takeQueuedReturns(ctx context.Context) bool {
	for {
		select {
		case ended := <-r.returns:
			if !r.turnEnded(ctx, ended) {
				return false
			}
		default:
			return true
		}
	}
}

// resume takes up a re-adopted step from restore. Its loop state is restored, its turn is marked running when no turn
// end was found, and the session is marked worked when the store says it did work. A limited row is restored as
// limited, and its stored turn end is not handled again. A turn end its latest return covers goes to resumeReturn. A
// turn end stored while a background task that runs a model is listed is a return only when it has the done value, as
// Manager.noteEvent hands one, so any other such turn end is left unread and the step waits with no turn running, as a
// live step does. A stored latest return that is not done is likewise left open while work its session waits on is
// open, as resumeReturn leaves it (see awaitingWork), so the step waits the same way. Any other turn end is handled as
// one the session has just given. It reports whether the run goes on.
func (r *stepRun) resume(ctx context.Context, restore stepRestore) bool {
	row := restore.Row
	if restore.Worked {
		r.worked.Store(true)
	}
	r.round = row.LoopRound
	r.stage, r.stageFrom = row.LoopStage, row.LoopStageFrom
	r.failures = row.LoopFailures
	r.ownerNudge = row.LoopOwnerNudge
	r.held.Store(row.LoopHeld)
	r.turning.Store(!restore.Found)
	ended := session.TurnEnded{
		IsError: restore.Turn.IsError, TerminalReason: restore.Turn.TerminalReason, Result: restore.Turn.Result,
		StructuredOutput: json.RawMessage(restore.Turn.Output),
	}
	switch {
	case row.LoopLimited:
		r.limited = true
		r.limitKind, r.limitResets = row.LoopLimitKind, row.LoopLimitResets
		return true
	case !restore.Found:
		return true
	case restore.Turn.Returned:
		return r.resumeReturn(ctx, row)
	case restore.Turn.Awaited && !r.Done(ended):
		return true
	}
	return r.turnEnded(ctx, ended)
}

func (r *stepRun) retryRead(ctx context.Context, err error, replay func() bool) {
	r.logger.ErrorContext(ctx, "retry step turn read", "step", r.id, "err", err)
	r.retryAt = r.afterReadError(callerEventRetry)
	r.replay = replay
}

// A session can start another turn on its own. Let that turn take precedence
// even if the timer wins the select against its queued return.
func (r *stepRun) replayRead() bool {
	replay := r.replay
	r.clearReadRetry()
	return r.turning.Load() || len(r.returns) > 0 || replay()
}

func (r *stepRun) clearReadRetry() {
	r.retryAt, r.replay, r.retryFinal = nil, nil, false
}

// awaitingWork keeps a non-final return open while a child runs or its end is still owed.
// An unreadable wait needs a retry since there may be no further event to wake the step.
func (r *stepRun) awaitingWork(ctx context.Context, value json.RawMessage) (bool, error) {
	if r.Done(session.TurnEnded{StructuredOutput: value}) {
		return false, nil
	}
	if r.goals != nil && !r.delivery && len(value) == 0 {
		waiting, err := r.goals.awaitingWake(ctx, r.id)
		if err != nil || waiting {
			return waiting, err
		}
	}
	open, err := r.store.PendingSteps(ctx, r.id)
	if err != nil {
		return false, fmt.Errorf("read open work of step: %w", err)
	}
	return len(open) > 0, nil
}

// resumeReturn takes up a step whose latest return is stored and covered by its turn end, so nothing has been sent
// since that return. A return that is not done stays open while work its session waits on is open (see awaitingWork).
// Its failed checks, a failed checkout check among them, go to retry, as checkReturn sends them, and are compared with
// the round sent back before them, whose key the row stores. A done return ends the step done, and any other return
// ends it returned. A delivery execution's return is settled by resumeDelivery. It reports whether the run goes on.
func (r *stepRun) resumeReturn(ctx context.Context, row store.StepRow) bool {
	waiting, err := r.awaitingWork(ctx, json.RawMessage(row.Result))
	if err != nil {
		r.retryRead(ctx, err, func() bool { return r.resumeReturn(ctx, row) })
		return true
	}
	if waiting {
		return true
	}
	if r.delivery {
		return r.resumeDelivery(ctx, row)
	}
	checks := stepLoopRoundChecks(row.Checks, row.LoopRound)
	if len(stepLoopFailures(checks)) > 0 {
		return r.retry(ctx, row.LoopRound, checks)
	}
	var head stepReturnHead
	if err = json.Unmarshal([]byte(row.Result), &head); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("read status of step %s: %v", r.id, err))
		return false
	}
	r.endReturn(ctx, head.Status)
	return false
}

// turnEnded handles a turn end the run takes. A turn that ended on a usage limit is handled by limitTurn, and is no
// round. A turn that refused the step's prompt as too long before the session did any work ends the step failed, and is
// no round either (see promptRefused). Whatever else it is, it clears the pending owner nudge. A turn end that
// continues the step stores the clear, and a held step's resume, in the write of the prompt it sends (continueStep), so
// a restart before that write finds the nudge still pending and the step still held, and sends it again. A held step's
// turn end is no round and continues nothing, unless an owner nudge is pending, which resumes the step with it. An
// owner nudge pending continues the step with it, error or not. A turn end with no done return while work its session
// waits on is open is left open, with no round (see awaitingWork). Any other turn end is the next round, which
// checkReturn checks, and a turn that ended in error with no structured return fails its turn check there. It reports
// whether the run goes on.
func (r *stepRun) turnEnded(ctx context.Context, ended session.TurnEnded) bool {
	r.clearReadRetry()
	// A rejected submission has no model return to correct, even after a previous round.
	if ended.IsError && ended.TerminalReason == codex.SubmissionRefused {
		r.finish(ctx, stepLoopEndFailed, "", "Codex refused this submission. "+turnErrorText(ended))
		return false
	}
	if limited, goOn := r.limitTurn(ctx); limited {
		return goOn
	}
	if r.promptRefused(ctx, ended) {
		return false
	}
	owner := r.ownerNudge
	r.ownerNudge = ""
	if r.held.Load() {
		if owner == "" {
			r.heldEnded = true
			return true
		}
		r.unhold()
	}
	if owner != "" {
		return goesOn(r.continueStep(ctx, StepPrompt{Text: owner, Sender: store.PromptSenderOwner}))
	}
	return r.resolveTurn(ctx, ended)
}

// resolveTurn can be replayed on a failed read without consuming limit or owner state twice.
func (r *stepRun) resolveTurn(ctx context.Context, ended session.TurnEnded) bool {
	if r.goals != nil {
		if held, goOn := r.goalTurn(ctx, ended); held {
			return goOn
		}
	}
	waiting, err := r.awaitingWork(ctx, ended.StructuredOutput)
	if err != nil {
		r.retryRead(ctx, err, func() bool { return r.resolveTurn(ctx, ended) })
		return true
	}
	if waiting {
		return true
	}
	return r.checkReturn(ctx, r.round+1, ended)
}

// limitTurn checks whether the turn that has just ended ended on a usage limit: the rate limit the store holds for the
// step, or the rate limit error the session handed the run since the previous turn end. A limited turn drops the hold,
// keeps the owner's pending words for the resume, stores the loop state with its limit, wakes the caller events, and
// releases the step's process, so the step stays open with no process running. It reports whether the turn was limited
// and, when it was, whether the run goes on. A failed read, store or release ends the step failed.
func (r *stepRun) limitTurn(ctx context.Context) (limited, goOn bool) {
	errored := r.rateLimit.Swap(false)
	row, found, err := r.store.StepRateLimit(ctx, r.id)
	if err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("read rate limit of step %s: %v", r.id, err))
		return true, false
	}
	if !found && !errored {
		return false, true
	}
	r.limited = true
	r.limitKind, r.limitResets = "", time.Time{}
	if found {
		r.limitKind, r.limitResets = row.Kind, row.ResetsAt
	}
	r.unhold()
	r.setStage(store.StepStageLimited)
	if err = r.writer.Commit(ctx, r.id, r.loopState()); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record limit of step %s: %v", r.id, err))
		return true, false
	}
	r.wakeCaller()
	if err = r.sessions.Release(ctx, r.id); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("release step %s: %v", r.id, err))
		return true, false
	}
	return true, true
}

// promptRefused ends the step failed, naming store.StepFaultPrompt, when the turn that has just ended refused the
// step's prompt as too long before the session did any work: its terminal reason is blocking_limit or prompt_too_long,
// and the session holds no work (see blockIsWork). Such a turn is no round, so it is not checked or sent back, and no
// further prompt is sent. The reason names the terminal reason, the prompt's bytes and its largest sections (see
// refusalReason), and the refusal is counted by the folded name of the prompt's largest top-level heading and the
// terminal reason. A turn after work is no refusal here, and goes to the turn check. It reports whether the step was
// refused, which ends the run.
func (r *stepRun) promptRefused(ctx context.Context, ended session.TurnEnded) bool {
	if !promptRefusedTurn(ended.TerminalReason) || r.worked.Load() {
		return false
	}
	r.metrics.PromptRefused(ctx, "", promptsize.Measure(r.prompt).Heading(), ended.TerminalReason)
	r.finishFault(ctx, store.StepFaultPrompt, refusalReason(ended.TerminalReason, r.promptBytes, r.promptSections))
	return true
}

// promptRefusedTurn reports whether terminal is a terminal reason Claude Code ends a turn with when it refuses the
// prompt as too long.
func promptRefusedTurn(terminal string) bool {
	return terminal == terminalBlockingLimit || terminal == terminalPromptTooLong
}

// blockIsWork reports whether block is work its session did: a tool call, or a block of an assistant message that
// carries no API error. The blocks of a refused prompt carry the refusal's error, so they are no work, as
// store.StepWorked reads them.
func blockIsWork(block session.Block) bool {
	return block.Kind == session.BlockToolCall || (block.Role == "assistant" && block.APIError == "")
}

// refusalReason returns the reason a step ends failed with when its prompt of bytes bytes, whose largest sections are
// sections, is refused as too long by a turn that ended with terminal reason terminal. It names the terminal reason,
// the bytes, and the first refusalSectionCount of sections, which are the largest first, by name and bytes.
func refusalReason(terminal string, bytes int64, sections []store.PromptSection) string {
	reason := fmt.Sprintf("Claude refused the step's prompt as too long (%s): %s bytes", terminal, digitGroups(bytes))
	largest := sections[:min(len(sections), refusalSectionCount)]
	if len(largest) == 0 {
		return reason
	}
	named := make([]string, len(largest))
	for i, sec := range largest {
		named[i] = sec.Name + " " + digitGroups(sec.Bytes)
	}
	return reason + "; largest sections: " + strings.Join(named, ", ")
}

// digitGroups returns n in decimal with a comma before each group of three digits, as 3,214,551.
func digitGroups(n int64) string {
	digits := fmt.Sprint(n)
	var out strings.Builder
	for i := range len(digits) {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteByte(digits[i])
	}
	return out.String()
}

// continueStep sends prompt to the session as its next message, with the loop in turn as its Loop, so the loop state is
// stored in the write that stores the prompt. A prompt that carries the owner's words clears the rounds sent back in
// that write (see ownerSpoke). A failed store or send ends the step failed, naming the continue fault, and returns the
// error. A sent prompt wakes the caller events (see wakeCaller). A delivery execution that may not continue is sent
// nothing (see refuseContinuation).
func (r *stepRun) continueStep(ctx context.Context, prompt StepPrompt) error {
	if !r.mayContinue(ctx) {
		return r.refuseContinuation(ctx)
	}
	err := r.sendPrompt(ctx, prompt)
	if err != nil {
		r.finishFault(ctx, store.StepFaultContinue, err.Error())
	}
	return err
}

// sendPrompt only supersedes an undecided turn once the session accepts the prompt.
func (r *stepRun) sendPrompt(ctx context.Context, prompt StepPrompt) error {
	r.ownerSpoke(prompt)
	loop := r.loopState()
	if loop.Stage != store.StepStageTurn {
		loop.Stage, loop.StageFrom = store.StepStageTurn, r.now()
	}
	prompt.Loop = &loop
	if err := r.sessions.Continue(ctx, r.id, prompt); err != nil {
		return fmt.Errorf("continue step %s: %w", r.id, err)
	}
	r.stage, r.stageFrom = loop.Stage, loop.StageFrom
	r.clearReadRetry()
	r.wakeCaller()
	return nil
}

// ownerSpoke clears the rounds sent back when prompt carries the owner's words. Those words are information no round
// before them had, so a later round that fails as one of them did is no sign that the step made no progress, and it is
// compared only with the rounds sent back after the words.
func (r *stepRun) ownerSpoke(prompt StepPrompt) {
	if prompt.Sender == store.PromptSenderOwner {
		r.failures = nil
	}
}

// wakeCaller calls the run's wake, when it has one, so a caller event that waited on the step is offered again. A nil
// wake does nothing.
func (r *stepRun) wakeCaller() {
	if r.wake != nil {
		r.wake()
	}
}

// loopState returns the loop state the run stores: its round and the rounds it sent back that a failed round is
// compared with, the owner's words pending for the next turn end, whether the run is held, its usage limit, and its
// stage with the time the stage started.
func (r *stepRun) loopState() store.StepLoop {
	return store.StepLoop{
		ID: r.id, Round: r.round, Failures: slices.Clone(r.failures), OwnerNudge: r.ownerNudge, Held: r.held.Load(),
		Limited: r.limited, LimitKind: r.limitKind, LimitResets: r.limitResets, Stage: r.stage, StageFrom: r.stageFrom,
	}
}

// setStage moves the loop to stage, starting the stage at the clock's reading now. A stage that is already the loop's
// keeps its start, so the start moves only on a stage change.
func (r *stepRun) setStage(stage string) {
	if r.stage == stage {
		return
	}
	r.stage, r.stageFrom = stage, r.now()
}

// enterChecks moves a turn's loop into checks and stores it before the return's checks run. A loop already in checks is
// a restored return's, whose checks run again, so it is stored as it is. It reports whether the run goes on.
func (r *stepRun) enterChecks(ctx context.Context) bool {
	if r.stage == store.StepStageChecks {
		return true
	}
	r.setStage(store.StepStageChecks)
	if err := r.writer.Commit(ctx, r.id, r.loopState()); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record checks of step %s: %v", r.id, err))
		return false
	}
	return true
}

// commitReturn stores ret with the loop state of round, the round the return is stored as. Until it is stored, the loop
// state holds the round before round, so a restart checks the turn end again as round. A return whose checks all pass
// clears the rounds sent back in that write: a round after it is compared with no failed round before it (see retry).
func (r *stepRun) commitReturn(ctx context.Context, round int, ret store.StepReturn) error {
	r.round = round
	if len(stepLoopFailures(ret.Checks)) == 0 {
		r.failures = nil
	}
	return r.writer.Commit(ctx, r.id, ret, r.loopState())
}

// saveLoop queues the loop state with Put. A failed put is logged and the loop goes on, since the next change stores the
// state again.
func (r *stepRun) saveLoop(ctx context.Context) {
	if err := r.writer.Put(ctx, r.id, r.loopState()); err != nil {
		r.logger.ErrorContext(ctx, "save loop state of step", "step", r.id, "err", err)
	}
}

// joinNudges returns the texts that are not empty, the first before the second, one per line.
func joinNudges(first, second string) string {
	switch {
	case first == "":
		return second
	case second == "":
		return first
	}
	return first + "\n" + second
}

// firstCheck is the check a round stores first: the turn check when the turn ended in error with no structured return,
// and otherwise the schema check, whose result for the return is schemaErr. The turn check's detail is the turn's
// terminal reason and its error text (see turnErrorText).
func firstCheck(round int, ended session.TurnEnded, schemaErr error) store.StepCheck {
	if ended.IsError && len(ended.StructuredOutput) == 0 {
		return store.StepCheck{
			Round: round, Name: stepLoopTurnName, Detail: ended.TerminalReason + ": " + turnErrorText(ended),
		}
	}
	return stepLoopSchemaRecord(round, schemaErr)
}

// turnErrorText returns the error text of a turn that ended in error: the session's TurnEnded.Error, which is the result
// text of a successful result that is_error and the errors an error result lists, and otherwise the result text, which
// is all a re-adopted turn end stores.
func turnErrorText(ended session.TurnEnded) string {
	if ended.Error != "" {
		return ended.Error
	}
	return ended.Result
}

// stepReturnHead is the part of a schema-valid return the loop reads: its status and, on a writing step's done return,
// the commit it names.
type stepReturnHead struct {
	Status string          `json:"status"`
	Commit json.RawMessage `json:"commit"`
}

// checkReturn checks the return of round and stores it with its checks and the loop state, in one commit. A turn that
// ended in error with no structured return fails the turn check in place of the schema check, with its terminal reason
// and error text as the detail, whatever the reason is; a turn that ended in error with a return is checked as any
// other. A read-only step whose checkout moved has its failed checkout check among the round's checks, so the round is
// sent back to restore it. A writing step's done return runs commitChecks. A round whose ctx ends while its checks run
// stores nothing and returns at once. A return whose checks all passed ends the step (see endReturn), and failed checks
// are sent back (see retry). A delivery execution's return is settled by settleDelivery instead. It reports whether the
// run goes on.
func (r *stepRun) checkReturn(ctx context.Context, round int, ended session.TurnEnded) bool {
	if !r.enterChecks(ctx) {
		return false
	}
	value := ended.StructuredOutput
	if r.delivery && r.schema == "" {
		return r.conversationReturn(ctx, round, ended)
	}
	schemaErr := validateReturn(r.schema, value)
	result := string(value)
	checks := []store.StepCheck{firstCheck(round, ended, schemaErr)}
	if r.delivery {
		result = deliveryResult(ended)
		if check, malformed := deliveryFormatCheck(round, ended, schemaErr); malformed {
			checks[0] = check
		}
	}
	if check, moved := r.checkoutMove(ctx, round); moved {
		checks = append(checks, check)
	}
	var head stepReturnHead
	if schemaErr == nil {
		if err := json.Unmarshal(value, &head); err != nil {
			r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("read status of step %s: %v", r.id, err))
			return false
		}
		for _, check := range r.workChecks(ctx, head, value) {
			checks = append(checks, stepLoopRecord(round, check))
		}
	}
	// A Stop or shutdown interrupted a check. Leave the round for restart.
	if ctx.Err() != nil {
		return false
	}
	ret := store.StepReturn{ID: r.id, Result: result, Checks: checks}
	if err := r.commitReturn(ctx, round, ret); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record return of step %s: %v", r.id, err))
		return false
	}
	if r.delivery {
		return r.settleDelivery(ctx, round, checks, head.Status)
	}
	if len(stepLoopFailures(checks)) > 0 {
		return r.retry(ctx, round, checks)
	}
	r.endReturn(ctx, head.Status)
	return false
}

// workChecks returns the checks a writing step's valid return runs on its work: commitChecks on a done return, whose head
// is head and whose whole value is value, and deliveryWorkChecks on any return of a delivery execution. Any other return
// runs none.
func (r *stepRun) workChecks(ctx context.Context, head stepReturnHead, value json.RawMessage) []stepCheck {
	switch {
	case !r.writing:
		return nil
	case r.delivery:
		return r.deliveryWorkChecks(ctx)
	case head.Status == r.doneValue:
		commit := r.stepLoopCommit(ctx, head.Commit)
		return commitChecks(ctx, r.host, r.dir, r.start, commit, r.owned, stepDeclaredPaths(value)...)
	}
	return nil
}

// endReturn ends the step on a return with status that passed its checks: done when status is the step's done value,
// and returned otherwise.
func (r *stepRun) endReturn(ctx context.Context, status string) {
	end := stepLoopEndReturned
	if status == r.doneValue {
		end = stepLoopEndDone
	}
	r.finish(ctx, end, status, "")
}

// checkoutMove compares a read-only step's checkout with the state it started in. It returns the failed checkout check of
// round and true when the checkout moved, and nothing otherwise. A step with no before state is never compared.
func (r *stepRun) checkoutMove(ctx context.Context, round int) (store.StepCheck, bool) {
	if r.checkout == (stepCheckout{}) {
		return store.StepCheck{}, false
	}
	check := stepGitCheckoutCheck(ctx, r.host, r.dir, r.checkout)
	if check.OK {
		return store.StepCheck{}, false
	}
	return stepLoopRecord(round, check), true
}

// stepLoopCheckoutFailure returns the failed checkout check among checks, and whether there is one.
func stepLoopCheckoutFailure(checks []store.StepCheck) (store.StepCheck, bool) {
	for _, check := range checks {
		if check.Name == stepGitCheckoutName && !check.OK {
			return check, true
		}
	}
	return store.StepCheck{}, false
}

// stepLoopSchemaRecord returns the schema check of round for the error validateReturn gave its return, which is nil
// when the return is valid, and its detail is that error.
func stepLoopSchemaRecord(round int, schemaErr error) store.StepCheck {
	schema := store.StepCheck{Round: round, Name: stepLoopSchemaName, OK: schemaErr == nil}
	if schemaErr != nil {
		schema.Detail = schemaErr.Error()
	}
	return schema
}

// stepLoopCommit returns the commit a done return names. A return that names no commit string, one missing, empty or
// not a string, takes the workspace's HEAD when its HEAD has moved past start. Otherwise it returns "", which the head
// check then fails, so the return goes back like any other failure.
func (r *stepRun) stepLoopCommit(ctx context.Context, raw json.RawMessage) string {
	var commit string
	if err := json.Unmarshal(raw, &commit); err == nil && commit != "" {
		return commit
	}
	head, err := stepGitResolve(ctx, r.host, r.dir, "HEAD")
	if err != nil || head == r.start {
		return ""
	}
	return head
}

// stepLoopRecord returns c as a check stored with round.
func stepLoopRecord(round int, c stepCheck) store.StepCheck {
	return store.StepCheck{Round: round, Name: c.Name, OK: c.OK, Detail: c.Detail}
}

// retry sends the failed checks of round back to the session, unless round repeats a round sent back before it: its
// repeat key (see repeatKey) is the key of one of the rounds the loop sent back since the last round that passed its
// checks (commitReturn) or the owner's last words (ownerSpoke), each of which it is compared with, so a step whose
// rounds alternate between two failures ends too. Nothing changed between the two rounds that the checks or the commit
// show, so a repeat ends the step checks_failed, with a reason that names the earlier round and says what repeated
// (stepLoopRepeatReason). A writing step whose HEAD tree cannot be read ends the step failed, naming
// store.StepFaultTree with the read error as its reason: the round has no key, so it is neither compared with another
// round nor sent back. Otherwise the round is sent back with sendBackText, and its key is added to the rounds sent back
// in the write of the prompt that sends it (continueStep), so a restart compares the next round with it. It reports
// whether the run goes on.
func (r *stepRun) retry(ctx context.Context, round int, checks []store.StepCheck) bool {
	failures := stepLoopFailures(checks)
	_, moved := stepLoopCheckoutFailure(checks)
	key, tree := r.repeatKey(ctx, checks)
	if unread, ok := strings.CutPrefix(tree, unreadableTreePrefix); ok {
		r.finishFault(ctx, store.StepFaultTree, unread)
		return false
	}
	if key != "" {
		i := slices.IndexFunc(r.failures, func(sent store.StepLoopFailure) bool { return sent.Key == key })
		if i >= 0 {
			reason := stepLoopRepeatReason(round, r.failures[i].Round, moved, r.writing, tree, failures)
			r.finish(ctx, stepLoopEndChecksFailed, "", reason)
			return false
		}
		r.failures = append(r.failures, store.StepLoopFailure{Round: round, Key: key})
	}
	return goesOn(r.continueStep(ctx, StepPrompt{
		Text: r.sendBackText(failures, moved), Sender: store.PromptSenderEngine, Round: round,
	}))
}

// stepLoopRoundChecks returns the checks among checks that ran in round, in the order they were stored.
func stepLoopRoundChecks(checks []store.StepCheck, round int) []store.StepCheck {
	var out []store.StepCheck
	for _, check := range checks {
		if check.Round == round {
			out = append(out, check)
		}
	}
	return out
}

// stepLoopFailures names each failed check with its detail.
func stepLoopFailures(checks []store.StepCheck) []string {
	var failures []string
	for _, check := range checks {
		if !check.OK {
			failures = append(failures, check.Name+": "+check.Detail)
		}
	}
	return failures
}

// finish ends the step once with end, status and reason, as finishEnd ends it. It reports whether this call acted.
func (r *stepRun) finish(ctx context.Context, end, status, reason string) bool {
	return r.finishEnd(ctx, store.StepEnd{ID: r.id, End: end, Status: status, Reason: reason})
}

// finishFault ends the step failed with reason, naming fault, a store.StepFault value for what the engine knows kept the
// step from its work, as finishEnd ends it.
func (r *stepRun) finishFault(ctx context.Context, fault, reason string) {
	r.finishEnd(ctx, store.StepEnd{ID: r.id, End: stepLoopEndFailed, Reason: reason, Fault: fault})
}

// finishEnd ends the step once. It stores stepEnd and wakes the caller events once it is stored, stops the session
// unless limitReleased says a limit released it, runs cleanup and closes ended. The stop and the cleanup run on the
// step's host and end when the Steps closes, so a Steps that closes while a step ends does not wait on a host that
// cannot answer; a worktree left so stays on its host. A store, stop or cleanup error is logged, since nothing above
// finishEnd can act on it. A ctx that has ended stores no end, so finishEnd does nothing then. It reports whether this
// call acted.
func (r *stepRun) finishEnd(ctx context.Context, stepEnd store.StepEnd) bool {
	return r.finishAndReply(ctx, stepEnd, nil)
}

// finishAndReply calls reply, if supplied, after attempting to store the end
// and before host work. If it returns false the caller still owes the reply.
func (r *stepRun) finishAndReply(ctx context.Context, stepEnd store.StepEnd, reply func()) bool {
	if ctx.Err() != nil {
		return false
	}
	// Once the end is decided it is carried out whole: a cancel arriving now, as from a Stop or Close racing this end,
	// must not cut off the stored end, the session stop or the worktree removal.
	ctx = context.WithoutCancel(ctx)
	acted := false
	r.once.Do(func() {
		acted = true
		defer func() {
			close(r.ended)
			// An event offered during cleanup could have missed the wake at commit.
			if len(r.redeliver) != 0 {
				r.wakeCaller()
			}
		}()
		if err := r.writer.Commit(ctx, r.id, stepEnd); err != nil {
			r.logger.ErrorContext(ctx, "record step end", "step", r.id, "err", err)
		} else {
			r.wakeCaller()
		}
		if reply != nil {
			reply()
		}
		// The session's stop and the worktree's removal run on the step's host, which may not answer while vadad shuts
		// down, so they end when the Steps closes: the end above is stored whatever happens to them.
		hostCtx, endHost := cancelOnClose(ctx, r.closing)
		defer endHost()
		if !r.limitReleased {
			if err := r.sessions.Stop(hostCtx, r.id); err != nil {
				r.logger.ErrorContext(ctx, "stop step session", "step", r.id, "err", err)
			}
		}
		if r.cleanup != nil {
			if err := r.cleanup(hostCtx); err != nil {
				r.logger.ErrorContext(ctx, "clean up step", "step", r.id, "err", err)
			}
		}
	})
	return acted
}
