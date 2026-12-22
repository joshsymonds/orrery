package enginehost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/promptsize"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// ErrBadOwned reports a step whose owned paths are refused: an owned path that is absolute or reaches outside the
// repository, or a writing step that names no owned path and is not Unowned.
var ErrBadOwned = errors.New("step owned paths are refused")

// ErrBadGate reports a step whose gate is refused: a named gate that does not resolve, or a gates file that is not
// absolute or is set without a name.
var ErrBadGate = errors.New("step gate is refused")

// ErrNoCaller reports a step start whose caller resolves to no orrery session, or a call that carries no caller header,
// so the step's end would have nowhere to go.
var ErrNoCaller = errors.New(
	"a step is started from an Orrery session, a pane or a headless session, where the step's end can return; " +
		"the step's end would have nowhere to go")

// ErrBadStepID reports a StepStart whose ID is not exactly 32 lowercase hex digits.
var ErrBadStepID = errors.New("step id must be 32 lowercase hex digits")

// ErrStepExists reports a StepStart whose ID is already stored, or is held by a start still in flight.
var ErrStepExists = errors.New("step id is already in use")

// stepDefaultDone is the status a step's done return carries when its StepStart names none.
const stepDefaultDone = "done"

// stepDefaultGateLimit is the gate limit a step is stored with when it names no gate.
const stepDefaultGateLimit = 30 * time.Minute

// stepDefaultModelLimit is the model time at which a step's watch first asks the monitor about overtime, and between each
// later such question, when its StepStart names no limit. It never ends a step by itself.
const stepDefaultModelLimit = 60 * time.Minute

// StepStart describes a step to start. A writing step (ReadOnly false) runs in Workspace, a linked worktree, and its
// done return is checked against its commit and Owned paths and, when it names one, its gate. A writing step needs at
// least one Owned path unless it is Unowned, or the start is refused with ErrBadOwned. A read-only step runs in
// a detached worktree at Revision, which is removed when the step ends. Revision names the start commit and empty means
// HEAD. DoneValue empty means "done", and ModelLimit zero means 60 minutes, the model-time limit the step is stored
// with, at each of which the watch asks the monitor whether the step is still progressing. Epic and Task are optional labels the step is stored with; a step with an empty Epic is never listed by List.
// Caller is the session or pane that started the step, which the step is stored with (see store.StepAdd). A non-zero
// Caller that names no sessions row is refused with ErrNoCaller, and a zero Caller is an in-process start.
// Host is the orrery name of the host the start names, which the Steps service sets from the call's host field. Arrived
// is the orrery name of the host the call arrived as, which the service sets from its host header. A start runs on the
// host startHost picks from its epic, Host, the default host, Arrived and the Steps' own host, in that order.
//
// ID, when set, is the step's id in place of a fresh one. It must be 32 lowercase hex digits, the form a fresh id has,
// or the start is refused with ErrBadStepID. A start under an id that a stored step already has, or that another start
// is running under, is refused with ErrStepExists. A caller derives ID so it can find the step again by that id. It is
// Go-only: the Steps proto does not carry it, so only an in-process caller sets it.
//
// GateName names a gate to resolve once at start, from GatesFile when it is set and else from the project file for
// Workspace. GatesFile must be absolute and needs GateName. A start without GateName runs no gate. A named gate takes
// its argv and limit from its definition, and each pool its needs name must be declared by a pool file for Workspace.
// A named agent gate instead runs its agent as a read-only step with the verdict schema and the done value "done", and
// its prompt is built from Prompt. Such a start is refused unless it is read-only and leaves Agent, Schema and
// DoneValue empty.
//
// Agents, when set, is a JSON object of inline definitions. Agent selects an inline definition or, if none,
// a role read on the controller at each spawn. The step stores Agents for respawn. Claude receives the original
// --agents JSON or the role's rendering (see session.StepAgents) and --effort, without --model. Codex receives
// the selected model, effort, instructions, tool policy and schema directly. Invalid definitions are refused
// with an error matching ErrBadAgents before anything is stored.
//
// AgentGate, when set, is an agent gate given as data in place of a named gate, and the step runs it as a named agent
// gate does, without reading any gates or project file. Such a start is refused unless it is read-only and leaves
// GateName, GatesFile, Agent, Schema and DoneValue empty. It may carry Agents, which defines the gate's agent inline.
// The gate needs a name, an agent, at least one assertion, a limit of at least a second, and no argv or needs. The
// step is stored with the gate's name and the source "data".
//
// CommandGate, when set, is a command gate given as data in place of a named gate, and a writing step runs it as a
// named command gate does, with no gate resolved by name and no gates file read. Such a start is refused unless it is
// writing and leaves AgentGate, GateName and GatesFile empty. The gate needs a name, an argv, a limit of at least a
// second, and no agent or assertions. Its needs are granted from the pools the workspace's pool files declare, and each
// must be declared by one. The step is stored with the gate's name and the source "data".
//
// Unowned, set on a writing step, skips the owned check on each done return: the step may change any path, and its
// head, ancestry and clean checks and its gate run as they do for an owned step. The row stores it, so a re-adopted
// step skips the check too.
//
// Scratch, set on a read-only start, runs the step as a read-only step does, in a detached worktree at Revision that is
// removed when the step ends, except that the worktree takes no checkout fingerprint. The agent may therefore write in
// it without its return failing the checkout check, and nothing it writes reaches a branch or the Workspace. A writing
// start that sets Scratch is refused with an error matching ErrBadOwned, and nothing is stored.
//
// ReturnCheck, when set, runs on every schema-valid return of the step. Its failure lines are stored as the failed
// check named return and sent back to the session, and a step with a ReturnCheck is never judged by Haiku. It is
// Go-only: the Steps proto does not carry it, so only an in-process caller sets it.
//
// Unjudged, set, ends a done return that passes its checks done with no Haiku judge call, for a caller whose own gates
// judge the step's work. The row stores it, so a re-adopted step is not judged either. It is Go-only, as ReturnCheck
// is, so a step started through the Steps service is judged as before.
//
// TriageGate, set on a writing step, asks the Steps' GateTriage about each failed gate of the step's done returns before
// the round is sent back (see stepRun.triageGate). The row stores it, so a re-adopted step is asked too. A step with no
// GateTriage configured is asked nothing, whatever it sets. It is Go-only: the Steps proto does not carry it.
//
// Purpose is the step's purpose, stored with it. Empty asks Haiku for one from the step's prompt, when a Haiku caller is
// configured; the answer is stored once it arrives, and the start does not wait for it (see askStepPurpose).
//
// Carry names files on this controller that the step's prompt names by their absolute paths. A step that runs on
// another host has each copied to the same path there before its session starts, so it reads what the prompt names; a
// file that cannot be copied refuses the start, and nothing is stored. A step on the controller reads them in place.
//
// Guidance is the owner's guidance a judging step's prompt carries (see withGuidance). Nil reads the guidance of the
// step's own workspace repository; non-nil reads only the repositories it lists, each under a line naming it, and none
// when it lists none.
//
// Role is the stable name of the builder that wrote Prompt, stored with the step; a step started from a session has
// none, so its Role is "". The row also stores the prompt's bytes and its largest sections (see Steps.Start).
type StepStart struct {
	ID          string
	Agent       string
	Agents      string
	Prompt      string
	Schema      string
	Workspace   string
	Revision    string
	ReadOnly    bool
	Scratch     bool
	Owned       []string
	Unowned     bool
	GateName    string
	GatesFile   string
	ModelLimit  time.Duration
	DoneValue   string
	Epic        string
	Task        string
	Purpose     string
	Role        string
	Caller      store.EpicCaller
	Host        string
	Arrived     string // the orrery name of the host the start call arrived as, or "" when it arrived as none
	AgentGate   *gates.Gate
	CommandGate *gates.Gate
	ProofGate   *TaskProofRequest
	TaskStages  ProofStages
	ReturnCheck func(ctx context.Context, value json.RawMessage) []string
	Unjudged    bool
	TriageGate  bool
	Carry       []string
	Guidance    *GuidanceSources
}

// StepGateTriage rules on a failed gate of a writing step's done return before the round is sent back. TriageStepGate
// returns the ruling on one failure. A triage that errors leaves the failure sent back as it would be with no triage (see
// stepRun.triageGate).
type StepGateTriage interface {
	TriageStepGate(ctx context.Context, failure StepGateFailure) (StepGateVerdict, error)
}

// StepGateFailure is a failed gate of a writing step's done return: the step, its epic and task, the commit the gate ran
// on, the gate's name, the failed check the gate stored, and Sign, the failure's sign, which is the gate's lines (see
// stepRun.gateLines) hashed, so runs that fail alike have one sign.
type StepGateFailure struct {
	Step   string
	Epic   string
	Task   string
	Commit string
	Gate   string
	Check  store.StepCheck
	Sign   string
}

// StepGateVerdict is the triage's ruling on a StepGateFailure. Verdict is kinds.TriageEnvironment, kinds.TriageFlake or
// kinds.TriageChange: environment or flake reruns the gate in the round and records an occurrence, and change sends the
// round back with Reason. Item, when not zero, is the open failure item of the epic's repository that the occurrence joins.
type StepGateVerdict struct {
	Verdict string
	Reason  string
	Item    int64
}

// StepStore reads the step rows and listings Steps reports, the turn ends and finished blocks their sessions stored,
// whether their sessions did work (see store.Store.StepWorked), and the rate limits their sessions were rejected with,
// the work a session waits on (see store.Store.OpenWork), the listings of the steps a caller started, the sessions row
// a caller names, which Start checks a caller against before it stores a step, and the host the stored epic a step
// starts under lives on. It also stores a step's purpose once, when the step has none (see SetStepPurpose), and reads
// the newest runs of a command in a repository, which the step watch shows its monitor (see watchJudge).
// *store.Store satisfies it.
type StepStore interface {
	modelAdmission
	ChangeBlueprints(ctx context.Context, change string) (store.BlueprintContext, error)
	GateCostLedger
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	SetStepPurpose(ctx context.Context, id, purpose string) error
	OpenSteps(ctx context.Context) ([]store.StepRow, error)
	LabelledSteps(ctx context.Context, epic, task string) ([]store.StepRow, error)
	StepListings(ctx context.Context, epic, task string) ([]store.StepListing, error)
	RunningStepListings(ctx context.Context, epic, task string) ([]store.StepListing, map[string]int, error)
	StepTurn(ctx context.Context, id string) (store.StepTurnEnd, bool, error)
	StepWorked(ctx context.Context, id string) (bool, error)
	StepBlocks(ctx context.Context, id string, limit int) ([]store.StepBlock, error)
	StepRateLimit(ctx context.Context, id string) (store.RateLimit, bool, error)
	OpenWork(ctx context.Context, session string) ([]store.PendingWork, error)
	CallerStepListings(ctx context.Context, caller, epic string) ([]store.StepListing, error)
	CallerSession(ctx context.Context, caller store.EpicCaller) (string, bool, error)
	EpicHost(ctx context.Context, epic string) (string, error)
	CommandRuns(ctx context.Context, repository, commandKey string, limit int) ([]store.ProcessRun, error)
}

// EndEscalated is the end a step stopped by an escalate verdict is stored with. Its reason holds the watch evidence the
// monitor saw.
const EndEscalated = "escalated"

// StepEscalation is what the watch of a started step offers its monitor and tells it, as StepsConfig.Escalation gives
// it. Offered is whether the step's monitor may give the escalate verdict, which only a task's implementer step is
// offered. Rulings are the orchestrator's decision and reason on each earlier escalation of the task's current try, one
// line each, oldest first. Durations are the repository's measured command durations, one line each, shown to the
// monitor.
type StepEscalation struct {
	Offered   bool
	Rulings   []string
	Durations []string
}

// StepsConfig configures Steps. Sessions starts and stops the step sessions, Store reads the step rows and Writer
// stores the ops of the step loops. Pools queues each named gate's run for its needs; a nil Pools fails a gate that
// runs. Environ is the environment gates run in, and the one a named gate is resolved under.
// Worktrees is the directory read-only steps' worktrees are added under, one per step id. A nil Logger discards. Haiku
// makes the monitor and judge calls of every started step, and nil makes none. Now is the clock each step's watch reads,
// time.Now when nil. NewTimer arms each started step's deadline timer, a timer that sends on its channel once after a
// duration and returns the timer's stop; a nil NewTimer wraps time.NewTimer.
// GateStateDir is the state directory each gate's holder lives under, and a directory under os.TempDir when empty.
// GateScope is the systemd-run scope each gate's holder runs in, and empty runs it without one. With GateScope set, Close
// leaves a running gate under its holder for a restarted Steps to re-adopt; without it, Close kills the gate.
// ReadoptCheck returns the return check a step row is re-adopted with: a return check is Go-only, so the row cannot hold
// it, and the caller that started the step supplies it again. A nil ReadoptCheck, or one that returns a nil check,
// rebuilds the run with none. An error leaves the row unregistered, so Reconcile ends it engine_restarted.
// ReadoptGate returns the agent gate an agent gate step row is re-adopted with. A gate definition is not stored with the
// row, so the caller rebuilds it from the row's stored data. A nil ReadoptGate, or one that returns a nil gate or a gate
// that names no agent or not the row's gate, leaves the row unregistered, and so does an error.
// JudgeBar returns, for a step by its id and task label, the lines that keep its judge from a met verdict: facts the
// engine holds that show the step's work is not done, which the judge's reason then names (see stepRun.judgeReturn). It
// is asked for every judged return, of a started step and of a re-adopted one alike, so it reads what it needs from the
// store. No lines leave the verdict to the judge, and a nil JudgeBar bars nothing.
// JudgeNotes returns, for a step by its id and task label, the lines its judge is told of the captures the step waits
// on, which go into the judge's input as a part of their own (see stepRun.judgeCall). It is asked for every judged
// return, of a started step and of a re-adopted one alike, so it reads what it needs from the store. The lines never
// bar a verdict, and a read that fails ends the step as a failed judge call does. A nil JudgeNotes tells the judge
// nothing.
// Escalation returns, for a step by its id, its epic, task label and id, the escalation the step's watch offers its
// monitor and the rulings it tells it (see StepEscalation). It is asked for every started step and every re-adopted one
// alike, so it reads what it needs from the store. A nil Escalation offers nothing and gives no rulings.
// Stored, when set, is called once after each end or hold a subscription is handed, once the row is stored, so a caller
// can wake to deliver it. A nil Stored does nothing.
// EpicWake, when set, is called with the epic of each stored end or hold whose step has an epic, after Stored, so a caller
// can wake that epic's flow. A nil EpicWake does nothing.
// Hosts resolves the host names steps are stamped with to the Host their git and worktrees run on. A nil Hosts is
// hostexec.LocalHosts, which every name resolves to the local host.
// Checks runs the test runs each agent gate step's returns ask for, as node checks of the step (see
// stepRun.gateReturned). A nil Checks runs none, and such a return ends by its verdict.
// Upkeep records the upkeep findings each started step's returns carry, under the step's epic or, for a read-only step
// with no epic, under its repository (see stepRun.recordUpkeep). A nil Upkeep records none. It also records the
// occurrences of the failed gates a triage rules environment or flake (see stepRun.triageGate).
// GateTriage rules on each failed gate of a writing step started with TriageGate (see stepRun.triageGate). A nil
// GateTriage asks none.
type StepsConfig struct {
	TaskStages   func(context.Context) (ProofStages, error)
	Sessions     stepSessions
	Store        StepStore
	Writer       *Writer
	Pools        PoolCommands
	Worktrees    string
	Environ      []string
	Logger       *slog.Logger
	Haiku        *Haiku
	Now          func() time.Time
	NewTimer     func(time.Duration) (<-chan time.Time, func() bool)
	GateStateDir string
	GateScope    string
	ReadoptCheck func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error)
	ReadoptGate  func(ctx context.Context, row store.StepRow) (*gates.Gate, error)
	JudgeBar     func(ctx context.Context, step, task string) ([]string, error)
	JudgeNotes   func(ctx context.Context, step, task string) ([]string, error)
	Escalation   func(ctx context.Context, epic, task, step string) (StepEscalation, error)
	Stored       func()
	EpicWake     func(epic string)
	Checks       *NodeChecks
	Upkeep       UpkeepRecorder
	GateTriage   StepGateTriage
	// Unchanged returns the id of the failed receipt a task's implementer step hands back unchanged at commit, or "" when
	// its gate is due. Started and re-adopted steps alike ask it once their commit checks pass (see stepRun.unchangedCheck).
	// A nil Unchanged runs every gate.
	Unchanged func(ctx context.Context, epic, task, step, commit string) (string, error)
	// GuidanceChanged is called with the host name and the common git directory of a repository whose owner guidance file
	// changed, so the warden of each host with a request waiting for that repository can judge it. A nil GuidanceChanged
	// wakes no one.
	GuidanceChanged func(ctx context.Context, host, repository string)
	// Metrics is the telemetry Daemon the Steps counts a refused prompt in, as the manager's Metrics is. A nil Metrics
	// counts none.
	Metrics *telemetry.Daemon
	// Host is the Steps' own host name, which a start runs on when no epic, host, default or arrived host names another.
	Host  string
	Hosts hostexec.Hosts
	// Placement places the host each start names, and names the default host that a start naming none takes. A nil
	// Placement resolves a named host as hostNamed does, and has no default.
	Placement HostPlacer
	// HostLoad reads the one-minute load of a host, as a percent of its CPUs, for the process runs a task's implementer
	// enters (see implementerCommands). A nil HostLoad records no host load.
	HostLoad func(ctx context.Context, host string) (node.Load, error)
	// Live is the LiveRuns each step's gate is registered in while it runs (see gateRun.Live). A nil Live registers none.
	Live *LiveRuns
	// Lost judges each step's gate that ends on a machine it was sent to and that is gone (see gateRun.Lost). A nil Lost
	// judges none.
	Lost *MachineLoss
	// Roots holds the roots of each host, by the host's name, under which a step gate that a ruling moves to that host
	// readies its checkout (see gateMoveReady). A host Roots lacks is not moved to.
	Roots map[string]hostrepo.RootLister
}

// StepAdopter is what Readopt registers each open step with, and what Reconcile asks whether the step is live. Manager
// satisfies it.
type StepAdopter interface {
	ExpectStep(id string, observer StepObserver)
	StepLive(id string) bool
}

// Steps starts steps and reports their rows. Each started step's loop runs under a context Steps owns: loops holds the
// cancel of every loop that has not returned, causes holds the same cancels with a cause, and runs holds its stepRun, all
// by step id. idle is broadcast whenever a loop is removed from loops. adopter is what Readopt registered the steps with,
// and adopted holds the run Readopt rebuilt for each open row until Reconcile starts or settles it. starting holds the
// id of each start in flight and of each sweep of a worktree in progress (see hold), so a second start under that id is
// refused until the first returns. stored is the StepsConfig Stored callback, epicWake is the StepsConfig EpicWake
// callback, and subs holds each subscription Subscribe registered and Close has not removed.
type Steps struct {
	taskStages   func(context.Context) (ProofStages, error)
	sessions     stepSessions
	store        StepStore
	writer       *Writer
	pools        PoolCommands
	worktrees    string
	environ      []string
	logger       *slog.Logger
	haiku        *Haiku
	now          func() time.Time
	newTimer     func(time.Duration) (<-chan time.Time, func() bool)
	gateStateDir string
	gateScope    string
	readoptCheck func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error)
	readoptGate  func(ctx context.Context, row store.StepRow) (*gates.Gate, error)
	judgeBar     func(ctx context.Context, step, task string) ([]string, error)
	judgeNotes   func(ctx context.Context, step, task string) ([]string, error)
	escalation   func(ctx context.Context, epic, task, step string) (StepEscalation, error)
	unchanged    func(ctx context.Context, epic, task, step, commit string) (string, error)
	stored       func()
	epicWake     func(epic string)
	checks       stepTestRuns
	upkeep       UpkeepRecorder
	gateTriage   StepGateTriage
	metrics      *telemetry.Daemon
	host         string
	hosts        hostexec.Hosts
	placement    HostPlacer
	hostLoad     func(ctx context.Context, host string) (node.Load, error)
	live         *LiveRuns
	lost         *MachineLoss
	roots        map[string]hostrepo.RootLister
	readSources  func(context.Context, hostexec.Host, string, time.Duration) (guidanceRead, error)
	guidanceWake func(ctx context.Context, host, repository string)
	// readBound bounds each guidance read of a host (see readGuidance); zero is clearTimeout.
	readBound time.Duration

	// guidanceMu guards guidanceSeen, the text of the owner guidance last read for each host and common git directory
	// (see noteGuidance).
	guidanceMu   sync.Mutex
	guidanceSeen map[guidanceKey]string

	// closing closes when Close starts, once, under closeOnce. Each run of a step loop reads it (see
	// stepRunConfig.closing), and so does each purpose call (see askStepPurpose).
	closing   chan struct{}
	closeOnce sync.Once
	// startsEnded closes at EndStarts, once, under startsOnce, and bounds the cleanup of a start that failed. The flow's
	// drives make starts, and orreryd's shutdown waits for them before Close, so closing would come too late to end it.
	startsEnded chan struct{}
	startsOnce  sync.Once
	// purposes counts the purpose calls under way, which Close waits for. A call is added under mu, and only while
	// closing is open (see askStepPurpose).
	purposes sync.WaitGroup
	// cleanups counts the cleanups of restarted steps under way on their hosts, which Close waits for. One is added under
	// mu, and only while closing is open (see cleanRestartedStep).
	cleanups sync.WaitGroup

	mu       sync.Mutex
	loops    map[string]context.CancelFunc
	causes   map[string]context.CancelCauseFunc
	runs     map[string]*stepRun
	idle     *sync.Cond
	adopter  StepAdopter
	adopted  map[string]*stepRun
	starting map[string]bool
	subs     map[*StepSubscription]bool
	// calls counts the calls under way that can start or end work (see callsInFlight).
	calls callsInFlight
}

// NewSteps returns a Steps for cfg.
func NewSteps(cfg StepsConfig) *Steps {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	newTimer := cfg.NewTimer
	if newTimer == nil {
		newTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	steps := &Steps{
		sessions:     cfg.Sessions,
		store:        cfg.Store,
		writer:       cfg.Writer,
		pools:        cfg.Pools,
		worktrees:    cfg.Worktrees,
		environ:      cfg.Environ,
		logger:       logger,
		haiku:        cfg.Haiku,
		now:          cfg.Now,
		newTimer:     newTimer,
		taskStages:   cfg.TaskStages,
		gateStateDir: cfg.GateStateDir,
		gateScope:    cfg.GateScope,
		readoptCheck: cfg.ReadoptCheck,
		readoptGate:  cfg.ReadoptGate,
		judgeBar:     cfg.JudgeBar,
		judgeNotes:   cfg.JudgeNotes,
		escalation:   cfg.Escalation,
		unchanged:    cfg.Unchanged,
		stored:       cfg.Stored,
		epicWake:     cfg.EpicWake,
		gateTriage:   cfg.GateTriage,
		host:         cfg.Host,
		hosts:        cfg.Hosts,
		placement:    cfg.Placement,
		hostLoad:     cfg.HostLoad,
		live:         cfg.Live,
		lost:         cfg.Lost,
		roots:        cfg.Roots,
		guidanceWake: cfg.GuidanceChanged,
		loops:        map[string]context.CancelFunc{},
		causes:       map[string]context.CancelCauseFunc{},
		runs:         map[string]*stepRun{},
		adopted:      map[string]*stepRun{},
		starting:     map[string]bool{},
		subs:         map[*StepSubscription]bool{},
	}
	if cfg.Checks != nil {
		steps.checks = cfg.Checks
	}
	steps.upkeep = cfg.Upkeep
	steps.metrics = cfg.Metrics
	steps.idle = sync.NewCond(&steps.mu)
	steps.closing = make(chan struct{})
	steps.startsEnded = make(chan struct{})
	return steps
}

// judgeBarOf returns the judge bar of the step with id and task label: the Steps' JudgeBar asked for that step, or nil
// when the Steps has none.
func (s *Steps) judgeBarOf(id, task string) func(ctx context.Context) ([]string, error) {
	if s.judgeBar == nil {
		return nil
	}
	return func(ctx context.Context) ([]string, error) {
		return s.judgeBar(ctx, id, task)
	}
}

// judgeNotesOf returns the judge notes of the step with id and task label: the Steps' JudgeNotes asked for that step,
// or nil when the Steps has none.
func (s *Steps) judgeNotesOf(id, task string) func(ctx context.Context) ([]string, error) {
	if s.judgeNotes == nil {
		return nil
	}
	return func(ctx context.Context) ([]string, error) {
		return s.judgeNotes(ctx, id, task)
	}
}

// escalationOf returns the escalation of the step with id, epic and task label: the Steps' Escalation asked for that step,
// or nil when the Steps has none. A step's monitor is given its rulings through it at each monitor call.
func (s *Steps) escalationOf(id, epic, task string) func(ctx context.Context) (StepEscalation, error) {
	if s.escalation == nil {
		return nil
	}
	return func(ctx context.Context) (StepEscalation, error) {
		return s.escalation(ctx, epic, task, id)
	}
}

// stepSessionHost returns the host name a step's session is started under, given the host the step runs on, hostName, and
// the Steps' own host, own. The Steps' own host is the controller, whose name the manager stores under its own HostName,
// which need not equal the Steps' name, so such a step passes no host, and the manager runs it on the controller's Local.
func stepSessionHost(hostName, own string) string {
	if hostName == own {
		return ""
	}
	return hostName
}

// Start checks start and its caller, resolves its host (see startHost), takes the step's id (see startID), then resolves
// its gate on that host, which an agent gate turns into the step's agent, schema and prompt, and checks the schema. Its
// gate's grant names the step's epic and id. It then resolves its revision on that host, and starts the step under that
// id, which is start.ID, or a fresh one when it names none, and runs its loop. A refusal returns its error
// with an empty id and stores nothing; a read-only step's worktree is removed then too. A writing step runs in
// start.Workspace on its host. A read-only step gets a detached worktree at its start commit under the worktrees
// directory, which is removed when the step ends. Its checkout is
// fingerprinted before its agent starts, and a git error there refuses the start the same way. A folder whose stamp
// cannot be read refuses the start the same way. The step's monitor and judge calls carry the env of the stamp in
// effect for its folder. Any other StartStep error, after the row is written, ends the step failed with the start fault
// and returns its id with the error. A start with no Purpose and a Haiku caller asks Haiku for one once the row is written, in a goroutine
// the start does not wait for; a failed call or write is only logged. The row stores start.Role, the bytes of the
// prompt the session is started with, and its largest sections (see promptSectionsOf). The session's StepSession
// carries start.Role and the prompt's section (see promptSection). A start made for a Change's engineer takes the
// engineer's epic and task (see scopeDelegate), and one whose engineer ends meanwhile is stopped and refused.
func (s *Steps) Start(ctx context.Context, start StepStart) (string, error) {
	defer s.calls.enter()()
	if err := s.checkStart(ctx, start); err != nil {
		return "", err
	}
	start, engineer, err := s.scopeDelegate(ctx, start)
	if err != nil {
		return "", err
	}
	hostName, host, err := s.startHost(ctx, start)
	if err != nil {
		return "", err
	}
	if prepErr := s.prepareHost(ctx, hostName, host, start); prepErr != nil {
		return "", prepErr
	}
	id, release, err := s.startID(ctx, start.ID)
	if err != nil {
		return "", err
	}
	defer release()
	start.ID = id
	start, gate, offered, err := s.resolveStart(ctx, hostName, host, start)
	if err != nil {
		return "", err
	}
	start, err = s.withBlueprints(ctx, start)
	if err != nil {
		return "", err
	}
	commit, err := s.startPlace(ctx, host, start)
	if err != nil {
		return "", err
	}
	start = s.withGuidance(ctx, hostName, host, start)

	doneValue := cmp.Or(start.DoneValue, stepDefaultDone)
	gateLimit := cmp.Or(gate.limit, stepDefaultGateLimit)
	modelLimit := cmp.Or(start.ModelLimit, stepDefaultModelLimit)
	add := withPromptRow(store.StepAdd{
		ID: id, Agent: start.Agent, Agents: start.Agents, Prompt: start.Prompt, Schema: start.Schema,
		Workspace: start.Workspace, Revision: commit, DoneValue: doneValue, ReadOnly: start.ReadOnly,
		Owned: start.Owned, Unowned: start.Unowned, Gate: gate.argv, GateName: gate.name, GateSource: gate.source,
		GateNeeds: gate.needs, GateLimit: gateLimit, ModelLimit: modelLimit, Epic: start.Epic, Task: start.Task,
		Purpose: start.Purpose, Caller: start.Caller, Host: hostName, Unjudged: start.Unjudged,
		TriageGate: start.TriageGate, Scratch: start.Scratch,
	}, start)
	cfg := stepRunConfig{
		id: id, schema: start.Schema, doneValue: doneValue, sessions: s.sessions, store: s.store, writer: s.writer,
		logger: s.logger, host: host, writing: !start.ReadOnly, start: commit, owned: start.Owned,
		unowned:    start.Unowned,
		taskStages: start.TaskStages,
		gate:       gate.argv,
		gateLimit:  gateLimit, gateName: gate.name, gateSource: gate.source, grant: gate.grant, pools: s.pools,
		environ: s.environ, prompt: start.Prompt, now: s.now, modelLimit: modelLimit, agentGate: gate.agent,
		checks:   s.checks,
		stateDir: s.gateStateDir, scope: s.gateScope, returnCheck: start.ReturnCheck, unjudged: start.Unjudged,
		judgeBar: s.judgeBarOf(id, start.Task), judgeNotes: s.judgeNotesOf(id, start.Task),
		escalation: s.escalationOf(id, start.Epic, start.Task),
		unchanged:  s.unchanged,
		publish:    s.publish,
		wake:       s.stored,
		closing:    s.closing,
		epic:       start.Epic,
		repository: upkeepRepoOf(start.ReadOnly, start.Workspace),
		task:       start.Task,
		upkeep:     s.upkeep,
		triageFlag: start.TriageGate,
		triage:     s.gateTriage,
		hostName:   hostName,
		hostLoad:   s.hostLoad,
		live:       s.live,
		lost:       s.lost,
		hosts:      s.hosts, roots: s.roots,
		role: start.Role, promptBytes: add.PromptBytes, promptSections: add.PromptSections, metrics: s.metrics,
		endDelegates: s.endDelegatesOf(start.Role, start.ReadOnly, start.Epic, start.Task, id),
	}
	if start.ReadOnly {
		if err = s.addReadOnlyStep(ctx, host, start, id, commit, &add, &cfg); err != nil {
			return s.refuseStart(ctx, id, cfg.cleanup, err)
		}
	} else {
		cfg.dir = start.Workspace
	}
	if err = s.bindHaiku(ctx, host, &cfg, cfg.dir); err != nil {
		return s.refuseStart(ctx, id, cfg.cleanup, err)
	}

	if id, err = s.launchStep(ctx, start, cfg, offered, add); err != nil {
		return id, err
	}
	if err = s.checkDelegated(ctx, engineer, id); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Steps) launchStep(
	ctx context.Context, start StepStart, cfg stepRunConfig, offered string, add store.StepAdd,
) (string, error) {
	id := start.ID
	run := newStepRun(cfg)
	step := StepSession{
		ID: id, Dir: cfg.dir, Prompt: start.Prompt, Agent: start.Agent, Agents: start.Agents,
		Schema: offered, Host: stepSessionHost(cfg.hostName, s.host), Files: cfg.host,
		ReadOnly: start.ReadOnly && !start.Scratch,
		Role:     start.Role, Section: promptSection(start), Observer: run, Ops: []store.EngineOp{add},
	}
	// Do not hold admission over checkout or prompt preparation. A pause
	// that follows launch must find a registered loop it can stop.
	release, err := s.store.AdmitModel(ctx, start.Epic, store.NewModelWork)
	if err != nil {
		return s.refuseStart(ctx, id, cfg.cleanup, err)
	}
	defer release()
	if err = s.sessions.StartStep(ctx, step); err != nil {
		return s.startFailed(ctx, id, run, err)
	}
	s.askStepPurpose(ctx, id, start, cfg.haiku)
	s.runLoop(ctx, id, run)
	return id, nil
}

// promptSectionCount is how many of a step's prompt's largest sections its row stores.
const promptSectionCount = 12

// promptSectionsOf returns the promptSectionCount largest sections of size, by bytes, as a step row stores them, nil
// when the prompt has none.
func promptSectionsOf(size promptsize.Size) []store.PromptSection {
	largest := size.Largest(promptSectionCount)
	if len(largest) == 0 {
		return nil
	}
	out := make([]store.PromptSection, len(largest))
	for i, sec := range largest {
		out[i] = store.PromptSection{Name: sec.Name, Bytes: sec.Bytes}
	}
	return out
}

// withPromptRow returns add with the role, the bytes and the largest sections of start.Prompt, as a step row stores
// them, set on it.
func withPromptRow(add store.StepAdd, start StepStart) store.StepAdd {
	size := promptsize.Measure(start.Prompt)
	add.Role = start.Role
	add.PromptBytes = size.Bytes
	add.PromptSections = promptSectionsOf(size)
	return add
}

// promptSection returns the section a step start observes its prompt's bytes under: the folded name of the largest
// top-level `## ` heading of start.Prompt. A step a session started has no role, so it has no section either, and so
// does a prompt with no such heading.
func promptSection(start StepStart) string {
	if start.Role == "" {
		return ""
	}
	return promptsize.Measure(start.Prompt).Heading()
}

// addReadOnlyStep adds the detached worktree of the read-only step id on host at commit, under the worktrees directory.
// An add that fails on a worktree an earlier start under the same id left there, having stored no step, clears it and
// is made again (addStartWorktree). It records the checkout's state in add, and sets cfg to run in the worktree and to
// remove it when the step ends. A scratch step records no state, so its checkout is never compared. cfg's cleanup is
// set only once the worktree exists, so a caller that refuses the start on the error removes exactly what was added.
func (s *Steps) addReadOnlyStep(
	ctx context.Context, host hostexec.Host, start StepStart, id, commit string, add *store.StepAdd, cfg *stepRunConfig,
) error {
	wt := filepath.Join(s.worktrees, id)
	if err := addStartWorktree(ctx, host, start.Workspace, wt, commit); err != nil {
		return err
	}
	add.Worktree = wt
	cfg.cleanup = func(ctx context.Context) error {
		return removeStepWorktree(ctx, host, start.Workspace, wt)
	}
	cfg.dir = wt
	if start.Scratch {
		return nil
	}
	checkout, err := stepGitCheckout(ctx, host, wt)
	if err != nil {
		return fmt.Errorf("fingerprint worktree %s: %w", wt, err)
	}
	cfg.checkout = checkout
	add.CheckoutHead, add.CheckoutHash = checkout.head, checkout.hash
	return nil
}

// startPlace returns the commit start's revision resolves to on host, the Host start runs on. A writing start's
// workspace must be a linked worktree on that host, which checkWritingWorkspace checks.
func (s *Steps) startPlace(ctx context.Context, host hostexec.Host, start StepStart) (string, error) {
	if !start.ReadOnly {
		err := checkWritingWorkspace(ctx, host, start.Workspace)
		if err != nil {
			return "", err
		}
	}
	revision := start.Revision
	if revision == "" {
		revision = "HEAD"
	}
	commit, err := stepGitResolve(ctx, host, start.Workspace, revision)
	if err != nil {
		return "", fmt.Errorf("resolve revision %q: %w", revision, err)
	}
	return commit, nil
}

// prepareHost readies host, the host named hostName that start runs on: start's workspace must be a directory there, and
// a host other than the Steps' own gets a copy of each file start carries, at the same path.
func (s *Steps) prepareHost(ctx context.Context, hostName string, host hostexec.Host, start StepStart) error {
	if err := checkDirOn(ctx, host, start.Workspace); err != nil {
		return err
	}
	if hostName == s.host || len(start.Carry) == 0 {
		return nil
	}
	local, err := s.hostNamed(s.host)
	if err != nil {
		return err
	}
	if err = carryFiles(ctx, local, host, start.Carry); err != nil {
		return fmt.Errorf("start step on host %s: %w", hostName, err)
	}
	return nil
}

// startHost returns the name of the host start runs on, and the Host of that name (see startHostName). A name that
// resolves to no Host is returned wrapped with the name.
func (s *Steps) startHost(ctx context.Context, start StepStart) (string, hostexec.Host, error) {
	name, err := s.startHostName(ctx, start)
	if err != nil {
		return "", nil, err
	}
	host, err := s.hostNamed(name)
	if err != nil {
		return "", nil, err
	}
	return name, host, nil
}

// startHostName returns the orrery name of the host start runs on, in this order: the host of start's epic when start
// names a stored epic, which a start.Host that differs from refuses; start.Host, placed by Placement; the default host,
// when Placement names one; start.Arrived when it is set; else the Steps' own host. A nil Placement places nothing, so
// start.Host is taken as it is named and has no default. Any other read error is returned wrapped.
func (s *Steps) startHostName(ctx context.Context, start StepStart) (string, error) {
	if start.Epic != "" {
		stored, err := s.store.EpicHost(ctx, start.Epic)
		if err != nil && !errors.Is(err, store.ErrNoEpic) {
			return "", fmt.Errorf("read host of epic %s: %w", start.Epic, err)
		}
		if err == nil {
			if start.Host != "" && start.Host != stored {
				return "", fmt.Errorf("step names host %s, but epic %s runs on host %s", start.Host, start.Epic, stored)
			}
			return stored, nil
		}
	}
	if start.Host != "" {
		if s.placement == nil {
			return start.Host, nil
		}
		return s.place(start.Host)
	}
	if s.placement != nil && s.placement.Default() != "" {
		return s.place("")
	}
	if start.Arrived != "" {
		return start.Arrived, nil
	}
	return s.host, nil
}

// place returns the name Placement places named on, wrapping its error with the placement. A named host that is unknown
// or unreachable keeps its name at the end of the error.
func (s *Steps) place(named string) (string, error) {
	name, err := s.placement.Place(named)
	if err != nil {
		return "", fmt.Errorf("place host: %w", err)
	}
	return name, nil
}

// hostNamed returns the Host named name on the Steps' Hosts. A Steps with no Hosts, which a Steps built without
// NewSteps has, resolves every name to the local host, as hostexec.LocalHosts does. A name that resolves to no Host is
// returned wrapped with the name.
func (s *Steps) hostNamed(name string) (hostexec.Host, error) {
	hosts := s.hosts
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	host, err := hosts.Host(name)
	if err != nil {
		return nil, fmt.Errorf("find host %q: %w", name, err)
	}
	return host, nil
}

// resolveStart resolves start's gate on host, the Host named hostName, and returns start as the step runs it, with the
// gate, and the schema its session is given, which offers upkeep to a step with an epic or read-only (see
// offeredSchema). An agent gate sets start's agent, schema and prompt, and the schema is checked whatever set it. A
// refusal returns its error and no start.
func (s *Steps) resolveStart(
	ctx context.Context, hostName string, host hostexec.Host, start StepStart,
) (StepStart, stepGate, string, error) {
	gate, err := s.resolveStepGate(ctx, hostName, host, start)
	if err != nil {
		return StepStart{}, stepGate{}, "", err
	}
	start, err = agentGateStart(start, gate)
	if err != nil {
		return StepStart{}, stepGate{}, "", err
	}
	err = checkStepSchema(start.Schema)
	if err != nil {
		return StepStart{}, stepGate{}, "", err
	}
	offered, err := offeredSchema(start.Schema, start.Epic, start.ReadOnly)
	if err != nil {
		return StepStart{}, stepGate{}, "", err
	}
	return start, gate, offered, nil
}

// startFailed handles a StartStep error for the step id run runs. A refusal stored nothing, so it removes the step's
// worktree and returns the refusal with an empty id. Any other error ends the step failed, naming the start fault, since
// its session never started, and returns its id with the error. The caller's ctx may have ended the start, so the
// removal and the failed end run without it. The step has no loop for Close to end, so EndStarts ends its host work.
func (s *Steps) startFailed(ctx context.Context, id string, run *stepRun, err error) (string, error) {
	var refused stepRefusedError
	if errors.As(err, &refused) {
		return s.refuseStart(ctx, id, run.cleanup, refused.err)
	}
	run.closing = s.startsEnded
	run.finishFault(context.WithoutCancel(ctx), store.StepFaultStart, err.Error())
	return id, fmt.Errorf("start step %s: %w", id, err)
}

// refuseStart refuses a start that stored nothing. It runs cleanup, when there is one, to remove the step's worktree,
// without the caller's ctx so a canceled start still cleans up, and returns err with an empty id. EndStarts ends the
// cleanup for all callers at shutdown. A failed removal is logged. SweepWorktrees on the next ready host or a start
// under the same id can clear a recognized leftover. Ambiguous entries are left alone (see addStartWorktree).
func (s *Steps) refuseStart(
	ctx context.Context, id string, cleanup func(context.Context) error, err error,
) (string, error) {
	if cleanup != nil {
		cleanCtx, cancel := cancelOnClose(context.WithoutCancel(ctx), s.startsEnded)
		defer cancel()
		if cleanErr := cleanup(cleanCtx); cleanErr != nil {
			s.logger.ErrorContext(ctx, "clean up refused step", "step", id, "err", cleanErr)
		}
	}
	return "", err
}

// bindHaiku sets cfg's haiku to the caller a step whose folder is folder makes its monitor and judge calls with. With
// no Haiku it sets none. The stamp in effect for folder, found from the HOME entry of the Steps' environ, which must be
// an absolute path, sets the env of each call's --settings. folder is on host, the step's host, so the stamp is read
// through host's files. With no stamp, the caller is the Steps' Haiku as it is.
func (s *Steps) bindHaiku(ctx context.Context, host hostexec.Files, cfg *stepRunConfig, folder string) error {
	if s.haiku == nil {
		return nil
	}
	home, err := holderhost.StampHome(s.environ)
	if err != nil {
		return fmt.Errorf("find step stamp: %w", err)
	}
	found, err := stamp.Find(ctx, host, home, folder)
	if err != nil {
		return fmt.Errorf("find step stamp: %w", err)
	}
	if found.Folder == "" {
		cfg.haiku = s.haiku
		return nil
	}
	cfg.haiku = s.haiku.withEnv(found.Env)
	return nil
}

// bindHaikuLazily sets cfg's haiku, as bindHaiku does, to a caller that reads the stamp of folder through host at its
// first call rather than now. A step re-adopted at a restart binds this way, so the re-adoption does not wait on a host
// that is not answering; the first monitor or judge call waits for it instead, as any other call to that host does. The
// HOME entry of the Steps' environ is checked now, since it needs no host: one that is not an absolute path fails.
func (s *Steps) bindHaikuLazily(host hostexec.Files, cfg *stepRunConfig, folder string) error {
	if s.haiku == nil {
		return nil
	}
	if _, err := holderhost.StampHome(s.environ); err != nil {
		return fmt.Errorf("find step stamp: %w", err)
	}
	cfg.haiku = &stampedHaiku{steps: s, host: host, folder: folder}
	return nil
}

// stampedHaiku is the Haiku caller of a re-adopted step. Its first call binds the caller of the stamp in effect for
// folder, read through host as bindHaiku reads it, and each call goes to that caller. A first call whose stamp cannot
// be read fails, and the next call reads it again.
type stampedHaiku struct {
	steps  *Steps
	host   hostexec.Files
	folder string

	mu    sync.Mutex
	bound haikuCaller
}

// Call binds the caller when no call has bound it yet, then makes the call through it.
func (h *stampedHaiku) Call(ctx context.Context, schema, input string) (json.RawMessage, error) {
	h.mu.Lock()
	bound := h.bound
	if bound == nil {
		var cfg stepRunConfig
		if err := h.steps.bindHaiku(ctx, h.host, &cfg, h.folder); err != nil {
			h.mu.Unlock()
			return nil, err
		}
		bound, h.bound = cfg.haiku, cfg.haiku
	}
	h.mu.Unlock()
	raw, err := bound.Call(ctx, schema, input)
	if err != nil {
		return nil, fmt.Errorf("haiku call from %s: %w", h.folder, err)
	}
	return raw, nil
}

// Status returns the step row with id. It returns an error matching store.ErrNoStep when no step has that id.
func (s *Steps) Status(ctx context.Context, id string) (store.StepRow, error) {
	row, err := s.store.Step(ctx, id)
	if err != nil {
		return store.StepRow{}, fmt.Errorf("read step %s: %w", id, err)
	}
	return row, nil
}

// List returns the labeled step rows narrowed to epic when it is not empty and to task when it is not empty, oldest
// first. A step started without an epic is never listed.
func (s *Steps) List(ctx context.Context, epic, task string) ([]store.StepRow, error) {
	rows, err := s.store.LabelledSteps(ctx, epic, task)
	if err != nil {
		return nil, fmt.Errorf("list labeled steps: %w", err)
	}
	return rows, nil
}

// Listings returns the listings of the labeled steps narrowed to epic when it is not empty and to task when it is not
// empty, oldest first. A step started without an epic is never listed.
func (s *Steps) Listings(ctx context.Context, epic, task string) ([]store.StepListing, error) {
	listings, err := s.store.StepListings(ctx, epic, task)
	if err != nil {
		return nil, fmt.Errorf("list labeled step listings: %w", err)
	}
	return listings, nil
}

// RunningListings returns the listings of the labeled steps that have not ended, narrowed as Listings narrows them,
// oldest first, and by epic how many of the narrowed labeled steps have ended. It reads no ended step's row.
func (s *Steps) RunningListings(ctx context.Context, epic, task string) ([]store.StepListing, map[string]int, error) {
	listings, ended, err := s.store.RunningStepListings(ctx, epic, task)
	if err != nil {
		return nil, nil, fmt.Errorf("list running step listings: %w", err)
	}
	return listings, ended, nil
}

// runLoop runs run in its own goroutine under a context derived from ctx's values, not its cancellation, so the loop
// outlives the Start call. The run arms its deadline timers with the Steps' newTimer, and its loop stops the armed timer
// when the loop returns. The context's cancel, with and without a cause, and run are kept in loops, causes and runs
// until the loop returns, and then they are removed and the cancel is called.
func (s *Steps) runLoop(ctx context.Context, id string, run *stepRun) {
	loop, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	run.newTimer = s.newTimer
	s.mu.Lock()
	s.loops[id] = func() { cancel(nil) }
	s.causes[id] = cancel
	s.runs[id] = run
	s.mu.Unlock()
	go func() {
		defer s.endLoop(id)
		run.run(loop)
	}()
}

// endLoop removes the loop of id from loops, causes and runs, wakes any Close waiting on loops, and cancels the loop's
// context.
func (s *Steps) endLoop(id string) {
	s.mu.Lock()
	cancel := s.loops[id]
	delete(s.loops, id)
	delete(s.causes, id)
	delete(s.runs, id)
	s.idle.Broadcast()
	s.mu.Unlock()
	cancel()
}

// checkStepStart reports whether start's prompt, id, workspace path and owned paths are usable, before anything is
// stored or any worktree is added. The workspace must be absolute here; Start checks that it exists on the step's host
// once the host is resolved. A writing step that is not Unowned needs at least one owned path, because an empty list would
// let it change nothing. Start checks the schema once the gate has set it.
func checkStepStart(start StepStart) error {
	if start.Prompt == "" {
		return ErrEmptyPrompt
	}
	if start.ID != "" && checkID(start.ID) != nil {
		return fmt.Errorf("%w: %q", ErrBadStepID, start.ID)
	}
	if err := checkAbsDir(start.Workspace); err != nil {
		return err
	}
	if !start.ReadOnly && !start.Unowned && len(start.Owned) == 0 {
		return fmt.Errorf("%w: a writing step needs owned_paths", ErrBadOwned)
	}
	if start.Scratch && !start.ReadOnly {
		return fmt.Errorf("%w: a scratch step must be read-only", ErrBadOwned)
	}
	for _, path := range start.Owned {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("%w: %q is not a relative path inside the repository", ErrBadOwned, path)
		}
	}
	return nil
}

// checkStart reports whether start may be started: checkStepStart must pass, and then checkCaller must allow its caller.
func (s *Steps) checkStart(ctx context.Context, start StepStart) error {
	if err := checkStepStart(start); err != nil {
		return err
	}
	return s.checkCaller(ctx, start.Caller)
}

// checkCaller reports whether caller may start a step. The zero caller is an in-process start and is always allowed. A
// caller that names a sessions row is allowed, and one that names no row is refused with an error matching ErrNoCaller,
// since the step's end would have nowhere to go. A read error is returned wrapped.
func (s *Steps) checkCaller(ctx context.Context, caller store.EpicCaller) error {
	if caller == (store.EpicCaller{}) {
		return nil
	}
	_, found, err := s.store.CallerSession(ctx, caller)
	if err != nil {
		return fmt.Errorf("resolve caller of step: %w", err)
	}
	if found {
		return nil
	}
	name := caller.Session
	if name == "" {
		name = fmt.Sprintf("server %q pane %s", caller.Server, caller.Pane)
	}
	return fmt.Errorf("%w: %s", ErrNoCaller, name)
}

// startID returns the id a start runs under and the release that frees it once Start returns. Every start holds its id
// while it runs, a fresh one too, so a second start under that id is refused with ErrStepExists while the first is in
// flight and before its row is stored, and so is a start while a sweep of its worktree holds the id (see
// SweepWorktrees). A start with no id gets a fresh one. An id a stored step already has is refused the same way, and
// holds nothing. Any other store read error is returned wrapped, so errors.Is still matches it.
func (s *Steps) startID(ctx context.Context, id string) (string, func(), error) {
	fresh := id == ""
	if fresh {
		var err error
		if id, err = newSessionID(); err != nil {
			return "", nil, err
		}
	}
	release, taken := s.hold(id)
	if !taken {
		return "", nil, fmt.Errorf("%w: %s", ErrStepExists, id)
	}
	if fresh {
		return id, release, nil
	}
	_, err := s.store.Step(ctx, id)
	if !errors.Is(err, store.ErrNoStep) {
		release()
		if err != nil {
			return "", nil, fmt.Errorf("read step %s: %w", id, err)
		}
		return "", nil, fmt.Errorf("%w: %s", ErrStepExists, id)
	}
	return id, release, nil
}

// hold takes id in starting, for a start or a sweep of its worktree, so that no other start or sweep takes it until the
// returned release gives it back. It reports false, and takes nothing, when id is held already.
func (s *Steps) hold(id string) (release func(), taken bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.starting[id] {
		return nil, false
	}
	s.starting[id] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.starting, id)
	}, true
}

// stepGate is the gate a step runs: its argv and limit, with the name it was resolved from, the file that declares it,
// the pool members it holds and the grant a run of it queues. An agent gate has its definition in agent and no argv,
// needs or grant. A start that names no gate has no name, source, needs, grant or agent, and a zero limit.
type stepGate struct {
	argv   []string
	limit  time.Duration
	name   string
	source string
	needs  []store.StepNeed
	grant  grants.Request
	agent  *gates.Gate
}

// resolveStepGate returns the gate start runs. A CommandGate or an AgentGate is the gate as the start gives it, checked
// by dataCommandGate or dataAgentGate, and no file is read for it. A CommandGate is checked first, so it also refuses a
// start that sets an AgentGate. A start without GateName runs no gate, and GatesFile set without GateName is refused. A
// named gate is resolved once on host, from start.GatesFile or else the project file for start.Workspace. An agent gate
// returns here, before any pool file is read. Any other named gate has the pools every pool file for start.Workspace
// declares loaded with it, on host. It is refused with an error matching ErrBadGate when GatesFile is not absolute,
// when the name does not resolve, when the pool files do not load, and when a need is for a pool no pool file declares.
// The resolved argv is used as the gate's definition gives it; nothing is looked up on PATH. A gate's grant names hostName,
// the name of host, as its host.
func (s *Steps) resolveStepGate(
	ctx context.Context, hostName string, host hostexec.Host, start StepStart,
) (stepGate, error) {
	if start.ProofGate != nil {
		return proofStepGate(start)
	}
	if start.CommandGate != nil {
		return s.dataCommandGate(ctx, hostName, host, start)
	}
	if start.AgentGate != nil {
		return dataAgentGate(start)
	}
	if start.GateName == "" {
		if start.GatesFile != "" {
			return stepGate{}, fmt.Errorf("%w: gates file %s is set without a gate name", ErrBadGate, start.GatesFile)
		}
		return stepGate{}, nil
	}
	if start.GatesFile != "" && !filepath.IsAbs(start.GatesFile) {
		return stepGate{}, fmt.Errorf("%w: gates file %s is not an absolute path", ErrBadGate, start.GatesFile)
	}
	getenv := stepGetenv(s.environ)
	resolved, err := gates.Resolve(ctx, host, start.GateName, start.GatesFile, start.Workspace, getenv)
	if err != nil {
		return stepGate{}, fmt.Errorf("%w: %w", ErrBadGate, err)
	}
	if resolved.Agent != "" {
		return stepGate{
			name: start.GateName, source: resolved.Source, limit: resolved.Limit, agent: &resolved.Gate,
		}, nil
	}
	grant, err := stepGrant(
		ctx, hostName, host, start.Workspace, start.GateName, resolved.Argv, gateGrantNeeds(resolved.Needs), getenv,
	)
	if err != nil {
		return stepGate{}, err
	}
	grant.Epic, grant.Ref, grant.Task = start.Epic, start.ID, start.Task
	grant.Starting = grants.Requirement(resolved.Starting)
	grant.Routes, err = s.stepRoutes(ctx, host, start.Epic, resolved.Argv)
	if err != nil {
		return stepGate{}, err
	}
	return stepGate{
		argv: resolved.Argv, limit: resolved.Limit, name: start.GateName, source: resolved.Source,
		needs: stepNeeds(resolved.Needs), grant: grant,
	}, nil
}

// stepRoutes returns the routes the grant request of a step gate that runs argv carries, for a step of epic: the routes of
// the epic's base (see baseRoutes). A step with no epic has none, and so does one whose epic is not stored, since such an
// epic has no base to read. A Steps with no store, which one built without NewSteps may be, reads no epic.
func (s *Steps) stepRoutes(
	ctx context.Context,
	host hostexec.Host,
	epic string,
	argv []string,
) ([]grants.Route, error) {
	if FleetRuled(s.pools) || epic == "" || s.store == nil {
		return nil, nil
	}
	row, err := s.store.Epic(ctx, epic)
	switch {
	case errors.Is(err, store.ErrNoEpic):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("%w: epic %s: %w", ErrBadGate, epic, err)
	}
	routes, err := baseRoutes(ctx, host, row, argv)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadGate, err)
	}
	return routes, nil
}

// stepGateSourceData is the source a step is stored with when its gate is given as data rather than read from a file.
const stepGateSourceData = "data"

// dataCommandGate returns the gate of start, whose CommandGate is set, and resolves no gate by name. It is refused with
// an error matching ErrBadGate when start also sets AgentGate, GateName or GatesFile, when start is read-only, and when
// the gate has no name, no argv, an agent or assertions, or a limit under a second. Its needs are granted from the pools
// the workspace's pool files declare, as a named gate's are, and a need for a pool no pool file declares is refused.
func (s *Steps) dataCommandGate(
	ctx context.Context, hostName string, host hostexec.Host, start StepStart,
) (stepGate, error) {
	gate := *start.CommandGate
	switch {
	case start.AgentGate != nil || start.GateName != "" || start.GatesFile != "":
		return stepGate{}, fmt.Errorf(
			"%w: command gate %s is given as data, so the start must leave AgentGate, GateName and GatesFile empty",
			ErrBadGate, gate.Name,
		)
	case start.ReadOnly:
		return stepGate{}, fmt.Errorf("%w: command gate %s runs only in a writing step", ErrBadGate, gate.Name)
	case gate.Name == "":
		return stepGate{}, fmt.Errorf("%w: command gate has no name", ErrBadGate)
	case len(gate.Argv) == 0:
		return stepGate{}, fmt.Errorf("%w: command gate %s has no argv", ErrBadGate, gate.Name)
	case gate.Agent != "" || len(gate.Assertions) > 0:
		return stepGate{}, fmt.Errorf("%w: command gate %s names an agent or assertions", ErrBadGate, gate.Name)
	case gate.Limit < time.Second:
		return stepGate{}, fmt.Errorf(
			"%w: command gate %s limit %s is under a second", ErrBadGate, gate.Name, gate.Limit,
		)
	}
	grant, err := stepGrant(ctx, hostName, host, start.Workspace, gate.Name, gate.Argv, gateGrantNeeds(gate.Needs),
		stepGetenv(s.environ))
	if err != nil {
		return stepGate{}, err
	}
	grant.Epic, grant.Ref, grant.Task = start.Epic, start.ID, start.Task
	grant.Starting = grants.Requirement(gate.Starting)
	grant.Routes, err = s.stepRoutes(ctx, host, start.Epic, gate.Argv)
	if err != nil {
		return stepGate{}, err
	}
	return stepGate{
		argv: gate.Argv, limit: gate.Limit, name: gate.Name, source: stepGateSourceData,
		needs: stepNeeds(gate.Needs), grant: grant,
	}, nil
}

// dataAgentGate returns the gate of start, whose AgentGate is set, and reads no file. It is refused with an error
// matching ErrBadGate when start also names a gate or a gates file, and when the gate has no name, no agent, no
// assertion, a limit under a second, or an argv or needs. The file parser refuses each of those for an agent gate, and
// the run would otherwise drop argv or needs, or end the step overtime at its first check.
func dataAgentGate(start StepStart) (stepGate, error) {
	gate := *start.AgentGate
	switch {
	case start.GateName != "" || start.GatesFile != "":
		return stepGate{}, fmt.Errorf(
			"%w: agent gate %s is given as data, so the start must leave GateName and GatesFile empty",
			ErrBadGate, gate.Name,
		)
	case gate.Name == "":
		return stepGate{}, fmt.Errorf("%w: agent gate has no name", ErrBadGate)
	case gate.Agent == "":
		return stepGate{}, fmt.Errorf("%w: agent gate %s names no agent", ErrBadGate, gate.Name)
	case len(gate.Assertions) == 0:
		return stepGate{}, fmt.Errorf("%w: agent gate %s has no assertion", ErrBadGate, gate.Name)
	case len(gate.Argv) > 0 || len(gate.Needs) > 0:
		return stepGate{}, fmt.Errorf("%w: agent gate %s takes no argv or needs", ErrBadGate, gate.Name)
	case gate.Limit < time.Second:
		return stepGate{}, fmt.Errorf(
			"%w: agent gate %s limit %s is under a second", ErrBadGate, gate.Name, gate.Limit,
		)
	}
	return stepGate{name: gate.Name, source: stepGateSourceData, limit: gate.Limit, agent: &gate}, nil
}

// stepGrant returns the grant request a step gate runs under in workspace, of kind grants.KindStepGate (see gateGrant).
// The request names workspace as the repository the gate belongs to: a step's workspace is its repository, which a
// read-only step's worktree is cut from.
func stepGrant(
	ctx context.Context,
	hostName string,
	host hostexec.Host,
	workspace, gateName string,
	argv []string,
	needs []grants.Need,
	getenv func(string) string,
) (grants.Request, error) {
	req, err := gateGrant(ctx, grants.KindStepGate, hostName, host, workspace, gateName, argv, needs, getenv)
	if err != nil {
		return grants.Request{}, err
	}
	req.Repository = workspace
	return req, nil
}

// gateGrant returns the grant request of kind a gate runs under in workspace: the project and the pool definitions
// every pool file for workspace declares on host, with needs and argv as the command. The request names hostName, the
// name of host, as its host, so the broker follows that host's processes for the grant. It is refused with an error
// matching ErrBadGate when the pool files do not load, or when a need is for a pool no pool file declares, which the
// error names gateName for.
func gateGrant(
	ctx context.Context,
	kind grants.Kind,
	hostName string,
	host hostexec.Host,
	workspace, gateName string,
	argv []string,
	needs []grants.Need,
	getenv func(string) string,
) (grants.Request, error) {
	project, defs, err := pools.Load(ctx, host, workspace, getenv)
	if err != nil {
		return grants.Request{}, fmt.Errorf("%w: %w", ErrBadGate, err)
	}
	for _, need := range needs {
		if !slices.ContainsFunc(defs, func(p pools.Pool) bool { return p.Name == need.Pool }) {
			return grants.Request{}, fmt.Errorf(
				"%w: gate %s needs pool %s, which no pool file declares", ErrBadGate, gateName, need.Pool,
			)
		}
	}
	return grants.Request{
		Project: project, Pools: defs, Needs: needs, ClientPID: os.Getpid(), Command: argv, Host: hostName, Kind: kind,
	}, nil
}

// agentGateStart returns start as the step of gate runs it when gate is an agent gate: the gate's agent, the verdict
// schema, the done value "done" and the prompt the gate builds from start's prompt. A start for any other gate is
// returned unchanged. An agent gate's start is refused with an error matching ErrBadGate when it is a writing start, or
// when it names an agent, schema or done value, since the gate supplies them.
func agentGateStart(start StepStart, gate stepGate) (StepStart, error) {
	if gate.agent == nil {
		return start, nil
	}
	if !start.ReadOnly {
		return StepStart{}, fmt.Errorf("%w: agent gate %s runs only in a read-only step", ErrBadGate, gate.name)
	}
	if start.Agent != "" || start.Schema != "" || start.DoneValue != "" {
		return StepStart{}, fmt.Errorf(
			"%w: agent gate %s supplies the agent, schema and done value, so the start must leave them empty",
			ErrBadGate, gate.name,
		)
	}
	start.Agent = gate.agent.Agent
	start.Schema = gates.VerdictSchema
	start.DoneValue = stepDefaultDone
	start.Prompt = gates.Prompt(*gate.agent, start.Prompt)
	return start, nil
}

// stepNeeds returns needs as the store records them.
func stepNeeds(needs []gates.Need) []store.StepNeed {
	out := make([]store.StepNeed, 0, len(needs))
	for _, need := range needs {
		out = append(out, store.StepNeed{Pool: need.Pool, Count: need.Count})
	}
	return out
}

// gateGrantNeeds returns needs as the grants a gate's run requests them.
func gateGrantNeeds(needs []gates.Need) []grants.Need {
	out := make([]grants.Need, 0, len(needs))
	for _, need := range needs {
		out = append(out, grants.Need{Pool: need.Pool, Count: need.Count})
	}
	return out
}

// storedGrantNeeds returns the needs a step row stores as the grants a gate's run requests them.
func storedGrantNeeds(needs []store.StepNeed) []grants.Need {
	out := make([]grants.Need, 0, len(needs))
	for _, need := range needs {
		out = append(out, grants.Need{Pool: need.Pool, Count: need.Count})
	}
	return out
}

// stepGetenv returns a lookup of name in environ. The last entry for name wins, as it does in a process's environment.
func stepGetenv(environ []string) func(string) string {
	return func(name string) string {
		value := ""
		for _, entry := range environ {
			if key, val, found := strings.Cut(entry, "="); found && key == name {
				value = val
			}
		}
		return value
	}
}

func proofStepGate(start StepStart) (stepGate, error) {
	req := start.ProofGate
	if start.ReadOnly || start.CommandGate != nil || start.AgentGate != nil ||
		start.GateName != "" || start.GatesFile != "" ||
		req.Stage != TaskGate || req.GateDigest == "" || req.Gate == "" || req.Step != start.ID ||
		req.Change != start.Epic ||
		req.Task != start.Task ||
		req.Base != start.Revision {
		return stepGate{}, fmt.Errorf("%w: inconsistent task proof gate", ErrBadGate)
	}
	data, err := json.Marshal(req)
	if err != nil {
		return stepGate{}, fmt.Errorf("encode task proof gate: %w", err)
	}
	return stepGate{name: req.Gate, source: taskGateSource + string(data)}, nil
}
