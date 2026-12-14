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

	"github.com/joshsymonds/orrery/internal/fleet"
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
	return r.nowOn(ctx, req, r.Broker.FleetBoard(), nil)
}

func (r *MachineReads) nowOn(
	ctx context.Context,
	req *v1.MachineNowRequest,
	board grants.FleetBoard,
	view *signalView,
) (*v1.MachineNowResponse, error) {
	fleet, err := r.Store.FleetHosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the fleet hosts: %w", err)
	}
	name := req.GetMachine()
	boardIndex := slices.IndexFunc(board.Machines, func(m grants.FleetBoardMachine) bool { return m.Name == name })
	rowIndex := slices.IndexFunc(fleet, func(h store.FleetHost) bool { return h.Name == name })
	if boardIndex < 0 && rowIndex < 0 {
		if view != nil {
			return nil, signalInvalid()
		}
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
	if view != nil {
		now = view.page.at
	}
	var ssh *fleetv1.FleetSample
	if boardIndex >= 0 && board.Machines[boardIndex].Sample.GetSource() == sshSampleSource {
		ssh = board.Machines[boardIndex].Sample
	}
	if readErr := r.readCurrent(ctx, view, name, now, res, ssh); readErr != nil {
		return nil, readErr
	}
	if view == nil {
		res.Runs = r.machineRuns(ctx, name, now)
	}
	return res, nil
}

func (r *MachineReads) readCurrent(
	ctx context.Context,
	view *signalView,
	name string,
	now time.Time,
	res *v1.MachineNowResponse,
	ssh *fleetv1.FleetSample,
) error {
	if ssh != nil && view == nil && r.Observations == nil {
		res.Readings = &v1.MachineReadings{Sample: proto.CloneOf(ssh)}
		ageSample(res, now, ssh.Received.AsTime())
		return nil
	}
	if res.Instance || ssh != nil {
		res.NoReadings = fmt.Sprintf("no node runs on %s, so it has no readings", name)
	} else if readErr := r.readHost(ctx, name, now, res); readErr != nil {
		return readErr
	}
	sample, observed, err := r.currentSample(ctx, view, name, res.Instance || ssh != nil, now)
	if err != nil {
		return err
	}
	if observed {
		if res.Readings == nil {
			res.Readings = &v1.MachineReadings{}
		}
		res.Readings.Sample = sample
		res.NoReadings = ""
		ageSample(res, now, sample.GetReceived().AsTime())
	}
	return nil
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
			Kind: string(run.Kind), Argv: safeArgv(run.Argv), GrantedAtMs: unixMilliOf(run.GrantedAt),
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
	out := &v1.RunPulse{Signal: proto.CloneOf(pulse.Signal),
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

// A destination identity is supplied by the authenticated sampler, not by a
// selector. Never fall back from an instance to a similarly named node.
func (r *MachineReads) observation(
	ctx context.Context,
	view *signalView,
	name string,
) (fleet.Observation, *fleetv1.FleetSample, error) {
	if r.Observations != nil {
		return r.Observations(ctx, name)
	}
	var sample *fleetv1.FleetSample
	if view != nil {
		// Samples is keyed by the broker's authenticated destination, not by a
		// machine id, alias, or selector supplied by the client.
		sample = view.cut.Samples[name]
	}
	at := sample.GetReceived().AsTime()
	return fleet.Observation{
		Host:    name,
		Machine: sample.GetMachine(),
		Freshness: fleet.Freshness{
			Authenticated: sample != nil,
			ObservedAt:    at,
			ValidUntil:    at.Add(fleetctl.OfflineAfter),
		},
	}, sample, nil
}

func trustedSample(obs fleet.Observation, name string, sample *fleetv1.FleetSample, instance bool) bool {
	if !obs.Freshness.Authenticated || obs.Host != name || obs.Machine.GetMachineId() == "" ||
		obs.Machine.GetIncarnation() == "" ||
		!proto.Equal(obs.Machine, sample.GetMachine()) {
		return false
	}
	if sample.GetSampleId() == "" || !sample.GetReceived().IsValid() {
		return false
	}
	return instance && sample.GetSource() == "ssh" || !instance && sample.GetSource() == "node"
}

func (r *MachineReads) currentSample(
	ctx context.Context,
	view *signalView,
	name string,
	instance bool,
	now time.Time,
) (*fleetv1.FleetSample, bool, error) {
	obs, sample, err := r.observation(ctx, view, name)
	if err != nil {
		return nil, false, fmt.Errorf("read observation: %w", err)
	}
	if !trustedSample(obs, name, sample, instance) || now.Before(obs.Freshness.ObservedAt) ||
		!now.Before(obs.Freshness.ValidUntil) ||
		now.Before(sample.GetReceived().AsTime()) ||
		now.Sub(sample.GetReceived().AsTime()) >= fleetctl.OfflineAfter {
		return nil, false, nil
	}
	return proto.CloneOf(sample), true, nil
}

func (r *MachineReads) decorate(ctx context.Context, view *signalView, row *signalRow, focus bool) error {
	entry := row.entry
	if entry.Machine != "" {
		instance := slices.ContainsFunc(
			view.cut.Machines,
			func(m grants.FleetBoardMachine) bool {
				return m.Name == entry.Machine && (m.Class != "" || m.Sample.GetSource() == sshSampleSource)
			},
		)
		sample, observed, err := r.currentSample(ctx, view, entry.Machine, instance, view.page.at)
		if err != nil {
			return err
		}
		entry.Sample = sample
		if observed {
			entry.Available = availableDimensions(sample)
		}
		entryCost(entry, view.cut.Providers)
	}
	if entry.State == runningState && focus {
		r.livePulse(ctx, entry)
	}
	if r.Live.handed(entry.Grant) {
		row.details = append(
			row.details,
			&v1.SignalDetail{
				Kind: "handoff",
				Key:  entry.Grant,
				Text: row.epic + " " + row.task + ": exceptional ruling in progress",
			},
		)
	}
	for _, sample := range view.cut.Settling {
		if sample.Grant == entry.Grant {
			row.details = append(row.details, &v1.SignalDetail{Kind: "settling", Key: entry.Grant, Text: sample.Host})
		}
	}
	return nil
}

func entryCost(entry *v1.WardenEntry, providers []fleet.Provider) {
	if entry.Sample == nil {
		return
	}
	for _, provider := range providers {
		for _, inst := range provider.Instances {
			if proto.Equal(inst.Machine, entry.Sample.GetMachine()) {
				entry.CostUsd = inst.ActualUSD
			}
		}
	}
}

func (r *MachineReads) livePulse(ctx context.Context, entry *v1.WardenEntry) {
	live, ok := r.Live.Live(ctx, entry.Grant)
	if !ok || live.Pulse == nil {
		return
	}
	pulse := runPulseOf(live.Pulse)
	if pulse.GetSignal() == nil || pulse.GetSignal().GetAttemptId() == entry.Attempt {
		entry.Pulse = pulse
	}
}

func availableDimensions(sample *fleetv1.FleetSample) *fleetv1.FleetDimensions {
	available := &fleetv1.FleetDimensions{RamBytes: sample.AvailableRamBytes}
	if sample.GetCapacity() != nil && sample.Capacity.CpuCores != nil && sample.BusyCores != nil {
		available.CpuCores = proto.Float64(max(0, sample.GetCapacity().GetCpuCores()-sample.GetBusyCores()))
	}
	return available
}

func (r *MachineReads) signalNow(
	ctx context.Context,
	scope SignalScope,
	query *v1.MachineNowRequest,
) (*v1.MachineNowResponse, error) {
	view, err := r.view(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	if lookupErr := view.legacy(ctx, r.Store, query.GetGrant()); lookupErr != nil {
		return nil, lookupErr
	}
	rows, err := view.selectRows(query.GetRequest(), query.GetGrant(), query.GetMachine())
	if err != nil {
		return nil, err
	}
	if !scope.Fleet && len(rows) == 0 {
		return nil, signalDenied()
	}
	if query.GetPart() != "" && query.GetPart() != runsPart && query.GetPart() != "sample" {
		return nil, signalInvalid()
	}
	out, err := r.nowOn(ctx, query, grants.FleetBoard{Machines: view.cut.Machines}, view)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		entry := row.entry
		if entry.State != runningState || query.GetPart() == "sample" {
			continue
		}
		r.livePulse(ctx, entry)
		out.Runs = append(
			out.Runs,
			&v1.MachineRun{
				Grant:       entry.Grant,
				Request:     entry.Request,
				Attempt:     entry.Attempt,
				Host:        row.source.Host,
				Project:     entry.Project,
				Task:        row.task,
				Epic:        row.epic,
				Kind:        row.kind,
				Argv:        row.argv,
				Pulse:       entry.Pulse,
				GrantedAtMs: entry.SinceMs,
				AgeSeconds:  (view.page.at.UnixMilli() - entry.SinceMs) / 1000,
			},
		)
	}
	out = proto.CloneOf(out)
	bounds, err := view.page.bounds(len(out.Runs), commandMetricsCount, out)
	if err != nil {
		return nil, err
	}
	out.Page = bounds.result
	out.Runs = pageRows(out.Runs, bounds, 0)
	return out, nil
}
