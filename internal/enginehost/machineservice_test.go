package enginehost

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// machineRPC is one Machines RPC a test calls: its name, the ruling tool that reads it, and the call itself.
type machineRPC struct {
	name string
	tool string
	// scopedOnly marks the calls that require an installed scoped reader even with no page.
	scopedOnly bool
	call       func(context.Context, enginev1connect.MachinesClient) error
}

// machineRPCs returns each Machines RPC, called with a request that names a machine, a window and a command.
func machineRPCs() []machineRPC {
	return []machineRPC{
		{name: "RunEstimates", tool: "run_estimates", scopedOnly: true,
			call: func(ctx context.Context, client enginev1connect.MachinesClient) error {
				_, err := client.RunEstimates(ctx, connect.NewRequest(&v1.RunEstimatesRequest{Request: "q1"}))
				return err
			}},
		{name: "WardenBoard", tool: "warden_board", scopedOnly: true,
			call: func(ctx context.Context, client enginev1connect.MachinesClient) error {
				_, err := client.WardenBoard(ctx, connect.NewRequest(&v1.WardenBoardRequest{Request: "q1"}))
				return err
			}},
		{
			name: "MachineNow", tool: "machine_now",
			call: func(ctx context.Context, client enginev1connect.MachinesClient) error {
				_, err := client.MachineNow(ctx, connect.NewRequest(&v1.MachineNowRequest{Machine: "machine-a"}))
				return err
			},
		},
		{
			name: "MachineHistory", tool: "machine_history",
			call: func(ctx context.Context, client enginev1connect.MachinesClient) error {
				_, err := client.MachineHistory(ctx, connect.NewRequest(&v1.MachineHistoryRequest{
					Machine: "machine-a", Minutes: 10,
				}))
				return err
			},
		},
		{
			name: "CommandMetrics", tool: "command_metrics",
			call: func(ctx context.Context, client enginev1connect.MachinesClient) error {
				_, err := client.CommandMetrics(ctx, connect.NewRequest(&v1.CommandMetricsRequest{
					Project: "orrery", Argv: []string{"go", "test"},
				}))
				return err
			},
		},
	}
}

// machineTestClient serves the Machines service configured by cfg over httptest, and returns the client that dials it.
func machineTestClient(t *testing.T, cfg ServeConfig) enginev1connect.MachinesClient {
	t.Helper()
	srv := httptest.NewServer(NewHandler(cfg))
	t.Cleanup(srv.Close)
	return enginev1connect.NewMachinesClient(srv.Client(), srv.URL)
}

// TestMachinesService_NilReaderUnavailable checks that each Machines RPC, called through the Machines handler of a
// server with no machine reader, is refused as unavailable.
func TestMachinesService_NilReaderUnavailable(t *testing.T) {
	t.Parallel()
	client := machineTestClient(t, ServeConfig{})
	for _, rpc := range machineRPCs() {
		t.Run(rpc.name, func(t *testing.T) {
			t.Parallel()
			err := rpc.call(t.Context(), client)
			if err == nil {
				t.Fatalf("%s succeeded with no machine reader, want code %v", rpc.name, connect.CodeUnavailable)
			}
			if got := connect.CodeOf(err); got != connect.CodeUnavailable {
				t.Fatalf("%s: code %v (%v), want %v", rpc.name, got, err, connect.CodeUnavailable)
			}
		})
	}
}

// TestMachinesService_StubsUnimplemented checks that each missing scoped adapter, called through the Machines handler
// of a server whose machine reader is a zero MachineReads, is refused as unimplemented, with a message that names the
// ruling tool that waits on it.
func TestMachinesService_StubsUnimplemented(t *testing.T) {
	t.Parallel()
	client := machineTestClient(t, ServeConfig{Machines: &MachineReads{}})
	for _, rpc := range machineRPCs() {
		if !rpc.scopedOnly {
			// MachineNow, MachineHistory and CommandMetrics are built: a zero reader has no store to read, so they are
			// not called here.
			continue
		}
		t.Run(rpc.name, func(t *testing.T) {
			t.Parallel()
			err := rpc.call(t.Context(), client)
			if err == nil {
				t.Fatalf("%s succeeded through the stubs, want code %v", rpc.name, connect.CodeUnimplemented)
			}
			if got := connect.CodeOf(err); got != connect.CodeUnimplemented {
				t.Fatalf("%s: code %v (%v), want %v", rpc.name, got, err, connect.CodeUnimplemented)
			}
			if !strings.Contains(err.Error(), rpc.tool) {
				t.Fatalf("%s refusal %q does not name the %s tool", rpc.name, err, rpc.tool)
			}
		})
	}
}

func TestFleetSignals_ScopedReads(t *testing.T) {
	t.Parallel()
	client := machineTestClient(t, ServeConfig{Machines: &MachineReads{}, Signals: SignalAccess{
		Resolve: func(_ context.Context, caller store.EpicCaller) (SignalScope, error) {
			if caller.Session != "trusted" {
				return SignalScope{}, connect.NewError(connect.CodePermissionDenied, nil)
			}
			return SignalScope{Session: caller.Session, Project: "own"}, nil
		},
		Estimates: func(_ context.Context, scope SignalScope, q *v1.RunEstimatesRequest) (*v1.RunEstimatesResponse, error) {
			if scope.Project != q.GetProject() {
				return nil, refuseEpic(connect.CodePermissionDenied, "foreign")
			}
			if q.GetPage().GetSnapshot() != "current" {
				return nil, refuseEpic(connect.CodeFailedPrecondition, "stale")
			}
			return &v1.RunEstimatesResponse{Page: &v1.SignalPageResult{Snapshot: "current"}}, nil
		},
	}})
	for _, tc := range []struct {
		session, project, snapshot string
		code                       connect.Code
	}{
		{"", "own", "current", connect.CodePermissionDenied},
		{"unknown", "own", "current", connect.CodePermissionDenied},
		{"trusted", "foreign", "current", connect.CodePermissionDenied},
		{"trusted", "own", "old", connect.CodeFailedPrecondition},
		{"trusted", "own", "current", 0},
	} {
		req := connect.NewRequest(
			&v1.RunEstimatesRequest{Project: tc.project, Page: &v1.SignalPage{Snapshot: tc.snapshot}},
		)
		req.Header().Set(protocol.HeaderSession, tc.session)
		res, err := client.RunEstimates(t.Context(), req)
		if tc.code == 0 {
			if err != nil || res.Msg.GetPage().GetSnapshot() != "current" {
				t.Fatalf("authorized response: %v %v", res, err)
			}
		} else if res != nil || connect.CodeOf(err) != tc.code {
			t.Fatalf("%v: got %v, %v", tc, res, err)
		}
	}
	_, err := client.MachineHistory(
		t.Context(),
		connect.NewRequest(&v1.MachineHistoryRequest{Machine: "m", Signals: []string{"cpu"}}),
	)
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("selector fell through to legacy history: %v", err)
	}
}

func TestFleetSignals_NoSilentEstimateFallback(t *testing.T) {
	t.Parallel()
	legacy := &fakeServedRunner{id: "unexpected"}
	estimate := &fleetv1.FleetDimensions{}
	for _, runner := range []CommandRunner{legacy, &CommandRuns{}} {
		service := commandService{runs: runner}
		res, err := service.RunCommand(
			t.Context(),
			connect.NewRequest(&v1.RunCommandRequest{Argv: []string{"test"}, Estimate: estimate}),
		)
		if res != nil || connect.CodeOf(err) != connect.CodeUnavailable || len(legacy.served()) != 0 {
			t.Fatalf("estimated launch reached old Start: %v, %v", res, err)
		}
	}
	service := evidenceService{captures: &Captures{}}
	res, err := service.CaptureEvidence(t.Context(), connect.NewRequest(&v1.CaptureEvidenceRequest{Estimate: estimate}))
	if res != nil || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("estimated capture: %v, %v", res, err)
	}
}
