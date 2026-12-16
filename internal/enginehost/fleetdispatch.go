package enginehost

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetTransportFactory binds installation-owned paths and bootstrap custody.
// The journal, endpoints, owner handoff and completion authority must come
// from the same restored controller. No caller-supplied dialer or writer.
func FleetTransportFactory(
	config ft.ExecutorConfig,
) func(context.Context, FleetAdapters, grants.FleetCompletion) (FleetTransport, error) {
	return func(_ context.Context, ports FleetAdapters, end grants.FleetCompletion) (FleetTransport, error) {
		if ports.Store == nil || missingFleetPort(ports.Work) || missingFleetPort(ports.Site) ||
			missingFleetPort(ports.Owner) ||
			missingFleetPort(end) ||
			missingFleetPort(ports.Clock) {
			return nil, fleet.ErrRulingsUnavailable
		}
		dispatch := &fleetDispatch{
			ports:   ports,
			end:     end,
			restore: ports.Store.RestoreFleet,
			active:  make(map[ft.Key]*fleetSubscription),
		}
		cfg := config
		cfg.Hooks, cfg.Journal, cfg.Authority, cfg.Destruction = ports.Hooks, ports.Store, ports.Site, ports.Provider.Destruction
		cfg.Owner, cfg.LocalSession, cfg.Publish = ports.Owner, nil, dispatch.publish
		work, ok := ports.Work.(interface {
			sourceBuilder() ft.BindingBuilder
		})
		if !ok {
			return nil, fleet.ErrRulingsUnavailable
		}
		controller, err := ft.NewManagedExecutor(cfg, ports.Work, work.sourceBuilder())
		if err != nil {
			return nil, fmt.Errorf("bind managed executor: %w", err)
		}
		dispatch.RecoverableController = controller
		return dispatch, nil
	}
}

type fleetDispatch struct {
	ft.RecoverableController
	ports   FleetAdapters
	end     grants.FleetCompletion
	restore func(context.Context) (store.FleetRestore, error)
	mu      sync.Mutex
	active  map[ft.Key]*fleetSubscription
	closed  bool
}

// BindCompletion forwards the recovery handshake hidden by RecoverableController.
func (d *fleetDispatch) BindCompletion(port ft.Completion) error {
	journal, ok := d.RecoverableController.(*ft.JournalController)
	if !ok || journal == nil {
		return fleet.ErrRulingsUnavailable
	}
	if err := journal.BindCompletion(port); err != nil {
		return fmt.Errorf("bind journal completion: %w", err)
	}
	return nil
}

type fleetSubscription struct {
	cancel        context.CancelFunc
	drained, done chan struct{}
	restartable   bool
	stop          chan stopReturn
}

type stopReturn struct {
	committed ft.Committed
	err       error
}

func transportKey(f fleet.AttemptFence) ft.Key {
	return ft.Key{RequestID: f.RequestID, AttemptID: f.AttemptID}
}

func (d *fleetDispatch) subscribe(
	ctx context.Context,
	key ft.Key,
	restartable bool,
) (context.Context, *fleetSubscription, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.active[key] != nil || ctx.Err() != nil {
		return nil, nil, errors.Join(ctx.Err(), fleet.ErrRulingsUnavailable)
	}
	watch, cancel := context.WithCancel(ctx)
	sub := &fleetSubscription{
		cancel:      cancel,
		drained:     make(chan struct{}),
		done:        make(chan struct{}),
		restartable: restartable,
	}
	d.active[key] = sub
	return watch, sub, nil
}

// A stop that won custody must drain the old import before it can collect
// the final receipt. Deliver that same committed return to the waiting gate.
func (d *fleetDispatch) finish(
	key ft.Key,
	sub *fleetSubscription,
	commit ft.Committed,
	err error,
) (ft.Committed, error) {
	sub.cancel()
	d.mu.Lock()
	close(sub.drained)
	stop := sub.stop
	if stop == nil {
		delete(d.active, key)
	}
	d.mu.Unlock()
	if stop != nil {
		outcome := <-stop
		commit, err = outcome.committed, outcome.err
		d.mu.Lock()
		delete(d.active, key)
		d.mu.Unlock()
	}
	close(sub.done)
	return commit, err
}

func (d *fleetDispatch) Close() {
	d.mu.Lock()
	d.closed = true
	pending := make([]*fleetSubscription, 0, len(d.active))
	for _, s := range d.active {
		s.cancel()
		pending = append(pending, s)
	}
	d.mu.Unlock()
	for _, s := range pending {
		<-s.done
	}
}

// Locate the exact original board/ruling pair through the lease. Snapshot
// and decision IDs are queue IDs, not their per-request R1 record IDs.
func transportGrant(history fleet.History, use fleet.Use) (ft.Grant, error) {
	owner := use.Attempt
	if history.Request.GetRequestId() != owner.RequestID || !matchesUse(use, owner.RequestID, owner.GrantID) ||
		history.ValidateLinks() != nil {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	records := make(map[string]*fv.FleetRecord, len(history.Records))
	for _, r := range history.Records {
		if records[r.RecordId] != nil {
			return ft.Grant{}, fleet.ErrStaleRuling
		}
		records[r.RecordId] = r
	}
	lease, attempt := records[owner.LeaseID], records[owner.AttemptID]
	body := lease.GetLease()
	ruling := records[body.GetRulingId()]
	board := records[ruling.GetRuling().GetBoardId()]
	if !leaseMatches(body, use) || attempt.GetAttempt().GetLeaseId() != owner.LeaseID ||
		ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT || board.GetBoard() == nil ||
		use.Snapshot.Generation < 0 || board.GetBoard().Generation != uint64(max(0, use.Snapshot.Generation)) {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	return ft.Grant{Request: history.Request, Board: board, Ruling: ruling, Lease: lease, Attempt: attempt}, nil
}

func leaseMatches(body *fv.FleetLease, use fleet.Use) bool {
	owner := use.Attempt
	return body != nil && !body.Released && body.GrantId == owner.GrantID && body.HolderId == owner.HolderID &&
		proto.Equal(body.Machine, owner.Machine) &&
		slices.Equal(body.DeviceIds, use.Placement.DeviceIDs)
}

func exactUse(got, want fleet.Use) bool {
	return sameFence(got.Attempt, want.Attempt) && got.Snapshot == want.Snapshot && got.DecisionID == want.DecisionID &&
		got.Version == want.Version &&
		got.Placement.RouteID == want.Placement.RouteID &&
		got.Placement.HolderID == want.Placement.HolderID &&
		proto.Equal(got.Placement.Destination, want.Placement.Destination) &&
		slices.Equal(got.Placement.DeviceIDs, want.Placement.DeviceIDs) &&
		slices.Equal(got.Placement.Members, want.Placement.Members)
}

func (d *fleetDispatch) grant(ctx context.Context, use fleet.Use) (ft.Grant, error) {
	state, err := d.restore(ctx)
	if err != nil {
		return ft.Grant{}, fmt.Errorf("read managed reservation: %w", err)
	}
	for _, history := range state.Histories {
		owner, _ := store.FleetOwner(history)
		if sameFence(owner, use.Attempt) && exactUse(grants.RestoredUse(state, owner), use) {
			return transportGrant(history, use)
		}
	}
	return ft.Grant{}, fleet.ErrStaleRuling
}

func (d *fleetDispatch) revalidate(ctx context.Context, run FleetRun, grant ft.Grant) (FleetProvenance, error) {
	use, inv := run.Reservation.Use, run.Invocation
	if inv.GrantID != use.Attempt.GrantID || run.Binding.RequestID != use.Attempt.RequestID ||
		!slices.Equal(inv.Argv, run.Binding.Argv) ||
		d.ports.Work.Revalidate(ctx, run.Binding, grant.Request) != nil {
		return FleetProvenance{}, fleet.ErrStaleRuling
	}
	fresh, err := d.ports.Work.Resolve(ctx, inv)
	if err != nil || fresh.Privileged ||
		fresh.Inputs.RequestID != "" && fresh.Inputs.RequestID != run.Binding.RequestID ||
		!reflect.DeepEqual(run.Verified, fresh.Verified) ||
		!reflect.DeepEqual(fresh.Inputs.Selection, run.Binding.Selection) {
		return FleetProvenance{}, fleet.ErrStaleRuling
	}
	err = reviewedFresh(inv, fresh)
	if err != nil {
		return FleetProvenance{}, err
	}
	return fresh, nil
}

func (d *fleetDispatch) execution(ctx context.Context, run FleetRun) (ft.Execution, bool, error) {
	use, inv := run.Reservation.Use, run.Invocation
	grant, err := d.grant(ctx, use)
	if err != nil {
		return ft.Execution{}, false, err
	}
	fresh, err := d.revalidate(ctx, run, grant)
	if err != nil {
		return ft.Execution{}, false, err
	}
	invt, err := d.ports.Site.Inventory(ctx, run.Binding, d.ports.Clock.Now())
	if err != nil {
		return ft.Execution{}, false, ErrFleetRoute
	}
	candidate, ok := invt.Routes[use.Placement.RouteID]
	if !ok || !authorizedAdapter(run.Reservation, candidate, grant.Request) {
		return ft.Execution{}, false, ErrFleetRoute
	}
	source, err := managedSource(inv, run.Binding, fresh.Verified)
	if err != nil {
		return ft.Execution{}, false, err
	}
	reviewed, managed, err := d.reviewedBinding(ctx, run, grant, fresh, candidate.Route)
	if err != nil {
		return ft.Execution{}, false, err
	}
	exec := ft.Execution{
		Grant:   grant,
		Route:   candidate.Route,
		Source:  source,
		Binding: run.Binding,
		Observe: run.Observer,
	}
	if managed {
		exec.Reviewed = reviewed
	}
	return exec, fresh.Restartable, nil
}

func authorizedAdapter(reservation grants.Reservation, candidate fleet.Candidate, request *fv.FleetRequest) bool {
	dest := reservation.Use.Attempt.Machine
	if !proto.Equal(candidate.Destination, dest) || !proto.Equal(candidate.Origin, request.Origin) ||
		!slices.Equal(candidate.DeviceIDs, reservation.Use.Placement.DeviceIDs) ||
		request.OriginOnly && !proto.Equal(dest, request.Origin) {
		return false
	}
	// Origin profiles still need an authenticated route. An unconfigured
	// legacy request has no pinned closure and cannot use this executor.
	if request.Pins.GetProfile() == "" || candidate.Route.Name == "" ||
		reservation.Route.Runner != candidate.Route.Name ||
		!slices.Contains(reservation.Route.Classes, candidate.Route.Class) {
		return false
	}
	return len(reservation.Route.Argv) == 0 && reservation.Route.MachineEnv == ""
}

func portableRelease(inv FleetInvocation, binding fleet.Binding, proof *store.ReleaseProof) bool {
	step := inv.Release
	field, _ := releasestep.Problem(step.Kind, step.Params)
	return proof != nil && proof.Position > 0 && proof.Step == step.Step && proof.Target == step.Target &&
		proof.Undo == step.Undo &&
		field == "" &&
		step.Kind == releasestep.KindCommand &&
		!releasestep.OnController(step.Kind, step.Params) &&
		slices.Equal(step.Params.Run, binding.Argv) &&
		inv.Revision == binding.Selection.CodeCommit &&
		slices.Equal(inv.Launch, releasestep.Argv(step.Kind, step.Params, inv.Revision, ""))
}

func managedSource(inv FleetInvocation, binding fleet.Binding, verified FleetMaterial) (ft.SourceInputs, error) {
	source := verified.Source
	if inv.Material.StepBase != verified.StepBase || inv.Material.Report != verified.Report ||
		!slices.Equal(verified.Delta, binding.Selection.Edits) ||
		!slices.Equal(verified.Files, binding.Files) ||
		inv.Limit < 0 ||
		verified.StepBase != "" && (inv.Kind != grants.KindStepGate || source.BaseCommit != verified.StepBase) {
		return ft.SourceInputs{}, fleet.ErrStaleRuling
	}
	source.Gate = &wire.Gate{StepBase: verified.StepBase, Report: verified.Report, LimitNanos: int64(inv.Limit)}
	if step := inv.Release; step != nil {
		if !portableRelease(inv, binding, verified.Release) {
			return ft.SourceInputs{}, fleet.ErrStaleRuling
		}
		source.Gate.ReleaseCheck = slices.Clone(step.Params.Check)
	} else if verified.Release != nil {
		return ft.SourceInputs{}, fleet.ErrStaleRuling
	}
	return source, nil
}

func (d *fleetDispatch) Run(ctx context.Context, run FleetRun) (ft.Committed, error) {
	in, restartable, err := d.execution(ctx, run)
	if err != nil {
		return ft.Committed{}, err
	}
	// Reviewed work checkpoints its placement before the grant is consumed or anything is staged or launched.
	if err = d.checkpointReviewed(ctx, run); err != nil {
		return ft.Committed{}, fmt.Errorf("checkpoint reviewed placement: %w", err)
	}
	use := run.Reservation.Use
	key := transportKey(use.Attempt)
	watch, sub, err := d.subscribe(ctx, key, restartable)
	if err != nil {
		return ft.Committed{}, err
	}
	if err = run.Reservation.BeforeStart(watch); err != nil {
		return d.finish(key, sub, ft.Committed{}, fmt.Errorf("consume managed grant: %w", err))
	}
	report, driveErr := d.Execute(watch, in)
	committed, err := d.result(watch, use.Attempt, report, driveErr)
	return d.finish(key, sub, committed, err)
}

func (d *fleetDispatch) Readopt(ctx context.Context, use fleet.Use, out ft.Observer) (ft.Committed, error) {
	key := transportKey(use.Attempt)
	report, err := d.ReadReceipt(ctx, key)
	if err != nil || !matchingFence(report.Fence, use.Attempt) {
		return ft.Committed{}, errors.Join(err, fleet.ErrStaleRuling)
	}
	if report.ResultID != "" {
		return d.result(ctx, use.Attempt, report, nil)
	}
	if _, err = d.grant(ctx, use); err != nil {
		return ft.Committed{}, err
	}
	watch, sub, err := d.subscribe(ctx, key, false)
	if err != nil {
		return ft.Committed{}, err
	}
	report, err = d.Reconcile(watch, key, out)
	committed, err := d.result(watch, use.Attempt, report, err)
	return d.finish(key, sub, committed, err)
}

func (d *fleetDispatch) result(
	ctx context.Context,
	owner fleet.AttemptFence,
	report ft.Report,
	driveErr error,
) (ft.Committed, error) {
	if ctx.Err() != nil {
		return ft.Committed{}, errors.Join(ctx.Err(), driveErr)
	}
	committed, err := d.ReadResult(ctx, transportKey(owner))
	if err != nil || !matchingCommit(committed, owner) ||
		report.Fence != nil && !proto.Equal(report.Fence, committed.Fence) {
		if report.LinkLost || report.EffectUncertain {
			return ft.Committed{}, errors.Join(errGateDetach, driveErr, err)
		}
		return ft.Committed{}, errors.Join(fleet.ErrStaleRuling, driveErr, err)
	}
	if !report.Residue && (report.Cleanup != nil || report.Destroyed != nil) {
		if err = d.end.ClearResidue(ctx, owner, report); err != nil {
			return ft.Committed{}, fmt.Errorf("record managed cleanup: %w", err)
		}
	}
	return committed, nil
}

// The transport's append is a proposal, never a standalone publication.
// The broker owns the release decision and compares the head atomically.
func (d *fleetDispatch) publish(ctx context.Context, batch fleet.Append, report ft.Report) error {
	state, err := d.restore(ctx)
	if err != nil {
		return fmt.Errorf("read managed completion: %w", err)
	}
	for _, history := range state.Histories {
		owner, _ := store.FleetOwner(history)
		if !matchingFence(report.Fence, owner) || owner.RequestID != batch.RequestID ||
			int64(len(history.Records)) != batch.ExpectedSequence {
			continue
		}
		use := grants.RestoredUse(state, owner)
		if _, err = transportGrant(history, use); err != nil {
			return err
		}
		// These are proposed record IDs, not standalone release authority.
		// Only SettleFleet may accept them and create the ruling and lease.
		report.EffectUncertain = batch.Records[1].GetResult().GetEffectUncertain()
		proposal := grants.FleetSettlement{
			Use:         use,
			Disposition: report,
			Readings:    batch.Records[0],
			Result:      batch.Records[1],
			Release: ft.Release{
				Fence:            report.Fence,
				ExpectedSequence: batch.ExpectedSequence,
				LeaseRecordID:    "release-" + batch.Records[1].RecordId,
				RulingID:         "end-" + batch.Records[1].RecordId,
			},
		}
		for _, claim := range state.Claims {
			if sameFence(claim.Attempt, owner) {
				proposal.Claim = claim
			}
		}
		if err = d.end.SettleFleet(ctx, proposal); err != nil {
			return fmt.Errorf("settle managed attempt: %w", err)
		}
		return nil
	}
	return fleet.ErrStaleRuling
}

// FixedOwnerReads exposes only the journal read of the restored managed
// executor. A legacy broker or another transport cannot supply this port.
func FixedOwnerReads(controller *RuledController) func(context.Context, ft.EvidenceStream) error {
	if controller == nil || controller.Managed == nil {
		return nil
	}
	dispatch, ok := controller.Managed.Transport.(*fleetDispatch)
	if !ok || dispatch == nil {
		return nil
	}
	journal, ok := dispatch.RecoverableController.(*ft.JournalController)
	if !ok || journal == nil {
		return nil
	}
	return journal.ServeOwnerRead
}

// SpotOwnerReads delegates only signed, session-scoped evidence reads to
// the same executor that owns the managed intents.
func SpotOwnerReads(transport FleetTransport) func(context.Context, *ft.SpotSigner, ft.SpotSession) error {
	dispatch, ok := transport.(*fleetDispatch)
	if !ok || dispatch == nil {
		return nil
	}
	journal, ok := dispatch.RecoverableController.(*ft.JournalController)
	if !ok || journal == nil {
		return nil
	}
	return func(ctx context.Context, signer *ft.SpotSigner, session ft.SpotSession) error {
		return signer.ServeSession(ctx, journal, session)
	}
}
