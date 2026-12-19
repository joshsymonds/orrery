package enginehost

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestOrdinarySelection(t *testing.T) {
	t.Parallel()
	p := newProofReplay()
	m := cleanSharedMember("ob", "test", p, &v1.ProofRecord_Manifest{Recipe: "go", Digest: "measured"}, false)
	m.Obligation.GetObligation().Required = true
	in := StageInventory{
		Binding: proof.StageBinding{Stage: "release", Scope: proof.Scope{Required: true, Phases: []string{"green"}}},
		Members: []StageMember{m},
	}
	pending := pendingSelection{member: m}
	got := pending.onlyExecution(in)
	if got.GetAction() != string(kinds.ActRun) || got.GetState() != v1.ProofRecord_OUTCOME_PENDING ||
		got.GetReason() == "" ||
		got.GetObligationId() != "ob" {
		t.Fatalf("expected a mandatory measurement with no credit, got %v", got)
	}
	for label, edit := range map[string]func(*pendingSelection){
		"prior":        func(p *pendingSelection) { p.member.Prior = []proof.RecordedObservation{{}} },
		"producer":     func(p *pendingSelection) { p.member.producer.Stage = "task" },
		"excluded":     func(p *pendingSelection) { p.excluded = true },
		"reassessment": func(p *pendingSelection) { p.focused = true },
		"unresolved":   func(p *pendingSelection) { p.member.Set.Inputs.Unknowns = []string{"unknown toolchain"} },
		"saved":        func(p *pendingSelection) { p.saved = true },
	} {
		edited := pending
		edit(&edited)
		if edited.onlyExecution(in) != nil {
			t.Errorf("took choice from model for %s", label)
		}
	}
	in.Members = append(in.Members, cleanSharedMember("second", "other", p, m.Set.Inputs.Actual, false))
	if pending.onlyExecution(in) != nil {
		t.Error("assumed no other sampling choices for sibling")
	}
}
