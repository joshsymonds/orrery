package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrCaptureRefused reports a bad request to capture evidence. Capture wraps it with the reason.
var ErrCaptureRefused = errors.New("evidence capture is refused")

// ErrCaptureNotStep reports that the caller of a capture is not a running step: it has no step, or its step has ended.
// Capture wraps it with ErrCaptureRefused, so the Evidence service answers that refusal apart from the others.
var ErrCaptureNotStep = errors.New("caller is not a running step")

// errCapturesClosed is what Capture returns once Close has been called.
var errCapturesClosed = errors.New("capture runner is closed")

// ErrCaptureNotUnderWay reports that the capture Cancel was asked to cancel is not running under this runner: it has
// ended, or it was never started here.
var ErrCaptureNotUnderWay = errors.New("capture is not under way")

// wardenCancelError is the cause a capture's drive is cancelled with when the warden cancels the capture. It is the reason the
// warden gave, and its Error is the NotCaptured the capture's end records (see Captures.Cancel). It is not errGateDetach,
// so the gate the drive runs is stopped, not left running.
type wardenCancelError string

// Error returns the NotCaptured a capture the warden cancelled records: store.NotCapturedWardenCancel and the reason.
func (w wardenCancelError) Error() string {
	return store.NotCapturedWardenCancel + string(w)
}

// captureEventPrefix heads the event of a capture's end: the prefix and the capture id. The pending work of the capture
// carries it as its event, and the block of the end carries it as its id.
const captureEventPrefix = "capture:"

// The roles a step that asks for a capture holds: a gatherer's capture, or any other step's.
const (
	captureRoleGatherer = "evidence gatherer"
	captureRoleStep     = "step"
)

// CaptureArgs is what a capture runs: the argv of its command, at the commit it runs at, under the project runner it
// names. Briefs are the ids of the evidence runs it answers, and Files are the repository files it keeps.
type CaptureArgs struct {
	Estimate *fleetv1.FleetDimensions
	Commit   string
	Argv     []string
	Runner   string
	Briefs   []string
	Files    []string
}

// CaptureStore is the store a capture records captures in and reads its briefs with. *store.Store satisfies it.
type CaptureStore interface {
	GateCostLedger
	AddCapture(ctx context.Context, capture store.Capture) error
	SetCaptureGrant(ctx context.Context, id, grant, holder string, at time.Time) error
	RecordCaptureEnd(ctx context.Context, id string, end store.EvidenceCapture) error
	RecordWorkEnd(ctx context.Context, kind, work string, at time.Time) error
	Capture(ctx context.Context, id string) (store.Capture, error)
	RunningCaptures(ctx context.Context) ([]store.Capture, error)
	UnrecordedCaptureEnds(ctx context.Context) ([]store.Capture, error)
	CapturesAt(ctx context.Context, repository, commit string) ([]store.Capture, error)
	CountOpenBriefsAt(ctx context.Context, repository, commit string) (int, error)
	AttachCapture(ctx context.Context, capture string, runs []string, at time.Time) ([]store.EvidenceRun, error)
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	EvidenceGathererOf(ctx context.Context, step string) (store.EvidenceGatherer, bool, error)
	EpicHost(ctx context.Context, epic string) (string, error)
}

// CaptureBriefs settles the briefs an ended capture was started for. *Evidence satisfies it.
type CaptureBriefs interface {
	Settle(ctx context.Context, capture store.Capture) error
}

// CaptureSteps reads the status of the step that asks for a capture. *Steps satisfies it.
type CaptureSteps interface {
	Status(ctx context.Context, id string) (store.StepRow, error)
}

// CapturesConfig configures Captures. Store records the captures, Steps reads the step that asks for one, and Briefs settles
// the briefs of an ended capture. A nil Briefs settles none. Pools, Environ, GateStateDir and GateScope run each command as a
// capture does, and StateDir holds the capture worktrees. Hosts resolves the host each epic is stored on to the Host its
// captures' git, worktrees and artifact reads run on, and a nil Hosts is hostexec.LocalHosts. NewTimer arms a timer that sends on its channel once, after a
// duration, and returns the timer's stop; a nil NewTimer wraps time.NewTimer. A nil Now is time.Now, and a nil Logger
// discards.
// HostLoad reads the one-minute load of a host, as a percent of its CPUs, for the process run each capture's gate enters;
// a nil HostLoad records no host load. Roots holds the roots of each host, by the host's name, under which a capture's
// gate that a ruling moves to that host readies its checkout (see gateMoveReady); a host Roots lacks is not moved to.
// Controller is the name Hosts gives the controller's own host, which a capture of briefs marked after release runs on.
type CapturesConfig struct {
	Store        CaptureStore
	Steps        CaptureSteps
	Briefs       CaptureBriefs
	Hosts        hostexec.Hosts
	Controller   string
	Pools        PoolCommands
	Environ      []string
	StateDir     string
	GateStateDir string
	GateScope    string
	Now          func() time.Time
	Logger       *slog.Logger
	NewTimer     func(time.Duration) (<-chan time.Time, func() bool)
	HostLoad     func(ctx context.Context, host string) (node.Load, error)
	// Live is the LiveRuns each capture's gate is registered in while it runs (see gateRun.Live). A nil Live registers
	// none.
	Live  *LiveRuns
	Roots map[string]hostrepo.RootLister
	// Lost judges each capture's gate that ends on a machine it was sent to and that is gone (see gateRun.Lost). A nil Lost
	// judges none.
	Lost *MachineLoss
}

// Captures runs the commands that CaptureEvidence asks for, records each as a capture, and records its end as the pending
// work of the step that asked for it, which the caller-event pass tells that step about. Each capture is driven in the
// background, under a context that Close cancels. cancels holds the cancel of each drive still under way, by capture id.
type Captures struct {
	store      CaptureStore
	steps      CaptureSteps
	briefs     CaptureBriefs
	captures   evidenceCapture
	turns      *captureTurns
	hosts      hostexec.Hosts
	controller string
	newTimer   func(time.Duration) (<-chan time.Time, func() bool)
	now        func() time.Time
	logger     *slog.Logger

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelCauseFunc
	drives  sync.WaitGroup
	// shut is closed by Close. The end of a capture the warden cancelled is recorded and settled under a context that
	// ends with it (see endContext), since the warden's cancel has already ended the drive's own context. It also ends the
	// removals of a capture's own worktree, which go on after a drive's context has ended.
	shut chan struct{}
	// retirementsEnded is closed by EndRetirements, once, under retirementsOnce. It ends the retirements of the shared
	// worktrees, which hold the turns' lock.
	retirementsEnded chan struct{}
	retirementsOnce  sync.Once
}

// NewCaptures returns a Captures for cfg. Its blobs are kept under StateDir/evidence/blobs, the directory an Evidence keeps its
// blobs in, and its capture worktrees under StateDir/evidence-worktrees.
func NewCaptures(cfg CapturesConfig) *Captures {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	newTimer := cfg.NewTimer
	if newTimer == nil {
		newTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	hosts := cfg.Hosts
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	turns := newCaptureTurns()
	shut := make(chan struct{})
	return &Captures{
		store:      cfg.Store,
		steps:      cfg.Steps,
		briefs:     cfg.Briefs,
		controller: cfg.Controller,
		captures: evidenceCapture{
			placement:    cfg.Store,
			pools:        cfg.Pools,
			environ:      cfg.Environ,
			worktrees:    filepath.Join(cfg.StateDir, "evidence-worktrees"),
			gateStateDir: cfg.GateStateDir,
			gateScope:    cfg.GateScope,
			blobs:        evidenceBlobs{dir: captureBlobsDir(cfg.StateDir)},
			turns:        turns,
			closing:      shut,
			ledger:       cfg.Store,
			load:         cfg.HostLoad,
			live:         cfg.Live,
			lost:         cfg.Lost,
			logger:       logger,
			now:          now,
			hosts:        hosts,
			roots:        cfg.Roots,
		},
		turns:    turns,
		hosts:    hosts,
		newTimer: newTimer,
		now:      now,
		logger:   logger,
		cancels:  map[string]context.CancelCauseFunc{},
		shut:     shut,

		retirementsEnded: make(chan struct{}),
	}
}

func (c *Captures) checkCapture(ctx context.Context, caller string, args CaptureArgs) error {
	if !fleet.ValidSubmission(args.Estimate) {
		return captureRefused("invalid estimate")
	}
	if args.Estimate != nil && c.store == nil {
		return fleet.ErrSignalsUnavailable
	}
	if err := c.requireRunningStep(ctx, caller); err != nil {
		return err
	}
	if len(args.Argv) == 0 {
		return captureRefused("argv: empty")
	}
	if len(args.Briefs) == 0 {
		return captureRefused("briefs: none named")
	}
	return nil
}

// Capture runs the command in args for the caller session, which names the step asking for it, and records it as a capture. A
// request that is refused matches ErrCaptureRefused and records nothing. It returns the capture as stored.
func (c *Captures) Capture(ctx context.Context, caller string, args CaptureArgs) (store.Capture, error) {
	if err := c.checkCapture(ctx, caller, args); err != nil {
		return store.Capture{}, err
	}
	epic, limit, afterRelease, err := c.briefsOf(ctx, args.Briefs)
	if err != nil {
		return store.Capture{}, err
	}
	row, field, host, err := c.briefsOn(ctx, epic, afterRelease)
	if err != nil {
		return store.Capture{}, fmt.Errorf("capture evidence: %w", err)
	}
	runner := args.Runner
	if runner == "" {
		runner = localRunnerName
	}
	prefix, found, err := c.legacyPrefix(ctx, host, row, runner)
	if err != nil {
		return store.Capture{}, fmt.Errorf("capture evidence: %w", err)
	}
	if !found {
		return store.Capture{}, captureRefused(
			fmt.Sprintf("runner %q is not named by the project at %s", runner, row.Base),
		)
	}
	commit, err := stepGitResolve(ctx, host, row.Repository, args.Commit)
	if err != nil {
		return store.Capture{}, fmt.Errorf("%w: commit %q does not resolve: %w", ErrCaptureRefused, args.Commit, err)
	}
	role, err := c.roleOf(ctx, caller)
	if err != nil {
		return store.Capture{}, err
	}
	id, err := newSessionID()
	if err != nil {
		return store.Capture{}, err
	}
	capture := store.Capture{
		ID: id, Epic: epic, Repository: row.Repository, Step: caller, Role: role, Runner: runner, Host: field,
		Commit: commit, Argv: args.Argv, Files: args.Files, Briefs: args.Briefs, Limit: limit, Created: c.now(),
	}
	stored, err := c.storeSubmission(ctx, capture, args.Estimate)
	if err != nil {
		return store.Capture{}, err
	}
	item := captureItem(stored, prefix)
	if _, err = c.begin(ctx, id, func(driveCtx context.Context) {
		c.runFresh(driveCtx, host, row.Repository, stored, item)
	}); err != nil {
		return store.Capture{}, fmt.Errorf("capture %s: %w", id, err)
	}
	return stored, nil
}

// storeSubmission records the estimate with the capture before its drive can run.
func (c *Captures) storeSubmission(
	ctx context.Context,
	capture store.Capture,
	estimate *fleetv1.FleetDimensions,
) (store.Capture, error) {
	if _, ok := c.store.(estimateLedger); ok || estimate != nil {
		signal, err := c.captureSignal(ctx, capture, estimate)
		if err != nil {
			return store.Capture{}, err
		}
		capture.Signal = signal
	}
	if err := c.store.AddCapture(ctx, capture); err != nil {
		return store.Capture{}, fmt.Errorf("add capture %s: %w", capture.ID, err)
	}
	stored, err := c.store.Capture(ctx, capture.ID)
	if err != nil {
		return store.Capture{}, fmt.Errorf("read capture %s: %w", capture.ID, err)
	}
	stored.Signal = capture.Signal
	return stored, nil
}

// Resume takes up the captures the store holds as running after a restart, and the ended ones whose end is not recorded. Each running
// capture queues for the turn in its commit's worktree, and is driven in the background under a context that Close cancels and
// waits for (see resumeRunning). A running capture with a stored grant readopts its gate once it holds the turn, and one with no
// grant runs from the start once it holds it. It returns the errors of the captures it could not take up, joined.
func (c *Captures) Resume(ctx context.Context) error {
	running, err := c.store.RunningCaptures(ctx)
	if err != nil {
		return fmt.Errorf("resume captures: %w", err)
	}
	// Each capture queues before the next is taken up, so the queues hold them in this order: the captures with a grant
	// first, then by stored order. A readopted gate that queued after an ungranted capture at its commit would wait behind it.
	slices.SortStableFunc(running, resumeOrder)
	var errs []error
	for _, capture := range running {
		if c.proofOwned(ctx, capture.ID, &errs) {
			if err = c.endRetiredProof(ctx, capture); err != nil {
				errs = append(errs, fmt.Errorf("end retired proof capture %s: %w", capture.ID, err))
			}
			continue
		}
		if err = c.resumeRunning(ctx, capture); err != nil {
			errs = append(errs, fmt.Errorf("resume capture %s: %w", capture.ID, err))
		}
	}
	ended, err := c.store.UnrecordedCaptureEnds(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("resume captures: %w", err))...)
	}
	// The drives a restart starts wait for their hosts as they do outside the start, so they run on ctx left of
	// the start mark (see startctx.Leave).
	drives := startctx.Leave(ctx)
	for _, capture := range ended {
		if c.proofOwned(ctx, capture.ID, &errs) {
			c.recordRetiredWorkEnd(drives, capture, &errs)
			continue
		}
		if _, err = c.begin(
			drives,
			capture.ID,
			func(driveCtx context.Context) { c.settleAndRecord(driveCtx, capture) },
		); err != nil {
			errs = append(errs, fmt.Errorf("record end of capture %s: %w", capture.ID, err))
		}
	}
	return errors.Join(errs...)
}

// SweepRetiredProofs ends each running capture whose proof attempt retired (see endRetiredProof). Resume does this at a restart,
// and the proof recovery does it each time a flow starts, so a retired attempt is reconciled while the engine runs too. The
// two may run together: a capture a drive is already ending is not begun again. It returns the errors of the captures it
// could not check, joined, and each of those stays running for the next sweep.
func (c *Captures) SweepRetiredProofs(ctx context.Context) error {
	running, err := c.store.RunningCaptures(ctx)
	if err != nil {
		return fmt.Errorf("sweep retired proof captures: %w", err)
	}
	var errs []error
	for _, capture := range running {
		if endErr := c.endRetiredProof(ctx, capture); endErr != nil {
			errs = append(errs, fmt.Errorf("end retired proof capture %s: %w", capture.ID, endErr))
		}
	}
	return errors.Join(errs...)
}

// resumeOrder orders the running captures Resume takes up: one with a grant before one without, then by creation, then by id,
// which is the order the turns of a worktree queue them in.
func resumeOrder(left, right store.Capture) int {
	if (left.Grant != "") != (right.Grant != "") {
		if left.Grant != "" {
			return -1
		}
		return 1
	}
	if order := left.Created.Compare(right.Created); order != 0 {
		return order
	}
	return strings.Compare(left.ID, right.ID)
}

// Close cancels every drive and waits for each to return. Under a gate scope each drive is canceled with errGateDetach, which
// leaves its capture's gate running under its holder for a restarted orreryd to re-adopt, and records nothing for it. Without
// one the cancel kills the gate. Close also ends the context a warden-cancelled end is recorded under (see endContext).
// Capture returns an error from then on.
func (c *Captures) Close() {
	c.EndRetirements()
	c.mu.Lock()
	if !c.closed {
		close(c.shut)
	}
	c.closed = true
	var cause error
	if c.captures.gateScope != "" {
		cause = errGateDetach
	}
	for _, cancel := range c.cancels {
		cancel(cause)
	}
	c.mu.Unlock()
	c.drives.Wait()
}

// EndRetirements ends the retirement of a shared worktree under way, and each one asked for from then on, and waits for
// none. A retirement holds the turns' lock while its host removes the worktree, so a caller that waits for the holders of
// WorktreeAt, or for proof work, before it calls Close calls this first: a host that cannot answer would hold them all.
// The captures under way go on until Close, and each one's end is still stored. The work of a capture whose worktree was
// not retired stays open, so a restart retires it (see settleAndRecord).
func (c *Captures) EndRetirements() {
	c.retirementsOnce.Do(func() { close(c.retirementsEnded) })
}

// captureRefused returns the refusal of a capture request for reason, which matches ErrCaptureRefused.
func captureRefused(reason string) error {
	return fmt.Errorf("%w: %s", ErrCaptureRefused, reason)
}

// requireRunningStep returns the refusal of a capture whose caller is not a running step: one with no step row, or one whose
// step has ended. A read that fails is returned wrapped.
func (c *Captures) requireRunningStep(ctx context.Context, caller string) error {
	row, err := c.steps.Status(ctx, caller)
	switch {
	case errors.Is(err, store.ErrNoStep):
		return fmt.Errorf("%w: %w: %s has no step", ErrCaptureRefused, ErrCaptureNotStep, caller)
	case err != nil:
		return fmt.Errorf("capture evidence: %w", err)
	case row.End != "":
		return fmt.Errorf("%w: %w: step %s has ended", ErrCaptureRefused, ErrCaptureNotStep, caller)
	}
	return nil
}

// briefsOf returns the epic the briefs belong to, the largest limit of their items, and whether the briefs are marked after
// release. A brief that names no stored run, or a run that is not a captured run waiting or gathering, is refused, and so are
// briefs of more than one epic. So are briefs of which some are marked after release and some are not: a capture runs on one
// host, so each kind is captured on its own.
func (c *Captures) briefsOf(ctx context.Context, briefs []string) (string, int64, bool, error) {
	var epic string
	var limit int64
	var marked, unmarked bool
	for _, id := range briefs {
		run, err := c.store.EvidenceRun(ctx, id)
		if errors.Is(err, store.ErrNoEvidenceRun) {
			return "", 0, false, captureRefused(fmt.Sprintf("brief %s is no stored run", id))
		}
		if err != nil {
			return "", 0, false, fmt.Errorf("capture evidence: brief %s: %w", id, err)
		}
		if run.Source != evidence.SourceCaptured || (run.State != store.RunWaiting && run.State != store.RunGathering) {
			return "", 0, false, captureRefused(fmt.Sprintf(
				"brief %s is %s and %s, not a captured run waiting or gathering", id, run.Source, run.State,
			))
		}
		if epic == "" {
			epic = run.Epic
		}
		if run.Epic != epic {
			return "", 0, false, captureRefused(fmt.Sprintf("brief %s belongs to epic %s, not %s", id, run.Epic, epic))
		}
		limit = max(limit, run.Spec.Limit)
		marked = marked || run.Spec.AfterRelease
		unmarked = unmarked || !run.Spec.AfterRelease
	}
	if marked && unmarked {
		return "", 0, false, captureRefused(
			"briefs mix runs marked after release with runs that are not, and a capture runs on one host: " +
				"capture each kind in a capture of its own",
		)
	}
	return epic, limit, marked, nil
}

// roleOf returns the role of the step caller: the gatherer's when the store names it the gatherer of its epic, and the step's
// otherwise.
func (c *Captures) roleOf(ctx context.Context, caller string) (string, error) {
	_, gatherer, err := c.store.EvidenceGathererOf(ctx, caller)
	if err != nil {
		return "", fmt.Errorf("capture evidence: gatherer of step %s: %w", caller, err)
	}
	if gatherer {
		return captureRoleGatherer, nil
	}
	return captureRoleStep, nil
}

// epicOn returns the stored row of epic and the Host it lives on, which its captures' git, worktrees and artifact reads
// run on.
func (c *Captures) epicOn(ctx context.Context, epic string) (store.ChangeRow, hostexec.Host, error) {
	row, _, host, err := c.captureOn(ctx, epic, "")
	return row, host, err
}

// briefsOn returns the stored row of epic, the Host field a capture of briefs is filed with when they are marked after release
// or not (see recordHost), and the host that capture runs on.
func (c *Captures) briefsOn(
	ctx context.Context, epic string, afterRelease bool,
) (store.ChangeRow, string, hostexec.Host, error) {
	field, err := recordHost(afterRelease, c.controller)
	if err != nil {
		return store.ChangeRow{}, "", nil, err
	}
	row, _, host, err := c.captureOn(ctx, epic, field)
	if err != nil {
		return store.ChangeRow{}, "", nil, err
	}
	return row, field, host, nil
}

// captureOn returns the stored row of epic, the name of the host a capture whose Host is host runs on, and that Host (see
// recordName). host is "" for a capture on the host its epic is stored on.
func (c *Captures) captureOn(ctx context.Context, epic, host string) (store.ChangeRow, string, hostexec.Host, error) {
	row, err := c.store.Epic(ctx, epic)
	if err != nil {
		return store.ChangeRow{}, "", nil, fmt.Errorf("epic %s: %w", epic, err)
	}
	name, resolved, err := hostOfRecord(ctx, c.store, c.hosts, epic, host)
	if err != nil {
		return store.ChangeRow{}, "", nil, err
	}
	return row, name, resolved, nil
}

// Ruled captures resolve their wrapper at the turn, so an unavailable one
// still has a persisted occurrence to submit for a diagnostic ruling.
func (c *Captures) legacyPrefix(
	ctx context.Context,
	host hostexec.Host,
	row store.ChangeRow,
	runner string,
) ([]string, bool, error) {
	if FleetRuled(c.captures.pools) {
		return nil, true, nil
	}
	return runnerPrefix(ctx, host, row, runner)
}

func (c *Captures) prepareCapture(
	ctx context.Context,
	host hostexec.Host,
	capture store.Capture,
	item *evidence.Item,
) (evidenceCapture, error) {
	captures := c.captures.forEpic(capture.Epic)
	if !FleetRuled(captures.pools) {
		routes, err := c.captureRoutes(ctx, host, capture)
		return captures.forRoutes(routes), err
	}
	captures.row = &capture
	if capture.Runner != "" && capture.Runner != localRunnerName {
		row, err := c.store.Epic(ctx, capture.Epic)
		if err != nil {
			return evidenceCapture{}, fmt.Errorf("read capture project: %w", err)
		}
		prefix, found, lookupErr := runnerPrefix(ctx, host, row, capture.Runner)
		captures.invalidRoute = lookupErr != nil || !found
		*item = captureItem(capture, prefix)
	}
	return captures, nil
}

// runnerPrefix returns the argv a capture on runner runs before its own argv, when the capture runs here. The local runner has
// none, and so does a runner that names machines: orreryd runs that runner's argv ahead of the capture's own on the machine its
// grant places the capture on (see captureRoutes), and runs the capture here when the grant places it on this host. Any other
// runner is the one the project of row names at its base, read through host, and found is false when that project names no
// runner of the name.
func runnerPrefix(ctx context.Context, host hostexec.Host, row store.ChangeRow, runner string) ([]string, bool, error) {
	if runner == localRunnerName {
		return nil, true, nil
	}
	named, found, err := namedRunner(ctx, host, row, runner)
	if err != nil || !found {
		return nil, found, err
	}
	if len(named.Machines) > 0 {
		return nil, true, nil
	}
	return named.Argv, true, nil
}

// namedRunner returns the runner the project of row names at its base, read through host, that is called runner, and found is
// false when that project names no runner of the name.
func namedRunner(
	ctx context.Context,
	host hostexec.Host,
	row store.ChangeRow,
	runner string,
) (ProjectRunner, bool, error) {
	runners, err := ReadProjectRunners(ctx, host, row.Repository, row.Base)
	if err != nil {
		return ProjectRunner{}, false, fmt.Errorf("runners of epic %s: %w", row.ID, err)
	}
	for _, named := range runners {
		if named.Name == runner {
			return named, true, nil
		}
	}
	return ProjectRunner{}, false, nil
}

// captureRoutes returns the routes the grant requests of capture carry: the route of its runner when that runner names machines,
// so orreryd places the capture on one of them (see placedGateRun). The local runner, and a runner that names no machines, carry
// none and run where they run today. A runner the project no longer names is an error.
func (c *Captures) captureRoutes(
	ctx context.Context,
	host hostexec.Host,
	capture store.Capture,
) ([]grants.Route, error) {
	if capture.Runner == "" || capture.Runner == localRunnerName {
		return nil, nil
	}
	row, err := c.store.Epic(ctx, capture.Epic)
	if err != nil {
		return nil, fmt.Errorf("routes of capture %s: epic %s: %w", capture.ID, capture.Epic, err)
	}
	named, found, err := namedRunner(ctx, host, row, capture.Runner)
	switch {
	case err != nil:
		return nil, fmt.Errorf("routes of capture %s: runner %s: %w", capture.ID, capture.Runner, err)
	case !found:
		return nil, fmt.Errorf("routes of capture %s: runner %s is no longer named by the project at %s",
			capture.ID, capture.Runner, row.Base)
	case len(named.Machines) == 0:
		return nil, nil
	}
	return []grants.Route{runnerRoute(named)}, nil
}

// captureItem returns the item capture runs: the runner's argv prefix followed by the capture's argv, with its limit and the
// files it keeps.
func captureItem(capture store.Capture, prefix []string) evidence.Item {
	return evidence.Item{Capture: slices.Concat(prefix, capture.Argv), Limit: capture.Limit, Artifacts: capture.Files}
}

// resumeRunning takes up a running capture on the host its epic lives on. It queues the capture for the turn in its commit's
// worktree now, so the queues hold the captures Resume takes up in the order it calls this, and then drives it in the background
// (see resumeTurn). A capture is queued ahead of the captures with no grant when it has one. The drive, not this call, reads the
// runner the capture names from the epic's project on its host, so taking a capture up asks no host anything and orreryd's
// start never waits on a host. A runner the project no longer names, or one that cannot be read, ends the capture not
// captured (see unresumed).
func (c *Captures) resumeRunning(ctx context.Context, capture store.Capture) error {
	row, name, host, err := c.captureOn(ctx, capture.Epic, capture.Host)
	if err != nil {
		return err
	}
	key := captureTurnKey{host: name, repository: row.Repository, commit: capture.Commit}
	entry := c.turns.queue(key, capture.ID, capture.Created, capture.Grant != "")
	started, err := c.begin(startctx.Leave(ctx), capture.ID, func(driveCtx context.Context) {
		prefix, found, prefixErr := c.legacyPrefix(driveCtx, host, row, capture.Runner)
		switch {
		case prefixErr != nil:
			c.unresumed(driveCtx, host, key, entry, capture, fmt.Errorf("runner %s: %w", capture.Runner, prefixErr))
			return
		case !found:
			c.unresumed(driveCtx, host, key, entry, capture,
				fmt.Errorf("runner %s is no longer named by the project at %s", capture.Runner, row.Base))
			return
		}
		c.resumeTurn(driveCtx, host, key, entry, capture, captureItem(capture, prefix))
	})
	if err != nil || !started {
		c.turns.leave(key, entry)
	}
	return err
}

// unresumed ends a running capture whose drive cannot rebuild its command, since the runner it names cannot be read or is
// no longer named: cause says which runner and why. A capture with a grant has its gate's holder stopped and cleared
// first, so no gate of it runs on unseen in its worktree; a failure to do so is added to the reason, as captureFinished
// adds it. The capture's turn is then left, and the capture is settled as any drive's end is (see settle): its end is
// recorded not captured, with the reason captureNotResumed gives, so its briefs are settled, and a brief the capture left
// goes back to a gatherer with that reason in its history. A drive cut short by Close records nothing
// and stops no gate, so a restart takes the capture up again; one the warden cancelled ends with the warden's reason.
func (c *Captures) unresumed(
	ctx context.Context,
	host hostexec.Host,
	key captureTurnKey,
	entry *captureTurnEntry,
	capture store.Capture,
	cause error,
) {
	c.logger.WarnContext(ctx, "capture not resumed", "capture", capture.ID, "err", cause)
	end := store.EvidenceCapture{NotCaptured: captureNotResumed(cause)}
	var warden wardenCancelError
	if capture.Grant != "" && (ctx.Err() == nil || errors.As(context.Cause(ctx), &warden)) {
		end = captureFinished(end, c.stopGate(ctx, host, key, capture))
	}
	c.turns.leave(key, entry)
	end.At = c.now()
	c.settle(ctx, capture, end, nil, false)
}

// stopGate stops and clears the holder of the gate capture launched under its grant, on host, the host key names: the
// holder of the gate named for the capture's id, as captureGate names it.
func (c *Captures) stopGate(ctx context.Context, host hostexec.Host, key captureTurnKey, capture store.Capture) error {
	gate := c.captures.onHost(key.host, host).forEpic(capture.Epic).captureGate(
		captureWorktreePath(c.captures.worktrees, key.repository, capture.Commit), capture.ID,
		captureItem(capture, nil), nil,
	)
	plan, err := planGate(gate)
	if err != nil {
		return err
	}
	return gateClear(ctx, plan.host, plan.dir)
}

// resumeTurn is the drive of a running capture that resumeRunning queued as entry. A capture with no grant clears the worktree
// of its own that an earlier build left under its id, then waits for its turn and runs from the start. A capture with a grant
// waits for its turn and readopts its gate (see readoptGranted). Either holds the turn until its run ends, as runTurn does.
func (c *Captures) resumeTurn(
	ctx context.Context,
	host hostexec.Host,
	key captureTurnKey,
	entry *captureTurnEntry,
	capture store.Capture,
	item evidence.Item,
) {
	own := filepath.Join(c.captures.worktrees, capture.ID)
	if capture.Grant == "" {
		clearCtx, cancel := cancelOnClose(context.WithoutCancel(ctx), c.shut)
		clearErr := clearUnlaunchedWorktree(clearCtx, host, key.repository, own)
		cancel()
		if clearErr != nil {
			c.turns.leave(key, entry)
			c.logger.WarnContext(ctx, "clear worktree of unlaunched capture", "capture", capture.ID, "err", clearErr)
			return
		}
	}
	release, err := c.turns.wait(ctx, key, entry)
	if err != nil {
		c.settle(ctx, capture, store.EvidenceCapture{}, err, false)
		return
	}
	if capture.Grant == "" {
		c.runTurn(ctx, host, key, capture, item, release)
		return
	}
	end, readoptErr := c.readoptGranted(ctx, host, key, capture, item, own)
	if !errors.Is(readoptErr, errGateDetach) {
		release()
	}
	c.settle(ctx, capture, end, readoptErr, true)
}

// readoptGranted readopts the gate of a capture with a grant, which holds its commit's turn. A capture that an earlier build left
// in the worktree of its own, own, is readopted there, and that worktree is removed at its end. Any other is readopted in its
// commit's worktree, which the captures at that commit share, so the worktree is kept.
func (c *Captures) readoptGranted(
	ctx context.Context,
	host hostexec.Host,
	key captureTurnKey,
	capture store.Capture,
	item evidence.Item,
	own string,
) (store.EvidenceCapture, error) {
	task, err := c.captureTask(ctx, capture)
	if err != nil {
		return store.EvidenceCapture{}, err
	}
	captures, err := c.prepareCapture(ctx, host, capture, &item)
	if err != nil {
		return store.EvidenceCapture{}, err
	}
	captures = captures.onHost(key.host, host).forTask(task)
	if FleetRuled(captures.pools) {
		captures.resumeStart = func(ctx context.Context, grant, holder string) error {
			return c.retry(ctx, "capture grant", capture.ID, func(ctx context.Context) error {
				return c.store.SetCaptureGrant(ctx, capture.ID, grant, holder, c.now())
			})
		}
	}
	_, err = host.Lstat(ctx, own)
	switch {
	case err == nil:
		return captures.readopt(ctx, key.repository, capture.Commit, capture.ID, item, capture.Grant)
	case errors.Is(err, fs.ErrNotExist):
		return captures.readoptShared(ctx, key.repository, capture.Commit, capture.ID, item, capture.Grant)
	}
	return store.EvidenceCapture{}, fmt.Errorf("stat worktree %s: %w", own, err)
}

// runFresh runs capture at its commit in repo on host under a grant of the gate pool. It first takes the turn in the commit's
// worktree, which it holds until its run ends, so a queued capture holds no gate pool member. The grant names the host the
// capture runs on, which is its Host when set and the name its epic is stored with when not (see recordName), and the turn is
// taken on that host. A capture whose host cannot be read is left for a restart.
func (c *Captures) runFresh(
	ctx context.Context, host hostexec.Host, repo string, capture store.Capture, item evidence.Item,
) {
	hostName, hostErr := recordName(ctx, c.store, capture.Epic, capture.Host)
	if hostErr != nil {
		c.settle(ctx, capture, store.EvidenceCapture{}, hostErr, false)
		return
	}
	key := captureTurnKey{host: hostName, repository: repo, commit: capture.Commit}
	release, takeErr := c.turns.take(ctx, key, capture.ID, capture.Created)
	if takeErr != nil {
		c.settle(ctx, capture, store.EvidenceCapture{}, takeErr, false)
		return
	}
	c.runTurn(ctx, host, key, capture, item, release)
}

// runTurn runs capture at its commit under the turn that release gives up. The grant is recorded once it holds, and the capture is
// then settled (see settle). The turn is given up once the run ends. A gate that detached keeps running in the worktree, so its
// turn is not given up, and a restart takes the capture up.
func (c *Captures) runTurn(
	ctx context.Context,
	host hostexec.Host,
	key captureTurnKey,
	capture store.Capture,
	item evidence.Item,
	release func(),
) {
	task, taskErr := c.captureTask(ctx, capture)
	if taskErr != nil {
		release()
		c.settle(ctx, capture, store.EvidenceCapture{}, taskErr, false)
		return
	}
	captures, routesErr := c.prepareCapture(ctx, host, capture, &item)
	if routesErr != nil {
		release()
		c.settle(ctx, capture, store.EvidenceCapture{}, routesErr, false)
		return
	}
	launched := false
	started := func(startCtx context.Context, grant, holder string) error {
		if err := c.retry(startCtx, "capture grant", capture.ID, func(storeCtx context.Context) error {
			return c.store.SetCaptureGrant(storeCtx, capture.ID, grant, holder, c.now())
		}); err != nil {
			return fmt.Errorf("record grant of capture %s: %w", capture.ID, err)
		}
		launched = true
		return nil
	}
	captures = captures.onHost(key.host, host).forTask(task)
	end, err := captures.run(
		ctx, key.repository, capture.Commit, capture.ID, item, started,
	)
	if !errors.Is(err, errGateDetach) {
		release()
	}
	c.settle(ctx, capture, end, err, launched)
}

// captureTask returns the label T<n> of the task capture runs for: the item of the first of its briefs, in the order
// the capture names them, whose evidence run is a task's. A brief with no stored run is passed over, and "" is returned
// when no brief names a task, as a capture of a Requirement's item does.
func (c *Captures) captureTask(ctx context.Context, capture store.Capture) (string, error) {
	for _, id := range capture.Briefs {
		run, err := c.store.EvidenceRun(ctx, id)
		if errors.Is(err, store.ErrNoEvidenceRun) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("task of capture %s: brief %s: %w", capture.ID, id, err)
		}
		if isTaskLabel(run.Item) {
			return run.Item, nil
		}
	}
	return "", nil
}

// isTaskLabel reports whether item is the label T<n> that a task's evidence run is filed under.
func isTaskLabel(item string) bool {
	digits, found := strings.CutPrefix(item, "T")
	return found && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// settle records the end a drive of capture ran to, and then settles it and records its pending work's end (see
// settleAndRecord). A drive that returned an error, which is a gate that detached, records nothing, and neither does one cut
// short before its gate launched: a restart takes up both. launched is whether the capture's gate launched. A drive the
// warden cancelled is settled by settleCancelled, whatever it left.
func (c *Captures) settle(
	ctx context.Context,
	capture store.Capture,
	end store.EvidenceCapture,
	err error,
	launched bool,
) {
	var warden wardenCancelError
	if errors.As(context.Cause(ctx), &warden) {
		c.settleCancelled(ctx, capture, end, err, warden)
		return
	}
	if err != nil {
		c.logger.InfoContext(ctx, "capture left for a restart", "capture", capture.ID, "err", err)
		return
	}
	if !launched && ctx.Err() != nil {
		c.logger.InfoContext(ctx, "capture left for a restart", "capture", capture.ID, "err", ctx.Err())
		return
	}
	if !c.recordEnd(ctx, capture.ID, end, false) {
		return
	}
	c.settleAndRecord(ctx, endedCapture(capture, end))
}

// settleCancelled records the end of a capture the warden cancelled as cancelled, with the warden's reason, and then settles
// and records it, as settle does. It does so whatever the drive left: a capture cancelled while it waited for its turn or its grant never
// launched its gate, and one cancelled while its gate ran has had that gate stopped. The drive's own reason and error are
// logged, since the warden's reason replaces them. The end is recorded and settled under endContext, so the cancel of the
// drive does not stop it.
func (c *Captures) settleCancelled(
	ctx context.Context,
	capture store.Capture,
	end store.EvidenceCapture,
	err error,
	warden wardenCancelError,
) {
	c.logger.InfoContext(
		ctx,
		"capture cancelled by the warden",
		"capture", capture.ID,
		"drive_reason", end.NotCaptured,
		"err", err,
	)
	endCtx, stop := c.endContext(ctx)
	defer stop()
	end.NotCaptured = warden.Error()
	end.At = c.now()
	if !c.recordEnd(endCtx, capture.ID, end, true) {
		return
	}
	c.settleAndRecord(endCtx, endedCapture(capture, end))
}

// endContext returns the context a capture the warden cancelled is recorded and settled under. It keeps the values of ctx,
// and the cancel of ctx does not end it, but Close does, as it ends every drive. The caller calls the returned stop once it
// has settled the capture.
func (c *Captures) endContext(ctx context.Context) (context.Context, context.CancelFunc) {
	endCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		select {
		case <-c.shut:
			cancel()
		case <-endCtx.Done():
		}
	}()
	return endCtx, cancel
}

// recordEnd stores end as the end of the capture with id, retrying a write the store refuses until it lands or ctx ends. It
// reports whether the end was stored; one that was not is left for a restart to take up.
func (c *Captures) recordEnd(ctx context.Context, id string, end store.EvidenceCapture, cancelled bool) bool {
	if end.NotCaptured != "" {
		if feedbackErr := finishAbandoned(ctx, c.store, captureEventPrefix+id, end.At, cancelled); feedbackErr != nil {
			c.logger.ErrorContext(ctx, "close capture attempt", "capture", id, "err", feedbackErr)
		}
	}
	err := c.retry(ctx, "capture end", id, func(storeCtx context.Context) error {
		return c.store.RecordCaptureEnd(storeCtx, id, end)
	})
	if err != nil {
		c.logger.ErrorContext(ctx, "capture end unstored at close, left for a restart", "capture", id, "err", err)
		return false
	}
	return true
}

// endedCapture returns capture with the exit, timeout, reason, logs, artifacts and end time that its run left.
func endedCapture(capture store.Capture, end store.EvidenceCapture) store.Capture {
	capture.Exit = end.Exit
	capture.TimedOut = end.TimedOut
	capture.NotCaptured = end.NotCaptured
	capture.LogHash = end.LogHash
	capture.LogBytes = end.LogBytes
	capture.StderrHash = end.StderrHash
	capture.StderrBytes = end.StderrBytes
	capture.Artifacts = end.Artifacts
	capture.Ended = end.At
	return capture
}

// settleAndRecord settles the briefs of capture, retires the worktree it ran in (see retireWorktree), then records the end of
// the capture's pending work, which the step that asked for it waits on until the caller-event pass tells it (see
// CaptureWorkKind). Briefs that cannot be settled leave the capture unrecorded, for a restart's Resume to settle and record,
// and so does a worktree that EndRetirements kept from being retired, so the restart retires it.
// The end is recorded once the store takes it, which is retried while the store refuses it, until ctx ends.
func (c *Captures) settleAndRecord(ctx context.Context, capture store.Capture) {
	if c.briefs != nil {
		if err := c.briefs.Settle(ctx, capture); err != nil {
			c.logger.ErrorContext(
				ctx,
				"capture briefs unsettled, left for a restart",
				"capture",
				capture.ID,
				"err",
				err,
			)
			return
		}
	}
	if !c.retireWorktree(ctx, capture) {
		c.logger.InfoContext(
			ctx,
			"capture work end left for a restart, which retires its worktree",
			"capture",
			capture.ID,
		)
		return
	}
	err := c.retry(ctx, "capture work end", capture.ID, func(storeCtx context.Context) error {
		return c.store.RecordWorkEnd(storeCtx, captureKindName, capture.ID, capture.Ended)
	})
	if err != nil {
		c.logger.ErrorContext(ctx, "capture end unrecorded at close, left for a restart",
			"capture", capture.ID, "err", err)
	}
}

// retry runs write, the write what of capture id, as retryStore does.
func (c *Captures) retry(ctx context.Context, what, id string, write func(context.Context) error) error {
	return retryStore(ctx, c.after, c.logger, what, []any{"capture", id}, write)
}

// after returns the channel of a timer of d, which retryStore waits on between its tries. The timer is not stopped: its channel
// is read once, and a store retry waits a second at most.
func (c *Captures) after(d time.Duration) <-chan time.Time {
	ticks, _ := c.newTimer(d)
	return ticks
}

// begin drives the capture id in the background with drive, under a context that Close cancels and that ctx's values carry
// without its cancel. It returns an error when the runner is closed. It reports false and starts nothing when id is already
// under way.
func (c *Captures) begin(ctx context.Context, id string, drive func(context.Context)) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false, errCapturesClosed
	}
	if _, driven := c.cancels[id]; driven {
		return false, nil
	}
	driveCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	c.cancels[id] = cancel
	c.drives.Go(func() {
		drive(driveCtx)
		c.finish(id)
	})
	return true, nil
}

// finish cancels the drive of capture id with nil and forgets it, once the drive has returned.
func (c *Captures) finish(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel, ok := c.cancels[id]; ok {
		cancel(nil)
		delete(c.cancels, id)
	}
}

// Cancel cancels the capture id, which is under way on this runner, and records reason as the reason the warden cancelled it.
// The capture ends with a NotCaptured that starts with store.NotCapturedWardenCancel, whether it is waiting for its turn, waiting
// for its grant or running its gate, and its briefs are settled and its step told it ended (see settleCancelled). A capture
// that is not under way gives ErrCaptureNotUnderWay. Once Close has been called Cancel gives errCapturesClosed, since the drives
// then end without the warden's reason.
func (c *Captures) Cancel(_ context.Context, id, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("cancel capture %s: %w", id, errCapturesClosed)
	}
	cancel, driven := c.cancels[id]
	if !driven {
		return fmt.Errorf("cancel capture %s: %w", id, ErrCaptureNotUnderWay)
	}
	cancel(wardenCancelError(reason))
	return nil
}

var _ CaptureCommands = (*Captures)(nil)

func (c *Captures) proofOwned(ctx context.Context, id string, errs *[]error) bool {
	ledger, ok := c.store.(interface {
		ProofOwnsCapture(context.Context, string) (bool, error)
	})
	if !ok {
		return false
	}
	owned, err := ledger.ProofOwnsCapture(ctx, id)
	if err != nil {
		*errs = append(*errs, err)
		return true
	}
	return owned
}

// proofCaptureLedger is the part of the store a proof capture whose attempt retired is ended through (see endRetiredProof).
type proofCaptureLedger interface {
	ProofCaptureRetired(context.Context, string) (bool, error)
	EndRetiredProofCapture(context.Context, string, store.EvidenceCapture) ([]store.EvidenceRun, error)
}

// captureRetiredProof is the reason a running capture gives when its proof attempt retired before the capture ended.
const captureRetiredProof = "proof attempt retired before its capture ended: " +
	"nothing resumes that attempt, so its capture was not run to its end"

// endRetiredProof ends a running proof capture whose attempt retired, as Resume and SweepRetiredProofs find it. A retired attempt
// is final, so the capture is not driven again, and a capture whose attempt is live is left alone. Only the check that the attempt
// retired, and the lookup of a granted capture's holder on its stored host, run here: a failure of either is returned and the
// capture stays running for the next sweep. The stop of the holder and the end follow in the background (see finishRetiredProof),
// so a restart never waits on a remote stop.
func (c *Captures) endRetiredProof(ctx context.Context, capture store.Capture) error {
	ledger, ok := c.store.(proofCaptureLedger)
	if !ok {
		return nil
	}
	retired, err := ledger.ProofCaptureRetired(ctx, capture.ID)
	if err != nil {
		return fmt.Errorf("capture retirement: %w", err)
	}
	if !retired {
		return nil
	}
	var key captureTurnKey
	var host hostexec.Host
	if capture.Grant != "" {
		row, name, resolved, holderErr := c.captureOn(ctx, capture.Epic, capture.Host)
		if holderErr != nil {
			return fmt.Errorf("holder of retired capture: %w", holderErr)
		}
		key = captureTurnKey{host: name, repository: row.Repository, commit: capture.Commit}
		host = resolved
	}
	_, err = c.begin(startctx.Leave(ctx), capture.ID, func(driveCtx context.Context) {
		c.finishRetiredProof(driveCtx, ledger, capture, key, host)
	})
	return err
}

// finishRetiredProof ends a retired capture in the background, as endRetiredProof starts it. It checks again that the attempt
// retired, and leaves the capture running when the check fails or the attempt is no longer retired. A capture with a grant has its
// gate's holder stopped next, and a holder that cannot be stopped leaves the capture running for the next sweep. The store then
// ends it in one transaction that checks the attempt once more, and the capture's worktree and pending work end. A store write the
// store refuses is written again until it lands. A capture the store already ended is left to the drive that ended it.
func (c *Captures) finishRetiredProof(
	ctx context.Context, ledger proofCaptureLedger, capture store.Capture, key captureTurnKey, host hostexec.Host,
) {
	retired, err := ledger.ProofCaptureRetired(ctx, capture.ID)
	if err != nil {
		c.logger.WarnContext(ctx, "retired proof capture left for the next sweep", "capture", capture.ID, "err", err)
		return
	}
	if !retired {
		return
	}
	if capture.Grant != "" {
		if err = c.stopGate(ctx, host, key, capture); err != nil {
			c.logger.WarnContext(ctx, "retired proof capture left for the next sweep: holder not stopped",
				"capture", capture.ID, "err", err)
			return
		}
	}
	end := store.EvidenceCapture{NotCaptured: captureRetiredProof, At: c.now()}
	var stale bool
	err = c.retry(ctx, "retired capture end", capture.ID, func(storeCtx context.Context) error {
		_, endErr := ledger.EndRetiredProofCapture(storeCtx, capture.ID, end)
		stale = errors.Is(endErr, proof.ErrStale)
		if stale {
			return nil
		}
		if endErr != nil {
			return fmt.Errorf("record retired capture end: %w", endErr)
		}
		return nil
	})
	if err != nil {
		c.logger.WarnContext(ctx, "retired proof capture left for the next sweep", "capture", capture.ID, "err", err)
		return
	}
	if stale {
		return
	}
	ended := endedCapture(capture, end)
	// The work end is recorded even when EndRetirements cut the retirement: a restart only records the work end of such a capture (see
	// recordRetiredWorkEnd), and would not retire its worktree.
	c.retireWorktree(ctx, ended)
	err = c.retry(ctx, "capture work end", capture.ID, func(storeCtx context.Context) error {
		return c.store.RecordWorkEnd(storeCtx, captureKindName, capture.ID, ended.Ended)
	})
	if err != nil {
		c.logger.WarnContext(
			ctx,
			"retired capture work end unrecorded, left for a restart",
			"capture",
			capture.ID,
			"err",
			err,
		)
	}
}

// recordRetiredWorkEnd records the pending work of a retired capture whose end finishRetiredProof stored but whose work end it did
// not record, as a stop or a failed write left it. Such a capture's briefs ended with it, so only the work end is recorded. Any
// other proof capture is left to its own end.
func (c *Captures) recordRetiredWorkEnd(ctx context.Context, capture store.Capture, errs *[]error) {
	if capture.NotCaptured != captureRetiredProof {
		return
	}
	_, err := c.begin(ctx, capture.ID, func(driveCtx context.Context) {
		endedWork := c.retry(driveCtx, "capture work end", capture.ID, func(storeCtx context.Context) error {
			return c.store.RecordWorkEnd(storeCtx, captureKindName, capture.ID, capture.Ended)
		})
		if endedWork != nil {
			c.logger.WarnContext(driveCtx, "retired capture work end unrecorded, left for a restart",
				"capture", capture.ID, "err", endedWork)
		}
	})
	if err != nil {
		*errs = append(*errs, fmt.Errorf("record work end of retired capture %s: %w", capture.ID, err))
	}
}
