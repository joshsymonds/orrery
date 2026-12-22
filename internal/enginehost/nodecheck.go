package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNodeChecksClosed is what Run returns once Close has been called.
var errNodeChecksClosed = errors.New("node checks runner is closed")

// NodeCheckStore is the store NodeChecks records its checks in. *store.Store satisfies it. OpenNodeChecks lists the
// checks a restart takes up. Epic and EpicHost place an epic's check, Step places a step's check, and NodeRuns lists
// the node runs of an epic, which name the task a check at a node run's path runs for.
type NodeCheckStore interface {
	GateCostLedger
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	NodeRuns(ctx context.Context, epic string) ([]store.NodeRun, error)
	AddNodeCheck(ctx context.Context, check store.NodeCheck, at time.Time) error
	NodeCheck(ctx context.Context, id string) (store.NodeCheck, error)
	OpenNodeChecks(ctx context.Context) ([]store.NodeCheck, error)
	SetNodeCheckGrant(ctx context.Context, id, grant, holder string) error
	EndNodeCheck(ctx context.Context, id string, end store.NodeCheckEnd, at time.Time) error
	EpicHost(ctx context.Context, epic string) (string, error)
}

// NodeChecksConfig configures a NodeChecks. Store records the checks, and Pools, Environ, GateStateDir and GateScope
// run each check's command as an evidence capture runs its gate. StateDir holds the check worktrees. Hosts resolves the
// host each check's epic is stored on to the Host its git and worktrees run on, and a nil Hosts is hostexec.LocalHosts.
// Controller is the name Hosts gives the controller's own host, which a check with OnController runs on. Build is the
// build of the running orreryd, which a check it ends lost at a restart stores as the build that lost it. Sandbox is the
// absolute path of the systemd-run that runs each test run, a check of a step, in its sandbox (testRunSandboxArgv);
// with none, a test run does not run, and says why. A nil Now is time.Now, and a nil Logger discards. After returns the channel a failed write of a check's end waits on
// before it is tried again, and nil is time.After.
// HostLoad reads the one-minute load of a host, as a percent of its CPUs, for the process run each check's gate enters; a
// nil HostLoad records no host load. Roots holds the roots of each host, by the host's name, under which a check's gate
// that a ruling moves to that host readies its checkout (see gateMoveReady); a host Roots lacks is not moved to.
type NodeChecksConfig struct {
	Store        NodeCheckStore
	Hosts        hostexec.Hosts
	Controller   string
	Build        string
	Sandbox      string
	Pools        PoolCommands
	Environ      []string
	StateDir     string
	GateStateDir string
	GateScope    string
	Now          func() time.Time
	Logger       *slog.Logger
	After        func(time.Duration) <-chan time.Time
	HostLoad     func(ctx context.Context, host string) (node.Load, error)
	// Live is the LiveRuns each check's gate is registered in while it runs (see gateRun.Live). A nil Live registers none.
	Live  *LiveRuns
	Roots map[string]hostrepo.RootLister
	// Lost judges each check's gate that ends on a machine it was sent to and that is gone (see gateRun.Lost). A nil Lost
	// judges none.
	Lost *MachineLoss
}

// NodeChecks runs gate and command checks, and the test runs agent gates ask for. Each check is stored once under its
// id, then driven in the background by a drive that Run starts. cancels holds the cancel of each drive still under way,
// by check id, and Close cancels them all. ends holds a channel of each such drive, by check id, which is closed once
// the drive has returned, for Await.
type NodeChecks struct {
	releaseFence func(context.Context, store.NodeCheck) (string, error)
	store        NodeCheckStore
	pools        PoolCommands
	environ      []string
	worktrees    string
	gateStateDir string
	gateScope    string
	now          func() time.Time
	logger       *slog.Logger
	after        func(time.Duration) <-chan time.Time
	hosts        hostexec.Hosts
	roots        map[string]hostrepo.RootLister
	controller   string
	build        string
	sandbox      string
	hostLoad     func(ctx context.Context, host string) (node.Load, error)
	live         *LiveRuns
	lost         *MachineLoss

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelCauseFunc
	ends    map[string]chan struct{}
	drives  sync.WaitGroup
	// shut is closed by Close, and ends the clean-ups that go on after a drive's own context has ended (see cleanup).
	shut chan struct{}
	// calls counts the calls under way that can start or end work (see callsInFlight).
	calls callsInFlight
}

// NewNodeChecks returns a NodeChecks for cfg. Its check worktrees are kept under StateDir/node-check-worktrees.
func NewNodeChecks(cfg NodeChecksConfig) *NodeChecks {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	after := cfg.After
	if after == nil {
		after = time.After
	}
	hosts := cfg.Hosts
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	return &NodeChecks{
		store:        cfg.Store,
		pools:        cfg.Pools,
		environ:      cfg.Environ,
		worktrees:    filepath.Join(cfg.StateDir, "node-check-worktrees"),
		gateStateDir: cfg.GateStateDir,
		gateScope:    cfg.GateScope,
		now:          now,
		logger:       logger,
		after:        after,
		hosts:        hosts,
		roots:        cfg.Roots,
		controller:   cfg.Controller,
		build:        cfg.Build,
		sandbox:      cfg.Sandbox,
		hostLoad:     cfg.HostLoad,
		live:         cfg.Live,
		lost:         cfg.Lost,
		cancels:      map[string]context.CancelCauseFunc{},
		ends:         map[string]chan struct{}{},
		shut:         make(chan struct{}),
	}
}

// Run stores check, unless its id is stored already, and drives it in the background. It returns the stored check. A repeat
// under the same id returns the stored check and runs nothing. A check whose NotRun is set is stored ended and runs nothing.
// Run refuses an id that is not 32 lowercase hex digits, before anything is stored, since the id names the worktree. A
// check runs in its epic's repository, or, when it names a step, in that step's workspace (see checkRepository). A
// check that names a step is a test run, whose command a model wrote, and runs only in its sandbox: with no Sandbox it
// is stored ended, not run, with errNoTestRunSandbox as its reason.
func (n *NodeChecks) Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	defer n.calls.enter()()
	if err := checkID(check.ID); err != nil {
		return store.NodeCheck{}, fmt.Errorf("node check %q: %w", check.ID, err)
	}
	check.SampleKey, check.SampleNote = n.baseline(ctx, check)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return store.NodeCheck{}, errNodeChecksClosed
	}
	stored, err := n.store.NodeCheck(ctx, check.ID)
	switch {
	case err == nil:
		return stored, nil
	case !errors.Is(err, store.ErrNoNodeCheck):
		return store.NodeCheck{}, fmt.Errorf("read node check %s: %w", check.ID, err)
	}
	if check.Step != "" && check.NotRun == "" && n.sandbox == "" && !FleetRuled(n.pools) {
		check.NotRun = errNoTestRunSandbox.Error()
	}
	if check.NotRun != "" {
		return n.add(ctx, check)
	}
	repo, err := n.checkRepository(ctx, check)
	if err != nil {
		return store.NodeCheck{}, err
	}
	stored, err = n.add(ctx, check)
	if err != nil {
		return store.NodeCheck{}, err
	}
	if stored.Sample == "" && stored.State == store.NodeRunning {
		n.start(ctx, repo, stored)
	}
	return stored, nil
}

// Stored returns the stored check with id, and whether the store holds one.
func (n *NodeChecks) Stored(ctx context.Context, id string) (store.NodeCheck, bool, error) {
	check, err := n.store.NodeCheck(ctx, id)
	switch {
	case errors.Is(err, store.ErrNoNodeCheck):
		return store.NodeCheck{}, false, nil
	case err != nil:
		return store.NodeCheck{}, false, fmt.Errorf("read node check %s: %w", id, err)
	}
	return check, true, nil
}

// Await returns the stored check with id once its drive has returned, and at once when no drive of it is under way. A
// check a drive left for a restart, as one whose host cannot be read, is returned still running. It returns ctx's error
// when ctx ends first, and errNodeChecksClosed once Close has been called, since the drives Close ends leave their
// checks running for a restart to take up.
func (n *NodeChecks) Await(ctx context.Context, id string) (store.NodeCheck, error) {
	n.mu.Lock()
	alreadyClosed := n.closed
	n.mu.Unlock()
	if alreadyClosed {
		return store.NodeCheck{}, fmt.Errorf("await node check %s: %w", id, errNodeChecksClosed)
	}
	check, readErr := n.store.NodeCheck(ctx, id)
	if readErr != nil {
		return store.NodeCheck{}, fmt.Errorf("read check before await: %w", readErr)
	}
	n.mu.Lock()
	end, driven := n.ends[check.SampleID()]
	n.mu.Unlock()
	if driven {
		select {
		case <-end:
		case <-ctx.Done():
			return store.NodeCheck{}, fmt.Errorf("await node check %s: %w", id, ctx.Err())
		}
	}
	n.mu.Lock()
	closed := n.closed
	n.mu.Unlock()
	if closed {
		return store.NodeCheck{}, fmt.Errorf("await node check %s: %w", id, errNodeChecksClosed)
	}
	check, err := n.store.NodeCheck(ctx, id)
	if err != nil {
		return store.NodeCheck{}, fmt.Errorf("await node check %s: %w", id, err)
	}
	return check, nil
}

// checkRepository returns the repository check runs in: its step's workspace when it names a step, and its epic's
// repository otherwise.
func (n *NodeChecks) checkRepository(ctx context.Context, check store.NodeCheck) (string, error) {
	if check.Step != "" {
		row, err := n.store.Step(ctx, check.Step)
		if err != nil {
			return "", fmt.Errorf("node check %s of step %s: %w", check.ID, check.Step, err)
		}
		return row.Workspace, nil
	}
	row, err := n.store.Epic(ctx, check.Epic)
	if err != nil {
		return "", fmt.Errorf("node check %s of epic %s: %w", check.ID, check.Epic, err)
	}
	return row.Repository, nil
}

// checkHost returns the host check runs on and the name it is stored under: its step's host when it names a step, the
// controller's own host for a check with OnController, and its epic's host otherwise. A name hosts does not resolve is
// an error.
func (n *NodeChecks) checkHost(ctx context.Context, check store.NodeCheck) (hostexec.Host, string, error) {
	var name string
	switch {
	case check.Step != "":
		row, err := n.store.Step(ctx, check.Step)
		if err != nil {
			return nil, "", fmt.Errorf("host of step %s: %w", check.Step, err)
		}
		name = row.Host
	case check.OnController:
		name = n.controller
	default:
		var err error
		if name, err = n.store.EpicHost(ctx, check.Epic); err != nil {
			return nil, "", fmt.Errorf("host of epic %s: %w", check.Epic, err)
		}
	}
	host, err := n.hosts.Host(name)
	if err != nil {
		return nil, "", fmt.Errorf("host %s of node check %s: %w", name, check.ID, err)
	}
	return host, name, nil
}

// add stores check, which a stored check with its id keeps as it is, and returns the stored check.
func (n *NodeChecks) add(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	if err := n.store.AddNodeCheck(ctx, check, n.now()); err != nil {
		return store.NodeCheck{}, fmt.Errorf("add node check %s: %w", check.ID, err)
	}
	stored, err := n.store.NodeCheck(ctx, check.ID)
	if err != nil {
		return store.NodeCheck{}, fmt.Errorf("read node check %s: %w", check.ID, err)
	}
	return stored, nil
}

// start drives check at repo in the background, off the pass ctx belongs to (hostexec.OffPass), under a context that Close
// cancels, with errGateDetach under a gate scope, and that finish cancels with nil. The caller holds mu.
func (n *NodeChecks) start(ctx context.Context, repo string, check store.NodeCheck) {
	driveCtx, cancel := context.WithCancelCause(hostexec.OffPass(ctx))
	n.cancels[check.ID] = cancel
	n.ends[check.ID] = make(chan struct{})
	n.drives.Go(func() {
		n.drive(driveCtx, repo, check)
		n.finish(check.ID)
	})
}

// finish cancels the drive of check id with nil and forgets it, once the drive has returned, and closes its end for
// Await.
func (n *NodeChecks) finish(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cancels[id](nil)
	delete(n.cancels, id)
	close(n.ends[id])
	delete(n.ends, id)
}

// drive runs check to its end on its host (see checkHost), and records it (see record), even when ctx has ended, with the
// Go module path of repo on that host as the end's module (RepositoryModule). The module is read before the check runs, so
// Close cutting the read short leaves the check for a restart, and no end is stored without a module its repository has.
// readoptGranted stores the module the same way for a check it readopts. A run that detaches records nothing, and
// neither does one cut short before its gate launched, so a restart runs the check again. A check whose host cannot be
// read is left for a restart too. Close waits for the drive, so no host call of it may outlast Close: one that did would
// hold the shutdown on a host that cannot answer.
func (n *NodeChecks) drive(ctx context.Context, repo string, check store.NodeCheck) {
	host, hostName, err := n.checkHost(ctx, check)
	if err != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", err)
		return
	}
	module := RepositoryModule(ctx, host, repo)
	end, err := n.run(ctx, host, hostName, repo, &check)
	if err != nil {
		n.logger.InfoContext(ctx, "node check left for a restart", "check", check.ID, "err", err)
		return
	}
	end.Module = module
	n.commitResult(ctx, host, check, end)
}

// fetchMissingRevision fetches origin into repo on host when repo there does not hold revision. A check on the
// controller runs at a revision the epic's host made, which reaches the controller's checkout through origin once a
// release has pushed it, and CreateEpic's base may be a commit pushed after the checkout last fetched. The fetch is a
// remote run, as fetchOriginMain's is: git never prompts for a login, and its process group is killed once ctx ends.
func fetchMissingRevision(ctx context.Context, host hostexec.Host, repo, revision string) error {
	if _, err := stepGitResolve(ctx, host, repo, revision); err == nil {
		return nil
	}
	if _, err := host.Git(ctx, hostexec.GitCall{
		Dir:       repo,
		Args:      []string{"fetch", "--quiet", releasestep.Remote},
		Remote:    true,
		WaitDelay: originFetchGrace,
	}); err != nil {
		return fmt.Errorf("fetch %s for revision %s: %w", releasestep.Remote, revision, err)
	}
	return nil
}

// commitResult retires the holder only after the end is durable. A failed
// commit leaves its exit, output and process identity for the next Resume.
func (n *NodeChecks) commitResult(
	ctx context.Context,
	host hostexec.Host,
	check store.NodeCheck,
	end store.NodeCheckEnd,
) {
	if n.record(ctx, check.ID, end) && end.NotRun == "" {
		if err := gateClear(ctx, host, check.Holder); err != nil {
			n.logger.WarnContext(ctx, "node check cleanup failed", "holder", check.Holder, "err", err)
		}
	}
}

// record retries the end write until it lands or Close interrupts recovery.
func (n *NodeChecks) record(ctx context.Context, id string, end store.NodeCheckEnd) bool {
	at := n.now()
	if end.NotRun != "" || end.Stopped != "" {
		if feedbackErr := finishAbandoned(ctx, n.store, "check:"+id, at, end.Stopped != ""); feedbackErr != nil {
			n.logger.ErrorContext(ctx, "close check attempt", "check", id, "err", feedbackErr)
		}
	}
	err := n.retry(ctx, "node check end", id,
		func(storeCtx context.Context) error { return n.store.EndNodeCheck(storeCtx, id, end, at) })
	if err != nil {
		n.logger.ErrorContext(ctx, "node check end unstored at close, left for a restart", "check", id, "err", err)
	}
	return err == nil
}

// run runs check at repo's revision on host, which is stored as hostName, in a detached worktree, under a grant of its
// needs, and returns how it ended. A test run, a check of a step, runs its command in its sandbox (sandboxOf,
// testRunSandboxArgv), and one whose sandbox cannot be made does not start, with why. The grant is asked for, and the
// run's process run recorded, under the check's own argv, not the sandbox's: the sandbox's argv names the check's id, so
// no two test runs would share a command, and no run of a command would be priced or measured by an earlier one. The
// grant and holder are recorded once the grant holds, before the gate launches. It returns an error when the gate
// detaches, and when ctx ends before the gate launched.
func (n *NodeChecks) run(
	ctx context.Context, host hostexec.Host, hostName, repo string, check *store.NodeCheck,
) (store.NodeCheckEnd, error) {
	worktree := filepath.Join(n.worktrees, check.ID)
	if check.OnController {
		if err := fetchMissingRevision(ctx, host, repo, check.Revision); err != nil {
			return n.notStarted(ctx, host, repo, worktree, check.ID, err)
		}
	}
	// addStartWorktree clears what an earlier run of this check left at worktree, and refuses a path orrery did not make.
	if err := addStartWorktree(ctx, host, repo, worktree, check.Revision); err != nil {
		return n.notStarted(ctx, host, repo, worktree, check.ID, err)
	}
	req, err := n.checkRequest(ctx, host, hostName, repo, worktree, *check)
	if err != nil {
		return n.notStarted(ctx, host, repo, worktree, check.ID, err)
	}
	// launched is set once the grant holds and is recorded. From then the gate may run, so a gate that ends with its context
	// did not finish, where one that never launched did not start.
	launched := false
	gate := n.checkGate(host, repo, worktree, *check, func(gateCtx context.Context, grant, holder string) error {
		// A refused record is tried again until it lands, since a gate whose grant is unrecorded does not launch. Each try
		// runs on gateCtx, so a cut ends the record unmade and the check is left for a restart.
		if recordErr := n.retry(gateCtx, "node check grant", check.ID,
			func(context.Context) error { return n.store.SetNodeCheckGrant(gateCtx, check.ID, grant, holder) },
		); recordErr != nil {
			return fmt.Errorf("record grant of node check %s: %w", check.ID, recordErr)
		}
		launched = true
		return nil
	})
	if err = n.prepareCheck(ctx, &gate, *check); err != nil {
		return n.notStarted(ctx, host, repo, worktree, check.ID, err)
	}
	result, err := runGrantedGate(ctx, n.pools, req, gate)
	if errors.Is(err, errGateDetach) {
		// The gate keeps running under its holder in worktree, so neither is removed: a restart re-adopts the gate.
		return store.NodeCheckEnd{}, err
	}
	if err != nil {
		if !launched && ctx.Err() != nil {
			// Nothing ran, so the worktree is removed and the check is left for a restart to run.
			cut := fmt.Errorf("run node check %s: %w", check.ID, ctx.Err())
			return store.NodeCheckEnd{}, errors.Join(cut, n.cleanup(ctx, host, repo, worktree))
		}
		reason := captureNotStarted(err)
		if launched && ctx.Err() != nil {
			reason = captureNotFinished(err)
		}
		return n.end(ctx, host, repo, worktree, nil, reason), nil
	}
	check.Holder = result.Holder
	return n.end(ctx, host, repo, worktree, &result, ""), nil
}

// notStarted ends the check with id as not started for err, before its gate launched, on host. When ctx has ended, nothing
// ran and err may be the cut itself, so the worktree is removed, nothing is recorded, and the check is left for a restart
// to run, which first clears a worktree that Close kept this from removing (readoptUnlaunched).
func (n *NodeChecks) notStarted(
	ctx context.Context, host hostexec.Host, repo, worktree, id string, err error,
) (store.NodeCheckEnd, error) {
	if ctx.Err() != nil {
		cut := fmt.Errorf("run node check %s: %w", id, ctx.Err())
		return store.NodeCheckEnd{}, errors.Join(cut, n.cleanup(ctx, host, repo, worktree))
	}
	return n.end(ctx, host, repo, worktree, nil, captureNotStarted(err)), nil
}

// request returns the grant request check queues in worktree: the pools its needs name, or one member of the default gate
// pool when it names none. Its pools are read through host, the host the check runs on, and the request names that
// host, by hostName, the name it is stored under, as its host. It names the check's epic, the check's id as its unit,
// and the task it runs for (see checkTask). It carries the starting requirement of the gate the check runs (see
// checkStarting), and the routes of that check (see checkRoutes). checkRequest names the repository too.
func (n *NodeChecks) request(
	ctx context.Context, host hostexec.Host, hostName, worktree string, check store.NodeCheck,
) (grants.Request, error) {
	needs := []grants.Need{{Pool: gates.DefaultPool, Count: 1}}
	if len(check.Needs) > 0 {
		needs = make([]grants.Need, 0, len(check.Needs))
		for _, need := range check.Needs {
			needs = append(needs, grants.Need{Pool: need.Pool, Count: int(need.Count)})
		}
	}
	req, err := gateGrant(
		ctx, grants.KindNodeCheck, hostName, host, worktree, "node-check-"+check.ID, check.Argv, needs,
		stepGetenv(n.environ),
	)
	if err != nil {
		return grants.Request{}, err
	}
	task, err := n.checkTask(ctx, &check)
	if err != nil {
		return grants.Request{}, err
	}
	starting, err := n.checkStarting(ctx, host, check)
	if err != nil {
		return grants.Request{}, err
	}
	req.Epic, req.Ref, req.Task = check.Epic, check.ID, task
	req.Starting = starting
	req.Routes, err = n.checkRoutes(ctx, host, check)
	if err != nil {
		return grants.Request{}, err
	}
	return req, nil
}

// checkRoutes returns the routes the grant request of check carries. A check that runs a named gate has the routes of its
// epic's base (see baseRoutes), so orreryd may place it on one of the machines of those runners. A check that names no gate,
// a command node or a reproduction, has none, and runs where it runs today.
func (n *NodeChecks) checkRoutes(
	ctx context.Context,
	host hostexec.Host,
	check store.NodeCheck,
) ([]grants.Route, error) {
	// A release merge is verified in this checkout at launch. A runner
	// copying it elsewhere cannot yet supply that evidence.
	if FleetRuled(n.pools) || check.Gate == "" || store.IsOrdinaryMergeCheck(check) {
		return nil, nil
	}
	epic, err := n.store.Epic(ctx, check.Epic)
	if err != nil {
		return nil, fmt.Errorf("routes of node check %s: epic %s: %w", check.ID, check.Epic, err)
	}
	return baseRoutes(ctx, host, epic, check.Argv)
}

// checkStarting returns the starting requirement of the gate check runs, zero for a check that runs no gate. The gate is
// resolved as its epic resolves it at base, as the check's argv was when the check was started (see interpret's
// withGate), so the requirement is the gate's own and is read from the store, not from the check, which holds none. An
// epic with no base has no project file to read at base, so only a gate it defines has a requirement there; a gate it
// neither defines nor can read has none.
func (n *NodeChecks) checkStarting(
	ctx context.Context, host hostexec.Host, check store.NodeCheck,
) (grants.Requirement, error) {
	if check.Gate == "" {
		return grants.Requirement{}, nil
	}
	epic, err := n.store.Epic(ctx, check.Epic)
	if err != nil {
		return grants.Requirement{}, fmt.Errorf("starting of node check %s of epic %s: %w", check.ID, check.Epic, err)
	}
	epicGates := make([]*v1.EpicGate, 0, len(epic.Gates))
	for _, gate := range epic.Gates {
		epicGates = append(epicGates, epicGateMessage(gate))
	}
	defined, err := checkEpicGates(epicGates)
	if err != nil {
		return grants.Requirement{}, fmt.Errorf("starting of node check %s: %w", check.ID, err)
	}
	if epic.Base == "" {
		return definedStarting(defined, check.Gate), nil
	}
	resolved, err := gates.ResolveAtBase(ctx, host, check.Gate, defined, epic.Repository, epic.Base)
	if err != nil {
		return grants.Requirement{}, fmt.Errorf("starting of node check %s: %w", check.ID, err)
	}
	return grants.Requirement(resolved.Starting), nil
}

// definedStarting returns the starting requirement of the gate named name in defined, and the zero requirement when
// defined names no gate so.
func definedStarting(defined []gates.Gate, name string) grants.Requirement {
	for _, gate := range defined {
		if gate.Name == name {
			return grants.Requirement(gate.Starting)
		}
	}
	return grants.Requirement{}
}

// checkRequest returns the grant request check queues in worktree, as request does, which names repo, the repository
// the check runs in (see checkRepository), as its repository.
func (n *NodeChecks) checkRequest(
	ctx context.Context, host hostexec.Host, hostName, repo, worktree string, check store.NodeCheck,
) (grants.Request, error) {
	req, err := n.request(ctx, host, hostName, worktree, check)
	if err != nil {
		return grants.Request{}, err
	}
	req.Repository = repo
	return req, nil
}

// checkTask returns the label T<n> of the task check runs for: the task of its step's row when it names a step, and
// otherwise the task of the node run at its path, read from the node runs of its epic. It is "" when that names no
// task, which a check of a node run that names none, or of no stored node run, does.
func (n *NodeChecks) checkTask(ctx context.Context, check *store.NodeCheck) (string, error) {
	if check.Step != "" {
		row, err := n.store.Step(ctx, check.Step)
		if err != nil {
			return "", fmt.Errorf("task of node check %s: step %s: %w", check.ID, check.Step, err)
		}
		// Test runner checks may name only the step. Inherit its Change for placement.
		if check.Epic == "" {
			check.Epic = row.Epic
		}
		return row.Task, nil
	}
	if check.Path == "" {
		return "", nil
	}
	runs, err := n.store.NodeRuns(ctx, check.Epic)
	if err != nil {
		return "", fmt.Errorf("task of node check %s: node runs of epic %s: %w", check.ID, check.Epic, err)
	}
	for _, run := range runs {
		if run.Path == check.Path && run.Task != 0 {
			return fmt.Sprintf("T%d", run.Task), nil
		}
	}
	return "", nil
}

// gate returns the gate that runs check in worktree. Its limit is the check's limit in seconds, and it keeps the newest
// store.NodeOutputMax bytes of each of its stdout and stderr, which is all the store keeps of them, and the key lines of
// its whole output, which its holder reads as the output streams. Its process run names check's epic, the step that asked
// for it, its revision and its output, the node check's id.
func (n *NodeChecks) gate(
	worktree string, check store.NodeCheck, started func(ctx context.Context, grant, holder string) error,
) gateRun {
	return gateRun{
		placement: n.store,
		Argv:      check.Argv,
		Dir:       worktree,
		Limit:     time.Duration(check.Limit) * time.Second,
		Environ:   n.environ,
		Name:      "node-check-" + check.ID,
		Gate:      check.Gate,
		StateDir:  n.gateStateDir,
		Scope:     n.gateScope,
		Started:   started,
		Tail:      store.NodeOutputMax,
		Ledger:    gateLedger{ledger: n.store, load: n.hostLoad, logger: n.logger, now: n.now},
		Live:      n.live,
		Lost:      n.lost,
		Run: store.ProcessRun{
			Epic: check.Epic, Step: check.Step, Revision: check.Revision, Output: "node check " + check.ID,
		},
	}
}

// checkGate returns the gate that runs check in worktree on host, as gate does, for a check that runs at repo. Its Move
// moves the gate to another host at the check's revision, from host (see gateMoveOf).
func (n *NodeChecks) checkGate(
	host hostexec.Host, repo, worktree string, check store.NodeCheck,
	started func(ctx context.Context, grant, holder string) error,
) gateRun {
	gate := n.gate(worktree, check, started)
	if store.IsOrdinaryMergeCheck(check) {
		gate.checkout = &mergeCheckout{repo: repo, path: filepath.Join(n.worktrees, check.ID)}
	}
	gate.Host = host
	gate.Move = gateMoveOf(n.hosts, n.roots, host, check.Argv, repo, check.Revision, n.gateStateDir)
	return gate
}

// end removes worktree on host, leaving the holder for commitResult, and returns how the check ended: the outcome of result
// when its gate ran to one, with its tails and key lines, and the reason of the ruling that ended the gate when one did,
// else reason as the reason it did not run. A failure to clean up is logged and changes nothing the check found: what
// the gate left is already in hand, so a check that passed still passes. Close cuts the removal short the same way: the end
// is still recorded, and the worktree it leaves is logged. No later run of the check clears it, since the check has ended.
func (n *NodeChecks) end(
	ctx context.Context, host hostexec.Host, repo, worktree string, result *gateResult, reason string,
) store.NodeCheckEnd {
	ended := store.NodeCheckEnd{NotRun: reason}
	holder := ""
	if result != nil {
		holder = result.Holder
		ended.Exit = result.Exit
		ended.TimedOut = result.TimedOut
		ended.Stdout = result.Stdout
		ended.Stderr = result.Stderr
		ended.KeyLines = result.KeyLines
		ended.Cost = result.Cost
		ended.Stopped = result.stopReason
		if result.capacityHandoff != "" {
			ended.Exit, ended.NotRun = -1, result.capacityHandoff
		}
	}
	cleanErr := n.cleanup(ctx, host, repo, worktree)
	if cleanErr != nil {
		n.logger.WarnContext(ctx, "node check cleanup failed", "worktree", worktree, "holder", holder, "err", cleanErr)
	}
	return ended
}

// cleanup removes worktree on host whatever state ctx is in, so a drive that was cut still cleans up, until Close ends it.
func (n *NodeChecks) cleanup(ctx context.Context, host hostexec.Host, repo, worktree string) error {
	cleanCtx, cancel := cancelOnClose(context.WithoutCancel(ctx), n.shut)
	defer cancel()
	return removeStepWorktree(cleanCtx, host, repo, worktree)
}

// Close cancels every drive and waits for each to return. Under a gate scope each drive is canceled with errGateDetach,
// which leaves its check's gate running under its holder for a restarted orreryd to re-adopt. Without one the cancel kills
// the gate. A worktree removal under way ends too, since its host may never answer. Run returns an error from then on.
func (n *NodeChecks) Close() {
	defer n.calls.enter()()
	n.mu.Lock()
	if !n.closed {
		close(n.shut)
	}
	n.closed = true
	var cause error
	if n.gateScope != "" {
		cause = errGateDetach
	}
	for _, cancel := range n.cancels {
		cancel(cause)
	}
	n.mu.Unlock()
	n.drives.Wait()
}
