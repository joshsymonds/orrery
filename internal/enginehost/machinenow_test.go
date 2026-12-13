package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// machineNowGiB is a gibibyte, the unit the machine_now tests give their memory in.
const machineNowGiB = 1 << 30

// machineNowProcesses is how many processes each run's pulse holds in these tests, more than the five a ruling's prompt
// shows, so that a test sees the whole pulse.
const machineNowProcesses = 7

// machineNowAt is the time the machine_now tests answer as of.
func machineNowAt() time.Time {
	return time.Unix(1700000600, 0)
}

// machineNowBroker is the broker a machine_now test reads: the fleet board and the granted runs the test gives it.
type machineNowBroker struct {
	board grants.FleetBoard
	runs  []grants.GrantedRun
}

// FleetBoard returns the board the test gives.
func (b machineNowBroker) FleetBoard() grants.FleetBoard { return b.board }

// GrantedRuns returns the granted runs the test gives.
func (b machineNowBroker) GrantedRuns() []grants.GrantedRun { return b.runs }

// GrantedRun finds no grant: machine_now does not read it.
func (b machineNowBroker) GrantedRun(string) (grants.BoardRun, bool) { return grants.BoardRun{}, false }

// machineNowPulse returns the pulse of run i as its holder publishes it: each of its figures is i times a step, and it
// holds machineNowProcesses processes.
func machineNowPulse(i int64) holder.Pulse {
	pulse := holder.Pulse{
		StallUsec:               i * 1_000_000,
		LongestEarlierStallUsec: i * 2_000_000,
		SampledAt:               machineNowAt().Add(-2 * time.Second),
		CPUMinuteUsec:           i * 3_000_000,
		MemoryBytes:             i * (1 << 20),
		OutputBytes:             i * 4096,
		OutputAt:                machineNowAt().Add(-time.Second),
		ProcessCount:            machineNowProcesses,
	}
	for p := range machineNowProcesses {
		pulse.Processes = append(pulse.Processes, holder.PulseProcess{
			Name: fmt.Sprintf("proc-%d", p), AgeUsec: int64(p+1) * 1_000_000, CPUUsec: int64(p+1) * 100_000,
		})
	}
	return pulse
}

// machineNowWantPulse returns the pulse machineNowPulse(i) answers as the Machines answer carries it, every process of
// it included.
func machineNowWantPulse(i int64) *v1.RunPulse {
	want := &v1.RunPulse{
		StallUsec:               i * 1_000_000,
		LongestEarlierStallUsec: i * 2_000_000,
		SampledAtMs:             machineNowAt().Add(-2 * time.Second).UnixMilli(),
		CpuMinuteUsec:           i * 3_000_000,
		MemoryBytes:             i * (1 << 20),
		OutputBytes:             i * 4096,
		OutputAtMs:              machineNowAt().Add(-time.Second).UnixMilli(),
		ProcessCount:            machineNowProcesses,
	}
	for p := range machineNowProcesses {
		want.Processes = append(want.Processes, &v1.PulseProcess{
			Name: fmt.Sprintf("proc-%d", p), AgeUsec: int64(p+1) * 1_000_000, CpuUsec: int64(p+1) * 100_000,
		})
	}
	return want
}

// machineNowRegister registers grant on live as a gate running on host, in its holder directory, whose live file holds
// pulse. The registration is unregistered when the test ends.
func machineNowRegister(t *testing.T, live *LiveRuns, grant, host string, pulse holder.Pulse) {
	t.Helper()
	dir := filepath.Join("holders", grant)
	data, err := json.Marshal(holder.LiveOutput{Pulse: &pulse, At: machineNowAt()})
	if err != nil {
		t.Fatalf("encode the live output of %s: %v", grant, err)
	}
	files := liveFakeHost{files: map[string][]byte{filepath.Join(dir, holder.LiveFileName): data}}
	liveRegister(t, live, liveRunEntry{LiveRun: LiveRun{Grant: grant, Host: host, Dir: dir}, exec: files})
}

// machineNowGrants returns the grants of the runs res lists, in the order it lists them.
func machineNowGrants(res *v1.MachineNowResponse) []string {
	ids := make([]string, 0, len(res.GetRuns()))
	for _, run := range res.GetRuns() {
		ids = append(ids, run.GetGrant())
	}
	return ids
}

// TestMachineNowHostAnswersReadingsAgeAndEveryRunsPulse checks the answer for a heard host with health: its readings,
// with busy CPUs from its cpu sample and memory in use from its total less its available memory, the age of the
// readings as of machineNowAt, and its size. Two runs are granted on it, and each answers its whole pulse, all seven
// processes.
func TestMachineNowHostAnswersReadingsAgeAndEveryRunsPulse(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	received := machineNowAt().Add(-90 * time.Second)
	health, err := proto.Marshal(&fleetv1.Health{Readings: &fleetv1.HostReadings{
		Cpus:              8,
		Cpu:               &fleetv1.HostCpu{BusyPercent: 50},
		MemTotal:          16 * machineNowGiB,
		MemAvailable:      4 * machineNowGiB,
		PressureSomeAvg10: 2.5,
		PressureRead:      true,
		Gpus:              2,
		GpuBusy:           1.5,
		VramTotal:         48 * machineNowGiB,
		VramUsed:          12 * machineNowGiB,
	}})
	if err != nil {
		t.Fatalf("encode health: %v", err)
	}
	if err := s.SaveHostHealth(t.Context(), "host-a", received, received, health); err != nil {
		t.Fatalf("SaveHostHealth: %v", err)
	}
	grantedAt := machineNowAt().Add(-5 * time.Minute)
	broker := machineNowBroker{
		board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{{
			Name: "host-a", CPUs: 8, MemBytes: 16 * machineNowGiB, GPUs: 2, VRAMBytes: 48 * machineNowGiB,
		}}},
		runs: []grants.GrantedRun{
			{
				Grant: "grant-1", Machine: "host-a", Host: "host-a", Epic: "epic-1", Task: "T1", Project: "orrery",
				Kind: grants.Kind("capture"), Argv: []string{"go", "test", "./..."}, GrantedAt: grantedAt,
			},
			{
				Grant: "grant-2", Machine: "host-a", Host: "host-a", Epic: "epic-2", Task: "T2", Project: "orrery",
				Kind: grants.Kind("capture"), Argv: []string{"go", "vet", "./..."}, GrantedAt: grantedAt,
			},
		},
	}
	live := NewLiveRuns(func(string, string) {})
	machineNowRegister(t, live, "grant-1", "host-a", machineNowPulse(1))
	machineNowRegister(t, live, "grant-2", "host-a", machineNowPulse(2))
	reads := &MachineReads{Broker: broker, Store: s, Live: live, Now: machineNowAt}

	got, err := reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "host-a"})
	if err != nil {
		t.Fatalf("MachineNow(host-a): %v", err)
	}
	want := &v1.MachineNowResponse{
		Machine:    "host-a",
		ReadAtMs:   received.UnixMilli(),
		AgeSeconds: 90,
		Readings: &v1.MachineReadings{
			Cpus:              8,
			BusyCpus:          4,
			MemTotalBytes:     16 * machineNowGiB,
			MemUsedBytes:      12 * machineNowGiB,
			PressureSomeAvg10: 2.5,
			PressureRead:      true,
			Gpus:              2,
			GpuBusy:           1.5,
			VramBytes:         48 * machineNowGiB,
			VramUsedBytes:     12 * machineNowGiB,
		},
		Size: &v1.MachineSize{Cpus: 8, MemBytes: 16 * machineNowGiB, Gpus: 2, VramBytes: 48 * machineNowGiB},
		Runs: []*v1.MachineRun{
			{
				Grant: "grant-1", Host: "host-a", Epic: "epic-1", Task: "T1", Project: "orrery", Kind: "capture",
				Argv: []string{"go", "test", "./..."}, GrantedAtMs: grantedAt.UnixMilli(), AgeSeconds: 300,
				Pulse: machineNowWantPulse(1),
			},
			{
				Grant: "grant-2", Host: "host-a", Epic: "epic-2", Task: "T2", Project: "orrery", Kind: "capture",
				Argv: []string{"go", "vet", "./..."}, GrantedAtMs: grantedAt.UnixMilli(), AgeSeconds: 300,
				Pulse: machineNowWantPulse(2),
			},
		},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("MachineNow(host-a) = %v, want %v", got, want)
	}
}

// TestMachineNowPlacedRunShowsUnderItsMachineNotItsHost checks that a run host-a requested, which a runner placed on
// host-b, is listed under host-b and not under host-a, and that host-a lists the run it counts on itself. host-a, which
// has sent no health, says why it has no readings, and its run has no pulse, since no gate of it is registered.
func TestMachineNowPlacedRunShowsUnderItsMachineNotItsHost(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	grantedAt := machineNowAt().Add(-time.Minute)
	broker := machineNowBroker{
		board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{{Name: "host-a"}, {Name: "host-b"}}},
		runs: []grants.GrantedRun{
			{Grant: "grant-8", Machine: "host-a", Host: "host-a", GrantedAt: grantedAt},
			{Grant: "grant-9", Machine: "host-b", Host: "host-a", GrantedAt: grantedAt},
		},
	}
	// host-b has health whose readings were not read, which says why it has none.
	unread, err := proto.Marshal(&fleetv1.Health{ReadingsUnread: "the host has no /proc/meminfo"})
	if err != nil {
		t.Fatalf("encode health: %v", err)
	}
	if err := s.SaveHostHealth(t.Context(), "host-b", machineNowAt(), machineNowAt(), unread); err != nil {
		t.Fatalf("SaveHostHealth: %v", err)
	}
	reads := &MachineReads{Broker: broker, Store: s, Live: NewLiveRuns(func(string, string) {}), Now: machineNowAt}

	fromA, err := reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "host-a"})
	if err != nil {
		t.Fatalf("MachineNow(host-a): %v", err)
	}
	if got, want := machineNowGrants(fromA), []string{"grant-8"}; !slices.Equal(got, want) {
		t.Fatalf("runs of host-a = %v, want %v: the run placed on host-b is not host-a's", got, want)
	}
	// host-a has sent no health, so it answers no readings and says so; no gate is registered, so its run has no pulse.
	if want := "host-a has sent no health, so it has no readings"; fromA.GetNoReadings() != want {
		t.Fatalf("no_readings of host-a = %q, want %q", fromA.GetNoReadings(), want)
	}
	if pulse := fromA.GetRuns()[0].GetPulse(); pulse != nil {
		t.Fatalf("pulse of grant-8 = %v, want none for a run with no live gate", pulse)
	}
	fromB, err := reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "host-b"})
	if err != nil {
		t.Fatalf("MachineNow(host-b): %v", err)
	}
	if got, want := machineNowGrants(fromB), []string{"grant-9"}; !slices.Equal(got, want) {
		t.Fatalf("runs of host-b = %v, want %v", got, want)
	}
	if want := "the readings of host-b were not read: the host has no /proc/meminfo"; fromB.GetNoReadings() != want {
		t.Fatalf("no_readings of host-b = %q, want %q", fromB.GetNoReadings(), want)
	}
	if fromB.GetReadings() != nil {
		t.Fatalf("readings of host-b = %v, want none", fromB.GetReadings())
	}
}

// TestMachineNowInstanceAnswersSizeRunsAndNoReadings checks the answer for gate-1, an instance of class gate: its
// class, its size as the board lists it, the run a runner placed on it, and that it has no readings because no node
// runs there.
func TestMachineNowInstanceAnswersSizeRunsAndNoReadings(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	grantedAt := machineNowAt().Add(-time.Minute)
	broker := machineNowBroker{
		board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{{
			Name: "gate-1", Class: "gate", CPUs: 64, MemBytes: 256 * machineNowGiB, GPUs: 4,
			VRAMBytes: 96 * machineNowGiB,
		}}},
		runs: []grants.GrantedRun{
			{
				Grant: "grant-7", Machine: "gate-1", Host: "host-a", Epic: "gate", Task: "T3", Project: "orrery",
				Kind: grants.Kind("step gate"), Argv: []string{"just", "check"}, GrantedAt: grantedAt,
			},
		},
	}
	reads := &MachineReads{Broker: broker, Store: s, Live: NewLiveRuns(func(string, string) {}), Now: machineNowAt}

	got, err := reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "gate-1"})
	if err != nil {
		t.Fatalf("MachineNow(gate-1): %v", err)
	}
	want := &v1.MachineNowResponse{
		Machine:    "gate-1",
		Class:      "gate",
		Instance:   true,
		NoReadings: "no node runs on gate-1, so it has no readings",
		Size:       &v1.MachineSize{Cpus: 64, MemBytes: 256 * machineNowGiB, Gpus: 4, VramBytes: 96 * machineNowGiB},
		Runs: []*v1.MachineRun{{
			Grant: "grant-7", Host: "host-a", Epic: "gate", Task: "T3", Project: "orrery", Kind: "step gate",
			Argv: []string{"just", "check"}, GrantedAtMs: grantedAt.UnixMilli(), AgeSeconds: 60,
		}},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("MachineNow(gate-1) = %v, want %v", got, want)
	}
	obs, sample := sshObservation("gate-1", machineNowAt())
	reads.Observations = func(context.Context, string) (fleet.Observation, *fleetv1.FleetSample, error) {
		return obs, sample, nil
	}
	got, err = reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "gate-1"})
	if err != nil || !proto.Equal(got.GetReadings().GetSample(), sample) || got.NoReadings != "" ||
		got.AgeSeconds != 1 {
		t.Fatalf("missing fresh authenticated instance observation: %v", err)
	}
	for _, other := range []fleet.Observation{
		{Host: "alias", Machine: obs.Machine, Freshness: obs.Freshness},
		{Host: obs.Host, Machine: obs.Machine},
		{Host: obs.Host, Machine: &fleetv1.FleetMachine{MachineId: "id", Incarnation: "wrong"}, Freshness: obs.Freshness},
		{Host: obs.Host, Machine: obs.Machine, Freshness: fleet.Freshness{Authenticated: true, ValidUntil: machineNowAt()}},
	} {
		obs = other
		got, err = reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "gate-1"})
		if err != nil || !proto.Equal(got, want) {
			t.Fatal("aliased, unauthenticated or stale reading used")
		}
	}
}

// TestMachineNowRefusesUnknownMachineNamingEveryMachine checks that a name neither the board nor the fleet hosts store
// has is refused as an invalid argument, and that the refusal names every machine: the heard host and the board's
// instance from the board, and the instance the store holds that the board does not list.
func TestMachineNowRefusesUnknownMachineNamingEveryMachine(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	if err := s.PutFleetHost(t.Context(), store.FleetHost{
		Name: "gate-2", Class: "gate", State: store.FleetHostLive, Listed: machineNowAt(),
	}); err != nil {
		t.Fatalf("PutFleetHost: %v", err)
	}
	broker := machineNowBroker{board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{
		{Name: "host-a"}, {Name: "gate-1", Class: "gate"},
	}}}
	reads := &MachineReads{Broker: broker, Store: s, Live: NewLiveRuns(func(string, string) {}), Now: machineNowAt}

	_, err := reads.MachineNow(t.Context(), &v1.MachineNowRequest{Machine: "gate-9"})
	if err == nil {
		t.Fatal("MachineNow(gate-9) succeeded, want a refusal")
	}
	if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
		t.Fatalf("MachineNow(gate-9) code = %v (%v), want %v", code, err, connect.CodeInvalidArgument)
	}
	want := `the machines are gate-1, gate-2, host-a`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("MachineNow(gate-9) refusal %q does not name every machine as %q", err, want)
	}
}

func sshObservation(name string, at time.Time) (fleet.Observation, *fleetv1.FleetSample) {
	machine := &fleetv1.FleetMachine{MachineId: "id", Incarnation: "trusted"}
	received := at.Add(-time.Second)
	return fleet.Observation{
		Machine:   machine,
		Host:      name,
		Freshness: fleet.Freshness{Authenticated: true, ObservedAt: received, ValidUntil: at.Add(time.Second)},
	}, &fleetv1.FleetSample{
		Machine:   machine,
		SampleId:  "ssh-1",
		Source:    "ssh",
		Received:  timestamppb.New(received),
		BusyCores: proto.Float64(0),
		Io:        &fleetv1.FleetPressure{FullAvg10: proto.Float64(13)},
	}
}
