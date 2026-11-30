package contracttext

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// boolOf returns a pointer to b, the survival a premise records when the contract says it.
func boolOf(b bool) *bool { return &b }

// TestContractRowsTypedRenderWritesVerbAndSurvival checks that the failures table writes a failure's verb ahead of its
// response, and that the premises table writes whether what the owner asked for survives each premise being wrong.
func TestContractRowsTypedRenderWritesVerbAndSurvival(t *testing.T) {
	t.Parallel()
	contract := sampleContract()
	contract.Failures[0].Verb = "reduce"
	contract.Failures[0].Response = "Round-trip every field."
	contract.Premises = []*v1.EpicPremise{
		{
			Id:       "P1",
			Text:     "the contract describes the stage",
			IfWrong:  "the rules are rewritten",
			Survives: boolOf(true),
		},
		{Id: "P2", Text: "members have a device", IfWrong: "the rules are rewritten", Survives: boolOf(false)},
	}
	got := Render(contract, sampleDecisions())
	for _, want := range []string{
		"| F1 A contract was accepted early | serious | reduce: Round-trip every field. |",
		"| P1 the contract describes the stage | survives: the rules are rewritten |",
		"| P2 members have a device | cannot survive: the rules are rewritten |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Render has no row %q", want)
		}
	}
}

// TestContractRowsTypedRenderLeavesUnsetVerbAndSurvivalAsBefore checks that a failure with no verb and a premise with
// no survival render exactly as they did before either field existed.
func TestContractRowsTypedRenderLeavesUnsetVerbAndSurvivalAsBefore(t *testing.T) {
	t.Parallel()
	got := Render(sampleContract(), sampleDecisions())
	for _, want := range []string{
		"| F1 A contract was accepted early | serious | prevent: R5 |",
		"| P1 the contract describes the stage | the rules are rewritten |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Render has no row %q", want)
		}
	}
	if strings.Contains(got, "survives:") || strings.Contains(got, "cannot survive:") {
		t.Errorf("Render writes a survival for a premise that records none")
	}
}
