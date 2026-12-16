//go:build linux

package main

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

func TestFleetR9_BuildService(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	const id = "original"
	name := h.approve(t, id)
	var approval approvedOccurrence
	if _, err := protectedRecord(h.root, name, &approval); err != nil {
		t.Fatal(err)
	}
	receipt := h.receipts[id]
	req := receipt.Production.Scope.Request
	approval.Fence = nil
	h.publish(t, name, approval)
	f := stagingFixture{installedHome: h.installedHome}
	f.builder.access.Candidate.Route = approval.Route
	f.grant(t, req)
	grant := f.intent.Grant
	plan, err := ft.PreparationPlan(grant, receipt.Production.Scope.BindingSHA256)
	stagingCheck(t, err)
	f.plan(t, plan.Manifest)
	receipt.Production.Fence = f.intent.Plan.Fence
	h.receipts[id] = receipt
	binding := h.jobs[id].Binding
	binding.Arrived = req.Arrived.AsTime()
	f.intent.Binding = binding
	digest, err := receipt.Digest()
	stagingCheck(t, err)
	calls := 0
	authorized := false
	h.connections.Tools = func(ctx context.Context, state ControllerState, f FixedService) (fleetinstall.DeploymentPorts, error) {
		ports, openErr := h.tools(ctx, state, f)
		read := ports.Read
		ports.Read = func(ctx context.Context, s fleetinstall.BuildScope) (fleetinstall.ToolReadiness, error) {
			if calls == 0 {
				return fleetinstall.ToolReadiness{Cold: true}, nil
			}
			return read(ctx, s)
		}
		ports.Authorize = func(context.Context, fleetinstall.BuildRequest) (ft.Grant, error) {
			if !authorized {
				return ft.Grant{}, nil
			}
			return grant, nil
		}
		ports.Produce = func(_ context.Context, r fleetinstall.BuildRequest) (fleetinstall.BuildReceipt, error) {
			calls++
			if err := receipt.Verify(r, binding, digest); err != nil {
				t.Fatal(err)
			}
			h.protected[id] = digest
			return receipt, nil
		}
		return ports, openErr
	}
	open := func() InstalledServices {
		out, openErr := productionController(ctx, h.state, h.connections, h.executable)
		out = awaitControllerSettled(t, out)
		if openErr != nil || out.Evaluate != nil || len(out.Tools) != 1 {
			t.Fatalf("controller construction: %v", openErr)
		}
		service := out.InstalledServices
		service.deployments = out.Tools
		service.Work.Deployment = service.deployment
		service.Work.Job = service.job
		return service
	}
	service := open()
	job, err := service.job(ctx, id)
	stagingCheck(t, err)
	if job.Production != nil || job.ColdBuilders[approval.Builder] != receipt.Production.Scope.BindingSHA256 ||
		calls != 0 {
		t.Fatal("missing passive cold discovery")
	}
	access := ft.Access{Endpoint: ft.Endpoint{Worker: receipt.Evidence.Builder.Worker}, Policy: ft.Policy{Cold: true}}
	if err = service.stageTools(ctx, f.intent, access); err == nil || calls != 0 {
		t.Fatal("prepared without ruling")
	}
	authorized = true
	stagingCheck(t, service.stageTools(ctx, f.intent, access))
	for _, reader := range []InstalledServices{service, open()} {
		published, readErr := reader.job(ctx, id)
		stagingCheck(t, readErr)
		if published.Production == nil || published.BuildDigest != digest || calls != 1 {
			t.Fatal("unverified production or repeated evaluation")
		}
		actual, hashErr := published.Production.Digest()
		stagingCheck(t, hashErr)
		if actual != digest {
			t.Fatal("changed receipt")
		}
		t.Logf(
			"approved builder=%s production calls=%d controller evaluations=0 receipt=%s protected=%s",
			approval.Builder,
			calls,
			actual,
			h.protected[id],
		)
	}
	h.protected[id] = policyHash("substitution")
	if _, err = service.job(ctx, id); err == nil || calls != 1 {
		t.Fatal("accepted substituted receipt or repeated production")
	}
	t.Log(
		"cold inventory passive, withheld ruling refused, restart reused publication, substituted protected digest refused",
	)
}
