package holder

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"
)

// costedExit returns an exit record whose gate cost carries a longest stall, a held time and GPU use.
func costedExit() Exit {
	stall, held := int64(7_000_000), int64(2_500_000)
	return Exit{
		Reason: ReasonExited,
		Code:   3,
		Stdout: "done\n",
		Cost: &GateCost{
			CPUUsec:          4200,
			PeakBytes:        8388608,
			GPU:              &GPUUse{GPUUsec: 900_000, PeakVRAMBytes: 1 << 30},
			LongestStallUsec: &stall,
			HeldUsec:         &held,
		},
	}
}

// TestCostCarriedExitMessageAndFileKeepAllThree checks that an exit record whose cost has a longest stall, a held time and
// GPU use reads back with all three: through exitMessage and exitFromMessage, through the exit file WriteExit writes, and
// through the exit frame WriteFrame writes.
func TestCostCarriedExitMessageAndFileKeepAllThree(t *testing.T) {
	t.Parallel()
	want := costedExit()

	if got := exitFromMessage(exitMessage(&want)); !reflect.DeepEqual(*got, want) {
		t.Errorf("exit message read back = %+v, want %+v", *got, want)
	}

	path := filepath.Join(t.TempDir(), ExitName)
	if err := WriteExit(path, want); err != nil {
		t.Fatalf("WriteExit: %v", err)
	}
	if got := readExitRecord(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("exit file read back = %+v, want %+v", got, want)
	}

	var buf bytes.Buffer
	if err := WriteFrame(&buf, Frame{Type: TypeExit, Exit: &want}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	frame, err := NewFrameReader(&buf).Read()
	if err != nil {
		t.Fatalf("read exit frame: %v", err)
	}
	if frame.Exit == nil || !reflect.DeepEqual(*frame.Exit, want) {
		t.Errorf("exit frame read back = %+v, want exit %+v", frame.Exit, want)
	}
}

// TestCostCarriedUnsetLongestStallAndHeldReadBackNil checks that a cost whose longest stall, held time and GPU use are unset
// reads back with them unset, and not as zero values.
func TestCostCarriedUnsetLongestStallAndHeldReadBackNil(t *testing.T) {
	t.Parallel()
	want := Exit{Reason: ReasonExited, Code: 0, Cost: &GateCost{CPUUsec: 4200, PeakBytes: 8388608}}

	got := exitFromMessage(exitMessage(&want))
	if got.Cost == nil || got.Cost.LongestStallUsec != nil || got.Cost.HeldUsec != nil || got.Cost.GPU != nil {
		t.Errorf("cost read back = %+v, want its longest stall, held time and GPU unset", got.Cost)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("exit message read back = %+v, want %+v", *got, want)
	}
}
