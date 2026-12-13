package fleetproof_test

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestFleetR12_ProofContract(t *testing.T) {
	t.Parallel()
	seed := prooftest.FourSlots(t)
	got := roundTrip(t, seed)
	if got.Version != fleetproof.Version || got.Provenance != v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC ||
		len(got.Histories) != 4 || len(got.Exercised.Profiles) != 4 {
		t.Fatal("want four synthetic slots in the current exercise schema")
	}
	byRequest := make(map[string]*v1.ProofHistory)
	projects := make(map[string]bool)
	for i, history := range got.Histories {
		profile := got.Exercised.Profiles[i]
		if history.Source != v1.ProofSource_PROOF_SOURCE_JOURNAL || history.WorkloadId != profile.WorkloadId ||
			history.Keys[0].Repository != profile.ProjectId || !proto.Equal(history.Pins, profile.Pins) {
			t.Fatalf("%s: lost journal, occurrence or original pins", history.RequestId)
		}
		if err := fleetproof.ValidateLinks(history); err != nil {
			t.Fatal(err)
		}
		last := history.Records[len(history.Records)-1]
		if !last.GetLease().GetReleased() || last.SupersedesRecordId != "lease" {
			t.Fatalf("%s: lost lease supersession", history.RequestId)
		}
		byRequest[history.RequestId] = history
		projects[profile.ProjectId] = true
	}
	if len(byRequest) != 4 || len(projects) != 4 {
		t.Fatal("slot identities collapsed")
	}
	destinations := make(map[string]bool)
	for _, fact := range got.Observations {
		history := byRequest[fact.RequestId]
		if history == nil || fact.Provenance != got.Provenance || !fact.Observed.IsValid() {
			t.Fatalf("%s: missing source join or time", fact.ObservationId)
		}
		attempt := history.Records[3]
		if fact.AttemptId != attempt.RecordId || fact.LeaseId != attempt.GetAttempt().LeaseId ||
			fact.GrantId != attempt.GetAttempt().GrantId || fact.HolderId != attempt.GetAttempt().HolderId ||
			!proto.Equal(fact.Machine, attempt.GetAttempt().Machine) {
			t.Fatalf("%s: broken attempt fence", fact.ObservationId)
		}
		if destination := fact.GetDestination(); destination != nil {
			if fact.Source != v1.ProofSource_PROOF_SOURCE_DESTINATION || !proto.Equal(destination.Pins, history.Pins) ||
				destination.ExitStatus == nil || *destination.ExitStatus != 0 || history.Estimate.RamBytes != nil {
				t.Fatalf("%s: lost independent pins, zero status or absent estimate", fact.ObservationId)
			}
			actual := destination.Measured.Actual
			if history.WorkloadId == "strict" &&
				(actual.GpuCount == nil || *actual.GpuCount != 0 || actual.VramBytes != nil) {
				t.Fatal("measured zero GPUs must not imply measured VRAM")
			}
			destinations[fact.RequestId] = true
		}
	}
	if len(destinations) != 4 {
		t.Fatal("want independent destination evidence for each request")
	}
	damaged := got.Histories[0]
	damaged.Records[3].GetAttempt().LeaseId = "stale"
	if fleetproof.ValidateLinks(damaged) == nil || fleetproof.ValidateLinks(nil) == nil {
		t.Fatal("link adapter accepted a stale lease or absent history")
	}

	// Preserve disagreement and uncertainty, rather than normalizing evidence
	// to the last observed value or inferring a free instance from a nil price.
	seed.Histories[0].Records[5].GetResult().EffectUncertain = true
	seed.Observations = append(
		seed.Observations,
		&v1.ProofObservation{
			ObservationId: "list-a",
			Source:        v1.ProofSource_PROOF_SOURCE_PROVIDER,
			Provenance:    seed.Provenance,
			Observed:      &timestamppb.Timestamp{Seconds: 14},
			Fact: &v1.ProofObservation_Provider{
				Provider: &v1.ProofProvider{ListSucceeded: proto.Bool(false), Uncertain: proto.Bool(true)},
			},
		},
		&v1.ProofObservation{
			ObservationId:           "list-b",
			SupersedesObservationId: "list-a",
			Source:                  v1.ProofSource_PROOF_SOURCE_PROVIDER,
			Provenance:              seed.Provenance,
			Observed:                &timestamppb.Timestamp{Seconds: 15},
			Fact: &v1.ProofObservation_Provider{
				Provider: &v1.ProofProvider{ListSucceeded: proto.Bool(true), Uncertain: proto.Bool(false),
					Instances: []*v1.ProofInstance{{InstanceId: "spot-a", Pending: proto.Bool(true)}}},
			},
		},
		&v1.ProofObservation{ObservationId: "bill-a", Source: v1.ProofSource_PROOF_SOURCE_BILLING, InstanceId: "spot-a",
			Provenance: seed.Provenance, Observed: &timestamppb.Timestamp{Seconds: 16},
			Fact: &v1.ProofObservation_Cost{Cost: &v1.ProofCost{BillableUsec: proto.Int64(0)}}},
	)
	uncertain := roundTrip(t, seed)
	last := uncertain.Observations[len(got.Observations):]
	if !uncertain.Histories[0].Records[5].GetResult().EffectUncertain || !last[0].GetProvider().GetUncertain() ||
		last[1].SupersedesObservationId != last[0].ObservationId || last[1].Source == last[2].Source ||
		last[1].GetProvider().Instances[0].InstanceId != last[2].InstanceId ||
		last[2].GetCost().BillableUsec == nil || last[2].GetCost().HourlyUsdMicros != nil {
		t.Fatal("lost uncertainty, provider supersession or independent billing presence")
	}
}

func roundTrip(t *testing.T, exercise *v1.FleetExercise) *v1.FleetExercise {
	t.Helper()
	encoder := proto.MarshalOptions{Deterministic: true}
	wire, err := encoder.Marshal(exercise)
	if err != nil {
		t.Fatal(err)
	}
	var decoded v1.FleetExercise
	if err := proto.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	again, err := encoder.Marshal(&decoded)
	if err != nil || !bytes.Equal(wire, again) || !proto.Equal(exercise, &decoded) {
		t.Fatalf("exercise did not round-trip deterministically: %v", err)
	}
	return &decoded
}
