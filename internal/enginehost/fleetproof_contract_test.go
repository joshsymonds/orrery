package enginehost

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

type proofProbe struct {
	controls atomic.Int32
	reads    atomic.Int32
}

func (probe *proofProbe) ExerciseFleet(_ context.Context, req *connect.Request[v1.ExerciseFleetRequest]) (
	*connect.Response[v1.ExerciseFleetResponse], error,
) {
	probe.controls.Add(1)
	return connect.NewResponse(&v1.ExerciseFleetResponse{ExerciseId: req.Msg.ExerciseId}), nil
}

func (probe *proofProbe) GetFleetReceipt(_ context.Context, req *connect.Request[v1.GetFleetReceiptRequest]) (
	*connect.Response[v1.GetFleetReceiptResponse], error,
) {
	probe.reads.Add(1)
	return connect.NewResponse(&v1.GetFleetReceiptResponse{
		Receipt: &v1.FleetReceiptRef{ReceiptId: req.Msg.ReceiptId}, OffsetBytes: req.Msg.OffsetBytes,
	}), nil
}

func TestFleetR12_ControlSurface(t *testing.T) {
	t.Parallel()
	probe := &proofProbe{}
	configured := ServeConfig{FleetProofControl: probe, FleetReceipts: probe}
	for _, tc := range []struct {
		name          string
		handler       http.Handler
		control, read connect.Code
	}{
		{"disabled", NewHandler(ServeConfig{}), connect.CodeUnavailable, connect.CodeUnavailable},
		{"read only", NewHandler(ServeConfig{FleetReceipts: probe}), connect.CodeUnavailable, 0},
		{"control only", NewHandler(ServeConfig{FleetProofControl: probe}), 0, connect.CodeUnavailable},
		{"relay", NewRelayHandler(configured), connect.CodeUnimplemented, connect.CodeUnimplemented},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			control := enginev1connect.NewFleetProofControlClient(srv.Client(), srv.URL)
			reader := enginev1connect.NewFleetReceiptsClient(srv.Client(), srv.URL)
			started, err := control.ExerciseFleet(t.Context(), connect.NewRequest(&v1.ExerciseFleetRequest{
				Scenario: &v1.FleetScenarioRef{Version: 1, ScenarioId: "quartet"}, ExerciseId: "exercise-amber",
			}))
			if tc.control == 0 {
				if err != nil || started.Msg.ExerciseId != "exercise-amber" {
					t.Fatalf("configured control: %v, %v", started, err)
				}
			} else if connect.CodeOf(err) != tc.control {
				t.Errorf("control: %v, want %v", err, tc.control)
			}
			page, err := reader.GetFleetReceipt(t.Context(), connect.NewRequest(&v1.GetFleetReceiptRequest{
				ReceiptId: "receipt-amber", OffsetBytes: 8, LimitBytes: 4,
			}))
			if tc.read == 0 {
				if err != nil || page.Msg.GetReceipt().GetReceiptId() != "receipt-amber" || page.Msg.OffsetBytes != 8 {
					t.Fatalf("configured reader: %v, %v", page, err)
				}
			} else if connect.CodeOf(err) != tc.read {
				t.Errorf("reader: %v, want %v", err, tc.read)
			}
		})
	}
	t.Cleanup(func() {
		if probe.controls.Load() != 1 || probe.reads.Load() != 1 {
			t.Errorf(
				"only configured session handlers may run: control=%d read=%d",
				probe.controls.Load(),
				probe.reads.Load(),
			)
		}
	})
}
