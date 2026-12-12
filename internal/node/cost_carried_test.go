package node

import (
	"os"
	"path/filepath"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestCostCarriedExitAnsweredByNode writes an exit record whose gate cost has a longest stall, a held time and GPU use, and
// checks that the node's answer to the exit record work carries all three, with the CPU time and peak memory.
func TestCostCarriedExitAnsweredByNode(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	const session = "costed"
	dir := v2HolderDir(rig.state, session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make the holder directory: %v", err)
	}
	// A holder that ended leaves its stdout spool beside its exit record, and the record is read only with the spool.
	if err := os.WriteFile(filepath.Join(dir, "stdout-00000000000000000000"), nil, 0o600); err != nil {
		t.Fatalf("write the spool: %v", err)
	}
	stall, held := int64(7_000_000), int64(2_500_000)
	exit := holder.Exit{
		Reason: holder.ReasonExited,
		Code:   3,
		Cost: &holder.GateCost{
			CPUUsec:          4200,
			PeakBytes:        8388608,
			GPU:              &holder.GPUUse{GPUUsec: 900_000, PeakVRAMBytes: 1 << 30},
			LongestStallUsec: &stall,
			HeldUsec:         &held,
		},
	}
	if err := holder.WriteExit(filepath.Join(dir, holder.ExitName), exit); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}

	exitWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}}
	wantResult(t, rig.answer(t, exitWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_ExitRecord{ExitRecord: &fleetv1.ExitAnswer{
			Written: true,
			Exit: &fleetv1.Exit{
				ExitReason: fleetv1.ExitReason_EXIT_REASON_EXITED,
				Code:       3,
				Cost: &fleetv1.GateCost{
					CpuUsec:          4200,
					PeakBytes:        8388608,
					LongestStallUsec: &stall,
					HeldUsec:         &held,
					Gpu:              &fleetv1.GPUUse{GpuUsec: 900_000, PeakVramBytes: 1 << 30},
				},
			},
		}},
	})
}
