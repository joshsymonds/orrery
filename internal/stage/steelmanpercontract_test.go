package stage

import (
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestSteelmanPerContractAcceptRefusesUnreadContract checks that a counted discovery counts for the contract its pass
// tested alone: accepting that contract passes, and accepting the other one is refused, naming its missing discovery.
func TestSteelmanPerContractAcceptRefusesUnreadContract(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDA, err)
	}
	returnSteelmanStep(t, fx, reply.GetStep().GetStep(), acceptDiscoveryReturn(t))

	requireAccepted(t, fx, steelmanIDA)
	requireAcceptRefusal(t, fx, steelmanIDB, "contract "+steelmanIDB+" has no counted discovery")
	requireAcceptRefusal(t, fx, steelmanIDB, "design_steelman with contract "+steelmanIDB+" runs its discovery pass")
}

// TestSteelmanPerContractStoredPassCountsForEveryRead checks that a whole-design pass stored before the change, whose
// reads name every contract it held, counts as a discovery for each of them, so neither accept is refused for a missing
// discovery.
func TestSteelmanPerContractStoredPassCountsForEveryRead(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	created := nextLedgerStepTime(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: ledgerDiscovery, kind: store.StepDiscovery, subject: "steelman packet",
		result: acceptDiscoveryReturn(t), reads: []string{steelmanIDA, steelmanIDB}, created: created, ended: created,
	})

	requireAccepted(t, fx, steelmanIDA)
	requireAccepted(t, fx, steelmanIDB)
}

// TestSteelmanPerContractDesignStageListsPasses checks that design_stage's contract_passes holds one entry per contract
// in position order, then per draft in created order, each with the counted discovery and closure steps whose reads
// name it. A blocked pass counts for none, and a whole-design pass counts for each contract and draft its reads name.
func TestSteelmanPerContractDesignStageListsPasses(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	// The drafts are created in the reverse of their id order, so creation order and id order differ.
	const zeta, alpha = "draft-zeta", "draft-alpha"
	for _, draft := range []struct {
		id      string
		created time.Duration
	}{{zeta, time.Minute}, {alpha, 2 * time.Minute}} {
		if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
			ID: draft.id, Design: stageDesign, Repository: "/repo", Title: "Draft " + draft.id,
			Body: "the draft's body", Words: "words", Writer: "conversation-one",
			Created: stageResearchNow().Add(draft.created),
		}); err != nil {
			t.Fatalf("DraftContract %s: %v", draft.id, err)
		}
	}
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-a", kind: store.StepDiscovery, subject: steelmanIDA,
		result: acceptDiscoveryReturn(t), reads: []string{steelmanIDA},
		created: standaloneAt(10), ended: standaloneAt(20),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-whole", kind: store.StepDiscovery, subject: stageDesign,
		result: acceptDiscoveryReturn(t), reads: []string{steelmanIDA, steelmanIDB, zeta, alpha},
		created: standaloneAt(30), ended: standaloneAt(40),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-b", kind: store.StepClosure, subject: steelmanIDB,
		result: ledgerClosureReturn(t, nil, nil), reads: []string{steelmanIDB},
		created: standaloneAt(50), ended: standaloneAt(60),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-blocked-zeta", kind: store.StepDiscovery, subject: zeta,
		result: ledgerReturn(t, map[string]any{
			"status": "blocked", "pass": "discovery", "verdict": "BLOCKED",
			"evidence_and_coverage": "the draft has no checks",
		}),
		reads: []string{zeta}, created: standaloneAt(70), ended: standaloneAt(80),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-alpha", kind: store.StepDiscovery, subject: alpha,
		result: acceptDiscoveryReturn(t), reads: []string{alpha},
		created: standaloneAt(90), ended: standaloneAt(100),
	})

	want := []struct {
		contract              string
		discoveries, closures []string
	}{
		{steelmanIDA, []string{"step-discovery-a", "step-whole"}, nil},
		{steelmanIDB, []string{"step-whole"}, []string{"step-closure-b"}},
		{zeta, []string{"step-whole"}, nil},
		{alpha, []string{"step-whole", "step-discovery-alpha"}, nil},
	}
	got := ledgerStage(t, fx).GetContractPasses()
	if len(got) != len(want) {
		t.Fatalf("contract_passes = %v, want %d entries", got, len(want))
	}
	for i, entry := range want {
		if got[i].GetContract() != entry.contract || !slices.Equal(got[i].GetDiscoveries(), entry.discoveries) ||
			!slices.Equal(got[i].GetClosures(), entry.closures) {
			t.Fatalf("contract_passes[%d] = %v, want contract %s with discoveries %v and closures %v",
				i, got[i], entry.contract, entry.discoveries, entry.closures)
		}
	}
}

// TestSteelmanPerContractElementItemBlocksAccept checks that a finding of a pass on contract A that names a contract
// element the design does not hold, R1, names A: it blocks A's accept, and A's closure shows it in the frozen ledger.
func TestSteelmanPerContractElementItemBlocksAccept(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDA, err)
	}
	returnSteelmanStep(t, fx, reply.GetStep().GetStep(), acceptDiscoveryReturn(t, ledgerFinding("S1", "R1")))

	requireAcceptRefusal(t, fx, steelmanIDA,
		"item S1 is open and names contract "+steelmanIDA+"; design_dispose stores its disposition")
	closure, err := steelmanPass(t, fx, stageDesign,
		&v1.SteelmanRequest{Contract: steelmanIDA, Delta: "the revision"})
	if err != nil {
		t.Fatalf("Steelman closure on %s: %v", steelmanIDA, err)
	}
	if closure.GetStep().GetKind() != store.StepClosure {
		t.Fatalf("step = %v, want a closure pass on %s", closure.GetStep(), steelmanIDA)
	}
	prompt := fx.starter.starts[len(fx.starter.starts)-1].Prompt
	if !strings.Contains(prompt, "| S1 | "+steelmanIDA+" |") {
		t.Fatalf("closure prompt on %s does not show item S1 naming it in its frozen ledger:\n%s", steelmanIDA, prompt)
	}
}
