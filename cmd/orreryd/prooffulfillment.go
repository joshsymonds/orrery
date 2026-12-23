package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const fulfillmentStage = "fulfillment"
const releaseStage = "release"

// fulfillmentRetry is how long a failed read or attention write waits on the controller's clock before retry.
const fulfillmentRetry = 5 * time.Second

// collectionStore is what collection reads, and how it gives the Director its ready wake or a gap. *store.Store
// satisfies it.
type collectionStore interface {
	PendingFulfillments(ctx context.Context, changes ...string) ([]string, error)
	Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	FulfillmentReady(ctx context.Context, delivery *v1.DeliveryRecord, unreadBy string, at time.Time) (string, error)
	FulfillmentGap(ctx context.Context, delivery *v1.DeliveryRecord, reason string, at time.Time) error
}

// Coalesce committed wakes. The durable attention row covers shutdown and
// boot, including the interval between shipment and listener installation.
// Each contract collects in its own lane, so a contract waiting on its
// Director holds up no other.
type fulfillmentCollector struct {
	stages *productionStages
	store  collectionStore
	// later runs f once fulfillmentRetry has passed on the controller's clock.
	later func(f func())
	// collectRound collects one round of a contract's lane. It is round outside tests.
	collectRound func(ctx context.Context, contract string, work *fulfillmentLane) error
	logger       *slog.Logger
	mu           sync.Mutex
	wake         chan map[string]bool
	// lanes holds, for each contract a round is collecting, the work its next round takes.
	lanes  map[string]*fulfillmentLane
	rounds sync.WaitGroup
}

// fulfillmentLane is the work of one contract's next round: the Changes woken, or every member, and who waits.
type fulfillmentLane struct {
	full     bool
	changes  map[string]bool
	waiters  []chan<- error
	expected []func()
}

// add joins one wake to the round. A wake naming no Change rechecks every member, and a real wake for a Change takes
// precedence over a replacement for it.
func (l *fulfillmentLane) add(changes map[string]bool, done chan<- error, expected func()) {
	if len(changes) == 0 {
		l.full = true
	}
	for id, recheck := range changes {
		if l.changes == nil {
			l.changes = make(map[string]bool)
		}
		l.changes[id] = l.changes[id] || recheck
	}
	l.waiters = append(l.waiters, done)
	l.expected = append(l.expected, expected)
}

// woken is the wake the round answers, to queue again: nil for every member.
func (l *fulfillmentLane) woken() map[string]bool {
	if l.full {
		return nil
	}
	return l.changes
}

func newFulfillmentCollector(p *productionStages) *fulfillmentCollector {
	c := &fulfillmentCollector{
		stages: p,
		store:  p.st,
		logger: slog.New(slog.DiscardHandler),
		wake:   make(chan map[string]bool, 1),
		lanes:  make(map[string]*fulfillmentLane),
	}
	c.collectRound = c.round
	c.later = func(f func()) {
		if p.host != nil && p.host.intervals != nil {
			p.host.intervals.AfterFunc(fulfillmentRetry, f)
			return
		}
		time.AfterFunc(fulfillmentRetry, f)
	}
	return c
}

func (h *sessionHost) subscribeProofFlow(st *store.Store, wake func([]string)) *fulfillmentCollector {
	if h.proofStages == nil {
		h.subscribeFlowWake(st, wake)
		return nil
	}
	collector := newFulfillmentCollector(h.proofStages)
	h.fulfillmentWake.set(func(ids []string) {
		// Only boot requests a full scan. A member may host no Changes.
		if len(ids) > 0 {
			collector.signal(ids...)
		}
	})
	// Placement and capture commits change the epic revision too. They are
	// results of this pass, not requests to repeat it.
	st.OnFulfillmentReady(func(id string) { collector.signal(id) })
	h.subscribeFlowWake(st, wake)
	stop := h.stopFlowWake
	h.stopFlowWake = func() {
		stop()
		st.OnFulfillmentReady(nil)
		h.fulfillmentWake.set(nil)
	}
	return collector
}

// A full recovery pass (nil) subsumes targeted wakes. Serialize publishers
// so a second shipment cannot displace the first before the collector runs.
func (c *fulfillmentCollector) signal(ids ...string) {
	c.enqueue(true, ids...)
}

// A real wake takes precedence over a replacement for the same Change.
func (c *fulfillmentCollector) enqueue(recheck bool, ids ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := make(map[string]bool)
	select {
	case pending = <-c.wake:
	default:
	}
	if len(ids) == 0 {
		pending = nil
	} else if pending != nil {
		for _, id := range ids {
			pending[id] = pending[id] || recheck
		}
	}
	c.wake <- pending
}

// run collects each wake without waiting for it: every contract it names joins its own lane. Once the boot pass has
// queued every delivery it found collecting, the Director's reads of any other contract are told none is running.
func (c *fulfillmentCollector) run(ctx context.Context, logger *slog.Logger) {
	c.logger = logger
	defer c.rounds.Wait()
	booted := false
	c.signal()
	for {
		select {
		case <-ctx.Done():
			return
		case changes := <-c.wake:
			_, err := c.start(ctx, changes)
			if err != nil && ctx.Err() == nil {
				logger.ErrorContext(ctx, "collect fulfillment", "error", err)
			}
			if err == nil && !booted && len(changes) == 0 {
				booted = true
				c.stages.assessments.boot()
			}
		}
	}
}

// pass collects one wake and waits for every round it joined.
func (c *fulfillmentCollector) pass(ctx context.Context, changes map[string]bool) error {
	rounds, err := c.start(ctx, changes)
	errs := make([]error, 1, 1+len(rounds))
	errs[0] = err
	for _, done := range rounds {
		errs = append(errs, <-done)
	}
	return errors.Join(errs...)
}

// start lists the deliveries a wake names and joins each to its lane, returning where each round reports. A failed
// list queues the wake again later. Every waiting read looks at its delivery again, since a wake can follow a decision
// that ended verification.
func (c *fulfillmentCollector) start(ctx context.Context, changes map[string]bool) ([]<-chan error, error) {
	c.stages.assessments.Refresh()
	ids, err := c.store.PendingFulfillments(ctx, slices.Collect(maps.Keys(changes))...)
	if err != nil {
		if ctx.Err() == nil {
			c.retry(changes)
		}
		return nil, fmt.Errorf("list fulfillment: %w", err)
	}
	rounds := make([]<-chan error, 0, len(ids))
	for _, id := range ids {
		rounds = append(rounds, c.dispatch(ctx, id, changes))
	}
	return rounds, nil
}

// dispatch joins a wake to contract's lane, starting the lane when no round is collecting it. A wake that arrives
// while a round collects joins the next round. The returned channel receives that round's result.
func (c *fulfillmentCollector) dispatch(ctx context.Context, contract string, changes map[string]bool) <-chan error {
	done := make(chan error, 1)
	expected := c.stages.assessments.expect(contract)
	c.mu.Lock()
	lane, running := c.lanes[contract]
	if !running {
		lane = new(fulfillmentLane)
		c.lanes[contract] = lane
	}
	lane.add(changes, done, expected)
	c.mu.Unlock()
	if !running {
		c.rounds.Go(func() { c.drive(ctx, contract) })
	}
	return done
}

// drive collects contract's rounds one after another until no wake waits for another.
func (c *fulfillmentCollector) drive(ctx context.Context, contract string) {
	for {
		c.mu.Lock()
		work := c.lanes[contract]
		if len(work.waiters) == 0 {
			delete(c.lanes, contract)
			c.mu.Unlock()
			return
		}
		c.lanes[contract] = new(fulfillmentLane)
		c.mu.Unlock()
		err := c.collectRound(ctx, contract, work)
		if err != nil && ctx.Err() == nil {
			c.logger.ErrorContext(ctx, "collect fulfillment", "contract", contract, "error", err)
		}
		for _, end := range work.expected {
			end()
		}
		for _, done := range work.waiters {
			done <- err
		}
	}
}

// round collects contract once, from a fresh read of its delivery. A failed read queues the round's wake again later.
// A collection gap goes to the working Director.
func (c *fulfillmentCollector) round(ctx context.Context, contract string, work *fulfillmentLane) error {
	delivery, err := c.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		if ctx.Err() == nil {
			c.retry(work.woken())
		}
		return fmt.Errorf("read delivery %s: %w", contract, err)
	}
	if delivery.State != store.PhaseVerifying {
		return nil
	}
	recheck := work.full || slices.ContainsFunc(delivery.Plan.Changes, func(member *v1.DeliveryChange) bool {
		return work.changes[member.Id]
	})
	gap := c.delivery(ctx, delivery, recheck)
	if gap == nil {
		return nil
	}
	writeErr := c.store.FulfillmentGap(ctx, delivery, gap.Error(), c.stages.host.fleetNow())
	if writeErr != nil && ctx.Err() == nil {
		c.retry(work.woken())
	}
	return errors.Join(gap, writeErr)
}

// retry queues changes again once fulfillmentRetry has passed. Nil changes queue every delivery.
func (c *fulfillmentCollector) retry(changes map[string]bool) {
	queued := maps.Clone(changes)
	c.later(func() {
		if len(queued) == 0 {
			c.signal()
			return
		}
		for id, recheck := range queued {
			c.enqueue(recheck, id)
		}
	})
}

type fulfillmentReceiver struct {
	epic    *store.ChangeRow
	binding proof.StageBinding
	spec    proof.ActivationSpec
	auth    proof.RunAuthority
	claim   string
	rows    []proof.StageProgress
	// retired is set when this pass invalidated the receiver and requeued its Change.
	retired bool
}

func (r *fulfillmentReceiver) gap(err error) error {
	return fmt.Errorf("%s claim %s: %w", r.spec.Change, r.spec.Requirement, err)
}

// Register the entire combination before a review advances the evidence
// snapshot. Keep the agreement and released inputs local to this pass.
func (c *fulfillmentCollector) delivery(ctx context.Context, d *v1.DeliveryRecord, recheck bool) (err error) {
	// The Director's assessment reads settle only when a pass that requeued nothing ends.
	pass := c.stages.assessments.collecting(d)
	var receivers []*fulfillmentReceiver
	var actor string
	requeued := false
	defer func() {
		outcome := collected(ctx, receivers, requeued, err)
		if readyErr := c.ready(ctx, d, actor, pass, &outcome); readyErr != nil {
			err = errors.Join(err, readyErr)
			outcome = collected(ctx, receivers, requeued, err)
		}
		pass.end(d.Snapshot, outcome)
	}()
	actor, err = c.stages.st.DesignConversation(ctx, d.Design)
	if err != nil {
		return fmt.Errorf("fulfillment actor: %w", err)
	}
	inputs, err := c.stages.st.FulfillmentInputs(ctx, d, actor)
	if err != nil {
		return fmt.Errorf("delivery inputs: %w", err)
	}
	var gaps []error
	for _, member := range d.Plan.Changes {
		group, setupErr := c.member(ctx, d, member.Id, actor, inputs)
		if errors.Is(setupErr, proof.ErrStale) {
			// Only a different snapshot warrants automatic re-registration.
			// A stale fence on the same snapshot needs the Director.
			current, readErr := c.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: d.Contract})
			if readErr == nil && current.Snapshot != d.Snapshot {
				c.signal(member.Id)
				requeued = true
				return nil
			}
			setupErr = errors.Join(setupErr, readErr)
		}
		if setupErr != nil {
			gaps = append(gaps, fmt.Errorf("%s: %w", member.Id, setupErr))
		}
		receivers = append(receivers, group...)
	}
	claimsErr := c.checkClaims(ctx, receivers, inputs, recheck)
	if errors.Is(claimsErr, errAssessmentStale) {
		// A question to the Director outlived the combination it asked of, or its Director. Collect again from a fresh
		// read, which asks the working Director about the combination the delivery then verifies.
		members := make([]string, 0, len(d.Plan.Changes))
		for _, member := range d.Plan.Changes {
			members = append(members, member.Id)
		}
		c.signal(members...)
		requeued = true
		return nil
	}
	return errors.Join(errors.Join(gaps...), claimsErr)
}

// ready publishes settlement even when a question was served during a read without a wake.
// The desk finishes the event only with a read of the settled page.
func (c *fulfillmentCollector) ready(
	ctx context.Context, d *v1.DeliveryRecord, actor string, pass *deskCollection, outcome *collectionOutcome,
) error {
	if !outcome.settled || outcome.gap != "" {
		return nil
	}
	event, err := c.store.FulfillmentReady(ctx, d, pass.unreadBy(actor), c.stages.host.fleetNow())
	if err != nil {
		return fmt.Errorf("notify fulfillment Director: %w", err)
	}
	outcome.event = event
	return nil
}

// collected is how a pass over a delivery ended. A pass that requeued itself or retired a receiver settles nothing,
// and neither does an interrupted one. Otherwise it settles, with any error or outstanding obligation as the gap.
func collected(ctx context.Context, receivers []*fulfillmentReceiver, requeued bool, err error) collectionOutcome {
	// A dependency's shorter deadline is a collection gap while the collector itself is still running.
	if ctx.Err() != nil || requeued ||
		slices.ContainsFunc(receivers, func(r *fulfillmentReceiver) bool { return r.retired }) {
		return collectionOutcome{}
	}
	if err != nil {
		return collectionOutcome{settled: true, gap: err.Error()}
	}
	var outstanding []string
	for _, r := range receivers {
		if due := r.missing(); len(due) > 0 {
			outstanding = append(outstanding, fmt.Sprintf("%s claim %s: %v", r.spec.Change, r.spec.Requirement, due))
		}
	}
	if len(outstanding) > 0 {
		return collectionOutcome{settled: true, gap: "outstanding obligations " + strings.Join(outstanding, "; ")}
	}
	return collectionOutcome{settled: true}
}

func (c *fulfillmentCollector) checkClaims(
	ctx context.Context,
	receivers []*fulfillmentReceiver,
	inputs store.FulfillmentInputs,
	recheck bool,
) error {
	var gaps []error
	checks := make(fulfillmentInventories)
	identified := make(map[string]error)
	var pending []*fulfillmentReceiver
	for _, r := range receivers {
		// Replacement is a continuation of the original pass. Keep live
		// sibling rows as hints without retrying their reviews or starting
		// another round of measurements on a moving environment.
		hintOnly := !recheck && inputs.Registered(r.spec.Change, r.spec.Requirement)
		due, checkErr := c.recheck(ctx, r, checks, identified, hintOnly)
		if checkErr != nil {
			gaps = append(gaps, r.gap(checkErr))
		} else if due {
			pending = append(pending, r)
		}
	}
	gaps = append(gaps, c.stages.collectClaims(ctx, pending, receivers))
	return errors.Join(gaps...)
}

func (c *fulfillmentCollector) member(
	ctx context.Context, d *v1.DeliveryRecord, id, actor string, inputs store.FulfillmentInputs,
) ([]*fulfillmentReceiver, error) {
	p := c.stages
	epic, err := p.st.Epic(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("delivery member: %w", err)
	}
	if epic.ProofStages == nil {
		return nil, nil
	}
	policy, err := epic.ProofStages.Policy(epic.ProofPin)
	if err != nil {
		return nil, fmt.Errorf("delivery policy: %w", err)
	}
	base, auth, err := p.deliveryAgreement(epic, d, actor)
	if err != nil {
		return nil, err
	}
	var claims []*v1.DeliveryRequirement
	for _, req := range d.Requirements {
		if req.Owner == id || slices.Contains(req.Contributors, id) {
			claims = append(claims, req)
		}
	}
	if len(claims) == 0 {
		claims = append(claims, &v1.DeliveryRequirement{})
	}
	var receivers []*fulfillmentReceiver
	var gaps []error
	for _, b := range policy.Bindings {
		if b.Stage != fulfillmentStage {
			continue
		}
		for _, req := range claims {
			base.Requirement = req.Id
			spec, inputErr := inputs.Receiver(base)
			if inputErr != nil {
				return nil, fmt.Errorf("freeze delivery: %w", inputErr)
			}
			key, registerErr := p.st.PrepareStage(ctx, auth, spec, b)
			if registerErr != nil {
				gaps = append(gaps, fmt.Errorf("register claim %s: %w", req.Id, registerErr))
				continue
			}
			receiver := auth
			receiver.Access.Stage = key
			receivers = append(receivers, &fulfillmentReceiver{
				epic: &epic, binding: b, spec: spec, auth: receiver, claim: req.Claim,
			})
		}
	}
	return receivers, errors.Join(gaps...)
}

func (r *fulfillmentReceiver) missing() []string {
	due := dueObligations(*r.epic, r.binding)
	for _, row := range r.rows {
		if row.Key == r.auth.Access.Stage && row.Resolved() {
			due = slices.DeleteFunc(due, func(id string) bool { return id == row.Obligation })
		}
	}
	return due
}

func (r *fulfillmentReceiver) inspect(ctx context.Context, p *productionStages) error {
	rows, err := p.InspectDelivery(ctx, r.auth, r.auth.Access.Stage.Activation)
	if err != nil {
		return fmt.Errorf("inspect fulfillment: %w", err)
	}
	r.rows = rows
	return nil
}

type fulfillmentGroup struct{ change, gate, snapshot string }
type fulfillmentInventories map[fulfillmentGroup]enginehost.DiscoveryPass

func (m fulfillmentInventories) inventory(p *productionStages, r *fulfillmentReceiver) enginehost.DiscoveryPass {
	k := fulfillmentGroup{r.spec.Change, r.binding.Gate, r.spec.Snapshot}
	if _, ok := m[k]; !ok {
		m[k] = p.driver.NewInventory()
	}
	return m[k]
}

// A wake can follow an interrupted review or changed external inputs without
// changing a released revision. Only live, reviewed rows settle a receiver.
func (c *fulfillmentCollector) recheck(
	ctx context.Context,
	r *fulfillmentReceiver,
	checks fulfillmentInventories,
	identified map[string]error,
	hintOnly bool,
) (bool, error) {
	p := c.stages
	if err := r.inspect(ctx, p); err != nil {
		if errors.Is(err, store.ErrStaleFulfillmentSource) {
			return false, c.retire(ctx, r, err)
		}
		return false, err
	}
	// The previous pass may have retired this receiver's producer
	// after inspecting the borrower. Only live hints can skip discovery.
	if hintOnly {
		return false, nil
	}
	// The Director or agreement may have changed since publication. After
	// checking authority, resolve the current question once per Change.
	// A failure belongs to every receiver and cannot cause a sibling retry.
	if _, seen := identified[r.spec.Change]; !seen {
		identified[r.spec.Change] = p.prepareComparisons(ctx, *r.epic, r.spec)
	}
	if err := identified[r.spec.Change]; err != nil {
		return false, err
	}
	for _, row := range r.rows {
		if row.Key != r.auth.Access.Stage || !row.Resolved() {
			continue
		}
		err := p.checkReceiver(ctx, r.auth, row, checks.inventory(p, r))
		if err == nil {
			continue
		}
		if !errors.Is(err, proof.ErrStale) {
			return false, fmt.Errorf("%s: %w", row.Obligation, err)
		}
		return false, c.retire(ctx, r, err)
	}
	return len(r.missing()) > 0, nil
}

func (c *fulfillmentCollector) retire(ctx context.Context, r *fulfillmentReceiver, reason error) error {
	if err := c.stages.InvalidateStage(ctx, r.auth, r.auth.Access.Stage.Activation, reason.Error()); err != nil {
		return errors.Join(reason, err)
	}
	r.retired = true
	c.enqueue(false, r.spec.Change)
	return nil
}

// Resume before discovery. A previous attempt may finish its missing review
// without any new inventory, verifier selection or executor launch.
func (r *fulfillmentReceiver) resume(ctx context.Context, p *productionStages) error {
	auth := r.auth
	held, err := p.st.StageRunAuthoritiesFor(ctx, auth.Access.Stage, auth.Isolation)
	if err != nil {
		return fmt.Errorf("list fulfillment reservations: %w", err)
	}
	if len(held) == 0 {
		return nil
	}
	if err := resumeReservations(ctx, auth, held, p.host.proofRuns.Resume); err != nil {
		return fmt.Errorf("recover fulfillment: %w", err)
	}
	return r.inspect(ctx, p)
}

// Finish discovery before waiting for a verifier or an executor. Each pass
// has its own cache, including a fresh pass after any recovery work.
func (p *productionStages) collectClaims(ctx context.Context, pending, receivers []*fulfillmentReceiver) error {
	var due []*fulfillmentReceiver
	var gaps []error
	for _, r := range pending {
		if err := r.resume(ctx, p); errors.Is(err, errAssessmentStale) {
			return r.gap(err)
		} else if err != nil {
			gaps = append(gaps, r.gap(err))
		} else if len(r.missing()) != 0 {
			due = append(due, r)
		}
	}
	// A lone receiver has no sibling evidence to wait for or borrow. Keep
	// its inventory and mandatory selection together through reservation.
	if len(receivers) == 1 && len(due) == 1 {
		r := due[0]
		return r.finish(ctx, p, func([]proof.StageProgress) error {
			return p.driver.RunBinding(ctx, r.auth, r.spec, r.binding, *r.epic.ProofPin, r.claim, nil, r.rows)
		}, receivers)
	}
	inventories := make(fulfillmentInventories)
	var runs []func() error
	for _, r := range due {
		run, err := p.driver.PrepareBinding(
			ctx, r.auth, r.spec, r.binding, *r.epic.ProofPin, r.claim, nil, r.rows, inventories.inventory(p, r),
		)
		if err != nil {
			gaps = append(gaps, r.gap(err))
			continue
		}
		runs = append(runs, func() error { return r.finish(ctx, p, run, receivers) })
	}
	for _, run := range runs {
		err := run()
		gaps = append(gaps, err)
		// A stale assessment requeues the entire combination. No other receiver
		// in this pass can still ask a question on the old authority.
		if errors.Is(err, errAssessmentStale) {
			break
		}
	}
	return errors.Join(gaps...)
}

func (r *fulfillmentReceiver) finish(
	ctx context.Context,
	p *productionStages,
	run func([]proof.StageProgress) error,
	receivers []*fulfillmentReceiver,
) error {
	// Earlier receivers may have finished since discovery. Their rows
	// are lookup hints only. The ledger checks live ownership at use.
	var siblings []proof.StageProgress
	for _, other := range receivers {
		if other == r || other.spec.Change != r.spec.Change || other.binding.Gate != r.binding.Gate ||
			other.spec.Snapshot != r.spec.Snapshot {
			continue
		}
		for _, row := range other.rows {
			if row.Key == other.auth.Access.Stage && row.Disposition == proof.Settled {
				siblings = append(siblings, row)
			}
		}
	}
	if err := run(siblings); err != nil {
		return r.gap(err)
	}
	if err := r.inspect(ctx, p); err != nil {
		return r.gap(err)
	}
	if due := r.missing(); len(due) > 0 {
		return r.gap(fmt.Errorf("missing reviewed evidence for %v", due))
	}
	return nil
}

func (p *productionStages) checkReceiver(
	ctx context.Context, auth proof.RunAuthority, row proof.StageProgress, discovery enginehost.DiscoveryPass,
) error {
	services := p.host.proofRuns.Services
	// Bind the pass to a copy. Live execution and review keep their own resolver.
	if app, ok := services.Application.(enginehost.ProofApplicability); ok {
		app.Resolver = discovery
		services.Application = app
	}
	if ex := row.Exclusion; ex != nil {
		req := proof.InputRequest{Receiver: ex.Request.GetRequest().Receiver, Requested: ex.Manifest.GetManifest()}
		resolved, err := discovery.Resolve(ctx, auth, req)
		if err != nil {
			return fmt.Errorf("recheck exclusion: %w", err)
		}
		if !proto.Equal(resolved.Actual, req.Requested) ||
			!slices.Equal(resolved.Unknowns, req.Requested.GetCoverage().GetGaps()) {
			return proof.ErrStale
		}
		return nil
	}
	if row.Verdicts == nil {
		return proof.ErrUnavailable
	}
	if err := services.Application.Check(
		ctx,
		auth,
		auth.Access.Principal.ID,
		row.ApplicationID,
		row.Verdicts.Receiver,
	); err != nil {
		return fmt.Errorf("recheck application: %w", err)
	}
	return nil
}
