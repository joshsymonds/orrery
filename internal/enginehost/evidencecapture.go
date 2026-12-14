package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// evidenceCaptureLogTail is the number of newest output bytes a capture keeps: 1 MiB.
const evidenceCaptureLogTail = 1 << 20

// evidenceCaptureArtifactCap is the largest artifact a capture keeps, in bytes. A larger one is noted as over the cap and not
// stored.
const evidenceCaptureArtifactCap = 10 << 20

// evidenceCaptureKilled is the reason a capture that ran past its limit captured nothing, as the store records it.
const evidenceCaptureKilled = "killed at its limit"

// evidenceCapture runs an evidence item's capture at a revision in a detached worktree, under the holder and the pool
// grant its gate queues for, and keeps what the capture leaves. worktrees is the directory the worktrees are added under:
// one per commit (see captureWorktreePath), and one per run id for a capture readopted from before that. gateStateDir is
// the state directory the holder directories live under, gateScope the systemd-run scope the holders run in when it is
// set. blobs keeps the bytes. logger logs a clean-up that failed, and a nil logger discards (see log).
type evidenceCapture struct {
	row          *store.Capture
	invalidRoute bool
	resumeStart  func(context.Context, string, string) error
	pools        PoolCommands
	environ      []string
	worktrees    string
	gateStateDir string
	gateScope    string
	blobs        evidenceBlobs
	ledger       GateCostLedger
	// load reads a host's one-minute load for a capture's process run, and now is the clock its run is read from. A nil
	// load records no host load, and a nil now is time.Now (see gateLedger).
	load func(ctx context.Context, host string) (node.Load, error)
	now  func() time.Time
	// live is the LiveRuns each capture's gate is registered in while it runs (see gateRun.Live), and nil registers none.
	live *LiveRuns
	// lost judges each capture's gate that ends on a machine it was sent to and that is gone (see gateRun.Lost), and nil
	// judges none.
	lost *MachineLoss
	// turns serializes the adds and removals of the worktrees the captures share (see captureTurns).
	turns  *captureTurns
	logger *slog.Logger
	// hosts resolves the names a capture's gate that a ruling moves is moved to, and roots holds the roots of each of
	// those hosts (see gateMoveReady).
	hosts hostexec.Hosts
	roots map[string]hostrepo.RootLister
	// host is the Host the capture's git, worktrees, gate and artifact reads run on: the host its epic is stored on. It is
	// set with on, and a capture run without one has no Host to run on (see hostOf).
	host hostexec.Host
	// hostName is the name of host, which the capture's grant requests name as their host. It is set with onHost.
	hostName string
	// epic is the epic the capture runs for, which its grant requests name as their epic. It is set with forEpic.
	epic string
	// task is the label T<n> of the task the capture runs for, which its grant requests name as their task, and empty for
	// a capture that runs for none. It is set with forTask.
	task string
	// routes are the places the capture's grant requests may run on, the routes of its runner when that runner names
	// machines (see captureRoutes). It is set with forRoutes, and nil for a capture no runner places.
	routes []grants.Route
	// logTail is the number of newest output bytes a capture keeps, and the size at which a log read back counts as
	// cut, in place of evidenceCaptureLogTail when it is not zero. Tests set it to keep their logs small.
	logTail int
}

// log returns the logger the capture logs a failed clean-up to: its logger, or one that discards when it has none.
func (c evidenceCapture) log() *slog.Logger {
	if c.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.logger
}

// tail returns the number of newest output bytes a capture keeps: logTail, or evidenceCaptureLogTail when it is zero.
func (c evidenceCapture) tail() int {
	if c.logTail != 0 {
		return c.logTail
	}
	return evidenceCaptureLogTail
}

// on returns the capture that runs its git, worktrees and artifact reads on host.
func (c evidenceCapture) on(host hostexec.Host) evidenceCapture {
	c.host = host
	return c
}

// onHost returns the capture that runs on host, the Host named hostName, as on does, and whose grant requests name hostName
// as their host.
func (c evidenceCapture) onHost(hostName string, host hostexec.Host) evidenceCapture {
	c.hostName = hostName
	return c.on(host)
}

// forEpic returns the capture that runs for epic, whose grant requests name epic as their epic.
func (c evidenceCapture) forEpic(epic string) evidenceCapture {
	c.epic = epic
	return c
}

// forTask returns the capture that runs for task, the label T<n> of a task, whose grant requests name task as their
// task. An empty task is a capture that runs for none.
func (c evidenceCapture) forTask(task string) evidenceCapture {
	c.task = task
	return c
}

// forRoutes returns the capture whose grant requests carry routes, the places its runner lets it run on. Nil routes
// leave the capture unplaced.
func (c evidenceCapture) forRoutes(routes []grants.Route) evidenceCapture {
	c.routes = routes
	return c
}

// hostOf returns the Host the capture runs on, the one set with on. It is never the local host by default: a capture runs
// on the host its epic is stored on, so it is set before the capture runs.
func (c evidenceCapture) hostOf() hostexec.Host {
	return c.host
}

// run captures item at revision of repo as run id. It adds the capture worktree at revision when it is absent, resets it
// for the capture (see captureReset), runs the capture under a grant of the default gate pool, and keeps what it leaves.
// The caller holds the turn in the worktree while run lasts. started, when not nil, is called once the grant holds, before
// the gate launches. A capture that did not run to an outcome says why in NotCaptured. When the gate detaches, run returns the
// zero capture and an error matching errGateDetach: the gate runs on under its holder in the worktree, and the caller records
// nothing.
func (c evidenceCapture) run(
	ctx context.Context,
	repo, revision, id string,
	item evidence.Item,
	started func(ctx context.Context, grant, holder string) error,
) (store.EvidenceCapture, error) {
	worktree := captureWorktreePath(c.worktrees, repo, revision)
	if err := c.turns.addWorktree(ctx, c.hostOf(), repo, revision, worktree); err != nil {
		return c.end(ctx, worktree, item, nil, captureNotStarted(err)), nil
	}
	if err := captureReset(ctx, c.hostOf(), worktree, revision, item.Artifacts); err != nil {
		return c.end(ctx, worktree, item, nil, captureNotStarted(err)), nil
	}
	req, err := c.captureRequest(ctx, repo, worktree, id, item)
	if err != nil {
		return c.end(ctx, worktree, item, nil, captureNotStarted(err)), nil
	}
	// launched is set once the grant holds and started returns nil. From then the gate may run, so a gate that ends with its
	// context did not finish, where one that never launched did not start.
	launched := false
	gate := c.captureRunGate(
		repo, revision, worktree, id, item, func(gateCtx context.Context, grant, holder string) error {
			if started != nil {
				if startErr := started(gateCtx, grant, holder); startErr != nil {
					return startErr
				}
			}
			launched = true
			return nil
		})
	result, err := runGrantedGate(ctx, c.pools, req, gate)
	if errors.Is(err, errGateDetach) {
		// The gate keeps running under its holder in worktree, so the worktree is left as it is.
		return store.EvidenceCapture{}, err
	}
	if err != nil {
		reason := captureNotStarted(err)
		if launched && ctx.Err() != nil {
			reason = captureNotFinished(err)
		}
		return c.end(ctx, worktree, item, nil, reason), nil
	}
	return c.end(ctx, worktree, item, &result, ""), nil
}

// readopt keeps the capture a restart left running as run id under grant, in the worktree of its own at the path run gave it
// before worktrees were shared by commit. It re-adds the worktree when a restart removed it, re-adopts the gate, and keeps what
// the capture left, then removes the worktree. A gate that cannot be re-adopted is lost, and its holder is ended. As run does, it
// returns the zero capture and an error matching errGateDetach when the gate detaches again.
func (c evidenceCapture) readopt(
	ctx context.Context,
	repo, revision, id string,
	item evidence.Item,
	grant string,
) (store.EvidenceCapture, error) {
	return c.readoptIn(ctx, repo, revision, filepath.Join(c.worktrees, id), id, item, grant, true)
}

// readoptShared keeps the capture a restart left running as run id under grant, in the worktree of its commit that the captures at
// that commit share (see captureWorktreePath). It re-adds that worktree when a restart removed it, re-adopts the gate, and keeps
// what the capture left. The worktree is not removed, since the captures at its commit still use it: Captures.retireWorktree
// removes it once nothing needs it. The caller holds the turn in the worktree while readoptShared lasts. A gate that cannot be
// re-adopted is lost, as readopt loses it, and a gate that detaches again returns errGateDetach, as readopt does.
func (c evidenceCapture) readoptShared(
	ctx context.Context,
	repo, revision, id string,
	item evidence.Item,
	grant string,
) (store.EvidenceCapture, error) {
	return c.readoptIn(ctx, repo, revision, captureWorktreePath(c.worktrees, repo, revision), id, item, grant, false)
}

// readoptIn keeps the capture a restart left running as run id under grant, in worktree, as readopt and readoptShared describe.
// It removes worktree at the end only when own is set, which is when the capture is the only one that uses it.
func (c evidenceCapture) readoptIn(
	ctx context.Context,
	repo, revision, worktree, id string,
	item evidence.Item,
	grant string,
	own bool,
) (store.EvidenceCapture, error) {
	req, err := c.readoptRequest(ctx, repo, revision, worktree, id, item)
	var result gateResult
	if err == nil {
		gate := c.captureRunGate(repo, revision, worktree, id, item, c.resumeStart)
		result, err = readoptGrantedGate(ctx, c.pools, req, gate, grant)
	}
	switch {
	case errors.Is(err, errGateDetach):
		// The gate keeps running under its holder in worktree, so neither is removed: the next readopt re-adopts it.
		return store.EvidenceCapture{}, err
	case err == nil:
		return c.endAt(ctx, repo, worktree, item, &result, "", own), nil
	}
	return c.readoptLost(ctx, repo, worktree, item, id, own), nil
}

// readoptRequest re-adds the worktree at worktree when a restart removed it, at revision of repo, and returns the grant request
// its capture queues in it. The worktree is added under the turns' lock, as a run adds one.
func (c evidenceCapture) readoptRequest(
	ctx context.Context, repo, revision, worktree, id string, item evidence.Item,
) (grants.Request, error) {
	if err := c.turns.addWorktree(ctx, c.hostOf(), repo, revision, worktree); err != nil {
		return grants.Request{}, err
	}
	return c.captureRequest(ctx, repo, worktree, id, item)
}

// readoptLost ends the capture of a gate that readoptIn cannot re-adopt, so the gate is lost at a restart. Nothing reads its
// holder again, so the holder is stopped and cleared before the worktree is removed when own is set. A failure to do so is kept
// as not finished.
func (c evidenceCapture) readoptLost(
	ctx context.Context, repo, worktree string, item evidence.Item, id string, own bool,
) store.EvidenceCapture {
	plan, err := planGate(c.captureGate(worktree, id, item, nil))
	if err == nil {
		err = gateClear(ctx, c.hostOf(), plan.dir)
	}
	return captureFinished(c.endAt(ctx, repo, worktree, item, nil, store.LostAtRestart, own), err)
}

// captureRequest returns the grant request run id's capture queues in worktree, a worktree of the repository repo, as
// captureGrantRequest does, and names repo as the request's repository.
func (c evidenceCapture) captureRequest(
	ctx context.Context, repo, worktree, id string, item evidence.Item,
) (grants.Request, error) {
	req, err := c.captureGrantRequest(ctx, worktree, id, item)
	if err != nil {
		return grants.Request{}, err
	}
	req.Repository = repo
	return req, nil
}

// captureGrantRequest returns the grant request run id's capture queues in worktree: one member of the default gate pool.
// Its pools are read through the capture's host, and the request names that host, as set with onHost, as its host. It
// names the capture's epic, as set with forEpic, its task, as set with forTask, and the capture id, id, as its unit.
func (c evidenceCapture) captureGrantRequest(
	ctx context.Context, worktree, id string, item evidence.Item,
) (grants.Request, error) {
	needs := []grants.Need{{Pool: gates.DefaultPool, Count: 1}}
	req, err := gateGrant(
		ctx, grants.KindCapture, c.hostName, c.hostOf(), worktree, "evidence-"+id, item.Capture, needs,
		stepGetenv(c.environ),
	)
	if err != nil {
		return grants.Request{}, err
	}
	req.Epic, req.Ref, req.Task = c.epic, id, c.task
	req.Routes = c.routes
	return req, nil
}

// captureGate returns the gate that runs item's capture in worktree as run id. Its stdout and stderr tails are 1 MiB
// each, and its limit is the item's limit in seconds. Its process run names the capture's epic and its output, the
// evidence capture id; its caller names the revision the capture runs at.
func (c evidenceCapture) captureGate(
	worktree, id string,
	item evidence.Item,
	started func(ctx context.Context, grant, holder string) error,
) gateRun {
	return gateRun{
		Argv:     item.Capture,
		Dir:      worktree,
		Limit:    time.Duration(item.Limit) * time.Second,
		Environ:  c.environ,
		Host:     c.hostOf(),
		Name:     "evidence-" + id,
		StateDir: c.gateStateDir,
		Scope:    c.gateScope,
		Started:  started,
		Tail:     c.tail(),
		Ledger:   gateLedger{ledger: c.ledger, load: c.load, logger: c.logger, now: c.now},
		Live:     c.live,
		Lost:     c.lost,
		Run:      store.ProcessRun{Epic: c.epic, Output: "evidence capture " + id},
	}
}

// captureRunGate returns the gate that runs item's capture in worktree, a worktree of repo at revision, as run id:
// captureGate gives it, with its process run naming revision, and with the Move that moves it to another host at
// revision (see gateMoveOf).
func (c evidenceCapture) captureRunGate(
	repo, revision, worktree, id string,
	item evidence.Item,
	started func(ctx context.Context, grant, holder string) error,
) gateRun {
	gate := c.captureGate(worktree, id, item, started)
	gate.Run.Revision = revision
	gate.work = managedWork{capture: c.row, item: item, invalid: c.invalidRoute}
	gate.Move = gateMoveOf(c.hosts, c.roots, c.hostOf(), item.Capture, repo, revision, c.gateStateDir)
	return gate
}

// end keeps what a gate that ran left from worktree, then clears the gate's holder directory, on every path. result is the
// gate's result, or nil when no gate ran to one; reason is why the capture captured nothing when no gate ran to one. A gate
// that ran past its limit was killed, and one that exited store.EnvironmentExit failed in its environment, whose
// NotCaptured quotes the newest lines of its stderr (store.EnvironmentNotCaptured). A failure to keep what the gate left is
// added to NotCaptured, so the capture is never judged on output it lost. A failure to clean up is logged and changes
// nothing the capture kept, since what it kept is already stored. The worktree itself stays: the captures at its commit
// share it, and Captures.retireWorktree removes it once nothing needs it.
func (c evidenceCapture) end(
	ctx context.Context,
	worktree string,
	item evidence.Item,
	result *gateResult,
	reason string,
) store.EvidenceCapture {
	capture := store.EvidenceCapture{NotCaptured: reason}
	holder := ""
	var keepErr error
	if result != nil {
		holder = result.Holder
		capture.Exit = result.Exit
		capture.TimedOut = result.TimedOut
		capture.Cost = result.Cost
		switch {
		case result.capacityHandoff != "":
			capture.Exit, capture.NotCaptured = -1, result.capacityHandoff
		case result.TimedOut:
			capture.NotCaptured = evidenceCaptureKilled
		case result.Exit == store.EnvironmentExit:
			capture.NotCaptured = store.EnvironmentNotCaptured(result.Stdout, result.Stderr)
		}
		var logErr, stderrErr, artifactErr error
		capture.LogHash, capture.LogBytes, logErr = c.keepLog(result.Stdout)
		capture.StderrHash, capture.StderrBytes, stderrErr = c.keepLog(result.Stderr)
		if result.fleetFiles != nil {
			capture.Artifacts, artifactErr = c.keepFleetFiles(item.Artifacts, result.fleetFiles)
		} else {
			capture.Artifacts, artifactErr = c.keepArtifacts(ctx, worktree, item.Artifacts)
		}
		keepErr = errors.Join(logErr, stderrErr, artifactErr)
	}
	clearErr := gateClear(ctx, c.hostOf(), holder)
	if clearErr != nil {
		c.log().
			WarnContext(ctx, "evidence capture cleanup failed", "worktree", worktree, "holder", holder, "err", clearErr)
	}
	capture.At = time.Now()
	return captureFinished(capture, keepErr)
}

// endAt ends a capture whose gate ran in worktree, the worktree of repo, as end does. When own is set, the worktree is one of its
// own, which only that capture uses, as readopt runs one, so it is removed too. A failure to remove it is added to NotCaptured.
func (c evidenceCapture) endAt(
	ctx context.Context,
	repo, worktree string,
	item evidence.Item,
	result *gateResult,
	reason string,
	own bool,
) store.EvidenceCapture {
	capture := c.end(ctx, worktree, item, result, reason)
	if !own {
		return capture
	}
	return captureFinished(capture, removeStepWorktree(context.WithoutCancel(ctx), c.hostOf(), repo, worktree))
}

// keepLog stores one of the capture's output tails as a log blob and returns its hash and size. An empty tail stores no
// blob.
func (c evidenceCapture) keepLog(tail string) (string, int64, error) {
	if tail == "" {
		return "", 0, nil
	}
	hash, _, err := c.blobs.put([]byte(tail), ".log")
	if err != nil {
		return "", 0, err
	}
	return hash, int64(len(tail)), nil
}

func (c evidenceCapture) keepFleetFiles(paths []string, files map[string][]byte) ([]store.EvidenceArtifact, error) {
	var kept []store.EvidenceArtifact
	for _, path := range paths {
		data, ok := files[path]
		if !ok {
			kept = append(kept, store.EvidenceArtifact{Path: path, State: artifactMissing})
			continue
		}
		artifact, err := c.keepArtifactBytes(path, data)
		if err != nil {
			return nil, err
		}
		kept = append(kept, artifact)
	}
	return kept, nil
}

// keepArtifacts returns what each path left in worktree, in the order paths gives, as keepArtifact keeps each one. The
// worktree is resolved once, so each path can be checked to lie inside it.
func (c evidenceCapture) keepArtifacts(
	ctx context.Context, worktree string, paths []string,
) ([]store.EvidenceArtifact, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	root, err := c.hostOf().EvalSymlinks(ctx, worktree)
	if err != nil {
		return nil, fmt.Errorf("open worktree %s: %w", worktree, err)
	}
	artifacts := make([]store.EvidenceArtifact, 0, len(paths))
	for _, path := range paths {
		artifact, keepErr := c.keepArtifact(ctx, worktree, root, path)
		if keepErr != nil {
			return nil, keepErr
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}

// keepArtifact returns what path left in worktree, whose resolved path is root. A regular file up to the cap is kept as a
// blob, and a larger one is over_cap and not stored. A path that artifactFile refuses is missing, and so is one that is
// swapped for a symbolic link between its stat and its read. The read goes through the host's ReadRooted, so it stays
// inside worktree.
func (c evidenceCapture) keepArtifact(
	ctx context.Context, worktree, root, path string,
) (store.EvidenceArtifact, error) {
	host := c.hostOf()
	info, ok := artifactFile(ctx, host, worktree, root, path)
	if !ok {
		return store.EvidenceArtifact{Path: path, State: artifactMissing}, nil
	}
	// A file over the cap is refused on its size before it is read, so a large one is never held in memory.
	if info.Size() > evidenceCaptureArtifactCap {
		return store.EvidenceArtifact{Path: path, State: artifactOverCap, Size: info.Size()}, nil
	}
	data, err := host.ReadRooted(ctx, worktree, path)
	switch {
	case errors.Is(err, hostexec.ErrNotRegular):
		return store.EvidenceArtifact{Path: path, State: artifactMissing}, nil
	case err != nil:
		return store.EvidenceArtifact{}, fmt.Errorf("read artifact %s: %w", path, err)
	}
	return c.keepArtifactBytes(path, data)
}

func (c evidenceCapture) keepArtifactBytes(path string, data []byte) (store.EvidenceArtifact, error) {
	// The file may have grown since it was stat'ed, so its read is checked against the cap as well.
	if int64(len(data)) > evidenceCaptureArtifactCap {
		return store.EvidenceArtifact{Path: path, State: artifactOverCap, Size: int64(len(data))}, nil
	}
	hash, name, err := c.blobs.put(data, evidenceExt(path))
	if err != nil {
		return store.EvidenceArtifact{}, err
	}
	return store.EvidenceArtifact{Path: path, State: artifactKept, Hash: hash, Blob: name, Size: int64(len(data))}, nil
}

// artifactFile returns the stat of path in worktree and true when path is a regular file inside worktree, whose resolved
// path is under root. A symbolic link at path is not followed, so it is not a regular file. A path that is not local to
// worktree, and one that cannot be stat'ed or resolved, is not a regular file inside it either. A directory on the way to
// path may be a symbolic link out of worktree, which the read would refuse, so the resolved path is checked too.
func artifactFile(ctx context.Context, host hostexec.Host, worktree, root, path string) (fs.FileInfo, bool) {
	if !filepath.IsLocal(path) {
		return nil, false
	}
	full := filepath.Join(worktree, path)
	info, err := host.Lstat(ctx, full)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	resolved, err := host.EvalSymlinks(ctx, full)
	if err != nil || !strings.HasPrefix(resolved, root+string(filepath.Separator)) {
		return nil, false
	}
	return info, true
}

// captureEnsureWorktree readies the capture worktree at path on host, at revision of repo. A sound worktree, one git lists
// whose directory exists, is kept as it is, with the build output its ignored files hold, since captures reuse it. A
// half-made directory, a registration whose directory is gone, or nothing at path is cleared (ClearWorktreeLeftover) and
// added at revision. A path orrery did not make is refused with a *ForeignWorktreeError that names it, and nothing there is
// touched (InspectWorktreePath).
func captureEnsureWorktree(ctx context.Context, host hostexec.Host, repo, revision, path string) error {
	leftover, err := InspectWorktreePath(ctx, host, repo, path)
	if err != nil {
		return err
	}
	if leftover == WorktreeLeftoverSound {
		return nil
	}
	err = ClearWorktreeLeftover(ctx, host, repo, path)
	if err != nil {
		return err
	}
	return addStepWorktree(ctx, host, repo, path, revision)
}

// captureNotStarted is the reason a capture captured nothing because its worktree, grant or gate did not start.
func captureNotStarted(err error) string {
	return "could not start: " + err.Error()
}

// captureNotResumed is the reason a capture a restart took up captured nothing because its command could not be rebuilt:
// the runner it names cannot be read, or the project no longer names it (see Captures.unresumed).
func captureNotResumed(err error) string {
	return "could not resume: " + err.Error()
}

// captureNotFinished is the reason a capture captured nothing because its gate did not finish: what it left could not be
// kept, or its context ended while it ran.
func captureNotFinished(err error) string {
	return "could not finish: " + err.Error()
}

// captureFinished adds to capture's reason that its gate did not finish, when err is not nil. It fails closed: a capture
// with a reason is not captured, so the run records no passing verdict.
func captureFinished(capture store.EvidenceCapture, err error) store.EvidenceCapture {
	if err == nil {
		return capture
	}
	finished := captureNotFinished(err)
	if capture.NotCaptured == "" {
		capture.NotCaptured = finished
	} else {
		capture.NotCaptured += "; " + finished
	}
	return capture
}
