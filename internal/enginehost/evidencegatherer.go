package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// gathererBriefRetry is how long a brief waits before it is delivered again to a gatherer that is busy or running its
// gate.
const gathererBriefRetry = 5 * time.Second

// gathererStartRetry is how long the loop of an epic waits, after its gatherer could not be read or started, before it
// tries again.
const gathererStartRetry = 5 * time.Second

// gathererTask is the Task a gatherer step is labeled with.
const gathererTask = "gatherer"

// gathererEventPrefix heads the PromptID of a brief delivered to a gatherer: the prefix and the brief's run id.
const gathererEventPrefix = "brief:"

// gathererAskPrefix heads the PromptID of a warden's ask delivered to a gatherer: the prefix and the ask's id.
const gathererAskPrefix = "ask:"

// errGatherersClosed is what Ask returns once the Gatherers is closed, when it would keep an ask nothing will take.
var errGatherersClosed = errors.New("evidence gatherers are closed")

// gathererSchema is the schema a gatherer's return follows. Its status is done only: a return that is not done does not
// pass, and the step asks again, so every end of a gatherer that returns goes through its judge and the bar on briefs
// no capture answers. note is what the gatherer started, attached or joined, and the reason it gives for the briefs it
// leaves without a capture, which those briefs end not captured with.
const gathererSchema = `{"type":"object","additionalProperties":false,"required":["status","note"],` +
	`"properties":{` +
	`"status":{"type":"string","enum":["done"],"description":"done, once every brief has a capture or is left"},` +
	`"note":{"type":"string"}}}`

// gathererIDNamespace starts the parts a gatherer's derived step id hashes, so the ids are this package's.
const gathererIDNamespace = "orrery-evidence-gatherer"

// evidenceGathererRole is the role a gatherer step is started as, the stable name its step row stores.
const evidenceGathererRole = "evidence-gatherer"

// gathererIDLen is the number of hex digits of a gatherer's step id, the form StepStart.ID requires.
const gathererIDLen = 32

// GathererStore is the store a gatherer records its steps in, takes its briefs with, and reads the earlier judged runs
// of each brief's item and their captures from. *store.Store satisfies it.
type GathererStore interface {
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	OpenBriefs(ctx context.Context, epic string) ([]store.EvidenceRun, error)
	EpicsWithWaitingBriefs(ctx context.Context) ([]string, error)
	StartEvidenceGatherer(ctx context.Context, epic, step string, at time.Time) (store.EvidenceGatherer, error)
	RecordGathererStartFailure(ctx context.Context, epic, reason string, at time.Time) error
	TakeEvidenceBrief(ctx context.Context, run, step string) error
	EndEvidenceGatherer(
		ctx context.Context, epic, step string, left store.GathererLeft, at time.Time,
	) ([]store.EvidenceRun, error)
	RunningEvidenceGatherer(ctx context.Context, epic string) (store.EvidenceGatherer, bool, error)
	RunningEvidenceGatherers(ctx context.Context) ([]store.EvidenceGatherer, error)
	EvidenceGathererOf(ctx context.Context, step string) (store.EvidenceGatherer, bool, error)
	CapturesAt(ctx context.Context, repository, commit string) ([]store.Capture, error)
	Capture(ctx context.Context, id string) (store.Capture, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	EvidenceRuns(ctx context.Context, epic string) ([]store.EvidenceRun, error)
	BriefHistory(ctx context.Context, run string) (store.BriefHistory, error)
	EpicHost(ctx context.Context, epic string) (string, error)
}

// GatherersConfig configures Gatherers. Store records the gatherers and takes their briefs, Steps starts the gatherer
// steps and subscribes to their ends, and Deliver sends a step its text. Hosts resolves the host each epic is stored on to
// the Host its project file is read through, and a nil Hosts is hostexec.LocalHosts. Controller is the name Hosts gives the
// controller's own host, which the project file of a brief marked after release is read through. Getenv reads the
// environment a step runs under. A nil Now is time.Now, and a nil Logger discards. After returns the channel a wake waits on
// before it reads an epic again, and nil is time.After. NewTimer arms a timer that sends on its channel once, after a
// duration, and returns the timer's stop; a nil NewTimer wraps time.NewTimer. A nil Getenv is os.Getenv. Worktree gives the
// path of the worktree of an epic's repository at a commit, and the func that releases it, as Captures.WorktreeAt does; the
// state argvs of the runners run in it.
type GatherersConfig struct {
	Pools      PoolCommands // the same admission path as evidence captures
	Store      GathererStore
	Steps      EvidenceSteps
	Deliver    func(context.Context, DeliverRequest) error
	Hosts      hostexec.Hosts
	Controller string
	Getenv     func(string) string
	Now        func() time.Time
	Logger     *slog.Logger
	After      func(time.Duration) <-chan time.Time
	NewTimer   func(time.Duration) (<-chan time.Time, func() bool)
	Worktree   func(ctx context.Context, epic, commit string) (string, func(), error)
}

// Gatherers starts the gatherer step of an epic whose briefs wait, watches it, and delivers each brief filed while it
// runs and each warden's ask (see Ask). Each epic with a gatherer to start or watch has one loop under way, which reads
// the epic afresh each round. loops holds the loop of each such epic, by epic, and drives waits for the loops to
// return. asks holds the asks no gatherer has taken yet, by epic.
type Gatherers struct {
	cfg GatherersConfig

	mu     sync.Mutex
	closed bool
	loops  map[string]*gathererLoop
	asks   map[string][]gathererAsk
	drives sync.WaitGroup
}

// gathererAsk is a warden's ask kept for the gatherers of an epic: its id, which makes its PromptID unique, and the
// text a gatherer is told (see askText).
type gathererAsk struct {
	id   string
	text string
}

// gathererLoop is the loop of one epic under way. kick is signaled when a brief is filed or the epic is to be read
// again, and cancel ends the loop.
type gathererLoop struct {
	kick   chan struct{}
	cancel context.CancelFunc
}

// gathererGiven is what a gatherer has been told, in its prompt or as events: the ids of the briefs it was given, and
// the commits whose captures it was shown. A brief delivered at a commit it was shown names the command that lists the
// captures there rather than listing them again.
type gathererGiven struct {
	briefs  map[string]bool
	commits map[string]bool
}

// newGathererGiven returns the gathererGiven of a gatherer told nothing yet.
func newGathererGiven() gathererGiven {
	return gathererGiven{briefs: map[string]bool{}, commits: map[string]bool{}}
}

// signal asks the loop to read its epic again. A signal already pending stands for this one.
func (l *gathererLoop) signal() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// NewGatherers returns a Gatherers for cfg.
func NewGatherers(cfg GatherersConfig) *Gatherers {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Hosts == nil {
		cfg.Hosts = hostexec.LocalHosts()
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.NewTimer == nil {
		cfg.NewTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	return &Gatherers{cfg: cfg, loops: map[string]*gathererLoop{}, asks: map[string][]gathererAsk{}}
}

// Wake starts a gatherer for epic when the epic holds briefs that wait and no gatherer is running for it, and delivers
// each brief that waits to the gatherer running for it. The work runs in the background of the epic's loop, and Wake
// returns at once. Wakes after Close do nothing.
func (g *Gatherers) Wake(ctx context.Context, epic string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.wakeLocked(ctx, epic)
}

// wakeLocked is Wake for an open Gatherers, with g.mu held: it signals the loop of epic, or starts one.
func (g *Gatherers) wakeLocked(ctx context.Context, epic string) {
	if loop, ok := g.loops[epic]; ok {
		loop.signal()
		return
	}
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	loop := &gathererLoop{kick: make(chan struct{}, 1), cancel: cancel}
	loop.signal()
	g.loops[epic] = loop
	g.drives.Go(func() { g.gather(loopCtx, epic, loop) })
}

// Resume takes up the gatherers the store holds as running after a restart, each under its step, and wakes the epics
// whose briefs wait, so each starts a gatherer. It returns an error when the store cannot be read; the gatherers it
// wakes report their own failures.
func (g *Gatherers) Resume(ctx context.Context) error {
	running, err := g.cfg.Store.RunningEvidenceGatherers(ctx)
	if err != nil {
		return fmt.Errorf("resume gatherers: %w", err)
	}
	waiting, err := g.cfg.Store.EpicsWithWaitingBriefs(ctx)
	if err != nil {
		return fmt.Errorf("resume gatherers: %w", err)
	}
	// The loops a restart wakes wait for their hosts as they do outside the start, so they run on ctx left of
	// the start mark (see startctx.Leave). The reads above stay on ctx.
	loops := startctx.Leave(ctx)
	for _, gatherer := range running {
		g.Wake(loops, gatherer.Epic)
	}
	for _, epic := range waiting {
		g.Wake(loops, epic)
	}
	return nil
}

// Close ends the loops under way and waits for each to return. A gatherer's step keeps running, and a restart's Resume
// takes it up again, so Close records no end. Wakes after Close do nothing.
func (g *Gatherers) Close() {
	g.mu.Lock()
	g.closed = true
	for _, loop := range g.loops {
		loop.cancel()
	}
	g.mu.Unlock()
	g.drives.Wait()
}

// gather runs the loop of epic until it has no gatherer to watch and no brief to start one for, or ctx ends. Each round
// takes up the kicks signaled before it, then serves the epic.
func (g *Gatherers) gather(ctx context.Context, epic string, loop *gathererLoop) {
	for {
		select {
		case <-loop.kick:
		default:
		}
		g.serve(ctx, epic, loop)
		if !g.leave(ctx, epic, loop) {
			return
		}
	}
}

// leave reports whether the loop of epic reads the epic again, since a brief was filed while it served. Otherwise it
// removes the loop and cancels it, so the next Wake starts another.
func (g *Gatherers) leave(ctx context.Context, epic string, loop *gathererLoop) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ctx.Err() == nil && len(loop.kick) > 0 {
		return true
	}
	delete(g.loops, epic)
	loop.cancel()
	return false
}

// serve takes up the running gatherer of epic, or starts one when briefs wait for it, and watches it until it ends or
// ctx ends (see takeUp). A read or start that fails is tried again after gathererStartRetry, on the loop's timer, or at
// once when the loop is kicked, until it succeeds or ctx ends, so the briefs that wait are never left with no loop to
// take them (see awaitStartRetry).
func (g *Gatherers) serve(ctx context.Context, epic string, loop *gathererLoop) {
	for {
		gatherer, given, running, err := g.takeUp(ctx, epic)
		if err == nil {
			if running {
				g.watch(ctx, epic, loop, gatherer, given)
			}
			return
		}
		if !g.awaitStartRetry(ctx, loop) {
			return
		}
	}
}

// takeUp returns the running gatherer of epic, or the one it starts when briefs wait for it (see start), what the
// prompt of one it started told it, and whether a gatherer runs. A gatherer already running, as one a restart takes up,
// counts as told nothing, so each brief it holds is delivered to it again with the captures at its commit. A read or
// start that fails is logged and returned, and a failed start is recorded for the stall check (see
// recordStartFailure).
func (g *Gatherers) takeUp(ctx context.Context, epic string) (store.EvidenceGatherer, gathererGiven, bool, error) {
	gatherer, running, err := g.cfg.Store.RunningEvidenceGatherer(ctx, epic)
	if err != nil {
		g.logFailure(ctx, err, "read running gatherer", "epic", epic)
		return store.EvidenceGatherer{}, gathererGiven{}, false,
			fmt.Errorf("running gatherer of epic %s: %w", epic, err)
	}
	if running {
		return gatherer, newGathererGiven(), true, nil
	}
	gatherer, given, running, err := g.start(ctx, epic)
	if err != nil {
		g.logFailure(ctx, err, "start evidence gatherer", "epic", epic)
		g.recordStartFailure(ctx, epic, err)
	}
	return gatherer, given, running, err
}

// recordStartFailure records that the start of epic's gatherer failed with err, now, so the stall check reads each brief
// that waits from before it, while no gatherer runs, as one nothing works on (store.Store.RecordGathererStartFailure).
// A start that a shutdown cut short is not a failure and is not recorded, and a write that fails is logged.
func (g *Gatherers) recordStartFailure(ctx context.Context, epic string, err error) {
	if ctx.Err() != nil {
		return
	}
	if recordErr := g.cfg.Store.RecordGathererStartFailure(ctx, epic, err.Error(), g.cfg.Now()); recordErr != nil {
		g.logFailure(ctx, recordErr, "record failed gatherer start", "epic", epic)
	}
}

// awaitStartRetry waits gathererStartRetry on the loop's timer before a failed read or start of a gatherer is tried
// again. A kick of the loop, which a brief filed or settled, an ask or a wake sends, tries again at once. It reports
// false when ctx ends first.
func (g *Gatherers) awaitStartRetry(ctx context.Context, loop *gathererLoop) bool {
	ticks, stop := g.cfg.NewTimer(gathererStartRetry)
	defer stop()
	select {
	case <-ctx.Done():
		return false
	case <-loop.kick:
		return true
	case <-ticks:
		return true
	}
}

// logFailure logs err, with doing naming what the gatherer was doing, unless ctx has ended: a read or start that a shutdown
// cut short is not a failure.
func (g *Gatherers) logFailure(ctx context.Context, err error, doing string, attrs ...any) {
	if ctx.Err() != nil {
		return
	}
	g.cfg.Logger.ErrorContext(ctx, "evidence gatherer failed", append(attrs, "doing", doing, "err", err)...)
}

// start starts a gatherer for epic when briefs wait for one or an ask is kept for one, once the epic is not paused. It
// returns the gatherer it recorded, what its prompt told it, the briefs it holds and the commits whose captures it
// lists, and whether it started one. None starts when no brief waits and no ask is kept. The asks its prompt holds are
// dropped once its step starts.
func (g *Gatherers) start(ctx context.Context, epic string) (store.EvidenceGatherer, gathererGiven, bool, error) {
	row, err := g.awaitResume(ctx, epic)
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false, err
	}
	open, err := g.cfg.Store.OpenBriefs(ctx, epic)
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false, fmt.Errorf("open briefs of epic %s: %w", epic, err)
	}
	asks := g.pendingAsks(epic)
	if !startable(open, asks) {
		return store.EvidenceGatherer{}, gathererGiven{}, false, nil
	}
	id, err := g.nextGathererStep(ctx, epic)
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false, err
	}
	role, err := roles.GetOr(g.cfg.Getenv, "evidence", "planner")
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false, fmt.Errorf("role of the evidence gatherer: %w", err)
	}
	prompt, err := g.prompt(ctx, row, open, asks)
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false, err
	}
	revision := row.StoredBase
	if revision == "" {
		revision = row.Base
	}
	step, err := g.cfg.Steps.Start(ctx, StepStart{
		ID: id, Agent: role.Name, Prompt: prompt, Schema: gathererSchema, Workspace: row.Repository, Revision: revision,
		ReadOnly: true, Epic: epic, Task: gathererTask, Role: evidenceGathererRole,
	})
	if errors.Is(err, ErrStepExists) {
		// A previous start stored this step under its id and did not record it, so it is adopted.
		step, err = id, nil
	}
	if err != nil && step == "" {
		return store.EvidenceGatherer{}, gathererGiven{}, false, fmt.Errorf("start gatherer of epic %s: %w", epic, err)
	}
	g.dropAsks(epic, asks...)
	if err != nil {
		// The step started and then failed, so it ends, and its end is recorded below as any end is.
		g.cfg.Logger.WarnContext(ctx, "evidence gatherer started with an error", "epic", epic, "step", step, "err", err)
	}
	gatherer, err := g.cfg.Store.StartEvidenceGatherer(ctx, epic, step, g.cfg.Now())
	if err != nil {
		return store.EvidenceGatherer{}, gathererGiven{}, false,
			fmt.Errorf("record gatherer %s of epic %s: %w", step, epic, err)
	}
	given := newGathererGiven()
	for _, run := range open {
		given.briefs[run.ID] = true
		given.commits[run.Revision] = true
	}
	return gatherer, given, true, nil
}

// nextGathererStep returns the step id of epic's next gatherer. Gatherers are numbered from 1 in the order they start,
// and each one's step id is derived from its number, so the next number is the first whose derived id no recorded
// gatherer holds. A step a previous start stored under that id and did not record is the one start adopts.
func (g *Gatherers) nextGathererStep(ctx context.Context, epic string) (string, error) {
	for seq := int64(1); ; seq++ {
		id := gathererStepID(epic, seq)
		_, recorded, err := g.cfg.Store.EvidenceGathererOf(ctx, id)
		if err != nil {
			return "", fmt.Errorf("read gatherer %d of epic %s: %w", seq, epic, err)
		}
		if !recorded {
			return id, nil
		}
	}
}

// gathererStepID returns the step id of gatherer number seq of epic: 32 hex digits, derived from the epic and the
// number.
func gathererStepID(epic string, seq int64) string {
	sum := sha256.Sum256([]byte(strings.Join(
		[]string{gathererIDNamespace, epic, strconv.FormatInt(seq, 10)}, "\x00",
	)))
	return hex.EncodeToString(sum[:])[:gathererIDLen]
}

// awaitResume returns epic's row once the epic is not paused. While it is paused, it reads the epic again each
// evidencePauseRecheck, as a judge's awaitResume does, so a gatherer starts once the epic is resumed. It returns an
// error when the epic cannot be read, or when ctx ends first.
func (g *Gatherers) awaitResume(ctx context.Context, epic string) (store.ChangeRow, error) {
	for {
		row, err := g.cfg.Store.Epic(ctx, epic)
		if err != nil {
			return store.ChangeRow{}, fmt.Errorf("epic %s: %w", epic, err)
		}
		if !row.Paused {
			return row, nil
		}
		select {
		case <-ctx.Done():
			return store.ChangeRow{}, fmt.Errorf("wait for epic %s to resume: %w", epic, ctx.Err())
		case <-g.cfg.After(evidencePauseRecheck):
		}
	}
}

// watch follows gatherer until it ends or ctx ends. given is what its prompt told it: the briefs it holds are not
// delivered again, and the commits whose captures it lists are not listed again. Every other brief the gatherer holds,
// and every brief that waits, is delivered to it as an event, and a delivery refused as busy is tried again each
// gathererBriefRetry. The end of the gatherer is recorded when its step ends, with the briefs it was given (see
// recordEnd), and the loop then reads the epic again, so a gatherer starts for the briefs the end left waiting. A
// gatherer whose step has no row will never end, so its end is recorded at once as failed, with no progress, and its
// briefs are settled as any end that made no progress is.
func (g *Gatherers) watch(
	ctx context.Context, epic string, loop *gathererLoop, gatherer store.EvidenceGatherer, given gathererGiven,
) {
	sub, err := g.subscribe(ctx, gatherer.Step)
	if errors.Is(err, store.ErrNoStep) {
		g.recordEnd(ctx, epic, gatherer.Step, store.StepRow{
			ID: gatherer.Step, End: stepLoopEndFailed, Reason: "its step is not stored",
		}, given.briefs)
		loop.signal()
		return
	}
	if err != nil {
		g.logFailure(ctx, err, "watch evidence gatherer", "epic", epic, "step", gatherer.Step)
		return
	}
	defer sub.Close()
	var (
		retry <-chan time.Time
		stop  func() bool
	)
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	busy := g.deliver(ctx, epic, gatherer.Step, given)
	if busy {
		retry, stop = g.cfg.NewTimer(gathererBriefRetry)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Ready():
			if row, ok := judgeEndRow(sub.Take()); ok {
				g.recordEnd(ctx, epic, gatherer.Step, row, given.briefs)
				loop.signal()
				return
			}
		case <-loop.kick:
		case <-retry:
			retry, stop = nil, nil
		}
		if g.deliver(ctx, epic, gatherer.Step, given) && retry == nil {
			retry, stop = g.cfg.NewTimer(gathererBriefRetry)
		}
	}
}

// subscribe subscribes to the end of step. A Subscribe that fails is logged and tried again each
// evidenceSubscribeRetry, until ctx ends. A step with no row is returned as the error it is, since nothing will end it.
func (g *Gatherers) subscribe(ctx context.Context, step string) (*StepSubscription, error) {
	for {
		sub, err := g.cfg.Steps.Subscribe(ctx, []string{step})
		if err == nil {
			return sub, nil
		}
		if errors.Is(err, store.ErrNoStep) {
			return nil, fmt.Errorf("subscribe to gatherer step %s: %w", step, err)
		}
		g.logFailure(ctx, err, "subscribe to gatherer step", "step", step)
		ticks, stopTimer := g.cfg.NewTimer(evidenceSubscribeRetry)
		select {
		case <-ctx.Done():
			stopTimer()
			return nil, fmt.Errorf("subscribe to gatherer step %s: %w", step, ctx.Err())
		case <-ticks:
		}
	}
}

// deliver delivers to step each ask of epic that is kept, as an event whose PromptID is the ask's, and each brief it
// holds that given does not hold, as an event whose PromptID is the brief's, with the captures at its commit only when
// given's commits do not hold that commit (briefText). A brief delivered is added to given's briefs and its commit to
// given's commits, and an ask delivered is dropped. It reports whether a delivery was refused as busy, so the caller
// tries again. It returns false when step has ended, since its end is recorded by the watch.
func (g *Gatherers) deliver(ctx context.Context, epic, step string, given gathererGiven) bool {
	open, err := g.cfg.Store.OpenBriefs(ctx, epic)
	if err != nil {
		g.logFailure(ctx, err, "read briefs of gatherer", "epic", epic, "step", step)
		return false
	}
	row, err := g.cfg.Store.Epic(ctx, epic)
	if err != nil {
		g.logFailure(ctx, err, "read epic of gatherer", "epic", epic, "step", step)
		return false
	}
	busy, ended := g.deliverAsks(ctx, epic, step)
	if ended {
		return false
	}
	for _, run := range open {
		if given.briefs[run.ID] {
			continue
		}
		if run.State == store.RunWaiting {
			err = g.cfg.Store.TakeEvidenceBrief(ctx, run.ID, step)
			if errors.Is(err, store.ErrEvidenceState) {
				continue
			}
			if err != nil {
				g.logFailure(ctx, err, "take brief for gatherer", "run", run.ID, "step", step)
				continue
			}
			run.Gatherer = step
		}
		if run.Gatherer != step {
			continue
		}
		var text string
		text, err = g.briefText(ctx, row, run, given.commits)
		if err != nil {
			g.logFailure(ctx, err, "read brief for gatherer", "run", run.ID, "step", step)
			continue
		}
		err = g.cfg.Deliver(ctx, DeliverRequest{ID: step, Text: text, PromptID: gathererEventPrefix + run.ID})
		switch {
		case err == nil:
			given.briefs[run.ID] = true
			given.commits[run.Revision] = true
		case errors.Is(err, ErrSessionBusy), errors.Is(err, ErrStepGating):
			busy = true
		case errors.Is(err, ErrStepNotRunning), errors.Is(err, store.ErrNoStep):
			return false
		default:
			g.logFailure(ctx, err, "deliver brief to gatherer", "run", run.ID, "step", step)
		}
	}
	return busy
}

// recordEnd records that step, the gatherer of epic, ended as row says, having been given the briefs given holds, and
// settles the briefs it still holds with no running capture as gathererLeft reads row (see store.GathererLeft). A write
// the store refuses is tried again until it lands or ctx ends, and a gatherer left unrecorded at close is watched again
// by a restart's Resume.
func (g *Gatherers) recordEnd(ctx context.Context, epic, step string, row store.StepRow, given map[string]bool) {
	left := gathererLeft(row)
	for id := range given {
		left.Given = append(left.Given, id)
	}
	slices.Sort(left.Given)
	err := retryStore(ctx, g.cfg.After, g.cfg.Logger, "evidence gatherer end", []any{"epic", epic, "step", step},
		func(storeCtx context.Context) error {
			_, endErr := g.cfg.Store.EndEvidenceGatherer(storeCtx, epic, step, left, g.cfg.Now())
			if endErr != nil {
				return fmt.Errorf("end gatherer %s of epic %s: %w", step, epic, endErr)
			}
			return nil
		})
	if err != nil {
		g.cfg.Logger.ErrorContext(ctx, "evidence gatherer end unstored at close, left for a restart",
			"epic", epic, "step", step, "err", err)
	}
}

// gathererLeft returns how row, the end of a gatherer's step, ended, as store.GathererLeft holds it: whether the step
// was restarted, which was not the gatherer's doing, how it ended as a reason names it (gathererEndText), and the note
// of the last return it kept (gathererNote). The briefs it was given are added by recordEnd.
func gathererLeft(row store.StepRow) store.GathererLeft {
	return store.GathererLeft{
		Restarted: row.End == stepRestartedEnd, Ending: gathererEndText(row), Note: gathererNote(row),
	}
}

// gathererNote returns the note of the last return a gatherer's step kept, its last report, whatever the step's end: a
// done return's, the return a judge found unmet when it ended goal_unmet, or the return it kept before it failed. It is
// "" when the step kept no return or the return gave no note.
func gathererNote(row store.StepRow) string {
	var ret struct {
		Note string `json:"note"`
	}
	if json.Unmarshal([]byte(row.Result), &ret) != nil {
		return ""
	}
	return ret.Note
}

// GathererBarStore is the store a gatherer's judge bar reads: the briefs a gatherer step holds that no capture in
// flight answers. *store.Store satisfies it.
type GathererBarStore interface {
	UnservedBriefsOf(ctx context.Context, step string) ([]store.EvidenceRun, error)
}

// GathererJudgeBar returns the StepsConfig.JudgeBar of the gatherers, which reads st. A step labeled with the
// gatherer's task is barred from a met verdict while it holds a brief that no capture in flight answers and that it has
// not left (store.Store.UnservedBriefsOf), and its judge's reason names each such brief (gathererBarLines). Any other
// step has no bar. It reads the store at each judged return, so a gatherer re-adopted after a restart is barred as a
// started one is.
func GathererJudgeBar(st GathererBarStore) func(ctx context.Context, step, task string) ([]string, error) {
	return func(ctx context.Context, step, task string) ([]string, error) {
		if task != gathererTask {
			return nil, nil
		}
		runs, err := st.UnservedBriefsOf(ctx, step)
		if err != nil {
			return nil, fmt.Errorf("unserved briefs of gatherer %s: %w", step, err)
		}
		return gathererBarLines(runs), nil
	}
}

// GathererNotesStore is the store a gatherer's judge notes read: the running captures, with the hosts and briefs they
// name (see captureHosts and briefAnswers). *store.Store satisfies it.
type GathererNotesStore interface {
	captureLineStore
	RunningCaptures(ctx context.Context) ([]store.Capture, error)
}

// GathererJudgeNotes returns the StepsConfig.JudgeNotes of the gatherers, which reads st. A step labeled with the
// gatherer's task is told, at each judged return, the state of each running capture that answers a brief it holds (see
// gathererNoteLines). Any other step gets none. The states are read from every running capture, so a capture queued
// behind another for its worktree is told which one it waits behind.
func GathererJudgeNotes(st GathererNotesStore) func(ctx context.Context, step, task string) ([]string, error) {
	return func(ctx context.Context, step, task string) ([]string, error) {
		if task != gathererTask {
			return nil, nil
		}
		captures, err := st.RunningCaptures(ctx)
		if err != nil {
			return nil, fmt.Errorf("running captures of gatherer %s: %w", step, err)
		}
		hosts, err := captureHosts(ctx, st, captures)
		if err != nil {
			return nil, fmt.Errorf("hosts of running captures of gatherer %s: %w", step, err)
		}
		return gathererNoteLines(ctx, st, step, captures, captureStates(captures, hosts))
	}
}

// gathererNoteLines returns one line for each brief step holds that one of captures answers, in the order of captures
// and of the briefs each names. The line gives the brief with its item, phase and commit, then the capture that answers
// it and that capture's state, which is states[i] for captures[i] (see captureStates). A running capture answers a
// brief alone, since a brief joins no capture while another answers it, so each brief has one line.
func gathererNoteLines(
	ctx context.Context, st captureLineStore, step string, captures []store.Capture, states []string,
) ([]string, error) {
	var lines []string
	for i, capture := range captures {
		for _, id := range capture.Briefs {
			run, err := st.EvidenceRun(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("brief %s of capture %s: %w", id, capture.ID, err)
			}
			if run.Gatherer != step {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %s: item %s, phase %s, commit %s; capture %s is %s",
				run.ID, run.Item, run.Phase, run.Revision, capture.ID, states[i]))
		}
	}
	return lines, nil
}

// gathererBarLines returns the lines of a gatherer's judge bar for runs, the briefs it holds that no capture in flight
// answers: a line that says what each lacks and what serves it, then one line for each brief with its id, item, phase,
// commit, capture argv and conclusion. None gives no lines.
func gathererBarLines(runs []store.EvidenceRun) []string {
	if len(runs) == 0 {
		return nil
	}
	lines := []string{
		"These briefs you hold have no capture: none you started, attached or joined for them is queued, running or " +
			"waiting to be settled, and you did not leave them. Start, attach or join a capture for each, or " +
			"leave it with evidence_leave (the MCP tool, or `orrery tool evidence_leave` with its JSON on stdin) and a " +
			"reason, then return again:",
	}
	for _, run := range runs {
		lines = append(lines, fmt.Sprintf("  %s: item %s, phase %s, commit %s, capture argv %s; conclusion: %s",
			run.ID, run.Item, run.Phase, run.Revision, argvText(run.Spec.Capture), run.Spec.Conclusion))
	}
	return lines
}

// gathererEndText returns how row's step ended, as a reason names it: its end, then its reason after ": " when it has
// one.
func gathererEndText(row store.StepRow) string {
	if row.Reason == "" {
		return row.End
	}
	return row.End + ": " + row.Reason
}

// briefText returns the text a gatherer is told of run when it is delivered as an event: the lines briefLines gives for
// run alone, with the judged runs of the epic of row and shown, the commits whose captures the gatherer was already
// shown, then the runners the project names at the epic's base, with their states.
func (g *Gatherers) briefText(
	ctx context.Context, row store.ChangeRow, run store.EvidenceRun, shown map[string]bool,
) (string, error) {
	judged, err := g.judgedRuns(ctx, row.ID)
	if err != nil {
		return "", err
	}
	lines, err := g.briefLines(ctx, row, []store.EvidenceRun{run}, judged, shown)
	if err != nil {
		return "", err
	}
	if FleetRuled(g.cfg.Pools) {
		return strings.Join(lines, "\n") + "\n\n" + fleetPlacement, nil
	}
	field, err := recordHost(run.Spec.AfterRelease, g.cfg.Controller)
	if err != nil {
		return "", err
	}
	runners, states, err := g.runnersAt(ctx, row, field)
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n") + "\n\n" + strings.Join(runnerLines(runners, states), "\n"), nil
}

// runnersAt returns the runners the project of row names at its base, read on the host a record whose Host is field runs on
// (see recordName), and the state each runner that names a state argv gives (see runnerStates). The state argvs run in the
// epic's worktree, which is on the host the epic is stored on, so they run there.
func (g *Gatherers) runnersAt(
	ctx context.Context, row store.ChangeRow, field string,
) ([]ProjectRunner, map[string]string, error) {
	_, host, err := hostOfRecord(ctx, g.cfg.Store, g.cfg.Hosts, row.ID, field)
	if err != nil {
		return nil, nil, err
	}
	runners, err := ReadProjectRunners(ctx, host, row.Repository, row.Base)
	if err != nil {
		return nil, nil, fmt.Errorf("runners of epic %s: %w", row.ID, err)
	}
	epicHost, err := hostOfEpic(ctx, g.cfg.Store, g.cfg.Hosts, row.ID)
	if err != nil {
		return nil, nil, err
	}
	return runners, g.runnerStates(ctx, epicHost, row, runners), nil
}

// briefLines returns the lines that tell a gatherer of runs, its briefs in the repository of row. For each commit
// runs are at, in the order of the first brief at it, come the line `Commit <sha>:`, the captures at it
// (commitCaptureLines), listed once however many briefs are at it, or, when shown holds the commit, the command that
// lists them, then the block of each brief at it (briefBlock), indented under it, and an empty line. Then come the earlier judged runs of
// each item of runs, among judged, once per item however many briefs are of it (judgedRunLines).
func (g *Gatherers) briefLines(
	ctx context.Context, row store.ChangeRow, runs, judged []store.EvidenceRun, shown map[string]bool,
) ([]string, error) {
	var commits, items []string
	byCommit := map[string][]store.EvidenceRun{}
	given := map[string]bool{}
	for _, run := range runs {
		if _, ok := byCommit[run.Revision]; !ok {
			commits = append(commits, run.Revision)
		}
		byCommit[run.Revision] = append(byCommit[run.Revision], run)
		if !slices.Contains(items, run.Item) {
			items = append(items, run.Item)
		}
		given[run.ID] = true
	}
	var lines []string
	for _, commit := range commits {
		captures, err := g.commitCaptureLines(ctx, row, commit, shown[commit])
		if err != nil {
			return nil, err
		}
		lines = append(append(lines, "Commit "+commit+":"), captures...)
		for _, run := range byCommit[commit] {
			history, historyErr := g.cfg.Store.BriefHistory(ctx, run.ID)
			if historyErr != nil {
				return nil, fmt.Errorf("history of brief %s: %w", run.ID, historyErr)
			}
			lines = append(lines, indentLines(briefBlock(run, history))...)
		}
		lines = append(lines, "")
	}
	earlier, err := g.judgedRunLines(ctx, items, judged, given)
	if err != nil {
		return nil, err
	}
	return append(lines, earlier...), nil
}

// commitCaptureLines returns the lines that tell a gatherer of the captures at commit in the repository of row, from
// every epic. When shown, the gatherer was already shown them, and the line names the command that lists them as they
// are now. Otherwise a heading line comes first, then each line renderCaptureLines gives, oldest first, or a line that
// there is none.
func (g *Gatherers) commitCaptureLines(
	ctx context.Context, row store.ChangeRow, commit string, shown bool,
) ([]string, error) {
	if shown {
		return []string{"  captures at " + commit + ": listed earlier in this conversation; " +
			"evidence_captures {\"commit\":\"" + commit + "\"} lists them as they are now"}, nil
	}
	captures, err := g.cfg.Store.CapturesAt(ctx, row.Repository, commit)
	if err != nil {
		return nil, fmt.Errorf("captures at %s: %w", commit, err)
	}
	rendered, err := renderCaptureLines(ctx, g.cfg.Store, captures)
	if err != nil {
		return nil, err
	}
	lines := []string{"  captures at " + commit + ", oldest first:"}
	if len(rendered) == 0 {
		lines = append(lines, "    none")
	}
	for _, capture := range rendered {
		lines = append(lines, "    "+capture)
	}
	return lines, nil
}

// indentLines returns lines each indented two spaces further, the later lines of a line that holds several included.
func indentLines(lines []string) []string {
	indented := make([]string, len(lines))
	for i, line := range lines {
		indented[i] = "  " + strings.ReplaceAll(line, "\n", "\n  ")
	}
	return indented
}

// judgedRunLines returns the lines that tell a gatherer of the earlier judged runs of each of items: a heading line,
// then each item, then each of its runs among judged that given does not hold, oldest first (earlierJudged), with its
// id, revision, phase, the argv its capture ran (its brief's capture argv when it names no capture), exit, verdict and
// judge reason, or a line that there is none. A judge reason's later lines are indented under its run's line.
func (g *Gatherers) judgedRunLines(
	ctx context.Context, items []string, judged []store.EvidenceRun, given map[string]bool,
) ([]string, error) {
	lines := []string{"Earlier judged runs of each item, oldest first:"}
	for _, item := range items {
		earlier, err := g.earlierJudged(ctx, judged, item, given)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "  "+item+":")
		if len(earlier) == 0 {
			lines = append(lines, "    none")
		}
		for _, prior := range earlier {
			argv := "argv " + argvText(prior.argv)
			if !prior.captured {
				argv = "no capture, brief argv " + argvText(prior.argv)
			}
			lines = append(lines, fmt.Sprintf(
				"    %s at %s, phase %s: %s, exit %d, verdict %s: %s",
				prior.run.ID, prior.run.Revision, prior.run.Phase, argv, prior.run.Exit, prior.run.Verdict,
				strings.ReplaceAll(prior.run.JudgeReason, "\n", "\n      "),
			))
		}
	}
	return lines, nil
}

// judgedRun is an earlier judged run of a brief's item, as the brief's block lists it: the run, and the argv its
// capture ran. captured is false when the run names no capture, and argv is then its brief's capture argv.
type judgedRun struct {
	run      store.EvidenceRun
	argv     []string
	captured bool
}

// judgedRuns returns the runs of epic that a judge gave a verdict, holds, fails or undetermined, in the order
// EvidenceRuns gives them: by created, then id.
func (g *Gatherers) judgedRuns(ctx context.Context, epic string) ([]store.EvidenceRun, error) {
	runs, err := g.cfg.Store.EvidenceRuns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("evidence runs of epic %s: %w", epic, err)
	}
	return slices.DeleteFunc(runs, func(run store.EvidenceRun) bool { return run.Verdict == "" }), nil
}

// earlierJudged returns the runs of judged that are of item, in any phase, other than the briefs given holds: every one
// of them, oldest first, each with the argv of the capture it names, which it reads from the store.
func (g *Gatherers) earlierJudged(
	ctx context.Context, judged []store.EvidenceRun, item string, given map[string]bool,
) ([]judgedRun, error) {
	var same []store.EvidenceRun
	for _, prior := range judged {
		if prior.Item == item && !given[prior.ID] {
			same = append(same, prior)
		}
	}
	earlier := make([]judgedRun, 0, len(same))
	for _, prior := range same {
		if prior.Capture == "" {
			earlier = append(earlier, judgedRun{run: prior, argv: prior.Spec.Capture})
			continue
		}
		capture, err := g.cfg.Store.Capture(ctx, prior.Capture)
		if err != nil {
			return nil, fmt.Errorf("capture of evidence run %s: %w", prior.ID, err)
		}
		earlier = append(earlier, judgedRun{run: prior, argv: capture.Argv, captured: true})
	}
	return earlier, nil
}

// prompt returns the prompt of the gatherer of the epic row describes, which holds the briefs of open, grouped by
// commit as briefLines gives them, the warden's asks, and the runners the project names at the epic's base, with their
// states (see runnersAt).
func (g *Gatherers) prompt(
	ctx context.Context, row store.ChangeRow, open []store.EvidenceRun, asks []gathererAsk,
) (string, error) {
	judged, err := g.judgedRuns(ctx, row.ID)
	if err != nil {
		return "", err
	}
	briefs, err := g.briefLines(ctx, row, open, judged, nil)
	if err != nil {
		return "", err
	}
	texts := make([]string, 0, len(asks))
	for _, ask := range asks {
		texts = append(texts, ask.text)
	}
	if FleetRuled(g.cfg.Pools) {
		return capturePrompt(row.ID, nil, briefs, texts...), nil
	}
	runners, states, err := g.runnersAt(ctx, row, "")
	if err != nil {
		return "", err
	}
	return gathererPrompt(row.ID, runners, states, briefs, texts...), nil
}

// briefBlock returns the lines that tell a gatherer of run: its run id, item, phase, commit, capture argv, limit,
// artifacts and conclusion, then the history of the brief (see briefHistoryLines).
func briefBlock(run store.EvidenceRun, history store.BriefHistory) []string {
	return slices.Concat([]string{
		"Brief " + run.ID + ":",
		"  item: " + run.Item,
		"  phase: " + run.Phase,
		"  commit: " + run.Revision,
		"  capture argv: " + argvText(run.Spec.Capture),
		fmt.Sprintf("  limit: %d seconds", run.Spec.Limit),
		"  artifacts: " + listOrNone(run.Spec.Artifacts),
		"  conclusion: " + run.Spec.Conclusion,
	}, briefHistoryLines(history))
}

// briefHistoryLines returns the lines that tell of a brief's history: the earlier gatherers that held it, each with how
// it ended, oldest first, then the captures of it that captured nothing, each with its reason. A list with nothing in it
// is a line that there is none.
func briefHistoryLines(history store.BriefHistory) []string {
	lines := []string{"  earlier gatherers that held it, oldest first:"}
	if len(history.Gatherers) == 0 {
		lines = append(lines, "    none")
	}
	for _, gatherer := range history.Gatherers {
		lines = append(lines, fmt.Sprintf(
			"    %s ended: %s", gatherer.Step, strings.ReplaceAll(gatherer.EndReason, "\n", "\n      "),
		))
	}
	lines = append(lines, "  earlier captures of it that captured nothing, oldest first:")
	if len(history.Captures) == 0 {
		lines = append(lines, "    none")
	}
	for _, capture := range history.Captures {
		lines = append(lines, fmt.Sprintf(
			"    %s by %s, argv %s: %s",
			capture.ID, capture.Step, argvText(capture.Argv), strings.ReplaceAll(capture.NotCaptured, "\n", "\n      "),
		))
	}
	return lines
}

// gathererPrompt returns the prompt of the gatherer of epic. It says what the gatherer is for, lists the runners a
// capture can run under, with local first and each runner's state (see runnerLines), names the evidence tools that
// capture, list, attach, leave and get evidence, each reached as the MCP tool of its name or as `orrery tool NAME` with
// its JSON arguments on stdin, and says that a capture reaches its briefs when it ends, so the gatherer does not wait
// for it. It states the rules it gathers by: what a command costs, how captures are shared, that a command an earlier
// judged run showed to run no test, or not the tests its conclusion names, is changed rather than run again, and that a
// brief no command can show is left with evidence_leave and a reason that names its item's evidence as needing
// amending. briefs are the lines of the briefs, grouped by commit, as briefLines gives them. asks are the warden's
// messages, each as askText gives it, which the prompt holds after the briefs; with none, the prompt holds no such
// section. states holds the state of each runner that names a state argv, by runner name.
func gathererPrompt(
	epic string, runners []ProjectRunner, states map[string]string, briefs []string, asks ...string,
) string {
	return capturePrompt(epic, runnerLines(runners, states), briefs, asks...)
}

const fleetPlacement = "Warden alone places work. Choose the evidence and estimate its cost; do not select a runner or machine."

func capturePrompt(epic string, legacy, briefs []string, asks ...string) string {
	lines := make([]string, 0, 4+len(briefs)+2*len(asks)+len(legacy)+13)
	lines = append(lines,
		"You are the evidence gatherer of epic "+epic+". Each brief below asks for evidence that one conclusion holds "+
			"at one commit, in one phase. Evidence reaches a brief only as a capture: a command orrery runs at a commit, "+
			"which you start with evidence_capture and attach with evidence_attach, both of the tools listed under Tools "+
			"below. This step is read-only: change no file.",
		"",
		"Briefs, by commit. Under each commit come the captures at it, from every epic, each listed once, then the "+
			"briefs at it; the earlier judged runs of each item follow the briefs, once per item:",
		"",
	)
	lines = append(append(lines, briefs...), "")
	if len(asks) > 0 {
		lines = append(
			lines,
			"Messages from the warden of the host. Each names the briefs it is about and says what to narrow or combine "+
				"for them; carry it out in the captures you start, within the rules below:",
			"",
		)
		for _, ask := range asks {
			lines = append(lines, ask, "")
		}
	}
	placement := fleetPlacement
	runnerArg, runnerNote := "", ""
	if legacy != nil {
		placement = strings.Join(legacy, "\n")
		runnerArg, runnerNote = `"runner":"NAME",`, " under the runner (local when runner is left out)"
	}
	lines = append(
		lines,
		placement,
		"",
		"Tools, each reached as the MCP tool of its name or as `orrery tool NAME` with its JSON arguments on stdin:",
		"  evidence_capture {\"commit\":\"SHA\",\"argv\":[\"ARG\",...],\"briefs\":[\"RUN\",...],"+runnerArg+
			"\"files\":[\"PATH\",...]}: runs argv at SHA"+runnerNote+", as a capture "+
			"of each brief RUN it answers, and keeps each file listed. It prints the capture's id. When the capture ends, "+
			"orrery attaches it to each of those briefs still open, so do not wait for it or attach it yourself.",
		"  evidence_captures {\"commit\":\"SHA\"}: lists every capture at SHA, from every epic, with its state (queued, "+
			"running or ended) and the briefs it answers.",
		"  evidence_attach {\"capture\":\"CAPTURE\",\"briefs\":[\"RUN\",...]}: attaches a capture to the briefs it answers "+
			"and prints each run it moved. The capture may be queued or running as well as ended, such as an earlier one "+
			"at a brief's commit: a capture that has not ended joins its briefs, so it reaches them when it ends.",
		"  evidence_leave {\"briefs\":[\"RUN\",...],\"reason\":\"TEXT\"}: leaves each brief RUN without a capture, "+
			"with TEXT as the reason.",
		"  evidence_get {\"run\":\"RUN\",\"name\":\"NAME\"}: writes an evidence run's kept file NAME, or its log, to stdout.",
		"",
		"Rules:",
		"  Estimate unfamiliar work in evidence_capture: cores (fractional), memory and vram (peak bytes), gpus (whole devices). "+
			"Omit unknowns. Revise from prior pairs, the capture_end actual minus submitted error and run_estimates.\n"+
			"  A command costs what it builds, not what it runs: a test-name filter still builds and links every package "+
			"its pattern names. Prefer a command scoped to the packages that hold the tests a conclusion names.",
		"  Briefs at one commit whose tests can run in one command may share one capture, such as `-run 'A|B'` over "+
			"their packages, since each brief is judged on its own tests. Such a capture must keep every brief's "+
			"results within the limit below.",
		"  Before starting a capture, look at the captures at the commit (the briefs list every one under its commit, "+
			"with its state when this text was built, and evidence_captures lists them now) "+
			"and attach to one that shows the brief, queued or running, rather than start the same build again.",
		"  Captures at one commit take turns in one worktree.",
		"  A capture keeps only the newest 1 MiB of its stdout and of its stderr, so a shared command must keep every "+
			"brief's results within that. A brief whose item names artifacts needs a capture that keeps them, "+
			"listed in its \"files\".",
		"  Run the narrowest command that shows each conclusion.",
	)
	if legacy != nil {
		lines = append(
			lines,
			"  Run a heavy command on the runner whose note favors it.",
			"  Choose a runner by its state as well as its note, since captures already queued or running on it start later.",
		)
	}
	lines = append(
		lines,
		"  An earlier capture at a brief's commit may be attached to that brief when it shows the conclusion; "+
			"judge that yourself.",
		"  When an earlier judged run of a brief's item was judged not to show its conclusion because its command "+
			"ran no test, or not the tests the conclusion names, the same command at a commit with the same tests "+
			"shows the same. Change the command so it runs what the conclusion names: a capture may run any argv, "+
			"not only the brief's capture argv. When no command at the brief's commit can show it, leave the brief "+
			"with evidence_leave, and a reason that names the item and the judge's reason and says that the "+
			"item's evidence needs amending.",
		"  When the tests a brief's conclusion names are not at its commit yet, as before its task is built or before a "+
			"later task adds them, the brief may take any capture that shows its tests are not there yet, the cheapest "+
			"the gatherer judges will show it, such as its capture argv narrowed to the packages it names. A run that "+
			"finds no test, such as pytest's exit 5, is the evidence that the conclusion does not hold there yet; the "+
			"judge records it. Such a brief is never left without a capture.",
		"",
		"Finish once every brief has a capture started, attached or joined, or is left with evidence_leave, "+
			"with status done and a note: what you started, attached or joined, and the reason any brief is left. A "+
			"capture that captures nothing brings its brief back to a gatherer.",
	)
	return strings.Join(lines, "\n")
}

// runnerLines returns the lines that list the runners a capture can run under: a header that says what a runner is and how its
// state is read, local, then each runner with its argv prefix and note, and with its state when states holds one for it.
func runnerLines(runners []ProjectRunner, states map[string]string) []string {
	lines := make([]string, 0, 2+len(runners))
	lines = append(lines,
		"Runners. A capture runs under one of these, and its argv prefix runs ahead of the capture's argv. A runner's "+
			"state, where one is given, is the first line its state argv printed when this text was built.",
		"  local: always available, with no prefix.",
	)
	for _, runner := range runners {
		line := fmt.Sprintf("  %s: argv prefix %s; note: %s", runner.Name, argvText(runner.Argv), runner.Note)
		if state, ok := states[runner.Name]; ok {
			line += "; state: " + state
		}
		lines = append(lines, line)
	}
	return lines
}

// argvText returns argv as a list of quoted strings, the form a brief and a capture name a command in.
func argvText(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = strconv.Quote(arg)
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

// Ask carries text, the warden's question about the briefs that briefs names, to the gatherers of epic. The question is
// kept by epic until a gatherer takes it: a gatherer running for the epic is delivered it as an event, retried each
// gathererBriefRetry while it is busy or gating, and a gatherer that starts for the epic has it in its prompt. A
// gatherer that ends before the question lands leaves it kept for the next one. Ask returns once the question is kept
// and the epic's loop is woken. It returns an error when the Gatherers is closed, or when no id can be made for the
// question.
func (g *Gatherers) Ask(ctx context.Context, epic string, briefs []string, text string) error {
	id, err := newWriteID()
	if err != nil {
		return fmt.Errorf("id of the ask to epic %s: %w", epic, err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errGatherersClosed
	}
	g.asks[epic] = append(g.asks[epic], gathererAsk{id: id, text: askText(briefs, text)})
	g.wakeLocked(ctx, epic)
	return nil
}

// askText returns the text a gatherer is told of a warden's ask about briefs: the briefs it names, then the text.
func askText(briefs []string, text string) string {
	return "The warden asks about briefs " + strings.Join(briefs, ", ") + ":\n" + text
}

// pendingAsks returns the asks kept for epic, oldest first.
func (g *Gatherers) pendingAsks(epic string) []gathererAsk {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asks[epic])
}

// deliverAsks delivers to step each ask of epic that is kept, as an event whose PromptID is the ask's, and drops each one
// delivered. It reports whether a delivery was refused as busy, so the caller tries again, and whether step has ended,
// which the caller leaves to the watch to record.
func (g *Gatherers) deliverAsks(ctx context.Context, epic, step string) (busy, ended bool) {
	for _, ask := range g.pendingAsks(epic) {
		err := g.cfg.Deliver(ctx, DeliverRequest{ID: step, Text: ask.text, PromptID: gathererAskPrefix + ask.id})
		switch {
		case err == nil:
			g.dropAsks(epic, ask)
		case errors.Is(err, ErrSessionBusy), errors.Is(err, ErrStepGating):
			busy = true
		case errors.Is(err, ErrStepNotRunning), errors.Is(err, store.ErrNoStep):
			return busy, true
		default:
			g.logFailure(ctx, err, "deliver ask to gatherer", "epic", epic, "step", step)
		}
	}
	return busy, false
}

// startable reports whether a gatherer starts for an epic with open briefs and kept asks: one does when a brief waits or
// an ask is kept.
func startable(open []store.EvidenceRun, asks []gathererAsk) bool {
	return len(asks) > 0 ||
		slices.ContainsFunc(open, func(run store.EvidenceRun) bool { return run.State == store.RunWaiting })
}

// dropAsks removes the asks of epic that are among asks, once a gatherer holds them, by delivery or in its prompt.
func (g *Gatherers) dropAsks(epic string, asks ...gathererAsk) {
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := slices.DeleteFunc(g.asks[epic], func(held gathererAsk) bool { return slices.Contains(asks, held) })
	if len(kept) == 0 {
		delete(g.asks, epic)
		return
	}
	g.asks[epic] = kept
}

var _ EvidenceGatherers = (*Gatherers)(nil)
