package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofRunServices is an explicit construction seam, independent of Serve.
// A test can replace any single service without launching physical work.
type ProofRunServices struct {
	Coordinator proof.Coordinator
	Ownership   proof.OwnershipStore
	Executor    proof.PhysicalExecutor
	Resolver    proof.InputResolver
	Model       proof.Responder
	Application proof.ApplicationService
}

// StagedProofRuns installs no workers or routes.
func StagedProofRuns() ProofRunServices {
	off := proof.UnavailableRuns{}
	return ProofRunServices{
		Coordinator: off,
		Ownership:   off,
		Executor:    off,
		Resolver:    off,
		Model:       off,
		Application: off,
	}
}

// ProofRunLedger provides fenced writes and idempotent delivery reads.
type ProofRunLedger interface {
	ProofPredecessor(context.Context, string, string) (int64, error)
	ProofDelivery(context.Context, proof.RunAuthority, string, string) (*proof.Record, error)
	AppendAuthorizedProofs(context.Context, proof.Access, proof.Append) (proof.Receipt, error)
}

// ProofCoordinator is shared by every caller in attempt daemon. Operations wait for
// their own drivers. A join never inherits the joining caller's cancellation.
type ProofCoordinator struct {
	sweepRetired  func(context.Context) error
	subscriptions checkSubscriptions
	// WakeChecks schedules the waiting Changes on the existing flow runner.
	WakeChecks func([]string)
	// Release, when set, is the only judge of release claims: every release assessment goes to this integrated
	// review, grouped per Drive. The production controller installs one.
	Release    ReleaseJudge
	Services   ProofRunServices
	Ledger     ProofRunLedger
	Logger     *slog.Logger
	writes     sync.Mutex
	writing    map[string]chan struct{}
	drivers    sync.Mutex
	active     map[proof.Fence]*proofDrive
	recovering map[releaseRecovery]chan struct{}
}

var _ proof.Coordinator = (*ProofCoordinator)(nil)

// NewProofCoordinator connects the ownership ledger, executor and receiving services.
func NewProofCoordinator(
	st *store.Store,
	captures *Captures,
	recipe ProofRecipe,
	resolver proof.InputResolver,
	model proof.Responder,
) *ProofCoordinator {
	checks := &proofChecks{&store.ProofRunStore{Ledger: st}, recipe}
	h := &ProofCoordinator{Ledger: st, Services: ProofRunServices{
		Ownership: checks, Resolver: resolver, Model: model,
		Executor: &ProofPhysical{Store: checks, Captures: captures},
	}}
	if captures != nil {
		h.sweepRetired = captures.SweepRetiredProofs
	}
	h.Services.Application = ProofApplicability{Store: st, Resolver: resolver, Model: model, coordinator: h}
	return h
}

// LogProofTime records wall time without sending proof content to the log.
func (h *ProofCoordinator) LogProofTime(change, phase, id string, start time.Time) {
	if h != nil && h.Logger != nil {
		h.Logger.Info("proof timing", "change", change, "phase", phase, "id", id, "elapsed", time.Since(start))
	}
}

// Proof predecessors are local to a Change. Queue only the read of the
// predecessor and its fenced write. A waiter never holds the queue mutex.
func (h *ProofCoordinator) lockChange(change string) func() {
	queued := time.Now()
	done := make(chan struct{})
	h.writes.Lock()
	if h.writing == nil {
		h.writing = make(map[string]chan struct{})
	}
	prev := h.writing[change]
	h.writing[change] = done
	h.writes.Unlock()
	if prev != nil {
		<-prev
	}
	acquired := time.Now()
	return func() {
		h.writes.Lock()
		if h.writing[change] == done {
			delete(h.writing, change)
		}
		close(done)
		h.writes.Unlock()
		if h.Logger != nil {
			h.Logger.Info(
				"proof timing",
				"change",
				change,
				"phase",
				"commit",
				"wait",
				acquired.Sub(queued),
				"elapsed",
				time.Since(acquired),
			)
		}
	}
}

type runDriver struct {
	host *ProofCoordinator
	auth proof.RunAuthority
	work proof.RunWork
}

func (driver *runDriver) record(id, reason string, consumer *v1.ProofRecord_Consumer) *proof.Record {
	return &proof.Record{
		Version:   proof.Version,
		Id:        id,
		RequestId: id,
		Scope:     consumer.Scope,
		Actor:     driver.auth.Access.Principal.ID,
		Reason:    reason,
		State:     v1.ProofRecord_OUTCOME_PENDING,
	}
}

func (driver *runDriver) event(ctx context.Context, records ...*proof.Record) (proof.RunEvent, error) {
	rec := records[0]
	write := rec.Id
	if key := driver.auth.Access.Stage.Key(); key != "" {
		write = "proof-stage/" + key + "/" + write
	}
	seq, err := driver.host.Ledger.ProofPredecessor(ctx, rec.Scope.Change, write)
	if err != nil {
		return proof.RunEvent{}, fmt.Errorf("read proof fence: %w", err)
	}
	return proof.RunEvent{
		Authority: driver.auth,
		Fence:     driver.work.Fence,
		Write: proof.Append{
			Actor:    driver.auth.Access.Principal.ID,
			Scope:    rec.Scope,
			Previous: seq,
			WriteID:  rec.Id,
			Version:  proof.Version,
			Records:  records,
		},
	}, nil
}

func (driver *runDriver) execution(set proof.MemberSet) *proof.Record {
	req := driver.record(
		set.RequestID,
		"Execute the approved members against the verified manifest",
		set.Inputs.Receiver,
	)
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  set.Inputs.Receiver,
			Operation: &v1.ProofRecord_Request_Execution{Execution: set.Execution},
		},
	}
	return req
}

func (driver *runDriver) reserve(
	ctx context.Context,
	set proof.MemberSet,
	inventory *RecipeInventory,
) (proof.Reservation, error) {
	// Only the reservation resolver sees the completed inventory. Ownership,
	// launch and both sides of judgment use the original context.
	probe := inventory.reservationContext(probeFor(ctx, "reservation"), driver.auth)
	in, err := driver.host.Services.Resolver.Resolve(probe, driver.auth, set.Inputs.InputRequest)
	if err != nil {
		return proof.Reservation{}, fmt.Errorf("resolve inputs: %w", err)
	}
	if !proto.Equal(in.Receiver, set.Inputs.Receiver) || !proto.Equal(in.Requested, set.Inputs.Requested) ||
		!proto.Equal(in.Actual, set.Inputs.Actual) ||
		!slices.Equal(in.Unknowns, set.Inputs.Unknowns) {
		return proof.Reservation{}, proof.ErrStale
	}
	defer driver.host.lockChange(set.Inputs.Receiver.Scope.Change)()
	e, err := driver.event(ctx, driver.execution(set))
	if err != nil {
		return proof.Reservation{}, err
	}
	reservation, err := driver.host.Services.Ownership.ReserveOrJoin(ctx, e, set)
	if err != nil {
		return reservation, fmt.Errorf("reserve proof: %w", err)
	}
	return reservation, nil
}

// Offer reserves independent selections and drives each new reservation.
func (h *ProofCoordinator) Offer(
	ctx context.Context,
	auth proof.RunAuthority,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	return h.offer(ctx, auth, sets, nil)
}

func (h *ProofCoordinator) offer(
	ctx context.Context, auth proof.RunAuthority, sets []proof.MemberSet, inventory *RecipeInventory,
) ([]proof.RunWork, error) {
	work := make([]proof.RunWork, len(sets))
	errs := make([]error, len(sets))
	var wg sync.WaitGroup
	for i, set := range sets {
		wg.Go(func() {
			driver := runDriver{host: h, auth: auth}
			res, err := driver.reserve(ctx, set, inventory)
			if err == nil && res.Created {
				err = h.drive(inventory.launchContext(ctx, auth, res.Work.Fence), auth, res.Work.Fence)
			}
			work[i], errs[i] = res.Work, err
		})
	}
	wg.Wait()
	return work, deliveryErrors(errors.Join(errs...))
}

// Resume reclaims authorized work and finishes pending deliveries.
func (h *ProofCoordinator) Resume(ctx context.Context, auth proof.RunAuthority) error {
	return h.resume(ctx, auth, false)
}

// ResumeStartup runs alongside the first pass of all open Changes. The merge
// runner owns new starts so it can reconcile or retire a refused take_main
// before the sweep launches every outstanding reservation.
func (h *ProofCoordinator) ResumeStartup(ctx context.Context, auth proof.RunAuthority) error {
	return h.resume(ctx, auth, auth.Access.Stage.Stage == store.TakeMainKind)
}

func (h *ProofCoordinator) resume(ctx context.Context, auth proof.RunAuthority, placedOnly bool) error {
	works, err := h.Services.Ownership.Recoverable(ctx, auth)
	if err != nil {
		return fmt.Errorf("resume ownership: %w", err)
	}
	held := make([]heldRun, len(works))
	for i, work := range works {
		held[i] = heldRun{auth: auth, work: work}
	}
	return h.driveHeld(ctx, auth, held, placedOnly)
}

// heldRun is one recoverable run and the authority that holds it.
type heldRun struct {
	auth proof.RunAuthority
	work proof.RunWork
}

// driveHeld drives every held run at once. When the integrated release review judges auth's stage, the claims
// the runs deliver join one review under auth, as the claims of one Drive do. Every other stage drives as before.
func (h *ProofCoordinator) driveHeld(
	ctx context.Context,
	auth proof.RunAuthority,
	held []heldRun,
	placedOnly bool,
) error {
	group := h.heldGroup(ctx, auth, held)
	errs := make([]error, len(held))
	var wg sync.WaitGroup
	for i, run := range held {
		obligations := ownerObligations(run.work)
		scoped := group.scope(ctx, obligations)
		wg.Go(func() {
			// A run that ends without delivering a claim must never hold its siblings' review.
			defer group.leave(obligations)
			if placedOnly && neverStarted(run.work) {
				unplaced, readErr := h.noPlacement(ctx, run.work.Fence)
				if readErr != nil || unplaced {
					errs[i] = readErr
					return
				}
			}
			errs[i] = h.drive(scoped, run.auth, run.work.Fence)
		})
	}
	wg.Wait()
	group.wait()
	return deliveryErrors(errors.Join(errs...))
}

type proofDrive struct {
	stage  proof.StageKey
	actor  string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// When a gate re-enters its own stage while startup recovery is driving it,
// delivery must finish before the gate inspects progress. Independent callers
// still coalesce without receiving another principal's result.
func (d *proofDrive) join(ctx context.Context, auth proof.RunAuthority) error {
	if d.stage.Stage == "" || d.stage != auth.Access.Stage || d.actor != auth.Access.Principal.ID {
		return nil
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for proof delivery: %w", ctx.Err())
	case <-d.done:
		return d.err
	}
}

func (h *ProofCoordinator) drive(ctx context.Context, auth proof.RunAuthority, fence proof.Fence) (driveErr error) {
	h.drivers.Lock()
	if h.active == nil {
		h.active = make(map[proof.Fence]*proofDrive)
	}
	if running := h.active[fence]; running != nil {
		h.drivers.Unlock()
		// The running drive delivers this run's claims under its own context, so none of them can reach the release
		// review this caller's launch belongs to. Leave it before waiting: one review must never wait on another.
		leaveReleaseScope(ctx)
		return running.join(ctx, auth)
	}
	ctx, cancel := context.WithCancel(ctx)
	current := &proofDrive{
		stage:  auth.Access.Stage,
		actor:  auth.Access.Principal.ID,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	h.active[fence] = current
	h.drivers.Unlock()
	defer func() {
		cancel()
		h.drivers.Lock()
		delete(h.active, fence)
		current.err = driveErr
		close(current.done)
		h.drivers.Unlock()
		h.finishCheck(fence)
	}()
	driver := runDriver{host: h, auth: auth, work: proof.RunWork{Fence: fence}}
	if err := driver.refresh(ctx); err != nil {
		return err
	}
	if driver.work.Completed != nil {
		return deliveryErrors(driver.deliverReports(ctx))
	}
	if driver.work.State == "lost" {
		return driver.recover(ctx, "lost")
	}
	if driver.work.Attempt == nil {
		if err := driver.start(ctx); err != nil {
			return driver.retireUnstartable(ctx, err)
		}
	}
	return driver.observe(ctx)
}

func (driver *runDriver) refresh(ctx context.Context) error {
	work, err := driver.host.Services.Ownership.RecoverableRun(ctx, driver.auth, driver.work.Fence)
	if err != nil {
		return fmt.Errorf("refresh ownership: %w", err)
	}
	if work.Fence != driver.work.Fence {
		return proof.ErrStale
	}
	driver.work = work
	return nil
}

func (driver *runDriver) start(ctx context.Context) error {
	attempt, err := driver.host.Services.Executor.Launch(ctx, driver.auth, driver.work)
	if err != nil {
		return fmt.Errorf("launch proof: %w", err)
	}
	if attempt.GetAttemptId() == "" || attempt.Generation != driver.work.Generation {
		return proof.ErrStale
	}
	reason := "Warden admitted the physical attempt"
	if attempt.WardenRequest == "" {
		reason = "Broker admitted the physical attempt"
	}
	rec := driver.record(attempt.AttemptId, reason, driver.work.Source.Inputs.Receiver)
	rec.RequestId = driver.work.Source.RequestID
	rec.Payload = &v1.ProofRecord_Attempt_{Attempt: attempt}
	if driver.work.PriorAttemptID != "" {
		rec.SupersedesIds = []string{driver.work.PriorAttemptID}
	}
	defer driver.host.lockChange(rec.Scope.Change)()
	e, err := driver.event(ctx, rec)
	if err != nil {
		return err
	}
	if err = driver.host.Services.Ownership.Start(ctx, e, attempt); err != nil {
		return fmt.Errorf("start proof: %w", err)
	}
	driver.work.Attempt = attempt
	return nil
}

func (driver *runDriver) retain(ctx context.Context, record *proof.Record) error {
	if record.GetObservation().GetAttemptId() != driver.work.Attempt.AttemptId ||
		record.RequestId != driver.work.Source.RequestID {
		return proof.ErrStale
	}
	rec := proto.CloneOf(record)
	rec.Actor = driver.auth.Access.Principal.ID
	defer driver.host.lockChange(rec.Scope.Change)()
	e, err := driver.event(ctx, rec)
	if err != nil {
		return err
	}
	if err = driver.host.Services.Ownership.Retain(ctx, e, rec.Id, rec.GetObservation()); err != nil {
		return fmt.Errorf("retain observation: %w", err)
	}
	return nil
}

// observe settles an attempt. A fresh attempt runs Observe first, which retains its observation. Either way settle then
// cleans the attempt and delivers its reports.
func (driver *runDriver) observe(ctx context.Context) error {
	ids := driver.reports()
	if len(ids) == 0 {
		return driver.observeFresh(ctx)
	}
	return driver.settle(ctx, ids)
}

func (driver *runDriver) observeFresh(ctx context.Context) error {
	start := time.Now()
	done, err := driver.host.Services.Executor.Observe(
		ctx,
		driver.auth,
		driver.work,
		func(rec *proof.Record) error { return driver.retain(ctx, rec) },
	)
	driver.host.LogProofTime(
		driver.work.Source.Inputs.Receiver.GetScope().GetChange(),
		"observe",
		driver.work.WorkID,
		start,
	)
	if ctx.Err() != nil {
		return fmt.Errorf("observe proof: %w", ctx.Err())
	}
	if refreshErr := driver.refresh(ctx); refreshErr != nil {
		return errors.Join(err, refreshErr)
	}
	if err != nil {
		return driver.recover(ctx, err.Error())
	}
	ids := driver.reports()
	if !proto.Equal(done.GetAttempt(), driver.work.Attempt) || !slices.Equal(done.ObservationIds, ids) {
		return proof.ErrIntegrity
	}
	return driver.settle(context.WithValue(ctx, capturedReports{}, ids), ids)
}

// settle cleans the retained attempt, delivers its reports, and completes the attempt once nothing remains unresolved.
// Delivery runs whatever cleanup returns. A failed cleanup is not a recovery question: the run stays open and the error
// is returned, so the next resume or restart cleans again before it completes.
func (driver *runDriver) settle(ctx context.Context, ids []string) error {
	cleanErr := driver.clean(ctx)
	if err := deliveryErrors(driver.deliverReports(ctx)); err != nil {
		return errors.Join(cleanErr, err)
	}
	if cleanErr != nil {
		return cleanErr
	}
	if len(driver.work.Remaining) > 0 {
		return driver.recover(ctx, "unresolved members")
	}
	return driver.complete(ctx, ids)
}

// clean finishes the physical cleanup of a retained attempt. It is bounded, safe to repeat, and never runs the command.
func (driver *runDriver) clean(ctx context.Context) error {
	if err := driver.host.Services.Executor.Clean(ctx, driver.auth, driver.work); err != nil {
		return fmt.Errorf("clean proof: %w", err)
	}
	return nil
}

func (driver *runDriver) reports() []string {
	var ids []string
	for _, rec := range driver.work.Observations {
		if rec.GetObservation().AttemptId == driver.work.Attempt.AttemptId {
			ids = append(ids, rec.Id)
		}
	}
	return ids
}

func (driver *runDriver) complete(ctx context.Context, ids []string) error {
	work := driver.work
	done := &v1.ProofRecord_Executed{Attempt: work.Attempt, ObservationIds: ids}
	reason := "Ran the approved selection through Warden"
	if work.Attempt.GetWardenRequest() == "" {
		reason = "Ran the approved selection through the grants broker"
	}
	choice := driver.record(
		work.Source.RequestID+"/run",
		reason,
		work.Source.Inputs.Receiver,
	)
	choice.RequestId = work.Source.RequestID
	choice.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: work.Source.RequestID,
			Operation: &v1.ProofRecord_Decision_Execution{
				Execution: &v1.ProofRecord_ExecutionDecision{
					Action:  "run",
					Attempt: work.Attempt,
					Members: work.Source.Execution.Members,
				},
			},
		},
	}
	result := driver.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Execution{Execution: done}
	unlock := driver.host.lockChange(choice.Scope.Change)
	e, err := driver.event(ctx, choice, result)
	if err == nil {
		err = driver.host.Services.Ownership.Complete(ctx, e, done)
	}
	unlock()
	if err != nil {
		return fmt.Errorf("complete proof: %w", err)
	}
	// A join may have committed between the final report and retirement.
	if refreshErr := driver.refresh(ctx); refreshErr != nil {
		return refreshErr
	}
	return deliveryErrors(driver.deliverReports(ctx))
}

func (driver *runDriver) result(choice *proof.Record) *proof.Record {
	rec := proto.CloneOf(choice)
	rec.Id += "/result"
	rec.Payload = &v1.ProofRecord_Result_{Result: &v1.ProofRecord_Result{DecisionId: choice.Id}}
	return rec
}

// ProofRecipe resolves the authorized invocation, including any selected subset.
type ProofRecipe func(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error)

type proofChecks struct {
	*store.ProofRunStore
	recipe ProofRecipe
}

// ProofRunAccess binds an already authenticated daemon session to the same
// scope checks as the inspection service.
func ProofRunAccess(st *store.Store, session string) proof.Access {
	return proof.Access{
		Principal:  proof.Principal{Kind: contractBySession, ID: session},
		Authorizer: &proofService{store: st},
	}
}

func (p *proofChecks) ProofCheck(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
) (ProofCheck, ProofPlacement, error) {
	var spec ProofCheck
	saved, err := p.SavedPlacement(ctx, work.Fence)
	if err != nil {
		return spec, saved, err
	}
	if saved.Initial != nil {
		if work.Attempt == nil && len(work.OriginalConsumers) != 0 {
			saved, err = p.narrowPlacement(ctx, work, saved)
			if err != nil {
				return spec, saved, err
			}
		}
		work.Attempt = saved.Initial
	}
	spec, err = p.recipe(ctx, auth, work)
	if err != nil {
		return spec, saved, err
	}
	spec.RunID = work.WardenRequest
	return spec, saved, nil
}

// SavedPlacement reads the checkpoint of a fence and verifies that the capture, run and holder it names still match.
// An empty checkpoint means the reservation has never crossed the pre-launch checkpoint.
func (p *proofChecks) SavedPlacement(ctx context.Context, fence proof.Fence) (ProofPlacement, error) {
	var saved ProofPlacement
	data, err := p.Ledger.ProofPlacement(ctx, fence)
	if err != nil {
		return saved, fmt.Errorf("load placement: %w", err)
	}
	if len(data) == 0 {
		return saved, nil
	}
	if err = json.Unmarshal(data, &saved); err != nil {
		return saved, fmt.Errorf("read placement: %w", err)
	}
	if verifyErr := p.verifyCapture(ctx, saved, fence); verifyErr != nil {
		return saved, verifyErr
	}
	return saved, nil
}

// MarkCleaned records a finished cleanup in the exact checkpoint it started from.
func (p *proofChecks) MarkCleaned(ctx context.Context, fence proof.Fence, prev, next ProofPlacement) error {
	before, err := placementBytes(prev)
	if err != nil {
		return err
	}
	after, err := placementBytes(next)
	if err != nil {
		return err
	}
	if err = p.Ledger.MarkProofCleaned(
		ctx,
		fence,
		prev.Current.GetRun(),
		prev.Current.GetCapture(),
		before,
		after,
	); err != nil {
		return fmt.Errorf("mark cleanup: %w", err)
	}
	return nil
}

func (p *proofChecks) verifyCapture(ctx context.Context, saved ProofPlacement, fence proof.Fence) error {
	attempt := saved.Current
	if !saved.validFence(fence) {
		return proof.ErrStale
	}
	row, err := p.Ledger.Capture(ctx, attempt.Capture)
	if err != nil {
		return fmt.Errorf("read proof capture: %w", err)
	}
	if row.Host != attempt.Host || row.Holder != saved.Holder || row.Grant != saved.grantID() ||
		row.Runner != saved.Runner ||
		!slices.Equal(row.Briefs, []string{attempt.Run}) ||
		!slices.Equal(row.Argv, saved.Actual.GetArgv()) {
		return proof.ErrStale
	}
	run, err := p.Ledger.EvidenceRun(ctx, attempt.Run)
	if err != nil {
		return fmt.Errorf("read proof run: %w", err)
	}
	if run.Capture != row.ID || run.Epic != row.Epic || run.Revision != row.Commit {
		return proof.ErrStale
	}
	return nil
}

func (p *proofChecks) verifyGrant(ctx context.Context, next ProofPlacement) error {
	if next.Broker == nil {
		return nil
	}
	rows, err := p.Ledger.Grants(ctx)
	if err != nil {
		return fmt.Errorf("read proof grant: %w", err)
	}
	for _, row := range rows {
		if row.ID != next.Broker.Grant {
			continue
		}
		if row.Host != next.Origin || row.Holder != next.Holder || row.Kind != string(grants.KindCapture) ||
			!slices.EqualFunc(row.Members, next.Broker.Members, func(a store.GrantMember, b brokerMember) bool {
				return a.Host == b.Host && a.Pool == b.Pool && a.Member == b.Name
			}) || !slices.Equal(row.Command, next.command) {
			return proof.ErrStale
		}
		return nil
	}
	return proof.ErrStale
}

func placementBytes(p ProofPlacement) ([]byte, error) {
	if p.Initial == nil {
		return nil, nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode placement: %w", err)
	}
	return b, nil
}

func (p *proofChecks) BindProofCheck(ctx context.Context, fence proof.Fence, prev, next ProofPlacement) error {
	before, err := placementBytes(prev)
	if err != nil {
		return err
	}
	after, err := placementBytes(next)
	if err != nil {
		return err
	}
	attempt := next.Current
	if len(attempt.GetConsumers()) == 0 || attempt.Consumers[0] == nil || !next.authorized() ||
		(next.Broker == nil && attempt.Run != attempt.WardenRequest) ||
		attempt.Generation != fence.Generation ||
		attempt.Capture != next.Row.ID ||
		attempt.AttemptId != next.Row.ID ||
		attempt.Run == "" {
		return proof.ErrForbidden
	}
	if verifyErr := p.verifyGrant(ctx, next); verifyErr != nil {
		return verifyErr
	}
	owner := attempt.Consumers[0]
	row := next.Row
	row.Host, row.Grant, row.Holder, row.Started = attempt.Host, next.grantID(), next.Holder, row.Created
	run := store.EvidenceRun{ID: attempt.Run, Item: owner.Requirement, Phase: owner.Phase, Spec: captureItem(row, nil)}
	if owner.Task != "" {
		run.Item = owner.Task
	}
	if err = p.Ledger.BindProofPlacement(ctx, fence, before, after, row, run); err != nil {
		return fmt.Errorf("bind placement: %w", err)
	}
	return nil
}

func (p *proofChecks) KeepProofCapture(
	ctx context.Context,
	fence proof.Fence,
	saved ProofPlacement,
	end store.EvidenceCapture,
) error {
	if err := p.verifyCapture(ctx, saved, fence); err != nil {
		return err
	}
	data, err := placementBytes(saved)
	if err != nil {
		return err
	}
	if err = p.Ledger.KeepProofCapture(ctx, fence, data, saved.Current.Capture, saved.Current.Run, end); err != nil {
		return fmt.Errorf("keep proof: %w", err)
	}
	return nil
}

func (saved ProofPlacement) validFence(fence proof.Fence) bool {
	attempt := saved.Current
	return saved.authorized() && attempt.Generation == fence.Generation && attempt.Capture != "" &&
		attempt.AttemptId == attempt.Capture &&
		attempt.Run != ""
}
