package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/reuse"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

const (
	ranHere   = "ran"
	joinedRun = "joined"
	reusedRun = "hit"

	// mostRuns bounds the physical runs one request may cause without another decision.
	mostRuns       = 3
	defaultSeconds = 3600
	cleanupTime    = time.Minute

	neverDispatched = "withdrawn before dispatch"
)

// newOrder pins the inputs of a request in a new private directory, before the Design or the ledger names it.
func (c *Controller) newOrder(
	s *state, a *v1.CommandAttempt, host string, argv []string, source func(pack string) (transport.Source, error),
) error {
	a.Execution = rand.Text()
	dir := c.spool(a)
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("prepare command spool: %w", err)
	}
	src, err := source(filepath.Join(dir, packFile))
	if err != nil {
		return errors.Join(err, drop(dir, packFile))
	}
	o := &order{Design: s.id, Attempt: a.Id, Repository: s.agreement().Repository, Argv: argv, Source: src}
	if host != "" {
		o.Request.Hosts = []string{host}
	}
	return c.writeOrder(s, a, o)
}

// writeOrder derives the ledger's request from the schedule, so a replay always asks for the same thing.
func (c *Controller) writeOrder(s *state, a *v1.CommandAttempt, o *order) error {
	n := a.Schedule
	seconds := n.Seconds
	if seconds == 0 {
		seconds = a.Manifest.TimeoutSeconds
	}
	if seconds == 0 {
		seconds = defaultSeconds
	}
	a.Manifest.TimeoutSeconds = seconds
	// Peak and runtime samples were keyed by approved worktree before
	// placement began grouping linked checkouts into one Git project.
	source := sourceKey(s.Environment)
	o.Environment = a.Manifest.Environment
	o.Repeatable = n.Repeatable
	o.Schedule = n
	o.Origin = a.Origin
	if a.Origin == workspaceCapture && !n.Reuse {
		o.Actor, o.Agreement = a.Actor, a.Agreement
	}
	o.StartBy = a.GetGuard().GetStartBy()
	if i := s.invocation(a.Actor); i != nil && i.Host != "" && i.Host != c.host && a.Origin == workspaceCapture {
		o.Remote = true
	}
	platform := n.Platform
	if platform == "" {
		platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	o.Request = fleet.Request{
		Hosts:   o.Request.Hosts,
		ID:      a.Execution,
		Design:  s.id,
		Project: c.placementProject(s.Environment),
		Title:   s.id + "/" + a.Id,
		Workload: digestOf(
			[]any{
				source,
				o.Argv,
				o.Source.Tree,
				o.Source.Comparison,
				o.Environment,
				platform,
				n.Cpus,
				n.MemoryMib,
				n.StorageMib,
				n.Devices,
				n.Quiet,
				n.External,
				n.Capabilities,
				n.Isolation,
				seconds,
			},
		),
		Platform:      platform,
		Capabilities:  n.Capabilities,
		Isolation:     n.Isolation,
		MaxMicros:     n.MaxMicros,
		Need:          resources(n.Cpus, n.MemoryMib, n.StorageMib, n.Devices),
		Quiet:         n.Quiet,
		Limit:         time.Duration(seconds) * time.Second,
		Cleanup:       cleanupTime,
		Priority:      int(n.Priority),
		Submitted:     time.UnixMilli(a.Submitted).UTC(),
		Budget:        budgetOf(source, s.id),
		NonRepeatable: !n.Repeatable,
	}
	// Session plan IDs are opaque spool keys. Name the caller's operation
	// in Scheduler explanations without exposing arbitrary paths or argv.
	if plan := s.sessionPlan; plan != nil && validID(plan.Request.OperationId) {
		o.Request.Title = plan.Request.OperationId
	}
	if n.Deadline > 0 {
		o.Request.Deadline = time.UnixMilli(n.Deadline).UTC()
	}
	return persist(filepath.Join(c.spool(a), orderFile), o)
}

// Funding belongs to the approved source and its Design. All ordinary
// operations on the same source draw on one account.
func budgetOf(source, design string) string {
	if isPlan(design) {
		design = "@sessions"
	}
	return source + "/" + design
}

// Existing ledger records use the source key as the budget prefix. Unlike
// the project, this identity is specific to the approved worktree.
func policyKey(q fleet.Request) string {
	key, _, _ := strings.Cut(q.Budget, "/")
	return key
}

func preparePack(ctx context.Context, dir string, o *order) error {
	// Count the actual immutable bytes before admission. A retry after
	// retention can recreate a committed pack, but never lost edits.
	if o.Source.Pack == "" {
		if len(o.Source.Edits) > 0 {
			return transport.ErrInvalid
		}
		if failure := drop(dir, packFile); failure != nil {
			return failure
		}
		src, failure := transport.Commit(
			ctx,
			o.Repository,
			o.Source.Revision,
			o.Source.Comparison,
			filepath.Join(dir, packFile),
		)
		if failure != nil || src.Tree != o.Source.Tree {
			return errors.Join(transport.ErrInvalid, failure)
		}
		src.Excluded = o.Source.Excluded
		o.Source = src
	}
	// The incoming pack coexists with the indexed copy during setup.
	o.Request.SetupStorage = o.Source.Size + o.Source.Size
	return nil
}

// prepareOrder completes an order with what the current approval says. It fails with what the owner has to change.
func (c *Controller) prepareOrder(ctx context.Context, dir string, o *order) error {
	p, err := c.approvedProfile(o.Environment)
	if err != nil {
		return err
	}
	o.Activation = p.activation()
	policy, err := c.policyOf(policyKey(o.Request))
	if err != nil {
		return err
	}
	o.Outputs = outputsOf(policy, o.Argv)
	o.Request.Trust = nil
	if len(p.Values)+len(p.Files) > 0 {
		o.Request.Trust = []string{bindingTrust(p.Source)}
	}
	if len(o.Request.Inputs) == 0 && o.Source.Pack == "" && o.Schedule.GetReuse() {
		if subscribeErr := c.subscribeExisting(ctx, dir, o); subscribeErr != nil {
			return subscribeErr
		}
	}
	if len(o.Request.Inputs) == 0 && !exists(dir, claimFile) {
		if packErr := preparePack(ctx, dir, o); packErr != nil {
			return packErr
		}
		// The ledger refuses a request that changes, so what is known now stays.
		if o.Request.Inputs, err = c.transferInputs(ctx, o); err != nil {
			return err
		}
	}
	return persist(filepath.Join(dir, orderFile), o)
}

// A local committed tree is already pinned. Subscribe before packing,
// but never expose a new run to joiners until its inputs are durable.
func (c *Controller) subscribeExisting(ctx context.Context, dir string, o *order) error {
	store := c.results()
	if store == nil || exists(dir, privateFileMark) || exists(dir, claimFile) {
		return nil
	}
	asked, err := c.question(ctx, dir, o.consumer(), o)
	if err != nil {
		return err
	}
	d, err := store.ClaimExisting(ctx, *asked)
	if errors.Is(err, reuse.ErrCapacity) || errors.Is(err, reuse.ErrDamaged) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for shared execution: %w", err)
	}
	if d.Attempt == "" {
		return nil
	}
	return persist(filepath.Join(dir, claimFile), d)
}

// moved lists what a host needs for a request and may not have. The size of a closure is not known, so it only decides
// between hosts that are equal in time.
func (c *Controller) transferInputs(ctx context.Context, o *order) ([]fleet.Input, error) {
	r, _, err := c.roster(ctx)
	if err != nil {
		return nil, err
	}
	inputs := []fleet.Input{{Digest: "git:" + o.Source.Tree, Bytes: o.Source.Size}}
	if closure := r.Closures[closureKey(o.Activation, o.Request.Platform)]; closure != "" {
		inputs = append(inputs, fleet.Input{Digest: closure, Bytes: 1})
	}
	return inputs, nil
}

// place moves one request as far as the ledger, the host and the owner's grants allow, and saves what changed.
func (c *Controller) placeCapture(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	before, version := proto.CloneOf(a), s.version
	if a.Placement == nil {
		a.Placement = &v1.ProcessPlacement{}
	}
	err := c.advancePlacement(ctx, s, a)
	if impossible(err) {
		if s.version == version {
			placement := a.Placement
			proto.Reset(a)
			proto.Merge(a, before)
			if a.Placement == nil {
				a.Placement = placement
			}
		}
		a.Placement.Reason, a.Placement.NextWake = capture.Sanitize(err.Error()).Text, 0
		assess(a.Status, waiting, a.Placement.Reason, a.Id, c.now().UnixMilli())
		err = nil
	}
	if err != nil {
		return err
	}
	if s.version == version && !proto.Equal(before, a) {
		c.updateBatches(s)
		return c.savePlacement(ctx, s)
	}
	return nil
}

// impossible reports a request that no repetition will get accepted. It waits for its owner to change or stop it, and
// holds up no other.
func impossible(err error) bool {
	for _, final := range []error{fleet.ErrInvalid, fleet.ErrConflict, reuse.ErrInvalid, reuse.ErrConflict} {
		if errors.Is(err, final) {
			return true
		}
	}
	return false
}

func (c *Controller) advancePlacement(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if a.Ended != 0 {
		c.showFlight(a)
		return c.acknowledgeResult(ctx, s, a)
	}
	dir := c.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		return c.record(
			ctx,
			s,
			a,
			lostReceipt("The private record of this request is missing. Verify effects before retrying."),
		)
	}
	if a.Cancel != "" {
		return c.withdrawPlaced(ctx, s, a, o)
	}
	if a.Started == 0 && !exists(dir, receiptFile) {
		held, failure := c.seekRun(ctx, s, a, o)
		if errors.Is(failure, reuse.ErrDetached) {
			// The request gave up its claim, and the controller ended before the Design could say so.
			return c.runPrivately(ctx, s, a, o)
		}
		if held || failure != nil {
			return failure
		}
	}
	c.showFlight(a)
	if exists(c.sourceDir(a), receiptFile) || a.Placement.Outcome == reusedRun {
		return c.deliverPlaced(ctx, s, a, o)
	}
	return nil
}

// seekRun asks for a start, or for none while the request must wait. A run that has started by now goes on, whatever has
// changed since it was asked for. It reports a request that has something else to wait for.
func (c *Controller) seekRun(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) (bool, error) {
	// The Design can be behind a request that has given up its claim.
	left := exists(c.spool(a), leftMark)
	var r *fleet.Reservation
	var err error
	if !left {
		if r, err = c.startedRun(ctx, c.runOf(a)); err != nil {
			return false, err
		}
	}
	if r == nil {
		reason, failure := c.holdReason(ctx, s, o)
		switch {
		case failure != nil:
			return false, failure
		case reason == "" && o.Environment == a.Manifest.Environment && left:
			return true, c.runPrivately(ctx, s, a, o)
		case reason == "" && o.Environment == a.Manifest.Environment:
			err = c.requestRun(ctx, s, a, o)
			return a.Execution != o.Request.ID, err
		case s.Execution == active && o.Environment != a.Manifest.Environment:
			r, err = c.rebindOrder(ctx, s, a, o)
		default:
			r, err = c.hold(ctx, s, a, reason)
		}
		if r == nil || err != nil {
			return true, err
		}
	}
	return false, c.adopt(ctx, s, a, o, r)
}

// adopt shows a start that the Design has not recorded yet.
func (c *Controller) adopt(ctx context.Context, s *state, a *v1.CommandAttempt, o *order, r *fleet.Reservation) error {
	if a.Placement.Outcome == "" && a.Cancel != "" && r.Request.ID == a.Execution {
		// A cancelled request has given up its claim, so the store no longer answers.
		a.Placement.Outcome = ranHere
	}
	if a.Placement.Outcome == "" {
		if err := c.chooseService(ctx, s, a, o); err != nil {
			return err
		}
	}
	a.Started, a.Host, a.Manifest.Environment = r.LaunchedAt.UnixMilli(), r.Host, o.Environment
	// LaunchFor can commit before track updates the flight file. A Shipper
	// must see the matching ticket as soon as it sees the adopted host.
	showTicket(a.Placement, r)
	assess(a.Status, running, "starting on "+r.Host, a.Execution, c.now().UnixMilli())
	return nil
}

// startedRun returns a run that the ledger has allowed to start, whether or not it has ended.
func (c *Controller) startedRun(ctx context.Context, execution string) (*fleet.Reservation, error) {
	r, ok, err := c.ledger.Lookup(ctx, execution)
	if err != nil {
		return nil, fmt.Errorf("read fleet: %w", err)
	}
	if ok && r.Phase != fleet.Reserved {
		return &r, nil
	}
	return nil, nil //nolint:nilnil // it has not started
}

// withdrawRun takes a run out of the queue. It returns the run if that was too late.
func (c *Controller) withdrawRun(ctx context.Context, execution string) (*fleet.Reservation, error) {
	live, err := c.ledger.Withdraw(ctx, execution)
	if err != nil {
		return nil, fmt.Errorf("withdraw: %w", err)
	}
	if live != nil {
		return live, nil
	}
	c.placing.Lock()
	delete(c.placing.verdicts, execution)
	c.placing.Unlock()
	r, err := c.startedRun(ctx, execution)

	return r, err
}

// holdReason says what a request has to wait for before it may ask for a start.
func (c *Controller) holdReason(ctx context.Context, s *state, o *order) (string, error) {
	if s.Execution != active {
		return "the Design is paused", nil
	}
	if !c.currentProject(o) {
		return "project configuration changed; submit a new command", nil
	}
	if _, err := c.policyOf(policyKey(o.Request)); err != nil {
		return "restore the source environment and scheduling policy", nil //nolint:nilerr // owner prerequisite
	}
	r, _, err := c.roster(ctx)
	if err != nil {
		return "", err
	}
	if len(r.Hosts) == 0 {
		return "enroll a fleet host", nil
	}
	for _, host := range o.Request.Hosts {
		if _, ok := r.Hosts[host]; !ok {
			return "enroll the pinned host " + host, nil
		}
	}
	return "", nil
}

// hold keeps a request from starting. A run that others share stays queued for them. It returns a run that has started
// after all.
func (c *Controller) hold(
	ctx context.Context, s *state, a *v1.CommandAttempt, reason string,
) (*fleet.Reservation, error) {
	run := c.runOf(a)
	wanted, err := c.wantedElsewhere(ctx, s.id, run)
	if err != nil {
		return nil, err
	}
	if !wanted {
		if r, failure := c.withdrawRun(ctx, run); r != nil || failure != nil {
			return r, failure
		}
		if a.Status.Phase != waiting {
			c.wakeFleet()
		}
	}
	a.Placement.Reason, a.Placement.NextWake = reason, 0
	assess(a.Status, waiting, reason, a.Id, c.now().UnixMilli())
	return nil, nil //nolint:nilnil // it has not started
}

// wantedElsewhere reports whether another Design still wants a run to start.
func (c *Controller) wantedElsewhere(ctx context.Context, design, run string) (bool, error) {
	return c.liveDemand(ctx, design, c.subscribers(run))
}

// A subscription can outlive the authority that created it. Read committed
// Design state because fleet recovery can run before command reconciliation.
func (c *Controller) liveDemand(ctx context.Context, skip string, consumers []string) (bool, error) {
	seen := map[string]*state{}
	for _, consumer := range consumers {
		id, rest, _ := strings.Cut(consumer, "/")
		if id == skip {
			continue
		}
		s := seen[id]
		if s == nil {
			var err error
			if s, err = c.placementOwner(ctx, id); err != nil {
				return false, err
			}
			seen[id] = s
		}
		name, _, _ := strings.Cut(rest, "/")
		a := s.attempt(name)
		if !s.demands(a, consumer) {
			continue
		}
		if !deliveryAttempt(a) {
			return true, nil
		}
		if wanted, err := c.deliveryDemand(ctx, id, name, consumer); wanted || err != nil {
			return wanted, err
		}
	}
	return false, nil
}

// Release authority includes the project lane and controller-ordered receipts.
func (c *Controller) deliveryDemand(ctx context.Context, id, name, consumer string) (bool, error) {
	current, err := c.load(ctx, id)
	if err != nil {
		return false, err
	}
	cmd := current.attempt(name)
	if !current.demands(cmd, consumer) {
		return false, nil
	}
	// Older controllers could save Started and Host before track without
	// the ticket. Fleet recovery can reach the probe before showFlight.
	if cmd.Started != 0 && cmd.Placement != nil && cmd.Placement.Fence == 0 {
		r, failure := c.startedRun(ctx, cmd.Execution)
		if failure != nil {
			return false, failure
		}
		if r != nil && r.Host == cmd.Host && r.LaunchedAt.UnixMilli() == cmd.Started {
			showTicket(cmd.Placement, r)
		}
	}
	return c.authorizeDelivery(ctx, current, cmd, "") == nil, nil
}

func (s *state) demands(a *v1.CommandAttempt, consumer string) bool {
	return s.Execution == active && a != nil && a.Schedule != nil && a.Cancel == "" && a.Ended == 0 &&
		a.Agreement == s.Generation && consumerOf(s.id, a) == consumer && !s.obsolete(a)
}

func (c *Controller) wanted(ctx context.Context, o *order) (bool, error) {
	if exists(c.flightDir(o.Request.ID), sharedFile) {
		return c.wantedElsewhere(ctx, "", o.Request.ID)
	}
	return c.liveDemand(ctx, "", []string{o.consumer()})
}

// rebindOrder asks again under the terms that hold for the request now. It returns a run that has started after all.
func (c *Controller) rebindOrder(
	ctx context.Context, s *state, a *v1.CommandAttempt, o *order,
) (*fleet.Reservation, error) {
	others := slices.DeleteFunc(
		c.subscribers(c.runOf(a)), func(consumer string) bool { return consumer == consumerOf(s.id, a) })
	if len(others) == 0 {
		if r, err := c.withdrawRun(ctx, c.runOf(a)); r != nil || err != nil {
			return r, err
		}
	}
	stays := false
	_, err := c.leaveIf(ctx, s, a, func() (bool, error) {
		// A run that began with this request to answer for it keeps it.
		f, err := c.flightOf(a)
		stays = f != nil && f.bears(a)
		return !stays, err
	})
	if err != nil {
		return nil, err
	}
	if stays {
		return c.startedRun(ctx, c.runOf(a))
	}
	return nil, c.copyOrder(ctx, s, a, o)
}

// Retention can sweep a settled pack right up to the link. Only fall back
// to a deferred pack when the controller can reproduce the pinned inputs.
func (o *order) missingPack(ctx context.Context) error {
	if len(o.Source.Edits) > 0 {
		return stale("the edits of the original request are gone; submit a new scheduled capture")
	}
	if o.Remote {
		src, err := transport.Commit(ctx, o.Repository, o.Source.Revision, o.Source.Comparison, "")
		if err != nil || src.Tree != o.Source.Tree {
			return stale("the remote source is no longer available; submit a new scheduled capture")
		}
	}
	o.Source.Pack, o.Source.Size = "", 0
	return nil
}

// copyOrder gives the same pinned inputs a new execution.
func (c *Controller) copyOrder(ctx context.Context, s *state, a *v1.CommandAttempt, prior *order) error {
	from := c.spool(a)
	a.Execution = rand.Text()
	dir := c.spool(a)
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("prepare command spool: %w", err)
	}
	o := *prior
	if len(o.Unconfirmed) > 0 {
		// A fresh retry copies the inputs of a different request.
		source, err := readRecord[order](from, orderFile)
		if err != nil {
			return err
		}
		if source.Attempt != a.Id {
			o.Unconfirmed = nil
		}
	}
	err := os.Link(filepath.Join(from, packFile), filepath.Join(dir, packFile))
	if errors.Is(err, os.ErrNotExist) {
		if failure := o.missingPack(ctx); failure != nil {
			return errors.Join(failure, os.Remove(dir))
		}
	} else if err != nil {
		return fmt.Errorf("keep the pinned source: %w", err)
	}
	o.Closure = ""
	if failure := c.writeOrder(s, a, &o); failure != nil {
		return failure
	}
	a.Placement = &v1.ProcessPlacement{
		Comparison: o.Source.Comparison,
		Excluded:   o.Source.Excluded,
	}
	c.showCharges(a, &o, nil)
	return nil
}

// requestRun decides how the request is served and keeps the run it waits for in the fleet's queue.
func (c *Controller) requestRun(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	p := a.Placement
	if p.Outcome == "" {
		if err := c.prepareOrder(ctx, c.spool(a), o); err != nil {
			if errors.Is(err, reuse.ErrDetached) {
				return err
			}
			p.Reason = capture.Sanitize(err.Error()).Text
			assess(a.Status, waiting, p.Reason, a.Id, c.now().UnixMilli())
			return nil
		}
		if err := c.chooseService(ctx, s, a, o); err != nil {
			return err
		}
	}
	return c.enqueueOrder(ctx, s, a, o)
}

func (c *Controller) enqueueOrder(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	p := a.Placement
	if p.Outcome == reusedRun || exists(c.sourceDir(a), receiptFile) {
		return nil
	}
	if exists(c.sourceDir(a), cancelFile) {
		// The run was withdrawn for good, although the Design or the result store may no longer say so.
		return c.runPrivately(ctx, s, a, o)
	}
	run := o.Request
	if p.Outcome == joinedRun {
		// Whoever asked first may have withdrawn the run from the queue, so each request that shares it asks too.
		shared, err := readRecord[order](c.sourceDir(a), orderFile)
		if errors.Is(err, os.ErrNotExist) {
			return c.runPrivately(ctx, s, a, o)
		}
		if err != nil {
			return err
		}
		run = shared.Request
	}
	if err := c.queueRun(ctx, run); err != nil {
		return err
	}
	v, known := c.verdictOf(run.ID)
	if !known {
		c.wakeFleet()
	}
	if p.Outcome != joinedRun || v.action != fleet.ActionBlocked {
		return nil
	}
	return c.blockedJoin(ctx, s, a, o, run)
}

// LaunchFor keeps a transferred budget even on refusal. The producer's
// spool still identifies the original enqueue.
func (c *Controller) blockedJoin(
	ctx context.Context,
	s *state,
	a *v1.CommandAttempt,
	o *order,
	run fleet.Request,
) error {
	payer, err := c.ledger.BlockedPayer(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read blocked payer: %w", err)
	}
	if payer == "" {
		return nil
	}
	if payer != scheduledPayer(o.Request.Budget) {
		return c.askAnew(ctx, s, a, o)
	}
	if payer != scheduledPayer(run.Budget) {
		// queueRun refreshed only the producer's account. A policy
		// change can make this subscriber's account affordable again.
		_, err = c.bearerBudget(ctx, o.consumer(), run, run.Budget)
		return err
	}
	return nil
}

func (c *Controller) queueRun(ctx context.Context, run fleet.Request) error {
	// Preserve the original spool identity for existing reuse claims. Replay
	// its placement against the same identities as the recovered ledger.
	run.Project = c.scheduledProject(run.Project)
	run.Budget = scheduledPayer(run.Budget)
	policy, err := c.policyOf(policyKey(run))
	if err != nil {
		return err
	}
	if err = c.ledger.SetBudget(ctx, run.Budget, policy.GetBudgetMicros()); err != nil {
		return fmt.Errorf("set budget: %w", err)
	}
	if err = c.ledger.Enqueue(ctx, run); err != nil {
		return fmt.Errorf("queue for a host: %w", err)
	}
	return nil
}

// askAnew leaves a run that cannot start, and asks for one of the request's own. Nobody else joins the old one.
func (c *Controller) askAnew(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	if store := c.results(); store != nil {
		if _, err := store.Drain(ctx, c.runOf(a)); err != nil && !errors.Is(err, reuse.ErrUnknown) {
			return fmt.Errorf("close the shared run: %w", err)
		}
	}
	_, err := c.rebindOrder(ctx, s, a, o)
	return err
}

// chooseService lets a request that allows it join a live run or receive a finished result. Any other runs.
func (c *Controller) chooseService(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	dir, p := c.spool(a), a.Placement
	if !a.Schedule.Reuse || exists(dir, privateFileMark) || c.results() == nil && !exists(dir, claimFile) {
		p.Outcome = ranHere
		return nil
	}
	d, err := c.claim(ctx, dir, consumerOf(s.id, a), o)
	if err != nil {
		return err
	}
	switch d.Kind {
	case reuse.Join:
		p.Outcome, p.Original = joinedRun, d.Attempt
	case reuse.Hit:
		p.Outcome, p.Original = reusedRun, d.Attempt
	case reuse.Run:
		p.Outcome, p.Reason = ranHere, d.Reason
	}
	return nil
}

// privateFileMark says that a request must run on its own, because it may no longer read what it shared.
const privateFileMark = "private"

// runOf names the physical run that serves a request. The request's own record may be ahead of its Design.
func (c *Controller) runOf(a *v1.CommandAttempt) string {
	if original := a.Placement.GetOriginal(); original != "" {
		return original
	}
	if d, err := readRecord[reuse.Decision](c.spool(a), claimFile); err == nil {
		return d.Attempt
	}
	return a.Execution
}

func (c *Controller) sourceDir(a *v1.CommandAttempt) string { return c.flightDir(c.runOf(a)) }

// showFlight copies what the physical run's own record says into the request.
func (c *Controller) showFlight(a *v1.CommandAttempt) {
	p := a.Placement
	o, err := readRecord[order](c.spool(a), orderFile)
	if err != nil {
		o = nil
	} // Keep the last charges if this order is unavailable.
	if a.Ended != 0 && p.Cleaned && (o == nil || len(o.Unconfirmed) == 0) {
		return
	}
	dir := c.sourceDir(a)
	f, err := readRecord[flight](dir, flightFile)
	if err != nil || f.Reservation.LaunchedAt.IsZero() {
		if a.Ended == 0 {
			c.showQueue(a)
		}
		if p.Host == "" {
			c.showCharges(a, o, nil)
		}
		return
	}
	if f.bears(a) && p.Outcome != reusedRun {
		c.showCharges(a, o, f)
	} else {
		c.showCharges(a, o, nil)
		if a.Ended != 0 {
			return
		}
	}
	c.showUse(a, f)
	if a.Ended == 0 && p.Outcome != reusedRun {
		c.showRunning(a, f)
	}
}

func showTicket(p *v1.ProcessPlacement, r *fleet.Reservation) {
	p.Host, p.Boot, p.Fence, p.NextWake = r.Host, r.Boot, r.Ticket.Fence, 0
}

// showUse copies where the run is and what it has used. Only the request that answers for the start carries its cost.
func (c *Controller) showUse(a *v1.CommandAttempt, f *flight) {
	p, r := a.Placement, f.Reservation
	bears := f.bears(a)
	if p.Outcome == ranHere && !bears {
		// It left before the start, which others went on to cause.
		return
	}
	showTicket(p, &r)
	p.QueueMillis = max(0, r.LaunchedAt.Sub(time.UnixMilli(a.Submitted)).Milliseconds())
	if !r.StartedAt.IsZero() {
		p.QueueMillis = max(0, r.StartedAt.Sub(time.UnixMilli(a.Submitted)).Milliseconds())
	}
	if r.Receipt != nil {
		p.RunMillis = (r.Receipt.Setup + r.Receipt.Runtime).Milliseconds()
	}
	if noise := interference(r.Interference); noise != "" {
		p.Interference = []string{noise}
	}
	if !bears || p.Outcome == reusedRun {
		return
	}
	p.Outcome, p.Cleaned = ranHere, f.Closed && f.Cleaned
	if owes := r.Host + unconfirmed; a.Ended != 0 && f.Closed && !f.Cleaned {
		p.Reason = owes
	} else if p.Reason == owes {
		p.Reason = r.Why
	}
}

// showCharges rebuilds the account on every wake. An interrupted worker may answer
// after even the last replacement has ended, joined another run or been withdrawn.
func (c *Controller) showCharges(a *v1.CommandAttempt, o *order, current *flight) {
	if o == nil {
		return
	}
	starts, cost := o.Prior, o.PriorCost
	for _, id := range o.Unconfirmed {
		f, failure := readRecord[flight](c.flightDir(id), flightFile)
		if failure != nil {
			return // Keep the last known totals until the whole account is readable.
		}
		if f.Launch != "" {
			starts++
			cost += f.Reservation.CostMicros
		}
	}
	if current != nil {
		cost += current.Reservation.CostMicros
		if current.Launch != "" {
			starts++
		}
	}
	a.Placement.Launches, a.Placement.CostMicros = starts, cost
}

// unconfirmed says that the host of a run was lost before it could clean up.
const unconfirmed = " has not confirmed that nothing is left of this run; it is asked again when it answers"

func (c *Controller) showRunning(a *v1.CommandAttempt, f *flight) {
	p, r := a.Placement, f.Reservation
	a.Started, a.Host = r.LaunchedAt.UnixMilli(), r.Host
	a.Deadline = r.LaunchedAt.Add(r.Request.Limit).UnixMilli()
	p.Reason = r.Why
	reason := "running on " + r.Host
	if f.Launch == "" {
		reason = "starting on " + r.Host
	}
	if f.Note != "" {
		reason += "; " + f.Note
		p.Reason = f.Note
	}
	if a.Cancel != "" {
		reason = "stopping on " + r.Host
	}
	assess(a.Status, running, reason, a.Execution, c.now().UnixMilli())
}

func (c *Controller) showQueue(a *v1.CommandAttempt) {
	if a.Started != 0 || a.Status.Phase == waiting && a.Placement.Outcome == "" {
		return
	}
	phase, reason := pending, "queued for a host"
	if v, ok := c.verdictOf(c.runOf(a)); ok {
		reason = v.reason
		if v.action == fleet.ActionBlocked {
			phase = waiting
		}
		a.Placement.NextWake = 0
		if !v.next.IsZero() {
			a.Placement.NextWake = v.next.UnixMilli()
		}
		a.Placement.Reason = reason
	}
	assess(a.Status, phase, reason, a.Id, c.now().UnixMilli())
}

// deliverPlaced records the outcome for this request, or starts a safe replacement.
func (c *Controller) deliverPlaced(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	r, err := c.resultFor(ctx, s, a, o)
	if errors.Is(err, reuse.ErrPending) {
		return nil
	}
	for _, gone := range []error{
		reuse.ErrDenied, reuse.ErrExpired, reuse.ErrDamaged, reuse.ErrUnknown, reuse.ErrDetached,
	} {
		if errors.Is(err, gone) {
			if r = c.unreadable(a); r == nil {
				return c.runPrivately(ctx, s, a, o)
			}
			err = nil
			break
		}
	}
	if err != nil {
		return err
	}
	if o.replaceable(r) {
		return c.replaceRun(ctx, s, a, o, r)
	}
	a.Placement.Outputs = ""
	if r.Result.ExitCode == 0 && len(o.Outputs) > 0 && exists(c.spool(a), outputsDir) {
		a.Placement.Outputs = filepath.Join(c.spool(a), outputsDir)
	}
	if failure := c.record(ctx, s, a, r); failure != nil {
		return failure
	}
	return c.acknowledgeResult(ctx, s, a)
}

// unreadable answers a request that may not or cannot read the result of a run that began and has no known end. Its
// effects may have happened, so the request learns that much and does not simply repeat it. It returns nil if the run
// is known to have ended or never to have begun, and the request can have one of its own.
func (c *Controller) unreadable(a *v1.CommandAttempt) *receipt {
	r, err := readReceipt(c.sourceDir(a))
	if err != nil || r.Result.ExitCode >= 0 || r.Missing != "" || r.Replace == replaceNever {
		return nil
	}
	out := lostReceipt("The shared run " + c.runOf(a) + " began and no exit was observed. " +
		"This request can no longer read what the run left. Verify its effects before retrying.")
	out.Execution, out.Ended, out.Replace = a.Execution, c.now().UnixMilli(), r.Replace
	return out
}

// resultFor returns the receipt this request may read. Access to a shared result is checked now, not when it was
// claimed.
func (c *Controller) resultFor(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) (*receipt, error) {
	if c.runOf(a) == a.Execution {
		r, err := readReceipt(c.spool(a))
		if err == nil && r.Execution == a.Execution {
			return r, c.checkOriginalOutputs(c.spool(a), o, r)
		}
		return lostReceipt("Unverifiable receipt. Inspect original execution."), nil
	}
	store := c.results()
	if store == nil {
		return nil, fmt.Errorf("%w: shared results are unavailable", reuse.ErrDenied)
	}
	reader := reuse.Reader{Consumer: consumerOf(s.id, a), Principal: principalOf(o.Request.Project, s.id)}
	outputs := filepath.Join(c.spool(a), outputsDir)
	if err := os.RemoveAll(outputs); err != nil {
		return nil, fmt.Errorf("replace outputs: %w", err)
	}
	got, err := store.Receipt(ctx, reader)
	if err == nil {
		err = c.confirmSuccess(got, o)
	}
	if err == nil && len(got.Artifacts) > 0 {
		got, err = store.Materialize(ctx, reader, outputs)
	}
	if err == nil && got.Expired {
		err = reuse.ErrExpired
	}
	if err != nil {
		return nil, fmt.Errorf("read shared result: %w", err)
	}
	replace, err := c.replacing(got)
	if err != nil {
		return nil, err
	}
	return sharedReceipt(a, o, got, replace, c.now()), nil
}

// Policy can change between collecting the files and saving the consumer's Design.
func (c *Controller) checkOriginalOutputs(dir string, o *order, r *receipt) error {
	if !exists(dir, outputsDir) {
		// A prior delivery may have removed a rejected copy before saving the Design.
		if r.Result.ExitCode == 0 && len(o.Outputs) > 0 {
			r.Result.ExitCode = capture.NoExit
			r.Limit = "Declared outputs unavailable."
		}
		return nil
	}
	if r.Result.ExitCode == 0 {
		policy, err := c.policyOf(policyKey(o.Request))
		if err != nil {
			return err
		}
		if len(o.Outputs) > 0 && sameOutputs(o.Outputs, outputsOf(policy, o.Argv)) {
			return nil
		}
		r.Result.ExitCode = capture.NoExit
		r.Limit = "Declared outputs no longer approved."
	}
	return discardOutputs(dir)
}

// Complete can precede the physical receipt. Recovery may reject the outputs even
// after the store committed success, so check before copying any shared files.
func (c *Controller) confirmSuccess(got reuse.Receipt, consumer *order) error {
	// Interference excludes a zero exit from reuse but a live join
	// would still report it as a successful command.
	if got.Outcome != reuse.Passed && (got.Outcome != reuse.Failed || got.Evidence.ExitCode != 0) {
		return nil
	}
	dir := c.flightDir(got.Attempt)
	f, err := readRecord[flight](dir, flightFile)
	if err != nil || f.Target.Host != got.Evidence.Host {
		return reuse.ErrDenied
	}
	r, err := readReceipt(dir)
	if errors.Is(err, os.ErrNotExist) && !f.Closed {
		return reuse.ErrPending
	}
	if err != nil || r.Execution != got.Attempt || r.Result.ExitCode != 0 {
		return reuse.ErrDamaged
	}
	o, err := readRecord[order](dir, orderFile)
	if err != nil || !c.shared.Matches(got.Attempt, realizedInputs(o, f, r)) ||
		!c.shared.Matches(got.Attempt, inputsOf(consumer, consumer.Closure)) {
		return reuse.ErrDamaged
	}
	return nil
}

// replacing says whether a shared run may be started again. Only its own receipt tells whether the command began, and
// that is written after the result.
func (c *Controller) replacing(got reuse.Receipt) (string, error) {
	if got.Outcome != reuse.Uncertain && got.Outcome != reuse.Stopped {
		return "", nil
	}
	dir := c.flightDir(got.Attempt)
	original, err := readReceipt(dir)
	switch {
	case errors.Is(err, os.ErrNotExist) && exists(dir, orderFile):
		return "", fmt.Errorf("%w: the receipt is being written", reuse.ErrPending)
	case err == nil && (original.Replace != "" || original.Result.ExitCode < 0):
		return original.Replace, nil
	}
	// Nothing says how it ended, or it ended well with other inputs than were claimed.
	return replaceLost, nil
}

func sharedReceipt(a *v1.CommandAttempt, o *order, got reuse.Receipt, replace string, now time.Time) *receipt {
	e := got.Evidence
	a.Placement.OriginalEnded = e.Ended.UnixMilli()
	a.Host = e.Host
	out := lostReceipt("")
	out.Execution, out.Ended = a.Execution, now.UnixMilli()
	out.Result = capture.Result{
		Text: e.Text, ExitCode: int32(e.ExitCode), //nolint:gosec // it was an int32 when it was recorded
		Truncated: e.Truncated, Redacted: e.Redacted, Host: e.Host,
	}
	out.Manifest = proto.CloneOf(a.Manifest)
	out.Manifest.Tree, out.Manifest.Platform, out.Manifest.Identity = o.Source.Tree, o.Request.Platform, got.Key
	how := "Shared the live run"
	if got.Kind == reuse.Hit {
		a.Started, a.Deadline = 0, 0
		how = "Reused the verified result of"
	}
	whose := "Nothing ran for this request."
	if a.Placement.Outcome == ranHere {
		whose = "This request answers for its start."
	}
	out.Limit = fmt.Sprintf("%s %s, which ended %s on %s. %s",
		how, got.Attempt, e.Ended.UTC().Format(time.RFC3339), e.Host, whose)
	if e.Limitation != "" {
		out.Limit += " " + e.Limitation
	}
	switch got.Outcome {
	case reuse.Passed, reuse.Failed:
	case reuse.Uncertain, reuse.Stopped:
		out.Result.ExitCode, out.Replace = capture.NoExit, replace
	case reuse.Incomplete:
		out.Result.ExitCode = capture.NoExit
	}
	return out
}

// replaceable decides whether another run is safe and within bounds.
func (o *order) replaceable(r *receipt) bool {
	// A lost write may already have taken effect. The Shipper must inspect
	// the target and decide whether to issue a new command.
	retryLost := r.Replace == replaceLost && o.Repeatable && o.Origin != deliveryCommand
	return o.Round+1 < mostRuns && (r.Replace == replaceNever || retryLost)
}

func (c *Controller) replaceRun(ctx context.Context, s *state, a *v1.CommandAttempt, o *order, r *receipt) error {
	f, err := c.flightOf(a)
	if err != nil {
		return err
	}
	if f != nil && !f.Closed {
		// The first run must be over before a second one starts.
		return nil
	}
	// The result stays readable, so a controller that ends before the Design is saved decides the same again.
	if failure := c.acknowledgeResult(ctx, s, a); failure != nil {
		return failure
	}
	if !exists(c.spool(a), collectedMark) {
		// Without the store only the request's own record can say that it no longer waits.
		if _, failure := c.leaveShared(ctx, s, a); failure != nil {
			return failure
		}
	}
	next := o.after(a, f)
	next.Round++
	c.history(s, "controller", "", "scheduled run replaced", a.Execution+" "+r.Limit, a.Subject)
	if failure := c.copyOrder(ctx, s, a, next); failure != nil {
		return failure
	}
	a.Started, a.Deadline, a.Host = 0, 0, ""
	a.Status.Generation++
	assess(a.Status, pending, "replacing a lost run: "+r.Limit, a.Id, c.now().UnixMilli())
	return nil
}

// flightOf returns where the run that serves a request went. It is nil if the run never started.
func (c *Controller) flightOf(a *v1.CommandAttempt) (*flight, error) {
	f, err := readRecord[flight](c.sourceDir(a), flightFile)
	if errors.Is(err, os.ErrNotExist) || err == nil && f.Reservation.LaunchedAt.IsZero() {
		return nil, nil //nolint:nilnil // it never started
	}
	return f, err
}

// after is the order of the request's next run. It carries what the request answers for so far.
func (o *order) after(a *v1.CommandAttempt, f *flight) *order {
	next := *o
	if f == nil || !f.bears(a) {
		return &next
	}
	if f.Launch == "" && !f.Cleaned {
		next.Unconfirmed = append(slices.Clone(o.Unconfirmed), f.Reservation.Request.ID)
		return &next
	}
	next.PriorCost += f.Reservation.CostMicros
	if f.Launch != "" {
		next.Prior++
	}
	return &next
}

// runPrivately replaces a shared answer this request can no longer have with a run of its own.
func (c *Controller) runPrivately(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	f, err := c.flightOf(a)
	if err != nil {
		return err
	}
	if f != nil && f.bears(a) && !f.Closed {
		// What the shared run cost is known once it is gone.
		return nil
	}
	next := o.after(a, f)
	if f != nil && f.bears(a) {
		next.Round++
		if next.Round >= mostRuns {
			return c.record(
				ctx,
				s,
				a,
				lostReceipt(
					"The shared result is unavailable and the request has exhausted its attempts. Inspect before retrying.",
				),
			)
		}
	}
	if _, err = c.leaveShared(ctx, s, a); err != nil {
		return err
	}
	if failure := c.copyOrder(ctx, s, a, next); failure != nil {
		return failure
	}
	if failure := mark(c.spool(a), privateFileMark); failure != nil {
		return failure
	}
	a.Started, a.Deadline, a.Host = 0, 0, ""
	assess(a.Status, pending, "the shared result is no longer available to this project", a.Id, c.now().UnixMilli())
	return nil
}

// leaveShared ends this request's interest in a shared run, and stops the run when nobody else wants it. It returns who
// still does.
func (c *Controller) leaveShared(ctx context.Context, s *state, a *v1.CommandAttempt) ([]string, error) {
	return c.leaveIf(ctx, s, a, func() (bool, error) { return true, nil })
}

// leaveIf is leaveShared for a request that may leave. No shared run starts between the question and the answer.
func (c *Controller) leaveIf(
	ctx context.Context, s *state, a *v1.CommandAttempt, may func() (bool, error),
) ([]string, error) {
	if !exists(c.spool(a), sharedFile) {
		return nil, nil
	}
	c.placing.accounts.Lock()
	leaves, err := may()
	var live reuse.Live
	if leaves && err == nil {
		live, err = c.giveUp(ctx, s, a)
	}
	c.placing.accounts.Unlock()
	if !leaves || err != nil {
		return nil, err
	}
	// The others may all be waiting for something, and then nobody wants the run to start.
	c.wakeSharers(live.Consumers)
	if live.Stop {
		_, err = c.stopRun(ctx, live.Attempt)
	}
	return live.Consumers, err
}

// giveUp takes a request off the list of those who wait for a shared run. The request's own record comes first, so that
// a store that is away can be told later.
func (c *Controller) giveUp(ctx context.Context, s *state, a *v1.CommandAttempt) (reuse.Live, error) {
	if err := mark(c.spool(a), leftMark); err != nil && !errors.Is(err, os.ErrExist) {
		return reuse.Live{}, err
	}
	if store := c.results(); store != nil {
		live, err := store.Detach(ctx, consumerOf(s.id, a))
		switch {
		case err == nil:
			return live, nil
		case !errors.Is(err, reuse.ErrUnknown) && !errors.Is(err, reuse.ErrUncertain):
			return live, fmt.Errorf("leave shared run: %w", err)
		}
		// The controller ended before it could ask, or the run needed no store.
	}
	live := reuse.Live{Attempt: c.runOf(a)}
	dir := c.flightDir(live.Attempt)
	live.Consumers = c.claimants(live.Attempt)
	live.Stop = len(live.Consumers) == 0 && exists(dir, orderFile) && !exists(dir, receiptFile)
	return live, nil
}

// stopRun ends a physical run nobody wants. It returns the run if it had started. One that had not ends here.
func (c *Controller) stopRun(ctx context.Context, execution string) (*fleet.Reservation, error) {
	dir := c.flightDir(execution)
	if err := mark(dir, cancelFile); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	r, err := c.withdrawRun(ctx, execution)
	if err != nil {
		return nil, err
	}
	c.wakeFleet()
	if r != nil {
		c.nudge(execution)
		return r, nil
	}
	if exists(dir, receiptFile) {
		return nil, nil //nolint:nilnil // it has ended
	}
	return nil, c.endShared(ctx, reuse.Result{Attempt: execution, Launch: 1, Outcome: reuse.Stopped,
		Evidence: reuse.Evidence{Execution: execution, Started: c.now(), Ended: c.now(), ExitCode: capture.NoExit,
			Limitation: "Withdrawn before it started."}})
}

// withdrawPlaced carries out a cancellation. The request ends once nothing runs for it alone.
func (c *Controller) withdrawPlaced(ctx context.Context, s *state, a *v1.CommandAttempt, o *order) error {
	run, own := c.runOf(a), c.runOf(a) == a.Execution
	others, err := c.leaveShared(ctx, s, a)
	if err != nil {
		return err
	}
	if own && exists(c.spool(a), receiptFile) {
		c.showFlight(a)
		r, failure := c.resultFor(ctx, s, a, o)
		if failure != nil {
			return failure
		}
		return c.record(ctx, s, a, r)
	}
	if len(others) > 0 || a.Placement.Outcome == reusedRun {
		c.showFlight(a)
		a.Placement.Reason = fmt.Sprintf("left the shared run, which %d other requests still use", len(others))
		return c.leave(ctx, s, a)
	}
	r, err := c.stopRun(ctx, run)
	if err != nil {
		return err
	}
	if r == nil {
		a.Placement.Reason = neverDispatched
		return c.leave(ctx, s, a)
	}
	if a.Started == 0 {
		if failure := c.adopt(ctx, s, a, o, r); failure != nil {
			return failure
		}
	}
	c.showFlight(a)
	f, err := c.flightOf(a)
	if err != nil || own || f == nil {
		// Its driver ends the run and says so.
		return err
	}
	a.Placement.Reason = "left the shared run, which nobody uses any more"
	return c.leave(ctx, s, a)
}

// leave ends a request whose run is not its own to report.
func (c *Controller) leave(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if err := c.withdrawn(ctx, s, a, a.Placement.Reason); err != nil {
		return err
	}
	if err := mark(c.spool(a), collectedMark); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// withdrawn ends a command that never started, or that goes on for others.
func (c *Controller) withdrawn(ctx context.Context, s *state, a *v1.CommandAttempt, why string) error {
	a.Ended = c.now().UnixMilli()
	assess(a.Status, a.Cancel, why, a.Id, a.Ended)
	c.history(s, a.Actor, a.Id, "capture completed", why, a.Subject)
	s.captureCompleted(a)
	c.updateBatches(s)
	return c.savePlacement(ctx, s)
}

// collectedMark says that this Design holds everything the request was given.
const collectedMark = "acknowledged"

// acknowledgeResult lets the result store release content whose receipt this Design now holds.
func (c *Controller) acknowledgeResult(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	dir := c.spool(a)
	store := c.results()
	if store == nil || !exists(dir, claimFile) || exists(dir, collectedMark) {
		return nil
	}
	err := store.Acknowledge(ctx, consumerOf(s.id, a))
	if err != nil && !errors.Is(err, reuse.ErrDetached) && !errors.Is(err, reuse.ErrUnknown) {
		if errors.Is(err, reuse.ErrPending) {
			return nil
		}
		return fmt.Errorf("acknowledge shared result: %w", err)
	}
	return mark(dir, collectedMark)
}
