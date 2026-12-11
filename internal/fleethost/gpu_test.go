package fleethost_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestGPUReadingsCarriedIntoHostState checks that the GPU fields of the newest health's readings are the GPU fields of the
// host's state: the GPUs, their busy GPUs, and the VRAM total and used in bytes.
func TestGPUReadingsCarriedIntoHostState(t *testing.T) {
	t.Parallel()
	readings := healthReadings()
	readings.Gpus = 2
	readings.GpuBusy = 1.5
	readings.VramTotal = 120 << 30
	readings.VramUsed = 21 << 30
	keeper := &healthKeeper{health: &fleetv1.Health{Readings: readings}, received: healthReceivedAt()}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})

	got, err := host.HostState(t.Context())
	if err != nil {
		t.Fatalf("HostState: %v", err)
	}
	if got.GPUs != 2 {
		t.Fatalf("HostState GPUs = %v, want 2", got.GPUs)
	}
	if got.GPUBusy != 1.5 {
		t.Fatalf("HostState GPUBusy = %v, want 1.5", got.GPUBusy)
	}
	if got.VRAMBytes != 120<<30 {
		t.Fatalf("HostState VRAMBytes = %v, want %v", got.VRAMBytes, uint64(120<<30))
	}
	if got.VRAMUsed != 21<<30 {
		t.Fatalf("HostState VRAMUsed = %v, want %v", got.VRAMUsed, uint64(21<<30))
	}
}
