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
}

// Ruled selects admission even if a dependency is missing.
func (*FleetIngress) Ruled() bool { return true }

// Acquire never sends a ruled request through a legacy broker.
func (f *FleetIngress) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if !FleetRuled(f.PoolCommands) {
		return fleet.ErrRulingsUnavailable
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
}

// FleetProvenance is trusted installation data, not supplied by an RPC. For
// restored work use the original arrival and selection, never today's HEAD.
type FleetProvenance struct {
	Inputs                  FleetInputs
	Routes                  []grants.Route // trusted execution adapters, never the project routes
	Arrived                 time.Time
	Restartable, Privileged bool
	Verified                FleetMaterial // re-resolved against the stored occurrence, not caller assertions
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
	}
	if run.work.verified != nil {
		inv.Material = *run.work.verified
	}
	if run.work.original != nil {
		inv.Reproduces = run.work.original.ID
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
	course.req.Routes = nil
	source, err := course.provenance(ctx, inv)
	course.run.work.verified = &source.Verified
	if err == nil && source.Privileged {
		course.background = true
		course.pools = course.ingress.Background
		return course
	}
	if !source.Arrived.IsZero() {
		inv.Arrived = source.Arrived
	}
	if source.Inputs.RequestID == "" {
		source.Inputs.RequestID = inv.requestID()
	}
	// Even an unavailable resolver leaves a keyed, display-only occurrence.
	if err != nil {
		source.Inputs.Selection = fleet.Selection{Repository: inv.Repository, CodeCommit: inv.Revision}
	}
	binding, bindErr := course.binding(source.Inputs, inv)
	if err == nil {
		err = bindErr
	}
	if err == nil {
		binding.Arrived = inv.Arrived
		err = course.validateBinding(ctx, binding)
	}
	if err == nil {
		// Bind project work, not the release/sandbox launch envelope retained in run.
		course.req.Command = binding.Argv
		course.req.Routes = source.Routes
		course.req.Fleet = &grants.Occurrence{Binding: &binding, Restartable: source.Restartable}
	} else {
		course.req.Fleet = course.diagnosticOccurrence(source.Inputs.RequestID, inv, err)
	}
	return course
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

func (c *gateCourse) validateBinding(ctx context.Context, binding fleet.Binding) error {
	binder := c.ingress.Binder
	if binder == nil {
		binder = fleet.LocalBinder{}
	}
	bound, err := binder.Bind(ctx, binding)
	if err != nil {
		return fmt.Errorf("bind managed work: %w", err)
	}
	if bound.GetRequestId() != binding.RequestID {
		return fleet.ErrStaleRuling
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
	if prev.RequestID != retry.RequestID || prev.GrantID != grant || grant == "" || !completeFence(prev) ||
		(c.reservation != nil && !sameFence(prev, retry.Attempt)) {
		return fleet.ErrStaleRuling
	}
	next := *occ
	next.Previous = &prev
	c.req.Fleet, c.req.GrantID, c.reservation = &next, "", nil
	return nil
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
	r := c.reservation
	if r == nil {
		return placedGateRun(c.run, c.req.Routes, held.Placed)
	}
	place, route, dest := held.Placed, r.Route, r.Use.Placement.Destination
	if place.Machine != dest.MachineId || place.Runner != route.Runner {
		return gateRun{}, fleet.ErrStaleRuling
	}
	if c.originOnly && !proto.Equal(dest, c.req.Fleet.Binding.Origin) {
		return gateRun{}, ErrFleetRoute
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

func (inv FleetInvocation) requestID() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(inv.Kind)+"\x00"+inv.Repository+"\x00"+inv.ID)))
}
