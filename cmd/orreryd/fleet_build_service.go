package main

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// prepareBuild is the explicit preparation port. Inventory uses evidence
// alone. Never retry production after an ambiguous response.
func (p *productionReaders) prepareBuild(
	ctx context.Context,
	req *fv.FleetRequest,
	runtime fleetinstall.Runtime,
	binding fleet.Binding,
) (fleetinstall.BuildEvidence, error) {
	var empty fleetinstall.BuildEvidence
	expected, ports, err := p.buildRequest(ctx, req, runtime, binding)
	if err != nil {
		return empty, err
	}
	ready, err := ports.Read(ctx, expected.Scope)
	if err != nil {
		return empty, fmt.Errorf("inspect fixed build: %w", err)
	}
	if ready.Cold {
		if ready.Receipt != nil {
			return empty, errors.New("ambiguous fixed build readiness")
		}
		receipt, produceErr := ports.Produce(ctx, expected)
		if produceErr != nil {
			return empty, fmt.Errorf("prepare fixed build: %w", produceErr)
		}
		ready.Receipt = &receipt
	}
	if ready.Receipt == nil {
		return empty, errors.New("missing fixed build receipt")
	}
	digest, err := ports.Protected(ctx, expected)
	if err != nil {
		return empty, fmt.Errorf("reopen protected build: %w", err)
	}
	if err = ready.Receipt.Verify(expected, binding, digest); err != nil {
		return empty, fmt.Errorf("verify prepared tools: %w", err)
	}
	// Reopen approval, peer and worker publication through the passive reader.
	evidence, err := p.evidence(ctx, req, runtime, binding)
	if err != nil {
		return empty, err
	}
	published := fleetinstall.BuildReceipt{Production: expected, Evidence: evidence}
	if err = published.Verify(expected, binding, digest); err != nil {
		return empty, fmt.Errorf("changed tool publication: %w", err)
	}
	return evidence, nil
}

func (p *productionReaders) buildRequest(
	ctx context.Context,
	req *fv.FleetRequest,
	runtime fleetinstall.Runtime,
	binding fleet.Binding,
) (fleetinstall.BuildRequest, fleetinstall.DeploymentPorts, error) {
	var empty fleetinstall.BuildRequest
	approved, err := p.approval(ctx, req)
	if err != nil {
		return empty, fleetinstall.DeploymentPorts{}, err
	}
	ports, ok := p.tools[approved.Builder]
	if !ok {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("fixed tool readiness unavailable")
	}
	if approved.Fence.GetRequestId() != req.RequestId || approved.Fence.GetAttemptId() == "" ||
		!proto.Equal(approved.Fence.GetMachine(), ports.Builder.Worker.Machine) {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("missing authorized build fence")
	}
	current, err := ports.Current(ctx)
	if err != nil || !ports.Builder.Matches(current) {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("fixed tool identity changed")
	}
	scope, err := fleetinstall.NewBuildScope(req, binding, runtime, current)
	if err != nil {
		return empty, fleetinstall.DeploymentPorts{}, fmt.Errorf("bind fixed tool read: %w", err)
	}
	return fleetinstall.BuildRequest{Scope: scope, Fence: approved.Fence, Route: approved.Route}, ports, nil
}
