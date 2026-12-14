package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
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

type ProofRunLedger interface {
	ProofPredecessor(context.Context, string, string) (int64, error)
	ProofDelivery(context.Context, proof.RunAuthority, string, string) (*proof.Record, error)
	AppendAuthorizedProofs(context.Context, proof.Access, proof.Append) (proof.Receipt, error)
}

// ProofCoordinator is shared by every caller in a daemon. Operations wait for
// their own drivers. A join never inherits the joining caller's cancellation.
type ProofCoordinator struct {
	Services ProofRunServices
	Ledger   ProofRunLedger
	writes   sync.Mutex
	drivers  sync.Mutex
	active   map[proof.Fence]context.CancelFunc
}

var _ proof.Coordinator = (*ProofCoordinator)(nil)

type runDriver struct {
	host *ProofCoordinator
	auth proof.RunAuthority
	work proof.RunWork
}

func (d *runDriver) record(id, reason string, c *v1.ProofRecord_Consumer) *proof.Record {
	return &proof.Record{Version: proof.Version, Id: id, RequestId: id, Scope: c.Scope, Actor: d.auth.Access.Principal.ID, Reason: reason, State: v1.ProofRecord_OUTCOME_PENDING}
}

func (d *runDriver) event(ctx context.Context, records ...*proof.Record) (proof.RunEvent, error) {
	r := records[0]
	seq, err := d.host.Ledger.ProofPredecessor(ctx, r.Scope.Change, r.Id)
	if err != nil {
		return proof.RunEvent{}, err
	}
	return proof.RunEvent{Authority: d.auth, Fence: d.work.Fence, Write: proof.Append{Actor: d.auth.Access.Principal.ID, Scope: r.Scope, Previous: seq, WriteID: r.Id, Version: proof.Version, Records: records}}, nil
}

func (d *runDriver) execution(set proof.MemberSet) *proof.Record {
	req := d.record(set.RequestID, "Execute the approved members against the verified manifest", set.Inputs.Receiver)
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{Receiver: set.Inputs.Receiver, Operation: &v1.ProofRecord_Request_Execution{Execution: set.Execution}}}
	return req
}

func (d *runDriver) reserve(ctx context.Context, set proof.MemberSet) (proof.Reservation, error) {
	in, err := d.host.Services.Resolver.Resolve(ctx, d.auth, set.Inputs.InputRequest)
	if err != nil {
		return proof.Reservation{}, err
	}
	if !proto.Equal(in.Receiver, set.Inputs.Receiver) || !proto.Equal(in.Requested, set.Inputs.Requested) || !proto.Equal(in.Actual, set.Inputs.Actual) || !slices.Equal(in.Unknowns, set.Inputs.Unknowns) {
		return proof.Reservation{}, proof.ErrStale
	}
	d.host.writes.Lock()
	defer d.host.writes.Unlock()
	e, err := d.event(ctx, d.execution(set))
	if err != nil {
		return proof.Reservation{}, err
	}
	return d.host.Services.Ownership.ReserveOrJoin(ctx, e, set)
}

func (h *ProofCoordinator) Offer(ctx context.Context, auth proof.RunAuthority, sets []proof.MemberSet) ([]proof.RunWork, error) {
	work := make([]proof.RunWork, len(sets))
	errs := make([]error, len(sets))
	var wg sync.WaitGroup
	for i, set := range sets {
		wg.Go(func() {
			d := runDriver{host: h, auth: auth}
			res, err := d.reserve(ctx, set)
			if err == nil && res.Created {
				err = h.drive(ctx, auth, res.Work.Fence)
			}
			work[i], errs[i] = res.Work, err
		})
	}
	wg.Wait()
	return work, errors.Join(errs...)
}

func (h *ProofCoordinator) Resume(ctx context.Context, auth proof.RunAuthority) error {
	works, err := h.Services.Ownership.Recoverable(ctx, auth)
	if err != nil {
		return err
	}
	errs := make([]error, len(works))
	var wg sync.WaitGroup
	for i, w := range works {
		wg.Go(func() { errs[i] = h.drive(ctx, auth, w.Fence) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (h *ProofCoordinator) drive(ctx context.Context, auth proof.RunAuthority, f proof.Fence) error {
	h.drivers.Lock()
	if h.active == nil {
		h.active = make(map[proof.Fence]context.CancelFunc)
	}
	if h.active[f] != nil {
		h.drivers.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	h.active[f] = cancel
	h.drivers.Unlock()
	defer func() { cancel(); h.drivers.Lock(); delete(h.active, f); h.drivers.Unlock() }()
	d := runDriver{host: h, auth: auth, work: proof.RunWork{Fence: f}}
	if err := d.refresh(ctx); err != nil {
		return err
	}
	if d.work.Completed != nil {
		return d.deliver(ctx)
	}
	if d.work.State == "lost" {
		return d.recover(ctx, "lost")
	}
	if d.work.Attempt == nil {
		if err := d.start(ctx); err != nil {
			return err
		}
	}
	return d.observe(ctx)
}

func (d *runDriver) refresh(ctx context.Context) error {
	works, err := d.host.Services.Ownership.Recoverable(ctx, d.auth)
	if err != nil {
		return err
	}
	for _, w := range works {
		if w.Fence == d.work.Fence {
			d.work = w
			return nil
		}
	}
	return proof.ErrStale
}

func (d *runDriver) start(ctx context.Context) error {
	a, err := d.host.Services.Executor.Launch(ctx, d.auth, d.work)
	if err != nil {
		return err
	}
	if a.GetAttemptId() == "" || a.Generation != d.work.Generation {
		return proof.ErrStale
	}
	r := d.record(a.AttemptId, "Warden admitted the physical attempt", d.work.Source.Inputs.Receiver)
	r.RequestId = d.work.Source.RequestID
	r.Payload = &v1.ProofRecord_Attempt_{Attempt: a}
	if d.work.PriorAttemptID != "" {
		r.SupersedesIds = []string{d.work.PriorAttemptID}
	}
	d.host.writes.Lock()
	defer d.host.writes.Unlock()
	e, err := d.event(ctx, r)
	if err != nil {
		return err
	}
	if err := d.host.Services.Ownership.Start(ctx, e, a); err != nil {
		return err
	}
	d.work.Attempt = a
	return nil
}

func (d *runDriver) retain(ctx context.Context, record *proof.Record) error {
	if record.GetObservation().GetAttemptId() != d.work.Attempt.AttemptId || record.RequestId != d.work.Source.RequestID {
		return proof.ErrStale
	}
	r := proto.CloneOf(record)
	r.Actor = d.auth.Access.Principal.ID
	d.host.writes.Lock()
	defer d.host.writes.Unlock()
	e, err := d.event(ctx, r)
	if err != nil {
		return err
	}
	return d.host.Services.Ownership.Retain(ctx, e, r.Id, r.GetObservation())
}

func (d *runDriver) observe(ctx context.Context) error {
	ids := d.reports()
	if len(ids) == 0 {
		done, err := d.host.Services.Executor.Observe(ctx, d.auth, d.work, func(r *proof.Record) error { return d.retain(ctx, r) })
		if ctx.Err() != nil {
			return fmt.Errorf("observe proof: %w", ctx.Err())
		}
		if refreshErr := d.refresh(ctx); refreshErr != nil {
			return errors.Join(err, refreshErr)
		}
		if err != nil {
			return d.recover(ctx, err.Error())
		}
		ids = d.reports()
		if !proto.Equal(done.GetAttempt(), d.work.Attempt) || !slices.Equal(done.ObservationIds, ids) {
			return proof.ErrIntegrity
		}
	}
	if err := d.deliver(ctx); err != nil {
		return err
	}
	if len(d.work.Remaining) > 0 {
		return d.recover(ctx, "unresolved members")
	}
	return d.complete(ctx, ids)
}

func (d *runDriver) reports() []string {
	var ids []string
	for _, r := range d.work.Observations {
		if r.GetObservation().AttemptId == d.work.Attempt.AttemptId {
			ids = append(ids, r.Id)
		}
	}
	return ids
}

func (d *runDriver) complete(ctx context.Context, ids []string) error {
	w := d.work
	done := &v1.ProofRecord_Executed{Attempt: w.Attempt, ObservationIds: ids}
	choice := d.record(w.Source.RequestID+"/run", "Ran the approved selection through Warden", w.Source.Inputs.Receiver)
	choice.RequestId = w.Source.RequestID
	choice.Payload = &v1.ProofRecord_Decision_{Decision: &v1.ProofRecord_Decision{RequestRecordId: w.Source.RequestID, Operation: &v1.ProofRecord_Decision_Execution{Execution: &v1.ProofRecord_ExecutionDecision{Action: "run", Attempt: w.Attempt, Members: w.Source.Execution.Members}}}}
	result := d.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Execution{Execution: done}
	d.host.writes.Lock()
	e, err := d.event(ctx, choice, result)
	if err == nil {
		err = d.host.Services.Ownership.Complete(ctx, e, done)
	}
	d.host.writes.Unlock()
	if err != nil {
		return err
	}
	// A join may have committed between the final report and retirement.
	if err := d.refresh(ctx); err != nil {
		return err
	}
	return d.deliver(ctx)
}

func (d *runDriver) result(choice *proof.Record) *proof.Record {
	r := proto.CloneOf(choice)
	r.Id += "/result"
	r.Payload = &v1.ProofRecord_Result_{Result: &v1.ProofRecord_Result{DecisionId: choice.Id}}
	return r
}

// ProofRecipe resolves the authorized invocation, including any selected subset.
type ProofRecipe func(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error)

type proofChecks struct {
	*store.ProofRunStore
	recipe ProofRecipe
}

func NewProofCoordinator(st *store.Store, c *Captures, recipe ProofRecipe, resolver proof.InputResolver, model proof.Responder) *ProofCoordinator {
	checks := &proofChecks{&store.ProofRunStore{Ledger: st}, recipe}
	return &ProofCoordinator{Ledger: st, Services: ProofRunServices{
		Ownership: checks, Resolver: resolver, Model: model,
		Executor:    &ProofPhysical{Store: checks, Captures: c},
		Application: ProofApplicability{Store: st, Resolver: resolver, Model: model},
	}}
}

// ProofRunAccess binds an already authenticated daemon session to the same
// scope checks as the inspection service.
func ProofRunAccess(st *store.Store, session string) proof.Access {
	return proof.Access{Principal: proof.Principal{Kind: "session", ID: session}, Authorizer: &proofService{store: st}}
}

func (p *proofChecks) ProofCheck(ctx context.Context, auth proof.RunAuthority, w proof.RunWork) (ProofCheck, ProofPlacement, error) {
	var saved ProofPlacement
	spec, err := p.recipe(ctx, auth, w)
	if err != nil {
		return spec, saved, err
	}
	spec.RunID = w.WardenRequest
	data, err := p.Ledger.ProofPlacement(ctx, w.Fence)
	if err != nil {
		return spec, saved, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &saved); err != nil {
			return spec, saved, fmt.Errorf("read placement: %w", err)
		}
	}
	return spec, saved, nil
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

func (p *proofChecks) BindProofCheck(ctx context.Context, f proof.Fence, prev, next ProofPlacement) error {
	before, err := placementBytes(prev)
	if err != nil {
		return err
	}
	after, err := placementBytes(next)
	if err != nil {
		return err
	}
	a := next.Current
	if len(a.Consumers) == 0 || a.Run != a.WardenRequest {
		return proof.ErrForbidden
	}
	owner := a.Consumers[0]
	row := next.Row
	row.Host, row.Grant, row.Holder, row.Started = a.Host, next.Fence.GrantID, next.Holder, row.Created
	run := store.EvidenceRun{ID: a.Run, Item: owner.Requirement, Phase: owner.Phase, Spec: captureItem(row, nil)}
	if owner.Task != "" {
		run.Item = owner.Task
	}
	return p.Ledger.BindProofPlacement(ctx, f, before, after, row, run)
}

func (p *proofChecks) KeepProofCapture(ctx context.Context, f proof.Fence, saved ProofPlacement, end store.EvidenceCapture) error {
	data, err := placementBytes(saved)
	if err != nil {
		return err
	}
	return p.Ledger.KeepProofCapture(ctx, f, data, saved.Current.Capture, saved.Current.Run, end)
}
