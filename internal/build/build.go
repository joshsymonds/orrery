package build

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// The units a task's build runs, in order: red at its base, one implementer, green at its commit, then the review
// gates and the verification of their findings. A closure-kind task runs no red and no green: its build is the one
// implementer, then the review gates and the verification of their findings. StageOrchestrate is the unit an
// implementer's request runs between implement and the decision on it: one orchestrator step. A design task runs one
// more unit after its last review gate: StageDesign, the design judge's step that checks it against the contract.
const (
	StageRed         = "red"
	StageImplement   = "implement"
	StageOrchestrate = "orchestrate"
	StageGreen       = "green"
	StageReview      = "review"
	StageVerify      = "verify"
	StageDesign      = "design"
)

// unitRepro is the unit a test item's green stage runs first: its reproduction at the commit, under the derived id of
// the unit.
const unitRepro = "repro"

// unitReproJudge is the unit a test item's green stage runs after a reproduction that exited 0 without timing out, and
// before its green run: one judge step that rules whether the reproduction contradicts red, under the derived id of the
// judge (reproJudgeID).
const unitReproJudge = "reprojudge"

// HeldStopped is a build the owner stopped, and HeldParked one that parked for the owner to answer. HeldWaiting is a
// build an orchestrator's decision holds until an integrate batch has taken each task it waits for, and HeldAsked one
// that waits on the owner's answer to the orchestrator's question.
const (
	HeldStopped = "stopped"
	HeldParked  = "parked"
	HeldWaiting = "waiting"
	HeldAsked   = "asked"
)

// ReviewUnreviewed is an accepted task whose review gates did not run, and ReviewReviewed one whose gates passed.
const (
	ReviewUnreviewed = "unreviewed"
	ReviewReviewed   = "reviewed"
)

// View is what Decide reads of one open task: the epic and whether it is paused or parked, whether the task's own park
// stands (TaskParked, where Parked is the epic's park slot), its review gates, whether the reviewer at its gate
// position has verify off, the task, its branch, the epic's candidate, the step and evidence
// run of its current unit when they exist, the reproduction check of a test item's green unit when it exists, the HEAD
// of the worktree an ended implementer step ran in (read for an implement unit whose step ended, and for an
// orchestrate unit whose step ended done) and Tree, the tree that HEAD holds, which the no-progress keys compare, since
// a commit that changes no file (an amend, an empty commit, a revert to the same tree) is no progress, and the ref
// moves the implementer's step made. Earlier are the evidence runs of a red or green unit at each rerun before its
// current one, at the same attempt, that are stored and current, and ReproEarlier the reproductions of a test item's
// green unit there, both read only when the unit's current run or reproduction exited store.EnvironmentExit, so it
// is compared with every earlier run of the unit (environmentRepeated, reproEnvironmentRepeated).
// Returned is the implementer step whose end an orchestrate unit decides. Peers are the epic's tasks as a request reads
// them, read for an orchestrate unit whose step ended and for a waiting build, and Woken the ids of the epic's
// lost-dependency triggers, in any state, read for a waiting build. NewBase is the commit the next integrate
// batch composes on, which a waiting build moves onto, and Answered is whether the question a build asked is no longer
// open. ReproJudges are the judge steps of a test item's reproduction that exited 0 without timing out, in judge
// order, each one started under the unit's current rerun. RunJudge is the judge step the evidence run of the current
// unit names, read when the run ended with no verdict and names one. Now is the Runner's clock when the view was read.
//
// A red or green unit with engine-run captures reads its capture check
// as ordinaryCheck, and the checks of its earlier reruns as ordinaryEarlier when that check did not run or exited
// store.EnvironmentExit; an ordinary task at implement whose implementer has not started reads its baseline receipts
// as ordinaryReds.
type View struct {
	staged          bool
	proofWaiting    bool
	proofPark       string
	identifyAfter   string
	assessment      *enginehost.TaskAssessmentError
	proofFailure    string
	ordinaryCheck   *store.NodeCheck
	ordinaryEarlier []store.NodeCheck
	ordinaryReds    []store.NodeCheck
	unchanged       *retainedFailure
	returnedHead    string // Integrated submission retained for correction, if different from the comparison base.
	baselines       []View // Independent initial red units, in proof order.

	Epic         string
	Paused       bool
	Parked       bool
	TaskParked   bool
	ReviewGates  []string
	NoVerify     bool
	Task         store.ChangeTask
	Branch       string
	Candidate    string
	Step         *store.StepRow
	Run          *store.EvidenceRun
	Repro        *store.NodeCheck
	Head         string
	Tree         string
	RefMoves     []RefMove
	Earlier      []store.EvidenceRun
	ReproEarlier []store.NodeCheck
	Returned     *store.StepRow
	Peers        []Peer
	Woken        []string
	NewBase      string
	Answered     bool
	ReproJudges  []store.StepRow
	RunJudge     *store.StepRow
	Now          time.Time
}

// unitStopped reports whether a unit of the task of view may not start: the epic is paused, or its park slot or the
// task's own park stands, so the unit waits for the owner or the planner.
func unitStopped(view View) bool {
	return view.Paused || view.Parked || view.TaskParked
}

// ActionKind is what a pass does for a task.
type ActionKind string

// The actions a pass takes for a task. ActNone waits. ActMove stores Next as the build. ActGuard guards the
// implementer's commit before Next, the green build, is stored. ActSnapshot takes the refs snapshot the implementer's
// step is checked against, and ActRefs checks the step's ref moves. ActStartRun starts the evidence run of Phase, and
// ActStartStep the step of Unit. ActRepro starts the reproduction check of a test item's green unit under ID at
// Revision. ActFail ends the try a unit failed in, with its failure, and moves the build to the orchestrate unit that
// decides the next try, or hands the task to the planner when its Park is set. ActTry starts the next try, as
// Next: the one an orchestrator's decision names, or the engineer's correction of a new defect (correct).
// ActAccept, ActPause and ActPark end the task's build or hold it. ActReview stores a review and ActFinding a finding's
// verification. ActGrant grants an implementer the files it asked for. ActDecide carries out an orchestrator's rerun or
// grant on a request, and ActAsk its question to the owner.
// ActResume moves a waiting build's worktree onto Revision, the new base, before Next is stored. ActSettleVersion
// applies the checking version a red run judged, with Settle, and moves the build to implement as Next. ActFault stores
// Next, a free rerun of a unit an infrastructure failure kept from its work, with Fault as the task's fault. ActBackoff
// waits, as ActNone does, while that rerun waits out Wait, and arms a wake of the epic for when the wait ends.
// ActResumeHeld carries out an orchestrator's ruling that resumes the implementer step an escalation holds: the step
// is sent the ruling as its nudge, and the build returns to implement as Next, on that same step. ActOrdinaryCheck
// runs the capture of an ordinary red or green unit as the node check ID at Revision (decideOrdinary).
// ActBaselines starts each missing check of the initial red units.
const (
	ActNone          ActionKind = "none"
	ActMove          ActionKind = "move"
	ActGuard         ActionKind = "guard"
	ActSnapshot      ActionKind = "snapshot"
	ActRefs          ActionKind = "refs"
	ActStartRun      ActionKind = "start_run"
	ActStartStep     ActionKind = "start_step"
	ActRepro         ActionKind = "repro"
	ActFail          ActionKind = "fail"
	ActTry           ActionKind = "try"
	ActAccept        ActionKind = "accept"
	ActPause         ActionKind = "pause"
	ActPark          ActionKind = "park"
	ActReview        ActionKind = "review"
	ActFinding       ActionKind = "finding"
	ActGrant         ActionKind = "grant"
	ActDecide        ActionKind = "decide"
	ActAsk           ActionKind = "ask"
	ActResume        ActionKind = "resume"
	ActSettleVersion ActionKind = "settle_version"
	ActFault         ActionKind = "fault"
	ActBackoff       ActionKind = "backoff"
	ActResumeHeld    ActionKind = "resume_held"
	ActOrdinaryCheck ActionKind = "ordinary_check"
	ActBaselines     ActionKind = "baselines"
)

// Action is one thing a pass does for a task. Next is the build the task moves to. Reason is what a fail or a park
// carries, the text of a parking move, or the review an accept stores. A fail ends the try its unit failed in, as its
// Move says: Move is the failure that ends the try, where an empty MovedBy means a unit failed (store.MovedByUnit).
// NeedsFiles is what a fail carries as the files a later task may need: the paths an implementer that returned
// needs_context named. Park is the reason a fail hands the task to the planner, empty when the fail hands it to the
// orchestrator. A writer change is part of Version. Phase and ID name the evidence
// run or step to start, Revision the revision it runs at, and Unit the step's unit. Review and Finding are what a
// review or finding action stores, and Tells are the texts the owner is told. Decision is the epic decision that
// records an orchestrator's decision, written with the action. Version is the task spec version a decided rerun or
// grant stores with its decision: the files it adds to the task and the fields it changes. Question is the owner
// question an ask opens, with Reason as the tell that carries it. Settle is how an ActSettleVersion settles the task's
// checking version, applied, with the red run that judged it. GateChanges is the whole list of gate-needed changes an
// ActGuard stores with its build when the guard passes the commit, nil when the return declares nothing new. Notes is
// the whole list of notes the task holds after a move that records one, nil when the move records none; Tells is the
// text of each note the move adds. Triggers are the planner triggers a move adds in its write, nil for none. Fault is
// the task's fault an ActFault stores, and Wait the rest of the wait an ActBackoff waits out. Declared is the whole
// list of files beyond the task's owned files an ActGuard stores with its build when the guard passes the commit, nil
// when the return declares no new one. Version is the grant an ActGuard stores with it, the files a return declares
// that the task does not own, and the zero version when there are none. EndStep is the step an
// escalation holds that the action ends first, with Steps.EndEscalated, when it decides the request of that step
// otherwise than by a resume (endHeld). For an ActResumeHeld, ID is the step it resumes with Reason as its nudge,
// and StepHeld is whether that step is still held by its escalation, so the nudge is sent; it is false when an earlier
// pass resumed the step and only the decision is left to store.
type Action struct {
	retained    *retainedFailure
	Kind        ActionKind
	Next        store.TaskBuild
	Reason      string
	NeedsFiles  []string
	Phase       string
	ID          string
	Revision    string
	Unit        string
	Review      store.TaskReview
	Finding     store.TaskFindingResult
	Tells       []string
	Decision    *store.TaskDecision
	Version     store.TaskVersionInput
	Question    *store.EpicQuestionInput
	Settle      *store.TaskVersionSettle
	Move        store.RungMove
	Park        string
	GateChanges []store.GateChange
	Declared    []store.DeclaredFile
	Notes       []string
	Triggers    []store.NodeTrigger
	Fault       *store.TaskFault
	Wait        time.Duration
	EndStep     string
	StepHeld    bool
}

// spend returns the action for a unit of the build that failed with failure. The failure ends the try the unit ran in,
// as fail carries it out: the action is a fail with no Move, so the failure is a unit's, and the orchestrator decides the
// next try.
func spend(_ View, failure string) Action {
	return Action{Kind: ActFail, Reason: failure}
}

// noted returns the action that moves the build to next and adds note to the task's notes, which the owner is told of
// too, in one write. The notes it stores are the task's notes as the view reads them, with note last.
func noted(view View, next store.TaskBuild, note string) Action {
	notes := append(slices.Clone(view.Task.Notes), note)
	return Action{Kind: ActMove, Next: next, Notes: notes, Tells: []string{note}}
}

// environmentRerun returns the action for a run of unit, a red capture, a green capture or a reproduction, that exited
// store.EnvironmentExit without timing out: its gate's word that its environment failed it. The unit reruns under its
// next rerun, however often, unless earlier names the earlier run of the unit at the same attempt that it repeated, at
// the same commit with the same stderr once normalized, the one just before it or any before that. Nothing changed
// between the two, so the task parks held parked as a planner park, with a reason that names the capture and the
// earlier run, says so, and ends with failed, what the run left: a capture's reason, which holds the newest lines of
// its stderr (store.EnvironmentNotCaptured), or a reproduction's newest stderr lines. The planner then decides: its
// retry_task naming the task runs the unit again, and fail_task, send_back or change_approach move the task on.
func environmentRerun(view View, unit, earlier, failed string) Action {
	next := view.Task.Build
	if earlier == "" {
		next.Rerun++
		return Action{Kind: ActMove, Next: next}
	}
	next.Held = HeldParked
	reason := fmt.Sprintf(
		"%s %s %s exited %d, its gate's word that its environment failed it, as the earlier run %s did at the same "+
			"commit with the same stderr, so nothing changed between the runs and it was not run again",
		proofLabel(view.Task), unit, strings.Join(view.Task.RunItem(next.Stage).Capture, " "),
		store.EnvironmentExit, earlier,
	)
	if failed != "" {
		reason += "; " + failed
	}
	return Action{Kind: ActPark, Next: next, Reason: reason}
}

// Store is the store a Runner reads and moves tasks through.
type Store interface {
	Assignment(ctx context.Context, change string) (*enginev1.EngineerAssignment, error)
	BuildEpics(ctx context.Context) ([]string, error)
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	Epics(ctx context.Context) ([]store.ChangeRow, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	NodeCheck(ctx context.Context, id string) (store.NodeCheck, error)
	OrdinaryChecks(
		ctx context.Context, epic string, task store.ChangeTask, phase, revision string,
	) ([]store.NodeCheck, error)
	BaseCost(ctx context.Context, epic string) ([]store.NodeCheck, error)
	MeasuredDurations(ctx context.Context, project string) ([]store.MeasuredDuration, error)
	SetTaskBuild(ctx context.Context, epic string, seq int64, from, to store.TaskBuild) error
	SetTaskBuildGateChanges(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, changes []store.GateChange,
	) error
	SetTaskBuildDeclaredFiles(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, declared []store.DeclaredFile,
	) error
	SetTaskBuildTelling(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, tells []store.Tell, at time.Time,
	) error
	SetTaskBuildNotes(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, notes, tells []string, at time.Time,
	) error
	SetTaskBuildFault(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, fault store.TaskFault,
	) error
	SetTaskBuildWaking(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, triggers []store.NodeTrigger,
		at time.Time,
	) error
	TriggerIDs(ctx context.Context, epic, prefix string) ([]string, error)
	CorrectTry(ctx context.Context, epic string, seq int64, from, to store.TaskBuild, move store.RungMove,
		version *store.TaskVersionInput, at time.Time) error
	EndTry(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, move store.RungMove, park string,
		decision *store.TaskDecision, at time.Time,
	) error
	RecordDecision(ctx context.Context, epic string, decision store.TaskDecision, at time.Time) error
	StartTry(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, kind string,
		version *store.TaskVersionInput, decision *store.TaskDecision, at time.Time,
	) error
	GrantTaskFiles(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, grant store.TaskVersionInput,
		at time.Time,
	) error
	RerunTask(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, version store.TaskVersionInput,
		decision store.TaskDecision, at time.Time,
	) error
	AskTask(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, question store.EpicQuestionInput,
		tell string, decision store.TaskDecision, at time.Time,
	) error
	SettleTaskVersion(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, settle store.TaskVersionSettle,
		at time.Time,
	) error
	NodeRuns(ctx context.Context, epic string) ([]store.NodeRun, error)
	LabelledSteps(ctx context.Context, epic, task string) ([]store.StepRow, error)
	TryFailureOf(ctx context.Context, epic string, seq, rung int64) (store.TryFailure, error)
	AcceptTask(ctx context.Context, epic string, seq int64, from store.TaskBuild, review string) error
	StopTask(ctx context.Context, epic string, seq int64, from, to store.TaskBuild) error
	ParkTask(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, class store.ParkClass, reason string,
		at time.Time, tells ...store.Tell,
	) error
	ParkEpic(ctx context.Context, epic string, class store.ParkClass, reason string, at time.Time) error
	SetEpicBranch(ctx context.Context, epic, state string) error
	AddTaskReview(ctx context.Context, epic string, seq int64, from, to store.TaskBuild, review store.TaskReview) error
	SetFindingResult(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, result store.TaskFindingResult,
	) error
	StepNodeChecks(ctx context.Context, step string) ([]store.NodeCheck, error)
	KnownFailures(ctx context.Context, epic string) (store.LedgerSlice, error)
	AddRunRuling(ctx context.Context, ruling store.RunRuling) (int64, error)
	StoppedRun(ctx context.Context, grant string) (store.ProcessRun, bool, error)
	GrantRun(ctx context.Context, grant string) (store.ProcessRun, bool, error)
}

// RunControl is the run control the rulings on exceptional runs are carried out through, with whether a granted run
// still runs, which a stop reads to know its run has ended (awaitStopped). *grants.Broker satisfies it.
type RunControl interface {
	enginehost.RunControl
	Running(grant string) bool
}

// Steps starts the steps of a task's units and reads their rows. It also answers a step held by an escalation: a
// resume sends the step text as an engine nudge, and an end ends it escalated with its stored evidence as reason.
type Steps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
	Status(ctx context.Context, id string) (store.StepRow, error)
	ResumeEscalated(ctx context.Context, id, text string) error
	EndEscalated(ctx context.Context, id string) error
}

// Evidence starts a task's evidence runs and reads their artifacts and stderr logs.
type Evidence interface {
	RunTask(
		ctx context.Context, id, epic string, task int64, revision, phase string, retried bool,
	) (store.EvidenceRun, error)
	Artifact(ctx context.Context, run, name string) ([]byte, string, error)
	StderrLog(ctx context.Context, run string) ([]byte, string, error)
}

// Checks runs the reproduction check of a test item's green unit, once per id. *enginehost.NodeChecks satisfies it.
type Checks interface {
	Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error)
}

// Git makes the writes a Runner makes to a repository on a Host: the epic's branch create, a pin of a ref, a task
// worktree add on a new task branch, the move of a task's worktree onto a new base as a task branch that merges its
// work, the keep of a task's work on a ref when that move is refused, and the removal of a task's worktrees.
type Git interface {
	CreateBranch(ctx context.Context, host hostexec.Host, repo, epic, base string) error
	Pin(ctx context.Context, host hostexec.Host, repo, ref, commit string) error
	AddTaskWorktree(ctx context.Context, host hostexec.Host, repo, epic string, seq int64, path, base string) error
	MoveTaskWorktree(ctx context.Context, host hostexec.Host, path, wip, epic string, seq int64, to string) error
	KeepWork(ctx context.Context, host hostexec.Host, path, wip, ref string) (string, error)
	RemoveWorktrees(ctx context.Context, host hostexec.Host, repo, dir string) error
}

// packageGit makes the writes of Git through the package's own functions.
type packageGit struct{}

func (packageGit) CreateBranch(ctx context.Context, host hostexec.Host, repo, epic, base string) error {
	return CreateBranch(ctx, host, repo, epic, base)
}

func (packageGit) Pin(ctx context.Context, host hostexec.Host, repo, ref, commit string) error {
	return Pin(ctx, host, repo, ref, commit)
}

func (packageGit) AddTaskWorktree(
	ctx context.Context, host hostexec.Host, repo, epic string, seq int64, path, base string,
) error {
	return AddTaskWorktree(ctx, host, repo, epic, seq, path, base)
}

func (packageGit) MoveTaskWorktree(
	ctx context.Context, host hostexec.Host, path, wip, epic string, seq int64, to string,
) error {
	return MoveTaskWorktree(ctx, host, path, wip, epic, seq, to)
}

func (packageGit) KeepWork(ctx context.Context, host hostexec.Host, path, wip, ref string) (string, error) {
	return KeepWork(ctx, host, path, wip, ref)
}

func (packageGit) RemoveWorktrees(ctx context.Context, host hostexec.Host, repo, dir string) error {
	return RemoveWorktrees(ctx, host, repo, dir)
}

// Config configures a Runner. A nil Now means time.Now. A nil Logger discards, and a nil Getenv means os.Getenv.
// StateDir is the directory the task worktrees live under. A nil Git makes the repository writes through the package's
// own functions. Checks runs the reproductions of test items, and a test item whose green unit needs one has no
// reproduction without it. Hosts resolves each epic's Host, which is the host the epic's repository writes and reads
// run on; a nil Hosts is hostexec.LocalHosts. Wake, when set, is called with an epic whose task's unit waited out the
// wait of a free rerun, once that wait has passed, so the epic's flow passes the task again; with none, the wait ends at
// the next pass the flow makes for any other reason. Runs is the run control that the rulings on exceptional runs are
// carried out through.
type Config struct {
	ProofStages proof.StageService

	Store    Store
	Steps    Steps
	Evidence Evidence
	Checks   Checks
	Getenv   func(string) string
	StateDir string
	Git      Git
	Hosts    hostexec.Hosts
	Now      func() time.Time
	Logger   *slog.Logger
	Wake     func(epics []string)
	Runs     RunControl
	Fleet    fleet.Watchdog // optional recovery port for task watchdogs
}

// Runner moves the builds of the tasks of accepted epics, one pass each time the epic flow calls PassTasks. afterFunc
// runs a function once a duration has passed, on a goroutine of its own; New makes it time.AfterFunc. waitMu guards
// waking, the tasks, keyed by epic and seq, whose wake afterFunc holds and has not run. rulingMu guards rulings, the
// rulings on exceptional runs under way, keyed by grant.
type Runner struct {
	proofStages enginehost.ProofStages

	store     Store
	steps     Steps
	evidence  Evidence
	checks    Checks
	getenv    func(string) string
	stateDir  string
	git       Git
	hosts     hostexec.Hosts
	now       func() time.Time
	logger    *slog.Logger
	wake      func(epics []string)
	afterFunc func(time.Duration, func())
	stuck     stuckBook
	runs      RunControl
	fleet     fleet.Watchdog

	waitMu sync.Mutex
	waking map[string]bool

	rulingMu sync.Mutex
	rulings  map[string]*exceptionalRuling
}

// New returns a Runner for cfg, with the defaults Config documents filled in.
func New(cfg Config) *Runner {
	runner := &Runner{
		proofStages: enginehost.NewProofStages(cfg.ProofStages),

		store: cfg.Store, steps: cfg.Steps, evidence: cfg.Evidence, checks: cfg.Checks, getenv: cfg.Getenv,
		stateDir: cfg.StateDir, git: cfg.Git, hosts: cfg.Hosts, now: cfg.Now, logger: cfg.Logger, wake: cfg.Wake,
		afterFunc: func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		waking:    map[string]bool{},
		runs:      cfg.Runs,
		fleet:     cfg.Fleet,
		rulings:   map[string]*exceptionalRuling{},
	}
	if runner.git == nil {
		runner.git = packageGit{}
	}
	if runner.hosts == nil {
		runner.hosts = hostexec.LocalHosts()
	}
	if runner.getenv == nil {
		runner.getenv = os.Getenv
	}
	if runner.now == nil {
		runner.now = time.Now
	}
	if runner.logger == nil {
		runner.logger = slog.New(slog.DiscardHandler)
	}
	return runner
}
