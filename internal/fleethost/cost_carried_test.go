package fleethost_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestCostCarriedExitAnsweredByNodeReadByFleethost writes an exit record whose gate cost has a longest stall, a held time and
// GPU use, has the fixture's node answer its exit record work, and checks that the fleethost read of the answer returns all
// three, with the CPU time and peak memory.
func TestCostCarriedExitAnsweredByNodeReadByFleethost(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.keeper.reply = func(work *fleetv1.Work) (*fleetv1.Result, error) {
		return f.keeper.agent.Answer(t.Context(), work), nil
	}
	dir, err := holder.SessionDir(f.keeper.holders, "costed")
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make the holder directory: %v", err)
	}
	// A holder that ended leaves its stdout spool beside its exit record, and the record is read only with the spool.
	if err = os.WriteFile(filepath.Join(dir, "stdout-00000000000000000000"), nil, 0o600); err != nil {
		t.Fatalf("write the spool: %v", err)
	}
	stall, held := int64(7_000_000), int64(2_500_000)
	want := holder.Exit{
		Reason: holder.ReasonExited,
		Code:   3,
		Stdout: "done\n",
		Cost: &holder.GateCost{
			CPUUsec:          4200,
			PeakBytes:        8388608,
			GPU:              &holder.GPUUse{GPUUsec: 900_000, PeakVRAMBytes: 1 << 30},
			LongestStallUsec: &stall,
			HeldUsec:         &held,
		},
	}
	if err = holder.WriteExit(filepath.Join(dir, holder.ExitName), want); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}

	got, found := f.host.Exec().ExitRecord(dir)
	if !found {
		t.Fatal("ExitRecord found no record, want the holder's record")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExitRecord = %+v, want %+v", got, want)
	}
}
