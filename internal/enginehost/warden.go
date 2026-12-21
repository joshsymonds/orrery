package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// WardenChoice is what the warden decides to do with a wake.
type WardenChoice string

// The choices a warden step makes. WardenReorder moves the host's waiting requests into a new order. WardenCancel
// cancels a capture. WardenAsk sends a question to the gatherers of an epic. WardenWait does nothing and checks again
// later. WardenTell tells the owner of the host what is the owner's call, under the cause it names. WardenReport records
// a fault of the engine in the failure ledger, under the cause it names, and tells the owner nothing. WardenLetRun,
// WardenRerun and WardenMove rule on an exceptional run the wake names, with no task: the run goes on, reruns on its
// host, or reruns on the host Host names. WardenStop ends an exceptional command run or node check the wake names, with
// no task, as stopped, with the reason. WardenAdmit admits requests that admission holds, each on the machines it is
// judged on, whatever room the engine counts there.
const (
	WardenReorder  WardenChoice = "reorder"
	WardenCancel   WardenChoice = "cancel"
	WardenAsk      WardenChoice = "ask"
	WardenWait     WardenChoice = "wait"
	WardenTell     WardenChoice = "tell"
	WardenReport   WardenChoice = "report"
	WardenRecovery WardenChoice = WardenChoice(ExceptionalRecovery)
	WardenLetRun   WardenChoice = "let_run"
	WardenRerun    WardenChoice = "rerun"
	WardenMove     WardenChoice = "move"
	WardenStop     WardenChoice = "stop"
	WardenAdmit    WardenChoice = "admit"
)

// wardenChoiceOrder is the order the unknown-choice fault lists the choices in.
func wardenChoiceOrder() []WardenChoice {
	return []WardenChoice{
		WardenReorder,
		WardenCancel,
		WardenAsk,
		WardenWait,
		WardenTell,
		WardenReport,
		WardenLetRun,
		WardenRerun,
		WardenMove,
		WardenAdmit,
		WardenStop,
	}
}

// WardenMaker is the maker an admit ruling of the warden records on the request it admits (grants.AdmitRuling).
const WardenMaker = "warden"

// WardenReturn is what a warden step returns. Choice names the decision, and the fields after it carry the arguments of
// that choice: Requests for WardenReorder and WardenAdmit, Capture for WardenCancel, Epic, Briefs and Ask for
// WardenAsk, Cause and Words for WardenTell and WardenReport, and for the choices on an exceptional run, Run, the grant
// of the run, and Host for WardenMove. Reason says why the step decided as it did. NextCheckSeconds asks for a check of
// the host after that many seconds. Cleared says that what the warden's standing notice told the owner no longer
// holds, with any choice but WardenTell, which replaces or changes that notice itself.
type WardenReturn struct {
	Choice           WardenChoice `json:"choice"`
	Requests         []string     `json:"requests"`
	Capture          string       `json:"capture"`
	Epic             string       `json:"epic"`
	Briefs           []string     `json:"briefs"`
	Ask              string       `json:"ask"`
	Cause            string       `json:"cause"`
	Words            string       `json:"words"`
	Cleared          bool         `json:"cleared"`
	Run              string       `json:"run"`
	Host             string       `json:"host"`
	Reason           string       `json:"reason"`
	NextCheckSeconds int64        `json:"nextCheckSeconds"`
}

// WardenBroker is the part of the grant broker the warden reads and acts on: a host's board, the queue order of its
// waiting requests, a check of the host after a delay, the rulings on exceptional runs (RunControl), and the admit of
// waiting requests whatever room their machines have. *grants.Broker satisfies it.
type WardenBroker interface {
	RunControl
	Board(host string) grants.Board
	Reorder(host string, requests []string) error
	WardenCheck(host string, after time.Duration)
	Admit(rulings []grants.AdmitRuling) error
}

// WardenCaptures is the part of the capture runner the warden cancels captures with. *Captures satisfies it.
type WardenCaptures interface {
	Cancel(ctx context.Context, capture, reason string) error
}

// WardenGatherers is the part of the gatherers the warden asks questions with. *Gatherers satisfies it.
type WardenGatherers interface {
	Ask(ctx context.Context, epic string, briefs []string, text string) error
}

// WardenStore is the part of the store the warden reads its open steps and the process runs of a command from, and
// the failure ledger it records its faults in (WardenLedger). CommandRuns reads the runs of a command in a repository,
// newest first, which the exceptional-run watch compares a run with. AddRunRuling records a ruling made on a grant's
// run and RunRulings reads the rulings made on a grant, newest first. KnownHangs reads the open hang items of a
// repository, newest occurrence first, at most the limit asked.
type WardenStore interface {
	WardenLedger
	OpenSteps(ctx context.Context) ([]store.StepRow, error)
	CommandRuns(ctx context.Context, repository, commandKey string, limit int) ([]store.ProcessRun, error)
	AddRunRuling(ctx context.Context, ruling store.RunRuling) (int64, error)
	RunRulings(ctx context.Context, grant string) ([]store.RunRuling, error)
	KnownHangs(ctx context.Context, repository string, limit int) (store.HangSlice, error)
}

// WardenLive is the part of the live runs the warden reads a granted run's newest output and key lines from: Live
// returns the live run that holds grant, and whether one does. *LiveRuns satisfies it.
type WardenLive interface {
	Live(ctx context.Context, grant string) (LiveRun, bool)
}

// WardenCommands is the part of the command runs the warden ends a command run with: Stop ends the command run id as
// stopped with reason. *CommandRuns satisfies it.
type WardenCommands interface {
	Stop(ctx context.Context, id, reason string) error
}

// WardenConfig is what a Warden runs with. Broker, Captures, Gatherers, Owner, Steps and Store are the parts it acts on
// and reads from. HostLoad reads the load of a host, and Getenv reads an environment variable. Now stamps the wake that
// starts a step after wakes merged while one ran, and After returns the channel a subscription that failed is tried
// again after, nil being time.After. Logger receives the warden's messages. Tasks carries out the rulings on exceptional
// runs that name a task, Live reads the runs live on the hosts, Commands ends the command runs a stop ruling names, and
// Hosts resolves the host names a move may name. A nil Live reads no run as live, a nil Tasks rules on no run that names
// a task, a nil Commands refuses each stop, and a nil Hosts resolves no host name. Controller is the host every warden
// step runs on, the controller's own, whose state the controller can always read, so the warden starts whether or not
// the host it judges can take work. Home returns the repository on Controller each
// step runs in, read-only at its HEAD, made when it is missing (see WardenHome). The warden needs no repository of an
// epic: its prompt carries all it judges by.
type WardenConfig struct {
	Fleet      fleet.Watchdog // optional taskless fleet control, independent of RunControl
	Broker     WardenBroker
	Captures   WardenCaptures
	Gatherers  WardenGatherers
	Owner      WardenOwner
	Steps      EvidenceSteps
	Store      WardenStore
	HostLoad   func(ctx context.Context, host string) (node.Load, error)
	Getenv     func(string) string
	Now        func() time.Time
	After      func(time.Duration) <-chan time.Time
	Logger     *slog.Logger
	Tasks      ExceptionalTasks
	Live       WardenLive
	Commands   WardenCommands
	Hosts      hostexec.Hosts
	Controller string
	Home       func(ctx context.Context) (string, error)
}

// wardenTaskPrefix heads the Task each warden step is labeled with: the prefix and the host the step is for.
const wardenTaskPrefix = "warden:"

// wardenAgentRole is the role a host warden step runs under, and wardenAgentFallback is the role it runs under when the
// role file has no table for that one. fleetWardenAgentRole is the role the fleet warden's step runs under, which falls
// back to wardenAgentRole and then to wardenAgentFallback.
const (
	wardenAgentRole      = "warden"
	wardenAgentFallback  = "planner"
	fleetWardenAgentRole = "fleet_warden"
)

// wardenStepRole is the role a warden step is started as, the stable name its step row stores.
const wardenStepRole = "warden"

// wardenMaxCheckSeconds is the longest delay a check can name: the whole seconds a time.Duration holds.
const wardenMaxCheckSeconds = math.MaxInt64 / int64(time.Second)

// The step offers only the selectors it can resolve against its own board.
const wardenSchema = `{"type":"object","additionalProperties":false,"required":["status","choice","reason"],` +
	`"properties":{` +
	`"status":{"type":"string","enum":["done"],"description":"done, once the choice is returned"},` +
	`"choice":{"type":"string",` +
	`"enum":%s,` +
	`"description":"the choice the engine carries out"},` +
	`%s` +
	`"host":{"type":"string","description":"for move: the host the run reruns on, which is not its own"},` +
	`"requests":{"type":"array","items":{"type":"%s"},` +
	`"description":"for reorder: waiting references, in the order they should run; ` +
	`for admit: waiting references to admit whatever room the engine counts"},` +
	`"capture":{"type":"string","description":"for cancel: the ref of a queued or running capture"},` +
	`"epic":{"type":"string","description":"for ask: the epic whose gatherer is asked"},` +
	`"briefs":{"type":"array","items":{"type":"string"},` +
	`"description":"for ask: the ids of the briefs the question concerns"},` +
	`"ask":{"type":"string","description":"for ask: the question that narrows or combines the briefs"},` +
	`"cause":{"type":"string","description":"for tell and report: a short name for what it is about, ` +
	`kept the same for as long as it is about the same thing"},` +
	`"words":{"type":"string",` +
	`"description":"for tell: the notice for the owner; for report: the fault, for the failure ledger"},` +
	`"cleared":{"type":"boolean",` +
	`"description":"true when what your standing notice told the owner no longer holds; not with tell"},` +
	`"reason":{"type":"string",` +
	`"description":"why the step decided as it did; cancel records it on its capture, admit on its requests, ` +
	`stop ends its run with it"},` +
	`"nextCheckSeconds":{"type":"integer",` +
	`"description":"after how many seconds to check the host again, omit for no check; ` +
	`for let_run, after how many seconds the run is looked at again, above zero"}}}`

// wardenHost is the warden's state for one host. running says a drive takes up the host's work, and cancel ends that
// drive. adopt holds the open steps of a restart that wait to be taken up, pending holds the wakes that arrived while
// work ran, and last is the outcome of the host's last choice, which the next step's prompt holds.
type wardenHost struct {
	running bool
	cancel  context.CancelFunc
	adopt   []string
	pending []grants.WardenWake
	last    string
}

// Warden is the short-lived model that reads a host's board when the broker wakes it, and carries out what it decides.
// Each wake runs as a new step: no session carries over from one wake to the next. At most one step runs per host, and
// the wakes that arrive while one runs start the next step when it ends.
type Warden struct {
	cfg WardenConfig

	mu     sync.Mutex
	closed bool
	hosts  map[string]*wardenHost
	taken  map[string]bool
	offers map[string]map[string]ExceptionalRun
	drives sync.WaitGroup
}

// NewWarden returns a Warden for cfg. A nil Getenv is os.Getenv, a nil Now is time.Now, a nil After is time.After, and
// a nil Logger discards.
func NewWarden(cfg WardenConfig) *Warden {
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Warden{
		cfg:    cfg,
		hosts:  map[string]*wardenHost{},
		taken:  map[string]bool{},
		offers: make(map[string]map[string]ExceptionalRun),
	}
}

// Wake runs one step of the warden for wake: the step reads the board of wake's host, and the engine carries out what
// the step decides. A wake that arrives while a step of the host runs is merged with the other wakes that arrive then,
// and starts the next step when the running one ends. Wakes after Close do nothing.
func (w *Warden) Wake(ctx context.Context, wake grants.WardenWake) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	state := w.hostLocked(wake.Host)
	state.pending = append(state.pending, wake)
	w.driveLocked(ctx, wake.Host, state)
}

// Resume takes up the warden steps the store holds as open, each under the host its task names, so that a step a
// previous orreryd left running is awaited and its return carried out. A step already taken up in this process is not
// taken up again. It returns an error when the store cannot be read.
func (w *Warden) Resume(ctx context.Context) error {
	open, err := w.cfg.Store.OpenSteps(ctx)
	if err != nil {
		return fmt.Errorf("resume warden steps: %w", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	for _, step := range open {
		host, ok := strings.CutPrefix(step.Task, wardenTaskPrefix)
		if !ok || w.taken[step.ID] {
			continue
		}
		w.taken[step.ID] = true
		state := w.hostLocked(host)
		state.adopt = append(state.adopt, step.ID)
		// The drive waits for its host as it does outside the start, so it runs on ctx left of the start mark (see
		// startctx.Leave).
		w.driveLocked(startctx.Leave(ctx), host, state)
	}
	return nil
}

// Close stops the warden, so that no wake starts a step after it. A step still running is left under way for a
// restart's Resume to take up, and Close waits for the work that is past its step's end.
func (w *Warden) Close() {
	w.mu.Lock()
	w.closed = true
	for _, state := range w.hosts {
		if state.cancel != nil {
			state.cancel()
		}
	}
	w.mu.Unlock()
	w.drives.Wait()
}

// hostLocked returns the state of host, which the caller holds w.mu for.
func (w *Warden) hostLocked(host string) *wardenHost {
	state, ok := w.hosts[host]
	if !ok {
		state = &wardenHost{}
		w.hosts[host] = state
	}
	return state
}

// driveLocked starts the drive of host when none runs for it. The caller holds w.mu. The drive runs on a context that
// the caller's cancellation does not end, which Close does.
func (w *Warden) driveLocked(ctx context.Context, host string, state *wardenHost) {
	if state.running {
		return
	}
	state.running = true
	driveCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	state.cancel = cancel
	w.drives.Add(1)
	go w.drive(driveCtx, host)
}

// wardenWork is the next piece of a host's work: an adopted step to carry out, or else a step to start for the wake,
// with the outcome of the host's last choice.
type wardenWork struct {
	step string
	wake grants.WardenWake
	last string
}

// drive takes up the work of host in turn, adopted steps first, until none is left or the warden is closed.
func (w *Warden) drive(ctx context.Context, host string) {
	defer w.drives.Done()
	for {
		work, ok := w.nextWork(host)
		if !ok {
			return
		}
		if work.step != "" {
			// An adopted step was started by a previous orreryd, whose wake is not kept, so it is carried out with none.
			w.carry(ctx, host, work.step, grants.WardenWake{})
			continue
		}
		w.runWake(ctx, host, work.wake, work.last)
	}
}

// nextWork returns the next work of host, and false when there is none or the warden is closed. When there is none, the
// drive of host ends and releases its context.
func (w *Warden) nextWork(host string) (wardenWork, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	state := w.hostLocked(host)
	if !w.closed && len(state.adopt) > 0 {
		step := state.adopt[0]
		state.adopt = state.adopt[1:]
		return wardenWork{step: step}, true
	}
	if !w.closed && len(state.pending) > 0 {
		wake := mergeWardenWakes(state.pending, w.cfg.Now())
		state.pending = nil
		return wardenWork{wake: wake, last: state.last}, true
	}
	state.running = false
	state.cancel()
	state.cancel = nil
	return wardenWork{}, false
}

// mergeWardenWakes merges wakes, at least one, into the wake a step starts for: each reason once, every Why line, every
// WokenRun in order, and the time now.
func mergeWardenWakes(wakes []grants.WardenWake, now time.Time) grants.WardenWake {
	merged := grants.WardenWake{Host: wakes[0].Host, At: now}
	seen := make(map[grants.WakeReason]bool)
	for _, wake := range wakes {
		for _, reason := range wake.Reasons {
			if !seen[reason] {
				seen[reason] = true
				merged.Reasons = append(merged.Reasons, reason)
			}
		}
		merged.Why = append(merged.Why, wake.Why...)
		merged.Runs = append(merged.Runs, wake.Runs...)
	}
	return merged
}

// runWake starts the warden's step for wake on host, with last as the outcome of the host's last choice, and carries
// out its return. An exceptional wake first hands its runs that name a task to their orchestrators, synchronously. A wake
// that leaves the warden nothing to judge starts no step (see startsStep). A step that does not start keeps its failure
// as the outcome.
func (w *Warden) runWake(ctx context.Context, host string, wake grants.WardenWake, last string) {
	if wakeHas(wake, grants.WakeExceptional) {
		w.handExceptional(ctx, host, w.read(ctx, host), wake)
	}
	step, err := w.start(ctx, host, wake, last)
	if err != nil {
		w.logFailure(ctx, err, "start warden step", "host", host)
		w.keepOutcome(host, "the step did not start: "+err.Error())
		return
	}
	if step == "" {
		return
	}
	w.mu.Lock()
	w.taken[step] = true
	w.mu.Unlock()
	w.carry(ctx, host, step, wake)
}

// start starts the warden's step for wake on host and returns the step's id, or "" when the wake starts no step. The step
// runs on the controller, read-only at the HEAD of the warden's home there, whatever host it judges: the board it judges
// is read from the broker, which runs on the controller, and its choices are carried out there, so nothing it needs is
// on the host it judges, and a host that takes no work still has its warden. The prompt holds the exceptional runs the
// wake names that the warden rules on host, the notice of the warden that stands with the owner, and the faults it
// reported that the failure ledger still holds.
func (w *Warden) start(ctx context.Context, host string, wake grants.WardenWake, last string) (string, error) {
	in := w.read(ctx, host)
	name := QueueWardenName(host)
	in.Told, in.Standing = w.cfg.Owner.Told(ctx, name)
	if !w.startsStep(ctx, host, in.Board, wake, in.Standing) {
		return "", nil
	}
	if w.cfg.Home == nil {
		return "", errors.New("the warden has no home to run its steps in")
	}
	home, err := w.cfg.Home(ctx)
	if err != nil {
		return "", fmt.Errorf("home of the warden on %s: %w", w.cfg.Controller, err)
	}
	role, err := roles.GetOr(w.cfg.Getenv, wardenAgentRole, wardenAgentFallback)
	if err != nil {
		return "", fmt.Errorf("role of the warden: %w", err)
	}
	in.Preview = judgeCut(ctx, snapshotOf(ctx, w.cfg.Broker), host, "", w.cfg.Store)
	in.Wake = wake
	in.Last = last
	in.Exceptional = w.ruledExceptional(ctx, host, in, wake)
	in.Home = home
	in.Reports = wardenReports(ctx, w.cfg.Store, home, name)
	sources := boardGuidance(in.Board)
	sources.Wake = strings.Join(wake.Why, "\n")
	offers := recoveryOffers(in.Exceptional)
	step, err := w.cfg.Steps.Start(ctx, StepStart{
		Agent:       role.Name,
		Prompt:      WardenPrompt(in),
		Schema:      hostOffers(in.Board, wake).schema(offers),
		Workspace:   home,
		ReadOnly:    true,
		Task:        wardenTaskPrefix + host,
		Host:        w.cfg.Controller,
		ReturnCheck: wardenReturnCheck(in.Board, wake, w.cfg.Hosts, offers),
		Unjudged:    true,
		Role:        wardenStepRole,
		Guidance:    sources,
	})
	if err != nil {
		if step == "" {
			return "", fmt.Errorf("start warden step of host %s: %w", host, err)
		}
		w.cfg.Logger.WarnContext(ctx, "warden step started with an error", "host", host, "step", step, "err", err)
	}
	if len(offers) != 0 {
		w.mu.Lock()
		w.offers[step] = offers
		w.mu.Unlock()
	}
	return step, nil
}

// startsStep reports whether the wake on host, whose board is board, starts a step. An exceptional wake that names a
// run the warden rules starts one, a due look included. An exceptional wake with nothing for the warden to rule, and no
// other reason, starts none: the run it was woken for is its task's to rule, or it is ruled by no one. Any other wake
// starts one while a request waits on host, or while a notice of the warden stands with the owner, standing, since the
// warden judges whether that notice still holds. It starts none when nothing waits there and no notice stands, since
// then the warden has nothing to judge.
func (w *Warden) startsStep(
	ctx context.Context, host string, board grants.Board, wake grants.WardenWake, standing bool,
) bool {
	if wakeHas(wake, grants.WakeExceptional) {
		if len(ruledRuns(board, wake)) > 0 {
			return true
		}
		if !slices.ContainsFunc(wake.Reasons, func(reason grants.WakeReason) bool {
			return reason != grants.WakeExceptional
		}) {
			w.cfg.Logger.InfoContext(ctx, "exceptional wake with nothing to rule, so no step starts", "host", host)
			return false
		}
	}
	if len(board.Waiting) == 0 && !standing {
		w.cfg.Logger.InfoContext(ctx, "warden wake with nothing waiting and no notice standing, so no step starts",
			"host", host)
		return false
	}
	return true
}

// wakeHas reports whether wake has reason among its reasons.
func wakeHas(wake grants.WardenWake, reason grants.WakeReason) bool {
	return slices.Contains(wake.Reasons, reason)
}

// read reads the board of host and its load, which the warden's prompt and its owner notices hold. A load that cannot
// be read is kept as its error.
func (w *Warden) read(ctx context.Context, host string) WardenPromptInput {
	in := WardenPromptInput{Board: w.cfg.Broker.Board(host)}
	load, err := w.cfg.HostLoad(ctx, host)
	if err != nil {
		in.LoadErr = err.Error()
	} else {
		in.Load = load
	}
	return in
}

// carry waits for the step to end and carries out what it returned. wake is the wake that started the step, which a
// ruling it carries out records as what woke it. A step still running when ctx ends is left for a restart's Resume to
// take up.
func (w *Warden) carry(ctx context.Context, host, step string, wake grants.WardenWake) {
	row, err := w.await(ctx, step)
	if err != nil {
		w.logFailure(ctx, err, "wait for warden step", "host", host, "step", step)
		return
	}
	w.finish(ctx, host, row, wake)
}

// await returns the row that ends step, once it ends. It fails when ctx ends first, or when the step has no row.
func (w *Warden) await(ctx context.Context, step string) (store.StepRow, error) {
	sub, err := w.subscribe(ctx, step)
	if err != nil {
		return store.StepRow{}, err
	}
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return store.StepRow{}, fmt.Errorf("wait for warden step %s: %w", step, ctx.Err())
		case <-sub.Ready():
			if row, ok := judgeEndRow(sub.Take()); ok {
				return row, nil
			}
		}
	}
}

// subscribe subscribes to the end of step. A Subscribe that fails is logged and tried again each
// evidenceSubscribeRetry, until ctx ends. A step with no row is returned as the error it is, since nothing will end it.
func (w *Warden) subscribe(ctx context.Context, step string) (*StepSubscription, error) {
	for {
		sub, err := w.cfg.Steps.Subscribe(ctx, []string{step})
		if err == nil {
			return sub, nil
		}
		if errors.Is(err, store.ErrNoStep) {
			return nil, fmt.Errorf("subscribe to warden step %s: %w", step, err)
		}
		w.logFailure(ctx, err, "subscribe to warden step", "step", step)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("subscribe to warden step %s: %w", step, ctx.Err())
		case <-w.cfg.After(evidenceSubscribeRetry):
		}
	}
}

// finish carries out the return of the step on host that ended as row says, and keeps its outcome for the host's next
// step. A step that did not end with a choice is handled by noChoice. A return that says the standing notice cleared
// has the owner alerted of it once, unless its choice is a tell, which replaces or changes that notice itself. The step
// has ended, so its return is carried out even when the warden is closing.
func (w *Warden) finish(ctx context.Context, host string, row store.StepRow, wake grants.WardenWake) {
	ctx = context.WithoutCancel(ctx)
	offers := w.takeOffers(row.ID)
	ret, err := wardenReturnOf(row, wake.Host == "")
	// Re-adoption has no wake or in-memory return check. Keep the stored
	// binding, then recheck the resolved choice against today's board.
	if err == nil && wake.Host == "" && strings.HasPrefix(row.Prompt, hostHeader) && ret.Choice != WardenRecovery {
		board := w.cfg.Broker.Board(host)
		if failures := hostChoiceCheck(board, board.Running, w.cfg.Hosts, nil)(ret); len(failures) > 0 {
			err = errors.New(strings.Join(failures, ", "))
		}
	}
	if err != nil {
		w.noChoice(ctx, host, row, err)
		w.keepOutcome(host, "no choice: "+err.Error())
		return
	}
	if ret.Choice == WardenRecovery && !validRecovery(offers, ret) {
		w.cfg.Logger.WarnContext(ctx, "missing or consumed recovery offer", "step", row.ID, "grant", ret.Run)
		return
	}
	outcome := w.carryOut(ctx, host, row, ret, wake, offers[ret.Run])
	if ret.Cleared && ret.Choice != WardenTell {
		text := wardenClearText(ret.Reason, wardenBoardText(w.read(ctx, host)))
		outcome += "; " + wardenClearOutcome(w.cfg.Owner.Clear(ctx, QueueWardenName(host), text))
	}
	w.cfg.Logger.InfoContext(ctx, "warden choice carried out", "host", host, "choice", ret.Choice, "outcome", outcome)
	w.keepOutcome(host, outcome)
	if ret.NextCheckSeconds > 0 && ret.Choice != WardenRecovery {
		w.cfg.Broker.WardenCheck(host, time.Duration(ret.NextCheckSeconds)*time.Second)
	}
}

// wardenReturnOf returns the choice a warden step returned, from the row that ended it. A step that did not end done,
// or whose return does not read, gave no choice, and the error says why.
func wardenReturnOf(row store.StepRow, adopted bool) (WardenReturn, error) {
	if row.End != stepLoopEndDone {
		ended := row.End
		if row.Reason != "" {
			ended += ": " + row.Reason
		}
		return WardenReturn{}, fmt.Errorf("its step ended %s", ended)
	}
	if header, ok := strings.CutPrefix(row.Prompt, hostHeader); ok {
		line, _, _ := strings.Cut(header, "\n")
		var pin hostPin
		if err := json.Unmarshal([]byte(line), &pin); err != nil {
			return WardenReturn{}, fmt.Errorf("read host offers: %w", err)
		}
		if err := validateReturn(row.Schema, []byte(row.Result)); err != nil {
			return WardenReturn{}, err
		}
		ret, err := pin.decode([]byte(row.Result))
		if adopted && pin.Named && (runChoice(ret.Choice) || len(ret.Requests) > 0) {
			return WardenReturn{}, errors.New("cannot recover named offers without the original wake and board")
		}
		return ret, err
	}
	// Earlier steps named grants and requests directly.
	var ret WardenReturn
	if err := json.Unmarshal([]byte(row.Result), &ret); err != nil {
		return WardenReturn{}, fmt.Errorf("its return did not read: %w", err)
	}
	return ret, nil
}

// noChoice handles a step on host that ended as row says without a choice, which cause explains. No choice is a fault of
// the engine, so it is recorded in the failure ledger under the cause wardenNoChoiceCause. The host then has no warden
// acting on what woke it, so the owner is told under the same cause, with the board: the first such step alerts the
// owner, and each one after it changes that notice and alerts no one, until a later step returns it cleared.
func (w *Warden) noChoice(ctx context.Context, host string, row store.StepRow, cause error) {
	words := "the warden gave no choice: " + cause.Error()
	board := wardenBoardText(w.read(ctx, host))
	name := QueueWardenName(host)
	rec := wardenFault(name, row, wardenNoChoiceCause, words, board)
	if err := w.cfg.Store.RecordFailure(ctx, rec, w.cfg.Now()); err != nil {
		w.cfg.Logger.ErrorContext(ctx, "record a warden step with no choice", "host", host, "step", row.ID, "err", err)
	}
	w.cfg.Owner.Tell(ctx, name, wardenNoChoiceCause, wardenNoticeText(words, board))
}

// carryOut carries out the choice ret on host, which the step that ended as row says returned, and returns what
// happened, which the host's next step is told. wake is the wake that started the step. A choice the engine cannot
// carry out says why.
func (w *Warden) carryOut(
	ctx context.Context,
	host string,
	row store.StepRow,
	ret WardenReturn,
	wake grants.WardenWake,
	recovery ExceptionalRun,
) string {
	switch ret.Choice {
	case WardenReorder:
		return w.reorder(host, ret.Requests)
	case WardenCancel:
		if err := w.cfg.Captures.Cancel(ctx, ret.Capture, ret.Reason); err != nil {
			return "cancel refused: " + err.Error()
		}
		return "cancel: capture " + ret.Capture + " ended as cancelled by the warden"
	case WardenAsk:
		if err := w.cfg.Gatherers.Ask(ctx, ret.Epic, ret.Briefs, ret.Ask); err != nil {
			return "ask refused: " + err.Error()
		}
		return fmt.Sprintf("ask: sent to the gatherer of epic %s about briefs %s", ret.Epic,
			strings.Join(ret.Briefs, ", "))
	case WardenWait:
		return "wait: kept the queue"
	case WardenTell:
		text := wardenNoticeText(ret.Words, wardenBoardText(w.read(ctx, host)))
		return wardenTellOutcome(w.cfg.Owner.Tell(ctx, QueueWardenName(host), noticeCause(ret.Cause), text), ret.Cause)
	case WardenReport:
		rec := wardenFault(QueueWardenName(host), row, ret.Cause, ret.Words, wardenBoardText(w.read(ctx, host)))
		return wardenReportOutcome(ret.Cause, w.cfg.Store.RecordFailure(ctx, rec, w.cfg.Now()))
	case WardenRecovery:
		return w.recoverFleet(ctx, host, row.ID, ret, recovery)
	case WardenLetRun, WardenRerun, WardenMove:
		return w.carryOutRun(ctx, host, wake, ret)
	case WardenStop:
		return w.stopRun(ctx, host, wake, ret)
	case WardenAdmit:
		return w.admit(host, ret.Requests, ret.Reason)
	}
	return fmt.Sprintf("no choice: %q is not a choice", ret.Choice)
}

// carryOutRun carries out ret, a let_run, rerun or move of an exceptional run, and returns what happened, as carryOut
// does. A carry-out the broker accepts is recorded as a ruling on the run as host's board holds it, woken by wake.
func (w *Warden) carryOutRun(ctx context.Context, host string, wake grants.WardenWake, ret WardenReturn) string {
	run, _ := runOnBoard(w.cfg.Broker.Board(host), ret.Run)
	at := w.cfg.Now()
	switch ret.Choice {
	case WardenLetRun:
		after := time.Duration(ret.NextCheckSeconds) * time.Second
		if err := w.cfg.Broker.LookAgain(ret.Run, after); err != nil {
			return "let_run refused: " + err.Error()
		}
		w.recordWardenRuling(ctx, host, wardenRuling(run, wake, ret, at, at.Add(after)))
		return fmt.Sprintf("let_run: %s looked at again in %s", ret.Run, after)
	case WardenRerun:
		if err := w.cfg.Broker.StopRun(grants.RunStop{Grant: ret.Run, Reason: ret.Reason}); err != nil {
			return "rerun refused: " + err.Error()
		}
		w.recordWardenRuling(ctx, host, wardenRuling(run, wake, ret, at, time.Time{}))
		return fmt.Sprintf("rerun: %s stopped to rerun", ret.Run)
	default:
		stop := grants.RunStop{Grant: ret.Run, Host: ret.Host, Reason: ret.Reason}
		if err := w.cfg.Broker.StopRun(stop); err != nil {
			return "move refused: " + err.Error()
		}
		w.recordWardenRuling(ctx, host, wardenRuling(run, wake, ret, at, time.Time{}))
		return fmt.Sprintf("move: %s stopped to rerun on %s", ret.Run, ret.Host)
	}
}

// stopRun carries out ret, a stop of the run ret names on host, with the reason ret gives. A node check is ended as
// stopped by a ruling: the broker ends its grant with no rerun. A command run is ended as stopped by its command run,
// which is named by its ref, read from host's board. A stop that is carried out is recorded as a ruling on the run,
// woken by wake. It returns what happened, as carryOut does.
func (w *Warden) stopRun(ctx context.Context, host string, wake grants.WardenWake, ret WardenReturn) string {
	run, ok := runOnBoard(w.cfg.Broker.Board(host), ret.Run)
	if ok && run.Kind == grants.KindNodeCheck {
		return w.stopNodeCheck(ctx, host, run, wake, ret)
	}
	if w.cfg.Commands == nil {
		return "stop refused: no command runs to stop " + ret.Run + " with"
	}
	if !ok {
		return fmt.Sprintf("stop refused: run %s is not running on host %s", ret.Run, host)
	}
	if err := w.cfg.Commands.Stop(ctx, run.Ref, ret.Reason); err != nil {
		return "stop refused: " + err.Error()
	}
	w.recordWardenRuling(ctx, host, wardenRuling(run, wake, ret, w.cfg.Now(), time.Time{}))
	return fmt.Sprintf("stop: run %s ended as stopped, command run %s", ret.Run, run.Ref)
}

// stopNodeCheck carries out ret, a stop of run, the node check ret names on host, by ending its grant as stopped by a
// ruling with ret's reason and no rerun. A stop the broker accepts is recorded as a ruling on the run, woken by wake. It
// returns what happened, as carryOut does.
func (w *Warden) stopNodeCheck(
	ctx context.Context, host string, run grants.BoardRun, wake grants.WardenWake, ret WardenReturn,
) string {
	if err := w.cfg.Broker.StopRun(grants.RunStop{Grant: ret.Run, End: true, Reason: ret.Reason}); err != nil {
		return "stop refused: " + err.Error()
	}
	w.recordWardenRuling(ctx, host, wardenRuling(run, wake, ret, w.cfg.Now(), time.Time{}))
	return fmt.Sprintf("stop: %s ended as stopped by a ruling", ret.Run)
}

// wardenRuling returns the ruling ret makes on run, which wake woke, made at at. nextLook is when the run is next
// looked at, and zero for none. The ruling's grant is the run ret names, and its epic and task are run's.
func wardenRuling(
	run grants.BoardRun, wake grants.WardenWake, ret WardenReturn, at, nextLook time.Time,
) store.RunRuling {
	return store.RunRuling{
		Grant: ret.Run, Epic: run.Epic, Task: run.Task, At: at, Who: WardenMaker,
		Woke: wardenWokenText(run, wokenBy(wake, ret.Run)), Choice: string(ret.Choice), Reason: ret.Reason,
		NextLook: nextLook,
	}
}

// recordWardenRuling writes ruling as a run ruling of host's warden. A failed write is logged, and changes nothing
// about the ruling the warden carried out.
func (w *Warden) recordWardenRuling(ctx context.Context, host string, ruling store.RunRuling) {
	if _, err := w.cfg.Store.AddRunRuling(ctx, ruling); err != nil {
		w.cfg.Logger.ErrorContext(ctx, "record a warden ruling on a run",
			"host", host, "grant", ruling.Grant, "choice", ruling.Choice, "err", err)
	}
}

// reorder moves the requests of ids that still wait on host to the front of its queue, in the order given, and says
// what it moved. A request that no longer waits is left out, and when none still waits nothing moves.
func (w *Warden) reorder(host string, ids []string) string {
	still := w.stillWaiting(host, ids)
	if len(still) == 0 {
		return "reorder: none of the named requests still waits"
	}
	if err := w.cfg.Broker.Reorder(host, still); err != nil {
		return "reorder refused: " + err.Error()
	}
	return "reorder: moved " + strings.Join(still, ", ") + " to the front"
}

// admit admits the requests of ids that still wait on host, each whatever room the engine counts on the machines it is
// judged on, with the warden as the ruling's maker and reason as its reason, and says which it admitted. A request that
// no longer waits is left out, and when none still waits nothing is admitted.
func (w *Warden) admit(host string, ids []string, reason string) string {
	still := w.stillWaiting(host, ids)
	if len(still) == 0 {
		return "admit: none of the named requests still waits"
	}
	rulings := make([]grants.AdmitRuling, 0, len(still))
	for _, id := range still {
		rulings = append(rulings, grants.AdmitRuling{Request: id, Maker: WardenMaker, Reason: reason})
	}
	if err := w.cfg.Broker.Admit(rulings); err != nil {
		return "admit refused: " + err.Error()
	}
	return fmt.Sprintf(
		"admit: %s admitted on %s whatever room the engine counts there", strings.Join(still, ", "), host)
}

// stillWaiting returns the requests of ids that wait on host now, in the order ids gives, each once.
func (w *Warden) stillWaiting(host string, ids []string) []string {
	waiting := map[string]bool{}
	for _, wait := range w.cfg.Broker.Board(host).Waiting {
		waiting[wait.Request] = true
	}
	var still []string
	for _, id := range ids {
		if waiting[id] && !slices.Contains(still, id) {
			still = append(still, id)
		}
	}
	return still
}

// keepOutcome keeps outcome as the last choice's outcome of host, which the host's next step's prompt holds.
func (w *Warden) keepOutcome(host, outcome string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hostLocked(host).last = outcome
}

// logFailure logs err, with doing naming what the warden was doing, unless ctx has ended: a step that a shutdown cut
// short is not a failure.
func (w *Warden) logFailure(ctx context.Context, err error, doing string, attrs ...any) {
	if ctx.Err() != nil {
		return
	}
	w.cfg.Logger.ErrorContext(ctx, "warden failed", append(attrs, "doing", doing, "err", err)...)
}

// wardenReturnCheck returns the return check of a warden step that read board for wake, which resolves the hosts a move
// may name with hosts. A return whose ids name nothing on board, or that lacks the fields its choice needs, fails the
// check with a line for each fault, and the step is sent back to return again. The runs a return may rule on are the
// runs wake names that are on board (see namedRuns).
func wardenReturnCheck(
	board grants.Board, wake grants.WardenWake, hosts hostexec.Hosts, offers map[string]ExceptionalRun,
) func(context.Context, json.RawMessage) []string {
	check := hostChoiceCheck(board, namedRuns(board, wake), hosts, offers)
	pin := hostOffers(board, wake)
	return func(_ context.Context, value json.RawMessage) []string {
		ret, err := pin.decode(value)
		if err != nil {
			return []string{"return is not a warden choice: " + err.Error()}
		}
		return check(ret)
	}
}

func hostChoiceCheck(
	board grants.Board,
	named []grants.BoardRun,
	hosts hostexec.Hosts,
	offers map[string]ExceptionalRun,
) func(WardenReturn) []string {
	waiting := map[string]grants.WaitReason{}
	captures := map[string]bool{}
	epics := map[string]bool{}
	runs := map[string]grants.BoardRun{}
	for _, run := range named {
		runs[run.Grant] = run
	}
	for _, wait := range board.Waiting {
		waiting[wait.Request] = wait.Reason
		epics[wait.Epic] = true
		if wait.Kind == grants.KindCapture {
			captures[wait.Ref] = true
		}
	}
	for _, run := range board.Running {
		epics[run.Epic] = true
		if run.Kind == grants.KindCapture {
			captures[run.Ref] = true
		}
	}
	return func(ret WardenReturn) []string {
		var failures []string
		failures = append(
			failures,
			wardenChoiceFailures(ret, board.Host, waiting, captures, epics, runs, hosts, offers)...)
		if strings.TrimSpace(ret.Reason) == "" && len(failures) == 0 {
			failures = append(failures, "give a nonblank reason for the choice")
		}
		if ret.NextCheckSeconds < 0 {
			failures = append(failures, "nextCheckSeconds is negative")
		}
		if ret.NextCheckSeconds > wardenMaxCheckSeconds {
			failures = append(failures, fmt.Sprintf("nextCheckSeconds %d is past the longest check, %d",
				ret.NextCheckSeconds, wardenMaxCheckSeconds))
		}
		return failures
	}
}

// wardenChoiceFailures returns the faults of the choice of ret that board does not allow or that lacks a field its
// choice needs: requests not waiting on host, by the reason each waits for in waiting, a capture that is not queued or
// running on host, an epic with no request on host, a tell or a report with no cause or no words
// (wardenWordsFailures), the faults of an admit (wardenAdmitFailures), and the faults of a choice on an exceptional run
// (wardenRunFailures).
func wardenChoiceFailures(
	ret WardenReturn, host string, waiting map[string]grants.WaitReason, captures, epics map[string]bool,
	runs map[string]grants.BoardRun, hosts hostexec.Hosts, offers map[string]ExceptionalRun,
) []string {
	switch ret.Choice {
	case WardenReorder:
		return wardenReorderFailures(ret.Requests, host, waiting)
	case WardenAdmit:
		return wardenAdmitFailures(ret, host, waiting)
	case WardenCancel:
		return wardenCancelFailures(ret, host, captures)
	case WardenAsk:
		return wardenAskFailures(ret, host, epics)
	case WardenWait:
		return nil
	case WardenTell, WardenReport:
		return wardenWordsFailures(ret)
	case WardenRecovery:
		if !validRecovery(offers, ret) {
			return []string{
				"fleet_recovery needs an offered run, a reason and a positive nextCheckSeconds within range",
			}
		}
		return nil
	case WardenLetRun, WardenRerun, WardenMove, WardenStop:
		return wardenRunFailures(ret, host, runs, hosts)
	}
	order := wardenChoiceOrder()
	names := make([]string, 0, len(order))
	for _, name := range order {
		names = append(names, string(name))
	}
	return []string{fmt.Sprintf(
		"choice %q is not one of %s", ret.Choice, strings.Join(names, ", "))}
}

// wardenWordsFailures returns the faults of a tell or a report: no cause, which names what it is about and decides
// whether it repeats, or no words.
func wardenWordsFailures(ret WardenReturn) []string {
	var failures []string
	if strings.TrimSpace(ret.Cause) == "" {
		failures = append(failures, fmt.Sprintf("%s names no cause", ret.Choice))
	}
	if strings.TrimSpace(ret.Words) == "" {
		failures = append(failures, fmt.Sprintf("%s has no words", ret.Choice))
	}
	return failures
}

// wardenRunFailures returns the faults of a let_run, rerun, move or stop of ret on host. The run must be one the wake
// names that is on host, it must name no task, and the choice must be one its kind is offered (wardenKindFailures). A
// let_run must name a delay above zero. A move must name a host other than host that hosts resolves, and must not be of
// a release step, which runs on the controller. A stop must name a reason.
func wardenRunFailures(
	ret WardenReturn, host string, runs map[string]grants.BoardRun, hosts hostexec.Hosts,
) []string {
	var failures []string
	run, named := runs[ret.Run]
	switch {
	case ret.Run == "":
		failures = append(failures, fmt.Sprintf("%s names no run", ret.Choice))
	case !named:
		failures = append(failures, fmt.Sprintf(
			"run %s is not a marked run on host %s that the wake names", ret.Run, host))
	case run.Task != "":
		failures = append(failures, fmt.Sprintf(
			"run %s names task %s, so it is ruled by its task's orchestrator", ret.Run, run.Task))
	}
	if named {
		failures = append(failures, wardenKindFailures(ret, run)...)
	}
	// A rerun names no argument beyond its run, so the run is all it needs.
	if ret.Choice == WardenLetRun && ret.NextCheckSeconds <= 0 {
		failures = append(failures, "let_run gives no nextCheckSeconds above zero, so it names no look")
	}
	if ret.Choice == WardenStop && ret.Reason == "" {
		failures = append(failures, "stop gives no reason")
	}
	if ret.Choice == WardenMove {
		if named && releaseStepArgv(run.Command) {
			failures = append(failures, fmt.Sprintf(
				"move is refused for run %s, a release step, which runs on the controller", ret.Run))
		}
		failures = append(failures, wardenMoveHostFailures(ret.Host, host, hosts)...)
	}
	return failures
}

// wardenKindFailures returns the faults of choosing ret on run, a run the wake names, for the kind of run it is. A stop
// is for a command run or a node check, and a release step may only let_run or rerun, as exceptionalChoices offers it.
// A command run is ruled by let_run or stop alone.
func wardenKindFailures(ret WardenReturn, run grants.BoardRun) []string {
	switch {
	case ret.Choice == WardenStop && run.Kind != grants.KindCommand && releaseStepArgv(run.Command):
		return []string{fmt.Sprintf(
			"stop is refused for run %s, a release step, which may let_run or rerun", ret.Run)}
	case ret.Choice == WardenStop && run.Kind != grants.KindCommand && run.Kind != grants.KindNodeCheck:
		return []string{fmt.Sprintf(
			"stop is for a command run or a node check, and run %s is a %s run", ret.Run, run.Kind)}
	case run.Kind == grants.KindCommand && ret.Choice != WardenLetRun && ret.Choice != WardenStop:
		return []string{fmt.Sprintf(
			"%s is not offered for command run %s, which may let_run or stop", ret.Choice, ret.Run)}
	}
	return nil
}

// wardenMoveHostFailures returns why host, the host a move names, is not a host a run on runHost can move to: none is
// named, it is the run's own host, or hosts does not resolve it. A nil hosts resolves no name.
func wardenMoveHostFailures(host, runHost string, hosts hostexec.Hosts) []string {
	if host == "" {
		return []string{"move names no host"}
	}
	if host == runHost {
		return []string{fmt.Sprintf("move names host %s, which is the run's own host", host)}
	}
	if hosts != nil {
		if _, err := hosts.Host(host); err == nil {
			return nil
		}
	}
	return []string{fmt.Sprintf("move names host %s, which orreryd does not resolve", host)}
}

// wardenReorderFailures returns the faults of a reorder of requests on host: none named, or one not waiting on host.
func wardenReorderFailures(requests []string, host string, waiting map[string]grants.WaitReason) []string {
	var failures []string
	if len(requests) == 0 {
		failures = append(failures, "reorder names no requests")
	}
	for _, id := range requests {
		if _, ok := waiting[id]; !ok {
			failures = append(failures, fmt.Sprintf("request %s is not waiting on host %s", id, host))
		}
	}
	return failures
}

// wardenAdmitFailures returns the faults of an admit on host: no requests, one not waiting on host, or one whose wait
// an admit does not waive (grants.AdmitWaives), and no reason. An admit waives what admission judges on a machine, so
// it does nothing for a request that waits on its pool's cap, its pool's members or the listing of a class: the fault
// says so, and that such a request runs once that wait ends, so the step can choose what does help it.
func wardenAdmitFailures(ret WardenReturn, host string, waiting map[string]grants.WaitReason) []string {
	var failures []string
	if len(ret.Requests) == 0 {
		failures = append(failures, "admit names no requests")
	}
	for _, id := range ret.Requests {
		reason, ok := waiting[id]
		switch {
		case !ok:
			failures = append(failures, fmt.Sprintf("request %s is not waiting on host %s", id, host))
		case !grants.AdmitWaives(reason):
			failures = append(failures, fmt.Sprintf(
				"request %s waits on %s, which admit does not waive: admit waives what the engine judges on a "+
					"machine (memory, cores, gpu, vram, settling, host unread, awaiting a fresh reading, and "+
					"unsized with no reading), so leave it out; it runs once that wait ends",
				id, orNone(string(reason))))
		}
	}
	if ret.Reason == "" {
		failures = append(failures, "admit gives no reason")
	}
	return failures
}

// wardenCancelFailures returns the faults of a cancel: no capture, or one not queued or running on host, and no reason.
func wardenCancelFailures(ret WardenReturn, host string, captures map[string]bool) []string {
	var failures []string
	switch {
	case ret.Capture == "":
		failures = append(failures, "cancel names no capture")
	case !captures[ret.Capture]:
		failures = append(failures,
			fmt.Sprintf("capture %s is not queued or running on host %s", ret.Capture, host))
	}
	if ret.Reason == "" {
		failures = append(failures, "cancel gives no reason")
	}
	return failures
}

// wardenAskFailures returns the faults of an ask: no epic, or one with no request on host, and no briefs or no question.
func wardenAskFailures(ret WardenReturn, host string, epics map[string]bool) []string {
	var failures []string
	switch {
	case ret.Epic == "":
		failures = append(failures, "ask names no epic")
	case !epics[ret.Epic]:
		failures = append(failures, fmt.Sprintf("epic %s has no request on host %s", ret.Epic, host))
	}
	if len(ret.Briefs) == 0 {
		failures = append(failures, "ask names no briefs")
	}
	if ret.Ask == "" {
		failures = append(failures, "ask has no question")
	}
	return failures
}
