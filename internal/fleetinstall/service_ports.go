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
	scope := expected.Scope
	occurrence, err := component("binding-v1", binding)
	if err != nil || occurrence.Sha256 != scope.BindingSHA256 || binding.RequestID != scope.Request.GetRequestId() ||
		!scope.Builder.Matches(r.Evidence.Builder) || expected.Fence.GetRequestId() != binding.RequestID ||
		expected.Fence.GetAttemptId() == "" || !proto.Equal(expected.Fence.GetMachine(), scope.Builder.Worker.Machine) {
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
	if site.Read == nil && site.ReadGrant == nil {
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
