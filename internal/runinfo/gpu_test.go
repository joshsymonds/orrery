package runinfo

import (
	"reflect"
	"strings"
	"testing"
)

// TestGPUParsesTheSixKeys checks that the six GPU keys of a run info file are parsed into Info: the machine's GPUs, the
// GPUs in use and the video memory of the machine, and the run's GPU time and video memory peak, which set HasGPU.
func TestGPUParsesTheSixKeys(t *testing.T) {
	t.Parallel()
	data := "machine=orrery-gate/64\n" +
		"gpus=8\nvram_bytes=137438953472\ngpu_busy=2.5\nvram_used=34359738368\n" +
		"gpu_usec=3000000\npeak_vram_bytes=17179869184\n"
	got, err := Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Info{
		Machine: "orrery-gate/64", GPUs: 8, VRAMBytes: 137438953472, GPUBusy: 2.5, VRAMUsed: 34359738368,
		GPUUsec: 3000000, PeakVRAMBytes: 17179869184, HasGPU: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
}

// TestGPUHasGPUNeedsBothRunKeys checks that a run reporting only one of gpu_usec and peak_vram_bytes reports no GPU use,
// while the machine's GPUs are still read.
func TestGPUHasGPUNeedsBothRunKeys(t *testing.T) {
	t.Parallel()
	for _, data := range []string{"gpu_usec=3000000\n", "peak_vram_bytes=17179869184\n"} {
		got, err := Parse([]byte("gpus=1\n" + data))
		if err != nil {
			t.Fatalf("Parse(%q): %v", data, err)
		}
		if got.HasGPU || got.GPUs != 1 {
			t.Errorf("Parse(%q) = %+v, want HasGPU unset and GPUs 1", data, got)
		}
	}
}

// TestGPUNamesABadGPUKey checks that a GPU key whose value is not a number of its kind is an error naming the key.
func TestGPUNamesABadGPUKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"gpu_usec=lots", "gpu_busy=many"} {
		name := strings.Split(key, "=")[0]
		_, err := Parse([]byte(key + "\n"))
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Parse(%q) error = %v, want an error naming %s", key, err, name)
		}
	}
}
