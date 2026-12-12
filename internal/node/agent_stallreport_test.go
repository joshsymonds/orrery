package node

import (
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestStallReportLaunchGateWorkPointReachesLaunch checks that a gate_launch Work's stall point and the number of runs it is
// read from reach the hostexec.Launch the agent makes for the gate: 2.5 seconds over 4 runs.
func TestStallReportLaunchGateWorkPointReachesLaunch(t *testing.T) {
	t.Parallel()
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: &fleetv1.GateSpec{
		Session:        "stall-point",
		Path:           "/bin/sh",
		StallPointUsec: 2_500_000,
		StallPointRuns: 4,
	}}}}
	got := gateLaunchOf(work.GetGateLaunch().GetGate())
	if got.StallPoint != 2500*time.Millisecond || got.StallPointRuns != 4 {
		t.Fatalf("launch stall point = %v over %d runs, want 2.5s over 4 runs", got.StallPoint, got.StallPointRuns)
	}
}
