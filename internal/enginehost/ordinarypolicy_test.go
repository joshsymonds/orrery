package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestOrdinaryPolicy(t *testing.T) {
	t.Parallel()
	row := store.ChangeRow{
		Requirements: []store.ChangeRequirement{
			{ID: "one", Item: evidence.Item{Judge: "verifier", Capture: []string{"proof"}}},
		},
	}
	before := proof.StageBinding{
		Stage: "release",
		Scope: proof.Scope{Required: true, Phases: []string{"claim", "check"}},
	}
	after := before
	after.Stage = "fulfillment"
	if !ordinaryCovered(row, []proof.StageBinding{before, after}) {
		t.Fatal("explicit independent review was refused")
	}
	for _, b := range [][]proof.StageBinding{nil, {before}, {after}, {before, before}} {
		if ordinaryCovered(row, b) {
			t.Error("accepted missing publication or fulfillment judgment")
		}
	}
	for _, edit := range []func(*proof.StageBinding){
		func(b *proof.StageBinding) { b.Scope.Required = false },
		func(b *proof.StageBinding) { b.Scope.Phases = []string{"claim"} },
		func(b *proof.StageBinding) { b.Scope.Phases = []string{"check"} },
		func(b *proof.StageBinding) { b.Scope.AfterRelease = true },
	} {
		changed := before
		edit(&changed)
		if ordinaryCovered(row, []proof.StageBinding{changed, after}) {
			t.Error("accepted incomplete independent review")
		}
	}
	row.Requirements[0].Item.Judge = "specialist"
	if ordinaryCovered(row, []proof.StageBinding{before, after}) {
		t.Error("replaced a named independent specialist")
	}
}
