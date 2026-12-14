package fleet

import (
	"bytes"
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

func TestFleetSignals_Wire(t *testing.T) {
	t.Run("legacy", legacySignals)
	machine := &fleetv1.FleetMachine{MachineId: "box", Incarnation: "i7"}
	device := &fleetv1.FleetDeviceUsage{DeviceId: "dev", HeapId: "shared", SharedRam: proto.Bool(true),
		Utilization: proto.Float64(0), VramBytes: proto.Int64(512)}
	sample := &fleetv1.FleetSample{
		SampleId:          "sample",
		Machine:           machine,
		BootId:            "boot",
		Source:            "node",
		Observed:          &timestamppb.Timestamp{Seconds: 12},
		Received:          &timestamppb.Timestamp{Seconds: 15},
		BusyCores:         proto.Float64(0),
		AvailableRamBytes: proto.Int64(1024),
		Devices:           []*fleetv1.FleetDeviceUsage{device},
		Cpu:               &fleetv1.FleetPressure{SomeAvg10: proto.Float64(0), FullAvg60: proto.Float64(3)},
		Memory: &fleetv1.FleetPressure{
			FullAvg10: proto.Float64(2),
		},
		Io:       &fleetv1.FleetPressure{SomeAvg60: proto.Float64(9)},
		OomKills: proto.Uint64(0),
		Network: []*fleetv1.FleetNetwork{{InterfaceId: "net", RxBytes: proto.Uint64(5),
			Retransmits: proto.Uint64(0), TxBytesPerSecond: proto.Float64(0)}},
		Missing: map[string]string{"cpu.full_avg10": "not supported"},
		Reset_:  []string{"network.net.rx_bytes"},
	}
	var host fleetv1.HostReadings
	roundTrip(t, &fleetv1.HostReadings{Sample: sample, BusyCpus: 2}, &host)
	if host.Sample.OomKills == nil || host.Sample.Cpu.SomeAvg10 == nil || host.Sample.Cpu.FullAvg10 != nil ||
		host.Sample.Network[0].RxBytesPerSecond != nil || host.Sample.Network[0].TxBytesPerSecond == nil {
		t.Fatalf("lost counter or PSI presence: %v", host.Sample)
	}
	t.Logf(
		"host old busy=%g, observed sample (zero fields present; cpu.full_avg10 and RX rate absent): %s",
		host.BusyCpus,
		host.Sample,
	)
	pulse := &fleetv1.FleetPulse{
		AttemptId:  "a",
		ReadingsId: "r",
		Scope:      &fleetv1.FleetSample{Cpu: sample.Cpu},
		Progress: &fleetv1.FleetProgress{
			HeldUsec:         proto.Int64(0),
			LongestStallUsec: proto.Int64(6),
			IoBytes:          proto.Int64(8),
		},
		Dumps: []*fleetv1.FleetEvidence{{ArtifactId: "dump"}},
	}
	readings := &fleetv1.FleetReadings{
		Machine:   machine,
		AttemptId: "a",
		WallUsec:  proto.Int64(20),
		CpuUsec:   proto.Int64(30),
		Actual: &fleetv1.FleetDimensions{
			CpuCores: proto.Float64(1.5),
			GpuCount: proto.Int64(1),
			RamBytes: proto.Int64(64),
		},
		GpuUtilization: proto.Float64(0),
		Devices:        sample.Devices,
		DestinationMax: sample,
		Progress:       pulse.Progress,
	}
	signalFeedback(t, readings)
	signalCarriers(t, pulse, readings)
}

func legacySignals(t *testing.T) {
	// Fixed pre-extension bytes: q, profile estimate gpu_count=2, origin_only=true.
	old := []byte{10, 1, 'q', 66, 2, 24, 2, 72, 1}
	var request fleetv1.FleetRequest
	if err := proto.Unmarshal(old, &request); err != nil {
		t.Fatal(err)
	}
	if request.RequestId != "q" || !request.OriginOnly || request.Estimate.GetGpuCount() != 2 ||
		request.Submitted != nil ||
		request.Provenance != nil {
		t.Fatalf("legacy request reinterpreted: %s", &request)
	}
	data, err := proto.Marshal(&request)
	if err != nil || !bytes.Equal(data, old) {
		t.Fatalf("old request bytes = %x, %v", data, err)
	}
	var host fleetv1.HostReadings
	roundTrip(t, &fleetv1.HostReadings{Gpus: 3, PressureRead: true}, &host)
	var cost fleetv1.GateCost
	roundTrip(t, &fleetv1.GateCost{CpuUsec: 3, PeakBytes: 42}, &cost)
	if host.Sample != nil || cost.Execution != nil {
		t.Fatal("legacy values became destination measurements")
	}
	t.Logf("old request %x round trip: submitted/provenance absent; legacy host=%s cost=%s", data, &host, &cost)
}

func signalFeedback(t *testing.T, readings *fleetv1.FleetReadings) {
	t.Helper()
	submitted := &fleetv1.FleetDimensions{CpuCores: proto.Float64(2), GpuCount: proto.Int64(0)}
	provenance := &fleetv1.FleetProvenance{
		Project:     "paper",
		Role:        "writer",
		Session:     "session",
		Workload:    "build",
		Environment: "env",
		Sizing: &fleetv1.FleetDimensions{
			CpuCores: proto.Float64(3),
		},
		SizingSources: map[string]string{"cpu_cores": "history"},
	}
	feedback := &fleetv1.FleetFeedback{RequestId: "q", GrantId: "g", AttemptId: "a", ReadingsId: "r", ResultId: "end",
		Provenance: provenance, Submitted: submitted, Actual: readings.Actual, Readings: readings,
		SignedError: &fleetv1.FleetDimensions{CpuCores: proto.Float64(-0.5), GpuCount: proto.Int64(1)}}
	key := &fleetv1.FleetWorkKey{Repository: "paper", Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, WorkId: "c1"}
	var next fleetv1.FleetRequest
	roundTrip(t, &fleetv1.FleetRequest{
		RequestId: "next",
		Keys:      []*fleetv1.FleetWorkKey{key},
		Submitted: submitted,
		Minimum: &fleetv1.FleetDimensions{
			CpuCores: proto.Float64(1),
		},
		Estimate:   &fleetv1.FleetDimensions{CpuCores: proto.Float64(4)},
		Provenance: provenance,
		Prior:      []*fleetv1.FleetFeedback{feedback},
	}, &next)
	assertDimensions(t, "submitted", next.Submitted, "2,absent,explicit-zero,absent")
	assertDimensions(t, "signed error", next.Prior[0].SignedError, "-0.5,absent,1,absent")
	t.Logf("work key and prior attempt links, execution usec, distinct devices vs utilization: %s", &next)
	roundTrip(t, &enginev1.RunCommandRequest{Estimate: submitted}, new(enginev1.RunCommandRequest))
	roundTrip(t, &enginev1.AcquireRequest{Estimate: submitted}, new(enginev1.AcquireRequest))
	roundTrip(t, &enginev1.CaptureEvidenceRequest{Estimate: submitted}, new(enginev1.CaptureEvidenceRequest))
	roundTrip(t, &enginev1.CommandEnded{Feedback: feedback}, new(enginev1.CommandEnded))
	page := &enginev1.SignalPage{Snapshot: "snapshot", Cursor: "offset", Limit: 1}
	roundTrip(t, &enginev1.WardenBoardRequest{Page: page, Grant: "g", Key: "dump"}, new(enginev1.WardenBoardRequest))
	roundTrip(t, &enginev1.RunEstimatesRequest{Page: page, Request: "q"}, new(enginev1.RunEstimatesRequest))
}

func signalCarriers(t *testing.T, pulse *fleetv1.FleetPulse, readings *fleetv1.FleetReadings) {
	t.Helper()
	roundTrip(t, &fleetv1.GateCost{Execution: readings}, new(fleetv1.GateCost))
	var buf bytes.Buffer
	frame := holder.Frame{
		Type: holder.TypeExit,
		Exit: &holder.Exit{Cost: &holder.GateCost{Execution: readings, CPUUsec: 99}},
	}
	if err := holder.WriteFrame(&buf, frame); err != nil {
		t.Fatal(err)
	}
	got, err := holder.NewFrameReader(&buf).Read()
	if err != nil || got.Exit.Cost.CPUUsec != 99 || !proto.Equal(got.Exit.Cost.Execution, readings) {
		t.Fatalf("exit: %v, %v", got, err)
	}
	data, err := protojson.Marshal(readings)
	if err != nil {
		t.Fatal(err)
	}
	info, err := runinfo.Parse(append([]byte("cpu_usec=99\nexecution="), data...))
	if err != nil || info.CPUUsec != 99 || !proto.Equal(info.Execution, readings) {
		t.Fatalf("execution: %v, %v", info, err)
	}
	data, err = protojson.Marshal(pulse)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := runinfo.ParseSample(append([]byte("n=1\nmemory=4\nsignal="), data...))
	if err != nil || !proto.Equal(sample.Signal, pulse) {
		t.Fatalf("sample: %v, %v", sample, err)
	}
	data, err = json.Marshal(holder.LiveOutput{Pulse: &holder.Pulse{Signal: sample.Signal}})
	if err != nil {
		t.Fatal(err)
	}
	live, err := holder.ParseLive(data)
	if err != nil || !proto.Equal(live.Pulse.Signal, pulse) {
		t.Fatalf("live pulse: %v, %v", live, err)
	}
	t.Logf(
		"holder and runinfo old CPU=99 independent of execution CPU=%d; live pulse=%s",
		info.Execution.GetCpuUsec(),
		live.Pulse.Signal,
	)
}
