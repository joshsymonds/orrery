package hostload

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// nvidiaSMI is the name of the NVIDIA driver's command, which is looked up on PATH.
const nvidiaSMI = "nvidia-smi"

// gpuQuery and gpuFormat are nvidia-smi's arguments: a query of each GPU's utilization in percent and its total and
// used memory in MiB, printed as one CSV line per GPU with no header and no units.
const (
	gpuQuery  = "--query-gpu=uuid,utilization.gpu,memory.total,memory.used"
	gpuFormat = "--format=csv,noheader,nounits"
)

// gpuCommandLimit is how long the local nvidia-smi may run before it is killed, so that a wedged driver cannot hold up
// a host's readings.
const gpuCommandLimit = 5 * time.Second

// bytesPerMiB is the number of bytes in the MiB unit nvidia-smi reports memory in.
const bytesPerMiB = 1 << 20

// gpuFields is the number of fields on each line of an nvidia-smi report: the utilization, the total memory and the used
// memory, in the order of gpuQuery.
const gpuFields = 3

// percentPerGPU is the utilization of one fully busy GPU, as nvidia-smi reports it.
const percentPerGPU = 100

// GPUs is a host's GPUs as the NVIDIA driver reports them, summed over the host's GPUs. Count is the number of GPUs,
// Busy is how many GPUs' worth of work they do, and VRAMTotal and VRAMUsed are their memory in bytes.
type GPUs struct {
	Report    string // identity-bearing CSV, not inferred from the totals
	Count     int
	Busy      float64
	VRAMTotal uint64
	VRAMUsed  uint64
}

// LocalGPUs reads the GPUs of the running host through its nvidia-smi. See ReadGPUs.
func LocalGPUs(ctx context.Context) (GPUs, error) {
	report, err := runNvidiaSMI(ctx)
	if errors.Is(err, exec.ErrNotFound) {
		return GPUs{}, nil
	}
	if err != nil {
		return GPUs{}, err
	}
	var totals strings.Builder
	for line := range strings.Lines(string(report)) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		_, values, ok := strings.Cut(line, ",")
		if !ok {
			return GPUs{Report: string(report)}, errors.New("malformed NVIDIA device report")
		}
		totals.WriteString(values)
	}
	gpus, err := parseGPUs([]byte(totals.String()))
	gpus.Report = string(report)
	return gpus, err
}

// runNvidiaSMI runs nvidia-smi with the gpuQuery and gpuFormat arguments under gpuCommandLimit, and returns its standard
// output. Its error names nvidia-smi and wraps the exec error, which is exec.ErrNotFound when nvidia-smi is not on PATH.
func runNvidiaSMI(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gpuCommandLimit)
	defer cancel()
	out, err := exec.CommandContext(ctx, nvidiaSMI, gpuQuery, gpuFormat).Output()
	if err != nil {
		return nil, fmt.Errorf("hostload: run %s: %w", nvidiaSMI, err)
	}
	return out, nil
}

// ReadGPUs reads the GPUs of a host by running its nvidia-smi through run, which returns the command's standard output.
// When nvidia-smi is not on PATH the host has no GPUs to read: run's error wraps exec.ErrNotFound, and ReadGPUs returns
// zero GPUs and no error. Otherwise it sums the report, one line per GPU, of utilization in percent, total memory and
// used memory in MiB. ReadGPUs returns run's error as it is when nvidia-smi fails for any other reason, and an error if
// its report is malformed.
func ReadGPUs(ctx context.Context, run func(ctx context.Context) ([]byte, error)) (GPUs, error) {
	out, err := run(ctx)
	if errors.Is(err, exec.ErrNotFound) {
		return GPUs{}, nil
	}
	if err != nil {
		return GPUs{}, err
	}
	return parseGPUs(out)
}

// parseGPUs sums the GPUs of an nvidia-smi report. Each non-blank line is one GPU: its utilization in percent, its total
// memory in MiB and its used memory in MiB, separated by commas. The utilization must be a finite, non-negative number,
// and the memory must be unsigned numbers.
func parseGPUs(data []byte) (GPUs, error) {
	var gpus GPUs
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != gpuFields {
			return GPUs{}, fmt.Errorf(
				"hostload: %s line %q has %d fields, want %d", nvidiaSMI, line, len(fields), gpuFields)
		}
		util, err := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64)
		if err != nil || math.IsNaN(util) || math.IsInf(util, 0) || util < 0 {
			return GPUs{}, fmt.Errorf("hostload: %s utilization %q is not a percentage", nvidiaSMI, fields[0])
		}
		total, err := strconv.ParseUint(strings.TrimSpace(fields[1]), 10, 64)
		if err != nil {
			return GPUs{}, fmt.Errorf("hostload: %s memory.total %q is malformed: %w", nvidiaSMI, fields[1], err)
		}
		used, err := strconv.ParseUint(strings.TrimSpace(fields[2]), 10, 64)
		if err != nil {
			return GPUs{}, fmt.Errorf("hostload: %s memory.used %q is malformed: %w", nvidiaSMI, fields[2], err)
		}
		gpus.Count++
		gpus.Busy += util / percentPerGPU
		gpus.VRAMTotal += total * bytesPerMiB
		gpus.VRAMUsed += used * bytesPerMiB
	}
	return gpus, nil
}

// devices joins UUID readings with any topology supplied by the trusted probe.
// A heap may alias RAM: never add device totals to RAM or infer private VRAM.
func devices(sample *fleetv1.FleetSample, report []byte) {
	byID := make(map[string]*fleetv1.FleetDeviceUsage)
	for _, device := range sample.Devices {
		byID[device.DeviceId] = device
	}
	for line := range strings.Lines(string(report)) {
		fields := strings.Split(line, ",")
		id := strings.TrimSpace(fields[0])
		if id == "" || id == "N/A" || len(fields) != gpuFields+1 {
			sample.Missing["devices.report"] = unavailable
			continue
		}
		device := byID[id]
		if device == nil {
			device = &fleetv1.FleetDeviceUsage{DeviceId: id, HeapId: id}
			byID[id] = device
			sample.Devices = append(sample.Devices, device)
		}
		if n := percent(fields[1]); n != nil {
			device.Utilization = proto.Float64(*n / percentPerGPU)
		}
		if v := mibBytes(fields[2]); v != nil {
			device.VramTotalBytes = v
		}
		if v := mibBytes(fields[3]); v != nil {
			device.VramBytes = v
		}
	}
	describeDevices(sample)
}

func describeDevices(sample *fleetv1.FleetSample) {
	if len(sample.Devices) == 0 {
		sample.Missing["devices"] = "no device readings"
	}
	for _, device := range sample.Devices {
		key := "devices." + device.DeviceId + "."
		if device.Utilization == nil {
			sample.Missing[key+"utilization"] = unavailable
		}
		if device.VramBytes == nil {
			sample.Missing[key+"vram_bytes"] = unavailable
		}
		if device.VramTotalBytes == nil {
			sample.Missing[key+"vram_total_bytes"] = unavailable
		}
		if device.SharedRam == nil {
			sample.Missing[key+"shared_ram"] = "unknown heap topology"
		}
	}
}

func mibBytes(text string) *int64 {
	n := number(text)
	if n == nil || *n > math.MaxInt64/bytesPerMiB {
		return nil
	}
	return proto.Int64(int64(*n) * bytesPerMiB)
}
