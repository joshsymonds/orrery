package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/promptsize"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// ErrBadOwned reports a step whose owned paths are refused: an owned path that is absolute or reaches outside the
// repository, or a writing step that names no owned path.
var ErrBadOwned = errors.New("step owned paths are refused")

// ErrNoCaller reports a step start whose caller resolves to no orrery session, or a call that carries no caller header,
// so the step's end would have nowhere to go.
var ErrNoCaller = errors.New(
	"a step is started from an Orrery session, a pane or a headless session, where the step's end can return; " +
		"the step's end would have nowhere to go")

// stepDefaultDone is the status a step's done return carries when its StepStart names none.
const stepDefaultDone = "done"

// StepStart describes a step to start. A writing step (ReadOnly false) runs in Workspace, a linked worktree, and its
// done return is checked against its commit and Owned paths. A writing step needs at least one Owned path, or the start
// is refused with ErrBadOwned. A read-only step runs in a detached worktree at Revision, which is removed when the step
// ends. Revision names the start commit and empty means HEAD. DoneValue empty means "done". Caller is the session or
// pane that started the step, which the step is stored with (see store.StepAdd). A non-zero Caller that names no
// sessions row is refused with ErrNoCaller, and a zero Caller is an in-process start. Host is the orrery name of the
// host the start names, which the Steps service sets from the call's host field. Arrived is the orrery name of the host
// the call arrived as, which the service sets from its host header. A start runs on the host startHost picks from Host,
// the default host, Arrived and the Steps' own host, in that order.
//
// Agents, when set, is a JSON object of inline definitions. Agent selects an inline definition or, if none, a role read
// on the controller at each spawn. The step stores Agents for respawn. Claude receives the original --agents JSON or
// the role's rendering (see session.StepAgents) and --effort, without --model. Codex receives the selected model,
// effort, instructions, tool policy and schema directly. Invalid definitions are refused with an error matching
// ErrBadAgents before anything is stored.
//
// Purpose is the step's purpose, stored with it. Empty asks Haiku for one from the step's prompt, when a Haiku caller
// is configured; the answer is stored once it arrives, and the start does not wait for it (see askStepPurpose).
//
// DeliveryID, when set, starts a delivery execution under that id, 32 lowercase hex digits the controller chose and keeps
// across retries. Only the controller sets it; the Steps service never does. A taken id is refused with
// ErrDeliveryStarted and starts nothing, so a retried start launches once. A delivery execution needs a Purpose, no
// Caller, and a Schema of status and summary unless it is a read-only Conversation. Every valid return ends it
// (see stepRun.settleDelivery).
type StepStart struct {
	PlacementReason  string
	Goal             *v1.GoalSpec
	DeliveryID       string
	PreparedWorktree string // a controller-prepared, independent Delivery checkout
	Conversation     bool   // controller conversation with decisions recorded by tools

	Agent     string
	Agents    string
	Prompt    string
	Schema    string
	Workspace string
	Revision  string
	ReadOnly  bool
	Owned     []string
	DoneValue string
	Purpose   string
	Caller    store.Caller
	Host      string
	Arrived   string // the orrery name of the host the start call arrived as, or "" when it arrived as none
}

// StepStore reads the step rows Steps reports, the turn ends their sessions stored, whether their sessions did work (see
// store.Store.StepWorked), and the rate limits their sessions were rejected with, the work a session waits on (see
// store.Store.PendingSteps), the listings of the steps a caller started, and the sessions row a caller names,
// which Start checks a caller against before it stores a step. It also stores a step's purpose once, when the step has
// none (see SetStepPurpose). *store.Store satisfies it.
type StepStore interface {
	Step(ctx context.Context, id string) (store.StepRow, error)
	SetStepPurpose(ctx context.Context, id, purpose string) error
	OpenSteps(ctx context.Context) ([]store.StepRow, error)
	StepTurn(ctx context.Context, id string) (store.StepTurnEnd, bool, error)
	StepWorked(ctx context.Context, id string) (bool, error)
	StepRateLimit(ctx context.Context, id string) (store.RateLimit, bool, error)
	PendingSteps(ctx context.Context, session string) ([]store.PendingStep, error)
	RunningStepListings(ctx context.Context) ([]store.StepListing, error)
	CallerStepListings(ctx context.Context, caller string) ([]store.StepListing, error)
	CallerSession(ctx context.Context, caller store.Caller) (string, bool, error)
}

// StepsConfig configures Steps. Sessions starts and stops the step sessions, Store reads the step rows and Writer
// stores the ops of the step loops. Environ holds the HOME a step's stamp is found from. Worktrees is the directory
// read-only steps' worktrees are added under, one per step id. A nil Logger discards. Haiku makes the purpose call of
// each started step that names none, and nil makes none. Now is the clock the step loops read, time.Now when nil.
// Stored, when set, is called once each stored end or usage-limit hold of a step, and after each prompt a step is sent,
// so a caller can wake to deliver what waited on the step. A nil Stored does nothing. Hosts resolves the host names
// steps are stamped with to the Host their git and worktrees run on. A nil Hosts is hostexec.LocalHosts, which every
// name resolves to the local host.
type StepsConfig struct {
	Sessions  stepSessions
	Store     StepStore
	Writer    *Writer
	Worktrees string
	Environ   []string
	Logger    *slog.Logger
	Haiku     *Haiku
	Now       func() time.Time
	Stored    func()
	// Metrics is the telemetry Daemon the Steps counts a refused prompt in, as the manager's Metrics is. A nil Metrics
	// counts none.
	Metrics *telemetry.Daemon
	// Host is the Steps' own host name, which a start runs on when no host, default or arrived host names another.
	Host  string
	Hosts hostexec.Hosts
	// Placement places the host each start names, and names the default host that a start naming none takes. A nil
	// Placement resolves a named host as hostNamed does, and has no default.
	Placement HostPlacer
	// DeliveryAllowed reports whether the delivery execution id may be sent another prompt. It is asked before each
	// continuation of one: a format correction, a retry, a resumed limit, an owner's or a child step's words, and a prompt
	// a restart finds unsent. A refused execution keeps the turn it is running, and ends stopped once it has none (see
	// stepRun.refuseContinuation). It runs on the step loop, so it must not block or call Steps. Nil allows every one, and
	// no other step is asked about.
	DeliveryAllowed func(ctx context.Context, id string) bool
	// DeliveryStored adds the execution ID to the Stored wake for delivery steps.
	DeliveryStored func(string)
}

// StepAdopter is what Readopt registers each open step with, and what Reconcile asks whether the step is live. Manager
// satisfies it.
type StepAdopter interface {
	ExpectStep(id string, observer StepObserver)
	StepLive(id string) bool
}

// Steps starts steps and reports their rows. Each started step's loop runs under a context Steps owns: loops holds the
// cancel of every loop that has not returned, and runs holds its stepRun, both by step id. idle is broadcast whenever a
// loop is removed from loops. adopter is what Readopt registered the steps with, and adopted holds the run Readopt
// rebuilt for each open row until Reconcile starts or settles it. starting holds the id of each start in flight and of
// each sweep of a worktree in progress (see hold), so a sweep leaves the worktree of a start whose row is not stored
// yet. stored is the StepsConfig Stored callback.
type Steps struct {
	Goals     *Goals
	sessions  stepSessions
	store     StepStore
	writer    *Writer
	worktrees string
	environ   []string
	logger    *slog.Logger
	haiku     *Haiku
	now       func() time.Time
	stored    func()
	metrics   *telemetry.Daemon
	host      string
	hosts     hostexec.Hosts
	placement HostPlacer
	// deliveryAllowed is StepsConfig.DeliveryAllowed.
	deliveryAllowed func(ctx context.Context, id string) bool
	deliveryStored  func(string)

	// closing closes when Close starts, once, under closeOnce. Each run of a step loop reads it (see
	// stepRunConfig.closing), and so does each purpose call (see askStepPurpose).
	closing   chan struct{}
	closeOnce sync.Once
	// startsEnded closes at EndStarts, once, under startsOnce, and bounds the cleanup of a start that failed.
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
	runs     map[string]*stepRun
	idle     *sync.Cond
	adopter  StepAdopter
	adopted  map[string]*stepRun
	starting map[string]bool
	// calls counts the calls under way that can start or end work (see callsInFlight).
	calls callsInFlight
}

// NewSteps returns a Steps for cfg.
func NewSteps(cfg StepsConfig) *Steps {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	steps := &Steps{
		sessions:  cfg.Sessions,
		store:     cfg.Store,
		writer:    cfg.Writer,
		worktrees: cfg.Worktrees,
		environ:   cfg.Environ,
		logger:    logger,
		haiku:     cfg.Haiku,
		now:       cfg.Now,
		stored:    cfg.Stored,
		metrics:   cfg.Metrics,
		host:      cfg.Host,
		hosts:     cfg.Hosts,
		placement: cfg.Placement,

		deliveryAllowed: cfg.DeliveryAllowed,
		deliveryStored:  cfg.DeliveryStored,

		loops:       map[string]context.CancelFunc{},
		runs:        map[string]*stepRun{},
		adopted:     map[string]*stepRun{},
		starting:    map[string]bool{},
		closing:     make(chan struct{}),
		startsEnded: make(chan struct{}),
	}
	steps.idle = sync.NewCond(&steps.mu)
	return steps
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

// Start checks start, its schema and its caller, takes a fresh step id or start's DeliveryID (see startID), and
// resolves its host (see startHost). It then resolves its revision on that host, starts the step under that id and
// runs its loop. A refusal returns its error with an empty id and stores nothing; a read-only step's worktree is
// removed then too. A writing step runs in start.Workspace on its host. A read-only step gets a detached worktree at
// its start commit under the worktrees directory, which is removed when the step ends. Its checkout is fingerprinted
// before its agent starts, and a git error there refuses the start the same way. A folder whose stamp cannot be read
// refuses the start the same way. The step's purpose call carries the env of the stamp in effect for its folder. Any
// other StartStep error, after the row is written, ends the step failed with the start fault and returns its id with
// the error. A start with no Purpose and a Haiku caller asks Haiku for one once the row is written, in a goroutine
// the start does not wait for; a failed call or write is only logged. The row stores the bytes of the prompt the
// session is started with, and its largest sections (see promptSectionsOf).
func (s *Steps) Start(ctx context.Context, start StepStart) (string, error) {
	defer s.calls.enter()()
	if err := checkStepStart(start); err != nil {
		return "", err
	}
	if err := s.checkCaller(ctx, start.Caller); err != nil {
		return "", err
	}
	id, release, err := s.startID(ctx, start.DeliveryID)
	if err != nil {
		return "", err
	}
	defer release()
	hostName, host, err := s.startHost(start)
	if err != nil {
		return "", err
	}
	commit, err := s.startPlace(ctx, host, start)
	if err != nil {
		return "", err
	}

	doneValue := cmp.Or(start.DoneValue, stepDefaultDone)
	size := promptsize.Measure(start.Prompt)
	add := store.StepAdd{
		ID: id, Agent: start.Agent, Agents: start.Agents, Prompt: start.Prompt, Schema: start.Schema,
		Workspace: start.Workspace, Revision: commit, DoneValue: storedDone(start), ReadOnly: start.ReadOnly,
		Owned: start.Owned, Purpose: start.Purpose, Caller: start.Caller, Host: hostName,
		PromptBytes: size.Bytes, PromptSections: promptSectionsOf(size),
	}
	cfg := stepRunConfig{
		goals:          s.Goals,
		id:             id,
		schema:         start.Schema,
		doneValue:      doneValue,
		delivery:       start.DeliveryID != "",
		prompt:         start.Prompt,
		sessions:       s.sessions,
		store:          s.store,
		writer:         s.writer,
		logger:         s.logger,
		now:            s.now,
		wake:           s.afterStore(id, add.DoneValue),
		closing:        s.closing,
		host:           host,
		writing:        !start.ReadOnly,
		dir:            start.Workspace,
		start:          commit,
		owned:          start.Owned,
		promptBytes:    add.PromptBytes,
		promptSections: add.PromptSections,
		metrics:        s.metrics,

		deliveryAllowed: s.deliveryAllowed,
	}
	if start.ReadOnly {
		if err = s.addReadOnlyStep(ctx, host, start, id, commit, &add, &cfg); err != nil {
			return s.refuseStart(ctx, id, cfg.cleanup, err)
		}
	}
	var haiku haikuCaller
	if s.haiku != nil {
		if haiku, err = s.bindHaiku(ctx, host, cfg.dir); err != nil {
			return s.refuseStart(ctx, id, cfg.cleanup, err)
		}
	}

	run := newStepRun(cfg)
	step := StepSession{
		PlacementReason: s.startReason(start),
		ID:              id, Dir: cfg.dir, Prompt: start.Prompt, Agent: start.Agent, Agents: start.Agents,
		Schema: start.Schema, Host: stepSessionHost(hostName, s.host), Files: host,
		ReadOnly: start.ReadOnly, Observer: run, Ops: []store.EngineOp{add},
	}
	if e := s.prepareGoal(ctx, start, &step); e != nil {
		return s.refuseStart(ctx, id, cfg.cleanup, e)
	}
	if err = s.sessions.StartStep(ctx, step); err != nil {
		// A shutdown can detach while the initial prompt is waiting for
		// acknowledgment. Reconcile the durable execution on restart.
		if start.DeliveryID != "" && ctx.Err() != nil {
			select {
			case <-s.startsEnded:
				return id, fmt.Errorf("delivery startup interrupted: %w", err)
			default:
			}
		}
		return s.startFailed(ctx, id, run, err)
	}
	s.askStepPurpose(ctx, id, start, haiku)
	s.runLoop(ctx, id, run)
	s.wakeGoal(start)
	return id, nil
}

// checkCaller refuses, with an error matching ErrNoCaller, a caller that names no sessions row. A zero caller is an
// in-process start and passes.
func (s *Steps) checkCaller(ctx context.Context, caller store.Caller) error {
	if caller == (store.Caller{}) {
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

// addReadOnlyStep adds the detached worktree of the read-only step id on host at commit, under the worktrees directory.
// It records the checkout's state in add, and sets cfg to run in the worktree and to remove it when the step ends.
// cfg's cleanup is set only once the worktree exists, so a caller that refuses the start on the error removes exactly
// what was added. A delivery execution first clears what an earlier start of it left there (see clearDeliveryCheckout).
func (s *Steps) addReadOnlyStep(
	ctx context.Context, host hostexec.Host, start StepStart, id, commit string, add *store.StepAdd, cfg *stepRunConfig,
) error {
	wt := filepath.Join(s.worktrees, id)
	if start.DeliveryID != "" && start.PreparedWorktree != "" {
		wt = start.PreparedWorktree
	} else {
		if err := createReadOnly(ctx, host, start, wt, commit); err != nil {
			return err
		}
	}
	add.Worktree = wt
	if start.DeliveryID != "" && start.PreparedWorktree != "" {
		// The controller owns a prepared checkout through the last capture.
		// Store it as the workspace as well so readoption keeps this boundary.
		add.Workspace = wt
	} else {
		cfg.cleanup = func(ctx context.Context) error {
			return removeStepWorktree(ctx, host, start.Workspace, wt)
		}
	}
	cfg.dir = wt
	checkout, err := stepGitCheckout(ctx, host, wt)
	if err != nil {
		return fmt.Errorf("fingerprint worktree %s: %w", wt, err)
	}
	if start.PreparedWorktree != "" && checkout.head != commit {
		return errors.New("prepared worktree at wrong revision")
	}
	cfg.checkout = checkout
	add.CheckoutHead, add.CheckoutHash = checkout.head, checkout.hash
	return nil
}

// startPlace returns the commit start's revision resolves to on host, the Host start runs on. start's workspace must be
// a directory there. A writing start's workspace must be a linked worktree on that host, which checkWritingWorkspace
// checks.
func (s *Steps) startPlace(ctx context.Context, host hostexec.Host, start StepStart) (string, error) {
	if err := checkDirOn(ctx, host, start.Workspace); err != nil {
		return "", err
	}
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

// startHost returns the name of the host start runs on, and the Host of that name (see startHostName). A name that
// resolves to no Host is returned wrapped with the name.
func (s *Steps) startHost(start StepStart) (string, hostexec.Host, error) {
	name, err := s.startHostName(start)
	if err != nil {
		return "", nil, err
	}
	host, err := s.hostNamed(name)
	if err != nil {
		return "", nil, err
	}
	return name, host, nil
}

func (s *Steps) startReason(start StepStart) string {
	switch {
	case start.PlacementReason != "":
		return start.PlacementReason
	case start.Host != "":
		return "Explicit host"
	case s.DeliveryDefault() != "":
		return "hosts.toml default"
	case start.Arrived != "":
		return "Caller host"
	default:
		return "Controller (no default configured)"
	}
}

// startHostName returns the orrery name of the host start runs on, in this order: start.Host, placed by Placement; the
// default host, when Placement names one; start.Arrived when it is set; else the Steps' own host. A nil Placement
// places nothing, so start.Host is taken as it is named and has no default.
func (s *Steps) startHostName(start StepStart) (string, error) {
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
// cleanup for all callers at shutdown. A failed removal is logged. SweepWorktrees on the next ready host clears a
// recognized leftover. Ambiguous entries are left alone (see SweepWorktrees).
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

// bindHaiku returns the caller a step whose folder is folder makes its purpose call with. The stamp in effect for
// folder, found from the HOME entry of the Steps' environ, which must be an absolute path, sets the env of each call's
// --settings. folder is on host, the step's host, so the stamp is read through host's files. With no stamp, the
// caller's calls run as the Steps' Haiku's do.
func (s *Steps) bindHaiku(ctx context.Context, host hostexec.Files, folder string) (haikuBound, error) {
	home, err := holderhost.StampHome(s.environ)
	if err != nil {
		return haikuBound{}, fmt.Errorf("find step stamp: %w", err)
	}
	found, err := stamp.Find(ctx, host, home, folder)
	if err != nil {
		return haikuBound{}, fmt.Errorf("find step stamp: %w", err)
	}
	return s.haiku.withEnv(found.Env), nil
}

// Status returns the step row with id. It returns an error matching store.ErrNoStep when no step has that id.
func (s *Steps) Status(ctx context.Context, id string) (store.StepRow, error) {
	row, err := s.store.Step(ctx, id)
	if err != nil {
		return store.StepRow{}, fmt.Errorf("read step %s: %w", id, err)
	}
	return row, nil
}

// RunningListings returns the listings of the steps that have not ended, oldest first. It reads no ended step's row.
func (s *Steps) RunningListings(ctx context.Context) ([]store.StepListing, error) {
	listings, err := s.store.RunningStepListings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list running step listings: %w", err)
	}
	return listings, nil
}

// runLoop runs run in its own goroutine under a context derived from ctx's values, not its cancellation, so the loop
// outlives the Start call. The context's cancel and run are kept in loops and runs until the loop returns, and then
// they are removed and the cancel is called.
func (s *Steps) runLoop(ctx context.Context, id string, run *stepRun) {
	loop, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	// A detached prompt can finish after Close drained the other loops.
	select {
	case <-s.closing:
		s.mu.Unlock()
		cancel()
		return
	default:
	}
	s.loops[id] = cancel
	s.runs[id] = run
	s.mu.Unlock()
	go func() {
		defer s.endLoop(id)
		run.run(loop)
	}()
}

// endLoop removes the loop of id from loops and runs, wakes any Close waiting on loops, and cancels the loop's context.
func (s *Steps) endLoop(id string) {
	s.mu.Lock()
	cancel := s.loops[id]
	delete(s.loops, id)
	delete(s.runs, id)
	s.idle.Broadcast()
	s.mu.Unlock()
	cancel()
}

// checkStepStart reports whether start's prompt, workspace path, owned paths and schema are usable, before anything is
// stored or any worktree is added. The workspace must be absolute here; Start checks that it exists on the step's host
// once the host is resolved. A writing step needs at least one owned path, because an empty list would let it change
// nothing.
func checkStepStart(start StepStart) error {
	if start.Prompt == "" {
		return ErrEmptyPrompt
	}
	if err := checkDelivery(start); err != nil {
		return err
	}
	if err := checkAbsDir(start.Workspace); err != nil {
		return err
	}
	if !start.ReadOnly && len(start.Owned) == 0 {
		return fmt.Errorf("%w: a writing step needs owned_paths", ErrBadOwned)
	}
	for _, path := range start.Owned {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("%w: %q is not a relative path inside the repository", ErrBadOwned, path)
		}
	}
	if start.Conversation {
		return nil
	}
	return checkStepSchema(start.Schema)
}

// startID returns the id a start runs under and the release that frees it once Start returns: delivery, when it is set
// and free (see checkDeliveryFree), and otherwise a fresh one. The start holds its id while it runs, so a sweep leaves its
// worktree before its row is stored (see SweepWorktrees).
func (s *Steps) startID(ctx context.Context, delivery string) (string, func(), error) {
	if delivery != "" {
		release, taken := s.hold(delivery)
		if !taken {
			return "", nil, fmt.Errorf("%w: %s", ErrDeliveryStarted, delivery)
		}
		if err := s.checkDeliveryFree(ctx, delivery); err != nil {
			release()
			return "", nil, err
		}
		return delivery, release, nil
	}
	id, err := newSessionID()
	if err != nil {
		return "", nil, err
	}
	release, taken := s.hold(id)
	if !taken {
		return "", nil, fmt.Errorf("step id %s is already in use", id)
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

func createReadOnly(ctx context.Context, host hostexec.Host, start StepStart, wt, commit string) error {
	if start.DeliveryID != "" {
		if err := clearDeliveryCheckout(ctx, host, start.Workspace, wt); err != nil {
			return err
		}
	}
	return addStepWorktree(ctx, host, start.Workspace, wt, commit)
}

func (s *Steps) wakeGoal(start StepStart) {
	if s.Goals != nil && start.Goal != nil {
		s.Goals.Wake()
	}
}

// DeliveryDefault names the configured host before a Design prepares its first workspace.
// Empty leaves selection to the controller, including in single-host installations.
func (s *Steps) DeliveryDefault() string {
	if s == nil || s.placement == nil {
		return ""
	}
	return s.placement.Default()
}

// DeliveryHost resolves an exact fleet name using the same placement and
// filesystem as a step start. The implicit local resolver cannot place work
// away from the controller.
func (s *Steps) DeliveryHost(name string) (hostexec.Host, error) {
	if s == nil || name == "" || s.hosts == nil && name != s.host {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHost, name)
	}
	if s.placement != nil {
		placed, err := s.place(name)
		if err != nil {
			return nil, err
		}
		if placed != name {
			return nil, fmt.Errorf("use the canonical host name %q", placed)
		}
	}
	return s.hostNamed(name)
}

// DeliveryContext ends synchronous checkout work on loss of contact. A
// Design holds its decision lock during transfer and must remain controllable
// while the fleet is offline. The next reconciliation reuses the same paths.
func (s *Steps) DeliveryContext(parent context.Context, name string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	p, ok := s.placement.(*Placement)
	if !ok || p == nil || p.cfg.Hosts[name] == nil {
		return ctx, cancel
	}
	online, changed := p.cfg.Hosts[name].Reach()
	if !online {
		cancel()
		return ctx, cancel
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-changed:
			cancel()
		}
	}()
	return ctx, cancel
}
