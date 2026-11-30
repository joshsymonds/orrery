package store

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// gateCostMeasured is the cost the GateCostKept tests store as measured: 1.5 seconds of CPU time and 64 MiB of peak
// memory.
func gateCostMeasured() *GateCost {
	return &GateCost{CPUUsec: 1_500_000, PeakBytes: 64 << 20}
}

// gateCostTime returns the second offset seconds after the base the GateCostKept tests stamp their writes with.
func gateCostTime(offset int64) time.Time {
	return time.Unix(1700000600+offset, 0)
}

// requireGateCost fails unless got is want: the same measured cost, or both nil for a cost that was not measured.
func requireGateCost(t *testing.T, what string, got, want *GateCost) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s cost = %+v, want %+v", what, got, want)
	}
}

// TestGateCostKeptOnCapture ends one capture with a measured cost and another without one, then reads both back: the
// measured capture keeps its cost, and the other reads as not measured.
func TestGateCostKeptOnCapture(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	shareAddCapture(t, s, Capture{
		ID: "cap-measured", Epic: shareEpicA, Step: shareGathererA, Commit: shareCommit, Created: shareTime(10),
	})
	shareAddCapture(t, s, Capture{
		ID: "cap-unmeasured", Epic: shareEpicA, Step: shareGathererA, Commit: shareCommit, Created: shareTime(11),
	})
	if err := s.RecordCaptureEnd(ctx, "cap-measured", EvidenceCapture{
		Exit: 0, LogHash: "sha256-log", At: shareTime(20), Cost: gateCostMeasured(),
	}); err != nil {
		t.Fatalf("RecordCaptureEnd cap-measured: %v", err)
	}
	if err := s.RecordCaptureEnd(ctx, "cap-unmeasured", EvidenceCapture{Exit: 0, At: shareTime(21)}); err != nil {
		t.Fatalf("RecordCaptureEnd cap-unmeasured: %v", err)
	}

	measured, err := s.Capture(ctx, "cap-measured")
	if err != nil {
		t.Fatalf("Capture cap-measured: %v", err)
	}
	requireGateCost(t, "capture cap-measured", measured.Cost, gateCostMeasured())

	unmeasured, err := s.Capture(ctx, "cap-unmeasured")
	if err != nil {
		t.Fatalf("Capture cap-unmeasured: %v", err)
	}
	requireGateCost(t, "capture cap-unmeasured", unmeasured.Cost, nil)
}

// TestGateCostKeptOnNodeCheck ends one node check with a measured cost and another without one, then reads both back:
// the measured check keeps its cost, and the other reads as not measured.
func TestGateCostKeptOnNodeCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	const epic = "orrery-6a7b8c9/epic-gatecost"
	for _, id := range []string{"check-measured", "check-unmeasured"} {
		check := NodeCheck{
			ID: id, Epic: epic, Path: "gate-tests", Revision: "rev-1", Argv: []string{"make", "check"}, Limit: 60,
		}
		if err := s.AddNodeCheck(ctx, check, gateCostTime(0)); err != nil {
			t.Fatalf("AddNodeCheck %s: %v", id, err)
		}
	}
	measuredEnd := NodeCheckEnd{Exit: 0, Cost: gateCostMeasured()}
	if err := s.EndNodeCheck(ctx, "check-measured", measuredEnd, gateCostTime(5)); err != nil {
		t.Fatalf("EndNodeCheck check-measured: %v", err)
	}
	if err := s.EndNodeCheck(ctx, "check-unmeasured", NodeCheckEnd{Exit: 1}, gateCostTime(6)); err != nil {
		t.Fatalf("EndNodeCheck check-unmeasured: %v", err)
	}

	measured, err := s.NodeCheck(ctx, "check-measured")
	if err != nil {
		t.Fatalf("NodeCheck check-measured: %v", err)
	}
	requireGateCost(t, "node check check-measured", measured.Cost, gateCostMeasured())

	unmeasured, err := s.NodeCheck(ctx, "check-unmeasured")
	if err != nil {
		t.Fatalf("NodeCheck check-unmeasured: %v", err)
	}
	requireGateCost(t, "node check check-unmeasured", unmeasured.Cost, nil)
}

// TestGateCostKeptOnStepCheck returns a step with a gate check that measured its cost and a check that did not, and
// reads the step back: the gate check keeps its cost, and the other check reads as not measured.
func TestGateCostKeptOnStepCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s-gate")}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}
	checks := []StepCheck{
		{Round: 1, Name: "gate", OK: true, Detail: "green", Cost: gateCostMeasured()},
		{Round: 1, Name: "owned", OK: true, Detail: "clean"},
	}
	if err := s.ApplyEngine(
		ctx,
		[]EngineOp{StepReturn{ID: "s-gate", Result: "done", Checks: checks}},
		engineNowAt(),
	); err != nil {
		t.Fatalf("ApplyEngine return: %v", err)
	}

	got, err := s.Step(ctx, "s-gate")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if len(got.Checks) != 2 {
		t.Fatalf("Step has %d checks, want 2", len(got.Checks))
	}
	requireGateCost(t, "step check gate", got.Checks[0].Cost, gateCostMeasured())
	requireGateCost(t, "step check owned", got.Checks[1].Cost, nil)
}

// TestGateCostKeptStepCheckJSONKey checks the JSON of a step check: a measured cost is kept under the key cost, an
// unmeasured one has no such key, and a stored check without the key reads as not measured.
func TestGateCostKeptStepCheckJSONKey(t *testing.T) {
	t.Parallel()
	measured, err := json.Marshal(StepCheck{Round: 1, Name: "gate", OK: true, Cost: gateCostMeasured()})
	if err != nil {
		t.Fatalf("marshal measured check: %v", err)
	}
	if !strings.Contains(string(measured), `"cost":{"cpu_usec":1500000,"peak_bytes":67108864}`) {
		t.Errorf("measured check JSON = %s, want its cost under the key cost", measured)
	}

	unmeasured, err := json.Marshal(StepCheck{Round: 1, Name: "gate", OK: true})
	if err != nil {
		t.Fatalf("marshal unmeasured check: %v", err)
	}
	if strings.Contains(string(unmeasured), `"cost"`) {
		t.Errorf("unmeasured check JSON = %s, want no cost key", unmeasured)
	}

	stored, err := decodeStepChecks(`[{"round":1,"name":"gate","ok":true}]`)
	if err != nil {
		t.Fatalf("decode stored checks: %v", err)
	}
	requireGateCost(t, "stored check without the cost key", stored[0].Cost, nil)
}
