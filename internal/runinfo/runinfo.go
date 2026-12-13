// Package runinfo reads the machine information a process run writes to the file Env names: the machine the run ran on,
// its instance, the machine's load when the run started and when it ended, and, for a run on a box, the run's own run
// time, its scope's CPU time and memory peak, and the box's size. The engine records it with the run.
package runinfo

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Env is the environment variable that names the file a run writes its machine information to, in the format Parse
// reads.
const Env = "ORRERY_RUN_INFO"

// FileName names the gate report within its holder directory.
const FileName = "run-info"

// ReportEnv is the environment variable that names the file a gate's command writes its test report to, in the format
// the gate's [reports.<gate>] declaration in the project file gives.
const ReportEnv = "ORRERY_GATE_REPORT"

// Info is the machine information a run reported. A load is nil when the run did not report it.
//
// Machine is the machine's name and Instance its instance. LoadStart and LoadEnd are the one-minute load average at the
// start and at the end of the run, as a percent of the machine's CPUs: the same figure internal/hostload.Read computes
// as LoadPercent.
//
// RunUsec is the run's own run time in microseconds, CPUUsec and PeakBytes the CPU time and memory peak of the run's
// scope, and CPUs and MemBytes the machine's CPU count and memory. Each is zero when the run did not report it. HasCost
// is whether the run reported both CPUUsec and PeakBytes, which is when it reports a cost.
//
// GPUs, VRAMBytes and VRAMUsed are the machine's GPU count and its GPUs' video memory and the part of it in use, in
// bytes. GPUBusy is the GPUs in use, GPUUsec the GPU time of the run's scope and PeakVRAMBytes its video memory
// peak. Each is zero when the run did not report it. HasGPU is whether the run reported both GPUUsec and PeakVRAMBytes,
// which is when it reports a GPU use.
//
// HeldUsec is the time in microseconds the run's scope's cpu.pressure counts as full. It is nil when the run did not
// report it.
type Info struct {
	// Execution is destination scope cost, not wrapper or transfer cost.
	Execution     *fleetv1.FleetReadings
	Machine       string
	Instance      string
	LoadStart     *float64
	LoadEnd       *float64
	RunUsec       int64
	CPUUsec       int64
	PeakBytes     int64
	CPUs          int64
	MemBytes      int64
	HasCost       bool
	GPUs          int64
	VRAMBytes     int64
	VRAMUsed      int64
	GPUUsec       int64
	PeakVRAMBytes int64
	GPUBusy       float64
	HasGPU        bool
	HeldUsec      *int64
}

// setNumber sets the number key of info to value: a load, or the GPUs in use. It is an error when value is not a number,
// naming key.
func (info *Info) setNumber(key, value string) error {
	number, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fmt.Errorf("runinfo: %s: %w", key, err)
	}
	switch key {
	case "load_start":
		info.LoadStart = &number
	case "load_end":
		info.LoadEnd = &number
	case "gpu_busy":
		info.GPUBusy = number
	}
	return nil
}

// Parse reads the machine information in data and returns it.
//
// The file is one key=value pair per line, with these keys:
//
//	machine          the machine's name
//	instance         the machine's instance
//	load_start       the one-minute load at the start of the run, as a percent of the machine's CPUs
//	load_end         the one-minute load at the end of the run, as a percent of the machine's CPUs
//	run_usec         the run's own run time, in microseconds
//	cpu_usec         the CPU time of the run's scope, in microseconds
//	peak_bytes       the memory peak of the run's scope, in bytes
//	cpus             the machine's CPU count
//	mem_bytes        the machine's memory, in bytes
//	gpus             the machine's GPU count
//	vram_bytes       the machine's GPUs' video memory, in bytes
//	gpu_busy         the GPUs in use, as a number
//	vram_used        the part of the machine's video memory in use, in bytes
//	gpu_usec         the GPU time of the run's scope, in microseconds
//	peak_vram_bytes  the video memory peak of the run's scope, in bytes
//	execution        one-line FleetReadings protobuf JSON, independent of the original scalar keys
//	held_usec        the time the run's scope's cpu.pressure counts as full, in microseconds
//
// A load is a number, the same figure hostload.Read computes as LoadPercent, and gpu_busy is a number of GPUs. The other
// measures are integers. A later line for a key replaces an earlier one. Blank lines and unknown keys are ignored. A
// load or a measure that is not a number of its kind is an error naming its key.
func Parse(data []byte) (Info, error) {
	var info Info
	ints := map[string]*int64{
		"run_usec":        &info.RunUsec,
		"cpu_usec":        &info.CPUUsec,
		"peak_bytes":      &info.PeakBytes,
		"cpus":            &info.CPUs,
		"mem_bytes":       &info.MemBytes,
		"gpus":            &info.GPUs,
		"vram_bytes":      &info.VRAMBytes,
		"vram_used":       &info.VRAMUsed,
		"gpu_usec":        &info.GPUUsec,
		"peak_vram_bytes": &info.PeakVRAMBytes,
	}
	given := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if field, known := ints[key]; known {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return Info{}, fmt.Errorf("runinfo: %s: %w", key, err)
			}
			*field = n
			given[key] = true
			continue
		}
		if err := info.setField(key, value); err != nil {
			return Info{}, err
		}
	}
	info.HasCost = given["cpu_usec"] && given["peak_bytes"]
	info.HasGPU = given["gpu_usec"] && given["peak_vram_bytes"]
	return info, nil
}

func (info *Info) setField(key, value string) error {
	switch key {
	case "execution":
		info.Execution = new(fleetv1.FleetReadings)
		if err := protojson.Unmarshal([]byte(value), info.Execution); err != nil {
			return fmt.Errorf("runinfo: execution: %w", err)
		}
		if !validExecution(info.Execution) {
			return fmt.Errorf("runinfo: invalid execution measurement")
		}
	case "machine":
		info.Machine = value
	case "instance":
		info.Instance = value
	case "load_start", "load_end", "gpu_busy":
		if err := info.setNumber(key, value); err != nil {
			return err
		}
	case "held_usec":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("runinfo: %s: %w", key, err)
		}
		info.HeldUsec = &n
	}
	return nil
}

// SourceEnv is set by the controller, not inferred from whether a runner has reported yet.
const SourceEnv = "ORRERY_RUN_SOURCE"

// Direct and Forwarded select mutually exclusive holder measurement sources.
// Unplaced permits a command to declare its own runner with the report files.
const (
	Direct    = "process-tree"
	Forwarded = "reported"
	Unplaced  = "unplaced"
)

// Derive fills only ratios and counts for which the execution provided measurements.
func Derive(readings *fleetv1.FleetReadings) {
	if readings.Actual == nil {
		readings.Actual = new(fleetv1.FleetDimensions)
	}
	if readings.CpuUsec != nil && readings.GetWallUsec() > 0 {
		readings.Actual.CpuCores = proto.Float64(float64(*readings.CpuUsec) / float64(*readings.WallUsec))
	}
	busyByDevice := map[string]float64{}
	for _, device := range readings.Devices {
		if device.DeviceId == "" {
			continue
		}
		if !slices.Contains(readings.DeviceIds, device.DeviceId) {
			readings.DeviceIds = append(readings.DeviceIds, device.DeviceId)
		}
		if device.Utilization != nil {
			busyByDevice[device.DeviceId] = max(busyByDevice[device.DeviceId], *device.Utilization)
		}
	}
	slices.Sort(readings.DeviceIds)
	readings.DeviceIds = slices.Compact(readings.DeviceIds)
	if len(readings.DeviceIds) > 0 {
		readings.Actual.GpuCount = proto.Int64(int64(len(readings.DeviceIds)))
	}
	if len(busyByDevice) > 0 && readings.GpuUtilization == nil {
		var busy float64
		for _, id := range readings.DeviceIds {
			busy += busyByDevice[id]
		}
		readings.GpuUtilization = &busy
	}
}

func validPressure(p *fleetv1.FleetPressure) bool {
	if p == nil {
		return true
	}
	for _, v := range []*float64{p.SomeAvg10, p.SomeAvg60, p.FullAvg10, p.FullAvg60} {
		if v != nil && !(*v >= 0 && *v <= 100) {
			return false
		}
	}
	return true
}

func validScope(s *fleetv1.FleetSample) bool {
	if s == nil {
		return true
	}
	return validPressure(s.Cpu) && validPressure(s.Memory) && validPressure(s.Io) && validDevices(s.Devices)
}

func validDevices(devices []*fleetv1.FleetDeviceUsage) bool {
	for _, d := range devices {
		if d.GetDeviceId() == "" || d.GetVramTotalBytes() < 0 || d.GetVramBytes() < 0 || d.GetGpuUsec() < 0 ||
			!(d.GetUtilization() >= 0 && d.GetUtilization() <= 1) {
			return false
		}
	}
	return true
}

func validProgress(progress *fleetv1.FleetProgress) bool {
	return progress.GetWallUsec() >= 0 && progress.GetCpuUsec() >= 0 && progress.GetHeldUsec() >= 0 &&
		progress.GetIoBytes() >= 0 &&
		progress.GetIoUnreadable() >= 0 &&
		progress.GetOutputBytes() >= 0 &&
		progress.GetMemoryBytes() >= 0 &&
		progress.GetStallUsec() >= 0 &&
		progress.GetLongestStallUsec() >= 0
}

func validExecution(readings *fleetv1.FleetReadings) bool {
	a := readings.GetActual()
	return readings.GetCpuUsec() >= 0 && readings.GetWallUsec() >= 0 && a.GetRamBytes() >= 0 && a.GetVramBytes() >= 0 &&
		a.GetGpuCount() >= 0 &&
		a.GetCpuCores() >= 0 &&
		!math.IsInf(a.GetCpuCores(), 0) &&
		readings.GetGpuUtilization() >= 0 &&
		!math.IsInf(readings.GetGpuUtilization(), 0) &&
		validScope(readings.DestinationMax) &&
		validScope(readings.Scope) &&
		validProgress(readings.Progress) &&
		validDevices(readings.Devices)
}
