package interpret

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// Store is the store a Runner reads an epic's rows through and writes its node runs, loops, parks and check node work
// through. *store.Store satisfies it.
type Store interface {
	Epics(ctx context.Context) ([]store.ChangeRow, error)
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	PlanStates(ctx context.Context) ([]store.EpicPlanState, error)
	EpicHistory(ctx context.Context, id string) (store.EpicHistory, error)
	OpenNodeRunStates(ctx context.Context) (map[string][]store.NodeRun, error)
	EpicFlow(ctx context.Context, id string) (store.EpicFlow, error)
	TriggerIDs(ctx context.Context, epic, prefix string) ([]string, error)
	StartNodes(ctx context.Context, epic string, runs []store.NodeRun, trigger *store.NodeTrigger, at time.Time) error
	StartCorrectionPlan(ctx context.Context, epic string, plan store.NodeRun, at time.Time) error
	StartGapRound(
		ctx context.Context, epic string, run store.NodeRun, triggers []store.NodeTrigger, turns []store.GapTurn,
		at time.Time,
	) error
	EndNodes(ctx context.Context, epic string, ends []store.NodeEnd, at time.Time) error
	EndNodesWaking(
		ctx context.Context, epic string, ends []store.NodeEnd, trigger store.NodeTrigger, at time.Time,
	) error
	NextRound(ctx context.Context, epic, path string, from int64) error
	RebuildTask(ctx context.Context, epic, path string, attempt int64) error
	ParkLoop(ctx context.Context, epic, path string, round int64, reason string, at time.Time) error
	ParkEpic(ctx context.Context, epic string, class store.ParkClass, reason string, at time.Time) error
	ParkNode(
		ctx context.Context, epic, path string, attempt int64, outcome, output string, class store.ParkClass,
		reason string, at time.Time,
	) error
	EndNodesTelling(ctx context.Context, epic string, ends []store.NodeEnd, tell string, at time.Time) error
	ClaimBatch(
		ctx context.Context, epic, path string, attempt int64, revision, refs, result string, tasks []int64,
	) error
	EndBatch(ctx context.Context, epic string, end store.BatchEnd, trigger *store.NodeTrigger, at time.Time) error
	RecordIntegrateRound(ctx context.Context, epic string, round store.IntegrateRound, at time.Time) error
	RecordGateTriage(ctx context.Context, epic string, triage store.GateTriage, at time.Time) error
	RecordFailure(ctx context.Context, rec store.FailureRecord, at time.Time) error
	ComposeIntegrateRound(
		ctx context.Context, epic, path string, attempt, task, round int64, commit, result string, at time.Time,
	) error
	FailIntegrateRound(
		ctx context.Context, epic, path string, attempt, task, round int64, failure, signature string, at time.Time,
	) error
	SwapIntegrateRunResult(
		ctx context.Context, epic, path string, attempt int64, was, result string, at time.Time,
	) (bool, error)
	RecordReproRuling(ctx context.Context, epic string, ruling store.ReproRuling, at time.Time) error
	ReproRulings(ctx context.Context, epic string) ([]store.ReproRuling, error)
	LabelledSteps(ctx context.Context, epic, task string) ([]store.StepRow, error)
	NodeRuns(ctx context.Context, epic string) ([]store.NodeRun, error)
	ParkEpicWaking(ctx context.Context, epic, reason string, trigger store.NodeTrigger, at time.Time) error
	EndPlanBuilt(ctx context.Context, epic string, ends []store.NodeEnd, at time.Time) error
	EndTakeMain(ctx context.Context, epic string, end store.TakeMainEnd, at time.Time) error
	EpicsTakingMain(ctx context.Context) (map[string]bool, error)
	PrepareNode(ctx context.Context, epic, path string, attempt int64, revision, refs string) error
	RecordNodeResult(ctx context.Context, epic, path string, attempt int64, result string) error
	CheckNodeRefs(ctx context.Context, epic, path string, attempt int64, tells []store.Tell, at time.Time) error
	ReleasePolicy(context.Context, string) ([]byte, error)
	GroupMerge(
		context.Context,
		store.ShippingEntry,
		string,
		func(store.NodeRun, []store.ReleaseRun) string,
	) (store.EpicFlow, error)
	ReleaseAuthority(context.Context, string, string, bool) (store.ReleaseAuthority, error)
	PrepareShipment(context.Context, store.Shipping, map[string]string, time.Time) error
	ReturnShipment(context.Context, store.Shipping, string, string, time.Time) error
	ReturnDisplacedPush(context.Context, store.Shipping, string, string, string, time.Time) error
	RecordShipmentStep(context.Context, store.Shipping, store.ReleaseRun) error
	ShippingContext(context.Context, []string) ([]store.ShippingLanding, []store.HostReport, error)
	ShippingQueue(context.Context, string, time.Time) ([]store.ShippingEntry, error)
	DecideShipping(context.Context, string, []store.ShippingEntry, store.Shipping, time.Time) error
	Shipping(context.Context, string) (store.Shipping, error)
	StartRelease(ctx context.Context, epic string, at time.Time) error
	ReplaceReleaseSteps(ctx context.Context, epic string, steps []store.EpicReleaseStep, then string) error
	StopRelease(ctx context.Context, epic, path string, attempt int64, reason string, at time.Time) error
	VerifyRelease(ctx context.Context, epic string, attempt int64, reason string, at time.Time) error
	SetEpicLanding(ctx context.Context, epic string, at time.Time) error
	ReplanRelease(
		ctx context.Context, epic, path string, attempt int64, plan store.NodeRun, trigger store.NodeTrigger,
		tell string, at time.Time,
	) error
	ReturnCandidate(ctx context.Context, epic string, release, engineer store.NodeRun,
		candidate, reviewer, reason string, at time.Time) (bool, error)
	ReplanReview(
		ctx context.Context, epic, path string, replan store.ReleaseRun, plan store.NodeRun,
		trigger store.NodeTrigger, tell string, at time.Time,
	) error
	ResumeReplannedRelease(ctx context.Context, epic, path string, attempt int64, at time.Time) error
	RecordRelease(ctx context.Context, epic string, run store.ReleaseRun) error
	RecordIntegratorRound(
		ctx context.Context, epic string, round store.ReleaseRun, replan bool, reviews []store.ReleaseRun,
	) error
	RecordCandidate(ctx context.Context, epic string, run store.ReleaseRun) error
	MarkCandidateStale(
		ctx context.Context, epic, path string, attempt int64, head, reason string, at time.Time,
	) error
	FreezeReview(ctx context.Context, epic, path string, attempt int64, revision string, at time.Time) error
	EndReview(
		ctx context.Context, epic, path string, attempt int64, output string, verdicts []store.ReviewVerdict,
		ledger []store.LedgerFinding, at time.Time,
	) error
	FreezeGapReview(ctx context.Context, epic, path string, attempt int64, revision string, at time.Time) error
	EndGapReview(
		ctx context.Context, epic, path string, attempt int64, output string, verdicts []store.ReviewVerdict,
		ledger []store.LedgerFinding, at time.Time,
	) error
	EndReviewRerun(
		ctx context.Context, epic string, end store.NodeEnd, verdict store.ReviewVerdict,
		findings []store.LedgerFinding, at time.Time,
	) error
	EndClosure(
		ctx context.Context, epic, path string, attempt int64, outcome, output string, round store.ReviewRound,
		closures []store.Closure, at time.Time,
	) error
	TellReviewStop(ctx context.Context, epic, step, reason string, at time.Time) error
	OpenAmendments(ctx context.Context) ([]store.EvidenceAmendment, error)
	SettleAmendment(ctx context.Context, epic string, seq int64, at time.Time) error
	StopAmendment(ctx context.Context, epic string, seq int64, reason string, at time.Time) error
	NodeCheck(ctx context.Context, id string) (store.NodeCheck, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	StepNodeChecks(ctx context.Context, step string) ([]store.NodeCheck, error)
	GateHistory(ctx context.Context, query store.GateHistoryQuery) ([]store.RecordedRun, error)
	CheckRun(ctx context.Context, check string) (store.RecordedRun, bool, error)
	SetReviewSlowdowns(ctx context.Context, epic, revision, slowdowns string) error
	HeldEpics(ctx context.Context) ([]store.HeldEpic, error)
	StartHeldEpic(ctx context.Context, read store.HeldEpic, base, why string, at time.Time) error
	TellDeliveryHold(ctx context.Context, read store.HeldEpic, text string, at time.Time) error
	AskHeldEpic(ctx context.Context, epic string, read store.HeldQuestion, text string, at time.Time) error
	OvertakeHeldQuestion(ctx context.Context, epic, why string, at time.Time) error
	TellEpic(ctx context.Context, epic string, tell store.Tell, at time.Time) error
	StallMark(ctx context.Context, epic string) (store.StallMark, error)
	LatestStall(ctx context.Context, epic string) (store.EpicStall, bool, error)
	WakeStall(ctx context.Context, epic, cause string, mark store.StallMark, at time.Time) error
	ParkStall(ctx context.Context, epic, reason string, mark store.StallMark, at time.Time) error
	StandingWaits(ctx context.Context) ([]store.Wait, error)
	StandingWait(ctx context.Context, epic string) (store.Wait, bool, error)
	WakeWait(ctx context.Context, epic string, seq int64, condition int, sight string, wake bool, at time.Time) error
	PassedReleaseRuns(ctx context.Context) (int64, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	StallsOfPark(ctx context.Context, epic string, park int64) ([]store.EpicStall, error)
	HaltStall(ctx context.Context, epic, tell string, mark store.StallMark, at time.Time) error
	RetryableRuns(ctx context.Context, epic string) (rerun, loops []string, err error)
	StartHostCall(ctx context.Context, call store.HostCall, at time.Time) (int64, error)
	EndHostCall(ctx context.Context, epic string, seq int64, end store.HostCallEnd, at time.Time) error
	OpenHostCalls(ctx context.Context) ([]store.HostCall, error)
	OpenHostCall(ctx context.Context, epic string) (store.HostCall, bool, error)
	HostCall(ctx context.Context, epic string, seq int64) (store.HostCall, bool, error)
	HostCallResult(ctx context.Context, epic, key string) (store.HostCall, bool, error)
	EndOpenHostCalls(ctx context.Context, reason string, at time.Time) error
	LedgerRepository(ctx context.Context, epic string) (string, error)
	FailureItems(ctx context.Context, filter store.FailureFilter) ([]store.FailureItem, error)
	KnownFailures(ctx context.Context, epic string) (store.LedgerSlice, error)
	ReleaseOrphanedBriefs(ctx context.Context, epic string) ([]store.EvidenceRun, error)
}

// Checks runs the check of a gate or command node run under a holder, once per id. *enginehost.NodeChecks satisfies it.
type Checks interface {
	Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error)
}

// Evidence runs the evidence item of a Requirement, or the item an evidence amendment asks a Requirement to hold, once per
// id. *enginehost.Evidence satisfies it.
type Evidence interface {
	RunItem(ctx context.Context, id, epic, item, revision, phase string, retried bool) (store.EvidenceRun, error)
	RunAmendment(
		ctx context.Context, id, epic, requirement string, spec evidence.Item, revision, phase string,
	) (store.EvidenceRun, error)
}

// Gatherers is woken for an epic whose gathering runs the stall check sent back to waiting, so a gatherer takes them.
// *enginehost.Gatherers satisfies it.
type Gatherers interface {
	Wake(ctx context.Context, epic string)
}

// Judges holds the judges of the judging evidence runs. A judge's start runs before its step is stored, and on a remote host
// it can take minutes, so the store cannot tell a judging run whose judge is starting from one nothing judges. The stall
// check asks Judging whether a judge of a judging run with no open judge step is under way in this process, and hands the
// runs nothing judges to TakeUpJudging, which judges each again and returns the ids it took up. *enginehost.Evidence
// satisfies it.
type Judges interface {
	Judging(run string) bool
	TakeUpJudging(ctx context.Context, runs []string) ([]string, error)
}

// Steps starts the read-only step of an agent node run. *enginehost.Steps satisfies it.
type Steps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
}

// The enginehost services satisfy the interfaces a Config takes for them.
var (
	_ Checks    = (*enginehost.NodeChecks)(nil)
	_ Evidence  = (*enginehost.Evidence)(nil)
	_ Gatherers = (*enginehost.Gatherers)(nil)
	_ Judges    = (*enginehost.Evidence)(nil)
	_ Steps     = (*enginehost.Steps)(nil)
)

// Planner is the planner the interpreter passes plan runs to and waits on at shutdown.
type Planner interface {
	Recover(ctx context.Context)
	PassOnly(ctx context.Context, open func(epic string) bool)
	WaitTurns()
}

// Builder is the build the interpreter passes build runs to. PassTasks carries out the build's actions for the open
// tasks among seqs of epic, and reports movement, deliberate waits and obstacles to the interpreter.
type Builder interface {
	PassTasks(ctx context.Context, id string, seqs []int64) store.BuildPass
}

// Reviewers reads the epic-stage reviewers enabled for an epic, and starts the step of one reviewer, verifier or closure
// verifier at a revision of the epic's repository. Start's doneGates are the checks of the Done gates that ran at
// revision, and its baseRun the epic's cost checks at its base: the gate output a reviewer that sets gate_output is given.
type Reviewers interface {
	Epic(epic store.ChangeRow) []kinds.Reviewer
	Start(
		ctx context.Context, epic store.ChangeRow, name, base, revision string, doneGates, baseRun []store.NodeCheck,
	) (enginehost.StepStart, error)
}

// Config configures a Runner. A nil Now means time.Now and a nil Getenv means os.Getenv. A nil Logger discards. Checks,
// Evidence and Steps carry out the work of check node runs, so a Runner that runs an epic with such nodes needs each of
// them. Reviewers and Ending carry the end-of-epic review: with both set, its review and closure kinds run, and without
// both an epic waits at its review node. Ending also ends the epics whose release is decided, so a Runner that runs a
// release needs it. StateDir is the state directory release steps' worktrees live under, so a Runner that runs a
// release step needs it.
type Config struct {
	ProofStages proof.StageService

	Store     Store
	Planner   Planner
	Builder   Builder
	Checks    Checks
	Evidence  Evidence
	Steps     Steps
	Reviewers Reviewers
	Ending    Ending
	StateDir  string
	// Gatherers is woken for an epic whose gathering runs nothing works on the stall check sends back to waiting (see
	// Runner.releaseHeld). A nil Gatherers sends none back, since nothing would take them, so the stall names them.
	Gatherers Gatherers
	// Judges is asked whether a judge of a judging evidence run is under way, and takes up the judging runs nothing judges
	// (see Runner.takeUpJudging). A nil Judges cannot tell a judge's start from none, so the stall check counts every
	// judging run as its judge's and takes none up.
	Judges Judges
	// Hosts resolves each epic's Host to the host its repository work runs on, which the build functions the Runner calls
	// are given. A nil Hosts is hostexec.LocalHosts.
	Hosts hostexec.Hosts
	// Controller is the name the controller's own host has in Hosts. A release step that does the controller's work
	// (releasestep.OnController) runs on that host, and reads its candidate there, whatever host its epic lives on.
	Controller string
	// WaitRefs reads the ref conditions of the standing waits from origin (see waitrefs.go). A nil WaitRefs refuses every
	// read, so a wait that holds a ref condition wakes the planner with that refusal.
	WaitRefs WaitRefs
	// OriginHead returns the commit origin's default branch names in repository, fetched on host, the host the held
	// epic lives on. A nil OriginHead is enginehost.FetchOriginHeadOn. A held epic starts from the commit it returns.
	OriginHead func(ctx context.Context, host hostexec.Host, repository string) (string, error)
	// HeldRetry is how long after a fetch or start of a held epic fails the Runner wakes to try that epic again. Zero means
	// one minute.
	HeldRetry time.Duration
	Getenv    func(string) string
	// Ticks is a test seam: when set, Run passes at start and then once at each value it receives, and wakes pass
	// nothing. Production leaves it nil.
	Ticks  <-chan time.Time
	Now    func() time.Time
	Logger *slog.Logger
	// Passed is a test seam: when set, Run calls it after each pass. Production leaves it nil.
	Passed func()
	// Drives is told of each host drive's start and end (see DriveEvent). A nil Drives is told nothing.
	Drives func(DriveEvent)
}

// Runner runs each epic's workflow over its node runs: it carries out the structural actions the decisions ask for,
// hands build runs to the builder and passes the planner for the epics whose plan run is running.
//
// The fields from signal down are the wakes Run passes on: mu guards them, and Wake, which any goroutine may call, sets
// them under mu only. signal is a one-slot channel Wake fills, and woken the epics to pass next. drives are the epics
// whose one host drive is under way (see driveHost), which mu guards too, and cancels holds the cancel of each such
// drive's work. stopped is set once the Runner stops its drives (see stopDrives), after which it starts none.
type Runner struct {
	proofStages enginehost.ProofStages

	store      Store
	planner    Planner
	builder    Builder
	checks     Checks
	evidence   Evidence
	steps      Steps
	reviewers  Reviewers
	ending     Ending
	gatherers  Gatherers
	judges     Judges
	stateDir   string
	hosts      hostexec.Hosts
	controller string
	originHead func(ctx context.Context, host hostexec.Host, repository string) (string, error)
	// limitOrigin bounds the read of origin's default branch a take main run's prepare makes (originLimit). A test
	// replaces it to end the context when git has stalled.
	limitOrigin func(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc)
	heldRetry   time.Duration
	afterFunc   func(time.Duration, func())
	getenv      func(string) string
	ticks       <-chan time.Time
	now         func() time.Time
	logger      *slog.Logger
	passed      func()
	listen      func(DriveEvent)
	kinds       map[string]kinds.Kind
	waitRefs    WaitRefs

	// The ref reads of the standing waits (see passRefs and readRef). passWaits alone reads these fields, on Run's goroutine:
	// refChecks is the check count each wait was last read at, refPhases, refReleased and refJudged what the last pass
	// that judged the waits saw (refMoment), and refLocks the lock of each checkout a read reads.
	refChecks   map[refKey]int64
	refPhases   map[string]string
	refReleased int64
	refJudged   bool
	refLocks    refLocks

	mu             sync.Mutex
	signal         chan struct{}
	woken          map[string]struct{}
	drives         map[string]chan struct{}
	building       map[string]*buildDrive
	cancels        map[string]context.CancelCauseFunc
	stopped        bool
	shippingTimers map[string]string
	shippingPeers  map[string][]string

	// heldMu guards heldPending, the Changes with a read retry armed (armReadRetry) that has not fired yet. The timer that
	// clears an epic's mark runs on its own goroutine.
	heldMu      sync.Mutex
	heldPending map[string]struct{}
	// heldFailed is, for each held epic whose start failed since its last start or success, what that failure was and
	// whether its steering conversation was told it (heldStartFailed). heldMu guards it.
	heldFailed map[string]heldFailure
	// The last unresolved release read at each Change, guarded by heldMu.
	releaseReads map[string]releaseReadFailure

	// startMu guards startFailed, the triage starts whose last try failed (recordTriageStart), and startRetry, the epics
	// whose triage start retry is armed (armTriageRetry).
	startMu     sync.Mutex
	startFailed map[triageStartKey]triageStartFailure
	startRetry  map[string]struct{}
}

// maxSteps is how many structural actions one pass carries out for an epic before the next pass continues from the
// rows the store then holds.
const maxSteps = 16

// builtinEpic is the workflow an epic with no pinned text runs.
const builtinEpic = "epic"

// New returns a Runner for cfg, with the plan, build, check, integrate and release kinds registered, and the review,
// closure and conclude kinds too when cfg has both Reviewers and Ending.
func New(cfg Config) *Runner {
	runner := &Runner{
		proofStages: enginehost.NewProofStages(cfg.ProofStages),

		store: cfg.Store, planner: cfg.Planner, builder: cfg.Builder, checks: cfg.Checks, evidence: cfg.Evidence,
		steps: cfg.Steps, reviewers: cfg.Reviewers, ending: cfg.Ending, gatherers: cfg.Gatherers,
		judges: cfg.Judges, stateDir: cfg.StateDir, hosts: cfg.Hosts, controller: cfg.Controller,
		originHead: cfg.OriginHead, limitOrigin: originLimit, heldRetry: cfg.HeldRetry, listen: cfg.Drives,
		getenv: cfg.Getenv, now: cfg.Now, logger: cfg.Logger, ticks: cfg.Ticks, passed: cfg.Passed,
		kinds: map[string]kinds.Kind{
			kindPlan:      kinds.Plan{},
			kindBuild:     kinds.Build{},
			kindGate:      kinds.Gate{},
			kindCommand:   kinds.Command{},
			kindEvidence:  kinds.Evidence{},
			kindOwned:     kinds.Owned{},
			kindAgent:     kinds.Agent{},
			kindCost:      kinds.Cost{},
			kindIntegrate: kinds.Integrate{},
			kindRelease:   kinds.Release{},
		},
		signal:      make(chan struct{}, 1),
		woken:       make(map[string]struct{}),
		drives:      make(map[string]chan struct{}),
		building:    make(map[string]*buildDrive),
		cancels:     make(map[string]context.CancelCauseFunc),
		heldPending: make(map[string]struct{}),
		waitRefs:    cfg.WaitRefs,
		refChecks:   make(map[refKey]int64),
		heldFailed:  make(map[string]heldFailure),
		startFailed: make(map[triageStartKey]triageStartFailure),
		startRetry:  make(map[string]struct{}),
	}
	if cfg.Reviewers != nil && cfg.Ending != nil {
		runner.kinds[reviewNodeKind] = kinds.Review{}
		runner.kinds[closureNodeKind] = kinds.Closure{}
		runner.kinds[concludeNodeKind] = kinds.Conclude{}
	}
	if runner.now == nil {
		runner.now = time.Now
	}
	if runner.getenv == nil {
		runner.getenv = os.Getenv
	}
	if runner.hosts == nil {
		runner.hosts = hostexec.LocalHosts()
	}
	if runner.waitRefs == nil {
		runner.waitRefs = noWaitRefs{}
	}
	if runner.originHead == nil {
		runner.originHead = enginehost.FetchOriginHeadOn
	}
	if runner.heldRetry == 0 {
		runner.heldRetry = defaultHeldRetry
	}
	runner.afterFunc = func(d time.Duration, f func()) {
		time.AfterFunc(d, f)
	}
	if runner.logger == nil {
		runner.logger = slog.New(slog.DiscardHandler)
	}
	if checks, ok := cfg.Checks.(*enginehost.NodeChecks); ok {
		checks.SetReleaseFence(runner.releaseLaunch)
	}
	return runner
}

// hostOf returns the Host epic lives on, which the Runner's hosts resolves by the epic's Host. A name that resolves to
// no Host is an error that names the epic.
func (r *Runner) hostOf(epic store.ChangeRow) (hostexec.Host, error) {
	host, err := r.hosts.Host(epic.Host)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", epic.ID, err)
	}
	return host, nil
}

// hostFor returns the Host the work of a release step of epic runs on: the controller's own host when controller is
// set, which is the host of a step that does the controller's work (releasestep.OnController), and the epic's host
// otherwise (hostOf). A controller name that hosts does not resolve is an error.
func (r *Runner) hostFor(epic store.ChangeRow, controller bool) (hostexec.Host, error) {
	if !controller {
		return r.hostOf(epic)
	}
	host, err := r.hosts.Host(r.controller)
	if err != nil {
		return nil, fmt.Errorf("host of the controller %s: %w", r.controller, err)
	}
	return host, nil
}

// Run ends the host calls a previous orreryd left under way that own no unsettled Work (see endOrphanedCalls), recovers
// the planner's turns a previous orreryd left running, then passes every open epic at once. With Config.Ticks set, it
// then passes every open epic once per value it receives. Without it, it passes the epics a Wake named since its last
// pass, each once in sorted order, and nothing on a clock of its own, until ctx ends. Config.Passed is called after
// each pass. When ctx ends, Run cancels the work of every drive under way (see stopDrives), waits for the planner's
// turns and returns.
func (r *Runner) Run(ctx context.Context) {
	r.endOrphanedCalls(ctx)
	r.planner.Recover(ctx)
	// The pass below reads every open epic, so a wake that came before it is covered by it.
	r.takeWoken()
	r.Pass(ctx)
	r.passDone()
	if r.ticks != nil {
		r.runTicks(ctx)
		return
	}
	r.runWakes(ctx)
}

// WaitDrives returns once no drive is under way. Run returns while a drive runs on (see driveHost), since a drive's host
// call outlives the pass. Stopping the Runner ends the drives too: Run cancels their work before it returns (see
// stopDrives), and each drive ends once its work returns. So a caller that closes the store after Run waits for the
// drives first: a drive's store writes must not land after the store closes.
func (r *Runner) WaitDrives() {
	for {
		r.mu.Lock()
		var done chan struct{}
		for _, d := range r.drives {
			done = d
			break
		}
		r.mu.Unlock()
		if done == nil {
			return
		}
		<-done
	}
}

// runTicks passes every open epic once per value Config.Ticks sends, until ctx ends, and then stops the drives and
// waits for the planner's turns.
func (r *Runner) runTicks(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			r.stopDrives()
			r.planner.WaitTurns()
			return
		case <-r.ticks:
		}
		r.Pass(ctx)
		r.passDone()
	}
}

// runWakes passes the epics woken since its last pass, each once, until ctx ends, and then stops the drives and waits
// for the planner's turns. It waits on a wake and on ctx. A wake that arrives during a pass is passed after it, since
// the signal it leaves is taken on the next turn of the loop. A pass never starts once ctx has ended.
func (r *Runner) runWakes(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
		case <-r.signal:
		}
		if ctx.Err() != nil {
			r.stopDrives()
			r.planner.WaitTurns()
			return
		}
		if woken := r.takeWoken(); len(woken) > 0 {
			// The held pass runs on every wake, so a wake that names only closed epics still passes: the close of a
			// predecessor is what starts a held epic.
			r.passEpics(ctx, r.openWoken(ctx, woken))
			r.passDone()
		}
	}
}

// passDone calls Config.Passed, when it is set, after a pass.
func (r *Runner) passDone() {
	if r.passed != nil {
		r.passed()
	}
}

// Pass drives each open evidence amendment once (see passAmendments), runs each epic's flow once, and then passes the
// planner once for the epics whose plan run was given its turn. Every open epic is passed. An epic whose flow does not
// load is parked once, if it is not parked already. The node runs of every open epic are read first, in one query, and
// an epic at rest (Rests) is not read again: an ended epic whose workflow has run to its end, or waits on its owner, has
// nothing to decide. When that read fails, every epic's flow is run.
func (r *Runner) Pass(ctx context.Context) {
	epics, err := r.store.Epics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list epics", "err", err)
		return
	}
	r.passEpics(ctx, epics)
}

// openWoken returns the epics woken names that are open, in the order woken gives them. An id that names no epic, or a
// closed one, is skipped, and a list that fails is logged and returns none.
func (r *Runner) openWoken(ctx context.Context, woken []string) []store.ChangeRow {
	epics, err := r.store.Epics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list epics", "err", err)
		return nil
	}
	byID := make(map[string]store.ChangeRow, len(epics))
	for _, epic := range epics {
		byID[epic.ID] = epic
	}
	open := make([]store.ChangeRow, 0, len(woken))
	for _, id := range woken {
		if epic, ok := byID[id]; ok && !store.IsClosedPhase(epic.Phase) {
			open = append(open, epic)
		}
	}
	for _, id := range r.shippingWakes(woken, byID) {
		open = append(open, byID[id])
	}
	return open
}

// restRead is what a pass reads once, for all its epics, to tell which of them are at rest: the states of the open node
// runs by epic, and the epics that hold a request to take origin's default branch that is not settled. known is false
// when either was not read, and then no epic is taken to be at rest.
type restRead struct {
	states map[string][]store.NodeRun
	taking map[string]bool
	known  bool
}

// readRests reads what tells the epics at rest apart (restRead). A read that fails is logged, and leaves every epic of
// the pass to be walked.
func (r *Runner) readRests(ctx context.Context) restRead {
	states, err := r.store.OpenNodeRunStates(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list node run states", "err", err)
		return restRead{}
	}
	taking, err := r.store.EpicsTakingMain(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list epics taking main", "err", err)
		return restRead{}
	}
	return restRead{states: states, taking: taking, known: true}
}

// resting reports whether epic, whose workflow is flow, is at rest by its open node runs (Rests). An epic with a
// request to take origin's default branch that is not settled is not at rest: the request starts its run at the epic's
// next quiet point, which the rows of a rest do not show.
func (read restRead) resting(epic store.ChangeRow, flow workflow.Workflow, reg map[string]kinds.Kind) bool {
	return read.known && !read.taking[epic.ID] &&
		Rests(flow, kinds.Rows{Epic: epic, Runs: read.states[epic.ID]}, reg)
}

// passEpics runs one pass over epics: the held pass first (see passHeld), then the standing waits of every epic (see
// passWaits), then their amendments, their flows, and the planner for those given a plan turn or planner-parked. Pass
// passes every listed epic, and a wake passes the open epics it names. The standing waits are judged whatever epics the
// pass names, so a wake that names only another epic, or only a closed one, still judges them. A closed epic and a held
// epic are passed over: neither has a flow decision or a planner pass. A held epic the held pass starts is passed by a later
// pass, once its drive has started it and woken it. A build drive allows planner wakes. Every drive defers structural
// work until it ends (see driveHost). The pass runs marked as the pass's
// (hostexec.WithPass), so a host call made in it outside a drive is visible to a guarded Hosts. Once the planner has been
// passed, each epic that started nothing and may stall is checked for a stall (see passStalls), with the rows its walk
// last decided on and the revision the pass left it at.
func (r *Runner) passEpics(ctx context.Context, epics []store.ChangeRow) {
	ctx = hostexec.WithPass(ctx)
	r.passHeld(ctx)
	r.passWaits(ctx)
	r.passAmendments(ctx, epics)
	rests := r.readRests(ctx)
	taskWoken := r.taskParkWakes(ctx)
	planned := make(map[string]bool)
	var candidates []stallable
	for _, epic := range epics {
		if store.IsClosedPhase(epic.Phase) || epic.Phase == store.PhaseHeld {
			continue
		}
		// A planner park wakes the planner even when no plan run was given its turn, since no node runs on a parked epic.
		// So does a task park whose wake trigger is pending (see taskParkWakes).
		plannerParked := (epic.Parked != "" && !epic.ParkClass.HeldFromPlanner()) || taskWoken[epic.ID]
		if b := r.activeBuild(epic.ID); b != nil {
			// The build still owns the branch. No structural action or stall
			// check may race it. The planner claims from current store state.
			turn := r.updateBuild(ctx, epic, b)
			planned[epic.ID] = plannerParked || turn
			continue
		}
		if r.busy(ctx, epic.ID) {
			continue
		}
		flow, loadErr := loadFlow(epic)
		if loadErr != nil {
			r.parkUnloaded(ctx, epic, loadErr)
			continue
		}
		var walked flowWalk
		if !rests.resting(epic, flow, r.kinds) {
			walked = r.walkFlow(ctx, epic, flow)
		}
		if walked.planTurn || plannerParked {
			planned[epic.ID] = true
		}
		// An epic that started nothing and may stall is checked for one: an idle one is parked or woken (see stallCheck),
		// whether or not a plan run is running. Any other epic is not read for a stall. The check judges the epic only
		// at the revision the pass left it at: the one its walk last decided on, or the one it was listed at when the
		// pass did not walk it.
		candidates = walked.appendStall(candidates, epic)
	}
	r.planner.PassOnly(ctx, func(epic string) bool { return planned[epic] })
	r.passStalls(ctx, candidates)
}

func (w flowWalk) appendStall(candidates []stallable, epic store.ChangeRow) []stallable {
	if w.started || !mayStall(epic) {
		return candidates
	}
	revision := epic.Revision
	if w.decided != nil {
		revision = w.decided.Epic.Revision
	}
	return append(candidates, stallable{epic: epic.ID, revision: revision, decided: w.decided})
}

// taskParkWakes returns the ids of the epics that hold a task park whose wake trigger is pending, so the planner has
// not yet claimed the trigger the park added to wake it. A task park is kept on its task, which store.Epics does not
// read, so the epics read are the ones PlanStates lists: an epic with no pending trigger has no pending wake. Each is
// read for its tasks, and for its triggers when one of its tasks holds a park. A read that fails is logged, and its
// epic is not woken this pass.
func (r *Runner) taskParkWakes(ctx context.Context) map[string]bool {
	woken := make(map[string]bool)
	states, err := r.store.PlanStates(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list plan states", "err", err)
		return woken
	}
	for _, state := range states {
		epic, readErr := r.store.Epic(ctx, state.Epic)
		if readErr != nil {
			r.logger.ErrorContext(ctx, "read epic for its task parks", "epic", state.Epic, "err", readErr)
			continue
		}
		var wakes []string
		for _, task := range epic.Tasks {
			if task.Park.Parked() {
				wakes = append(wakes, task.Park.Wake)
			}
		}
		if len(wakes) == 0 {
			continue
		}
		history, historyErr := r.store.EpicHistory(ctx, state.Epic)
		if historyErr != nil {
			r.logger.ErrorContext(ctx, "read triggers for task parks", "epic", state.Epic, "err", historyErr)
			continue
		}
		if slices.ContainsFunc(history.Triggers, func(trigger store.EpicTrigger) bool {
			return trigger.State == triggerPending && slices.Contains(wakes, trigger.ID)
		}) {
			woken[state.Epic] = true
		}
	}
	return woken
}

// parkUnloaded parks epic as an orchestrator park with the reason its flow did not load, unless it is parked already, so
// a broken pinned text parks its epic once.
func (r *Runner) parkUnloaded(ctx context.Context, epic store.ChangeRow, cause error) {
	if epic.Parked != "" {
		return
	}
	reason := cause.Error()
	if err := r.store.ParkEpic(ctx, epic.ID, store.ParkClassOrchestrator, reason, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "park epic with unloadable workflow", "epic", epic.ID, "err", err)
		return
	}
	r.logger.WarnContext(ctx, "epic parked: its workflow did not load", "epic", epic.ID, "reason", reason)
}

// passFlow reports whether the flow walk of epic gave its plan run its turn (see walkFlow).
func (r *Runner) passFlow(ctx context.Context, epic store.ChangeRow, flow workflow.Workflow) bool {
	return r.walkFlow(ctx, epic, flow).planTurn
}

// flowWalk is what a flow walk did for an epic (see walkFlow): whether it gave the epic's plan run its turn, whether it
// started anything for the epic, and the rows its last decision was made on, which is nil when it made none.
type flowWalk struct {
	planTurn, started bool
	decided           *store.EpicFlow
}

// walkFlow carries out the actions flow asks for on epic. It reports whether epic's plan run was given its turn, and
// whether the pass started anything for epic: a structural action carried out, a host drive started, or a build run
// handed to the builder (see deliver). Each structural action is carried out and the rows read again, at most maxSteps
// times. A structural action whose work reaches the epic's host is not carried out by the pass: it starts the epic's
// host drive (see driveHost), and the walk ends there, since the drive decides the epic when it ends. Once a decision
// has no structural action, its build runs go to the builder as the epic's drive, and the walk ends there too. An epic
// that the rows show closed is left with nothing carried out: a close that lands while the pass carries out an action,
// such as a batch's prepare, ends the epic's running runs, and the walk would read the plan run it ended as a node that
// ended and start the node after it. A walk that fails has not decided the epic, so it counts as started, and the stall
// check leaves the epic to a later pass. So does a walk whose decision waits on a host read (see decide): the read's
// drive is started, and the epic waits undecided for the pass. A triage start that failed the same way again with the
// epic unchanged starts nothing, so its walk counts as started nothing and the stall check judges the epic (see
// repeatedTriageStart). The walk also returns the rows its last decision read, so the stall check judges the epic on the
// rows the walk left it as it was on, as well as on the rows it reads itself.
func (r *Runner) walkFlow(ctx context.Context, epic store.ChangeRow, flow workflow.Workflow) flowWalk {
	var done flowWalk
	for range maxSteps {
		read, acts, decided, err := r.decide(ctx, epic.ID, flow)
		if err != nil {
			r.logger.ErrorContext(ctx, "decide epic", "epic", epic.ID, "err", err)
			return flowWalk{started: true}
		}
		if !decided {
			return flowWalk{started: true}
		}
		done.decided = &read
		if store.IsClosedPhase(read.Epic.Phase) {
			return done
		}
		act, structural := firstStructural(acts)
		if !structural {
			planTurn, started, deliverErr := r.deliver(ctx, read, acts)
			if deliverErr != nil {
				r.logger.ErrorContext(ctx, "start build drive", "epic", epic.ID, "err", deliverErr)
				return flowWalk{planTurn: planTurn, started: true}
			}
			done.planTurn, done.started = planTurn, done.started || started
			return done
		}
		var next bool
		if done, next = r.walkStructural(ctx, read, act, done); !next {
			return done
		}
	}
	r.logger.WarnContext(ctx, "interpret pass reached its step limit", "epic", epic.ID, "steps", maxSteps)
	return flowWalk{started: true}
}

// walkStructural carries out act, the structural action the walk reached on read, and returns the walk's result with act's
// effect in done, and whether the walk goes on to the next action. A triage start whose last try failed the same way
// again, with nothing in the epic moved since, starts nothing, so the walk ends with nothing started and the stall check
// judges the epic (see repeatedTriageStart). A host action's drive ends the walk, and so does a failure, which counts as
// started. The drive of a take main run whose refusal the planner was told gives the planner its turn as well
// (refusedTakeMain).
func (r *Runner) walkStructural(ctx context.Context, read store.EpicFlow, act Action, done flowWalk) (flowWalk, bool) {
	repeated, repeatErr := r.repeatedTriageStart(ctx, read.Epic.ID, act)
	if repeatErr != nil {
		r.logger.ErrorContext(
			ctx,
			"read a failed triage start",
			"epic",
			read.Epic.ID,
			"action",
			act.Kind,
			"err",
			repeatErr,
		)
		return flowWalk{started: true}, false
	}
	if repeated {
		return done, false
	}
	if hostWork(act) {
		told, toldErr := r.refusedTakeMain(ctx, read.Epic.ID, act)
		if toldErr != nil {
			r.logger.ErrorContext(ctx, "read a refused take main", "epic", read.Epic.ID, "err", toldErr)
		}
		done.planTurn = told
		started, driveErr := r.driveHost(ctx, read, hostCallName(act), func(ctx context.Context) error {
			return r.carry(ctx, read.Epic, act)
		})
		if driveErr != nil {
			r.logger.ErrorContext(ctx, "start host call", "epic", read.Epic.ID, "action", act.Kind, "err", driveErr)
			return flowWalk{started: true}, false
		}
		done.started = started
		return done, false
	}
	if err := r.carry(ctx, read.Epic, act); err != nil {
		r.logger.ErrorContext(ctx, "carry out node action", "epic", read.Epic.ID, "action", act.Kind, "err", err)
		return flowWalk{started: true}, false
	}
	done.started = true
	return done, true
}

// decide reads the rows of epic in one read, and then the epic's stall mark, which conclude compares with each gap's last
// turn. It returns the rows as read, whose epic the actions are carried out for, and the actions flow asks for on the
// rows, with decided set. The stranded tasks of the epic are read only when one of its tasks waits on dependencies, since
// only a build that waits on a dependency reads them (awaitsDependencies). That read is a host read (strandedRead): when
// no result is stored for the rows, its drive is started and decide makes no decision, with decided false, so the epic
// waits undecided for this pass.
func (r *Runner) decide(
	ctx context.Context,
	epic string,
	flow workflow.Workflow,
) (store.EpicFlow, []Action, bool, error) {
	read, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return store.EpicFlow{}, nil, false, fmt.Errorf("read epic %s: %w", epic, err)
	}
	rows := flowRows(read)
	rows.Mark, err = r.store.StallMark(ctx, epic)
	if err != nil {
		return store.EpicFlow{}, nil, false, fmt.Errorf("read stall mark of epic %s: %w", epic, err)
	}
	labeled, err := r.checkRunSteps(ctx, epic, read.Runs)
	if err != nil {
		return store.EpicFlow{}, nil, false, err
	}
	rows.Steps = append(rows.Steps, labeled...)
	if awaitsDependencies(read.Epic.Tasks) {
		stranded, ready, strandedErr := r.strandedRead(ctx, read)
		if strandedErr != nil {
			return store.EpicFlow{}, nil, false, fmt.Errorf("read stranded tasks of epic %s: %w", epic, strandedErr)
		}
		if !ready {
			return read, nil, false, nil
		}
		rows.Stranded = stranded
		rows.Woken, err = r.store.TriggerIDs(ctx, epic, kinds.LostTriggerPrefix)
		if err != nil {
			return store.EpicFlow{}, nil, false, fmt.Errorf(
				"read the lost-dependency triggers of epic %s: %w",
				epic,
				err,
			)
		}
	}
	if r.reviewers != nil {
		rows.Reviewers, err = reviewersWithCost(r.reviewers.Epic(read.Epic), read.Review)
		if err != nil {
			return store.EpicFlow{}, nil, false, fmt.Errorf("reviewers of epic %s: %w", epic, err)
		}
	}
	return read, Decide(flow, rows, r.kinds), true, nil
}

// strandedRead returns the stranded tasks of read's epic (startStranded), as a host read on the epic's host (hostRead)
// stored under the key of its inputs (strandedKey). ready is false while no result is stored for those inputs: the read's
// drive is started, and the epic waits for it.
func (r *Runner) strandedRead(ctx context.Context, read store.EpicFlow) (seqs []int64, ready bool, err error) {
	key, err := strandedKey(read)
	if err != nil {
		return nil, false, err
	}
	result, ready, err := r.hostRead(ctx, read.Epic, "stranded tasks", key,
		func(ctx context.Context, host hostexec.Host) ([]byte, error) {
			stranded, readErr := startStranded(ctx, host, read.Epic, read.Runs)
			if readErr != nil {
				return nil, readErr
			}
			return json.Marshal(stranded)
		})
	if err != nil || !ready {
		return nil, ready, err
	}
	if err = json.Unmarshal(result, &seqs); err != nil {
		return nil, false, fmt.Errorf("decode the stored stranded tasks of epic %s: %w", read.Epic.ID, err)
	}
	return seqs, true, nil
}

// strandedInputs is what the stranded read of an epic depends on, as strandedKey encodes it: the epic's bases, each task's
// seq, status, batch and reopen time, and each integrate run's path, state, outcome, start and result. These are the rows
// startStranded reads, with the epic's bases that a fresh task starts from. Other node runs are not read, so a build that
// starts or ends does not change the key.
type strandedInputs struct {
	Base       string              `json:"base"`
	StoredBase string              `json:"storedBase"`
	Candidate  string              `json:"candidate"`
	Tasks      []strandedTaskInput `json:"tasks"`
	Runs       []strandedRunInput  `json:"runs"`
}

// strandedTaskInput is the part of a task the stranded read reads: its seq, status, batch and when a send_back last
// reopened it (reopenedAt).
type strandedTaskInput struct {
	Seq      int64     `json:"seq"`
	Status   string    `json:"status"`
	Batch    string    `json:"batch"`
	Reopened time.Time `json:"reopened"`
}

// strandedRunInput is the part of an integrate run the stranded read reads.
type strandedRunInput struct {
	Path    string    `json:"path"`
	State   string    `json:"state"`
	Outcome string    `json:"outcome"`
	Result  string    `json:"result"`
	Started time.Time `json:"started"`
}

// strandedKey returns the key the stranded read of read's epic is stored under: the hex sha256 of its strandedInputs. A
// result stored under a key is the read's result for those inputs and no others, since any change to one of them gives a
// new key, so a later pass that finds the same inputs reads the stored result, and one that finds other inputs starts the
// read again.
func strandedKey(read store.EpicFlow) (string, error) {
	inputs := strandedInputs{Base: read.Epic.Base, StoredBase: read.Epic.StoredBase, Candidate: read.Epic.Candidate}
	for _, task := range read.Epic.Tasks {
		inputs.Tasks = append(inputs.Tasks, strandedTaskInput{
			Seq: task.Seq, Status: task.Status, Batch: task.Batch, Reopened: reopenedAt(task).UTC(),
		})
	}
	for _, run := range read.Runs {
		if run.Kind != kindIntegrate {
			continue
		}
		inputs.Runs = append(inputs.Runs, strandedRunInput{
			Path: run.Path, State: run.State, Outcome: run.Outcome, Result: run.Result, Started: run.Started.UTC(),
		})
	}
	encoded, err := json.Marshal(inputs)
	if err != nil {
		return "", fmt.Errorf("encode the inputs of the stranded read of epic %s: %w", read.Epic.ID, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

// awaitsDependencies reports whether one of tasks is open, has not started and depends on other tasks. A build of such
// a task waits on them, and reads the stranded tasks of its epic (kinds.Rows.Stranded) and the lost-dependency triggers
// it holds (kinds.Rows.Woken).
func awaitsDependencies(tasks []store.ChangeTask) bool {
	return slices.ContainsFunc(tasks, func(task store.ChangeTask) bool {
		return task.Status == taskOpen && task.Build.Stage == "" && task.Build.Attempt == 0 && len(task.DependsOn) > 0
	})
}

// flowRows returns the rows a kind reads of the epic read holds, with no reviewers and no clock.
func flowRows(read store.EpicFlow) kinds.Rows {
	return kinds.Rows{
		Epic: read.Epic, Runs: read.Runs, Checks: read.Checks, Evidence: read.Evidence, Steps: read.Steps,
		Pending: read.Pending, Actions: read.Actions, Releases: read.Releases, Review: read.Review,
		GapTurns: read.GapTurns, Unresolvable: read.Unresolvable, Reruns: read.Reruns, Rounds: read.Rounds,
		Rulings: read.Rulings,
		Triages: read.Triages,
		Takes:   read.Takes,
	}
}

// firstStructural returns the first action that changes a node run, and whether acts has one. A run action only hands
// a node run to its kind, so it changes none.
func firstStructural(acts []Action) (Action, bool) {
	for _, act := range acts {
		if act.Kind != ActRun {
			return act, true
		}
	}
	return Action{}, false
}

// carry writes one structural action of epic to the store at the runner's clock. Its work is carried out on the epic as
// the action was decided.
func (r *Runner) carry(ctx context.Context, epic store.ChangeRow, act Action) error {
	at := r.now()
	var err error
	switch act.Kind {
	case ActStart:
		err = r.store.StartNodes(ctx, epic.ID, act.Runs, act.Trigger, at)
	case ActEnd:
		err = r.carryEnd(ctx, epic, act, at)
	case ActRound, ActPark, ActParkNode, ActRebuild:
		err = r.moveRun(ctx, epic.ID, act, at)
	case ActWake:
		err = r.store.StartNodes(ctx, epic.ID, nil, act.Trigger, at)
	case ActParkEpic:
		err = r.store.ParkEpicWaking(ctx, epic.ID, act.Reason, *act.Trigger, at)
	case ActBatch:
		err = r.settleBatch(ctx, epic, act, at)
	case ActTakeMain:
		err = r.endTakeMain(ctx, epic, act, at)
	case ActStopTry, ActReview, ActGapReview, ActClosure, ActConclude, ActGapRound, ActRerun:
		return r.carryReview(ctx, epic.ID, act, at)
	case ActWork:
		if act.NodeKind == gapReviewNodeKind {
			err = r.gapReviewWork(ctx, epic, act, at)
		} else {
			err = r.work(ctx, epic, act, at)
		}
	default:
		return fmt.Errorf("action %s changes no node run", act.Kind)
	}
	if err != nil {
		return fmt.Errorf("%s of epic %s: %w", act.Kind, epic.ID, err)
	}
	return nil
}

// carryEnd writes the end act names of epic at at, in the form it takes: a plan that built the epic, an end that wakes
// the planner, an end that tells the owner, or a plain end. Once the end is written, the failures act carries are
// recorded in the ledger, best-effort (recordFailures); a write that fails returns its error and records nothing.
func (r *Runner) carryEnd(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	var err error
	switch {
	case act.Built:
		err = r.store.EndPlanBuilt(ctx, epic.ID, act.Ends, at)
	case act.Trigger != nil:
		err = r.store.EndNodesWaking(ctx, epic.ID, act.Ends, *act.Trigger, at)
	case act.Tell != "":
		err = r.store.EndNodesTelling(ctx, epic.ID, act.Ends, act.Tell, at)
	default:
		err = r.store.EndNodes(ctx, epic.ID, act.Ends, at)
	}
	if err != nil {
		return fmt.Errorf("write the end: %w", err)
	}
	r.recordFailures(ctx, act.Failures, at)
	return nil
}

// moveRun writes one action of epic that moves a single node run at act's path, at at: the next round of a loop, the park
// of a loop or of a node run, or the rebuild of a build run whose task is open again.
func (r *Runner) moveRun(ctx context.Context, epic string, act Action, at time.Time) error {
	var err error
	switch act.Kind {
	case ActRound:
		err = r.store.NextRound(ctx, epic, act.Path, act.Round)
	case ActPark:
		err = r.store.ParkLoop(ctx, epic, act.Path, act.Round, act.Reason, at)
	case ActParkNode:
		err = r.store.ParkNode(
			ctx, epic, act.Path, act.Attempt, act.Outcome, act.Output, store.ParkClassNode, act.Reason, at,
		)
	case ActRebuild:
		err = r.store.RebuildTask(ctx, epic, act.Path, act.Attempt)
	default:
		return fmt.Errorf("action %s moves no node run", act.Kind)
	}
	if err != nil {
		return fmt.Errorf("move node run %s: %w", act.Path, err)
	}
	return nil
}

// carryReview writes one review action of epic to the store at at: the held stop of a review step's try, which tells
// the owner and never pauses the epic, the verdicts and ledger of a review run, the verdicts and ledger of a gap
// round's review run, which leave the epic's phase as it is, the round and closures of a closure run, the ending of a
// conclusion run, the gap round a conclusion starts, or the end of a rerun run with the verdict and findings its
// reviewer settled, which replace the reviewer's stored verdict and findings.
func (r *Runner) carryReview(ctx context.Context, epic string, act Action, at time.Time) error {
	var err error
	switch act.Kind {
	case ActGapRound:
		err = r.store.StartGapRound(ctx, epic, act.Runs[0], act.Triggers, act.GapTurns, at)
	case ActStopTry:
		err = r.store.TellReviewStop(ctx, epic, act.IDs[0], act.Reason, at)
	case ActReview:
		err = r.store.EndReview(ctx, epic, act.Path, act.Attempt, act.Output, act.Verdicts, act.Ledger, at)
	case ActGapReview:
		err = r.store.EndGapReview(ctx, epic, act.Path, act.Attempt, act.Output, act.Verdicts, act.Ledger, at)
	case ActRerun:
		err = r.store.EndReviewRerun(
			ctx, epic, store.NodeEnd{Path: act.Path, Outcome: outcomePassed, Output: act.Output}, act.Verdicts[0],
			act.Ledger, at,
		)
	case ActClosure:
		err = r.store.EndClosure(
			ctx, epic, act.Path, act.Attempt, act.Outcome, act.Output, act.ReviewRound, act.Closures, at,
		)
	case ActConclude:
		err = r.conclude(ctx, epic, act, at)
	default:
		return fmt.Errorf("action %s is no review action", act.Kind)
	}
	if err != nil {
		return fmt.Errorf("%s of epic %s: %w", act.Kind, epic, err)
	}
	return nil
}

// conclude ends epic at the phase act names, with act's output as its ending body, and ends the conclusion run at act's
// path passed, in one write. An ending with gaps also opens act's question for the owner. Split in two, a kill after
// the ending and before the run's end, with a release moving the phase on in between, left the run running: the next
// pass decided the ending again and ended the epic a second time.
func (r *Runner) conclude(ctx context.Context, epic string, act Action, at time.Time) error {
	ends := []store.NodeEnd{{Path: act.Path, Outcome: outcomePassed, Output: act.Output}}
	var err error
	if act.Phase == phaseEndedWithGaps {
		err = r.ending.EndEpicWithGaps(ctx, epic, act.Output, act.Question, ends, at)
	} else {
		err = r.ending.EndEpic(ctx, epic, act.Phase, act.Output, ends, at)
	}
	if err != nil {
		return fmt.Errorf("end epic %s and its conclusion run %s: %w", epic, act.Path, err)
	}
	return nil
}

func buildRuns(acts []Action) (planTurn bool, seqs []int64) {
	for _, act := range acts {
		if act.Kind != ActRun {
			continue
		}
		switch act.NodeKind {
		case kindPlan:
			planTurn = true
		case kindBuild, store.EngineerRun:
			seqs = append(seqs, act.Task)
		}
	}
	return planTurn, seqs
}

// Only forward runs authorized by a fresh decision. The active drive still
// owns every effect. Structural actions wait for its retained wake, as does
// a decision that needs a host read whose result is not stored yet.
func (r *Runner) updateBuild(ctx context.Context, epic store.ChangeRow, b *buildDrive) bool {
	flow, err := loadFlow(epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "load active build workflow", "epic", epic.ID, "err", err)
		return false
	}
	read, acts, decided, err := r.decide(ctx, epic.ID, flow)
	if err != nil {
		r.logger.ErrorContext(ctx, "decide active build", "epic", epic.ID, "err", err)
		return false
	}
	if !decided {
		return hasRunningPlan(read.Runs)
	}
	turn, seqs := buildRuns(acts)
	if _, structural := firstStructural(acts); structural || len(seqs) == 0 {
		return turn
	}
	// The pass is the sole sender. Coalesce a burst to its latest snapshot.
	select {
	case <-b.updates:
	default:
	}
	b.updates <- build.TaskUpdate{Change: read.Epic, Tasks: seqs}
	return turn
}

// deliver hands the build runs of acts to the builder as the epic's drive (see driveHost), so the builder's pass, its
// branch read and its step starts run off the pass, and a host that hangs holds only this epic. The drive wakes the
// epic when the builder reports that it moved the build (see Builder). It reports whether acts gives a plan run its
// turn, and whether the drive started, which starts the pass's work for the epic. A plan run's turn is not counted as a
// start: a running plan run is given its turn on every pass, and the planner claims one only for a pending trigger,
// which the stall check reads as a reason the epic is not idle (see stallIdle).
func (r *Runner) deliver(ctx context.Context, read store.EpicFlow, acts []Action) (planTurn, started bool, err error) {
	planTurn, seqs := buildRuns(acts)
	if len(seqs) == 0 {
		return planTurn, false, nil
	}
	epic := read.Epic.ID
	b := &buildDrive{updates: make(chan build.TaskUpdate, 1)}
	started, err = r.startDrive(ctx, drive{
		epic:    epic,
		host:    read.Epic.Host,
		decided: read.Epic.Revision,
		call:    hostCallName(Action{Kind: ActRun, NodeKind: kindBuild}),
		build:   b,
		work: func(ctx context.Context) ([]byte, error) {
			ctx = build.WithTaskUpdates(ctx, read.Epic, b.updates)
			b.report = r.builder.PassTasks(ctx, epic, seqs)
			report := &b.report
			if report.Problem != "" {
				for _, task := range read.Epic.Tasks {
					if slices.Contains(seqs, task.Seq) &&
						!slices.ContainsFunc(
							report.Tasks,
							func(o store.BuildObservation) bool { return o.Task == task.Seq },
						) {
						report.Tasks = append(report.Tasks, build.Observation(task, read.Epic.Base, report.Problem, ""))
					}
				}
			}
			return nil, nil
		},
	})
	return planTurn, started, err
}

// loadFlow returns the flow epic runs. An epic with no pinned text runs the built-in epic. Any other epic runs its
// pinned text, which must hash to its pinned sha256 and parse and check. A failure is an error that names the
// workflow.
func loadFlow(epic store.ChangeRow) (workflow.Workflow, error) {
	pin := epic.Workflow
	if pin.Text == "" {
		built, err := workflow.Load(builtinEpic, noRepoFile)
		if err != nil {
			return workflow.Workflow{}, fmt.Errorf("workflow %s: %w", builtinEpic, err)
		}
		return built.Workflow, nil
	}
	flow, err := parsePinned(pin)
	if err != nil {
		return workflow.Workflow{}, fmt.Errorf("workflow %s: %w", pin.Name, err)
	}
	return flow, nil
}

// parsePinned returns the workflow of pin's text once the text is checked against pin's sha256, parsed as the file
// pinned/<name>.yaml and checked.
func parsePinned(pin store.EpicWorkflow) (workflow.Workflow, error) {
	sum := sha256.Sum256([]byte(pin.Text))
	if got := hex.EncodeToString(sum[:]); got != pin.SHA256 {
		return workflow.Workflow{}, fmt.Errorf("text sha256 %s does not match the pinned %s", got, pin.SHA256)
	}
	flow, err := workflow.Parse("pinned/"+pin.Name+".yaml", []byte(pin.Text))
	if err != nil {
		return workflow.Workflow{}, fmt.Errorf("parse text: %w", err)
	}
	if err = workflow.Check(flow); err != nil {
		return workflow.Workflow{}, fmt.Errorf("check text: %w", err)
	}
	return flow, nil
}

// noRepoFile is the reader of a load that has no repository file, so the built-in workflow is the one read.
func noRepoFile(string) ([]byte, bool, error) {
	return nil, false, nil
}
