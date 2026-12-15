package fleetinstall

import (
	"context"
	"errors"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// BuildScope carries opaque occurrence provenance instead of checkout,
// helper or provisioner paths. Both services verify release pins locally.
type BuildScope struct {
	Request               *fv.FleetRequest
	Builder               FixedBinding
	Commit, BindingSHA256 string
	Pins                  fleet.ExecutionPins
}

// BuildBinding identifies the exact private selection without exporting checkout paths.
func BuildBinding(binding fleet.Binding) (string, error) {
	pin, err := component("binding-v1", binding)
	if err != nil {
		return "", err
	}
	return pin.Sha256, nil
}

// NewBuildScope reduces local selectors to an opaque binding.
func NewBuildScope(
	req *fv.FleetRequest,
	binding fleet.Binding,
	release Runtime,
	builder FixedBinding,
) (BuildScope, error) {
	pin, err := component("binding-v1", binding)
	if err != nil || !builder.Valid() || release.Commit == "" || req.GetRequestId() == "" ||
		req.GetRequestId() != binding.RequestID ||
		!validComponents(release.Pins) ||
		!proto.Equal(req.GetPins().GetRunner(), release.Pins.Runner) ||
		!proto.Equal(req.GetPins().GetPolicy(), release.Pins.Policy) ||
		!proto.Equal(req.GetPins().GetCapabilities(), release.Pins.Capabilities) {
		return BuildScope{}, errors.New("missing fixed build provenance")
	}
	builder.Worker, builder.Controller = builder.Worker.Snapshot(), builder.Controller.Snapshot()
	return BuildScope{
		Request:       proto.CloneOf(req),
		Builder:       builder,
		Commit:        release.Commit,
		BindingSHA256: pin.Sha256,
		Pins:          snapshotPins(release.Pins),
	}, nil
}

// BuildRequest authorizes no work on its own. The worker checks the live
// controller, local restrictions and durable Warden intent before evaluation.
// Cold preparation has its own fence and needs no output digest.
type BuildRequest struct {
	Scope BuildScope
	Fence *wire.Fence
	Route fleet.Route
}

// BuildReceipt identifies an independently protected record. Store names
// in Evidence are immutable Nix identities, never remote cache locations.
type BuildReceipt struct {
	Production BuildRequest
	Evidence   BuildEvidence
}

// Digest is recorded separately under builder custody at publication.
func (r BuildReceipt) Digest() (string, error) {
	pin, err := component("production-v1", []any{"production-v1", r})
	if err != nil {
		return "", err
	}
	return pin.Sha256, nil
}

// Verify uses the independently read production request and receipt digest.
// Reuse verifies the original production fence before checking a new grant.
func (r BuildReceipt) Verify(expected BuildRequest, binding fleet.Binding, protected string) error {
	occurrence, err := BuildBinding(binding)
	if err != nil {
		return err
	}
	return r.VerifyPublication(expected, binding, occurrence, protected)
}

// VerifyPublication compares the original private binding digest authenticated
// by the journal when the worker has only the scoped local projection.
func (r BuildReceipt) VerifyPublication(
	expected BuildRequest,
	binding fleet.Binding,
	occurrence, protected string,
) error {
	scope := expected.Scope
	if !lowerHex(occurrence, digestLength) || occurrence != scope.BindingSHA256 ||
		binding.RequestID != scope.Request.GetRequestId() ||
		!scope.Builder.Matches(r.Evidence.Builder) ||
		expected.Fence.GetRequestId() != binding.RequestID ||
		expected.Fence.GetAttemptId() == "" ||
		!proto.Equal(expected.Fence.GetMachine(), scope.Builder.Worker.Machine) {
		return errors.New("unbound fixed build receipt")
	}
	actual, err := r.Digest()
	if err != nil || actual != protected {
		return errors.New("unverified build production")
	}
	r.Production = expected
	exact, err := r.Digest()
	if err != nil || exact != protected {
		return errors.New("changed build scope")
	}
	runtime := Runtime{Commit: scope.Commit, Pins: scope.Pins}
	digest, err := r.Evidence.Digest(scope.Request, runtime, binding)
	if err != nil {
		return err
	}
	return r.Evidence.Verify(scope.Request, runtime, binding, digest)
}

// ToolReadiness is passive. A cold result grants no permission to build.
type ToolReadiness struct {
	Cold    bool
	Receipt *BuildReceipt
}

// ReadTools checks protected readiness without evaluating or transferring.
type ReadTools func(context.Context, BuildScope) (ToolReadiness, error)

// ProduceTools invokes the authenticated fixed build handler.
type ProduceTools func(context.Context, BuildRequest) (BuildReceipt, error)

// ProtectedReceipt reads the independent publication digest.
type ProtectedReceipt func(context.Context, BuildRequest) (string, error)

// ExportStream opens only the selected execution's restricted data stream.
// Both ends close on cancellation. Control and journal traffic stay separate.
type ExportStream func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error

// ReceiveTools serves one authenticated owner exchange.
type ReceiveTools func(context.Context, ft.Execution, io.ReadWriter) error

// NewReceiver binds worker-local approval for either fixed or SSH custody.
// The authenticated owner reconstructs execution from its journal.
func NewReceiver(site Site) (ReceiveTools, error) {
	if site.Read == nil {
		return nil, errors.New("missing local export restrictions")
	}
	return func(ctx context.Context, in ft.Execution, rw io.ReadWriter) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("receive export: %w", err)
		}
		return ServeExport(ctx, site, in, rw)
	}, nil
}

// DeploymentPorts are local adapters, never a wire envelope. Read and
// Protected are independent of Produce. Stage owns reauthorization,
// bootstrap protection and verified delivery through Exchange.
type DeploymentPorts struct {
	Builder      FixedBinding
	Current      func(context.Context) (FixedBinding, error)
	Read         ReadTools
	Authorize    func(context.Context, BuildRequest) (ft.Grant, error)
	Produce      ProduceTools
	Protected    ProtectedReceipt
	Restrictions ft.Authority
	Exchange     ExportStream
	Stage        ft.StageTools
}

// NewDeployment checks wiring without reading inventory or opening streams.
func NewDeployment(ports DeploymentPorts) (DeploymentPorts, error) {
	switch {
	case !ports.Builder.Valid() || ports.Current == nil:
		return DeploymentPorts{}, errors.New("missing authenticated fixed builder")
	case ports.Read == nil || ports.Protected == nil:
		return DeploymentPorts{}, errors.New("missing independent tool readiness or receipt")
	case ports.Authorize == nil || ports.Produce == nil:
		return DeploymentPorts{}, errors.New("missing fixed worker production")
	case Missing(ports.Restrictions) || ports.Exchange == nil:
		return DeploymentPorts{}, errors.New("missing selected owner restrictions or export stream")
	case ports.Stage == nil:
		return DeploymentPorts{}, errors.New("missing granted tool staging")
	}
	ports.Builder.Worker, ports.Builder.Controller = ports.Builder.Worker.Snapshot(), ports.Builder.Controller.Snapshot()
	ports.Produce = ports.produceGranted
	return ports, nil
}

func (ports DeploymentPorts) produceGranted(ctx context.Context, req BuildRequest) (BuildReceipt, error) {
	if err := ctx.Err(); err != nil {
		return BuildReceipt{}, fmt.Errorf("produce fixed build: %w", err)
	}
	if !ports.Builder.Matches(req.Scope.Builder) || req.Fence.GetAttemptId() == "" ||
		req.Fence.GetRequestId() != req.Scope.Request.GetRequestId() ||
		!proto.Equal(req.Fence.GetMachine(), ports.Builder.Worker.Machine) {
		return BuildReceipt{}, errors.New("unbound fixed build")
	}
	current, err := ports.Current(ctx)
	if err != nil || !ports.Builder.Matches(current) {
		return BuildReceipt{}, errors.New("fixed build peer changed")
	}
	grant, err := ports.Authorize(ctx, req)
	if err != nil {
		return BuildReceipt{}, fmt.Errorf("produce fixed build: %w", err)
	}
	if cancelErr := ctx.Err(); cancelErr != nil {
		return BuildReceipt{}, fmt.Errorf("produce fixed build: %w", cancelErr)
	}
	if !ft.MatchesGrant(req.Fence, grant) || !proto.Equal(grant.Request, req.Scope.Request) ||
		grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
		return BuildReceipt{}, errors.New("missing current build grant")
	}
	return ports.Produce(ctx, req)
}

// BuildClient uses one authenticated, purpose-bound stream per call.
// Both sides reconstruct the large immutable input and member lists from
// their release. Only the production identity and closure digest cross.
type BuildClient struct {
	Builder  FixedBinding
	Runtime  RuntimeReader
	Exchange BuildExchange
}

// BuildExchange uses the restricted fixed service for a single operation.
type BuildExchange func(context.Context, BuildCall) (BuildReply, error)

// BuildCall identifies one operation on an authenticated build scope.
type BuildCall struct {
	Operation string
	Request   BuildRequest
	Stream    io.ReadWriter                         `json:"-"`
	Open      func(func(io.ReadWriter) error) error `json:"-"`
}

// BuildReply omits worker paths and reconstructible release data.
type BuildReply struct {
	Production         *BuildRequest
	Closure, Protected string
	Cold               bool
}

func (c BuildClient) call(ctx context.Context, op string, request BuildRequest) (reply BuildReply, result error) {
	if c.Exchange == nil || !c.Builder.Matches(request.Scope.Builder) {
		return reply, errExport
	}
	return c.Exchange(ctx, BuildCall{Operation: op, Request: request})
}

func (c BuildClient) verified(ctx context.Context, scope BuildScope, reply BuildReply) (BuildReceipt, error) {
	var receipt BuildReceipt
	if reply.Production == nil || !equalBuild(scope, reply.Production.Scope) || !lowerHex(reply.Closure, digestLength) {
		return receipt, errExport
	}
	manifest, err := c.Runtime.ReleasedTools(ctx, scope.Commit, scope.Request.GetPins())
	if err != nil {
		return receipt, err
	}
	for i := range manifest.Members {
		manifest.Members[i].Commit = scope.Request.GetPins().GetCodeRevision().GetCommit()
	}
	receipt = BuildReceipt{
		Production: *reply.Production,
		Evidence: BuildEvidence{
			Builder:       scope.Builder,
			Inputs:        manifest.Inputs,
			Members:       manifest.Members,
			ClosureSHA256: reply.Closure,
		},
	}
	protected, err := c.Protected(ctx, receipt.Production)
	actual, digestErr := receipt.Digest()
	if err != nil || digestErr != nil || actual != protected {
		return BuildReceipt{}, errExport
	}
	return receipt, nil
}

func (c BuildClient) Read(ctx context.Context, scope BuildScope) (ToolReadiness, error) {
	reply, err := c.call(ctx, "read", BuildRequest{Scope: scope})
	if err != nil {
		return ToolReadiness{}, err
	}
	if reply.Cold && reply.Production == nil && reply.Closure == "" {
		return ToolReadiness{Cold: true}, nil
	}
	if reply.Cold {
		return ToolReadiness{}, errExport
	}
	receipt, err := c.verified(ctx, scope, reply)
	if err != nil {
		return ToolReadiness{}, err
	}
	return ToolReadiness{Receipt: &receipt}, nil
}

// Produce requests fenced preparation and independently verifies publication.
func (c BuildClient) Produce(ctx context.Context, request BuildRequest) (BuildReceipt, error) {
	reply, err := c.call(ctx, "produce", request)
	if err != nil {
		return BuildReceipt{}, err
	}
	if reply.Cold || reply.Production == nil || !equalBuild(*reply.Production, request) {
		return BuildReceipt{}, errExport
	}
	return c.verified(ctx, request.Scope, reply)
}

// Protected reads the protected digest on its own stream.
func (c BuildClient) Protected(ctx context.Context, r BuildRequest) (string, error) {
	reply, err := c.call(ctx, "protected", r)
	if err != nil || !lowerHex(reply.Protected, digestLength) {
		return "", errors.Join(errExport, err)
	}
	return reply.Protected, nil
}

// Stage attaches the selected owner's one-use stream to the builder.
// The controller transports bytes only. It never opens either store.
func (c BuildClient) Stage(ctx context.Context, in ft.Intent, access ft.Access) error {
	if c.Exchange == nil || access.OpenExport == nil || in.CancelRequested ||
		!ft.MatchesGrant(in.Plan.Fence, in.Grant) ||
		in.Plan.Manifest.GetTool().GetClosureSha256() != access.Policy.Tool.ClosureSHA256 {
		return errExport
	}
	release, err := c.Runtime.Verify(ctx, access.ReleaseCommit)
	if err != nil {
		return err
	}
	req := in.Grant.Request
	release.Pins.Policy, release.Pins.Capabilities = req.GetPins().GetPolicy(), req.GetPins().GetCapabilities()
	binding := in.Binding
	if binding.Selection.RequiredProfile == "" {
		binding.Selection.RequiredProfile = req.GetPins().GetProfile()
	}
	scope, err := NewBuildScope(req, binding, release, c.Builder)
	if err != nil {
		return err
	}
	call := BuildCall{
		Operation: "deliver",
		Request:   BuildRequest{Scope: scope, Fence: in.Plan.Fence, Route: in.Route},
		Open:      access.OpenExport,
	}
	reply, err := c.Exchange(ctx, call)
	if err != nil || !lowerHex(reply.Closure, digestLength) || reply.Closure != access.Policy.Tool.ClosureSHA256 {
		return errors.Join(ErrExportUncertain, err)
	}
	return nil
}

// Handle runs one restricted operation under the recovered worker's identity.
func (s BuildService) Handle(ctx context.Context, call BuildCall) (BuildReply, error) {
	var reply BuildReply
	req := call.Request
	var ready ToolReadiness
	var err error
	switch call.Operation {
	case "read":
		ready, err = s.Read(ctx, req.Scope)
	case "produce":
		var receipt BuildReceipt
		receipt, err = s.Produce(ctx, req)
		ready.Receipt = &receipt
	case "deliver":
		reply.Closure, err = s.deliverGranted(ctx, req)
	case "protected":
		reply.Protected, err = s.Protected(ctx, req)
	default:
		return BuildReply{}, errExport
	}
	if err != nil {
		return BuildReply{}, err
	}
	reply.Cold = ready.Cold
	if ready.Receipt != nil {
		reply.Production = &ready.Receipt.Production
		reply.Closure = ready.Receipt.Evidence.ClosureSHA256
	}
	current, err := s.Current(ctx)
	if err != nil || !req.Scope.Builder.Matches(current) {
		return BuildReply{}, errExport
	}
	return reply, nil
}
