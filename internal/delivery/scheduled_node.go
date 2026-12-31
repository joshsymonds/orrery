package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

const (
	dirMode     = 0o700
	privateMode = 0o600
)

func nodeEvidence(dir string, answer *wire.CommandAnswer) {
	var j job
	if readPrivate(filepath.Join(dir, "request"), &j) == nil && j.Source != nil && j.Attempt != nil {
		answer.Fence = j.Attempt.Placement.GetFence()
		if err := readPrivate(filepath.Join(dir, "launch"), &answer.Acknowledged); err != nil {
			answer.Acknowledged = 0
		}
	}
}

func (j *job) validateStart(ctx context.Context) error {
	a := j.Attempt
	if a.Placement.Boot != bootID() || j.RootID != sourceID(j.Root) ||
		a.Manifest.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		return errors.New("scheduled command reached the wrong incarnation or platform")
	}
	return errors.Join(ctx.Err())
}

func routingID(f *flight) string {
	return fmt.Sprintf("%s/%d", f.Reservation.Request.ID, f.Reservation.Ticket.Fence)
}

// Pin before the first identity check. A reconnect must come back through
// spool reconciliation and current launch permission, never inbox replay.
func (c *Controller) pinTarget(
	ctx context.Context,
	name string,
	target commandTarget,
) (context.Context, context.CancelFunc, error) {
	if name == c.host {
		local, cancel := context.WithCancel(ctx)
		return local, cancel, nil
	}
	remote, ok := target.Host.(interface {
		PinTake(context.Context) (context.Context, context.CancelFunc, error)
	})
	if !ok {
		return nil, nil, errors.New("command host cannot pin connections")
	}
	bound, cancel, err := remote.PinTake(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("pin command host: %w", err)
	}
	return bound, cancel, nil
}

// watchScheduled uses the same transfer lease, node spool and worker as directly placed commands.
func (c *Controller) watchScheduled(
	ctx context.Context,
	dir string,
	o *order,
	f *flight,
	poke <-chan struct{},
	release func(),
) (*receipt, error) {
	r := f.Reservation
	target, err := c.target(r.Host)
	if err != nil {
		return nil, err
	}
	if result, failure := prepareDispatch(dir, o, f); result != nil || failure != nil {
		return result, failure
	}
	a := o.workerAttempt(f)
	j := &job{
		releasePack: release,
		Root:        c.root,
		Repo:        o.Repository,
		Attempt:     a,
		Argv:        o.Argv,
		Source:      &o.Source,
		Outputs:     o.Outputs,
		RootID:      f.Target.Root,
		Closure:     o.Closure,
		Disposable:  true,
	}
	waiting, cancel, err := c.pinTarget(ctx, r.Host, target)
	if err != nil {
		return nil, err
	}
	defer cancel()
	go func() {
		select {
		case <-waiting.Done():
		case <-poke:
			cancel()
		}
	}()
	result, err := c.watchNode(waiting, dir, j, target)
	if err != nil {
		return nil, err
	}
	// A reservation may interrupt transfer before the node was ever
	// offered a start. Keep the pinned request eligible for replacement
	// after cleanup, even if the owner has since released the host.
	if !dispatched(dir) && result.Acknowledged == 0 && exists(dir, "reserved") && !exists(dir, cancelFile) {
		result.Replace = replaceNever
		result.Missing = ""
		result.Limit = "Owner policy changed before dispatch."
	}
	if result.Acknowledged != 0 {
		if failure := c.acknowledgeLaunch(ctx, dir, f, result.Acknowledged); failure != nil {
			return nil, failure
		}
	}
	return result, nil
}

func (o *order) workerAttempt(f *flight) *v1.CommandAttempt {
	r := f.Reservation
	a := &v1.CommandAttempt{
		Execution: o.Request.ID,
		Actor:     o.Actor,
		Agreement: o.Agreement,
		Host:      r.Host,
		Origin:    o.Origin,
		Schedule:  o.Schedule,
		Placement: &v1.ProcessPlacement{Boot: r.Boot, Fence: r.Ticket.Fence, Host: r.Host},
		Deadline:  r.LaunchedAt.Add(o.Request.Limit).UnixMilli(),
		Manifest: &v1.InputManifest{
			Revision:       o.Source.Revision,
			Tree:           o.Source.Tree,
			Environment:    o.Environment,
			Platform:       o.Request.Platform,
			Directory:      ".",
			TimeoutSeconds: int64(o.Request.Limit / time.Second),
		},
	}
	if o.StartBy != 0 {
		a.Guard = &v1.CommandGuard{StartBy: o.StartBy}
	}
	return a
}

func (f *flight) matchesOrder(o *order) bool {
	r := f.Reservation
	return f.Target.Host == r.Host && f.Target.Boot == r.Boot && f.Target.Platform == o.Request.Platform &&
		r.Ticket.Request == o.Request.ID &&
		r.Request.ID == o.Request.ID &&
		r.Ticket.Fence > 0
}

func prepareDispatch(dir string, o *order, f *flight) (*receipt, error) {
	r := f.Reservation
	if !f.matchesOrder(o) {
		return nil, fleet.ErrFenced
	}
	if f.Launch != "" || !r.StartedAt.IsZero() {
		if err := markOnce(dir, "dispatch"); err != nil {
			return nil, err
		}
	}
	if !exists(dir, "staged") && !dispatched(dir) && o.Source.Pack == "" {
		return lostReceipt("missing pinned source pack"), nil
	}
	return nil, nil //nolint:nilnil // ready to watch
}

func (c *Controller) checkScheduledGrant(host string, p *profile) error {
	if p == nil || p.Public == nil || legacyProject(c.placementProject(p.Public)) {
		return transport.ErrDenied
	}
	if p.Public.CheckoutId != "" {
		c.sourceMu.Lock()
		defer c.sourceMu.Unlock()
		if !c.currentBindings(p.Public) || !c.standaloneAllowed(p.Public) {
			return errors.New("project configuration changed; submit a new command")
		}
	}
	if len(p.Files)+len(p.Values) == 0 {
		_, err := c.policyOf(sourceKey(p.Public))
		return err
	}
	grant, err := (grants{c}).host(p.Source, host)
	if err != nil || !grant.Bindings || !p.allows(host) || !c.currentBindings(p.Public) {
		return errors.New("private bindings not granted for scheduled host")
	}
	return nil
}

// Share a controller window before the ledger starts the worker clock.
// A larger pack can still travel, alone. Do not queue a small independent
// write behind a waiter that needs more space than is currently free.
const packWindow = 64 * mebibyte

var packWrites = struct { //nolint:gochecknoglobals // one outbound window across all Designs
	sync.Mutex
	hosts   map[string]bool
	used    int64
	changed chan struct{}
}{hosts: make(map[string]bool)}

func beginPackWrite(ctx context.Context, host string, size int64, poke <-chan struct{}) (func(), error) {
	weight := min(max(size, 1), packWindow)
	w := &packWrites
	for {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err)
		}
		w.Lock()
		if !w.hosts[host] && weight <= packWindow-w.used {
			w.hosts[host] = true
			w.used += weight
			w.Unlock()
			return sync.OnceFunc(func() {
				w.Lock()
				defer w.Unlock()
				delete(w.hosts, host)
				w.used -= weight
				if w.changed != nil {
					close(w.changed)
					w.changed = nil
				}
			}), nil
		}
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		wait := w.changed
		w.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err())
		case <-poke:
			return nil, nil //nolint:nilnil // the driver must re-read this reservation
		}
	}
}

func readPack(dir string, src *transport.Source) ([]byte, error) {
	file, err := os.OpenInRoot(dir, packFile)
	if err != nil {
		return nil, fmt.Errorf("open source pack: %w", err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || src.Size <= 0 || st.Size() != src.Size {
		return nil, transport.ErrInvalid
	}
	data := make([]byte, src.Size)
	if _, err = io.ReadFull(file, data); err != nil || digestBytes(data) != src.Pack {
		return nil, transport.ErrInvalid
	}
	return data, nil
}

func (c *Controller) transferSnapshot(ctx context.Context, j *job, target commandTarget, work string) error {
	j.Dir = filepath.Join(work, "checkout")
	j.Repo = j.Dir
	// A resumed caller without an existing reservation must still account
	// for the buffer. Normal dispatch already reserved it before the grant.
	if j.releasePack == nil {
		release, err := beginPackWrite(ctx, j.Attempt.Host, j.Source.Size, nil)
		if err != nil {
			return err
		}
		defer release()
	} else {
		defer j.releasePack()
	}
	data, err := readPack(c.spool(j.Attempt), j.Source)
	if err != nil {
		return err
	}
	root := filepath.Join(work, "../../..")
	if work != filepath.Join(root, "commands", j.Attempt.Execution, "work") {
		return transport.ErrTarget
	}
	if failure := c.verifyTransferTarget(ctx, j, target, root); failure != nil {
		return failure
	}
	if failure := c.transferPermission(ctx, j); failure != nil {
		return failure
	}
	start := time.Now()
	if err = target.MkdirAll(ctx, work, dirMode); err != nil {
		return fmt.Errorf("prepare source transfer: %w", err)
	}
	// Creating the remote directory may itself have waited on the node.
	err = c.withTransfer(ctx, j, func() error {
		return errors.Join(target.WriteFile(ctx, filepath.Join(work, packFile), data, privateMode))
	})
	if err != nil {
		return fmt.Errorf("transfer source pack: %w", err)
	}
	c.rate(ctx, j.Attempt.Host, j.Source.Size, time.Since(start))
	return nil
}

func (c *Controller) acknowledgeLaunch(ctx context.Context, dir string, f *flight, at int64) error {
	if f.Launch != "" {
		return nil
	}
	r, err := c.ledger.Acknowledge(ctx, f.Reservation.Ticket, time.UnixMilli(at))
	if err != nil {
		return fmt.Errorf("acknowledge worker: %w", err)
	}
	f.Launch = routingID(f)
	return c.track(dir, f, r)
}

func (f *flight) matchesJob(j *job) bool {
	a := j.Attempt
	return f.Reservation.Ticket.Fence == a.Placement.Fence && f.Reservation.Ticket.Request == a.Execution &&
		f.Target.Root == j.RootID &&
		f.Target.Boot == a.Placement.Boot &&
		f.Target.Host == a.Host
}

// Each probe may start work. After acknowledgment only follow the accepted execution.
func (c *Controller) followScheduled(ctx context.Context, dir string, j *job, target commandTarget) (*receipt, error) {
	f, err := readRecord[flight](dir, flightFile)
	if err != nil {
		return nil, err
	}
	a := j.Attempt
	if !f.matchesJob(j) {
		return nil, fleet.ErrFenced
	}
	for {
		if result, failure := c.beforeProbe(ctx, dir, a, target, f); result != nil || failure != nil {
			return result, failure
		}
		result, failure := c.sendScheduled(ctx, dir, a, target, f)
		if result != nil || failure != nil {
			return result, failure
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err())
		case <-time.After(refresh):
		}
	}
}

// Only a probe can initiate a new launch. Commit the ticket after the
// dispatch marker, immediately before the RPC, so an intervening reservation
// can still prevent the send. Never delay a stop or a wait on a policy edit.
func (c *Controller) sendScheduled(
	ctx context.Context,
	dir string,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
) (*receipt, error) {
	op := probeCommand
	switch {
	case exists(dir, cancelFile):
		op = cancelCommand
	case f.Launch != "":
		op = waitCommand
	default:
		if !c.machineCurrent(ctx, f.Target.Host, f.Target) {
			return c.withdrawDispatch(ctx, dir, a, target, f, fleet.ErrFenced)
		}
		if err := c.beginScheduledProbe(ctx, f.Reservation, a.Manifest.Environment); err != nil {
			return c.withdrawDispatch(ctx, dir, a, target, f, err)
		}
	}
	answer, err := target.send(ctx, f.control(op))
	if err != nil {
		return nil, fmt.Errorf("observe scheduled command: %w", err)
	}
	return c.observeScheduled(ctx, dir, f, a, answer)
}

// Serialize the launch decision with source publication. The fleet's trust
// snapshot can still reflect both private consents after either was revoked.
func (c *Controller) beginScheduledProbe(ctx context.Context, r fleet.Reservation, environment string) error {
	key := policyKey(r.Request)
	switch {
	case strings.HasPrefix(key, "git-"):
		c.sourceMu.Lock()
		defer c.sourceMu.Unlock()
		if err := c.hostToolsCurrent(key); err != nil {
			return err
		}
	case strings.HasPrefix(key, projectPrefix):
		c.sourceMu.Lock()
		defer c.sourceMu.Unlock()
		p, err := c.approvedProfile(environment)
		if err != nil || p.Source != key || !c.currentBindings(p.Public) || !c.standaloneAllowed(p.Public) {
			return transport.ErrDenied
		}
	case len(r.Request.Trust) > 0:
		// Read the immutable inputs before locking, then verify their
		// version and the current scheduling grant through BeginProbe.
		p, err := c.approvedProfile(environment)
		if err != nil || p.Source != key || len(p.Values)+len(p.Files) == 0 {
			return transport.ErrDenied
		}
		c.sourceMu.Lock()
		defer c.sourceMu.Unlock()
		if failure := c.checkScheduledGrant(r.Host, p); failure != nil {
			return failure
		}
	}
	return errors.Join(c.ledger.BeginProbe(ctx, r.Ticket))
}

// An interrupted dispatch might have reached the worker. Read its durable
// acknowledgment without starting anything, then recheck any unaccepted start.
func (c *Controller) beforeProbe(
	ctx context.Context,
	dir string,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
) (*receipt, error) {
	answer, err := c.scheduledSpool(ctx, target, f)
	if err != nil {
		return nil, err
	}
	if !answer.Staged {
		return lostReceipt("Lost staged command. Inspect possible effects."), nil
	}
	if answer.Acknowledged > 0 {
		return c.observeScheduled(ctx, dir, f, a, answer)
	}
	if exists(dir, cancelFile) {
		return nil, nil //nolint:nilnil // cancellation cannot start work
	}
	if f.Launch != "" || !f.Reservation.StartedAt.IsZero() {
		return lostReceipt("Lost worker acknowledgment. Inspect possible effects."), nil
	}
	// A lost cancel reply leaves the withdrawal in force even if the owner
	// has released the host. Finish it without offering another start.
	reason, err := readRecord[string](dir, f.withdrawalFile())
	if err == nil {
		return c.finishWithdrawal(ctx, dir, a, target, f, *reason, true)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return c.authorizeProbe(ctx, dir, a, target, f)
}

func (c *Controller) authorizeProbe(
	ctx context.Context,
	dir string,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
) (*receipt, error) {
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		return nil, err
	}
	permissionErr := c.verifyTarget(ctx, target, f.Target, "", true)
	if permissionErr == nil {
		permissionErr = c.launchPermission(ctx, f, o)
	}
	// A member of a joint Release may revoke its mandate during either
	// remote call. Read demand after both, before committing the probe.
	wanted, err := c.wanted(ctx, o)
	if err != nil {
		return nil, err
	}
	if !wanted {
		return c.holdDispatch(ctx, dir, o, a, target, f)
	}
	if permissionErr != nil {
		return c.withdrawDispatch(ctx, dir, a, target, f, permissionErr)
	}
	err = c.ledger.CheckStart(ctx, f.Reservation.Ticket)
	if err != nil {
		return c.withdrawDispatch(ctx, dir, a, target, f, err)
	}
	return nil, markOnce(dir, "dispatch")
}

// A paused Design may resume. An active Design whose delivery authority
// has lapsed must release the staged command, even before lane reconciliation.
func (c *Controller) holdDispatch(
	ctx context.Context,
	dir string,
	o *order,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
) (*receipt, error) {
	if deliveryAttempt(a) {
		s, err := c.snapshot(ctx, o.Design)
		if err != nil {
			return nil, err
		}
		if s.Execution == active {
			return c.withdrawDispatch(ctx, dir, a, target, f, errors.New("delivery authority withdrawn"))
		}
	}
	return nil, errors.New("waiting for an active request")
}

func (c *Controller) withdrawDispatch(
	ctx context.Context,
	dir string,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
	cause error,
) (*receipt, error) {
	answer, failure := c.scheduledSpool(ctx, target, f)
	if failure != nil {
		return nil, failure
	}
	// Permission governs new starts. A prior probe may have reached the
	// worker while we were refreshing it. Follow that launch normally.
	if answer.Acknowledged > 0 {
		return c.observeScheduled(ctx, dir, f, a, answer)
	}
	var refusal *fleet.IneligibleError
	reserved := errors.As(cause, &refusal) && slices.ContainsFunc(refusal.Reasons, func(r fleet.Reason) bool {
		return r.Code == fleet.ReasonReserved || r.Code == fleet.ReasonProject
	})
	if reserved {
		if err := persist(filepath.Join(dir, f.withdrawalFile()), cause.Error()); err != nil {
			return nil, err
		}
	}
	return c.finishWithdrawal(ctx, dir, a, target, f, cause.Error(), reserved)
}

func (f *flight) withdrawalFile() string {
	return fmt.Sprintf("reserved-withdrawal-%d", f.Reservation.Ticket.Fence)
}

func (c *Controller) finishWithdrawal(
	ctx context.Context,
	dir string,
	a *v1.CommandAttempt,
	target commandTarget,
	f *flight,
	reason string,
	reserved bool,
) (*receipt, error) {
	// Older nodes reject this operation. Keep the outcome pending until
	// the node can fence an unstarted job or report its launch.
	stopped, failure := target.send(ctx, f.control(withdrawCommand))
	if failure != nil {
		return nil, fmt.Errorf("withdraw dispatch: %w", failure)
	}
	result, failure := c.observeScheduled(ctx, dir, f, a, stopped)
	if result != nil && stopped.Acknowledged == 0 && stopped.Fence == f.Reservation.Ticket.Fence {
		result.Limit = reason
		if reserved && !exists(dir, cancelFile) {
			result.Replace = replaceNever
		}
	}
	if result == nil && failure == nil && stopped.Acknowledged == 0 {
		return nil, errors.New("waiting for withdrawn dispatch")
	}
	return result, failure
}

func (c *Controller) scheduledSpool(ctx context.Context, target commandTarget, f *flight) (*wire.CommandAnswer, error) {
	if err := c.verifyTarget(ctx, target, f.Target, "", false); err != nil {
		return nil, err
	}
	answer, err := target.send(ctx, &wire.CommandWork{Operation: reserveCommand, Execution: f.Reservation.Request.ID})
	if err != nil {
		return nil, fmt.Errorf("reconcile dispatch: %w", err)
	}
	if answer.Staged && answer.Fence != f.Reservation.Ticket.Fence || answer.Acknowledged < 0 ||
		!answer.Staged && (answer.Fence != 0 || answer.Acknowledged != 0) {
		return nil, fleet.ErrFenced
	}
	return answer, nil
}

func (c *Controller) launchPermission(ctx context.Context, f *flight, o *order) error {
	if failure := c.observeHost(ctx, f.Target.Host); failure != nil {
		return failure
	}
	q, err := c.dispatchRequest(ctx, f.Reservation)
	if err != nil {
		return err
	}
	p, err := c.approvedProfile(o.Environment)
	if err != nil || p.Source != policyKey(q) || q.Project != c.placementProject(p.Public) || !c.currentProject(o) {
		return transport.ErrDenied
	}
	if failure := c.checkScheduledGrant(f.Target.Host, p); failure != nil {
		return failure
	}
	policy, err := c.policyOf(p.Source)
	if err != nil {
		return err
	}
	if err = c.ledger.SetBudget(ctx, q.Budget, policy.GetBudgetMicros()); err != nil {
		return fmt.Errorf("refresh budget: %w", err)
	}
	return nil
}

func (c *Controller) cleanupScheduled(ctx context.Context, f *flight, stop bool) error {
	target, err := c.target(f.Target.Host)
	if err != nil {
		return err
	}
	ctx, cancel, err := c.pinTarget(ctx, f.Target.Host, target)
	if err != nil {
		return err
	}
	defer cancel()
	dir := c.flightDir(f.Reservation.Request.ID)
	if stop || exists(dir, "staged") || exists(dir, "dispatch") {
		if _, err = c.scheduledSpool(ctx, target, f); err != nil {
			return err
		}
	}
	if stop {
		answer, sendErr := target.send(ctx, f.control(cancelCommand))
		if sendErr != nil {
			return fmt.Errorf("stop interrupted command: %w", sendErr)
		}
		if failure := c.reconcileStop(ctx, f, answer); failure != nil {
			return failure
		}
	}
	if failure := c.verifyTarget(ctx, target, f.Target, "", false); failure != nil {
		return failure
	}
	_, err = target.send(ctx, f.control(cleanCommand))
	return errors.Join(err)
}

func (c *Controller) observeScheduled(
	ctx context.Context,
	dir string,
	f *flight,
	a *v1.CommandAttempt,
	answer *wire.CommandAnswer,
) (*receipt, error) {
	if answer.Fence != a.Placement.Fence {
		if answer.Fence == 0 {
			return lostReceipt("Lost staged command. Inspect possible effects."), nil
		}
		return nil, fleet.ErrFenced
	}
	if err := validateAnswer(a, answer); err != nil {
		return nil, err
	}
	if answer.Acknowledged > 0 {
		if err := c.acknowledgeLaunch(ctx, dir, f, answer.Acknowledged); err != nil {
			return nil, err
		}
	}
	if data := answer.Receipt; data != nil {
		return decodeReceipt(data, a.Execution)
	}
	return nil, nil //nolint:nilnil // still running
}

func (c *Controller) reconcileStop(ctx context.Context, f *flight, answer *wire.CommandAnswer) error {
	t := f.Reservation.Ticket
	if answer.Fence != 0 && answer.Fence != t.Fence {
		return fleet.ErrFenced
	}
	if answer.Fence != 0 {
		if err := validateAnswer(f.control(cancelCommand).Request.Attempt, answer); err != nil {
			return err
		}
	}
	if answer.Fence != 0 && answer.Receipt == nil {
		return errors.New("command still stopping")
	}
	if f.Reservation.Phase != fleet.Interrupted || f.Launch != "" {
		return nil
	}
	if answer.Acknowledged > 0 {
		r, err := c.ledger.Acknowledge(ctx, t, time.UnixMilli(answer.Acknowledged))
		if err != nil {
			return fmt.Errorf("reconcile start: %w", err)
		}
		f.Reservation, f.Launch = r, routingID(f)
	} else if answer.Fence == t.Fence || !exists(c.flightDir(t.Request), "dispatch") {
		return errors.Join(c.ledger.ConfirmUnstarted(ctx, t))
	}
	return nil
}

func (c *Controller) currentBindings(env *v1.ProjectEnvironment) bool {
	var current v1.ProjectEnvironment
	return readPrivate(profilePath(c.root, sourceKey(env)), &current) == nil && current.Version == env.Version
}

// A lost staging marker cannot undo a possible launch.
func dispatched(dir string) bool {
	return exists(dir, "dispatch") || exists(dir, receiptFile)
}

func (r *receipt) matchesPlacement(p *v1.ProcessPlacement) bool {
	return r.Fence > 0 && r.Fence == p.GetFence() && r.Boot != "" && r.Boot == p.GetBoot() &&
		r.Acknowledged >= 0 && (r.Acknowledged > 0 || r.Result.ExitCode == capture.NoExit)
}

// Validate the worker's own record before the node attaches evidence to
// synthetic lost responses. An unfenced stored exit must never inherit a fence.
func validWorkerReceipt(dir string, r *receipt) bool {
	var j job
	if err := readPrivate(filepath.Join(dir, "request"), &j); err != nil {
		return errors.Is(err, os.ErrNotExist) && r.Fence == 0 && !exists(dir, "launch")
	}
	if j.Source == nil && j.Attempt.GetSchedule() == nil {
		return true
	}
	if j.Attempt.GetExecution() != r.Execution || !r.matchesPlacement(j.Attempt.GetPlacement()) {
		return false
	}
	var at int64
	err := readPrivate(filepath.Join(dir, "launch"), &at)
	if errors.Is(err, os.ErrNotExist) {
		return r.Acknowledged == 0
	}
	return err == nil && at > 0 && at == r.Acknowledged
}

// Verify the connection we will actually use. A reboot can still answer for
// the previous boot's spool, but cannot receive its inputs or start its work.
func (c *Controller) verifyTarget(
	ctx context.Context,
	target commandTarget,
	want transport.Target,
	root string,
	start bool,
) error {
	member, err := c.member(ctx, want.Host)
	if err != nil {
		return err
	}
	if want.Root == "" || want.Root != member.Target.Root || want.Platform != member.Target.Platform {
		return transport.ErrTarget
	}
	boot, err := target.identity(ctx, want, root)
	if err != nil {
		return err
	}
	return c.verifyStart(ctx, member, want, boot, start)
}

func (target commandTarget) identity(ctx context.Context, want transport.Target, root string) (string, error) {
	contact, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	answer, err := target.send(
		contact,
		&wire.CommandWork{Operation: sampleCommand, Execution: rand.Text(), Directory: identityOnly},
	)
	if err != nil {
		return "", fmt.Errorf("verify command target: %w", err)
	}
	s := answer.GetSample()
	if want.Root == "" || s.GetRoot() != want.Root || s.Platform != want.Platform ||
		s.Boot == "" || root != "" && answer.Root != root {
		return "", transport.ErrTarget
	}
	return s.Boot, nil
}

func (c *Controller) verifyStart(
	ctx context.Context,
	member enrolled,
	want transport.Target,
	boot string,
	start bool,
) error {
	if start && member.Rule != "" && !c.machineCurrent(ctx, want.Host, want) {
		return fleet.ErrFenced
	}
	if start && (boot != want.Boot || !member.Target.Expires.IsZero() && !c.now().Before(member.Target.Expires)) {
		return fleet.ErrFenced
	}
	return nil
}

func (j *job) scheduledTarget() transport.Target {
	a := j.Attempt
	return transport.Target{Host: a.Host, Root: j.RootID, Boot: a.Placement.Boot, Platform: a.Manifest.Platform}
}

func (c *Controller) verifyTransferTarget(ctx context.Context, j *job, target commandTarget, root string) error {
	if root == "" || !filepath.IsAbs(root) {
		return transport.ErrTarget
	}
	return c.verifyTarget(ctx, target, j.scheduledTarget(), root, true)
}

func (c *Controller) transferPermission(ctx context.Context, j *job) error {
	if failure := c.checkScheduledGrant(j.Attempt.Host, j.Profile); failure != nil {
		return failure
	}
	err := c.ledger.CheckTransfer(ctx, j.Attempt.Host, c.placementProject(j.Profile.Public))
	if err != nil {
		return c.transferDecision(j, err)
	}
	return c.checkScheduledGrant(j.Attempt.Host, j.Profile)
}

func (c *Controller) transferDecision(j *job, err error) error {
	if errors.Is(err, fleet.ErrFenced) {
		return errors.Join(err, markOnce(c.spool(j.Attempt), "reserved"))
	}
	return errors.Join(err)
}

func (j *job) transferTicket() fleet.Ticket {
	return fleet.Ticket{Request: j.Attempt.Execution, Fence: j.Attempt.Placement.GetFence()}
}

// The spool lock serializes sends for a ticket. Commit a separate hold for
// each send so an edit between the pack and staging can still stop staging.
func (c *Controller) withTransfer(ctx context.Context, j *job, send func() error) (err error) {
	if j.Source == nil {
		return send()
	}
	if failure := c.checkScheduledGrant(j.Attempt.Host, j.Profile); failure != nil {
		return failure
	}
	ticket := j.transferTicket()
	// Even a failed commit may have reached storage. Release the hold on
	// cancellation, lost replies and failed final source checks alike.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), contactLimit)
		defer cancel()
		err = errors.Join(err, c.ledger.EndTransfer(cleanup, ticket))
	}()
	err = c.ledger.BeginTransfer(ctx, ticket, j.Attempt.Host, c.placementProject(j.Profile.Public))
	if err != nil {
		return c.transferDecision(j, err)
	}
	// Both directory creation and the ledger commit may have blocked.
	if !c.machineCurrent(ctx, j.Attempt.Host, j.scheduledTarget()) {
		return c.transferDecision(j, fleet.ErrFenced)
	}
	if failure := c.checkScheduledGrant(j.Attempt.Host, j.Profile); failure != nil {
		return failure
	}
	return send()
}

func validateAnswer(a *v1.CommandAttempt, answer *wire.CommandAnswer) error {
	if answer.Acknowledged < 0 {
		return fleet.ErrFenced
	}
	if data := answer.Receipt; data != nil {
		if data.Execution != a.Execution || data.Fence != a.Placement.Fence || data.Boot != a.Placement.Boot ||
			data.Acknowledged != answer.Acknowledged ||
			data.GetResult() == nil ||
			data.Acknowledged == 0 && data.Result.ExitCode != capture.NoExit {
			return fleet.ErrFenced
		}
	}
	return nil
}
