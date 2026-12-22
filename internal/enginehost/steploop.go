package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/promptsize"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// StepPrompt is a prompt sent to a step session as its next message. Sender is who sent it, which the engine stores with
// it: brief, engine or owner. Round is the round of a send-back, and zero when the prompt carries none. PromptID is the
// client-chosen id of the prompt, and empty when it carries none. Loop, when set, is the step's loop state, stored in
// the one write that stores the prompt, so a restart never finds the one without the other.
type StepPrompt struct {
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
	stepLoopEndGateFailed   = "gate_failed"
)

// The names of the checks a step loop stores with each return. stepLoopGateName is the gate a writing step's done
// return runs after its commit checks pass. stepLoopAssertionsName is the check an agent gate step's schema-valid
// return passes against the gate's assertions. stepLoopReturnName is the check a step's return check stores.
// stepLoopTurnName is the check a round whose turn ended in error with no structured return fails in place of the
// schema check (see judge).
const (
	stepLoopSchemaName     = "schema"
	stepLoopTurnName       = "turn"
	stepLoopGateName       = "gate"
	stepLoopAssertionsName = "assertions"
	stepLoopReturnName     = "return"
	stepLoopUnchangedName  = "unchanged"
)

// stepGateLogTail is the number of newest bytes of each of its stdout and stderr a step's gate keeps: a failed gate's log
// keeps them all.
const stepGateLogTail = 1 << 20

// stepGateCheckTail is the number of newest bytes of each of the gate's streams its check keeps as its stdout and stderr
// tails, which step status shows and the judge and a send-back carry.
const stepGateCheckTail = 8 << 10

// gateLogsName is the directory under the gate state directory that keeps the logs of failed step gates, one directory
// per step.
const gateLogsName = "logs"

// gateLogDirMode and gateLogFileMode are the modes of the gate log directories and files: the owner's alone, as the
// output may hold what the redaction does not catch.
const (
	gateLogDirMode  fs.FileMode = 0o700
	gateLogFileMode fs.FileMode = 0o600
)

// stepLoopBuffer is the capacity of the returns and exits channels. A send waits only while the buffer is full.
const stepLoopBuffer = 8

// stepCheckRetry is how long a check that finds a trip still due waits after the last check before it runs again. Such a
// trip is a tool call past its limit that a nudge could not interrupt, which the watch keeps finding past its limit.
const stepCheckRetry = 5 * time.Second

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
// with commitChecks against start and owned in dir on host, without its owned check when unowned, and with gate when
// every commit check passes and gate is set. gate runs holding the members of grant that pools grants, and its check
// records gateName and gateSource; a nil pools fails the gate. countLines counts the lines a done return's commit
// changes from start in dir, and newStepRun makes it stepGitLines on host when nil. stateDir and scope are the state
// directory and the systemd-run scope the gate's holder runs under. A read-only step runs in dir too, and each of its
// returns is compared with checkout, the state its checkout was in at its start; a moved checkout fails the return,
// which is sent back to restore it. A read-only step's done return passes on its schema check alone. A nil cleanup has
// nothing to run. The watch reads now as its clock, time.Now when now is nil, and asks the monitor about overtime at
// each modelLimit of model time. The run's deadline timer is armed with newTimer, and when it fires the loop checks the
// watch and the agent gate's limit; a nil newTimer arms none. A nil haiku makes no monitor or judge calls: each watch
// trip waits and asks again. prompt is the step's first prompt, which the judge is given with each done return.
// agentGate is the agent gate a step runs, nil for any other step: each schema-valid return is checked against its
// assertions, and never judged. A check at or past the limit of wall time from the run's start ends an agent gate step
// overtime. checks runs the test runs an agent gate's return asks for, as node checks of the step; a nil checks runs
// none. returnCheck, when set, checks every schema-valid return: its failure lines are stored as the return check and
// sent back, and a step with one is never judged. An unjudged step is never judged either: its done return that passes
// its checks ends done, since its caller's own gates judge its work. judgeBar, when set, gives the lines that keep a
// judged return from a met verdict (see judgeReturn); a nil judgeBar bars nothing. judgeNotes, when set, gives the
// lines the judge is told of the captures the step waits on (see judgeCall); a nil judgeNotes tells it nothing. publish
// is called with the step's id once the
// run's end or hold is stored, and a nil publish, which newStepRun makes a no-op, reports nothing. wake is called after
// each prompt the run sends its session and after each resume of a limited run, so a caller event that waited on the
// step is offered again, and a nil wake does nothing.
type stepRunConfig struct {
	taskStages ProofStages
	// closing closes when the Steps that runs the step's loop closes. A step's end bounds its work on its host by it, so
	// a shutdown never waits on a host that cannot answer (see finishEnd). Nil never closes: a run with no loop, which an
	// explicit Stop ends, is bounded by its caller's context alone.
	closing     <-chan struct{}
	id          string
	schema      string
	doneValue   string
	prompt      string
	sessions    stepSessions
	store       StepStore
	writer      *Writer
	logger      *slog.Logger
	cleanup     func(context.Context) error
	now         func() time.Time
	modelLimit  time.Duration
	haiku       haikuCaller
	newTimer    func(time.Duration) (<-chan time.Time, func() bool)
	agentGate   *gates.Gate
	checks      stepTestRuns
	returnCheck func(ctx context.Context, value json.RawMessage) []string
	unjudged    bool
	judgeBar    func(ctx context.Context) ([]string, error)
	judgeNotes  func(ctx context.Context) ([]string, error)
	// escalation is asked at each monitor call for the escalation the step's watch offers and the rulings it shows the
	// monitor on the step's task (see StepEscalation). A nil escalation gives no rulings.
	escalation func(ctx context.Context) (StepEscalation, error)
	// unchanged is StepsConfig.Unchanged, asked before a task implementer's gate runs (see unchangedCheck).
	unchanged func(ctx context.Context, epic, task, step, commit string) (string, error)
	publish   func(ctx context.Context, id string)
	wake      func()
	// epic is the epic the step names, whose failure ledger its upkeep findings are recorded under, and empty when it
	// names none. repository is the repository a read-only step's upkeep is recorded under when it names no epic (see
	// upkeepRepoOf), and empty for a writing step. task is the label of the epic's task the step runs under, which its
	// upkeep findings carry into the ledger, and empty when it names none. upkeep records those findings, and a nil
	// upkeep records none (see recordUpkeep).
	epic       string
	repository string
	task       string
	upkeep     UpkeepRecorder
	// live is the LiveRuns the step's gate is registered in while it runs (see gateRun.Live), and nil registers none.
	live *LiveRuns
	// lost judges the step's gate when it ends on a machine it was sent to that is gone (see gateRun.Lost), and nil judges
	// none.
	lost *MachineLoss
	// triageFlag is the flag the step was started with, and triage is the Steps' triage it asks about a failed gate of its
	// done return, given the task above (see stepRun.triageGate); a nil triage asks none.
	triageFlag bool
	triage     StepGateTriage

	host       hostexec.Host
	writing    bool
	dir        string
	checkout   stepCheckout
	start      string
	owned      []string
	unowned    bool
	countLines func(ctx context.Context, dir, start, commit string) (store.StepLines, error)
	gate       []string
	gateLimit  time.Duration
	environ    []string
	pools      PoolCommands
	grant      grants.Request
	gateName   string
	gateSource string
	stateDir   string
	scope      string

	// hostName is the name of host, the host the step runs on as its row names it. hostLoad reads a host's load for the
	// process runs the step's implementer enters (see implementerCommands); a nil hostLoad records no host load.
	hostName string
	hostLoad func(ctx context.Context, host string) (node.Load, error)
	// hosts resolves the names a gate that a ruling moves is moved to, and roots holds the roots of each of those hosts
	// (see gateMoveReady). A nil hosts resolves every name to the local host.
	hosts hostexec.Hosts
	roots map[string]hostrepo.RootLister

	// restore, when set, is the state a re-adopted step resumes from. run takes it up before it takes any return or
	// exit.
	restore *stepRestore
	// hostState, when set, rebuilds the grant and the return check of a re-adopted step from its host. The run calls it
	// once, before it first checks a return, and keeps what it returns in grant and returnCheck (see restoreHostState).
	hostState func(context.Context) (stepHostState, error)
	// role is the role the step's prompt was built for, and promptBytes and promptSections are its size as the row stores
	// it: Steps.Start stores what it measured, and a re-adopted run reads the row. A refused prompt is named by them (see
	// promptRefused).
	role           string
	promptBytes    int64
	promptSections []store.PromptSection
	// metrics counts each prompt a turn refuses (see promptRefused). A nil metrics counts none.
	metrics *telemetry.Daemon
	// endDelegates stops the steps an engineer delegated to, once its end is stored with reason (see
	// Steps.endDelegatesOf). It is nil for any other step.
	endDelegates func(ctx context.Context, reason string)
	// holderWait, when set, reads the attach wait of the step's holder by its session id, as Manager.HolderWait does, and
	// the channel that closes at the wait's next change. A re-adopted step has one; a step that is not re-adopted reads
	// none, so a nil holderWait reads no wait (see readHolderWait).
	holderWait func(id string) (hostexec.AttachWait, <-chan struct{})
}

// stepHostState is what a re-adopted step's run rebuilds from its host: its named gate's grant and its return check.
type stepHostState struct {
	taskStages  ProofStages
	grant       grants.Request
	returnCheck func(ctx context.Context, value json.RawMessage) []string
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

// triagedGate is one ruling a triage gave a failed gate of a step: the commit the gate ran on, the sign of its failure (see
// gateSign) and the verdict the triage gave.
type triagedGate struct {
	commit  string
	sign    string
	verdict string
}

// stepRun runs one step's loop. Each return is one round: it is checked and stored with its checks, and a failing
// return is sent back to the session by Continue, until a round fails as the one before it did (see retry). A passing
// return ends the step done when its status is doneValue and returned otherwise, or, for an agent gate step, done or
// gate_failed by its verdict. Exited ends it failed.
type stepRun struct {
	stepRunConfig

	// watch decides the step's backstops from every event the run is handed.
	watch *stepWatch
	// implementers enters the step's long top-level Bash calls as process runs, from every event the run is handed (see
	// implementerCommands).
	implementers *implementerCommands
	// started is the clock reading the run was built at. An agent gate step's limit counts its wall time from it, or
	// from gateFrom once set.
	started time.Time
	// gateFrom is the clock reading an agent gate step was last resumed from a usage limit at, moved on by the time its
	// test runs took, zero before either. Its limit counts its wall time from it, so neither the wait for a limit's
	// reset nor the engine's test runs end the step overtime.
	gateFrom time.Time
	returns  chan session.TurnEnded
	exits    chan string
	// restarting is set before an exit that ends the step engine_restarted is handed to exits (see ExitedRestarted), so that run ends
	// the step engine_restarted once it takes that exit.
	restarting atomic.Bool
	// nudge is the text the next turn end is continued with when that turn is an error. It is set by a landed nudge's
	// interrupt and cleared by the next turn end, whatever it is.
	nudge string
	// ownerNudge is the owner's text the next turn end is continued with, whatever that turn end is. It is set by a
	// landed owner nudge and cleared by the next turn end. It is joined after nudge when it is sent.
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
	// limited is set once a turn has ended on a usage limit. A limited run spends nothing, arms no timer and ignores its
	// exits. limitKind and limitResets are the kind and reset the limit was stored with, empty and zero when unknown.
	limited     bool
	limitKind   string
	limitResets time.Time
	// limitReleased is set by Steps.Stop when the step's stored row is limited: its process was released for the limit, so
	// finish stops no session. Nothing else sets it, since a failed resume may leave a respawned process live.
	limitReleased bool
	// judged holds the key of each done return the judge found unmet, oldest first (see judgedKey): an unmet verdict that
	// is no progress since them ends goal_unmet, and any other is sent back (see judgeReturn and judgedBefore).
	judged []string
	// judgedCommit is the commit of the done return the judge sent back, which passed every check. It is kept in memory
	// only, so a run re-adopted after a restart has none.
	judgedCommit string
	// triaged are the rulings the triage gave this run's failed gates, oldest first. It is kept in memory only, so a run
	// re-adopted after a restart has none (see triageGate).
	triaged []triagedGate
	// round is the number of the step's latest stored round. A turn end that is no continuation is the next round, which
	// judge checks, and it becomes round once its return is stored, so round is always the round the store holds.
	round int
	// roundCommit is the commit the round whose gate runs checks, which the gate's process run names as its revision.
	// It is set by runGateRound before the round's gate runs (see runDoneGate).
	roundCommit string
	// stage is the stage the loop is in, and stageFrom the clock reading it started at. setStage moves both, and every
	// loop-state write stores them.
	stage     string
	stageFrom time.Time
	// failures are the rounds the loop sent back for their failed checks since the last round that passed its checks, or
	// since the owner's words last reached the step, each with its repeat key (see repeatKey), oldest first. A failed
	// round whose key is one of theirs repeats that round, which ends the step checks_failed (see retry).
	failures []store.StepLoopFailure
	// resumeGate is the gate a restored step's row stores as running: its grant and holder, and the round it runs in.
	// runDoneGate re-adopts it in that round, and clears it then.
	resumeGate store.StepGate
	// ended is closed once finish has acted.
	ended chan struct{}
	// runDone is closed when run returns, so Return and Exited never wait on a run that will not drain them.
	runDone chan struct{}
	// calls hands owner actions to run, which runs each in its goroutine and replies with its error.
	calls chan stepOwnerCall
	// held is set when a hold lands. A held run checks nothing and arms no timer, and its turn ends are no round.
	// Run sets it and Steps.Held reads it.
	held atomic.Bool
	// escalated is the watch evidence an escalate verdict held the run with, and "" when no escalation holds it (see
	// watchEscalate). It is stored as the loop's Escalated, and a restart reads it back with the hold.
	escalated string
	// heldEndSig is signaled once a held run's turn end has been handled, so a ResumeEscalated waiting for that end is
	// woken (see signalHeldEnd).
	heldEndSig chan struct{}
	// wakes is a one-slot channel Event signals after it hands an event to the watch, so the loop re-arms its deadline.
	wakes chan struct{}
	// holderChanged is the channel that closes at the next change in the holder's attach wait, as the last read of it gave
	// (see readHolderWait), which the loop is woken by once it closes; nil when the last read gave none.
	holderChanged <-chan struct{}
	// doingWake is a one-slot channel Event signals once it has noted a top-level tool call's doing line, so the loop
	// writes it. It is its own channel, since arm drains wakes.
	doingWake chan struct{}
	// doingMu guards doing and doingPending: doing is the doing line of the latest top-level tool call, and doingPending
	// says it is not yet written. Event takes it alone, so it never waits on a store write.
	doingMu      sync.Mutex
	doing        string
	doingPending bool
	// doingWriteMu serializes the writes of the doing line with the step's end (see writeDoing and endDoing). It guards
	// doingStored, which says a design step's doing line was stored, and doingClosed, which says the step's end has been
	// decided, so no doing line is stored after it.
	doingWriteMu sync.Mutex
	doingStored  bool
	doingClosed  bool
	// deadline is the channel of the armed deadline timer, nil while none is armed. stopDeadline stops that timer, and
	// deadlineAt is the moment it is armed for.
	deadline     <-chan time.Time
	stopDeadline func() bool
	deadlineAt   time.Time
	// checked is the clock reading the deadline last fired at, zero before it fires.
	checked time.Time
	// gateMu guards gating, gateStart and afterRound, and the loop state while a gate runs. gateStart is closed when a
	// gate begins, which releases every owner action waiting for the loop, and replaced when the gate ends. afterRound is
	// the owner's words queued while the gate ran, which continue the step once the gate's round is stored.
	gateMu     sync.Mutex
	gating     bool
	gateStart  chan struct{}
	afterRound string
	once       sync.Once
}

// newStepRun returns a stepRun built from cfg that is not running. Call run to start it. cfg's host is required and has no
// default: it is the host the step's git, worktrees and gates run on, the host its epic is stored on. Every caller passes
// the host its row or epic names, so a run is never built to run on this machine by default.
func newStepRun(cfg stepRunConfig) *stepRun {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.publish == nil {
		cfg.publish = func(context.Context, string) {}
	}
	if cfg.countLines == nil {
		host := cfg.host
		cfg.countLines = func(ctx context.Context, dir, start, commit string) (store.StepLines, error) {
			return stepGitLines(ctx, host, dir, start, commit)
		}
	}
	if cfg.sessions != nil {
		cfg.sessions = hostSessions{stepSessions: cfg.sessions, host: cfg.host}
	}
	start := cfg.now()
	return &stepRun{
		stepRunConfig: cfg,
		watch:         newStepWatch(start, cfg.modelLimit),
		implementers:  newImplementerCommands(cfg),
		started:       start,
		stage:         store.StepStageTurn,
		stageFrom:     start,
		returns:       make(chan session.TurnEnded, stepLoopBuffer),
		exits:         make(chan string, stepLoopBuffer),
		ended:         make(chan struct{}),
		runDone:       make(chan struct{}),
		calls:         make(chan stepOwnerCall),
		gateStart:     make(chan struct{}),
		heldEndSig:    make(chan struct{}, 1),
		wakes:         make(chan struct{}, 1),
		doingWake:     make(chan struct{}, 1),
	}
}

// Event hands an event the session recorded to the watch, with the clock's reading now, and notes an assistant message
// that carries the rate limit error for the next turn end. A block that is work marks the session worked (see
// blockIsWork). A top-level tool call's doing line is noted for the loop to write (see noteDoing). A top-level Bash
// call of a task's writing step is read for its process run here (see implementerCommands), so a call's start reads the
// host load and a long call's end writes the store before Event returns. It signals the loop to re-arm its deadline,
// since the event may bring a check earlier. It does not wait on the loop.
func (r *stepRun) Event(event session.Event) {
	at := r.now()
	if ev, ok := event.(session.AssistantError); ok && ev.Error == apiErrorRateLimit {
		r.rateLimit.Store(true)
	}
	if block, ok := event.(session.Block); ok && blockIsWork(block) {
		r.worked.Store(true)
	}
	if block, ok := event.(session.Block); ok && block.Kind == session.BlockToolCall && block.ParentToolUseID == "" {
		r.noteDoing(stepDoingWords(block, r.dir))
	}
	r.watch.event(at, event)
	r.implementers.event(at, event)
	select {
	case r.wakes <- struct{}{}:
	default:
	}
}

// Done reports whether the structured return of ended has the step's done value. It reads only the step's fixed config,
// so the manager may call it under its lock.
func (r *stepRun) Done(ended session.TurnEnded) bool {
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

// run handles returns, exits, owner actions and the deadline timer until the step ends or ctx ends. A run with a restore
// takes it up first, and the run arms its deadline once it is up. The loop re-arms after each case it handles, and stops
// the armed timer when it returns. A ctx that ends stores no end.
func (r *stepRun) run(ctx context.Context) {
	defer close(r.runDone)
	defer r.disarm()
	if r.restore != nil && !r.resume(ctx, *r.restore) {
		return
	}
	r.arm()
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-r.exits:
			if !r.exitReceived(ctx, reason) {
				return
			}
		case call := <-r.calls:
			reply := call.act(ctx)
			// The run re-arms before it replies, so an owner action that returns has its deadline armed for it.
			r.arm()
			call.reply <- reply
			select {
			case <-r.ended:
				return
			default:
			}
		case <-r.deadline:
			r.deadline, r.stopDeadline = nil, nil
			r.checked = r.now()
			if !r.tick(ctx) {
				return
			}
		case <-r.wakes:
		case <-r.doingWake:
			r.writeDoing(ctx)
		case ended := <-r.returns:
			if !r.turnEnded(ctx, ended) {
				return
			}
		}
		r.arm()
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

// tick runs the check of the run's deadline when its timer fires: the agent gate's limit, then the watch. A held or
// limited run checks nothing. It reports whether the run goes on.
func (r *stepRun) tick(ctx context.Context) bool {
	if r.held.Load() || r.limited {
		return true
	}
	return r.watchGateLimit(ctx) && r.watchTick(ctx)
}

// arm keeps the run's deadline timer armed for the earliest moment a check is due, as nextCheck gives it. It first reads the
// holder's attach wait (see readHolderWait), and it drains the wakes next, so the moment reflects every event handed to the
// watch before it. While the armed timer's moment is the one due, the timer stays. A changed moment stops the timer and
// arms one for the time left, and no moment arms none. A run with no newTimer arms none.
func (r *stepRun) arm() {
	r.readHolderWait(r.now())
	if r.newTimer == nil {
		return
	}
	select {
	case <-r.wakes:
	default:
	}
	now := r.now()
	at, due := r.nextCheck(now)
	if r.deadline != nil && (!due || !at.Equal(r.deadlineAt)) {
		r.disarm()
	}
	if !due || r.deadline != nil {
		return
	}
	r.deadline, r.stopDeadline = r.newTimer(at.Sub(now))
	r.deadlineAt = at
}

// disarm stops the run's deadline timer, if one is armed.
func (r *stepRun) disarm() {
	if r.deadline != nil {
		r.stopDeadline()
		r.deadline, r.stopDeadline = nil, nil
	}
}

// nextCheck returns the earliest moment a check is due as of now, and false when none is. A held or limited run has
// none. Otherwise it is the earlier of the watch's next check and, for an agent gate step, the gate's limit moment,
// which counts from the run's start or from its latest resume, as watchGateLimit reads it. A moment already due waits
// stepCheckRetry after the last check, so a trip that stays due after its check is not checked again at once.
func (r *stepRun) nextCheck(now time.Time) (time.Time, bool) {
	if r.held.Load() || r.limited {
		return time.Time{}, false
	}
	at, due := r.watch.next(now)
	if r.agentGate != nil {
		from := r.started
		if !r.gateFrom.IsZero() {
			from = r.gateFrom
		}
		if limit := from.Add(r.agentGate.Limit); !due || limit.Before(at) {
			at, due = limit, true
		}
	}
	if due && !at.After(now) {
		at = now
		if retry := r.checked.Add(stepCheckRetry); retry.After(now) {
			at = retry
		}
	}
	return at, due
}

// resume takes up a re-adopted step from restore. Its loop state is restored, and the watch's turn is marked running
// when no turn end was found, and the session is marked worked when the store says it did work. A limited row is
// restored as limited, and its stored turn end is not handled again. A turn end its latest return covers goes to
// resumeReturn. A turn end stored while a background task that runs a model is listed is a return only when it has the
// done value, as Manager.noteEvent hands one, so any other such turn end is left unread and the step waits with no turn
// running, as a live step does. A stored latest return that is not done is likewise left open while work its session
// waits on is open, as resumeReturn leaves it (see awaitingWork), so the step waits the same way. Any other turn end is
// handled as one the session has just given. It reports whether the run goes on.
func (r *stepRun) resume(ctx context.Context, restore stepRestore) bool {
	row := restore.Row
	if restore.Worked {
		r.worked.Store(true)
	}
	r.round = row.LoopRound
	r.stage, r.stageFrom = row.LoopStage, row.LoopStageFrom
	r.failures = row.LoopFailures
	r.nudge = row.LoopNudge
	r.restoreOwnerWords(row)
	r.judged = row.LoopJudged
	r.gateFrom = row.LoopGateFrom
	r.held.Store(row.LoopHeld)
	r.escalated = row.LoopEscalated
	// A pending nudge is the interrupt of the running turn, so the turn's periodic check is off until its end.
	nudging := !restore.Found && row.LoopNudge != ""
	r.watch.restore(row.LoopNudged, !restore.Found, nudging)
	if row.GateHolder != "" {
		r.resumeGate = store.StepGate{ID: r.id, Grant: row.GateGrant, Holder: row.GateHolder, Round: row.GateRound}
	}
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

// awaitingWork reports whether the step stays open for the work its session waits on: value is not its done return and
// OpenWork lists work of the step, a capture or a step it started, whether that work still runs or has ended with its end
// still owed. A failed read is logged and reports true, so the step stays open, since an end cannot be undone and the
// next turn end reads again.
func (r *stepRun) awaitingWork(ctx context.Context, value json.RawMessage) bool {
	if r.Done(session.TurnEnded{StructuredOutput: value}) {
		return false
	}
	open, err := r.store.OpenWork(ctx, r.id)
	if err != nil {
		r.logger.ErrorContext(ctx, "read open work of step", "step", r.id, "err", err)
		return true
	}
	return len(open) > 0
}

// resumeReturn takes up a step whose latest return is stored and covered by its turn end, so nothing has been sent
// since that return. A return that is not done stays open while work its session waits on is open (see awaitingWork). Owner
// words the row kept from the round's gate continue the step, as judge sends them (see continueOwner). Its failed
// checks, a failed checkout check among them, go to retry, as judge sends them, and are compared with the round sent
// back before them, whose key the row stores. A done return is judged as judge judges it, and any other return ends
// the step returned. It reports whether the run goes on.
func (r *stepRun) resumeReturn(ctx context.Context, row store.StepRow) bool {
	if r.awaitingWork(ctx, json.RawMessage(row.Result)) {
		return true
	}
	checks := stepLoopRoundChecks(row.Checks, row.LoopRound)
	if words := r.takeAfterRound(); words != "" {
		return r.continueOwner(ctx, row.LoopRound, checks, words)
	}
	if len(stepLoopFailures(checks)) > 0 {
		return r.retry(ctx, row.LoopRound, checks, "")
	}
	var head struct {
		Status string          `json:"status"`
		Commit json.RawMessage `json:"commit"`
	}
	if err := json.Unmarshal([]byte(row.Result), &head); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("read status of step %s: %v", r.id, err))
		return false
	}
	if head.Status != r.doneValue {
		r.finish(ctx, stepLoopEndReturned, head.Status, "")
		return false
	}
	commit, ok := r.resumeCheckedRevision(ctx, row, head.Commit, checks)
	if !ok {
		return false
	}
	// Role checks are persisted with the return. A restart can lose the
	// callback, but must not invent a second judge for an accepted round.
	if r.unjudged || slices.ContainsFunc(checks, func(c store.StepCheck) bool {
		return c.Name == stepLoopReturnName && c.OK
	}) {
		r.finish(ctx, stepLoopEndDone, head.Status, "")
		return false
	}
	return r.judgeReturn(ctx, row.LoopRound, json.RawMessage(row.Result), commit, head.Status, checks)
}

// resumeCheckedRevision rebinds an interrupted judgment to the original
// round. A later checkout is never evidence for an earlier return.
func (r *stepRun) resumeCheckedRevision(
	ctx context.Context,
	row store.StepRow,
	claimed json.RawMessage,
	checks []store.StepCheck,
) (string, bool) {
	if !r.writing {
		return "", true
	}
	commit := row.CheckedHead()
	switch {
	case commit != "":
		if why := WriterWorkspaceFailure(ctx, r.host, r.dir, commit); why != "" {
			r.finish(ctx, stepLoopEndFailed, "", "cannot restore the checked worktree: "+why)
			return "", false
		}
	case r.schema == kinds.ReleaseStepSchema:
		r.finish(ctx, stepLoopEndFailed, "", "missing checked release revision")
		return "", false
	default:
		// In-flight steps stored before structured HEAD receipts.
		commit = r.stepLoopCommit(ctx, claimed)
	}
	unchanged := slices.ContainsFunc(checks, func(c store.StepCheck) bool { return c.Name == stepLoopUnchangedName })
	if isTaskGate(r.gateSource) && !unchanged {
		if !r.restoreHostState(ctx) {
			return "", false
		}
		check := r.taskGateCheck(ctx, row.LoopRound, commit)
		if !check.OK || !sameTaskGate(checks, check) {
			r.finish(ctx, stepLoopEndGateFailed, "", "could not restore reviewed gate: "+check.Detail)
			return "", false
		}
	}
	return commit, true
}

// turnEnded handles a turn end the run takes. A turn that ended on a usage limit is handled by limitTurn, and is no
// round. A turn that refused the step's prompt as too long before the session did any work ends the step failed, and is
// no round either (see promptRefused). Whatever else it is, it clears the pending nudges. A turn end that continues the
// step stores the clear, and a held step's resume, in the write of the prompt it sends (continueStep), so a restart
// before that write finds the nudge still pending and the step still held, and sends it again. Any other turn end
// stores the clear before it goes on. A held step's turn end is no round and continues nothing, unless an owner nudge
// is pending, which resumes the step with it. An owner nudge pending continues the step with it, error or not. A
// pending watchdog nudge is sent back with an error turn end. A turn end with no done return while work its session
// waits on is open is left open, with no round (see awaitingWork). Any other turn end is the next round, which judge
// checks, and a turn that ended in error with no structured return fails its turn check there. It reports whether the
// run goes on.
func (r *stepRun) turnEnded(ctx context.Context, ended session.TurnEnded) bool {
	if limited, goOn := r.limitTurn(ctx); limited {
		return goOn
	}
	if r.promptRefused(ctx, ended) {
		return false
	}
	nudge, owner := r.nudge, r.ownerNudge
	r.nudge, r.ownerNudge = "", ""
	if r.held.Load() {
		if owner == "" {
			r.heldEnded = true
			r.signalHeldEnd()
			if nudge != "" {
				r.saveLoop(ctx)
			}
			return true
		}
		r.unhold()
		return r.continueWith(ctx, StepPrompt{Text: joinNudges(nudge, owner), Sender: store.PromptSenderOwner})
	}
	if owner != "" {
		return r.continueWith(ctx, StepPrompt{Text: joinNudges(nudge, owner), Sender: store.PromptSenderOwner})
	}
	if nudge != "" && ended.IsError {
		return r.continueWith(ctx, StepPrompt{Text: nudge, Sender: store.PromptSenderEngine})
	}
	if nudge != "" {
		r.saveLoop(ctx)
	}
	if r.awaitingWork(ctx, ended.StructuredOutput) {
		return true
	}
	return r.judge(ctx, r.round+1, ended)
}

// limitTurn checks whether the turn that has just ended ended on a usage limit: the rate limit the store holds for the
// step, or the rate limit error the session handed the run since the previous turn end. A limited turn drops the
// watchdog's pending nudge and the hold, keeps the owner's pending words for the resume, stores the loop state with its
// limit, publishes the held step, and releases the step's process, so the step stays open with no process running. It reports whether the turn was limited and, when it was, whether the run
// goes on. A failed read, store or release ends the step failed.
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
	r.nudge = ""
	r.unhold()
	r.setStage(store.StepStageLimited)
	if err = r.writer.Commit(ctx, r.id, r.loopState()); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record limit of step %s: %v", r.id, err))
		return true, false
	}
	r.publish(ctx, r.id)
	if err = r.sessions.Release(ctx, r.id); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("release step %s: %v", r.id, err))
		return true, false
	}
	return true, true
}

// promptRefused ends the step failed, naming store.StepFaultPrompt, when the turn that has just ended refused the
// step's prompt as too long before the session did any work: its terminal reason is blocking_limit or prompt_too_long,
// and the session holds no work (see blockIsWork). Such a turn is no round, so it is not checked, judged or sent back,
// and no further prompt is sent. The reason names the terminal reason, the prompt's bytes and its largest sections (see
// refusalReason), and the refusal is counted by the step's role, the folded name of its largest top-level heading, and
// the terminal reason. A turn after work is no refusal here, and goes to the turn check. It reports whether the step
// was refused, which ends the run.
func (r *stepRun) promptRefused(ctx context.Context, ended session.TurnEnded) bool {
	if !promptRefusedTurn(ended.TerminalReason) || r.worked.Load() {
		return false
	}
	r.metrics.PromptRefused(ctx, r.role, promptsize.Measure(r.prompt).Heading(), ended.TerminalReason)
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

// continueWith sends prompt to the session as its next message. A failed send ends the step failed. It reports whether
// the run goes on.
func (r *stepRun) continueWith(ctx context.Context, prompt StepPrompt) bool {
	if err := r.continueStep(ctx, prompt); err != nil {
		return false
	}
	return true
}

// continueStep sends prompt to the session as its next message, with the loop in turn as its Loop, so the loop state is
// stored in the write that stores the prompt. A prompt that carries the owner's words clears the rounds sent back in
// that write (see ownerSpoke). A failed store or send ends the step failed, naming the continue fault, and returns the
// error. A sent prompt wakes the caller events (see wakeCaller).
func (r *stepRun) continueStep(ctx context.Context, prompt StepPrompt) error {
	release, err := admitStepModel(ctx, r.store, r.epic)
	if err != nil {
		if errors.Is(err, store.ErrChangePaused) {
			r.finish(ctx, stepStoppedEnd, "", store.ChangePauseReason)
		} else {
			r.finishFault(ctx, store.StepFaultContinue, err.Error())
		}
		return err
	}
	r.ownerSpoke(prompt)
	r.setStage(store.StepStageTurn)
	loop := r.loopState()
	prompt.Loop = &loop
	err = r.sessions.Continue(ctx, r.id, prompt)
	release()
	if err != nil {
		err = fmt.Errorf("continue step %s: %w", r.id, err)
		r.finishFault(ctx, store.StepFaultContinue, err.Error())
		return err
	}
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

// loopState returns the loop state the run stores: its round and the rounds it sent back that a failed round is compared
// with, the nudges pending for the next turn end, whether the watch has a nudge open, whether the run is held, the trees
// of the done returns the judge found unmet, its usage limit, its stage with the time the stage started, and the evidence
// of the escalation that holds it.
func (r *stepRun) loopState() store.StepLoop {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	return r.loopStateLocked()
}

// loopStateLocked is loopState with gateMu held. The owner's words are those pending for the next turn end and those
// queued while a gate ran, of which at most one is set.
func (r *stepRun) loopStateLocked() store.StepLoop {
	return store.StepLoop{
		ID: r.id, Round: r.round, Failures: slices.Clone(r.failures), Nudge: r.nudge,
		OwnerNudge: joinNudges(r.ownerNudge, r.afterRound),
		Nudged:     r.watch.nudgeIsOpen(), Held: r.held.Load(), Judged: slices.Clone(r.judged),
		Limited: r.limited, LimitKind: r.limitKind, LimitResets: r.limitResets, GateFrom: r.gateFrom,
		Stage: r.stage, StageFrom: r.stageFrom, Escalated: r.escalated,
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

// enterChecks moves a turn's loop into checks and stores it before the return's checks run. A re-adopted run first
// rebuilds what its checks need from its host (see restoreHostState). A loop already in checks or gate is a restored
// return's, whose checks or gate run on in their stage, so it is stored as it is. It reports whether the run goes on.
func (r *stepRun) enterChecks(ctx context.Context) bool {
	if !r.restoreHostState(ctx) {
		return false
	}
	if r.stage == store.StepStageChecks || r.stage == store.StepStageGate {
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
// state holds the round before round, so a restart judges the turn end again as round. A return whose checks all pass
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

// gateState returns the channel a gate start closes and whether a gate is running now. A caller that sees no gate
// running waits on the channel while it asks the loop for an action.
func (r *stepRun) gateState() (<-chan struct{}, bool) {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	return r.gateStart, r.gating
}

// beginGate marks the run as running its gate and releases every owner action waiting for the loop. It runs in the
// loop goroutine, and endGate ends it.
func (r *stepRun) beginGate() {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	r.gating = true
	close(r.gateStart)
}

// endGate ends the gate beginGate marked and makes the channel the next gate start closes.
func (r *stepRun) endGate() {
	r.gateMu.Lock()
	defer r.gateMu.Unlock()
	r.gating = false
	r.gateStart = make(chan struct{})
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

// roleAnswer checks the offered shape before reconstructing controller facts.
// These checks leave the ordinary independent judge in place.
func (r *stepRun) roleAnswer(value json.RawMessage) (json.RawMessage, error) {
	if err := validateReturn(r.schema, value); err != nil {
		return value, err
	}
	if why := kinds.ReleaseAnswerFailure(r.schema, value); why != "" {
		return value, errors.New(why)
	}
	return r.designReturn(value)
}

// judge checks the return of round and stores it with its checks and the loop state, in one commit. The upkeep findings
// the return carries are taken out of it first, and recorded (see recordUpkeep), so it is checked and stored without
// them. A turn that ended in error with no structured return fails the turn check in place of the schema check, with
// its terminal reason and error text as the detail, whatever the reason is; a turn that ended in error with a return
// is checked as any other. A read-only step whose checkout moved has its failed checkout check among the round's checks,
// so the round is sent back to restore it and is never judged. An agent gate step's schema-valid return is also checked
// against the gate's assertions, and once it passes, the test runs it asks for run and their output is sent back, or it
// ends done or gate_failed, without a judge call (gateReturned). A schema-valid return of a step with a return check is
// checked by it, and a round whose ctx ends while that check runs stores nothing and returns at once. A done return
// whose checks all passed is judged, unless the step has a return check, which ends it done without a judge call. Any
// other return ends the step, or its failed checks are sent back (see retry). Owner words queued while the round's gate
// ran take the place of all that once the return is stored (see continueOwner). It reports whether the run goes on.
func (r *stepRun) judge(ctx context.Context, round int, ended session.TurnEnded) bool {
	if !r.enterChecks(ctx) {
		return false
	}
	value, schemaErr := r.roleAnswer(r.recordUpkeep(ctx, ended.StructuredOutput))
	checks, ready := r.initialChecks(ctx, round, ended, value, schemaErr)
	var head struct {
		Status string          `json:"status"`
		Commit json.RawMessage `json:"commit"`
	}
	var commit, gateDir, note string
	var verdict verdictReturn
	var lines *store.StepLines
	if ready {
		if err := json.Unmarshal(value, &head); err != nil {
			r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("read status of step %s: %v", r.id, err))
			return false
		}
		if head.Status == r.doneValue && r.writing {
			commit = r.stepLoopCommit(ctx, head.Commit)
			var ok bool
			if checks, gateDir, note, ok = r.writingChecks(ctx, round, commit, value, checks); !ok {
				return false
			}
			lines = r.countLinesOf(ctx, commit)
		}
	}
	if schemaErr == nil {
		if !r.checkedImplementer() {
			checks, verdict, value = r.valueChecks(ctx, round, value, checks)
		}
		// A Stop or shutdown interrupted a check. Leave the round for restart.
		if ctx.Err() != nil {
			return false
		}
	}
	ret := store.StepReturn{ID: r.id, Result: string(value), Checks: checks, Lines: lines}
	if err := r.commitReturn(ctx, round, ret); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record return of step %s: %v", r.id,
			errors.Join(err, gateClear(ctx, r.host, gateDir))))
		return false
	}
	if settled, goOn := r.settleStored(ctx, round, checks, gateDir); settled {
		return goOn
	}
	if len(stepLoopFailures(checks)) > 0 {
		return r.retry(ctx, round, checks, note)
	}
	if r.agentGate != nil {
		return r.gateReturned(ctx, round, value, head.Status, verdict)
	}
	if head.Status == r.doneValue {
		return r.endDoneReturn(ctx, round, value, commit, head.Status, checks)
	}
	r.endNotDone(ctx, head.Status, head.Commit)
	return false
}

// A conflicting writer status must be corrected before it can request
// a gate. Other roles retain their existing post-check ordering.
func (r *stepRun) initialChecks(
	ctx context.Context, round int, ended session.TurnEnded, value json.RawMessage, schemaErr error,
) ([]store.StepCheck, bool) {
	checks := []store.StepCheck{firstCheck(round, ended, schemaErr)}
	if check, moved := r.checkoutMove(ctx, round); moved {
		checks = append(checks, check)
	}
	if schemaErr != nil || !r.checkedImplementer() {
		return checks, schemaErr == nil
	}
	check := stepLoopReturnRecord(round, r.returnCheck(ctx, value))
	return append(checks, check), check.OK
}

// settleStored follows the store of round's return, with checks, in judge. It clears the holder directory of the gate the
// round ran, gateDir, since the holder keeps its exit record until the return that judges it is stored; a failed clear
// ends the step failed. Owner words queued while the gate ran then continue the step in place of the round's outcome
// (see continueOwner). It reports whether it settled the round, and if so whether the run goes on.
func (r *stepRun) settleStored(
	ctx context.Context,
	round int,
	checks []store.StepCheck,
	gateDir string,
) (settled, goOn bool) {
	if err := gateClear(ctx, r.host, gateDir); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("clear gate of step %s: %v", r.id, err))
		return true, false
	}
	if words := r.takeAfterRound(); words != "" {
		return true, r.continueOwner(ctx, round, checks, words)
	}
	return false, true
}

// endNotDone ends the step on a return with status, which is not done, that passed its checks: goal_unmet when the
// judged commit is kept (see keepJudgedCommit), and returned otherwise.
func (r *stepRun) endNotDone(ctx context.Context, status string, commit json.RawMessage) {
	if r.keepJudgedCommit(ctx, status, commit) {
		return
	}
	r.finish(ctx, stepLoopEndReturned, status, "")
}

// keepJudgedCommit ends a writing step goal_unmet, as a second unmet verdict does, when it returns status, which is not
// done, after the judge sent back a done return whose commit passed every check, while HEAD is still that commit and
// the return names no other. The commit is kept instead of the work being lost to the return. It reports whether it
// ended the step.
func (r *stepRun) keepJudgedCommit(ctx context.Context, status string, raw json.RawMessage) bool {
	if !r.writing || r.judgedCommit == "" || !stepGitHeadCheck(ctx, r.host, r.dir, r.judgedCommit).OK {
		return false
	}
	var named string
	if err := json.Unmarshal(raw, &named); err == nil && named != "" {
		resolved, resolveErr := stepGitResolve(ctx, r.host, r.dir, named)
		if resolveErr != nil || resolved != r.judgedCommit {
			return false
		}
	}
	r.finish(ctx, judgeLoopEndGoalUnmet, "", fmt.Sprintf(
		"returned %s after the judge sent back commit %s, which passed every check; that commit is kept",
		status, r.judgedCommit))
	return true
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

// valueChecks appends the checks a schema-valid return of round runs on its value to checks: an agent gate step's
// assertions, whose verdict it returns, and a step's return check. It returns the value the step keeps: an agent gate's
// with each result's assertion and kind filled in from the gate (see assertionsCheck), and any other step's as given.
func (r *stepRun) valueChecks(ctx context.Context, round int, value json.RawMessage,
	checks []store.StepCheck) ([]store.StepCheck, verdictReturn, json.RawMessage) {
	var verdict verdictReturn
	if r.agentGate != nil {
		var check store.StepCheck
		check, verdict, value = r.assertionsCheck(round, value)
		checks = append(checks, check)
	}
	if r.returnCheck != nil {
		checks = append(checks, stepLoopReturnRecord(round, r.returnCheck(ctx, value)))
	}
	return checks, verdict, value
}

// endDoneReturn ends a done return whose checks all passed. A step with a return check, and an unjudged step, ends done
// without a judge call, and any other step's return is judged by judgeReturn. It reports whether the run goes on.
func (r *stepRun) endDoneReturn(ctx context.Context, round int, value json.RawMessage, commit, status string,
	checks []store.StepCheck) bool {
	if r.returnCheck != nil || r.unjudged {
		r.finish(ctx, stepLoopEndDone, status, "")
		return false
	}
	return r.judgeReturn(ctx, round, value, commit, status, checks)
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

// stepLoopReturnRecord returns the return check of round for the failure lines a return check gave a schema-valid
// return. It passes when there are none, and its detail joins them.
func stepLoopReturnRecord(round int, failures []string) store.StepCheck {
	return store.StepCheck{
		Round: round, Name: stepLoopReturnName, OK: len(failures) == 0, Detail: strings.Join(failures, "; "),
	}
}

// Previously dispatched implementers have no branch check and keep
// their existing commit and gate-holder protocol.
func (r *stepRun) checkedImplementer() bool {
	return r.role == guidanceRoleImplementer && r.writing && r.unjudged && r.returnCheck != nil
}

// candidateChecks binds the returned declarations to this exact candidate
// before either the proof gate or a command can be requested.
func (r *stepRun) candidateChecks(
	ctx context.Context,
	round int,
	commit string,
	value json.RawMessage,
	checks []store.StepCheck,
) ([]store.StepCheck, bool) {
	passed := true
	if r.checkedImplementer() {
		if why := r.delegatesFailure(ctx); why != "" {
			checks = append(checks, store.StepCheck{Round: round, Name: stepLoopDelegatesName, Detail: why})
			passed = false
		}
	}
	var ran []stepCheck
	switch {
	case r.checkedImplementer() && commit == "":
		ran = []stepCheck{{Name: stepGitHeadName, Detail: "HEAD must contain the work beyond the task base. " +
			"Keep a retained candidate. If the base already meets the task, use needs_context to request reassessment."}}
	case r.unowned:
		ran = commitChecksWithoutOwned(ctx, r.host, r.dir, r.start, commit)
	default:
		ran = commitChecks(ctx, r.host, r.dir, r.start, commit, r.owned, stepDeclaredPaths(value)...)
	}
	for _, c := range ran {
		checks = append(checks, stepLoopRecord(round, c))
		passed = passed && c.OK
	}
	if passed && r.checkedImplementer() {
		why, err := WriterDeclarationFailure(ctx, r.host, r.dir, r.start, ran[0].Revision, value)
		if err != nil {
			why = "check implementer declarations: " + err.Error()
		}
		if why != "" {
			checks = append(checks, store.StepCheck{Round: round, Name: "declarations", Detail: why})
			passed = false
		}
	}
	return checks, passed
}

// doneChecks appends the checks of a writing step's done return value to checks, and returns the holder directory of
// the gate it ran, which the caller clears once the return is stored, or at once when the checks fail. The commit
// checks run first: the four of commitChecks, whose owned check also accepts the paths value declares in
// declared_files, or without the owned check when the step is unowned. The gate runs only when they all pass and a gate
// is set. A gate that cannot run is an error: errGateLost when its outcome is lost, and errGateDetach when it is left
// running under its holder. The gate's check opens with the record of its run, stepGateRecord. The step row stores the
// gate's grant, holder and round before the gate launches. runDoneGate re-adopts a gate the restored row stores as
// running in this round. It returns the note a triage ruling carries into the round's send-back, empty when no triage
// ruled (see runGateRound).
func (r *stepRun) doneChecks(ctx context.Context, round int, commit string, value json.RawMessage,
	checks []store.StepCheck) ([]store.StepCheck, string, string, error) {
	checks, passed := r.candidateChecks(ctx, round, commit, value, checks)
	if passed {
		if check, unchanged := r.unchangedCheck(ctx, round, checks); unchanged {
			return append(checks, check), "", "", nil
		}
	}
	if passed && isTaskGate(r.gateSource) {
		r.beginGate()
		check := r.taskGateCheck(ctx, round, commit)
		r.endGate()
		return append(checks, check), "", "", nil
	}
	// A detached gate still owns its grant when the workspace has
	// become dirty or no longer passes the ownership check. Collect
	// its result without using it or starting another gate.
	if !passed && r.checkedImplementer() && r.resumeGate.Holder != "" && r.resumeGate.Round == round {
		r.beginGate()
		result, err := r.runDoneGate(ctx, round)
		r.endGate()
		r.setStage(store.StepStageChecks)
		return checks, result.Holder, "", err
	}
	if !passed || len(r.gate) == 0 {
		r.setStage(store.StepStageChecks)
		return checks, "", "", nil
	}
	r.beginGate()
	check, holder, note, err := r.runGateRound(ctx, round, commit)
	r.endGate()
	if err != nil {
		return checks, holder, "", err
	}
	return append(checks, check), holder, note, nil
}

// unchangedCheck returns the check that takes the gate's place when the implementer hands back the exact commit whose
// capture already failed, naming that receipt, and whether it does. It says only that the handoff is settled. No gate
// check is stored, so the build has nothing to credit and ends the try on the receipt. A gate this round already
// launched is collected instead. A read that fails is logged and the gate runs.
func (r *stepRun) unchangedCheck(ctx context.Context, round int, checks []store.StepCheck) (store.StepCheck, bool) {
	if r.unchanged == nil || !r.checkedImplementer() || r.resumeGate.Holder != "" && r.resumeGate.Round == round {
		return store.StepCheck{}, false
	}
	i := slices.IndexFunc(checks, func(c store.StepCheck) bool { return c.Name == stepGitHeadName && c.Round == round })
	if i < 0 || checks[i].Revision == "" {
		return store.StepCheck{}, false
	}
	commit := checks[i].Revision
	receipt, err := r.unchanged(ctx, r.epic, r.task, r.id, commit)
	if err != nil {
		r.logger.ErrorContext(ctx, "read retained failure of step", "step", r.id, "commit", commit, "err", err)
		return store.StepCheck{}, false
	}
	return store.StepCheck{
		Round: round, Name: stepLoopUnchangedName, OK: true, Revision: commit,
		Detail: fmt.Sprintf("gate not run: the capture already failed at %s (check %s)", commit, receipt),
	}, receipt != ""
}

// runGateRound runs the gate of round, which ran on commit, and returns its check, the holder directory of the run that
// ended the round, and the note a triage ruling carries into the send-back (see triageGate). A run the triage rules
// environment or flake is recorded and run again in the same round, without a send-back, so the round keeps only the last
// run's check. The holder of each run is cleared before the next, since every run is served under the same session name.
// A run that cannot be read is an error, with the holder directory it left for the caller to clear.
func (r *stepRun) runGateRound(ctx context.Context, round int, commit string) (store.StepCheck, string, string, error) {
	r.roundCommit = commit
	// Reconcile an existing holder even if HEAD moved while detached.
	// Never credit its result to the replacement revision.
	stale := r.checkedImplementer() && r.resumeGate.Holder != "" && r.resumeGate.Round == round &&
		filepath.Base(r.resumeGate.Holder) != r.gateSession(round)
	result, err := r.runDoneGate(ctx, round)
	for {
		// A failed run returns the zero gateResult, so there is no holder to clear.
		if err != nil {
			return store.StepCheck{}, result.Holder, "", fmt.Errorf("run gate of step %s: %w", r.id, err)
		}
		// The gate has ended, so the return's checks are what runs next, and the stage moves back to checks.
		r.setStage(store.StepStageChecks)
		check := stepLoopGateCheck(round, result, r.gateLimit)
		record, recordErr := stepGateRecord(r.gateName, r.gateSource, r.gate, result.Members)
		if recordErr != nil {
			return store.StepCheck{}, result.Holder, "", fmt.Errorf("record gate of step %s: %w", r.id, recordErr)
		}
		check.Detail = record + check.Detail
		if stale {
			check.OK, check.Detail = false, record+"restored gate belongs to a different HEAD. Check the current candidate again."
			return check, result.Holder, "", nil
		}
		rerun, note := r.triageGate(ctx, round, commit, check, result)
		if rerun {
			if err = gateClear(ctx, r.host, result.Holder); err != nil {
				return store.StepCheck{}, result.Holder, "", fmt.Errorf(
					"clear gate of step %s to run it again: %w",
					r.id,
					err,
				)
			}
			result, err = r.rerunDoneGate(ctx, round, result)
			continue
		}
		if !check.OK {
			// The gate's holder directory is cleared once its result is read, so a failed gate's output is kept apart.
			if check.Log, err = r.keepGateLog(ctx, round, result); err != nil {
				check.Detail += "; gate output not kept: " + err.Error()
			}
		}
		return check, result.Holder, note, nil
	}
}

// triageGate asks the triage about the failed gate check of round, which ran on commit and ended with result, and says
// what the round does with the failure. rerun reports that the gate runs again in the round, and note is what the round's
// send-back carries when the round is sent back. Only a writing step started with a triage is asked, and only of a failed
// gate. A triage that errors is logged and the failure is sent back as it always is. An environment or flake ruling is
// recorded in the failure ledger and reruns the gate, unless the failure repeats one the triage ruled at the same commit,
// which is a change: the same failure at one commit is the change's, so the round is sent back and says so. Any other
// ruling sends the round back with its reason. Every ruling is kept for the rest of the run, so a repeat can be told.
func (r *stepRun) triageGate(ctx context.Context, round int, commit string, check store.StepCheck,
	result gateResult) (rerun bool, note string) {
	if check.OK || !r.triageFlag || r.triage == nil || !r.writing {
		return false, ""
	}
	sign := gateSign(r.gateLines(check))
	failure := StepGateFailure{
		Step: r.id, Epic: r.epic, Task: r.task, Commit: commit, Gate: r.gateName, Check: check, Sign: sign,
	}
	verdict, err := r.triage.TriageStepGate(ctx, failure)
	if err != nil {
		r.logger.ErrorContext(ctx, "triage gate of step", "step", r.id, "round", round, "err", err)
		return false, ""
	}
	earlier, repeated := r.triagedAt(commit, sign)
	r.triaged = append(r.triaged, triagedGate{commit: commit, sign: sign, verdict: verdict.Verdict})
	switch {
	case verdict.Verdict != kinds.TriageEnvironment && verdict.Verdict != kinds.TriageFlake:
		return false, fmt.Sprintf("The triage ruled the gate's failure %s: %s", verdict.Verdict, verdict.Reason)
	case repeated:
		return false, fmt.Sprintf(
			"The gate failed alike at commit %s before and was triaged %s, so this failure is the "+
				"change's.",
			commit,
			earlier.verdict,
		)
	}
	r.recordGateFailure(ctx, failure, verdict, result)
	return true, ""
}

// recordGateFailure records the failed gate a triage ruled environment or flake as one occurrence in the failure ledger
// of the step's epic, reported from the step at the commit its gate ran on, with the ruling as its ruling, the item the
// triage named and the gate's key lines. The identity is the gate's name and sign, which keys the item when the triage
// names none. A step with no epic records none, and so does a nil upkeep. A write that fails is logged, and the round goes
// on as it would with no ledger.
func (r *stepRun) recordGateFailure(ctx context.Context, failure StepGateFailure, verdict StepGateVerdict,
	result gateResult) {
	if r.upkeep == nil || r.epic == "" {
		return
	}
	rec := store.FailureRecord{
		Epic: r.epic, Source: r.id, Commit: failure.Commit, Ruling: verdict.Verdict,
		KeyLines: strings.Join(result.KeyLines, "\n"), Item: verdict.Item,
		Identity: store.FailureIdentity{
			Sign:        r.gateName + " " + failure.Sign,
			Kind:        store.FailureKindOther,
			Description: r.gateLines(failure.Check)[0],
		},
	}
	if err := r.upkeep.RecordFailure(ctx, rec, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "record gate failure of step", "step", r.id, "err", err)
	}
}

// keepGateLog writes the output a failed gate of round kept, its stdout and then its stderr under their labels, each
// already redacted, to round-<round>.log in the step's directory under the logs directory of the gate state directory,
// on the step's host. That directory outlives the gate's holder. The step's directory is named by the step id, which Start
// checks is exactly 32 lowercase hex digits (ErrBadStepID), so the directory and the file lie inside the logs directory.
// It returns the file's path.
func (r *stepRun) keepGateLog(ctx context.Context, round int, result gateResult) (string, error) {
	stateDir, err := gateStateDir(r.stateDir)
	if err != nil {
		return "", err
	}
	logs := filepath.Join(stateDir, gateLogsName)
	if err = r.host.MkdirAll(ctx, logs, gateLogDirMode); err != nil {
		return "", fmt.Errorf("make gate log directory: %w", err)
	}
	stepDir := filepath.Join(logs, r.id)
	if err = r.host.MkdirAll(ctx, stepDir, gateLogDirMode); err != nil {
		return "", fmt.Errorf("make gate log directory of step %s: %w", r.id, err)
	}
	var log strings.Builder
	for _, stream := range []struct{ label, text string }{{"stdout", result.Stdout}, {"stderr", result.Stderr}} {
		log.WriteString("== " + stream.label + " ==\n" + stream.text)
		if stream.text != "" && !strings.HasSuffix(stream.text, "\n") {
			log.WriteString("\n")
		}
	}
	path := filepath.Join(stepDir, fmt.Sprintf("round-%d.log", round))
	if err = r.host.WriteFile(ctx, path, []byte(log.String()), gateLogFileMode); err != nil {
		return "", fmt.Errorf("write gate log: %w", err)
	}
	return path, nil
}

// writingChecks runs the done checks of a writing step's return value with doneChecks. A failed run ends the step:
// errGateLost ends it engine_restarted, errGateUngranted ends it failed naming the grant fault, since the gate's pool
// grant ended before or while it ran, and any other error ends it failed. errGateDetach ends nothing: the gate runs on
// under its holder, so the step is left open for re-adoption, with no end stored and no session stopped, and the
// holder's directory is not cleared. It returns the checks, the gate's holder directory, the note a triage ruling
// carries into the round's send-back, and whether the run goes on.
func (r *stepRun) writingChecks(ctx context.Context, round int, commit string, value json.RawMessage,
	checks []store.StepCheck) ([]store.StepCheck, string, string, bool) {
	checks, gateDir, note, err := r.doneChecks(ctx, round, commit, value, checks)
	switch {
	case errors.Is(err, errGateDetach):
		return checks, "", "", false
	case err != nil:
		stepEnd := store.StepEnd{ID: r.id, End: stepLoopEndFailed}
		switch {
		case errors.Is(err, errGateLost):
			stepEnd.End = stepRestartedEnd
		case errors.Is(err, errGateUngranted):
			stepEnd.Fault = store.StepFaultGrant
		}
		stepEnd.Reason = errors.Join(err, gateClear(ctx, r.host, gateDir)).Error()
		r.finishEnd(ctx, stepEnd)
		return checks, "", "", false
	}
	return checks, gateDir, note, true
}

// A triaged failure is still the same step round. Keep its original pins,
// arrival and attempt rather than reconstructing a new request from HEAD.
func (r *stepRun) rerunDoneGate(ctx context.Context, round int, last gateResult) (gateResult, error) {
	if !FleetRuled(r.pools) {
		return r.runDoneGate(ctx, round)
	}
	course := last.course
	if course == nil {
		return gateResult{}, errGateLost
	}
	if err := course.reoffer(ctx, last.grant, "triage rerun", ""); err != nil {
		return gateResult{}, err
	}
	result, err := runGrantedGateAttempts(ctx, course.pools, course)
	return course.end(ctx, result, err)
}

// runDoneGate runs the gate of round once, under the step's gate session (stepGateSession). A gate the restored row
// stores as running in round is re-adopted from its grant and the holder the row names, and its exit is the result, so
// that gate is not run again. A gate that exits store.EnvironmentExit is not run again here: its check fails as a
// failed gate's does, with what that exit says in its detail (stepLoopGateCheck), and the session that owns the return
// decides whether to return again, which runs the gate again. A gate that is not re-adopted runs under a new grant, and
// its Started stores that grant, holder and the gate stage before the gate launches. The gate's process run names the
// step, its task and gate, the round, the commit the round checks (roundCommit) and the step's check of the round, and
// the step's host load is read through hostLoad. A re-adopted gate is entered the same way.
func (r *stepRun) runDoneGate(ctx context.Context, round int) (gateResult, error) {
	run := r.doneGateRun(round)
	run.Started = func(ctx context.Context, grantID, dir string) error {
		if r.checkedImplementer() {
			if failure := WriterWorkspaceFailure(ctx, r.host, r.dir, r.roundCommit); failure != "" {
				return fmt.Errorf("implementer workspace changed while waiting for gate: %s", failure)
			}
		}
		gate := store.StepGate{ID: r.id, Grant: grantID, Holder: dir, Round: round}
		return r.commitGateStart(ctx, gate)
	}
	if restored := r.resumeGate; restored.Holder != "" && restored.Round == round {
		r.resumeGate = store.StepGate{}
		if r.checkedImplementer() && run.Name != filepath.Base(restored.Holder) {
			// The original revision cannot be recovered from the holder name.
			run.Run.Revision = ""
		}
		run.Name = filepath.Base(restored.Holder)
		run.work.stepHolder = restored.Holder
		if !FleetRuled(r.pools) {
			run.Started = nil
		}
		// A holder an older orreryd launched keeps the default tail, and its exit record does not say which it kept, so
		// a re-adopted gate's tails are redacted as cut from the default size: at worst a long tail loses its first line.
		run.Tail = gateTailDefault
		return readoptGrantedGate(ctx, r.pools, r.grant, run, restored.Grant)
	}
	return runGrantedGate(ctx, r.pools, r.grant, run)
}

// doneGateRun returns the gate run that runDoneGate runs for round, before the run is told whether it re-adopts a
// restored gate. Its Move moves the gate to another host at the round's commit, from the step's own checkout (see
// gateMoveOf).
func (r *stepRun) doneGateRun(round int) gateRun {
	return gateRun{
		placement: r.store,
		Argv:      r.gate, Dir: r.dir, Limit: r.gateLimit, Environ: r.environ, Base: r.start, Host: r.host,
		Name: r.gateSession(round), StateDir: r.stateDir, Scope: r.scope, Gate: r.gateName,
		Tail:   stepGateLogTail,
		Ledger: gateLedger{ledger: r.store, load: r.hostLoad, logger: r.logger, now: r.now},
		Live:   r.live,
		Lost:   r.lost,
		Move:   gateMoveOf(r.hosts, r.roots, r.host, r.gate, r.dir, r.roundCommit, r.stateDir),
		Run: store.ProcessRun{
			Epic: r.epic, Task: r.task, Step: r.id, Gate: r.gateName, Round: round, Revision: r.roundCommit,
			Output: fmt.Sprintf("step %s check %s round %d", r.id, stepLoopGateName, round),
		},
	}
}

// The holder path is persisted before launch. Bind its existing session
// identifier to the checked revision and round without increasing socket
// path length or asking the writer to echo a commit.
func (r *stepRun) gateSession(round int) string {
	if !r.checkedImplementer() {
		return stepGateSession(r.id)
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s", r.id, round, r.roundCommit))
	return fmt.Sprintf("%x-gate", sum[:16])
}

// stepGateSession returns the session the gate of the step with id runs under: the id with "-gate" added.
func stepGateSession(id string) string {
	return id + "-gate"
}

// stepGateRecord returns the record a granted gate's check detail opens with: the gate's name and the file it resolved
// from, the argv it ran as a JSON array, and the members it held as POOL:MEMBER, comma-separated, then a semicolon. It
// opens with stepGateRecordPrefix.
func stepGateRecord(name, source string, argv []string, members []grants.Member) (string, error) {
	prefix, err := stepGateRecordPrefix(name, source, argv)
	if err != nil {
		return "", err
	}
	held := make([]string, 0, len(members))
	for _, member := range members {
		held = append(held, member.Pool+":"+member.Name)
	}
	return prefix + strings.Join(held, ",") + "; ", nil
}

// stepGateRecordPrefix returns the part of a gate's record before the members it held: the gate's name and the file it
// resolved from, and the argv it ran as a JSON array, up to the word holding and its space.
func stepGateRecordPrefix(name, source string, argv []string) (string, error) {
	raw, err := json.Marshal(argv)
	if err != nil {
		return "", fmt.Errorf("encode argv of gate %s: %w", name, err)
	}
	return fmt.Sprintf("gate %s from %s ran %s holding ", name, source, raw), nil
}

// stepLoopCommit returns the commit a done return names. A return that names no commit string, one missing, empty or
// not a string, takes the workspace's HEAD when a writing step's HEAD has moved past start. An external release effect
// may leave HEAD unchanged. Otherwise it returns "",
// which the head check then fails, so the return goes back like any other failure.
func (r *stepRun) stepLoopCommit(ctx context.Context, raw json.RawMessage) string {
	var commit string
	if err := json.Unmarshal(raw, &commit); err == nil && commit != "" {
		return commit
	}
	head, err := stepGitResolve(ctx, r.host, r.dir, "HEAD")
	if err != nil || (head == r.start && r.schema != kinds.ReleaseStepSchema) {
		return ""
	}
	return head
}

// countLinesOf returns the line counts of commit, the commit a done return's checks ran on. An unowned step's return is
// not counted, so it returns nil and leaves the row's counts as they are. When the count fails, it logs the failure and
// returns uncounted counts, which clear the counts of an earlier return.
func (r *stepRun) countLinesOf(ctx context.Context, commit string) *store.StepLines {
	if r.unowned {
		return nil
	}
	lines, err := r.countLines(ctx, r.dir, r.start, commit)
	if err != nil {
		r.logger.WarnContext(ctx, "count lines of step", "step", r.id, "err", err)
		return &store.StepLines{}
	}
	return &lines
}

// stepLoopRecord returns c as a check stored with round.
func stepLoopRecord(round int, c stepCheck) store.StepCheck {
	return store.StepCheck{Round: round, Name: c.Name, OK: c.OK, Detail: c.Detail, Revision: c.Revision}
}

// stepLoopGateCheck returns the gate check of round for result. It passes when the gate exits 0 without passing limit.
// Its detail gives the exit status, or the limit when the gate was killed for it, and then the processes its scope's
// memory cap killed, when it killed any. An exit of store.EnvironmentExit says what that exit means by convention, so
// the session reads that the gate blamed its environment rather than the change, and that returning again runs it
// again. Its Stdout and Stderr keep the newest stepGateCheckTail bytes of the gate's two streams apart (see
// stepCheckTail). Its KeyLines are the key lines of the gate's whole output (gateResult.KeyLines). Its Cost is the
// gate's measured cost, nil when it was not measured.
func stepLoopGateCheck(round int, result gateResult, limit time.Duration) store.StepCheck {
	check := store.StepCheck{
		Round:    round,
		Name:     stepLoopGateName,
		OK:       !result.TimedOut && result.Exit == 0,
		Stdout:   stepCheckTail(result.Stdout),
		Stderr:   stepCheckTail(result.Stderr),
		KeyLines: result.KeyLines,
		Cost:     result.Cost,
	}
	switch {
	case result.TimedOut:
		check.Detail = fmt.Sprintf("gate ran past its limit of %s and was killed", limit)
	case store.EnvironmentExited(result.Exit, result.TimedOut):
		check.Detail = fmt.Sprintf("gate exited %d, its word by convention that its environment failed it, not the "+
			"change: its box went away, its run was killed or it found no slot, as its stderr says; returning again "+
			"runs it again", result.Exit)
	default:
		check.Detail = fmt.Sprintf("gate exited %d", result.Exit)
	}
	if result.MemoryKills > 0 {
		check.Detail += fmt.Sprintf("; its scope's memory cap killed %d of its processes", result.MemoryKills)
	}
	return check
}

// stepCheckTail returns the newest stepGateCheckTail bytes of tail, a gate stream already redacted, from the start of a
// line: a longer tail loses its oldest bytes and the line they cut, so the check keeps whole lines. A tail with no line
// break in its newest bytes keeps them from the start of a character.
func stepCheckTail(tail string) string {
	return checkTailBytes(tail, stepGateCheckTail)
}

func checkTailBytes(tail string, limit int) string {
	if len(tail) <= limit {
		return tail
	}
	newest := tail[len(tail)-limit:]
	if i := strings.IndexByte(newest, '\n'); i >= 0 && i+1 < len(newest) {
		return newest[i+1:]
	}
	for newest != "" && !utf8.RuneStart(newest[0]) {
		newest = newest[1:]
	}
	return newest
}

// retry sends the failed checks of round back to the session, unless round repeats a round sent back before it: its
// repeat key (see repeatKey) is the key of one of the rounds the loop sent back since the last round that passed its
// checks (commitReturn) or the owner's last words (ownerSpoke), each of which it is compared with, so a step whose
// rounds alternate between two failures ends too. Nothing changed between the two rounds that the checks or the
// commit show, so a repeat ends the step checks_failed, with a reason that names the earlier round and says what
// repeated (stepLoopRepeatReason). A writing step whose HEAD tree cannot be read ends the step failed, naming
// store.StepFaultTree with the read error as its reason: the round has no key, so it is neither compared with another
// round nor sent back. Otherwise the round is sent back with sendBackText, and its key is added to the rounds sent back
// in the write of the prompt that sends it (continueStep), so a restart compares the next round with it. The turn stage
// is stored before the Continue sends the prompt. note is the triage ruling the round's failed gate carries into the
// send-back, empty when none did. It reports whether the run goes on.
func (r *stepRun) retry(ctx context.Context, round int, checks []store.StepCheck, note string) bool {
	failures := stepLoopFailures(checks)
	_, moved := stepLoopCheckoutFailure(checks)
	key, lines, tree := r.repeatKey(ctx, checks)
	if unread, ok := strings.CutPrefix(tree, unreadableTreePrefix); ok {
		r.finishFault(ctx, store.StepFaultTree, unread)
		return false
	}
	if key != "" {
		i := slices.IndexFunc(r.failures, func(sent store.StepLoopFailure) bool { return sent.Key == key })
		if i >= 0 {
			// A repeated premature handoff while a child is working
			// is a wait. Its end is already owed to this session.
			if len(failures) == 1 && slices.ContainsFunc(checks, func(c store.StepCheck) bool {
				return !c.OK && c.Name == stepLoopDelegatesName
			}) && r.awaitingWork(ctx, nil) {
				return true
			}
			reason := stepLoopRepeatReason(round, r.failures[i].Round, moved, r.writing, tree, failures)
			r.finish(ctx, stepLoopEndChecksFailed, "", reason)
			return false
		}
		r.failures = append(r.failures, store.StepLoopFailure{Round: round, Key: key, Lines: lines})
	}
	prompt := StepPrompt{
		Text:   r.sendBackText(failures, moved, note, keptLogChecks(checks)),
		Sender: store.PromptSenderEngine, Round: round,
	}
	return r.continueStep(ctx, prompt) == nil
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

// stepLoopFailures names each failed check with its detail, then with the key lines of its whole output when it kept
// any, labeled, and then with the stdout and stderr tails it kept, each labeled.
func stepLoopFailures(checks []store.StepCheck) []string {
	var failures []string
	for _, check := range checks {
		if check.OK {
			continue
		}
		failure := check.Name + ": " + check.Detail
		if len(check.KeyLines) > 0 {
			failure += "; key lines of the whole output: " + strings.Join(check.KeyLines, "\n")
		}
		if tail := strings.TrimSpace(check.Stdout); tail != "" {
			failure += "; stdout tail: " + tail
		}
		if tail := strings.TrimSpace(check.Stderr); tail != "" {
			failure += "; stderr tail: " + tail
		}
		failures = append(failures, failure)
	}
	return failures
}

// restoreHostState rebuilds the grant and the return check of a re-adopted step from its host, once, through hostState,
// before the run first checks a return. The rebuild waits on the host as any host call does, here in the step's own loop
// rather than in orreryd's start. A rebuild that fails ends the step engine_restarted, as a re-adopt that could not
// rebuild the run would, naming why; one that ctx ended first ends nothing, and the row stays open for the next start. It
// reports whether the run goes on.
func (r *stepRun) restoreHostState(ctx context.Context) bool {
	if r.hostState == nil {
		return true
	}
	state, err := r.hostState(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.finish(ctx, stepRestartedEnd, "", fmt.Sprintf("rebuild re-adopted step %s from its host: %v", r.id, err))
		}
		return false
	}
	r.hostState = nil
	r.grant, r.returnCheck, r.taskStages = state.grant, state.returnCheck, state.taskStages
	r.implementers.setProject(ctx, state.grant.Project)
	return true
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

// finishEnd ends the step once. It stores stepEnd and publishes the end once it is stored, stops the session unless
// limitReleased says a limit released it, stops an engineer's delegates, runs cleanup and closes ended. The stop and the
// cleanup run on the step's host and end when the Steps closes, so a Steps that closes while a step ends does not wait on a host that cannot answer; a
// worktree left so stays on its host. A store, stop or cleanup error is logged, since
// nothing above finishEnd can act on it. A ctx that has ended stores no end, so finishEnd does nothing then. It reports
// whether this call acted.
func (r *stepRun) finishEnd(ctx context.Context, stepEnd store.StepEnd) bool {
	if ctx.Err() != nil {
		return false
	}
	// Once the end is decided it is carried out whole: a cancel arriving now, as from a Stop or Close racing this end,
	// must not cut off the stored end, the session stop or the worktree removal.
	ctx = context.WithoutCancel(ctx)
	acted := false
	r.once.Do(func() {
		acted = true
		defer close(r.ended)
		r.implementers.abandon(ctx)
		// The end clears a design step's doing line in the same ordered batch, ahead of the end itself.
		ops := append(r.endDoing(), stepEnd)
		if err := r.writer.Commit(ctx, r.id, ops...); err != nil {
			r.logger.ErrorContext(ctx, "record step end", "step", r.id, "err", err)
		} else {
			r.publish(ctx, r.id)
		}
		// The session's stop and the worktree's removal run on the step's host, which may not answer while orreryd shuts
		// down, so they end when the Steps closes: the end above is stored whatever happens to them.
		hostCtx, endHost := cancelOnClose(ctx, r.closing)
		defer endHost()
		if !r.limitReleased {
			if err := r.sessions.Stop(hostCtx, r.id); err != nil {
				r.logger.ErrorContext(ctx, "stop step session", "step", r.id, "err", err)
			}
		}
		if r.endDelegates != nil {
			r.endDelegates(ctx, stepEnd.Reason)
		}
		if r.cleanup != nil {
			if err := r.cleanup(hostCtx); err != nil {
				r.logger.ErrorContext(ctx, "clean up step", "step", r.id, "err", err)
			}
		}
	})
	return acted
}

// Persist the lifecycle inputs with the step. Readoption has to recover
// authority from the service, never from a model return or the workspace.
const taskGateSource = "task-proof-v1:"

func isTaskGate(source string) bool { return strings.HasPrefix(source, taskGateSource) }

func reviewedTaskGate(source, id, task, epic, gate, base string) (TaskProofRequest, bool) {
	var req TaskProofRequest
	data, ok := strings.CutPrefix(source, taskGateSource)
	if !ok || json.Unmarshal([]byte(data), &req) != nil {
		return req, false
	}
	return req, req.Stage == TaskGate && req.Step == id && req.Task == task && req.Change == epic && req.Gate == gate &&
		req.Base == base
}

func (r *stepRun) taskGateCheck(ctx context.Context, round int, commit string) store.StepCheck {
	check := store.StepCheck{Name: stepLoopGateName, Round: round}
	req, ok := reviewedTaskGate(r.gateSource, r.id, r.task, r.epic, r.gateName, r.start)
	if !ok {
		check.Detail = "missing or inconsistent reviewed task gate"
		return check
	}
	revision, err := stepGitResolve(ctx, r.host, r.dir, commit)
	if err != nil {
		check.Detail = err.Error()
		return check
	}
	if head := stepGitHeadCheck(ctx, r.host, r.dir, revision); !head.OK {
		check.Detail = head.Detail
		return check
	}
	req.Candidate, req.Round = revision, int64(round)
	plan, err := r.taskStages.TaskPlan(ctx, req)
	var key string
	if err == nil {
		key, err = r.taskStages.RequireTaskProof(ctx, req, plan)
	}
	check.Detail = fmt.Sprintf("gate %s at %s proof %s", req.Gate, revision, key)
	if err != nil {
		check.Detail += ": " + err.Error()
		return check
	}
	check.OK = true
	return check
}

// HasTaskProofGate distinguishes a stored stage binding from a command.
func HasTaskProofGate(row store.StepRow) bool { return isTaskGate(row.GateSource) }

// TaskGateProved checks the last return against the actual worktree HEAD,
// including returns that omitted the commit or named a symbolic revision.
func TaskGateProved(row store.StepRow, head string) bool {
	prefix := fmt.Sprintf("gate %s at %s proof stage-v1-", row.GateName, head)
	return head != "" && slices.ContainsFunc(row.Checks, func(check store.StepCheck) bool {
		return check.Round == row.LoopRound && check.Name == stepLoopGateName && check.OK &&
			strings.HasPrefix(check.Detail, prefix)
	})
}

func sameTaskGate(checks []store.StepCheck, check store.StepCheck) bool {
	return slices.ContainsFunc(checks, func(prev store.StepCheck) bool {
		return prev.Name == stepLoopGateName && prev.OK && prev.Detail == check.Detail
	})
}
