package stage

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// standaloneBriefLimit is the length a steelman prompt on one contract of a twelve-contract design stays under.
const standaloneBriefLimit = 64 << 10

// standaloneWholeBytes is the length the tested contract of that design renders to, about 30 KB.
const standaloneWholeBytes = 30_000

// longSteelmanContract returns contract n of the twelve the packet test proposes: its id, its title, and an intent of
// about 30 KB whose first sentence names it.
func longSteelmanContract(n int) *v1.EpicContract {
	contract := steelmanFixtureContract(fmt.Sprintf("contract-%02d", n), fmt.Sprintf("Contract %02d", n))
	contract.Intent = fmt.Sprintf("Contract %02d states its intent in one sentence. %s", n,
		strings.Repeat("Its intent restates the owner's words at length. ", 600))
	return contract
}

// returnStandaloneStep stores result as the kept return of step and ends it done at at, so the ledger reads the pass as
// having ended then.
func returnStandaloneStep(t *testing.T, fx stageResearchFixture, step, result string, at time.Time) {
	t.Helper()
	if err := fx.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepReturn{ID: step, Result: result},
		store.StepEnd{ID: step, End: "done", Status: "done", Reason: "returned"},
	}, at); err != nil {
		t.Fatalf("ApplyEngine return of %s: %v", step, err)
	}
}

// standaloneStepRow returns the design step row of step on stageDesign, failing t when there is none.
func standaloneStepRow(t *testing.T, fx stageResearchFixture, step string) store.DesignStep {
	t.Helper()
	rows, err := fx.store.DesignSteps(t.Context(), stageDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	for _, row := range rows {
		if row.Step == step {
			return row
		}
	}
	t.Fatalf("design %s has no step %s", stageDesign, step)
	return store.DesignStep{}
}

// TestSteelmanStandalonePacketHoldsContractWholeSiblingsInBrief checks that a discovery on one contract of a design of
// twelve holds that contract whole, each other contract as its brief line, the edges of the order that name it and the
// line that prints the others, and that the prompt stays under 64 KiB.
func TestSteelmanStandalonePacketHoldsContractWholeSiblingsInBrief(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	const count = 12
	for n := 1; n <= count; n++ {
		proposeSteelmanContract(t, fx, longSteelmanContract(n))
	}
	for _, edge := range []struct{ contract, after, reason string }{
		{"contract-05", "contract-02", "five waits on two"},
		{"contract-07", "contract-05", "seven waits on five"},
		{"contract-09", "contract-10", "nine waits on ten"},
	} {
		if err := fx.store.AddDesignEdge(t.Context(), stageDesign, edge.contract, edge.after, edge.reason,
			stageResearchNow()); err != nil {
			t.Fatalf("AddDesignEdge %s: %v", edge.contract, err)
		}
	}

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: "contract-05"}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	prompt := fx.starter.starts[0].Prompt

	whole := contracttext.Render(longSteelmanContract(5), nil)
	if len(whole) < standaloneWholeBytes {
		t.Fatalf("the tested contract renders to %d bytes, want about %d", len(whole), standaloneWholeBytes)
	}
	if !strings.Contains(prompt, whole) {
		t.Errorf("the prompt does not hold contract-05 whole")
	}
	for n := 1; n <= count; n++ {
		if n == 5 {
			continue
		}
		line := fmt.Sprintf(
			"- contract-%02d (Contract %02d, proposed): Contract %02d states its intent in one sentence.\n",
			n, n, n,
		)
		if !strings.Contains(prompt, line) {
			t.Errorf("the prompt lacks the brief line %q", line)
		}
	}
	if strings.Contains(prompt, "- contract-05 (") {
		t.Errorf("the prompt gives contract-05 a brief line of its own, when it holds it whole")
	}
	for _, edge := range []string{
		"- contract-07 starts after contract-05: seven waits on five\n",
		"- contract-05 starts after contract-02: five waits on two\n",
	} {
		if !strings.Contains(prompt, edge) {
			t.Errorf("the prompt lacks the order edge %q", edge)
		}
	}
	if strings.Contains(prompt, "contract-09 starts after") {
		t.Errorf(
			"the prompt gives the order edge of contract-09, which names neither the tested contract nor its after",
		)
	}
	const command = "Print any of them whole at its newest version with `orrery contract get <id> --newest`."
	if !strings.Contains(prompt, command) {
		t.Errorf("the prompt lacks the line that prints the others: %q", command)
	}
	if len(prompt) >= standaloneBriefLimit {
		t.Errorf("the prompt is %d bytes, want under %d", len(prompt), standaloneBriefLimit)
	}
}

// TestSteelmanStandaloneDiscoveryPerContract checks that the first pass on a contract whose sibling has a counted
// discovery is a discovery of its own, and that a later pass on the first contract is still a closure.
func TestSteelmanStandaloneDiscoveryPerContract(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	first, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDA, err)
	}
	returnSteelmanStep(t, fx, first.GetStep().GetStep(), ledgerDiscoveryReturn(t))

	second, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDB})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDB, err)
	}
	if second.GetStep().GetKind() != store.StepDiscovery {
		t.Fatalf("step on %s = %v, want a discovery, since none of its reads counted", steelmanIDB, second.GetStep())
	}
	if !strings.HasPrefix(fx.starter.starts[1].Prompt, steelmanContract+discoveryContract+discoveryOpening) {
		t.Fatalf("the start on %s does not open as a discovery pass", steelmanIDB)
	}

	again, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA, Delta: "a delta"})
	if err != nil {
		t.Fatalf("Steelman closure on %s: %v", steelmanIDA, err)
	}
	if again.GetStep().GetKind() != store.StepClosure {
		t.Fatalf("step on %s = %v, want the closure, since its discovery counted", steelmanIDA, again.GetStep())
	}
}

// TestSteelmanStandaloneRunningRefusalPerContract checks that a pass on one contract starts while a pass on another
// runs, and that a second pass on the running contract is refused, naming it and design_stage.
func TestSteelmanStandaloneRunningRefusalPerContract(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA}); err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDA, err)
	}
	onB, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDB})
	if err != nil {
		t.Fatalf("Steelman on %s while %s runs: %v", steelmanIDB, steelmanIDA, err)
	}
	if onB.GetStep().GetKind() != store.StepDiscovery {
		t.Fatalf("step on %s = %v, want a discovery", steelmanIDB, onB.GetStep())
	}

	_, err = steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA, Delta: "a delta"})
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "another pass of the design is still running on "+
		steelmanIDA)
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "design_stage shows it")
	if len(fx.starter.starts) != 2 {
		t.Fatalf("starts = %d, want the two passes that started and none refused", len(fx.starter.starts))
	}
}

// TestSteelmanStandaloneClosureLedgerOfItsContract checks that a closure on a contract freezes and shows only the
// ledger's items that name it or none: a whole-design discovery finds an item of each contract and one that names none,
// and the closure on each contract shows its own item and the item that names none, never the sibling's.
func TestSteelmanStandaloneClosureLedgerOfItsContract(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))
	seedStandalonePass(t, fx, standalonePass{
		step: "step-whole", kind: store.StepDiscovery, subject: stageDesign,
		result: passDiscoveryReturn(t,
			ledgerFinding("S1", steelmanIDA), ledgerFinding("S2", steelmanIDB), ledgerFinding("S3", "")),
		reads:   []string{steelmanIDA, steelmanIDB},
		created: standaloneAt(-30), ended: standaloneAt(-20),
	})

	for _, contract := range []struct{ id, shown, hidden string }{
		{steelmanIDA, "| S1 | " + steelmanIDA + " | impact of S1 | open |  |  |\n", "| S2 |"},
		{steelmanIDB, "| S2 | " + steelmanIDB + " | impact of S2 | open |  |  |\n", "| S1 |"},
	} {
		reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{
			Contract: contract.id, Delta: "R1 now names the queue.",
		})
		if err != nil {
			t.Fatalf("Steelman closure on %s: %v", contract.id, err)
		}
		if reply.GetStep().GetKind() != store.StepClosure {
			t.Fatalf("step on %s = %v, want a closure", contract.id, reply.GetStep())
		}
		prompt := fx.starter.starts[len(fx.starter.starts)-1].Prompt
		if !strings.Contains(prompt, contract.shown) {
			t.Errorf("the closure on %s lacks its item's row %q:\n%s", contract.id, contract.shown, prompt)
		}
		if !strings.Contains(prompt, "| S3 |  | impact of S3 | open |  |  |\n") {
			t.Errorf("the closure on %s lacks the row of the item that names no contract", contract.id)
		}
		if strings.Contains(prompt, contract.hidden) {
			t.Errorf("the closure on %s holds the sibling's row %q:\n%s", contract.id, contract.hidden, prompt)
		}
	}
}

// TestSteelmanStandaloneIDsKeptAcrossConcurrentReturns checks that a pass on B that starts after a pass on A and returns
// first keeps the bare ids its findings had when it returned, and that A's pass, returning later, takes the next
// ordinal. A disposition of B's S1 stays on B's item, and A's S1, now discovery-2.S1, stays open.
func TestSteelmanStandaloneIDsKeptAcrossConcurrentReturns(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	onA, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDA, err)
	}
	onB, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDB})
	if err != nil {
		t.Fatalf("Steelman on %s: %v", steelmanIDB, err)
	}
	returnStandaloneStep(t, fx, onB.GetStep().GetStep(),
		passDiscoveryReturn(t, ledgerFinding("S1", steelmanIDB)), standaloneAt(10))
	if got := ledgerIDsOf(ledgerStage(t, fx)); !reflect.DeepEqual(got, []string{"S1"}) {
		t.Fatalf("ledger ids after B returned = %v, want [S1]", got)
	}

	returnStandaloneStep(t, fx, onA.GetStep().GetStep(),
		passDiscoveryReturn(t, ledgerFinding("S1", steelmanIDA)), standaloneAt(20))
	stage := ledgerStage(t, fx)
	if got, want := ledgerIDsOf(stage), []string{"S1", "discovery-2.S1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ledger ids after A returned = %v, want %v, in return order", got, want)
	}
	if contract := ledgerItemOf(t, stage, "S1").GetContract(); contract != steelmanIDB {
		t.Fatalf("ledger item S1 contract = %q, want %q, the pass that returned first", contract, steelmanIDB)
	}

	if _, err = disposeLedger(t, fx, "", &v1.DisposeRequest{
		Item: "S1", Disposition: store.DispositionAdopted, Maker: ownerServe(),
	}); err != nil {
		t.Fatalf("Dispose S1: %v", err)
	}
	stage = ledgerStage(t, fx)
	if item := ledgerItemOf(t, stage, "S1"); item.GetDisposition() != store.DispositionAdopted ||
		item.GetContract() != steelmanIDB {
		t.Fatalf("ledger item S1 = %v, want adopted on %s", item, steelmanIDB)
	}
	if item := ledgerItemOf(t, stage, "discovery-2.S1"); item.GetDisposition() != store.DispositionOpen ||
		item.GetContract() != steelmanIDA {
		t.Fatalf("ledger item discovery-2.S1 = %v, want open on %s", item, steelmanIDA)
	}
}

// TestSteelmanStandaloneClosureLeavesSiblingItemsOpen checks that a closure on A freezes and words only A's item, and
// leaves B's item undisposed, unfrozen and without a word, though the closure's ledger entries name it.
func TestSteelmanStandaloneClosureLeavesSiblingItemsOpen(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	discovery, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: steelmanIDA})
	if err != nil {
		t.Fatalf("Steelman discovery on %s: %v", steelmanIDA, err)
	}
	returnSteelmanStep(t, fx, discovery.GetStep().GetStep(), passDiscoveryReturn(t,
		ledgerFinding("S1", steelmanIDA), ledgerFinding("S2", steelmanIDB)))

	closure, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{
		Contract: steelmanIDA, Delta: "R1 now names the queue.",
	})
	if err != nil {
		t.Fatalf("Steelman closure on %s: %v", steelmanIDA, err)
	}
	returnSteelmanStep(t, fx, closure.GetStep().GetStep(), ledgerClosureReturn(t, []map[string]string{
		ledgerEntry("S1", "satisfied", "the limit holds for A"),
		ledgerEntry("S2", "not_satisfied", "B is unchanged"),
	}, nil))

	stage := ledgerStage(t, fx)
	s1, s2 := ledgerItemOf(t, stage, "S1"), ledgerItemOf(t, stage, "S2")
	if !s1.GetFrozen() || s1.GetClosureWord() != "satisfied" {
		t.Fatalf("ledger item S1 frozen %v word %q, want frozen with the word of the closure on %s",
			s1.GetFrozen(), s1.GetClosureWord(), steelmanIDA)
	}
	if s2.GetFrozen() || s2.GetClosureWord() != "" || s2.GetDisposition() != store.DispositionOpen {
		t.Fatalf("ledger item S2 frozen %v word %q disposition %q, want unfrozen, with no word, and open",
			s2.GetFrozen(), s2.GetClosureWord(), s2.GetDisposition())
	}
	if stage.GetFrozen() {
		t.Fatal("ledger is frozen while the item of B is unfrozen, want unfrozen")
	}
}

// TestSteelmanStandaloneDesignOfOneNeedsNoContract checks that a design of one contract or draft takes a pass with no
// contract named: the pass is on that contract, its step's subject and its read name it, and a request naming any other
// id is refused.
func TestSteelmanStandaloneDesignOfOneNeedsNoContract(t *testing.T) {
	t.Parallel()
	t.Run("contract", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
		reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
		if err != nil {
			t.Fatalf("Steelman on a design of one: %v", err)
		}
		requireOneStep(t, fx, reply.GetStep().GetStep(), steelmanIDA, 1)
	})
	t.Run("draft", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		draft := steelmanFixtureContract("draft-zeta", "Zeta draft")
		if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
			ID: draft.GetId(), Design: stageDesign, Repository: "/repo", Title: draft.GetTitle(),
			Body: steelmanBody(t, draft), Words: "words", Writer: "conversation-one", Created: stageResearchNow(),
		}); err != nil {
			t.Fatalf("DraftContract: %v", err)
		}
		reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
		if err != nil {
			t.Fatalf("Steelman on a design of one draft: %v", err)
		}
		requireOneStep(t, fx, reply.GetStep().GetStep(), draft.GetId(), 0)
	})
	t.Run("other_id_refused", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
		_, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: "contract-z"})
		requireLedgerRefusal(t, err, connect.CodeInvalidArgument, "contract-z is not a contract or draft of design")
		if len(fx.starter.starts) != 0 {
			t.Fatalf("starts = %d, want none for the refused pass", len(fx.starter.starts))
		}
	})
}

// requireOneStep fails t unless step is a discovery on stageDesign whose subject is contract, and whose only read is
// contract at version.
func requireOneStep(t *testing.T, fx stageResearchFixture, step, contract string, version int64) {
	t.Helper()
	row := standaloneStepRow(t, fx, step)
	if row.Kind != store.StepDiscovery || row.Subject != contract {
		t.Fatalf("step %s = kind %q subject %q, want a discovery on %s", step, row.Kind, row.Subject, contract)
	}
	reads, err := fx.store.StepReadsOf(t.Context(), step)
	if err != nil {
		t.Fatalf("StepReadsOf: %v", err)
	}
	want := []store.StepRead{{Step: step, Contract: contract, Version: version}}
	if !reflect.DeepEqual(reads, want) {
		t.Fatalf("reads of step %s = %+v, want %+v", step, reads, want)
	}
}

// TestSteelmanStandaloneDesignOfTwoRefusesWithoutContract checks that a design of two contracts refuses a pass with no
// contract named as an invalid argument, naming both, and starts nothing.
func TestSteelmanStandaloneDesignOfTwoRefusesWithoutContract(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDB, "Contract B"))

	_, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	requireLedgerRefusal(t, err, connect.CodeInvalidArgument, steelmanIDA+", "+steelmanIDB)
	if len(fx.starter.starts) != 0 {
		t.Fatalf("starts = %d, want none for the refused pass", len(fx.starter.starts))
	}
}

// TestSteelmanStandaloneRefusalNamesDraftsToo checks that a refusal of a design's pass names the drafts the design holds
// as well as its contracts, in the order the packet lists them: contracts in position order, then drafts.
func TestSteelmanStandaloneRefusalNamesDraftsToo(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	draft := steelmanFixtureContract("draft-zeta", "Zeta draft")
	if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
		ID: draft.GetId(), Design: stageDesign, Repository: "/repo", Title: draft.GetTitle(),
		Body: steelmanBody(t, draft), Words: "words", Writer: "conversation-one", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("DraftContract: %v", err)
	}

	_, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: "draft-missing"})
	requireLedgerRefusal(t, err, connect.CodeInvalidArgument, steelmanIDA+", draft-zeta")
	if len(fx.starter.starts) != 0 {
		t.Fatalf("starts = %d, want none for the refused pass", len(fx.starter.starts))
	}
}
