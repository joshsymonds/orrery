package enginehost

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// MachineNow answers how the machine the request names is doing now. A heard host answers its newest readings, the age
// of them, and its size; an instance answers its size and any bound SSH observations. Either answers each
// granted run counted on it, with its whole pulse. A name that is neither a heard host nor a fleet host is refused, and
// the refusal names every machine there is.
func (r *MachineReads) MachineNow(ctx context.Context, req *v1.MachineNowRequest) (*v1.MachineNowResponse, error) {
	board := r.Broker.FleetBoard()
	fleet, err := r.Store.FleetHosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the fleet hosts: %w", err)
	}
	name := req.GetMachine()
	boardIndex := slices.IndexFunc(board.Machines, func(m grants.FleetBoardMachine) bool { return m.Name == name })
	rowIndex := slices.IndexFunc(fleet, func(h store.FleetHost) bool { return h.Name == name })
	if boardIndex < 0 && rowIndex < 0 {
		return nil, machineUnknown(name, board, fleet)
	}
	res := &v1.MachineNowResponse{Machine: name}
	if boardIndex >= 0 {
		machine := board.Machines[boardIndex]
		res.Class = machine.Class
		res.Size = &v1.MachineSize{
			Cpus:      int32Clamped(int64(machine.CPUs)),
			MemBytes:  machine.MemBytes,
			Gpus:      int32Clamped(int64(machine.GPUs)),
			VramBytes: machine.VRAMBytes,
		}
	}
	if rowIndex >= 0 {
		row := fleet[rowIndex]
		if res.Class == "" {
			res.Class = row.Class
		}
		if res.Size == nil {
			res.Size = &v1.MachineSize{
				Cpus:      int32Clamped(int64(row.CPUs)),
				MemBytes:  row.MemBytes,
				Gpus:      int32Clamped(int64(row.GPUs)),
				VramBytes: row.VRAMBytes,
			}
		}
	}
	res.Instance = res.Class != ""
	now := r.Now()
	if boardIndex >= 0 && board.Machines[boardIndex].Sample.GetSource() == sshSampleSource {
		sample := proto.CloneOf(board.Machines[boardIndex].Sample)
		res.Readings = &v1.MachineReadings{Sample: sample}
		ageSample(res, now, sample.Received.AsTime())
	} else if res.Instance {
		res.NoReadings = fmt.Sprintf("no node runs on %s, so it has no readings", name)
	} else if readErr := r.readHost(ctx, name, now, res); readErr != nil {
		return nil, readErr
	}
	res.Runs = r.machineRuns(ctx, name, now)
	return res, nil
}

// readHost sets res to the newest readings of host, taken as of now, and says why there are none when there are none:
// host has sent no health, its health says its readings were not read, or its health carries no readings.
func (r *MachineReads) readHost(ctx context.Context, host string, now time.Time, res *v1.MachineNowResponse) error {
	row, ok, err := r.Store.NewestHostHealth(ctx, host)
	if err != nil {
		return fmt.Errorf("read the health of %s: %w", host, err)
	}
	if !ok {
		res.NoReadings = fmt.Sprintf("%s has sent no health, so it has no readings", host)
		return nil
	}
	health := &fleetv1.Health{}
	if err = proto.Unmarshal(row.Health, health); err != nil {
		return fmt.Errorf("decode the health of %s: %w", host, err)
	}
	switch {
	case health.GetReadingsUnread() != "":
		res.NoReadings = fmt.Sprintf("the readings of %s were not read: %s", host, health.GetReadingsUnread())
	case health.GetReadings() == nil:
		res.NoReadings = fmt.Sprintf("the health of %s carries no readings", host)
	default:
		res.Readings = machineReadingsOf(health.GetReadings())
	}
	if res.Readings != nil || health.GetReadings().GetSample() != nil {
		if res.Readings == nil {
			res.Readings = &v1.MachineReadings{}
		}
		res.Readings.Sample = grants.HealthSample(health, row.Received)
		ageSample(res, now, row.Received)
	}
	return nil
}

func ageSample(res *v1.MachineNowResponse, now, received time.Time) {
	sample := res.Readings.Sample
	if sample.GetReceived().IsValid() {
		received = sample.Received.AsTime()
	}
	res.ReadAtMs = unixMilliOf(received)
	res.AgeSeconds = int64(now.Sub(received).Seconds())
	if sample != nil &&
		(!fleetctl.Online(received, now) || sample.Observed.IsValid() && !fleetctl.Online(sample.Observed.AsTime(), now)) {
		if sample.Missing == nil {
			sample.Missing = make(map[string]string)
		}
		sample.Missing["freshness"] = "stale"
	}
}

// machineReadingsOf returns readings as the Machines answer carries them. The busy CPUs are the share of the host's
// CPUs its cpu sample gives, a percent over 100 of its CPUs, or, when the sample is unset, as an earlier release's node
// sends it, the busy CPUs the readings carry. The memory in use is the total less the available memory.
func machineReadingsOf(readings *fleetv1.HostReadings) *v1.MachineReadings {
	busy := readings.GetBusyCpus()
	if cpu := readings.GetCpu(); cpu != nil {
		busy = cpu.GetBusyPercent() / 100 * float64(readings.GetCpus())
	}
	var used uint64
	if total, avail := readings.GetMemTotal(), readings.GetMemAvailable(); total > avail {
		used = total - avail
	}
	return &v1.MachineReadings{
		Cpus:              int32Clamped(readings.GetCpus()),
		BusyCpus:          busy,
		MemTotalBytes:     int64Clamped(readings.GetMemTotal()),
		MemUsedBytes:      int64Clamped(used),
		PressureSomeAvg10: readings.GetPressureSomeAvg10(),
		PressureRead:      readings.GetPressureRead(),
		Gpus:              int32Clamped(readings.GetGpus()),
		GpuBusy:           readings.GetGpuBusy(),
		VramBytes:         int64Clamped(readings.GetVramTotal()),
		VramUsedBytes:     int64Clamped(readings.GetVramUsed()),
	}
}

// machineRuns returns the granted runs counted on machine, in the order the broker lists them, each with its age as of
// now and the pulse its live run reads, when it has one.
func (r *MachineReads) machineRuns(ctx context.Context, machine string, now time.Time) []*v1.MachineRun {
	var runs []*v1.MachineRun
	for _, run := range r.Broker.GrantedRuns() {
		if run.Machine != machine {
			continue
		}
		out := &v1.MachineRun{
			Grant: run.Grant, Host: run.Host, Epic: run.Epic, Task: run.Task, Project: run.Project,
			Kind: string(run.Kind), Argv: run.Argv, GrantedAtMs: unixMilliOf(run.GrantedAt),
			AgeSeconds: int64(now.Sub(run.GrantedAt).Seconds()),
		}
		if live, ok := r.Live.Live(ctx, run.Grant); ok && live.Pulse != nil {
			out.Pulse = runPulseOf(live.Pulse)
		}
		runs = append(runs, out)
	}
	return runs
}

// runPulseOf returns pulse as the Machines answer carries it, with every process it holds.
func runPulseOf(pulse *hostexec.Pulse) *v1.RunPulse {
	out := &v1.RunPulse{
		StallUsec:               pulse.StallUsec,
		LongestEarlierStallUsec: pulse.LongestEarlierStallUsec,
		SampledAtMs:             unixMilliOf(pulse.SampledAt),
		WaitingFor:              pulse.WaitingFor,
		WaitingSinceMs:          unixMilliOf(pulse.WaitingSince),
		CpuMinuteUsec:           pulse.CPUMinuteUsec,
		MemoryBytes:             pulse.MemoryBytes,
		OutputBytes:             pulse.OutputBytes,
		OutputAtMs:              unixMilliOf(pulse.OutputAt),
		ProcessCount:            int32Clamped(int64(pulse.ProcessCount)),
	}
	for _, process := range pulse.Processes {
		out.Processes = append(out.Processes, &v1.PulseProcess{
			Name: process.Name, AgeUsec: process.AgeUsec, CpuUsec: process.CPUUsec,
		})
	}
	return out
}

// machineUnknown is the refusal of a name that no heard host and no fleet host has. It names every machine there is, so
// that the next call can name one that is.
func machineUnknown(name string, board grants.FleetBoard, fleet []store.FleetHost) error {
	names := make([]string, 0, len(board.Machines)+len(fleet))
	for _, machine := range board.Machines {
		names = append(names, machine.Name)
	}
	for _, row := range fleet {
		names = append(names, row.Name)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	known := "there are no machines"
	if len(names) > 0 {
		known = "the machines are " + strings.Join(names, ", ")
	}
	return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("no machine %q: %s", name, known))
}

// int32Clamped returns value as an int32, clamped to the int32 range. No count a machine reports reaches either end.
func int32Clamped(value int64) int32 {
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	if value < math.MinInt32 {
		return math.MinInt32
	}
	return int32(value)
}

// int64Clamped returns value as an int64, clamped to the int64 range. No byte count a machine reports reaches that end.
func int64Clamped(value uint64) int64 {
	if value > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(value)
}
