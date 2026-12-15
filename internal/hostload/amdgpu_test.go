package hostload

import (
	"testing"
	"testing/fstest"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const amdSlot = "sys/bus/pci/drivers/amdgpu/0000:74:00.0/"

func TestAMDMixedHost(t *testing.T) {
	t.Parallel()
	const other = "sys/bus/pci/drivers/amdgpu/0000:01:00.0/"
	root := fstest.MapFS{
		amdSlot + "gpu_busy_percent":        {Data: []byte("25\n")},
		amdSlot + "mem_info_vram_total":     {Data: []byte("2147483648\n")},
		amdSlot + "mem_info_vram_used":      {Data: []byte("36864\n")},
		amdSlot + "mem_info_vis_vram_total": {Data: []byte("2147483648\n")},
		other + "gpu_busy_percent":          {Data: []byte("50\n")},
		other + "mem_info_vram_total":       {Data: []byte("1048576\n")},
		other + "mem_info_vram_used":        {Data: []byte("0\n")},
	}
	nvidia := GPUs{
		Count:     1,
		Busy:      .25,
		VRAMTotal: 100 * bytesPerMiB,
		VRAMUsed:  bytesPerMiB,
		Report:    "GPU-7, 25, 100, 1",
	}
	sample := &fleetv1.FleetSample{Missing: map[string]string{}}
	devices(sample, []byte(nvidia.Report))
	got := nvidia
	got.AddAMD(root, sample)
	if got.Count != 3 || got.Busy != 1 || got.VRAMTotal != (2048+101)*bytesPerMiB ||
		got.VRAMUsed != bytesPerMiB+36864 || got.Report != nvidia.Report {
		t.Fatalf("mixed host totals = %+v", got)
	}
	if len(sample.Devices) != 3 || sample.Devices[0].DeviceId != "GPU-7" ||
		sample.Devices[1].DeviceId == sample.Devices[2].DeviceId ||
		sample.Devices[1].GetUtilization() != .5 || sample.Devices[2].GetVramBytes() != 36864 {
		t.Fatal(sample.Devices)
	}
	// The legacy admission fields also work before a sample has a boot ID.
	legacy := nvidia
	legacy.AddAMD(root, nil)
	if legacy != got {
		t.Fatalf("legacy = %+v, sample = %+v", legacy, got)
	}
}

func TestAMDIncompleteCounters(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"gpu_busy_percent": "101", "mem_info_vram_used": "bad", "mem_info_vram_total": "-1",
	} {
		root := fstest.MapFS{
			amdSlot + "gpu_busy_percent":    {Data: []byte("25")},
			amdSlot + "mem_info_vram_total": {Data: []byte("2048")},
			amdSlot + "mem_info_vram_used":  {Data: []byte("1024")},
		}
		root[amdSlot+name].Data = []byte(data)
		sample := &fleetv1.FleetSample{Missing: map[string]string{"devices": "no device readings"}}
		var got GPUs
		got.AddAMD(root, sample)
		if got != (GPUs{}) || len(sample.Devices) != 1 || sample.Missing["devices"] != "" ||
			len(sample.Missing) != 2 {
			t.Fatalf("%s: %+v, %v", name, got, sample)
		}
	}
}
