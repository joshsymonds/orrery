package fleet

import (
	"math"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func checkRestrictions(t *testing.T) {
	t.Helper()
	candidate := privateCandidate()
	lease := &fleetv1.FleetLease{Machine: candidate.Destination, DeviceIds: []string{"gpu2"}}
	candidate.Inventory.Facts.Leases = []*fleetv1.FleetRecord{{Body: &fleetv1.FleetRecord_Lease{Lease: lease}}}
	eligible(t, candidate)
	candidate.Profile.Exclusive.Host = true
	denied(t, candidate, "host exclusivity", "busy", "exclusive.host")
	candidate.Profile.Exclusive.Host = false
	lease.ExclusiveHost = true
	denied(t, candidate, "existing host exclusivity", "busy", "exclusive.host")
	lease.ExclusiveHost = false
	lease.DeviceIds = []string{"gpu1"}
	denied(t, candidate, "device exclusivity", "busy", "exclusive.device")
	lease.DeviceIds = nil
	lease.Resources = []string{"kit"}
	denied(t, candidate, "resource exclusivity", "busy", "exclusive.resources")
	lease.Released = true
	eligible(t, candidate)

	for _, trial := range []struct {
		label, code, field string
		alter              func(*Candidate)
	}{
		{"unlisted input", "input", "inputs", func(c *Candidate) { c.Inputs = []string{"SECRET"} }},
		{"unlisted output", "artifact", "outputs.paths", func(c *Candidate) { c.Outputs[0].Path = "SECRET" }},
		{"nonregular output", "artifact", "outputs.paths", func(c *Candidate) { c.Outputs[0].Regular = false }},
		{"private path", "path", "outputs.paths", func(c *Candidate) { c.Inventory.OutputCap.Paths = nil }},
		{"output traversal", "path", "outputs.paths", func(c *Candidate) { c.Profile.Outputs.Paths[0] = "../SECRET" }},
		{"private ceiling", "size", "outputs.max_bytes", func(c *Candidate) { c.Inventory.OutputCap.MaxBytes = 31 }},
		{"combined output", "size", "outputs.max_bytes", func(c *Candidate) {
			c.Outputs = append(c.Outputs, Artifact{Regular: true, Dump: true, Delivery: DeliveryLocal, Path: "out/dump", Bytes: math.MaxInt64})
		}},
		{"local-only output", "return", "outputs.return", func(c *Candidate) { c.Profile.Outputs.Return = DeliveryLocal }},
		{"private return", "return", "outputs.return", func(c *Candidate) { c.Inventory.OutputCap.Return = DeliveryDeny }},
		{"private dump", "dump", "outputs.dump", func(c *Candidate) { c.Inventory.OutputCap.Dump = DeliveryDeny }},
		{"local-only dump", "dump", "outputs.dump", func(c *Candidate) { c.Outputs[0].Dump = true }},
	} {
		candidate = privateCandidate()
		trial.alter(&candidate)
		denied(t, candidate, trial.label, trial.code, trial.field)
	}
}

func TestFleetR1_UsableTotals(t *testing.T) {
	t.Parallel()
	candidate := privateCandidate()
	sample := &candidate.Inventory.Facts.Machines[0]
	sample.Free = Dimensions{
		CPUCores:  new(0.0),
		RAMBytes:  new(int64(1)),
		GPUCount:  new(int64(0)),
		VRAMBytes: new(int64(2)),
	}
	candidate.Profile.Estimate = Dimensions{
		CPUCores:  new(99.0),
		RAMBytes:  new(int64(9000)),
		GPUCount:  new(int64(17)),
		VRAMBytes: new(int64(8000)),
	}
	result := eligible(t, candidate)
	assertDimensions(t, "low-free advisory", result.Free.Wire(), "explicit-zero,1,explicit-zero,2")
	assertDimensions(t, "low-free usable despite large estimates", result.Usable.Wire(), "8,2000,1,800")
	sample.Limits = Dimensions{
		CPUCores:  new(1.5),
		RAMBytes:  new(int64(600)),
		GPUCount:  new(int64(1)),
		VRAMBytes: new(int64(450)),
	}
	sample.Heaps[0].LimitBytes = new(int64(400))
	result = eligible(t, candidate)
	assertDimensions(t, "limited by CPU, RAM, device count and per-device heap", result.Usable.Wire(), "1.5,600,1,400")
	sample.Free = candidate.Profile.Estimate
	candidate.Profile.Estimate = Dimensions{}
	sample.Limits.CPUCores = new(1.25)
	denied(t, candidate, "CPU limit with high free", "insufficient", "minimum.cpu_cores")
	sample.Limits.CPUCores = nil
	sample.Limits.RAMBytes = new(int64(599))
	denied(t, candidate, "RAM limit", "insufficient", "minimum.ram_bytes")
	sample.Limits.RAMBytes = nil
	sample.Limits.VRAMBytes = new(int64(399))
	denied(t, candidate, "VRAM limit", "insufficient", "minimum.vram_bytes")
	sample.Limits.VRAMBytes = nil
	candidate.DeviceIDs = []string{"gpu1", "gpu2"}
	candidate.Profile.Minimum.GPUCount = new(int64(2))
	result = denied(t, candidate, "device count limit", "insufficient", "minimum.gpu_count")
	assertDimensions(t, "limited count", result.Usable.Wire(), "8,2000,1,400")
	sample.Limits.GPUCount = nil
	sample.Heaps[0].LimitBytes = nil
	candidate.Profile.Minimum.VRAMBytes = new(int64(600))
	result = denied(
		t,
		candidate,
		"split devices (800+500 cannot provide 600 each)",
		"insufficient",
		"minimum.vram_bytes",
	)
	assertDimensions(t, "per-device weakest", result.Usable.Wire(), "8,2000,2,500")
	candidate.DeviceIDs = []string{"gpu1", "gpu1"}
	denied(t, candidate, "duplicate", "identity", "devices")
	candidate.DeviceIDs[1] = "gpu2"
	sample.Limits = sample.Hardware
	sample.Hardware = Dimensions{}
	sample.Heaps[1].TotalBytes = nil
	for _, dimension := range []string{"cpu_cores", "ram_bytes", "gpu_count", "vram_bytes"} {
		result = denied(t, candidate, "missing total despite high free and limits", "missing", "minimum."+dimension)
	}
	assertDimensions(t, "missing totals", result.Usable.Wire(), "absent,absent,absent,absent")
	checkSharedHeap(t)
}

func checkSharedHeap(t *testing.T) {
	t.Helper()
	candidate := privateCandidate()
	candidate.DeviceIDs = []string{"gpu1", "gpu2"}
	candidate.Profile.Minimum.GPUCount = new(int64(2))
	candidate.Profile.Capabilities.Heap = HeapShared
	sample := &candidate.Inventory.Facts.Machines[0]
	sample.Limits.RAMBytes = new(int64(1000))
	sample.Hardware.VRAMBytes = new(int64(0))
	sample.Devices[1].HeapIDs = []string{"left"}
	sample.Heaps[0] = Heap{ID: "left", Kind: HeapShared, TotalBytes: new(int64(1400)), FreeBytes: new(int64(0))}
	check := eligible(t, candidate)
	assertDimensions(
		t,
		"shared-heap limited to RAM, 600 RAM + 400 shared once on two devices, no dedicated VRAM",
		check.Usable.Wire(),
		"8,1000,2,1000",
	)
	candidate.Profile.Minimum.RAMBytes = new(int64(601))
	denied(t, candidate, "shared-heap not extra RAM", "shared", "minimum.ram_bytes")
	candidate.Profile.Minimum.RAMBytes = new(int64(600))
	sample.Devices[1].HeapIDs = []string{"right"}
	sample.Heaps[1].Kind = HeapShared
	denied(t, candidate, "two distinct shared domains", "shared", "minimum.ram_bytes")
	candidate.Profile.Capabilities.Heap = HeapDedicated
	denied(t, candidate, "dedicated required", "heap", "capabilities.heap")
	candidate.Profile.Capabilities.Heap = HeapEither
	sample.Limits.RAMBytes = nil
	check = eligible(t, candidate)
	assertDimensions(t, "either heap permits shared-only devices", check.Usable.Wire(), "8,2000,2,500")
}
