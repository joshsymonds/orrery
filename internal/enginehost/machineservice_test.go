package enginehost

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// machineRPC is one Machines RPC a test calls: its name, the ruling tool that reads it, and the call itself.
type machineRPC struct {
	name string
	tool string
	// stub is whether the RPC is still a stub, refused as unimplemented until the ruling tool that reads it is built.
	stub bool
	call func(context.Context, enginev1connect.MachinesClient) error
}

// machineRPCs returns each Machines RPC, called with a request that names a machine, a window and a command.
func machineRPCs() []machineRPC {
	return []machineRPC{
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

// TestMachinesService_StubsUnimplemented checks that each Machines RPC still a stub, called through the Machines handler
// of a server whose machine reader is a zero MachineReads, is refused as unimplemented, with a message that names the
// ruling tool that waits on it.
func TestMachinesService_StubsUnimplemented(t *testing.T) {
	t.Parallel()
	client := machineTestClient(t, ServeConfig{Machines: &MachineReads{}})
	for _, rpc := range machineRPCs() {
		if !rpc.stub {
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
