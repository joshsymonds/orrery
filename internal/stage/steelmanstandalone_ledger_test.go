package stage

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// The drafts of stageDesign the per-contract passes of these tests are on. Each is a draft of the design, so the design
// has two contracts to name.
const (
	standaloneDraftA = "draft-a"
	standaloneDraftB = "draft-b"
)

// standalonePass is a steelman step a test seeds on stageDesign: its id, kind and subject, its kept return, the contracts
// its packet read, and when it was created. It ended at ended, or is still running when ended is zero.
type standalonePass struct {
	step, kind, subject string
	result              string
	reads               []string
	created, ended      time.Time
}

// standaloneAt returns the time sec seconds after the fixture's clock time, which the tests give their steps.
func standaloneAt(sec int) time.Time {
	return stageResearchNow().Add(time.Duration(sec) * time.Second)
}

// seedStandaloneDrafts stores the drafts standaloneDraftA and standaloneDraftB on stageDesign.
func seedStandaloneDrafts(t *testing.T, fx stageResearchFixture) {
	t.Helper()
	for _, id := range []string{standaloneDraftA, standaloneDraftB} {
		if err := fx.store.DraftContract(t.Context(), store.ContractDraft{
			ID: id, Design: stageDesign, Repository: "/repo", Title: "Draft " + id, Body: "the draft's body",
			Words: "words", Writer: "conversation-one", Created: stageResearchNow(),
		}); err != nil {
			t.Fatalf("DraftContract %s: %v", id, err)
		}
	}
}

// seedStandalonePass stores pass as a steelman step of stageDesign: its StepAdd and kept return at its created time, its
// end at its ended time when it has one, its design_steps row created at its created time, and its reads.
func seedStandalonePass(t *testing.T, fx stageResearchFixture, pass standalonePass) {
	t.Helper()
	ctx := t.Context()
	ops := []store.EngineOp{store.StepAdd{
		ID: pass.step, Agent: "steelman-agent", Prompt: "steelman packet", Workspace: "/repo", ReadOnly: true,
		DoneValue: "done",
	}}
	if pass.result != "" {
		ops = append(ops, store.StepReturn{ID: pass.step, Result: pass.result})
	}
	if err := fx.store.ApplyEngine(ctx, ops, pass.created); err != nil {
		t.Fatalf("ApplyEngine start of %s: %v", pass.step, err)
	}
	if !pass.ended.IsZero() {
		if err := fx.store.ApplyEngine(ctx, []store.EngineOp{
			store.StepEnd{ID: pass.step, End: "done", Status: "done", Reason: "returned"},
		}, pass.ended); err != nil {
			t.Fatalf("ApplyEngine end of %s: %v", pass.step, err)
		}
	}
	if err := fx.store.AddDesignStep(ctx, store.DesignStep{
		Step: pass.step, Design: stageDesign, Kind: pass.kind, Subject: pass.subject, Repository: "/repo",
		Revision: "abc1234", Created: pass.created,
	}); err != nil {
		t.Fatalf("AddDesignStep %s: %v", pass.step, err)
	}
	reads := make([]store.StepRead, 0, len(pass.reads))
	for _, contract := range pass.reads {
		reads = append(reads, store.StepRead{Step: pass.step, Contract: contract, Version: 1})
	}
	if err := fx.store.RecordStepReads(ctx, reads); err != nil {
		t.Fatalf("RecordStepReads %s: %v", pass.step, err)
	}
}

// TestSteelmanStandaloneLedgerIDsFollowReturnOrder checks that counted passes are numbered in the order they returned.
// A's pass starts first and returns last, and B's starts after it and returns first, so B's finding keeps the bare id
// and A's gets discovery-2.
func TestSteelmanStandaloneLedgerIDsFollowReturnOrder(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandaloneDrafts(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-a", kind: store.StepDiscovery, subject: standaloneDraftA,
		result:  passDiscoveryReturn(t, ledgerFinding("S1", standaloneDraftA)),
		created: standaloneAt(10), ended: standaloneAt(50),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-b", kind: store.StepDiscovery, subject: standaloneDraftB,
		result:  passDiscoveryReturn(t, ledgerFinding("S1", standaloneDraftB)),
		created: standaloneAt(20), ended: standaloneAt(30),
	})

	stage := ledgerStage(t, fx)
	if got, want := ledgerIDsOf(stage), []string{"S1", "discovery-2.S1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ledger ids = %v, want %v, in return order", got, want)
	}
	if contract := ledgerItemOf(t, stage, "S1").GetContract(); contract != standaloneDraftB {
		t.Fatalf("ledger item S1 contract = %q, want %q, the pass that returned first", contract, standaloneDraftB)
	}
	if contract := ledgerItemOf(t, stage, "discovery-2.S1").GetContract(); contract != standaloneDraftA {
		t.Fatalf("ledger item discovery-2.S1 contract = %q, want %q", contract, standaloneDraftA)
	}
}

// TestSteelmanStandaloneLedgerStoredIDsStay checks that whole-design passes run one after another keep the ids and the
// freezing they had before passes could run concurrently: the first closure freezes the first discovery's items, and
// the second closure freezes the second discovery's items and leaves its own concern open.
func TestSteelmanStandaloneLedgerStoredIDsStay(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-1", kind: store.StepDiscovery, subject: stageDesign,
		result:  passDiscoveryReturn(t, ledgerFinding("S1", "R1"), ledgerFinding("S2", "R2")),
		created: standaloneAt(0), ended: standaloneAt(10),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-1", kind: store.StepClosure, subject: stageDesign,
		result: ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the first concern"}}),
		created: standaloneAt(20), ended: standaloneAt(30),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-2", kind: store.StepDiscovery, subject: stageDesign,
		result:  passDiscoveryReturn(t, ledgerFinding("S1", "R1")),
		created: standaloneAt(40), ended: standaloneAt(50),
	})

	stage := ledgerStage(t, fx)
	if got, want := ledgerIDsOf(stage), []string{"S1", "S2", "C1", "discovery-2.S1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ledger ids = %v, want %v", got, want)
	}
	requireFrozen(t, stage, true, true, false, false)

	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-2", kind: store.StepClosure, subject: stageDesign,
		result: ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the second concern"}}),
		created: standaloneAt(60), ended: standaloneAt(70),
	})
	stage = ledgerStage(t, fx)
	want := []string{"S1", "S2", "C1", "discovery-2.S1", "closure-2.C1"}
	if got := ledgerIDsOf(stage); !reflect.DeepEqual(got, want) {
		t.Fatalf("ledger ids = %v, want %v", got, want)
	}
	requireFrozen(t, stage, true, true, true, true, false)
}

// TestSteelmanStandaloneLedgerClosureFreezesItsContract checks that a closure on draft A freezes and words only the
// items that name A or name no contract. B's item stays undisposed and unfrozen, and so does the design.
func TestSteelmanStandaloneLedgerClosureFreezesItsContract(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandaloneDrafts(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery", kind: store.StepDiscovery, subject: stageDesign,
		result: passDiscoveryReturn(t,
			ledgerFinding("S1", standaloneDraftA), ledgerFinding("S2", standaloneDraftB), ledgerFinding("S3", "")),
		created: standaloneAt(0), ended: standaloneAt(10),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-a", kind: store.StepClosure, subject: standaloneDraftA,
		result: ledgerClosureReturn(t, []map[string]string{
			ledgerEntry("S1", "satisfied", "the limit holds for A"),
			ledgerEntry("S2", "not_satisfied", "B is unchanged"),
		}, nil),
		created: standaloneAt(20), ended: standaloneAt(30),
	})

	stage := ledgerStage(t, fx)
	s1, s2, s3 := ledgerItemOf(t, stage, "S1"), ledgerItemOf(t, stage, "S2"), ledgerItemOf(t, stage, "S3")
	if !s1.GetFrozen() || s1.GetClosureWord() != "satisfied" || s1.GetClosureNote() != "the limit holds for A" {
		t.Fatalf("ledger item S1 frozen %v word %q note %q, want frozen with the satisfied word of closure on A",
			s1.GetFrozen(), s1.GetClosureWord(), s1.GetClosureNote())
	}
	if s2.GetFrozen() || s2.GetClosureWord() != "" {
		t.Fatalf("ledger item S2 frozen %v word %q, want unfrozen with no word for B's item",
			s2.GetFrozen(), s2.GetClosureWord())
	}
	if !s3.GetFrozen() || s3.GetClosureWord() != "" {
		t.Fatalf("ledger item S3 frozen %v word %q, want frozen with no word for an item naming no contract",
			s3.GetFrozen(), s3.GetClosureWord())
	}
	if stage.GetFrozen() {
		t.Fatal("ledger is frozen while B's item S2 is unfrozen")
	}

	steps, err := fx.store.DesignSteps(t.Context(), stageDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	read, err := readLedgerOf(t.Context(), fx.store, stageDesign, steps)
	if err != nil {
		t.Fatalf("readLedgerOf: %v", err)
	}
	shownItems := itemsShownTo(read.items, standaloneDraftA)
	shown := make([]string, 0, len(shownItems))
	for _, item := range shownItems {
		shown = append(shown, item.ID)
	}
	if want := []string{"S1", "S3"}; !reflect.DeepEqual(shown, want) {
		t.Fatalf("items shown to closure on A = %v, want %v", shown, want)
	}
}

// TestSteelmanStandaloneLedgerElementItemNamesPassContract checks that an item of a pass on a contract whose contract
// string is not a contract or draft of the design names the pass's contract, and that its affected rows stay as given.
// An item whose string is a draft of the design keeps it.
func TestSteelmanStandaloneLedgerElementItemNamesPassContract(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandaloneDrafts(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-a", kind: store.StepDiscovery, subject: standaloneDraftA,
		result: ledgerServedReturn(t,
			ledgerServedFinding("S1", "R1"),
			ledgerServedFinding("S2", standaloneDraftB),
			ledgerServedFinding("S3", "R1", ledgerServedRow("R1", "the R1 row")),
		),
		created: standaloneAt(0), ended: standaloneAt(10),
	})

	steps, err := fx.store.DesignSteps(t.Context(), stageDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	read, err := readLedgerOf(t.Context(), fx.store, stageDesign, steps)
	if err != nil {
		t.Fatalf("readLedgerOf: %v", err)
	}
	want := map[string]string{"S1": standaloneDraftA, "S2": standaloneDraftB, "S3": standaloneDraftA}
	if len(read.items) != len(want) {
		t.Fatalf("ledger holds %d items, want %d", len(read.items), len(want))
	}
	for _, item := range read.items {
		if item.Contract != want[item.ID] {
			t.Fatalf("ledger item %s contract = %q, want %q", item.ID, item.Contract, want[item.ID])
		}
	}
	wantAffects := []SteelmanRowRef{{Contract: "R1", Row: "the R1 row"}}
	if affects := read.items[2].Affects; !reflect.DeepEqual(affects, wantAffects) {
		t.Fatalf("ledger item S3 affects = %v, want its row as given", affects)
	}
	if affects := read.items[0].Affects; len(affects) != 0 {
		t.Fatalf("ledger item S1 affects = %v, want none", affects)
	}
}

// TestSteelmanStandaloneLedgerContractPassesCountReads checks that contractPassesOf counts a whole-design pass for every
// contract its packet read, and a pass on one contract only for its own. A blocked pass counts for none, and a running
// step is reported for the contracts its reads name.
func TestSteelmanStandaloneLedgerContractPassesCountReads(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandaloneDrafts(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-whole", kind: store.StepDiscovery, subject: stageDesign,
		result: ledgerDiscoveryReturn(t), reads: []string{standaloneDraftA, standaloneDraftB},
		created: standaloneAt(0), ended: standaloneAt(10),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery-a", kind: store.StepDiscovery, subject: standaloneDraftA,
		result: passDiscoveryReturn(t, ledgerFinding("S1", standaloneDraftA)), reads: []string{standaloneDraftA},
		created: standaloneAt(20), ended: standaloneAt(30),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-b", kind: store.StepClosure, subject: standaloneDraftB,
		reads: []string{standaloneDraftB}, created: standaloneAt(40),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-blocked-a", kind: store.StepDiscovery, subject: standaloneDraftA,
		result: ledgerReturn(t, map[string]any{
			"status": "blocked", "pass": "discovery", "verdict": "BLOCKED",
			"findings":              []map[string]string{ledgerFinding("S2", standaloneDraftA)},
			"evidence_and_coverage": "the repository is missing",
		}),
		reads: []string{standaloneDraftA}, created: standaloneAt(50), ended: standaloneAt(60),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-a", kind: store.StepClosure, subject: standaloneDraftA,
		result: ledgerClosureReturn(t, nil, nil), reads: []string{standaloneDraftA},
		created: standaloneAt(70), ended: standaloneAt(80),
	})

	ctx := t.Context()
	steps, err := fx.store.DesignSteps(ctx, stageDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	gotA, err := contractPassesOf(ctx, fx.store, steps, standaloneDraftA)
	if err != nil {
		t.Fatalf("contractPassesOf %s: %v", standaloneDraftA, err)
	}
	wantA := contractPasses{discovery: []string{"step-whole", "step-discovery-a"}, closure: []string{"step-closure-a"}}
	if !reflect.DeepEqual(gotA, wantA) {
		t.Fatalf("passes on %s = %+v, want %+v", standaloneDraftA, gotA, wantA)
	}
	gotB, err := contractPassesOf(ctx, fx.store, steps, standaloneDraftB)
	if err != nil {
		t.Fatalf("contractPassesOf %s: %v", standaloneDraftB, err)
	}
	wantB := contractPasses{running: true, discovery: []string{"step-whole"}}
	if !reflect.DeepEqual(gotB, wantB) {
		t.Fatalf("passes on %s = %+v, want %+v", standaloneDraftB, gotB, wantB)
	}
}

// TestSteelmanStandaloneLedgerConcurrentPassNotShown checks that a closure does not show an item of a pass that started
// before it, and that ended after it was created: the closure's frozen ledger was written without that item, so the
// closure does not freeze it, though the pass comes before the closure in step order.
func TestSteelmanStandaloneLedgerConcurrentPassNotShown(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedStandaloneDrafts(t, fx)
	seedStandalonePass(t, fx, standalonePass{
		step: "step-discovery", kind: store.StepDiscovery, subject: stageDesign,
		result:  passDiscoveryReturn(t, ledgerFinding("S1", standaloneDraftA)),
		created: standaloneAt(0), ended: standaloneAt(50),
	})
	seedStandalonePass(t, fx, standalonePass{
		step: "step-closure-a", kind: store.StepClosure, subject: standaloneDraftA,
		result: ledgerClosureReturn(t, []map[string]string{
			ledgerEntry("S1", "satisfied", "written before S1 returned"),
		}, nil),
		created: standaloneAt(20), ended: standaloneAt(30),
	})

	stage := ledgerStage(t, fx)
	s1 := ledgerItemOf(t, stage, "S1")
	if s1.GetFrozen() || s1.GetClosureWord() != "" {
		t.Fatalf(
			"ledger item S1 frozen %v word %q, want unfrozen with no word: closure on A started before S1 returned",
			s1.GetFrozen(),
			s1.GetClosureWord(),
		)
	}
}
