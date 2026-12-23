package main

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joshsymonds/orrery/internal/hostload"
)

// TestNodeReadingsIncludeAMD checks that the host's GPU totals and its device sample include an AMD card that is idle,
// even without NVML.
func TestNodeReadingsIncludeAMD(t *testing.T) {
	t.Parallel()
	const (
		pci   = "0000:01:00.0"
		dir   = "sys/bus/pci/drivers/amdgpu/" + pci + "/"
		total = 2147483648
		used  = 36864
	)
	root := nodeHealthFS(runtime.NumCPU())
	root["proc/sys/kernel/random/boot_id"] = &fstest.MapFile{Data: []byte("boot-amd")}
	root["proc/stat"] = &fstest.MapFile{Data: []byte("cpu 1 0 0 1 0")}
	root[dir+"mem_info_vram_total"] = &fstest.MapFile{Data: []byte("2147483648\n")}
	root[dir+"mem_info_vram_used"] = &fstest.MapFile{Data: []byte("36864\n")}
	root[dir+"gpu_busy_percent"] = &fstest.MapFile{Data: []byte("0\n")}
	root[dir+"mem_info_gtt_total"] = &fstest.MapFile{Data: []byte("32479952896\n")}
	cfg := nodeConfig{seams: nodeSeams{
		rootFS: root,
		gpus:   func(context.Context) (hostload.GPUs, error) { return hostload.GPUs{}, nil },
	}}
	read := nodeReadings(cfg, "test-host", time.Now)
	result, err := read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := result.State
	if s.GPUs != 1 || s.GPUBusy != 0 || s.VRAMBytes != total || s.VRAMUsed != used {
		t.Fatalf("readings got %d GPUs, %g busy, VRAM %d/%d", s.GPUs, s.GPUBusy, s.VRAMUsed, s.VRAMBytes)
	}
	if len(s.Sample.GetDevices()) != 1 || s.Sample.GetMissing()["devices"] != "" {
		t.Fatal(s.Sample)
	}
	d := s.Sample.Devices[0]
	if !strings.Contains(d.DeviceId, pci) || d.Utilization == nil || d.GetUtilization() != 0 ||
		d.GetVramTotalBytes() != total || d.GetVramBytes() != used {
		t.Fatal(d)
	}
}
