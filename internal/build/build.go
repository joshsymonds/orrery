package build

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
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

// unitTestRun is the unit a verify unit runs for each test run its review stored: one test runner step at the run's
// revision, under the derived id of the run, before the first finding's verifier.
const unitTestRun = "testrun"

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

// noVerdictLimit is the count of units in a row that gave no verdict at which the unit decides what that means. The
// first no verdict reruns the unit; no unit parks on one.
const noVerdictLimit = 2

// View is what Decide reads of one open task: the epic and whether it is paused or parked, its review gates, whether
// the reviewer at its gate position has verify off, the task, its branch, the epic's candidate, the step and evidence
// run of its current unit when they exist, the reproduction check of a test item's green unit when it exists, the
// primary checkout's HEAD, and the ref moves the implementer's step made. Before is the evidence run of a red or green
// unit at the rerun just before its current one, when it is stored and current, and ReproBefore the reproduction of a
// test item's green unit there, so a run that exited store.EnvironmentExit is compared with the run before it.
// Stderr is the stderr log of the unit's run, read only when that run exited store.EnvironmentExit the same way as
// Before. Returned is the implementer step whose end an orchestrate unit decides. Peers are the epic's tasks as a request reads
// them, read for an orchestrate unit whose step ended and for a waiting build. NewBase is the commit the next integrate
// batch composes on, which a waiting build moves onto, and Answered is whether the question a build asked is no longer
// open. TestRunStep is the step of the test run a verify unit's review waits on, the first run of the review with no
// step, when that step has started. ReproJudges are the judge steps of a test item's reproduction that exited 0 without
// timing out, in judge order, each one started under the unit's current rerun.
type View struct {
	Epic        string
	Paused      bool
	Parked      bool
	ReviewGates []string
	NoVerify    bool
	Task        store.EpicTask
	Branch      string
	Candidate   string
	Step        *store.StepRow
	Run         *store.EvidenceRun
	Repro       *store.NodeCheck
	Head        string
	RefMoves    []RefMove
	Before      *store.EvidenceRun
	ReproBefore *store.NodeCheck
	Stderr      string
	Returned    *store.StepRow
	Peers       []Peer
	NewBase     string
	Answered    bool
	TestRunStep *store.StepRow
	ReproJudges []store.StepRow
}

// ActionKind is what a pass does for a task.
type ActionKind string

// The actions a pass takes for a task. ActNone waits. ActMove stores Next as the build. ActGuard guards the
// implementer's commit before Next, the green build, is stored. ActSnapshot takes the refs snapshot the implementer's
// step is checked against, and ActRefs checks the step's ref moves. ActStartRun starts the evidence run of Phase, and
// ActStartStep the step of Unit. ActRepro starts the reproduction check of a test item's green unit under ID at
// Revision. ActFail climbs the task one rung off its failure, and ActAccept, ActPause and ActPark end the task's build
// or hold it. ActReview stores a review and ActFinding a finding's verification. ActGrant grants an implementer the
// files it asked for. ActDecide carries out an
// orchestrator's rerun or grant, and ActAsk its question to the owner. ActResume moves a waiting build's worktree onto
// Revision, the new base, before Next is stored. ActSettleVersion applies the checking version a red run judged, with
// Settle, and moves the build to implement as Next. ActTestRun stores TestResult as the result of a test run of the
// build's review.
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
	ActAccept        ActionKind = "accept"
	ActPause         ActionKind = "pause"
	ActPark          ActionKind = "park"
	ActReview        ActionKind = "review"
	ActFinding       ActionKind = "finding"
	ActTestRun       ActionKind = "test_run"
	ActGrant         ActionKind = "grant"
	ActDecide        ActionKind = "decide"
	ActAsk           ActionKind = "ask"
	ActResume        ActionKind = "resume"
	ActSettleVersion ActionKind = "settle_version"
)

// Action is one thing a pass does for a task. Next is the build the task moves to. Reason is what a fail or a park
// carries, the text of a parking move, or the review an accept stores. A fail climbs the task one rung, as its Move
// says: Move is the failure that moves the task off its rung, where an empty MovedBy means a unit failed
// (store.MovedByUnit), and To 0 means the next rung. NeedsFiles is what a fail carries as the files a later task may
// need: the paths an implementer that returned needs_context named. Phase and ID name the evidence
// run or step to start, Revision the revision it runs at, and Unit the step's unit. Review and Finding are what a
// review or finding action stores, and Tells are the texts the owner is told. Decision is the epic decision that
// records an orchestrator's decision, written with the action. Version is the task spec version a decided rerun or
// grant stores with its decision: the files it adds to the task and the fields it changes. Question is the owner
// question an ask opens, with Reason as the tell that carries it. Fallback is what an ask does instead when the store
// refuses its question. Settle is how an ActSettleVersion settles the task's checking version, applied, with the red
// run that judged it. GateChanges is the whole list of gate-needed changes an ActGuard stores with its build when the guard
// passes the commit, nil when the return declares nothing new. Notes is the whole list of notes the task holds after a
// move that records one, nil when the move records none; Tells is the text of each note the move adds. TestRun is the
// test run an ActStartStep of the testrun unit starts, and TestResult is the result an ActTestRun stores.
type Action struct {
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
	Fallback    *Action
	Settle      *store.TaskVersionSettle
	Move        store.RungMove
	GateChanges []store.GateChange
	Notes       []string
	TestRun     store.TaskTestRun
	TestResult  store.TaskTestRunResult
}

// spend returns the action for a unit of the build that failed with failure. On every rung the failure climbs the task
// one rung, as fail carries it out: the action is a fail with no Move, so the failure is a unit's, and the task moves
// to the next rung.
func spend(_ View, failure string) Action {
	return Action{Kind: ActFail, Reason: failure}
}

// silentRerun returns the action that reruns a unit whose judge, review, verifier or implementer gave no verdict, when
// that is its first no verdict in a row, and reports false when it is the second. The unit then decides what a second
// no verdict does: no unit parks on one.
func silentRerun(view View) (Action, bool) {
	next := view.Task.Build
	next.NoVerdict++
	if next.NoVerdict >= noVerdictLimit {
		return Action{}, false
	}
	next.Rerun++
	return Action{Kind: ActMove, Next: next}, true
}

// noted returns the action that moves the build to next and adds note to the task's notes, which the owner is told of
// too, in one write. The notes it stores are the task's notes as the view reads them, with note last.
func noted(view View, next store.TaskBuild, note string) Action {
	notes := append(slices.Clone(view.Task.Notes), note)
	return Action{Kind: ActMove, Next: next, Notes: notes, Tells: []string{note}}
}

// stderrTailMax is how many of the newest bytes of a capture's stderr a park reason quotes.
const stderrTailMax = 512

// environmentRerun returns the action for a run of unit, a red capture, a green capture or a reproduction, that exited
// store.EnvironmentExit without timing out: its gate's word that its environment failed it. The unit reruns under its
// next rerun, however often, unless repeated: the run failed the same way as the run of the unit before it, at the same
// commit with the same stderr. Nothing changed between the two, so the task parks held parked as a planner park, with a
// reason that names the capture, says so, and ends with the newest part of stderr, the run's stderr. The planner then
// decides: its retry_epic runs the unit again, and fail_task, send_back or change_approach move the task on.
func environmentRerun(view View, unit string, repeated bool, stderr string) Action {
	next := view.Task.Build
	if !repeated {
		next.Rerun++
		return Action{Kind: ActMove, Next: next}
	}
	next.Held = HeldParked
	reason := fmt.Sprintf(
		"%s %s %s exited %d, its gate's word that its environment failed it, as the run before it did at the same "+
			"commit with the same stderr, so nothing changed between the runs and it was not run again",
		taskLabel(view.Task.Seq), unit, strings.Join(view.Task.Evidence.Capture, " "), store.EnvironmentExit,
	)
	if tail := stderrTail(stderr); tail != "" {
		reason += "; its stderr ends:\n" + tail
	}
	return Action{Kind: ActPark, Next: next, Reason: reason}
}

// stderrTail returns the newest stderrTailMax bytes of stderr from the start of a line, trimmed: a longer stderr loses
// its oldest bytes and the line they cut.
func stderrTail(stderr string) string {
	stderr = strings.TrimSpace(stderr)
	if len(stderr) <= stderrTailMax {
		return stderr
	}
	newest := stderr[len(stderr)-stderrTailMax:]
	if i := strings.IndexByte(newest, '\n'); i >= 0 {
		return newest[i+1:]
	}
	return newest
}

// Store is the store a Runner reads and moves tasks through.
type Store interface {
	BuildEpics(ctx context.Context) ([]string, error)
	Epic(ctx context.Context, id string) (store.EpicRow, error)
	Epics(ctx context.Context) ([]store.EpicRow, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	NodeCheck(ctx context.Context, id string) (store.NodeCheck, error)
	BaseCost(ctx context.Context, epic string) ([]store.NodeCheck, error)
	SetTaskBuild(ctx context.Context, epic string, seq int64, from, to store.TaskBuild) error
	SetTaskBuildGateChanges(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, changes []store.GateChange,
	) error
	SetTaskBuildTelling(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, tells []string, at time.Time,
	) error
	SetTaskBuildNotes(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, notes, tells []string, at time.Time,
	) error
	ClimbTask(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, move store.RungMove,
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
	AcceptTask(ctx context.Context, epic string, seq int64, from store.TaskBuild, review string) error
	StopTask(ctx context.Context, epic string, seq int64, from, to store.TaskBuild) error
	ParkTask(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, class store.ParkClass, reason string,
		at time.Time, tells ...string,
	) error
	ParkEpic(ctx context.Context, epic string, class store.ParkClass, reason string, at time.Time) error
	SetEpicBranch(ctx context.Context, epic, state string) error
	AddTaskReview(ctx context.Context, epic string, seq int64, from, to store.TaskBuild, review store.TaskReview) error
	SetFindingResult(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, result store.TaskFindingResult,
	) error
	SetTestRunResult(
		ctx context.Context, epic string, seq int64, from, to store.TaskBuild, result store.TaskTestRunResult,
	) error
}

// Steps starts the steps of a task's units and reads their rows.
type Steps interface {
	Start(ctx context.Context, start enginehost.StepStart) (string, error)
	Status(ctx context.Context, id string) (store.StepRow, error)
}

// Evidence starts a task's evidence runs and reads their artifacts and stderr logs.
type Evidence interface {
	RunTask(ctx context.Context, id, epic string, task int64, revision, phase string) (store.EvidenceRun, error)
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
// run on; a nil Hosts is hostexec.LocalHosts.
type Config struct {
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
}

// Runner moves the builds of the tasks of accepted epics, one pass each time the epic flow calls PassTasks.
type Runner struct {
	store    Store
	steps    Steps
	evidence Evidence
	checks   Checks
	getenv   func(string) string
	stateDir string
	git      Git
	hosts    hostexec.Hosts
	now      func() time.Time
	logger   *slog.Logger
}

// New returns a Runner for cfg, with the defaults Config documents filled in.
func New(cfg Config) *Runner {
	runner := &Runner{
		store: cfg.Store, steps: cfg.Steps, evidence: cfg.Evidence, checks: cfg.Checks, getenv: cfg.Getenv,
		stateDir: cfg.StateDir, git: cfg.Git, hosts: cfg.Hosts, now: cfg.Now, logger: cfg.Logger,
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
