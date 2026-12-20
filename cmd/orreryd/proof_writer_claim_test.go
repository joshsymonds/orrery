package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// The writer of an interface can prove its own contribution before the
// consuming task implements the runtime command in the Change agreement.
func TestWriterGateClaimScope(t *testing.T) {
	t.Parallel()
	api := evidence.Item{Conclusion: "interface compiles", Capture: []string{"go", "build", "./api"}, Limit: 17}
	runtime := evidence.Item{Conclusion: "runtime works", Capture: []string{"scripts/runtime", "prove"}, Limit: 64}
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{{ID: "R1", Item: runtime}},
		Tasks: []store.ChangeTask{
			{Seq: 2, Version: 2, Generation: 1, Contributes: []string{"R1"}, Evidence: api},
		},
	}
	agreement := &v1.ProofRecord_Agreement{Contract: "test", Version: 2, Plan: 3}
	in := proof.InputRequest{Receiver: &v1.ProofRecord_Consumer{
		Phase: "claim", Scope: &v1.ProofRecord_Scope{Effective: agreement},
	}}
	spec := proof.ActivationSpec{
		Provisional: true, Task: "T2", TaskVersion: 2, Generation: 1, Slot: new(uint32), WriterStep: "writer",
	}
	p := new(productionStages)
	claims, limit, err := p.projectClaims(t.Context(), epic, spec, in)
	if err != nil || len(claims) != 1 || claims[0].Task != spec.Task || claims[0].Run != spec.WriterStep ||
		claims[0].Requirement != "" ||
		!slices.Equal(claims[0].Argv, api.Capture) ||
		claims[0].Conclusion != api.Conclusion || limit != api.Limit {
		t.Errorf("writer must establish only its own capture, got %+v limit %d, %v", claims, limit, err)
	}
	extra := evidence.Item{Conclusion: "documentation", Capture: []string{"go", "doc", "./api"}, Limit: 32}
	epic.Tasks[0].AdditionalEvidence = []evidence.Item{extra}
	*spec.Slot = 1
	claims, limit, err = p.projectClaims(t.Context(), epic, spec, in)
	if err != nil || len(claims) != 1 || !slices.Equal(claims[0].Argv, extra.Capture) || limit != extra.Limit {
		t.Errorf("missed additional evidence slot: %+v limit %d, %v", claims, limit, err)
	}
	spec.TaskVersion--
	if _, _, err = p.projectClaims(t.Context(), epic, spec, in); !errors.Is(err, proof.ErrStale) {
		t.Errorf("obsolete task version returned %v", err)
	}
	// The final requirement must still run even without any additional task witnesses.
	epic.Tasks = nil
	claims, limit, err = p.projectClaims(t.Context(), epic, proof.ActivationSpec{}, in)
	if err != nil || len(claims) != 1 || claims[0].Task != "" || claims[0].Requirement != "R1" ||
		!slices.Equal(claims[0].Argv, runtime.Capture) || limit != runtime.Limit {
		t.Errorf("lost Change claim: %+v limit %d, %v", claims, limit, err)
	}
}

func TestCompositionClaimScope(t *testing.T) {
	t.Parallel()
	api := evidence.Item{Conclusion: "interface", Capture: []string{"prove-api"}, Limit: 17}
	runtime := evidence.Item{Conclusion: "consumer", Capture: []string{"prove-runtime"}, Limit: 64}
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{{ID: "R1", Item: api}, {ID: "R2", Item: runtime}},
		Tasks: []store.ChangeTask{
			{Seq: 1, Requirements: []string{"R1"}, Contributes: []string{"R2"}},
			{Seq: 2, Requirements: []string{"R2"}},
		},
	}
	in := proof.InputRequest{Receiver: &v1.ProofRecord_Consumer{Phase: "claim", Scope: &v1.ProofRecord_Scope{}}}
	p := new(productionStages)
	spec := proof.ActivationSpec{Node: "batch", Provisional: true, Composition: &proof.Composition{Tasks: []int64{1}}}
	claims, limit, err := p.projectClaims(t.Context(), epic, spec, in)
	if err != nil || len(claims) != 1 || claims[0].Requirement != "R1" || limit != api.Limit {
		t.Errorf("future owner mixed into current batch: %+v %d %v", claims, limit, err)
	}
	spec.Composition.Tasks = []int64{2}
	claims, _, err = p.projectClaims(t.Context(), epic, spec, in)
	if err != nil || len(claims) != 1 || claims[0].Requirement != "R2" {
		t.Errorf("wrong task in second batch: %+v %v", claims, err)
	}
	spec.Composition.Tasks = nil
	if claims, _, err = p.projectClaims(
		t.Context(),
		epic,
		spec,
		in,
	); len(claims) != 0 ||
		!errors.Is(err, proof.ErrUnavailable) {
		t.Errorf("empty merge cannot execute a claim: %+v %v", claims, err)
	}
	spec.Composition = nil
	claims, _, err = p.projectClaims(t.Context(), epic, spec, in)
	if err != nil || len(claims) != 2 {
		t.Errorf("a provisional release still requires both final claims: %+v %v", claims, err)
	}
}

func TestRequirementOutputScope(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Item: evidence.Item{Capture: []string{"./card"}, Artifacts: []string{"card.png"}}},
			{ID: "R2", Item: evidence.Item{Capture: []string{"./trace"}, Artifacts: []string{"trace.txt"}}},
		},
		Tasks: []store.ChangeTask{{Seq: 1, Requirements: []string{"R1"}, Contributes: []string{"R2"}}},
	}
	in := proof.InputRequest{Receiver: &v1.ProofRecord_Consumer{Phase: "claim", Scope: &v1.ProofRecord_Scope{}}}
	p := new(productionStages)
	for _, stage := range []struct {
		spec proof.ActivationSpec
		want []string
	}{
		{proof.ActivationSpec{Node: "merge", Composition: &proof.Composition{Tasks: []int64{1}}}, []string{"card.png"}},
		{proof.ActivationSpec{}, []string{"card.png", "trace.txt"}},
		{proof.ActivationSpec{Requirement: "R2", Delivery: []proof.DeliveryMember{{Change: "delivered"}}}, []string{"trace.txt"}},
	} {
		claims, _, err := p.projectClaims(t.Context(), epic, stage.spec, in)
		var got []string
		for _, claim := range claims {
			got = append(got, claim.Artifacts...)
		}
		if err != nil || !slices.Equal(got, stage.want) {
			t.Errorf("outputs %v, want %v: %v", got, stage.want, err)
		}
	}
}
