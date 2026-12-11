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
)

// nvidiaSMI is the name of the NVIDIA driver's command, which is looked up on PATH.
const nvidiaSMI = "nvidia-smi"

// nvidiaSMIArgs query each GPU's utilization in percent and its total and used memory in MiB, one CSV line per GPU
// with no header and no units.
var nvidiaSMIArgs = []string{
	"--query-gpu=utilization.gpu,memory.total,memory.used",
	"--format=csv,noheader,nounits",
}

// gpuCommandLimit is how long the local nvidia-smi may run before it is killed, so that a wedged driver cannot hold up
// a host's readings.
const gpuCommandLimit = 5 * time.Second

// bytesPerMiB is the number of bytes in the MiB unit nvidia-smi reports memory in.
const bytesPerMiB = 1 << 20

// gpuFields is the number of fields on each line of an nvidia-smi report: the utilization, the total memory and the used
// memory, in the order of nvidiaSMIArgs.
const gpuFields = 3

// percentPerGPU is the utilization of one fully busy GPU, as nvidia-smi reports it.
const percentPerGPU = 100

// GPUs is a host's GPUs as the NVIDIA driver reports them, summed over the host's GPUs. Count is the number of GPUs,
// Busy is how many GPUs' worth of work they do, and VRAMTotal and VRAMUsed are their memory in bytes.
type GPUs struct {
	Count     int
	Busy      float64
	VRAMTotal uint64
	VRAMUsed  uint64
}

// Command is the seam ReadGPUs reads the GPUs through. LookPath finds the named command on PATH, and Run runs the
// command at path with args and returns its standard output.
type Command struct {
	LookPath func(file string) (string, error)
	Run      func(ctx context.Context, path string, args ...string) ([]byte, error)
}

// localCommand is the production Command: exec.LookPath, and exec.Command run under gpuCommandLimit.
var localCommand = Command{
	LookPath: exec.LookPath,
	Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, gpuCommandLimit)
		defer cancel()
		return exec.CommandContext(ctx, path, args...).Output()
	},
}

// LocalGPUs reads the GPUs of the running host through its nvidia-smi. See ReadGPUs.
func LocalGPUs(ctx context.Context) (GPUs, error) {
	return ReadGPUs(ctx, localCommand)
}

// ReadGPUs reads the GPUs of a host through its nvidia-smi, which cmd finds and runs. When nvidia-smi is not on PATH the
// host has no GPUs to read: it returns zero GPUs and no error. Otherwise it runs nvidia-smi once and sums its report,
// one line per GPU, of utilization in percent, total memory and used memory in MiB. ReadGPUs returns an error if
// nvidia-smi fails, or if its report is malformed.
func ReadGPUs(ctx context.Context, cmd Command) (GPUs, error) {
	path, err := cmd.LookPath(nvidiaSMI)
	if errors.Is(err, exec.ErrNotFound) {
		return GPUs{}, nil
	}
	if err != nil {
		return GPUs{}, fmt.Errorf("hostload: look up %s: %w", nvidiaSMI, err)
	}
	out, err := cmd.Run(ctx, path, nvidiaSMIArgs...)
	if err != nil {
		return GPUs{}, fmt.Errorf("hostload: run %s: %w", nvidiaSMI, err)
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
