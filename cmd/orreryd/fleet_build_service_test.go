//go:build linux

package main

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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
	expected := receipt.Production
	fence := expected.Fence
	fence.BoardId = "board"
	fence.BoardGeneration = proto.Uint64(1)
	fence.RulingId = "ruling"
	fence.GrantId = "grant"
	fence.LeaseId = "lease"
	fence.HolderId = "holder"
	fence.ManifestSha256 = policyHash("intent")
	approval.Fence = fence
	h.publish(t, name, approval)
	digest, err := receipt.Digest()
	if err != nil {
		t.Fatal(err)
	}
	req := expected.Scope.Request
	binding := h.jobs[id].Binding
	binding.Arrived = req.Arrived.AsTime()
	runtime := fleetinstall.Runtime{Commit: expected.Scope.Commit, Pins: expected.Scope.Pins}
	grant := ft.Grant{
		Request: req,
		Board:   &fv.FleetRecord{RecordId: "board", Body: &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1}}},
		Ruling: &fv.FleetRecord{
			RecordId: "ruling",
			Body:     &fv.FleetRecord_Ruling{Ruling: &fv.FleetRuling{Decision: fv.FleetDecision_FLEET_DECISION_GRANT}},
		},
		Lease: &fv.FleetRecord{
			RecordId: "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{HolderId: "holder", GrantId: "grant", Machine: fence.Machine},
			},
		},
		Attempt: &fv.FleetRecord{RecordId: fence.AttemptId},
	}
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
	open := func() InstallationRecords {
		out, openErr := productionController(ctx, h.state, h.connections, h.executable)
		if openErr != nil || out.Evaluate != nil || out.Records.PrepareBuild == nil {
			t.Fatalf("controller construction: %v", openErr)
		}
		return out.Records
	}
	records := open()
	if _, err = records.Receipt(ctx, req, runtime, binding); err == nil || calls != 0 {
		t.Fatal("cold inventory initiated work")
	}
	if _, err = records.PrepareBuild(ctx, req, runtime, binding); err == nil || calls != 0 {
		t.Fatal("prepared without ruling")
	}
	authorized = true
	check := func(records InstallationRecords) {
		evidence, prepareErr := records.PrepareBuild(ctx, req, runtime, binding)
		actual, hashErr := (fleetinstall.BuildReceipt{Production: expected, Evidence: evidence}).Digest()
		if prepareErr != nil || hashErr != nil || actual != digest || calls != 1 {
			t.Fatalf("production=%d receipt=%s err=%v hash=%v", calls, actual, prepareErr, hashErr)
		}
		t.Logf(
			"approved builder=%s production calls=%d controller evaluations=0 receipt=%s protected=%s",
			approval.Builder,
			calls,
			actual,
			h.protected[id],
		)
	}
	check(records)
	check(open())
	h.protected[id] = policyHash("substitution")
	if _, err = records.PrepareBuild(ctx, req, runtime, binding); err == nil || calls != 1 {
		t.Fatal("accepted substituted receipt or repeated production")
	}
	t.Log(
		"cold inventory passive, withheld ruling refused, restart reused publication, substituted protected digest refused",
	)
}
