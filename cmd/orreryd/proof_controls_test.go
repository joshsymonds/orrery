package main

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestTaskControlsCloseOnLastDueClaim(t *testing.T) {
	t.Parallel()
	var first uint32
	req := enginehost.TaskProofRequest{Task: "T1", Requirement: "R1", Run: "control", Slot: &first}
	epic := store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1}}}
	p := new(productionStages)
	epic.Tasks[0].AdditionalEvidence = []evidence.Item{{AfterRelease: true}}
	check := p.taskControls(epic, req, proof.Preservation)
	if check == nil || !errors.Is(check(t.Context()), enginehost.ErrTaskEvidenceGap) {
		t.Fatal("deferred evidence cannot cover a standalone preservation control")
	}
	if check = p.taskControls(epic, req, proof.AlreadySatisfied); check == nil || check(t.Context()) != nil {
		t.Fatal("an independently satisfied claim needs no delta")
	}
	epic.Tasks[0].AdditionalEvidence[0].AfterRelease = false
	if p.taskControls(epic, req, proof.Preservation) != nil {
		t.Fatal("an earlier control must wait for the other due proof")
	}
}

func TestTaskControlsOneChangePerLink(t *testing.T) {
	t.Parallel()
	claims := []proof.RecipeClaim{
		{Task: "T1", Run: "control", Basis: proof.Preservation, Requirement: "R1"},
		{Task: "T1", Run: "control", Basis: proof.Preservation, Requirement: "R2"},
		{Task: "T1", Run: "change", Basis: proof.Defect, Requirement: "R2"},
	}
	if err := checkControls(claims); !errors.Is(err, enginehost.ErrTaskEvidenceGap) {
		t.Fatal("R2 paid for R1", err)
	}
	claims = append(claims, proof.RecipeClaim{Task: "T1", Run: "change", Basis: proof.Direct, Requirement: "R1"})
	if err := checkControls(claims); err != nil {
		t.Fatal(err)
	}
}
