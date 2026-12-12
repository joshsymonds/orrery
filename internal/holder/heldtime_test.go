package holder

import (
	"path/filepath"
	"reflect"
	"testing"
)

// TestHeldTimeReadFromFullPressure checks that a gate's exit record carries the full total of its scope's cpu.pressure,
// read as the child ends. The child stands in for the kernel: it writes the pressure file before it ends, and the some
// total differs from the full one, so the holder must read the full line.
func TestHeldTimeReadFromFullPressure(t *testing.T) {
	t.Parallel()
	mem, scope := fakeCostScope(t)
	writeScopeFile(t, scope, "cpu.stat", "usage_usec 4200\n")
	writeScopeFile(t, scope, "memory.peak", "8388608\n")
	pressure := filepath.Join(scope, "cpu.pressure")
	script := "printf 'some avg10=0.00 avg60=0.00 avg300=0.00 total=111\\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=2222\\n' > \"$1\"; exit 0"
	cfg := costHolderConfig(t, mem, gateTestLimit, "-c", script, "sh", pressure)
	run := startHolder(t.Context(), t, cfg)
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	held := int64(2222)
	want := &GateCost{CPUUsec: 4200, PeakBytes: 8388608, HeldUsec: &held}
	if !reflect.DeepEqual(run.exit.Cost, want) || run.exit.CostUnread != "" {
		t.Errorf("Run's exit cost = %+v, unread %q; want %+v, unread none", run.exit.Cost, run.exit.CostUnread, want)
	}
	if got := readExitFile(t, cfg.Dir); !reflect.DeepEqual(got.Cost, want) || got.CostUnread != "" {
		t.Errorf("exit file cost = %+v, unread %q; want %+v, unread none", got.Cost, got.CostUnread, want)
	}
}

// TestHeldTimeNoneWithoutPressureFile checks that a scope with no cpu.pressure file, or one whose full line is missing or
// holds no total count, records its CPU time and peak with no held time, and records no cost-unread reason.
func TestHeldTimeNoneWithoutPressureFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		pressure string
		write    bool
	}{
		{name: "no cpu.pressure file"},
		{name: "full line missing", pressure: "some avg10=0.00 avg60=0.00 avg300=0.00 total=111\n", write: true},
		{name: "full total not a count", pressure: "full avg10=0.00 total=lots\n", write: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, scope := fakeCostScope(t)
			writeScopeFile(t, scope, "cpu.stat", "usage_usec 4200\n")
			writeScopeFile(t, scope, "memory.peak", "8388608\n")
			if tc.write {
				writeScopeFile(t, scope, "cpu.pressure", tc.pressure)
			}
			cfg := costHolderConfig(t, mem, gateTestLimit, "-c", "exit 0")
			run := startHolder(t.Context(), t, cfg)
			if err := run.wait(t); err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			want := &GateCost{CPUUsec: 4200, PeakBytes: 8388608}
			if !reflect.DeepEqual(run.exit.Cost, want) || run.exit.CostUnread != "" {
				t.Errorf("Run's exit cost = %+v, unread %q; want %+v, unread none",
					run.exit.Cost, run.exit.CostUnread, want)
			}
		})
	}
}
