package enginehost

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR3_ReadingsLedger(t *testing.T) {
	s, _ := openStore(t)
	ctx := t.Context()
	at := machineNowAt()
	received := at.Add(time.Second)
	keeper := fleetctl.New(fleetctl.Config{Store: s, Now: func() time.Time { return received }})
	host := fleethost.New(fleethost.Config{Name: "box", Keeper: keeper})
	broker := machineNowBroker{board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{{Name: "box"}}}}
	reader := MachineReads{Store: s, Broker: broker, Now: func() time.Time { return at.Add(100 * time.Second) }}
	report := func(sample *fleetv1.FleetSample, unread string) {
		h := &fleetv1.Health{
			Time:           timestamppb.New(received.Add(-time.Second)),
			ReadingsUnread: unread,
			Readings:       &fleetv1.HostReadings{Sample: sample, Cpus: 4, MemTotal: 4096, MemAvailable: 0},
		}
		if _, err := keeper.Report(
			ctx,
			"box",
			&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Health{Health: h}},
		); err != nil {
			t.Fatal(err)
		}
	}
	report(nil, "")
	old, err := host.HostState(ctx)
	if err != nil || old.Sample.GetMissing()["sample"] == "" || old.Sample.BusyCores != nil ||
		old.Sample.AvailableRamBytes != nil {
		t.Fatalf("legacy sample=%v err=%v", old.Sample, err)
	}
	t.Logf(
		"old node missing=%q scalar CPUs=%d busy present=%t RAM present=%t",
		old.Sample.Missing["sample"],
		old.CPUs,
		old.Sample.BusyCores != nil,
		old.Sample.AvailableRamBytes != nil,
	)
	m := &fleetv1.FleetMachine{MachineId: "box", Incarnation: "node-1"}
	node := &fleetv1.FleetSample{
		SampleId:          "sample-1",
		Machine:           &fleetv1.FleetMachine{MachineId: "local-name", Incarnation: m.Incarnation},
		Source:            "node",
		BootId:            "b",
		Observed:          timestamppb.New(at.Add(2 * time.Second)),
		Received:          timestamppb.New(at.Add(time.Hour)),
		AvailableRamBytes: proto.Int64(0),
		Missing:           map[string]string{"busy_cores": "first sample"},
	}
	received = at.Add(4 * time.Second)
	report(node, "")
	state, err := host.HostState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Sample.GetSampleId() != "sample-1" || !state.Sample.Received.AsTime().Equal(received) ||
		state.Sample.AvailableRamBytes == nil ||
		*state.Sample.AvailableRamBytes != 0 {
		t.Fatal(state.Sample)
	}
	if !proto.Equal(state.Sample.Machine, m) {
		t.Fatalf("local hostname selected the ledger identity: %v", state.Sample.Machine)
	}
	t.Logf("node hostname=%s authenticated ledger machine=%s/%s", node.Machine.MachineId,
		state.Sample.Machine.MachineId, state.Sample.Machine.Incarnation)
	received = at.Add(10 * time.Second)
	again, err := host.HostState(ctx)
	if err != nil || !proto.Equal(state.Sample, again.Sample) {
		t.Fatalf("cache advanced %v err=%v", again, err)
	}
	pools, err := statusResponse(grants.Status{Hosts: []grants.HostSample{{Host: "box", Read: true, State: state}}})
	if err != nil || !proto.Equal(pools.Hosts[0].Sample, state.Sample) || pools.Hosts[0].MemTotalBytes != 4096 {
		t.Fatalf("pool RPC=%v err=%v", pools, err)
	}
	now, err := reader.MachineNow(ctx, &v1.MachineNowRequest{Machine: "box"})
	if err != nil || now.AgeSeconds != 96 || now.Readings.Sample.GetMissing()["freshness"] != "stale" {
		t.Fatalf("now=%v err=%v", now, err)
	}
	t.Logf(
		"pool RPC %s/%s available=%dB total=%dB busy missing=%s; cached receipt=%ds age=%ds %s",
		state.Sample.Source,
		state.Sample.Machine.Incarnation,
		*state.Sample.AvailableRamBytes,
		pools.Hosts[0].MemTotalBytes,
		state.Sample.Missing["busy_cores"],
		again.Sample.Received.Seconds,
		now.AgeSeconds,
		now.Readings.Sample.Missing["freshness"],
	)
	node.SampleId = "partial"
	node.Observed = timestamppb.New(at.Add(9 * time.Second))
	node.Cpu = &fleetv1.FleetPressure{FullAvg60: proto.Float64(3)}
	report(node, "gate slice unavailable")
	partial, err := host.HostState(ctx)
	if err == nil || partial.Sample.GetCpu().GetFullAvg60() != 3 {
		t.Fatalf("partial=%v err=%v", partial, err)
	}
	rows, err := s.SampleWindow(ctx, m, at, received)
	if err != nil || len(rows) != 2 || !proto.Equal(rows[0], state.Sample) || rows[1].GetSampleId() != "partial" {
		t.Fatalf("indexed health rows=%v err=%v", rows, err)
	}
	history, err := reader.MachineHistory(ctx, &v1.MachineHistoryRequest{Machine: "box", Minutes: 2})
	if err != nil {
		t.Fatal(err)
	}
	var details []*fleetv1.FleetSample
	for _, row := range history.Rows {
		if len(row.SamplesDetail) == 1 && row.SamplesDetail[0].SampleId == "sample-1" && row.BusyCpus != nil {
			t.Fatal("first interval counted as measured CPU")
		}
		details = append(details, row.SamplesDetail...)
	}
	if len(details) != 3 || details[0].Missing["sample"] == "" || !proto.Equal(details[2], partial.Sample) {
		t.Fatalf("history=%v", details)
	}
	t.Logf(
		"machine history samples=%d health index=%d partial CPU full avg60=%g",
		len(details),
		len(rows),
		partial.Sample.Cpu.GetFullAvg60(),
	)
	testExecutionWindow(t, s, at)
}

func testExecutionWindow(t *testing.T, s *store.Store, at time.Time) {
	t.Helper()
	ctx := t.Context()
	var linux hostload.Linux
	m := &fleetv1.FleetMachine{MachineId: "edge", Incarnation: "i-7"}
	var previous *fleetv1.FleetSample
	for i, values := range []string{"some avg10=99 avg60=99", "some avg10=8 avg60=1", "some avg10=2 avg60=6", "some avg10=97 avg60=97"} {
		observed := at.Add(time.Duration(i) * time.Second)
		raw := fleet.RawSample{
			Source:   "ssh",
			Machine:  m,
			BootID:   "B",
			Observed: observed,
			Received: observed.Add(2 * time.Second),
			Files: map[string][]byte{
				"proc/pressure/memory": []byte(values),
				"proc/net/dev":         []byte("eth0: 50 0 0 0 0 0 0 0 20"),
			},
		}
		if i == 1 {
			raw.Files["proc/net/dev"] = []byte("eth0: 50 0 0 0 0 0 0 0 1020")
		}
		if i == 2 {
			raw.Files["proc/net/dev"] = []byte("eth0: 2 0 0 0 0 0 0 0 1040")
		}
		sample, err := linux.Normalize(raw, previous)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SaveSample(ctx, sample, nil); err != nil {
			t.Fatal(err)
		}
		previous = sample
	}
	other := proto.CloneOf(previous)
	other.Machine.Incarnation = "i-8"
	other.SampleId = "other"
	other.Observed = timestamppb.New(at.Add(time.Second))
	if err := s.SaveSample(ctx, other, nil); err != nil {
		t.Fatal(err)
	}
	key := fleet.AttemptKey{RequestID: "request", AttemptID: "try-1", GrantID: "grant", Ordinal: 1}
	run := &fleetv1.FleetReadings{
		AttemptId:      key.AttemptID,
		Machine:        m,
		ExecutionStart: timestamppb.New(at.Add(time.Second)),
		ExecutionEnd:   timestamppb.New(at.Add(2 * time.Second)),
	}
	if err := s.DestinationMax(ctx, key, run); err != nil {
		t.Fatal(err)
	}
	peak := run.DestinationMax
	if peak.GetMemory().GetSomeAvg10() != 8 || peak.Memory.GetSomeAvg60() != 6 || peak.Memory.FullAvg60 != nil ||
		peak.Network[0].GetTxBytesPerSecond() != 20 ||
		len(peak.Reset_) != 1 ||
		peak.Reset_[0] != "network.eth0.rx_bytes" ||
		run.Scope != nil {
		t.Fatalf("execution=%v", run)
	}
	t.Logf(
		"%s %s %s/%s observed window [%ds,%ds] transfer 99/97 excluded; memory PSI peak avg10/60=%g/%g full present=%t transfer TX 1000B/s excluded TX peak=%gB/s reset=%v",
		run.AttemptId,
		peak.Source,
		m.MachineId,
		m.Incarnation,
		run.ExecutionStart.Seconds,
		run.ExecutionEnd.Seconds,
		peak.Memory.GetSomeAvg10(),
		peak.Memory.GetSomeAvg60(),
		peak.Memory.FullAvg60 != nil,
		peak.Network[0].GetTxBytesPerSecond(),
		peak.Reset_,
	)
	key.AttemptID = "try-2"
	if err := s.DestinationMax(ctx, key, run); err == nil {
		t.Fatal("cross-attempt match")
	}
	run.AttemptId = key.AttemptID
	run.ExecutionStart = timestamppb.New(at.Add(5 * time.Second))
	run.ExecutionEnd = timestamppb.New(at.Add(6 * time.Second))
	if err := s.DestinationMax(ctx, key, run); err != nil || run.DestinationMax != nil {
		t.Fatalf("receipt-only match %v err=%v", run, err)
	}
	broker := machineNowBroker{
		board: grants.FleetBoard{Machines: []grants.FleetBoardMachine{{Name: "edge", Class: "spot", Sample: previous}}},
	}
	reader := MachineReads{Store: s, Broker: broker, Now: func() time.Time { return at.Add(10 * time.Second) }}
	history, err := reader.MachineHistory(ctx, &v1.MachineHistoryRequest{Machine: "edge", Minutes: 1})
	if err != nil || len(history.Rows) != 4 || !proto.Equal(history.Rows[3].SamplesDetail[0], previous) {
		t.Fatalf("remote history=%v err=%v", history, err)
	}
	now, err := reader.MachineNow(ctx, &v1.MachineNowRequest{Machine: "edge"})
	if err != nil || now.AgeSeconds != 5 || !proto.Equal(now.Readings.Sample, previous) {
		t.Fatalf("remote now=%v err=%v", now, err)
	}
	t.Logf(
		"SSH history rows=%d receipt age=%ds attempt=%s sample present=%t",
		len(history.Rows),
		now.AgeSeconds,
		run.AttemptId,
		run.DestinationMax != nil,
	)
}
