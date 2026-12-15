package hostload

import (
	"io/fs"
	"path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// AddAMD reads one set of counters per PCI function bound to amdgpu. The
// driver reports VRAM in bytes. Neither GTT nor the CPU-visible subset of
// VRAM provides additional capacity. The driver alone does not establish
// whether the heap shares system RAM.
func (g *GPUs) AddAMD(root fs.FS, sample *fleetv1.FleetSample) {
	const slots = "sys/bus/pci/drivers/amdgpu/????:??:??.?"
	dirs, err := fs.Glob(root, slots)
	if err != nil || len(dirs) == 0 {
		return
	}
	for _, dir := range dirs {
		id := "pci:" + path.Base(dir)
		device := &fleetv1.FleetDeviceUsage{
			DeviceId:       id,
			HeapId:         id,
			VramTotalBytes: amdBytes(root, dir+"/mem_info_vram_total"),
			VramBytes:      amdBytes(root, dir+"/mem_info_vram_used"),
		}
		if data, readErr := fs.ReadFile(root, dir+"/gpu_busy_percent"); readErr == nil {
			if busy := percent(string(data)); busy != nil {
				device.Utilization = proto.Float64(*busy / percentPerGPU)
			}
		}
		if sample != nil {
			sample.Devices = append(sample.Devices, device)
		}
		// A missing counter must never make an unreadable GPU look idle.
		// Keep partial readings in the sample, out of the admission totals.
		total, used := device.GetVramTotalBytes(), device.GetVramBytes()
		if device.Utilization == nil || device.VramBytes == nil || total <= 0 || used < 0 || used > total {
			continue
		}
		g.Count++
		g.Busy += device.GetUtilization()
		g.VRAMTotal += uint64(total)
		g.VRAMUsed += uint64(used)
	}
	if sample != nil {
		if sample.Missing == nil {
			sample.Missing = make(map[string]string)
		}
		delete(sample.Missing, "devices")
		describeDevices(sample)
	}
}

func amdBytes(root fs.FS, name string) *int64 {
	data, err := fs.ReadFile(root, name)
	if err != nil {
		return nil
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 63)
	if err != nil {
		return nil
	}
	return proto.Int64(int64(value))
}
