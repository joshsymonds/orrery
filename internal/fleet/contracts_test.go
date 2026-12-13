package fleet

import (
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR1_ContractPresence(t *testing.T) {
	machine := &fleetv1.FleetMachine{MachineId: "loom", Incarnation: "boot-9"}
	minimum := Dimensions{CPUCores: proto.Float64(1.25), RAMBytes: proto.Int64(0), VRAMBytes: proto.Int64(8192)}
	estimate := Dimensions{CPUCores: proto.Float64(0), GPUCount: proto.Int64(2)}
	request := &fleetv1.FleetRequest{
		RequestId: "q7", Arrived: &timestamppb.Timestamp{Seconds: 123}, Origin: machine,
		Keys: []*fleetv1.FleetWorkKey{{
			Repository: "paper", Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, WorkId: "c12",
		}},
		Pins: &fleetv1.FleetPins{
			Source: fleetv1.FleetSource_FLEET_SOURCE_INSTALLED, DeclarationRef: InstalledRef,
			DeclarationVersion: Version, Profile: "verify",
			CodeRevision: &fleetv1.FleetRevision{Commit: "code-1", Sha256: "tree-digest"},
			Declaration:  &fleetv1.FleetRevision{Commit: "config-2", Blob: "file-3", Sha256: "file-digest"},
		},
		Minimum: minimum.Wire(), Estimate: estimate.Wire(),
	}
	*estimate.GPUCount = 4 // a correction must not change the pinned estimate
	var got fleetv1.FleetRequest
	roundTrip(t, request, &got)
	t.Logf("linked request=%s arrival=%s work=%s origin=%s pins=%s",
		got.RequestId, got.Arrived, got.Keys[0], got.Origin, got.Pins)
	assertDimensions(t, "hard minima", got.Minimum, "1.25,explicit-zero,absent,8192")
	assertDimensions(t, "estimate", got.Estimate, "explicit-zero,absent,2,absent")

	for _, record := range linkedRecords(machine) {
		record.RequestId = request.RequestId
		var decoded fleetv1.FleetRecord
		roundTrip(t, record, &decoded)
		t.Logf("round-tripped link: %s", &decoded)
		if actual := decoded.GetReadings(); actual != nil {
			assertDimensions(t, "actual", actual.Actual, "absent,4096,explicit-zero,explicit-zero")
		}
	}
}

func roundTrip(t *testing.T, want, got proto.Message) {
	t.Helper()
	data, err := proto.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err = proto.Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(want, got) {
		t.Fatalf("protobuf round trip: want %v, got %v", want, got)
	}
}

func assertDimensions(t *testing.T, label string, got *fleetv1.FleetDimensions, want string) {
	t.Helper()
	values := fmt.Sprintf(
		"%s,%s,%s,%s",
		amount(got.CpuCores),
		amount(got.RamBytes),
		amount(got.GpuCount),
		amount(got.VramBytes),
	)
	if values != want {
		t.Fatalf("%s = %s, want %s", label, values, want)
	}
	t.Logf("%s cpu_cores,ram_bytes,gpu_count,vram_bytes = %s", label, values)
}

func amount[T int64 | float64](value *T) string {
	if value == nil {
		return "absent"
	}
	if *value == 0 {
		return "explicit-zero"
	}
	return fmt.Sprint(*value)
}

func linkedRecords(machine *fleetv1.FleetMachine) []*fleetv1.FleetRecord {
	actual := Dimensions{RAMBytes: proto.Int64(4096), GPUCount: proto.Int64(0), VRAMBytes: proto.Int64(0)}
	return []*fleetv1.FleetRecord{
		{RecordId: "board", Body: &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{
			Generation: 3, RequestIds: []string{"q7"},
		}}},
		{RecordId: "wait", Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId: "board", BoardGeneration: 3, Decision: fleetv1.FleetDecision_FLEET_DECISION_HOLD,
		}}},
		{RecordId: "look", Body: &fleetv1.FleetRecord_NextLook{NextLook: &fleetv1.FleetNextLook{
			RulingId: "wait", Due: &timestamppb.Timestamp{Seconds: 140},
		}}},
		{RecordId: "hold", Body: &fleetv1.FleetRecord_Hold{Hold: &fleetv1.FleetHold{
			RulingId: "wait", NextLookId: "look",
		}}},
		{RecordId: "wake", Body: &fleetv1.FleetRecord_Wake{Wake: &fleetv1.FleetWake{NextLookId: "look"}}},
		{RecordId: "allow", SupersedesRecordId: "wait", Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId: "board", BoardGeneration: 3, WakeId: "wake", Decision: fleetv1.FleetDecision_FLEET_DECISION_GRANT,
		}}},
		{RecordId: "lease", Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{
			RulingId: "allow", GrantId: "g4", HolderId: "owner", Machine: machine, DeviceIds: []string{"d1"},
		}}},
		{RecordId: "a1", Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
			LeaseId: "lease", GrantId: "g4", HolderId: "owner", Machine: machine,
		}}},
		{RecordId: "sample", Body: &fleetv1.FleetRecord_Readings{Readings: &fleetv1.FleetReadings{
			AttemptId: "a1", Machine: machine, Actual: actual.Wire(),
		}}},
		{RecordId: "pulse", Body: &fleetv1.FleetRecord_Pulse{Pulse: &fleetv1.FleetPulse{
			AttemptId: "a1", ReadingsId: "sample",
		}}},
		{RecordId: "end", Evidence: []*fleetv1.FleetEvidence{{ArtifactId: "report", Sha256: "digest"}},
			Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
				AttemptId: "a1", LeaseId: "lease", Machine: machine,
				Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED, EffectUncertain: true,
			}}},
		{RecordId: "correction", Body: &fleetv1.FleetRecord_Feedback{Feedback: &fleetv1.FleetFeedback{
			AttemptId: "a1", ReadingsId: "sample", ResultId: "end",
		}}},
	}
}
