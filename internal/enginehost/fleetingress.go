package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetIngress wraps the single ruled broker at construction. Resolve looks up
// controller pins and execution support, including the actual workspace delta.
// Background is the existing host-only lock port for verified privileged acts;
// it is never consulted for a command, gate, agent or non-release node.
type FleetIngress struct {
	PoolCommands
	Resolve    func(context.Context, FleetInvocation) (FleetProvenance, error)
	Binder     fleet.Binder
	Reoffer    func(context.Context, FleetRetry) (fleet.AttemptFence, error)
	Background PoolCommands
	Transport  FleetTransport // only the restored cutover path, never a legacy runner
	proof      *proofBinding
}

// Ruled selects admission even if a dependency is missing.
func (*FleetIngress) Ruled() bool { return true }

// Acquire never sends a ruled request through a legacy broker.
func (f *FleetIngress) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if !FleetRuled(f.PoolCommands) {
		return fleet.ErrRulingsUnavailable
	}
	if f.proof != nil && req.Fleet != nil && req.Fleet.Binding != nil {
		if offer := f.proof.offers[req.Fleet.Binding.RequestID]; offer != nil {
			return f.proof.acquire(ctx, offer, req, send)
		}
	}
	if err := f.PoolCommands.Acquire(ctx, req, send); err != nil {
		return fmt.Errorf("fleet acquire: %w", err)
	}
	return nil
}

// FleetInvocation is private controller input, never a board projection. Argv
// is project work; Launch includes the sandbox/environment/release envelope.
type FleetInvocation struct {
	sandbox                                            *testRunSandbox
	reviewed                                           *ReviewedSelector
	Kind                                               grants.Kind
	ID, Repository, Workspace, Revision, Host, GrantID string
	Epic, Task, Step, Gate, Runner                     string
	Argv, Launch                                       []string
	Arrived                                            time.Time
	Limit                                              time.Duration
	Release                                            *store.EpicReleaseStep
	Material                                           FleetMaterial
	Briefs                                             []string
	Reproduces                                         string
	Submitted                                          *fleetv1.FleetDimensions
	// proofRequest is the Warden request of the reserved proof run that owns this occurrence, from the durable ledger.
	proofRequest string
	// proofWrapped is set when the owning proof launches behind its managed exchange wrapper. proofLaunch is then the envelope its
	// trusted check derived, the wrapper and reviewed environment over Argv, and is nil when the check derived none. proofRecipe is
	// the stable recipe identity that check derived; it names no exchange directory and is what the candidate observes.
	proofWrapped bool
	proofLaunch  []string
	proofRecipe  string
	// proofMetadata is set only by the producer's reservation of a reserved proof before placement, when no exchange directory
	// exists. Such an occurrence is verified at publication as metadata and is never launched. No caller can set it.
	proofMetadata bool
}

// FleetProvenance is trusted installation data, not supplied by an RPC. For
// restored work use the original arrival and selection, never today's HEAD.
type FleetProvenance struct {
	Publish                 func(context.Context, *fleet.Binding, *fleetv1.FleetRequest) error
	Inputs                  FleetInputs
	Routes                  []grants.Route // trusted execution adapters, never the project routes
	Arrived                 time.Time
	Restartable, Privileged bool
	Verified                FleetMaterial // re-resolved against the stored occurrence, not caller assertions
	// reviewed is the selector Open reopened for this occurrence. Nil for ordinary work.
	reviewed *ReviewedSelector
}

// FleetRetry asks the shared fence owner for proof of a safe reoffer, not a
// placement. A move is context for Warden, never authority to move a checkout.
// Attempt may be absent for a stopped record found during recovery.
type FleetRetry struct {
	RequestID, GrantID, Cause, Move string
	Attempt                         fleet.AttemptFence
}

// ErrFleetRoute distinguishes missing execution support from invalid pins
// without publishing either the resolver's error or any private route.
var ErrFleetRoute = errors.New("no supported fleet execution route")

func ingressOf(pools PoolCommands) *FleetIngress {
	if q, ok := pools.(*commandQueue); ok {
		return ingressOf(q.PoolCommands)
	}
	if managed, ok := pools.(*fleetCommandPool); ok {
		return managed.FleetIngress
	}
	if ingress, ok := pools.(*FleetIngress); ok {
		return ingress
	}
	return nil
}

type managedWork struct {
	sandbox    *testRunSandbox
	verified   *FleetMaterial
	proof      *physicalCheck
	stepHolder string
	item       evidence.Item
	command    *store.CommandRun
	capture    *store.Capture
	check      *store.NodeCheck
	original   *store.EvidenceRun
	release    *store.EpicReleaseStep
	invalid    bool
}

// Never use a grant name to adopt a different holder after a restart.
func (w *managedWork) matchesHolder(dir string) bool {
	switch {
	case w.command != nil:
		return w.command.Holder == dir
	case w.capture != nil:
		return w.capture.Holder == dir
	case w.check != nil:
		return w.check.Holder == dir
	default:
		return w.stepHolder == "" || w.stepHolder == dir
	}
}

func (c *gateCourse) invocation(grant string) FleetInvocation {
	run, req := c.run, c.req
	inv := FleetInvocation{
		sandbox:    run.work.sandbox,
		Kind:       req.Kind,
		ID:         req.Ref,
		Repository: req.Repository,
		Workspace:  run.Dir,
		Host:       req.Host,
		Revision:   run.Run.Revision,
		Epic:       req.Epic,
		Task:       req.Task,
		Step:       run.Run.Step,
		Gate:       run.Gate,
		GrantID:    grant,
		Argv:       req.Command,
		Launch:     run.Argv,
		Limit:      run.Limit,
		Release:    run.work.release,
		Submitted:  req.Submitted,
		Material:   FleetMaterial{StepBase: run.Base, Files: run.work.item.Artifacts},
		reviewed:   run.reviewed,
	}
	if run.work.verified != nil {
		inv.Material = *run.work.verified
	}
	if run.work.original != nil {
		inv.Reproduces = run.work.original.ID
	}
	if run.work.proof != nil {
		// A proof-owned occurrence names the request its reserved ledger row records, the one the selector carries.
		inv.proofRequest = run.work.proof.work.WardenRequest
	}
	switch work := run.work; {
	case work.command != nil:
		inv.Step, inv.Arrived = work.command.Caller, work.command.Created
		inv.ID = fmt.Sprint(work.command.ID)
	case work.capture != nil:
		inv.Briefs = work.capture.Briefs
		inv.Step, inv.Runner, inv.Arrived, inv.Argv = work.capture.Step, work.capture.Runner, work.capture.Created, work.capture.Argv
	case work.check != nil:
		inv.Arrived = work.check.Created
		if work.release != nil && work.release.Kind == releasestep.KindCommand {
			inv.Argv = work.release.Params.Run
		}
	case req.Kind == grants.KindStepGate:
		inv.ID = fmt.Sprintf("%s:%d", run.Run.Step, run.Run.Round)
	}
	if check := run.work.proof; check != nil && check.spec.exchange != nil {
		// The envelope comes from the check itself, which projectPrefix derived at the pinned base and its exchange directory.
		// Without one the wrapped check has no approved launch, so nothing matches it.
		inv.proofWrapped = true
		inv.proofRecipe = check.recipe
		if len(check.spec.Prefix) > 0 {
			inv.proofLaunch = slices.Concat(check.spec.Prefix, inv.Argv)
		}
	}
	if inv.Arrived.IsZero() {
		inv.Arrived = run.Ledger.clock()
	}
	return inv
}

func (c *gateCourse) binding(in FleetInputs, inv FleetInvocation) (fleet.Binding, error) {
	work := c.run.work
	if in.Selection.Repository != inv.Repository || (inv.Revision != "" && in.Selection.CodeCommit != inv.Revision) ||
		inv.ID == "" {
		return fleet.Binding{}, fleet.ErrStaleRuling
	}
	switch {
	case work.command != nil:
		return in.Command(*work.command)
	case work.capture != nil:
		return in.Capture(
			*work.capture,
			CaptureArgs{Commit: inv.Revision, Argv: inv.Argv, Briefs: work.capture.Briefs, Files: work.item.Artifacts},
		)
	case inv.Kind == grants.KindCapture:
		return in.Evidence(
			store.EvidenceRun{
				ID:       inv.ID,
				Epic:     inv.Epic,
				Created:  inv.Arrived,
				Revision: inv.Revision,
				Spec:     work.item,
			},
		)
	case work.original != nil:
		return in.Reproduction(*work.check, *work.original)
	case work.check != nil || inv.Kind == grants.KindStepGate:
		return in.gateBinding(inv.ID, inv.Arrived, inv.Argv, c.req.Starting)
	default:
		return fleet.Binding{}, ErrFleetRoute
	}
}

// newGateCourse is shared by first entry and readoption. Acquire remains on
// the original wrapper so command queue and placement events are not lost.
func newGateCourse(ctx context.Context, pools PoolCommands, req grants.Request, run gateRun, grant string) *gateCourse {
	course := &gateCourse{req: req, run: run, pools: pools}
	if !FleetRuled(pools) {
		return course
	}
	course.ingress = ingressOf(pools)
	inv := course.invocation(grant)
	if check := run.work.proof; check != nil && check.work.WardenRequest != "" {
		inv.proofRequest = check.work.WardenRequest
	}
	if course.ingress != nil && course.ingress.Transport != nil {
		course.declaration = gateDeclared(ctx, run)
		inv.Material.Report = course.declaration.Path
	}
	course.req.Routes = nil
	source, err := course.provenance(ctx, inv)
	course.run.work.verified = &source.Verified
	if err == nil && source.Privileged {
		course.background = true
		course.pools = course.ingress.Background
		return course
	}
	// Resolve reopened the selector for this occurrence. That reopened selector is the authority the course carries to its
	// managed checkpoint, the invocation the transport runs and the physical check's managed return. The incoming selector
	// is never authority: when Resolve reopened none, the course keeps the incoming one, which is refused as unreopened.
	if err == nil && source.reviewed != nil {
		inv.reviewed = source.reviewed
		course.run.reviewed = source.reviewed
		if check := course.run.work.proof; check != nil {
			check.spec.reviewed = source.reviewed
		}
	}
	if !source.Arrived.IsZero() {
		inv.Arrived = source.Arrived
	}
	source.Inputs.RequestID = occurrenceRequestID(run, source.Inputs.RequestID, inv)
	// Even an unavailable resolver leaves a keyed, display-only occurrence.
	if err != nil {
		source.Inputs.Selection = fleet.Selection{Repository: inv.Repository, CodeCommit: inv.Revision}
	}
	course.bindSource(ctx, inv, source, err)
	return course
}

// occurrenceRequestID is the request the occurrence is keyed by: the proof check's Warden request when the run has one, else
// the source's own request, else the invocation's.
func occurrenceRequestID(run gateRun, current string, inv FleetInvocation) string {
	if check := run.work.proof; check != nil && check.work.WardenRequest != "" {
		return check.work.WardenRequest
	}
	if current == "" {
		return inv.requestID()
	}
	return current
}

// bindSource binds the resolved source to the invocation. When it cannot be bound, the course keeps the diagnostic occurrence
// for the error instead.
func (c *gateCourse) bindSource(ctx context.Context, inv FleetInvocation, source FleetProvenance, err error) {
	binding, bindErr := c.binding(source.Inputs, inv)
	if err == nil {
		err = bindErr
	}
	if err == nil {
		binding.Arrived = inv.Arrived
		err = c.validateBinding(ctx, &binding, source)
	}
	if err == nil {
		// Bind project work, not the release/sandbox launch envelope retained in run.
		c.invocationPin, c.material = inv, source.Verified
		c.req.Command = binding.Argv
		c.req.Routes = source.Routes
		c.req.Fleet = &grants.Occurrence{Binding: &binding, Restartable: source.Restartable}
	} else {
		c.req.Fleet = c.diagnosticOccurrence(source.Inputs.RequestID, inv, err)
	}
}

func (c *gateCourse) provenance(ctx context.Context, inv FleetInvocation) (FleetProvenance, error) {
	port := c.ingress
	work := c.run.work
	if port == nil || port.Resolve == nil || work.invalid {
		return FleetProvenance{}, ErrFleetRoute
	}
	source, err := port.Resolve(ctx, inv)
	if err != nil {
		return FleetProvenance{}, fmt.Errorf("resolve fleet occurrence: %w", err)
	}
	if source.Privileged {
		if inv.Release == nil || port.Background == nil || FleetRuled(port.Background) {
			return FleetProvenance{}, ErrFleetRoute
		}
	} else if work.check != nil && (work.check.OnController || (inv.Release != nil && inv.Release.Kind != releasestep.KindCommand)) {
		return FleetProvenance{}, ErrFleetRoute
	}
	return source, nil
}

func (c *gateCourse) validateBinding(ctx context.Context, binding *fleet.Binding, source FleetProvenance) error {
	binder := c.ingress.Binder
	if binder == nil {
		binder = fleet.LocalBinder{}
	}
	bound, err := binder.Bind(ctx, *binding)
	if err != nil {
		return fmt.Errorf("bind managed work: %w", err)
	}
	if bound.GetRequestId() != binding.RequestID {
		return fleet.ErrStaleRuling
	}
	if source.Publish != nil {
		if err = source.Publish(ctx, binding, bound); err != nil {
			return fmt.Errorf("publish verified fleet job: %w", err)
		}
	}
	c.originOnly = bound.OriginOnly
	return nil
}

func (c *gateCourse) diagnosticOccurrence(id string, inv FleetInvocation, err error) *grants.Occurrence {
	// Derive keys from the occurrence, even if no binding could be built.
	in := FleetInputs{Selection: fleet.Selection{Repository: fmt.Sprintf("%x", sha256.Sum256([]byte(inv.Repository)))}}
	kind := fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE
	var keys []*fleetv1.FleetWorkKey
	switch work := c.run.work; {
	case work.capture != nil:
		keys = append(keys, in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, work.capture.ID))
		for _, brief := range work.capture.Briefs {
			keys = append(keys, in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, brief))
		}
	case work.command != nil:
		kind = fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	case work.original != nil:
		kind = fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION
	case inv.Kind == grants.KindCapture:
		kind = fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN
	}
	if len(keys) == 0 {
		keys = append(keys, in.key(kind, inv.ID))
	}
	finding := fleet.Diagnostic{
		Code:    "binding",
		Field:   "declaration",
		Summary: "invalid declaration or occurrence pins",
	}
	if errors.Is(err, ErrFleetRoute) {
		finding = fleet.Diagnostic{Code: "route", Field: "execution", Summary: ErrFleetRoute.Error()}
	}
	return &grants.Occurrence{
		Diagnostic: &fleet.DiagnosticIntake{
			RequestID: id,
			Arrived:   inv.Arrived,
			Keys:      keys,
			Findings:  []fleet.Diagnostic{finding},
		},
	}
}

func (c *gateCourse) reoffer(ctx context.Context, grant, cause, move string) error {
	occ := c.req.Fleet
	if c.background || occ == nil || occ.Binding == nil || c.ingress == nil || c.ingress.Reoffer == nil ||
		ctx.Err() != nil {
		return fleet.ErrRulingsUnavailable
	}
	retry := FleetRetry{RequestID: occ.Binding.RequestID, GrantID: grant, Cause: cause, Move: move}
	if c.reservation != nil {
		retry.Attempt = c.reservation.Use.Attempt
	}
	prev, err := c.ingress.Reoffer(ctx, retry)
	if err != nil {
		return fmt.Errorf("reconcile fleet attempt: %w", err)
	}
	if !c.reconciled(prev, retry) {
		return fleet.ErrStaleRuling
	}
	if prepareErr := c.run.work.proof.reoffer(ctx, prev); prepareErr != nil {
		return prepareErr
	}
	next := *occ
	next.Previous = &prev
	c.req.Fleet, c.req.GrantID, c.reservation = &next, "", nil
	return nil
}

func (c *gateCourse) reconciled(prev fleet.AttemptFence, retry FleetRetry) bool {
	return prev.RequestID == retry.RequestID && prev.GrantID == retry.GrantID && retry.GrantID != "" &&
		completeFence(prev) &&
		(c.reservation == nil || sameFence(prev, retry.Attempt))
}

func sameFence(a, b fleet.AttemptFence) bool {
	return a.RequestID == b.RequestID && a.AttemptID == b.AttemptID && a.GrantID == b.GrantID &&
		a.LeaseID == b.LeaseID && a.HolderID == b.HolderID && proto.Equal(a.Machine, b.Machine)
}

func (c *gateCourse) accept(held grants.Grant, reclaim string) error {
	if c.background && held.Placed != (grants.Candidate{}) {
		return fleet.ErrStaleRuling
	}
	occ := c.req.Fleet
	if occ == nil {
		return nil
	}
	reservation := held.Fleet
	if reservation == nil || reservation.Reattached != (reclaim != "") || (reclaim != "" && held.ID != reclaim) ||
		occ.Binding == nil {
		return fleet.ErrRulingsUnavailable
	}
	attempt := reservation.Use.Attempt
	if !matchesUse(reservation.Use, occ.Binding.RequestID, held.ID) ||
		(occ.Previous != nil && (occ.Previous.AttemptID == attempt.AttemptID || occ.Previous.GrantID == held.ID)) {
		return fleet.ErrStaleRuling
	}
	if !c.run.work.proof.accepts(reclaim, attempt) {
		return fleet.ErrStaleRuling
	}
	c.reservation = reservation
	return nil
}

func completeFence(attempt fleet.AttemptFence) bool {
	return attempt.AttemptID != "" && attempt.LeaseID != "" && attempt.HolderID != "" &&
		attempt.Machine.GetMachineId() != "" && attempt.Machine.GetIncarnation() != ""
}

func matchesUse(use fleet.Use, request, grant string) bool {
	attempt, place := use.Attempt, use.Placement
	return use.DecisionID != "" && attempt.RequestID == request && grant != "" && attempt.GrantID == grant &&
		completeFence(attempt) && attempt.HolderID == place.HolderID && place.RouteID != "" &&
		proto.Equal(attempt.Machine, place.Destination)
}

// Use only the private adapter returned with this reservation. Project routes
// with the same name cannot substitute for it, even on the origin.
func (c *gateCourse) place(held grants.Grant) (gateRun, error) {
	if err := c.accept(held, ""); err != nil {
		return gateRun{}, err
	}
	if err := c.checkDestination(held.Placed); err != nil {
		return gateRun{}, err
	}
	// Reviewed work is refused before anything launches on a course that is not on the managed transport.
	if c.run.reviewed != nil && !c.managedTransport() {
		return gateRun{}, ErrReviewedAuthority
	}
	r := c.reservation
	if r == nil {
		return placedGateRun(c.run, c.req.Routes, held.Placed)
	}
	return c.placeReserved(r, held.Placed)
}

// placeReserved places the run on the route its reservation names, once the placement is the reserved destination and the
// route admits it.
func (c *gateCourse) placeReserved(r *grants.Reservation, place grants.Candidate) (gateRun, error) {
	route, dest := r.Route, r.Use.Placement.Destination
	if place.Machine != dest.MachineId || place.Runner != route.Runner {
		return gateRun{}, fleet.ErrStaleRuling
	}
	if c.originOnly && !proto.Equal(dest, c.req.Fleet.Binding.Origin) {
		return gateRun{}, ErrFleetRoute
	}
	if c.managedTransport() {
		if !supportsManagedRoute(route, place.Class) {
			return gateRun{}, ErrFleetRoute
		}
		return c.run, nil
	}
	if route.Runner == "" {
		if len(route.Argv) != 0 || !proto.Equal(dest, c.req.Fleet.Binding.Origin) {
			return gateRun{}, ErrFleetRoute
		}
	} else if !supportsPlacement(route, place) {
		return gateRun{}, ErrFleetRoute
	}
	return placedGateRun(c.run, []grants.Route{route}, place)
}

// A managed route names an adapter, never a launch prefix or environment override.
func supportsManagedRoute(route grants.Route, class string) bool {
	return len(route.Argv) == 0 && route.MachineEnv == "" && route.Runner != "" && slices.Contains(route.Classes, class)
}

func supportsPlacement(route grants.Route, place grants.Candidate) bool {
	return len(route.Argv) != 0 && route.Argv[0] != "" && (route.MachineEnv == "" || place.Address != "") &&
		(len(route.Classes) == 0 || slices.Contains(route.Classes, place.Class))
}

var errFleetStart = errors.New("fleet holder did not attach")

// A launch error alone never proves no effect. Only the shared authority
// can reconcile the attempt and permit its reoffer, after release succeeds.
func failedFleetStart(call *gateCall, cause error) error {
	if err := call.release(); err != nil {
		return errors.Join(cause, err)
	}
	return errors.Join(errFleetStart, cause)
}

// requestID is the occurrence's Warden request. A proof-owned occurrence has the request its reserved ledger row records,
// so every resolution, reviewed or not, names the same request the gate binds. Ordinary work keeps its invocation hash.
func (inv FleetInvocation) requestID() string {
	if inv.proofRequest != "" {
		return inv.proofRequest
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(inv.Kind)+"\x00"+inv.Repository+"\x00"+inv.ID)))
}

// resumeReviewed admits a reattached reviewed attempt by comparing its durable identity with the selector before the attempt
// is observed. A new attempt is checkpointed by the transport's Run instead, and ordinary work passes through.
func (c *gateCourse) resumeReviewed(ctx context.Context, use fleet.Use) error {
	sel := c.run.reviewed
	if sel == nil {
		return nil
	}
	resumer, ok := c.ingress.Transport.(reviewedResumer)
	if !ok || c.req.Fleet == nil || c.req.Fleet.Binding == nil {
		return ErrReviewedAuthority
	}
	if err := resumer.resumeReviewed(ctx, *sel, use, c.req.Fleet.Binding.Argv); err != nil {
		return fmt.Errorf("resume reviewed attempt: %w", err)
	}
	return nil
}

// reviewedBind is the binding of a reviewed occurrence's verified return, which the observer runs before accepting any of its
// evidence. Ordinary work has none. A reviewed return on a transport without the binder is refused.
func (c *gateCourse) reviewedBind() func(context.Context, ReviewedImported) error {
	sel := c.run.reviewed
	if sel == nil {
		return nil
	}
	return func(ctx context.Context, imported ReviewedImported) error {
		binder, ok := c.ingress.Transport.(reviewedBinder)
		if !ok {
			return ErrReviewedAuthority
		}
		return binder.bindReviewed(ctx, *sel, imported)
	}
}

func (c *gateCourse) managedTransport() bool {
	return c.ingress != nil && !c.background && !c.historical && c.ingress.Transport != nil
}

// Dispatch consumes the checked reservation, never a project route. Ending a
// subscription does not signal a worker. Only an explicit stop asks the
// completion authority to fence a cancellation.
func (c *gateCourse) dispatch(
	ctx context.Context,
	held grants.Grant,
	plan gatePlan,
	call *gateCall,
) (gateResult, error) {
	transport := c.ingress.Transport
	use := held.Fleet.Use
	owner := use.Attempt
	run := c.run
	run.Run.Host = c.req.Host
	observer := observeFleet(run, owner, plan.tail)
	observer.bind = c.reviewedBind()
	defer observer.close()
	if signals := run.signals; signals != nil {
		signals.transportAttempt, signals.transportGrant = owner.AttemptID, owner.GrantID
	}
	watch, cancel := context.WithCancel(ctx)
	defer cancel()
	var stop <-chan *grants.RunStop
	if call != nil {
		stop = call.stop
	}
	var committed ft.Committed
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		if held.Fleet.Reattached {
			committed, err = transport.Readopt(watch, use, observer)
			return
		}
		inv := c.invocationPin
		inv.GrantID = held.ID
		inv.reviewed = run.reviewed
		committed, err = transport.Run(
			watch,
			FleetRun{
				Invocation:  inv,
				Reservation: *held.Fleet,
				Binding:     *c.req.Fleet.Binding,
				Verified:    c.material,
				Observer:    observer,
			},
		)
	}()
	stopped := false
	select {
	case <-done:
	case <-stop:
		stopped = true
		cancel()
		<-done
	}
	settle := context.WithoutCancel(ctx)
	commandStop := commandStopOf(ctx)
	if err != nil && (stopped || commandStop != nil) {
		key := transportKey(owner)
		// Losing the stop claim may mean the exit already won. Only an
		// exact committed reread resolves that race, not a successful RPC.
		stopErr := stopManaged(settle, transport, owner, stopped)
		outcome, readErr := transport.ReadResult(settle, key)
		if readErr != nil {
			return gateResult{}, errors.Join(errGateDetach, err, stopErr, readErr)
		}
		committed, err = outcome, nil
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(context.Cause(ctx), errGateDetach) {
			return gateResult{}, errors.Join(errGateDetach, err)
		}
		return gateResult{}, fmt.Errorf("observe managed gate: %w", err)
	}
	result, err := observer.importResult(settle, transport, committed, held, plan)
	if result.Reason != "" && commandStop != nil {
		result.Reason, result.stopReason = commandStop.reason, commandStop.reason
	}
	return result, err
}

func stopManaged(ctx context.Context, transport FleetTransport, owner fleet.AttemptFence, claimed bool) error {
	if peer, ok := transport.(interface {
		stopGranted(context.Context, fleet.AttemptFence) error
	}); claimed && ok {
		return peer.stopGranted(ctx, owner)
	}
	if _, err := transport.Cancel(ctx, transportKey(owner)); err != nil {
		return fmt.Errorf("cancel managed execution: %w", err)
	}
	return nil
}
