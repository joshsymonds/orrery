package planner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// Store is the store a Runner reads and settles planner turns through. *store.Store satisfies it.
type Store interface {
	BuildPlannerUnavailable(ctx context.Context, id string, turn int64, reason string) error
	PlanStates(ctx context.Context) ([]store.EpicPlanState, error)
	ClaimTurn(ctx context.Context, epic string, at time.Time) (store.EpicTurn, error)
	SetTurnStep(ctx context.Context, epic string, turn int64, step string) error
	TurnStopped(ctx context.Context, epic string, seq int64) (bool, error)
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	EpicReview(ctx context.Context, epic string) (store.Review, error)
	TurnTriggers(ctx context.Context, epic string, turn int64) ([]store.EpicTrigger, error)
	CompleteTurn(ctx context.Context, epic string, turn int64, plan store.PlannerTurnResult, at time.Time) error
	CompleteTurnEndingWait(
		ctx context.Context,
		epic string,
		turn int64,
		plan store.PlannerTurnResult,
		at time.Time,
	) error
	PendingActions(ctx context.Context) ([]store.PlannerAction, error)
	CarryOutAction(ctx context.Context, action store.PlannerAction, at time.Time) ([]string, error)
	FailTurn(ctx context.Context, epic string, turn int64, reason string, at time.Time) error
	FreeTurn(ctx context.Context, epic string, turn int64, free store.TurnFree, at time.Time) error
	RunningTurns(ctx context.Context) ([]store.EpicTurn, error)
	RateLimit(ctx context.Context, session string) (store.RateLimit, bool, error)
	Follows(ctx context.Context) ([]store.LabelFollow, error)
	UnresolvableGaps(ctx context.Context, epic string) ([]store.GapDeclaration, error)
	GapTurns(ctx context.Context, epic string) ([]store.GapTurn, error)
	EpicPlannerActions(ctx context.Context, epic string) ([]store.PlannerAction, error)
	NodeRuns(ctx context.Context, epic string) ([]store.NodeRun, error)
	StallMark(ctx context.Context, epic string) (store.StallMark, error)
	ParkHistory(ctx context.Context, epic string) (store.ParkHistory, error)
	TaskParkHistory(ctx context.Context, epic string, seq int64) (store.ParkHistory, error)
	LabelledSteps(ctx context.Context, epic, task string) ([]store.StepRow, error)
	StandingWait(ctx context.Context, epic string) (store.Wait, bool, error)
	MoveEpicBase(ctx context.Context, epic, from, to string, at time.Time) (bool, error)
	EpicsTakingMain(ctx context.Context) (map[string]bool, error)
	TellEpic(ctx context.Context, epic string, tell store.Tell, at time.Time) error
	KnownFailures(ctx context.Context, epic string) (store.LedgerSlice, error)
}

// Steps starts planner steps, subscribes to their ends and holds, and stops them. *enginehost.Steps satisfies it.
type Steps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
	Status(ctx context.Context, id string) (store.StepRow, error)
	Subscribe(ctx context.Context, ids []string) (*enginehost.StepSubscription, error)
	Stop(ctx context.Context, id string) error
}

// Config configures a Runner. Retry is how long a failed turn write, or a failed stop of a limited step, waits before
// it is tried again; a Retry that is not positive means five seconds. A nil Now means time.Now. A nil Logger discards.
// Resolve supplies the writer catalog and resolves a planned task's gate and judges. NewTimer arms a timer that sends
// on its channel once, after a duration, and returns the timer's stop; a nil NewTimer wraps time.NewTimer. After
// returns the channel a record of a turn's step that the store refused as busy waits on before it is tried again, and
// nil is time.After. OriginHead returns the commit origin's default branch names in repository, and a nil OriginHead
// disables the read of it before each turn, and so the Origin section of the turn's prompt and the move of the base of
// an epic with no task and no branch to it. FetchLimit bounds each call of OriginHead; a FetchLimit that is not
// positive means one minute.
type Config struct {
	Store      Store
	Steps      Steps
	Agent      func() (string, error)
	Retry      time.Duration
	Now        func() time.Time
	Logger     *slog.Logger
	Resolve    Resolver
	NewTimer   func(time.Duration) (<-chan time.Time, func() bool)
	After      func(time.Duration) <-chan time.Time
	OriginHead func(ctx context.Context, repository string) (string, error)
	FetchLimit time.Duration
}

// stepRecordRetry is how long after the store refuses the record of a turn's step as busy the record is tried again.
const stepRecordRetry = time.Second

// defaultRetry is how long a failed turn write or stop waits before it is tried again when Config names no positive
// Retry.
const defaultRetry = 5 * time.Second

// stepDone is the end of a step whose return passed its check.
const stepDone = "done"

// stepStopped is the end of a step ended by Stop, and stepRestarted the end Reconcile stores on an open step row.
const (
	stepStopped   = "stopped"
	stepRestarted = "engine_restarted"
)

// rateLimitRejected is the status of a rate limit that refused a session's request.
const rateLimitRejected = "rejected"

// taskOpen is the status of a task that is not yet accepted or failed.
const taskOpen = "open"

// taskFailed is the status of a task whose build failed. A failed task's claims do not count toward coverage.
const taskFailed = "failed"

// plannerNamespace starts the parts every planner turn's step id hashes, so the ids are this package's.
// turnStepIDLength is the number of hex digits of a step id, the form a fresh id has.
const (
	plannerNamespace = "orrery-planner"
	turnStepIDLength = 32
)

// Runner passes over the epics with pending triggers and runs their planner turns. Each claimed turn runs in its own
// goroutine, and turns tracks them until WaitTurns returns.
type Runner struct {
	store      Store
	steps      Steps
	agent      func() (string, error)
	retryAfter time.Duration
	now        func() time.Time
	after      func(time.Duration) <-chan time.Time
	logger     *slog.Logger
	resolve    Resolver
	newTimer   func(time.Duration) (<-chan time.Time, func() bool)
	originHead func(ctx context.Context, repository string) (string, error)
	fetchLimit time.Duration
	turns      sync.WaitGroup
	// stops tracks the step stops a pass starts off the pass (see stopOffPass), until WaitTurns returns.
	stops sync.WaitGroup
}

// New returns a Runner for cfg.
func New(cfg Config) *Runner {
	runner := &Runner{
		store: cfg.Store, steps: cfg.Steps, agent: cfg.Agent, retryAfter: cfg.Retry, now: cfg.Now, after: cfg.After,
		logger: cfg.Logger, resolve: cfg.Resolve, newTimer: cfg.NewTimer,
		originHead: cfg.OriginHead, fetchLimit: cfg.FetchLimit,
	}
	if runner.retryAfter <= 0 {
		runner.retryAfter = defaultRetry
	}
	if runner.fetchLimit <= 0 {
		runner.fetchLimit = defaultFetchLimit
	}
	if runner.now == nil {
		runner.now = time.Now
	}
	if runner.newTimer == nil {
		runner.newTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	if runner.after == nil {
		runner.after = time.After
	}
	if runner.logger == nil {
		runner.logger = slog.New(slog.DiscardHandler)
	}
	return runner
}

// Recover settles the turns a previous orreryd left running.
func (r *Runner) Recover(ctx context.Context) {
	r.recoverTurns(ctx)
}

// Pass carries out the pending actions and decides each epic with pending triggers once.
func (r *Runner) Pass(ctx context.Context) {
	r.pass(ctx, nil)
}

// PassOnly does what Pass does, only for the epics that open reports true for. Every other epic is left as it is.
func (r *Runner) PassOnly(ctx context.Context, open func(epic string) bool) {
	r.pass(ctx, open)
}

// WaitTurns waits until every turn the runner started has settled, and every step stop a pass started has returned.
func (r *Runner) WaitTurns() {
	r.turns.Wait()
	r.stops.Wait()
}

// pass carries out every pending action, then decides each epic with pending triggers that open reports true for, or
// each such epic when open is nil. A park action claims a turn for the epic in its own goroutine and frees it with the
// park reason, decided under the planner park the epic held, and a claim action claims a turn for the epic in its own
// goroutine. Each turn runs on hostexec.LeavePass of ctx, so its work is not the pass's. agent is read once per pass.
func (r *Runner) pass(ctx context.Context, open func(epic string) bool) {
	r.carryOutActions(ctx)
	states, err := r.store.PlanStates(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list planner states", "err", err)
		return
	}
	agent, roleErr := r.agent()
	for _, state := range states {
		if open != nil && !open(state.Epic) {
			continue
		}
		action := Decide(State{
			Paused: state.Paused, Parked: state.Parked != "", Running: state.Running, Pending: state.Pending,
		}, roleErr)
		switch action.Kind {
		case ActionPark:
			r.turns.Add(1)
			go r.parkTurn(hostexec.LeavePass(ctx), state.Epic, action.Reason, state.PlannerPark)
		case ActionClaim:
			r.turns.Add(1)
			go r.runTurn(hostexec.LeavePass(ctx), state.Epic, agent)
		default:
		}
	}
}

// carryOutActions carries out every pending action in the order the store lists them, and stops each step the carrying
// out returns. An action whose carrying out fails is logged and left pending, so the next pass carries it out again; an
// action a restart left pending is carried out the same way.
func (r *Runner) carryOutActions(ctx context.Context) {
	actions, err := r.store.PendingActions(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list pending planner actions", "err", err)
		return
	}
	for _, action := range actions {
		if ctx.Err() != nil {
			return
		}
		stop, carryErr := r.store.CarryOutAction(ctx, action, r.now())
		if carryErr != nil {
			r.logger.ErrorContext(ctx, "carry out planner action", "epic", action.Epic, "turn", action.Turn,
				"position", action.Position, "err", carryErr)
			continue
		}
		for _, id := range stop {
			r.stopOffPass(ctx, action.Epic, id)
		}
	}
}

// stopOffPass stops step id, which a carried out action returned, on a goroutine of its own. A stop ends the step's
// session and removes its worktree on the step's host, so the pass does not make it: the goroutine runs on
// hostexec.OffPass of ctx, which outlives the pass as an interpreter drive does, and WaitTurns waits for it. A stop
// that fails is logged.
func (r *Runner) stopOffPass(ctx context.Context, epic, id string) {
	r.stops.Add(1)
	go func() {
		defer r.stops.Done()
		if err := r.steps.Stop(hostexec.OffPass(ctx), id); err != nil {
			r.logger.ErrorContext(ctx, "stop step of carried out planner action", "epic", epic, "step", id, "err", err)
		}
	}()
}

// reportUnavailable hands outstanding build evidence to the Director if
// this pass cannot launch or resume the planner. Shutdown is recovered on boot.
func (r *Runner) reportUnavailable(ctx context.Context, epic string, turn int64, cause error) {
	if ctx.Err() != nil {
		return
	}
	if err := r.store.BuildPlannerUnavailable(ctx, epic, turn, cause.Error()); err != nil {
		r.logger.ErrorContext(ctx, "report blocked build without planner", "epic", epic, "err", err)
	}
}

// claim claims a turn for epic. It returns false when no turn is claimed: an epic that is not claimable is left
// quietly, and a claim that fails is logged.
func (r *Runner) claim(ctx context.Context, epic string) (store.EpicTurn, bool) {
	turn, err := r.store.ClaimTurn(ctx, epic, r.now())
	if errors.Is(err, store.ErrNotClaimable) {
		return store.EpicTurn{}, false
	}
	if err != nil {
		r.reportUnavailable(ctx, epic, 0, err)
		r.logger.ErrorContext(ctx, "claim planner turn", "epic", epic, "err", err)
		return store.EpicTurn{}, false
	}
	return turn, true
}

// parkTurn claims a turn for epic and frees it with reason as both its reason and its park, so the park has a turn
// that records it. The park was decided while the epic held the planner park held, empty when it held none, so it is
// set only while the epic still holds that park: a retry since the decision voids it. The turn starts no step and
// returns its triggers to pending.
func (r *Runner) parkTurn(ctx context.Context, epic, reason, held string) {
	defer r.turns.Done()
	turn, ok := r.claim(ctx, epic)
	if !ok {
		return
	}
	r.release(ctx, epic, turn.Seq, store.TurnFree{Reason: reason, Park: reason, DecidedUnder: &held})
}

// runTurn claims a turn for epic, reads origin's default branch and moves the base of an epic with no task and no branch
// to it before the turn starts its step (moveEpicBase), runs the step to an end and settles the turn. A turn whose
// context ends is left running for the next start.
func (r *Runner) runTurn(ctx context.Context, epic, agent string) {
	defer r.turns.Done()
	turn, ok := r.claim(ctx, epic)
	if !ok {
		return
	}
	origin := r.moveEpicBase(ctx, epic)
	id, err := r.startStep(ctx, epic, turn, agent, origin)
	if err != nil {
		r.refuse(ctx, epic, turn.Seq, err)
		return
	}
	r.finish(ctx, epic, turn.Seq, id)
}

// turnStepID returns the id turn seq of epic starts its planner step under: the lowercase hex sha256 of the namespace,
// the epic and the seq joined with NUL, cut to turnStepIDLength digits. The same epic and seq give the same id, so
// recovery finds a step that was started before its id was recorded on the turn.
func turnStepID(epic string, seq int64) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{plannerNamespace, epic, strconv.FormatInt(seq, 10)}, "\x00")))
	return hex.EncodeToString(sum[:])[:turnStepIDLength]
}

// epicSlug returns the part of epic id after its "/", the slug the epic is named by.
func epicSlug(id string) string {
	_, slug, _ := strings.Cut(id, "/")
	return slug
}

// startStep reads the claimed turn's epic and triggers and starts its read-only planner step under turnStepID. origin
// is what the turn read of origin's default branch, which its prompt counts the epic's base against. It returns the
// step's id. A start that returns an id with an error still has its id recorded on the turn (see
// recordStep), and a step whose turn was flagged to stop before it had one is stopped as soon as its id is recorded.
func (r *Runner) startStep(
	ctx context.Context, epic string, turn store.EpicTurn, agent string, origin originRead,
) (string, error) {
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read epic %s: %w", epic, err)
	}
	taking, err := r.store.EpicsTakingMain(ctx)
	if err != nil {
		return "", fmt.Errorf("read the epics taking main: %w", err)
	}
	review, err := r.store.EpicReview(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read review of epic %s: %w", epic, err)
	}
	triggers, err := r.store.TurnTriggers(ctx, epic, turn.Seq)
	if err != nil {
		return "", fmt.Errorf("read triggers of turn %d of epic %s: %w", turn.Seq, epic, err)
	}
	follows, err := r.store.Follows(ctx)
	if err != nil {
		return "", fmt.Errorf("read advice follows: %w", err)
	}
	spent, err := spentLines(ctx, r.store, row, triggers)
	if err != nil {
		return "", fmt.Errorf("read the spent lines of turn %d of epic %s: %w", turn.Seq, epic, err)
	}
	gaps, err := GapHistory(ctx, r.store, row, triggers)
	if err != nil {
		return "", fmt.Errorf("read the gap history of turn %d of epic %s: %w", turn.Seq, epic, err)
	}
	history, err := r.store.ParkHistory(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read the park chain of epic %s: %w", epic, err)
	}
	held, err := r.heldReads(ctx, epic, row.Tasks)
	if err != nil {
		return "", err
	}
	held.At = r.now()
	held.Gaps = gaps
	held.Known, held.KnownErr = r.knownFailures(ctx, row, turn.Seq)
	held.Origin = originLines(ctx, row, origin, taking[epic])
	prompt, err := Prompt(row, turn.Seq, triggers, follows, spent, held, history)
	if err != nil {
		return "", fmt.Errorf("render prompt of turn %d of epic %s: %w", turn.Seq, epic, err)
	}
	revision := row.Candidate
	if revision == "" {
		revision = row.StoredBase
	}
	id, err := r.steps.Start(ctx, enginehost.StepStart{
		ID:          turnStepID(epic, turn.Seq),
		Agent:       agent,
		Prompt:      prompt,
		Schema:      held.fields(row, triggers).schema(),
		Workspace:   row.Repository,
		Revision:    revision,
		ReadOnly:    true,
		Epic:        row.ID,
		Role:        "planner",
		Purpose:     fmt.Sprintf("Plan turn %d of %s.", turn.Seq, epicSlug(row.ID)),
		ReturnCheck: returnCheck(ctx, row, review, r.resolve, held.Waiting, triggers),
	})
	if id != "" {
		if setErr := r.recordStep(ctx, epic, turn.Seq, id); setErr != nil {
			r.logger.ErrorContext(ctx, "record step of planner turn",
				"epic", epic, "turn", turn.Seq, "step", id, "err", setErr)
		} else {
			r.stopIfFlagged(ctx, epic, turn.Seq, id)
		}
	}
	if err != nil {
		return id, fmt.Errorf("start planner step: %w", err)
	}
	return id, nil
}

// knownFailures returns the slice of the failure ledger planner turn seq of row is shown, as the store chooses it. A
// failed read is logged and returned, and the turn goes on with the failure stated in its Known failures section.
func (r *Runner) knownFailures(ctx context.Context, row store.ChangeRow, seq int64) (store.LedgerSlice, error) {
	known, err := r.store.KnownFailures(ctx, row.ID)
	if err != nil {
		err = fmt.Errorf("read known failures of epic %s: %w", row.ID, err)
		r.logger.ErrorContext(ctx, "read known failures of planner turn", "turn", seq, "err", err)
	}
	return known, err
}

// recordStep records step id on turn seq of epic. A record the store refuses as busy is tried again stepRecordRetry
// later, until it lands or ctx ends: a turn whose step is unrecorded keeps its epic's planner waiting until a restart,
// and a stop of the turn finds no step to stop. It returns the error of the last try.
func (r *Runner) recordStep(ctx context.Context, epic string, seq int64, id string) error {
	for {
		err := r.store.SetTurnStep(ctx, epic, seq, id)
		if err == nil {
			return nil
		}
		if !store.Busy(err) || ctx.Err() != nil {
			return fmt.Errorf("record step %s: %w", id, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("record step %s: %w", id, err)
		case <-r.after(stepRecordRetry):
		}
	}
}

// stopIfFlagged stops step id when turn seq of epic was flagged to stop while it had no step. A read or stop error is
// logged, and the wait that follows settles the turn either way.
func (r *Runner) stopIfFlagged(ctx context.Context, epic string, seq int64, id string) {
	stopped, err := r.store.TurnStopped(ctx, epic, seq)
	if err != nil {
		r.logger.ErrorContext(ctx, "read stop flag of planner turn", "epic", epic, "turn", seq, "err", err)
		return
	}
	if !stopped {
		return
	}
	if err = r.steps.Stop(ctx, id); err != nil {
		r.logger.ErrorContext(ctx, "stop planner step of flagged turn",
			"epic", epic, "turn", seq, "step", id, "err", err)
	}
}

// recoverTurns settles each turn a previous orreryd left running, before the first pass. A turn with no recorded step
// is looked up under the id its step starts under: a step stored under that id is recorded on the turn, and a turn with
// no such step has its step started under that id, as a claimed turn's is. A turn whose step has ended is settled by
// that end. A turn whose step is still open is waited on in its own goroutine, and stopped first when the turn was
// flagged to stop. A turn whose step cannot be read stays running and is logged; it still counts as running, so its
// epic gets no new turn.
func (r *Runner) recoverTurns(ctx context.Context) {
	turns, err := r.store.RunningTurns(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list running planner turns", "err", err)
		return
	}
	for _, turn := range turns {
		if ctx.Err() != nil {
			return
		}
		r.recoverTurn(ctx, turn)
	}
}

// runningStepID also finds the step when the controller died between Start and SetTurnStep.
func runningStepID(turn store.EpicTurn) string {
	if turn.Step != "" {
		return turn.Step
	}
	return turnStepID(turn.Epic, turn.Seq)
}

// recoverTurn settles one running turn as recoverTurns describes. A turn with no recorded step reads the step stored
// under its derived id, and is restarted when there is none.
func (r *Runner) recoverTurn(ctx context.Context, turn store.EpicTurn) {
	id, recorded := runningStepID(turn), turn.Step != ""
	row, err := r.steps.Status(ctx, id)
	if !recorded && errors.Is(err, store.ErrNoStep) {
		r.restart(ctx, turn)
		return
	}
	if err != nil {
		r.reportUnavailable(ctx, turn.Epic, turn.Seq, err)
		r.logger.ErrorContext(ctx, "read step of running planner turn",
			"epic", turn.Epic, "turn", turn.Seq, "step", id, "err", err)
		return
	}
	if !recorded && !r.recordFound(ctx, turn.Epic, turn.Seq, id, row) {
		return
	}
	if row.End == "" {
		r.turns.Add(1)
		go r.resume(ctx, turn.Epic, turn.Seq, id)
		return
	}
	if err = r.settle(ctx, turn.Epic, turn.Seq, id, row); err != nil {
		r.reportUnavailable(ctx, turn.Epic, turn.Seq, err)
		r.logger.ErrorContext(ctx, "settle planner turn", "epic", turn.Epic, "turn", turn.Seq, "err", err)
	}
}

// restart starts the planner step of a running turn that has no step and no step stored under its derived id, which a
// previous orreryd was killed before starting. The agent is read as a pass reads it: a role error parks the epic with
// its text, as a pass parks it. Otherwise origin's default branch is read and the step started as runTurn does both, and
// the start settles the turn as runTurn's does, a refused start by refuse and a started step by resume.
func (r *Runner) restart(ctx context.Context, turn store.EpicTurn) {
	agent, roleErr := r.agent()
	if roleErr != nil {
		reason := roleErr.Error()
		r.release(ctx, turn.Epic, turn.Seq, store.TurnFree{Reason: reason, Park: reason})
		return
	}
	origin := r.moveEpicBase(ctx, turn.Epic)
	id, err := r.startStep(ctx, turn.Epic, turn, agent, origin)
	if err != nil {
		r.refuse(ctx, turn.Epic, turn.Seq, err)
		return
	}
	r.turns.Add(1)
	go r.resume(ctx, turn.Epic, turn.Seq, id)
}

// recordFound records step id on turn seq of epic (see recordStep), a turn with no recorded step whose step was found
// under its derived id. An open step is stopped when the turn was flagged to stop, as a step started before its id was recorded is. It
// reports false, after logging, when the step is not recorded; the turn then stays running for the next start.
func (r *Runner) recordFound(ctx context.Context, epic string, seq int64, id string, row store.StepRow) bool {
	if err := r.recordStep(ctx, epic, seq, id); err != nil {
		r.reportUnavailable(ctx, epic, seq, err)
		r.logger.ErrorContext(ctx, "record step of running planner turn",
			"epic", epic, "turn", seq, "step", id, "err", err)
		return false
	}
	if row.End == "" {
		r.stopIfFlagged(ctx, epic, seq, id)
	}
	return true
}

// resume settles turn seq of epic by the end of step id, which is open: a step a previous orreryd left open, or one
// restart started.
func (r *Runner) resume(ctx context.Context, epic string, seq int64, id string) {
	defer r.turns.Done()
	r.finish(ctx, epic, seq, id)
}

// finish waits until step id ends and settles turn seq of epic by that end. Once ctx has ended, the turn is left
// running for the next start.
func (r *Runner) finish(ctx context.Context, epic string, seq int64, id string) {
	ended, ok := r.await(ctx, id)
	if !ok {
		return
	}
	if err := r.settle(ctx, epic, seq, id, ended); err != nil {
		r.reportUnavailable(ctx, epic, seq, err)
		r.logger.ErrorContext(ctx, "settle planner turn", "epic", epic, "turn", seq, "err", err)
	}
}

// stepWait is the state of one await of a planner step: its subscription, the one retry timer armed while a Subscribe
// or a Stop has failed, and whether the step has been stopped.
type stepWait struct {
	id      string
	sub     *enginehost.StepSubscription
	retry   <-chan time.Time
	disarm  func() bool
	stopped bool
}

// await waits until the step id ends and returns its row, and reports false once ctx has ended. It subscribes to the
// step's ends and holds, and never polls. A row that holds the step stops it, once. A Stop that fails is logged and arms
// one retry timer: when that fires and the step has still not ended, the Stop is tried again. A Subscribe that fails is
// logged and arms the same one-shot retry, and when that fires it subscribes again. The subscription is closed when
// await returns, and so is the armed timer.
func (r *Runner) await(ctx context.Context, id string) (store.StepRow, bool) {
	wait := &stepWait{id: id}
	defer wait.close()
	r.subscribeStep(ctx, wait)
	for {
		select {
		case <-ctx.Done():
			return store.StepRow{}, false
		case <-wait.ready():
			if row, ok := r.takeRows(ctx, wait); ok {
				return row, true
			}
		case <-wait.retry:
			if row, ok := r.retryStep(ctx, wait); ok {
				return row, true
			}
		}
	}
}

// takeRows takes the rows pending on the subscription of wait. It returns the first row that ends the step, if one is
// pending. Otherwise a pending hold stops the step, unless a Stop is already pending on the retry timer or the step is
// stopped.
func (r *Runner) takeRows(ctx context.Context, wait *stepWait) (store.StepRow, bool) {
	rows := wait.sub.Take()
	if row, ok := endedRow(rows); ok {
		return row, true
	}
	held := slices.ContainsFunc(rows, func(row store.StepRow) bool { return row.LoopLimited })
	if held && !wait.stopped && wait.retry == nil {
		r.stopStep(ctx, wait)
	}
	return store.StepRow{}, false
}

// retryStep runs when wait's retry timer fires. A step with no subscription subscribes again. Otherwise the step's end is
// taken if one is pending, and the step is stopped again if it has not ended.
func (r *Runner) retryStep(ctx context.Context, wait *stepWait) (store.StepRow, bool) {
	wait.retry, wait.disarm = nil, nil
	if wait.sub == nil {
		r.subscribeStep(ctx, wait)
		return store.StepRow{}, false
	}
	if row, ok := endedRow(wait.sub.Take()); ok {
		return row, true
	}
	r.stopStep(ctx, wait)
	return store.StepRow{}, false
}

// subscribeStep subscribes wait to its step. A Subscribe that fails is logged and arms the retry timer.
func (r *Runner) subscribeStep(ctx context.Context, wait *stepWait) {
	sub, err := r.steps.Subscribe(ctx, []string{wait.id})
	if err != nil {
		r.logger.ErrorContext(ctx, "subscribe to planner step", "step", wait.id, "err", err)
		r.armRetry(wait)
		return
	}
	wait.sub = sub
}

// stopStep stops the step of wait. A Stop that fails is logged and arms the retry timer; one that succeeds marks the step
// stopped, so no later hold stops it again.
func (r *Runner) stopStep(ctx context.Context, wait *stepWait) {
	if err := r.steps.Stop(ctx, wait.id); err != nil {
		r.logger.ErrorContext(ctx, "stop limited planner step", "step", wait.id, "err", err)
		r.armRetry(wait)
		return
	}
	wait.stopped = true
}

// armRetry arms the one retry timer of wait, of the retry duration.
func (r *Runner) armRetry(wait *stepWait) {
	wait.retry, wait.disarm = r.newTimer(r.retryAfter)
}

// ready returns the channel that signals the pending rows of wait. It is nil while wait has no subscription, which blocks
// a select on it.
func (wait *stepWait) ready() <-chan struct{} {
	if wait.sub == nil {
		return nil
	}
	return wait.sub.Ready()
}

// close stops the armed retry timer, if one is armed, and closes the subscription, if there is one.
func (wait *stepWait) close() {
	if wait.disarm != nil {
		wait.disarm()
	}
	if wait.sub != nil {
		wait.sub.Close()
	}
}

// endedRow returns the first row in rows that ends its step, and whether there is one.
func endedRow(rows []store.StepRow) (store.StepRow, bool) {
	for _, row := range rows {
		if row.End != "" {
			return row, true
		}
	}
	return store.StepRow{}, false
}

// refuse settles turn seq of epic whose planner step did not start, by the error of its start. An agent that does not
// resolve, is not a valid agent name, or names a role the role file does not define, frees the turn and parks the
// epic with the error text. A start that fails as a turn of the run of failed turns before it failed, compared
// normalized, other than for a host that does not answer, frees the turn and parks the epic for the owner with that
// error, since the planner cannot run to decide anything (see failedAlike). A host that does not answer is
// left to come back. Any other error fails the turn with its text.
func (r *Runner) refuse(ctx context.Context, epic string, seq int64, err error) {
	switch {
	case errors.Is(err, store.ErrChangePaused):
		// A pause is already durable. Return the triggers even when
		// the owner has since resumed the Change.
		r.release(ctx, epic, seq, store.TurnFree{Reason: stepStopped})
	case errors.Is(err, enginehost.ErrBadAgent), errors.Is(err, roles.ErrNoRole):
		r.release(ctx, epic, seq, store.TurnFree{Reason: err.Error(), Park: err.Error()})
	case !errors.Is(err, holderhost.ErrUnreachable) && r.failedAlike(ctx, epic, seq, err.Error()):
		reason := "the planner cannot start: its turn failed to start again as the turn before it did: " + err.Error()
		r.release(ctx, epic, seq, store.TurnFree{Reason: reason, Park: reason})
	default:
		r.fail(ctx, epic, seq, err.Error())
	}
}

// failedAlike reports whether a turn of epic in the run of failed turns just before turn seq, back to the last turn that
// did not fail, failed with reason, compared as failtext.Normalize leaves both, so a step id, a timing or a path in the
// text does not make the same failure read as a new one. A turn freed in between does not end the run. A failure that
// repeats one of the run makes no progress, and failing it would hand its triggers straight to a turn that fails the same
// way. An epic that cannot be read is logged and reports false.
func (r *Runner) failedAlike(ctx context.Context, epic string, seq int64, reason string) bool {
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read epic for its last failed turn", "epic", epic, "err", err)
		return false
	}
	want := failtext.Normalize(store.CapTurnText(reason))
	return slices.ContainsFunc(failedRun(row.Turns, seq), func(turn store.EpicTurn) bool {
		return failtext.Normalize(turn.Reason) == want
	})
}

// failedRun returns the turns of turns before turn seq that failed in a row, newest last, back to the last turn before
// them that neither failed nor was freed, as failureLines reads them.
func failedRun(turns []store.EpicTurn, seq int64) []store.EpicTurn {
	before := make([]store.EpicTurn, 0, len(turns))
	for _, turn := range turns {
		if turn.Seq < seq && turn.State != turnFree {
			before = append(before, turn)
		}
	}
	slices.SortFunc(before, func(a, b store.EpicTurn) int { return cmp.Compare(a.Seq, b.Seq) })
	start := len(before)
	for start > 0 && before[start-1].State == turnFailed {
		start--
	}
	return before[start:]
}

// nothingNew reports whether turn seq of epic claimed no trigger stored since the last turn of the run of failed turns
// before it started: no answer, kick, node end or park came since that turn, so a failure that repeats the run has
// nothing new to try. A failed turn hands its triggers back, so the triggers are compared by when they were stored. A
// read that fails is logged and reports false.
func (r *Runner) nothingNew(ctx context.Context, epic string, seq int64) bool {
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read epic for its failed turns", "epic", epic, "err", err)
		return false
	}
	run := failedRun(row.Turns, seq)
	if len(run) == 0 {
		return false
	}
	since := run[len(run)-1].Started
	current, err := r.store.TurnTriggers(ctx, epic, seq)
	if err != nil {
		r.logger.ErrorContext(ctx, "read triggers of a turn", "epic", epic, "turn", seq, "err", err)
		return false
	}
	return !slices.ContainsFunc(current, func(trigger store.EpicTrigger) bool { return !trigger.Created.Before(since) })
}

// failOrHandOff fails turn seq of epic with reason, unless the failure repeats one of the run of failed turns before it,
// compared as failedAlike compares it, and the turn claimed nothing new (nothingNew): the planner's step ends the same
// way on the same triggers, so failing it would only hand them to another turn that fails alike. Then the turn is freed
// and the epic parked with the failure for the planner's orchestrator class, as a start that fails alike is, since no
// turn of this planner gets past it.
func (r *Runner) failOrHandOff(ctx context.Context, epic string, seq int64, reason string) error {
	if r.failedAlike(ctx, epic, seq, reason) && r.nothingNew(ctx, epic, seq) {
		park := "the planner's turn failed again as the turns before it did, on the same triggers: " + reason
		return r.freeTurn(ctx, epic, seq, store.TurnFree{Reason: park, Park: park})
	}
	return r.failTurn(ctx, epic, seq, reason)
}

// settle settles turn seq of epic, whose step id ended as ended. A kept rejected rate limit of the step frees the turn
// as a limit with its reset time and pauses the epic, whatever the end. A done end completes the turn with the plan
// its return holds. A stopped step frees the turn and pauses the epic, and an engine_restarted step frees it to rerun.
// Every other end fails the turn with its end and reason. The read of the kept limit and the write that ends the turn
// are retried until they land (see retry).
func (r *Runner) settle(ctx context.Context, epic string, seq int64, id string, ended store.StepRow) error {
	var limit store.RateLimit
	var limited bool
	if err := r.retry(ctx, "read rate limit of step "+id, func() error {
		var readErr error
		if limit, limited, readErr = r.store.RateLimit(ctx, id); readErr != nil {
			return fmt.Errorf("read: %w", readErr)
		}
		return nil
	}); err != nil || ctx.Err() != nil {
		return err
	}
	if limited && limit.Status == rateLimitRejected {
		reason := fmt.Sprintf("%s rate limit, reset time unknown", limit.Kind)
		if !limit.ResetsAt.IsZero() {
			reason = fmt.Sprintf("%s rate limit, resets %s", limit.Kind, limit.ResetsAt.UTC().Format(time.RFC3339))
		}
		return r.freeTurn(ctx, epic, seq, store.TurnFree{
			Reason: reason,
			Pause:  true,
			Limit:  true,
			Resets: limit.ResetsAt,
		})
	}
	switch ended.End {
	case stepDone:
		return r.complete(ctx, epic, seq, ended)
	case stepStopped:
		return r.freeTurn(ctx, epic, seq, store.TurnFree{
			Reason: stepStopped, Pause: ended.Reason != store.ChangePauseReason,
		})
	case stepRestarted:
		return r.freeTurn(ctx, epic, seq, store.TurnFree{Reason: stepRestarted})
	default:
		return r.failOrHandOff(ctx, epic, seq, ended.End+": "+ended.Reason)
	}
}

// complete completes turn seq of epic with the plan that ended holds. A result that does not parse fails the turn, and
// so does a plan with a question or a question call the store refuses, with the refusal as the reason.
func (r *Runner) complete(ctx context.Context, epic string, seq int64, ended store.StepRow) error {
	value := json.RawMessage(ended.Result)
	ret, err := Parse(value)
	if err != nil {
		return r.failTurn(ctx, epic, seq, err.Error())
	}
	// Recovery can find a finished step without ever readopting it. Keep
	// historical results intact and recheck new wire fields before settling.
	if refusal := sliceRefusal(ret, r.resolve); refusal != "" {
		return r.failTurn(ctx, epic, seq, refusal)
	}
	fresh := !legacySchema(ended.Schema)
	if fresh {
		if refusals := checkEncodedPlan(value, ret, false); len(refusals) != 0 {
			return r.failTurn(ctx, epic, seq, strings.Join(refusals, "\n"))
		}
		ret.Outline = turnOutline(ret)
	}
	var row store.ChangeRow
	if ret.Verification != nil && strings.TrimSpace(*ret.Verification) != "" {
		err = r.retry(ctx, "read verification inputs of "+epic, func() error {
			var readErr error
			row, readErr = r.store.Epic(ctx, epic)
			if readErr != nil {
				return fmt.Errorf("read verification inputs: %w", readErr)
			}
			return nil
		})
		if err != nil || ctx.Err() != nil {
			return err
		}
	}
	if refusals := checkSelection(ret, row); len(refusals) != 0 {
		return r.failTurn(ctx, epic, seq, strings.Join(refusals, "\n"))
	}
	plan, at := planOf(ret), r.now()
	err = r.retry(ctx, fmt.Sprintf("complete turn %d of epic %s", seq, epic), func() error {
		if fresh && plan.Outcome == store.PlanOutcomeComplete && len(plan.Actions) == 0 {
			return r.store.CompleteTurnEndingWait(ctx, epic, seq, plan, at)
		}
		return r.store.CompleteTurn(ctx, epic, seq, plan, at)
	})
	if errors.Is(err, store.ErrBadQuestion) {
		return r.failTurn(ctx, epic, seq, err.Error())
	}
	return err
}

// fail fails turn seq of epic with reason. An error the write ends with is logged.
func (r *Runner) fail(ctx context.Context, epic string, seq int64, reason string) {
	if err := r.failTurn(ctx, epic, seq, reason); err != nil {
		r.logger.ErrorContext(ctx, "fail planner turn", "epic", epic, "turn", seq, "err", err)
	}
}

// release frees turn seq of epic with free. An error the write ends with is logged.
func (r *Runner) release(ctx context.Context, epic string, seq int64, free store.TurnFree) {
	if err := r.freeTurn(ctx, epic, seq, free); err != nil {
		r.logger.ErrorContext(ctx, "free planner turn", "epic", epic, "turn", seq, "err", err)
	}
}

// failTurn ends turn seq of epic as failed with reason, retrying the write until it lands.
func (r *Runner) failTurn(ctx context.Context, epic string, seq int64, reason string) error {
	at := r.now()
	return r.retry(ctx, fmt.Sprintf("fail turn %d of epic %s", seq, epic), func() error {
		return r.store.FailTurn(ctx, epic, seq, reason, at)
	})
}

// freeTurn ends turn seq of epic without a return, as free describes, retrying the write until it lands.
func (r *Runner) freeTurn(ctx context.Context, epic string, seq int64, free store.TurnFree) error {
	at := r.now()
	return r.retry(ctx, fmt.Sprintf("free turn %d of epic %s", seq, epic), func() error {
		return r.store.FreeTurn(ctx, epic, seq, free, at)
	})
}

// retry runs op, a store call that settles a turn, until it succeeds or the store answers ErrTurnNotRunning or
// ErrBadQuestion, which no later call changes, and returns that error wrapped with what. Until then each failed call is
// logged and run again after the retry duration with the same arguments. Once ctx has ended, retry calls nothing more and
// returns nil, which leaves the turn running for the next start.
func (r *Runner) retry(ctx context.Context, what string, op func() error) error {
	for ctx.Err() == nil {
		err := op()
		if err == nil {
			return nil
		}
		err = fmt.Errorf("%s: %w", what, err)
		if errors.Is(err, store.ErrTurnNotRunning) || errors.Is(err, store.ErrBadQuestion) {
			return err
		}
		r.logger.ErrorContext(ctx, "retry planner turn write", "err", err)
		fired, stop := r.newTimer(r.retryAfter)
		select {
		case <-ctx.Done():
			stop()
		case <-fired:
		}
	}
	return nil
}

// planOf returns the plan a valid planner return stores.
func planOf(ret Return) store.PlannerTurnResult {
	tasks := make([]store.EpicTaskInput, 0, len(ret.Tasks))
	for _, task := range ret.Tasks {
		tasks = append(tasks, store.EpicTaskInput{
			Writer: task.Writer, WriterReason: task.WriterReason, AdditionalEvidence: task.AdditionalEvidence,
			Title: task.Title, Deliverable: task.Deliverable, Files: task.Files,
			Requirements: task.Requirements, Contributes: task.Contributes, TestChanges: task.TestChanges,
			Gate: task.Gate, Evidence: task.Evidence, Kind: task.Kind, DependsOn: task.DependsOn,
		})
	}
	questions := make([]store.EpicQuestionInput, 0, len(ret.Questions))
	for _, question := range ret.Questions {
		questions = append(questions, questionInputOf(question))
	}
	actions := make([]store.EpicActionInput, 0, len(ret.Actions))
	for _, action := range ret.Actions {
		actions = append(actions, store.EpicActionInput{
			Kind: action.Kind, Node: action.Node, Task: action.Task, Close: action.Close, By: action.By,
			Requirement: action.Requirement, Item: action.Item, Deliverable: action.Deliverable,
			Files: action.Files, Remove: action.Remove, Reviewer: action.Reviewer,
			Split: splitTasksOf(action.Split), Reason: action.Reason, Wait: waitSpecOf(action),
		})
	}
	unresolvable := make([]store.GapDeclaration, 0, len(ret.Unresolvable))
	for _, entry := range ret.Unresolvable {
		unresolvable = append(unresolvable, store.GapDeclaration{
			Gap: entry.Gap, Reason: entry.Reason, Recommended: entry.Recommended,
		})
	}
	calls := make([]store.QuestionCallInput, 0, len(ret.QuestionCalls))
	for _, call := range ret.QuestionCalls {
		calls = append(calls, store.QuestionCallInput{Question: call.Question, Call: call.Call, Reason: call.Reason})
	}
	return store.PlannerTurnResult{
		Decisions: ret.Decisions, Tasks: tasks, Outline: ret.Outline, Questions: questions, Outcome: ret.Outcome,
		Actions: actions, Unresolvable: unresolvable, QuestionCalls: calls,
	}
}

// turnOutline summarizes the proposals, without implying that an action
// already ran. Keep earlier planners' own outlines intact.
func turnOutline(ret Return) string {
	if ret.Outline != "" {
		return ret.Outline
	}
	parts := []string{ret.Outcome}
	for _, task := range ret.Tasks {
		parts = append(parts, task.Title)
	}
	for _, action := range ret.Actions {
		label := action.Kind
		if action.Task != 0 {
			label += fmt.Sprintf(" T%d", action.Task)
		} else if target := cmp.Or(action.Node, action.Reviewer, action.Requirement, action.Close, action.For); target != "" {
			label += " " + target
		}
		parts = append(parts, label)
	}
	for _, question := range ret.Questions {
		parts = append(parts, "ask "+question.Label)
	}
	for _, call := range ret.QuestionCalls {
		parts = append(parts, call.Question+" "+call.Call)
	}
	for _, gap := range ret.Unresolvable {
		parts = append(parts, "unresolvable "+gap.Gap)
	}
	return strings.Join(parts, " · ")
}

// waitSpecOf returns the spec of a wait action, read from its args as ReadWaitSpec reads them with the defaults applied.
// planOf is called on a return that passed the check, which refuses every line ReadWaitSpec gives a wait, so the lines
// are dropped here. Any other kind holds no spec.
func waitSpecOf(action EngineAction) store.WaitSpec {
	if action.Kind != store.ActionWait {
		return store.WaitSpec{}
	}
	spec, _ := store.ReadWaitSpec(action.Args)
	return spec
}

// splitTasksOf returns the store's tasks for the descendants a split action names, in order. It returns nil for none,
// so an action that names no descendants stores the nil list it stored before.
func splitTasksOf(descendants []Descendant) []store.SplitTask {
	if len(descendants) == 0 {
		return nil
	}
	split := make([]store.SplitTask, 0, len(descendants))
	for _, descendant := range descendants {
		split = append(split, store.SplitTask{
			Title:              descendant.Title,
			Deliverable:        descendant.Deliverable,
			Files:              descendant.Files,
			TestChanges:        descendant.TestChanges,
			Claims:             descendant.Claims,
			Contributes:        descendant.Contributes,
			Writer:             descendant.Writer,
			WriterReason:       descendant.WriterReason,
			AdditionalEvidence: descendant.AdditionalEvidence,
			Gate:               descendant.Gate,
			Evidence:           descendant.Evidence,
		})
	}
	return split
}

// questionInputOf returns the store's input for a question of a planner return. A non-empty why is stored as "Catastrophe
// <kind>: <why>", so the owner reads which catastrophe the question names. An empty why stays empty, which the store
// refuses.
func questionInputOf(question Question) store.EpicQuestionInput {
	choices := make([]store.EpicChoice, 0, len(question.Choices))
	for _, choice := range question.Choices {
		choices = append(choices, store.EpicChoice{
			ID: choice.ID, Does: choice.Does, Closes: closesOf(choice.Closes), Waits: choice.Waits,
			Releases: choice.Releases,
		})
	}
	why := question.Why
	if why != "" {
		why = "Catastrophe " + question.Catastrophe + ": " + why
	}
	return store.EpicQuestionInput{
		Label: question.Label, Text: question.Text, Choices: choices, Recommended: question.Recommended,
		Why: why, Confidence: question.Confidence, Replaces: question.Replaces,
	}
}

// returnCheck returns the check a planner step's return runs for epic. waiting reports whether a standing wait holds
// epic, which keeps its park. A return that does not parse is one line. The triggers determine the gaps and task
// parks this turn must answer. The same check enforces the verification selection on launch and readoption.
// Any other return gets the refusals of Check, against the epic's Requirement ids and its tasks, whose tasks a depends_on
// entry may name, and the gates and judges that resolve answers for epic, the writer checks and checkAmendKeeps against the
// epic's Requirements, then those of checkClosureTasks against the epic's phase, then those of checkCloses against the
// epic's phase and the findings of review that the next closure round checks, then that of checkGapCall against gaps,
// the keys of the gaps the turn's gap triggers give it, for a return that leaves them as they are, then those of
// checkQuestionCalls against the epic's questions, so each open question a planner turn asked takes its call. Coverage,
// the spent lines and the park's history are not refusals: the prompt names them. When epic holds a planner-class park,
// a return with no action and no question gets one more line from checkPark, which names the park reason, unless
// waiting: a standing wait keeps the park, so such a return passes. A question park is not checked, since its park
// question answers it. The gate and the judge resolve under the context the check is given, which is its step's loop
// context, so the check holds nothing of the turn's context, the first argument, and a return checked after that turn
// ended is checked under a live context. A Stop or a shutdown ends that context and so the gate and judge lookups, and a
// round whose context ends while the check runs stores no return (see the step loop's judge).
func returnCheck(
	_ context.Context,
	epic store.ChangeRow,
	review store.Review,
	resolve Resolver,
	waiting bool,
	triggers []store.EpicTrigger,
) func(context.Context, json.RawMessage) []string {
	return plannerCheck(epic, review, resolve, waiting, triggers, false)
}

func plannerCheck(
	epic store.ChangeRow, review store.Review, resolve Resolver, waiting bool, triggers []store.EpicTrigger,
	legacy bool,
) func(context.Context, json.RawMessage) []string {
	gaps := givenGaps(triggers)
	woken := wokenTasks(epic.Tasks, triggers)
	requirements := make([]string, 0, len(epic.Requirements))
	for _, requirement := range epic.Requirements {
		requirements = append(requirements, requirement.ID)
	}
	findings := kinds.OpenFindings(review, int64(len(review.Rounds))+1)
	open := make([]string, 0, len(findings))
	for _, finding := range findings {
		open = append(open, finding.ID)
	}
	park := ""
	if !epic.ParkClass.HeldFromPlanner() {
		park = epic.Parked
	}
	return func(ctx context.Context, value json.RawMessage) []string {
		ret, err := Parse(value)
		if err != nil {
			return []string{err.Error()}
		}
		gate := func(name string) error { return resolve.Gate(ctx, epic, name) }
		judge := func(name string) error { return resolve.Judge(ctx, epic, name) }
		refusals := Check(ret, requirements, epic.Tasks, gate, judge)
		refusals = append(refusals, writerRefusals(ret, resolve)...)
		refusals = append(refusals, checkAmendKeeps(ret, epic.Requirements)...)
		refusals = append(refusals, checkClosureTasks(ret, epic.Phase)...)
		refusals = append(refusals, checkCloses(ret, epic.Phase, open)...)
		refusals = append(refusals, checkGapCall(ret, gaps)...)
		refusals = append(refusals, checkQuestionCalls(ret, epic.Questions)...)
		refusals = append(refusals, checkPark(ret, park, waiting)...)
		refusals = append(refusals, checkTaskParks(ret, woken)...)
		refusals = append(refusals, checkSelection(ret, epic)...)
		if len(refusals) != 0 {
			return refusals
		}
		refusals = checkEncodedPlan(value, ret, legacy)
		if !legacy {
			if waiting && len(ret.Actions) == 0 && ret.Outcome == store.PlanOutcomeComplete &&
				(!store.LivePhase(epic.Phase) || epic.Parked != "" || epic.Paused) {
				refusals = append(refusals, "outcome: completing the plan cannot resume a parked, paused or "+
					"non-live Change. Keep the wait or return the action needed to proceed.")
			}
			refusals = append(refusals, checkWaitTargets(ret, epic)...)
		}
		return refusals
	}
}

// checkTaskParks returns the refusals of a return to a turn that a task park's trigger woke: one line for each woken task
// the return does not answer. A wait or a question answers every woken task; otherwise each needs an action that names
// it, of a kind answersTaskPark gives. Each line names the task, its park's class and the first line of its reason.
func checkTaskParks(ret Return, woken []store.ChangeTask) []string {
	if len(ret.Questions) > 0 || slices.ContainsFunc(ret.Actions, func(action EngineAction) bool {
		return action.Kind == store.ActionWait
	}) {
		return nil
	}
	var refusals []string
	for _, task := range woken {
		if slices.ContainsFunc(ret.Actions, func(action EngineAction) bool {
			return action.Task == task.Seq && answersTaskPark(action.Kind)
		}) {
			continue
		}
		first, _, _ := strings.Cut(task.Park.Reason, "\n")
		refusals = append(refusals, fmt.Sprintf(
			"actions: task T%d is parked (%s: %s); return retry_task, fail_task, send_back, change_approach or split "+
				"for T%d, a wait, or a catastrophe question",
			task.Seq, task.Park.Class, first, task.Seq))
	}
	return refusals
}

// answersTaskPark reports whether an action of kind answers the task park of the task it names: retry_task releases the
// park, and fail_task, send_back, change_approach and split move the task on from it.
func answersTaskPark(kind string) bool {
	switch kind {
	case store.ActionRetryTask, store.ActionFailTask, store.ActionSendBack,
		store.ActionChangeApproach, store.ActionSplit:
		return true
	}
	return false
}

// wokenTasks returns the tasks among tasks whose task park's wake trigger is one of triggers: the task parks a planner
// turn that claimed triggers was woken for.
func wokenTasks(tasks []store.ChangeTask, triggers []store.EpicTrigger) []store.ChangeTask {
	var woken []store.ChangeTask
	for _, task := range tasks {
		if task.Park.Parked() && slices.ContainsFunc(triggers, func(trigger store.EpicTrigger) bool {
			return trigger.ID == task.Park.Wake
		}) {
			woken = append(woken, task)
		}
	}
	return woken
}

// heldReads reads the writer guidance, standing wait, task park chains and implementer times for a turn.
func (r *Runner) heldReads(ctx context.Context, epic string, tasks []store.ChangeTask) (Held, error) {
	taskChains, err := r.taskParkChains(ctx, epic, tasks)
	if err != nil {
		return Held{}, err
	}
	wait, waiting, err := r.store.StandingWait(ctx, epic)
	if err != nil {
		return Held{}, fmt.Errorf("read the standing wait of epic %s: %w", epic, err)
	}
	declarations, err := r.store.UnresolvableGaps(ctx, epic)
	if err != nil {
		return Held{}, fmt.Errorf("read previous gap declarations of %s: %w", epic, err)
	}
	implementTimes, err := r.implementTimes(ctx, epic, tasks)
	if err != nil {
		return Held{}, err
	}
	profiles, err := r.resolve.Writers()
	if err != nil {
		return Held{}, fmt.Errorf("read writers for epic %s: %w", epic, err)
	}
	return Held{
		Declarations:   declarations,
		Wait:           wait,
		Waiting:        waiting,
		TaskChains:     taskChains,
		ImplementTimes: implementTimes,
		Writers:        writerLines(profiles),
	}, nil
}

// implementTimes returns the wall time each of tasks spent in its implementer steps, by task number. An implementer
// step is a writing step labeled with the task whose purpose starts `Implement T<n>:`, and its time runs from its
// start to its end. A step that has not ended has no end to count to, so it adds nothing; a task with no implementer
// step has no entry. A store read that fails is returned.
func (r *Runner) implementTimes(
	ctx context.Context, epic string, tasks []store.ChangeTask,
) (map[int64]time.Duration, error) {
	rows, err := r.store.LabelledSteps(ctx, epic, "")
	if err != nil {
		return nil, fmt.Errorf("read the steps of epic %s: %w", epic, err)
	}
	seqs := make(map[string]int64, len(tasks))
	for _, task := range tasks {
		seqs[fmt.Sprintf("T%d", task.Seq)] = task.Seq
	}
	times := make(map[int64]time.Duration, len(tasks))
	for _, row := range rows {
		seq, ok := seqs[row.Task]
		if !ok || row.ReadOnly || row.Ended.IsZero() || !strings.HasPrefix(row.Purpose, "Implement "+row.Task+":") {
			continue
		}
		times[seq] += row.Ended.Sub(row.Started)
	}
	return times, nil
}

// taskParkChains returns the history of each task park among tasks, by task number, as the store reads it for the turn
// being prompted. A task that holds no park has no entry. A read that fails fails the start of the turn's step.
func (r *Runner) taskParkChains(
	ctx context.Context, epic string, tasks []store.ChangeTask,
) (map[int64]store.ParkHistory, error) {
	chains := make(map[int64]store.ParkHistory)
	for _, task := range tasks {
		if !task.Park.Parked() {
			continue
		}
		history, err := r.store.TaskParkHistory(ctx, epic, task.Seq)
		if err != nil {
			return nil, fmt.Errorf("read the park chain of T%d of epic %s: %w", task.Seq, epic, err)
		}
		chains[task.Seq] = history
	}
	return chains, nil
}
