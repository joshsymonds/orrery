package stage

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// passLaterDiscovery is a discovery step the pass tests seed after the steps they start from.
const passLaterDiscovery = "step-discovery-later"

// passDiscoveryReturn returns a counted discovery return with the findings given, each made by ledgerFinding.
func passDiscoveryReturn(t *testing.T, findings ...map[string]string) string {
	t.Helper()
	return ledgerReturn(t, map[string]any{
		"status": "done", "pass": "discovery", "verdict": "REVISE",
		"strongest_case": "the draft holds", "strongest_alternative": "a queue",
		"findings": findings, "evidence_and_coverage": "read the repository",
	})
}

// requireFrozen fails the test unless the ledger of stage holds one item for each of frozen, in ledger order, and each
// item's frozen flag is the one given for it.
func requireFrozen(t *testing.T, stage *v1.DesignStage, frozen ...bool) {
	t.Helper()
	items := stage.GetLedger()
	if len(items) != len(frozen) {
		t.Fatalf("ledger holds %d items, want %d", len(items), len(frozen))
	}
	for i, item := range items {
		if item.GetFrozen() != frozen[i] {
			t.Fatalf("ledger item %s frozen = %v, want %v", item.GetId(), item.GetFrozen(), frozen[i])
		}
	}
}

// ledgerItemOf returns the item of the ledger of stage with id, and fails the test when the ledger holds none.
func ledgerItemOf(t *testing.T, stage *v1.DesignStage, id string) *v1.StageLedgerItem {
	t.Helper()
	for _, item := range stage.GetLedger() {
		if item.GetId() == id {
			return item
		}
	}
	t.Fatalf("ledger holds no item %s", id)
	return nil
}

// ledgerIDsOf returns the ids of the items of the ledger of stage, in ledger order.
func ledgerIDsOf(stage *v1.DesignStage) []string {
	ids := make([]string, 0, len(stage.GetLedger()))
	for _, item := range stage.GetLedger() {
		ids = append(ids, item.GetId())
	}
	return ids
}

// TestLedgerSteelmanNoBudget checks that the ledger reads every counted steelman pass of a design in step order, with
// ids unique across passes, and that an item freezes only once a later closure step starts.
func TestLedgerSteelmanNoBudget(t *testing.T) {
	t.Parallel()
	t.Run("ids_unique_across_passes", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, "step-discovery-1", store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S1", "R1"), ledgerFinding("S2", "R2")))
		seedLedgerStep(t, fx, "step-closure-1", store.StepClosure, ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the first concern"}}))
		seedLedgerStep(t, fx, "step-discovery-2", store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S1", "R1"), ledgerFinding("S2", "R2")))
		seedLedgerStep(t, fx, "step-closure-2", store.StepClosure, ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the second concern"}}))

		stage := ledgerStage(t, fx)
		want := []string{"S1", "S2", "C1", "discovery-2.S1", "discovery-2.S2", "closure-2.C1"}
		if got := ledgerIDsOf(stage); !reflect.DeepEqual(got, want) {
			t.Fatalf("ledger ids = %v, want %v", got, want)
		}
		if impact := ledgerItemOf(t, stage, "closure-2.C1").GetImpact(); impact != "the second concern" {
			t.Fatalf("ledger item closure-2.C1 impact = %q, want the second closure's concern", impact)
		}
	})

	t.Run("bare_ids_keep_dispositions_stored_before_the_change", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		// The disposition of S1 is stored under its bare id, as a design stored before the change holds it.
		if err := fx.store.AddDesignDisposition(t.Context(), store.DesignDisposition{
			Design: stageDesign, Item: "S1", Disposition: store.DispositionAdopted,
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: stageResearchNow(),
		}); err != nil {
			t.Fatalf("AddDesignDisposition: %v", err)
		}
		seedLedgerStep(t, fx, ledgerClosure, store.StepClosure, ledgerClosureReturn(t,
			[]map[string]string{ledgerEntry("S1", "satisfied", "R1 states the limit")}, nil))
		seedLedgerStep(t, fx, passLaterDiscovery, store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S1", "R1")))

		stage := ledgerStage(t, fx)
		s1 := ledgerItemOf(t, stage, "S1")
		if s1.GetDisposition() != store.DispositionAdopted || len(s1.GetDispositions()) != 1 ||
			s1.GetClosureWord() != "satisfied" || s1.GetClosureNote() != "R1 states the limit" {
			t.Fatalf("ledger item S1 = %v, want the stored adopted disposition and closure's satisfied word", s1)
		}
		later := ledgerItemOf(t, stage, "discovery-2.S1")
		if later.GetDisposition() != store.DispositionOpen || later.GetClosureWord() != "" {
			t.Fatalf("ledger item discovery-2.S1 = %v, want open and no closure word", later)
		}
	})

	t.Run("an_item_freezes_only_when_a_later_closure_starts", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		requireFrozen(t, ledgerStage(t, fx), false, false, false, false)

		startLedgerClosure(t, fx, ledgerClosure)
		requireFrozen(t, ledgerStage(t, fx), true, true, true, true)

		seedLedgerStep(t, fx, passLaterDiscovery, store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S5", "R3")))
		requireFrozen(t, ledgerStage(t, fx), true, true, true, true, false)

		startLedgerClosure(t, fx, ledgerLaterClosure)
		requireFrozen(t, ledgerStage(t, fx), true, true, true, true, true)
	})

	t.Run("a_later_item_takes_before_closure_dispositions", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		seedLedgerStep(t, fx, ledgerClosure, store.StepClosure, ledgerClosureReturn(t,
			[]map[string]string{ledgerEntry("S1", "satisfied", "R1 states the limit")}, nil))
		seedLedgerStep(t, fx, passLaterDiscovery, store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S5", "R3")))

		got, err := disposeLedger(t, fx, "", &v1.DisposeRequest{
			Item: "discovery-2.S5", Disposition: store.DispositionRejected, Reason: "outside the owner's words",
			Maker: ownerServe(),
		})
		if err != nil {
			t.Fatalf("Dispose discovery-2.S5 rejected: %v", err)
		}
		if got.GetDisposition() != store.DispositionRejected {
			t.Fatalf("item discovery-2.S5 = %v, want rejected", got)
		}
		_, err = disposeLedger(t, fx, "", &v1.DisposeRequest{
			Item: "S1", Disposition: store.DispositionAdopted, Maker: ownerServe(),
		})
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "refused after closure")
	})

	t.Run("design_frozen_only_while_every_item_is_frozen", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		if ledgerStage(t, fx).GetFrozen() {
			t.Fatal("ledger is frozen before any closure step")
		}

		seedLedgerStep(t, fx, ledgerClosure, store.StepClosure, ledgerClosureReturn(t, nil, nil))
		if !ledgerStage(t, fx).GetFrozen() {
			t.Fatal("ledger is not frozen once a closure judges every item")
		}

		seedLedgerStep(t, fx, passLaterDiscovery, store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S5", "R3")))
		if ledgerStage(t, fx).GetFrozen() {
			t.Fatal("ledger is frozen while discovery-2.S5, which no closure has judged, is open")
		}

		seedLedgerStep(t, fx, ledgerLaterClosure, store.StepClosure, ledgerClosureReturn(t, nil, nil))
		if !ledgerStage(t, fx).GetFrozen() {
			t.Fatal("ledger is not frozen once a later closure judges every item")
		}
	})

	t.Run("newest_closure_word_wins", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		seedLedgerStep(t, fx, ledgerClosure, store.StepClosure, ledgerClosureReturn(t, []map[string]string{
			ledgerEntry("S1", "not_satisfied", "first note"),
			// discovery-2.S1 is not an item the first closure's frozen ledger showed, so the word attaches to nothing.
			ledgerEntry("discovery-2.S1", "satisfied", "named before the item exists"),
		}, nil))
		seedLedgerStep(t, fx, passLaterDiscovery, store.StepDiscovery, passDiscoveryReturn(t,
			ledgerFinding("S1", "R1")))
		seedLedgerStep(t, fx, ledgerLaterClosure, store.StepClosure, ledgerClosureReturn(t, []map[string]string{
			ledgerEntry("S1", "satisfied", "second note"),
		}, nil))

		stage := ledgerStage(t, fx)
		s1 := ledgerItemOf(t, stage, "S1")
		if s1.GetClosureWord() != "satisfied" || s1.GetClosureNote() != "second note" {
			t.Fatalf("ledger item S1 word %q note %q, want the newest closure's satisfied and second note",
				s1.GetClosureWord(), s1.GetClosureNote())
		}
		later := ledgerItemOf(t, stage, "discovery-2.S1")
		if later.GetClosureWord() != "" || later.GetClosureNote() != "" {
			t.Fatalf("ledger item discovery-2.S1 word %q note %q, want none",
				later.GetClosureWord(), later.GetClosureNote())
		}
	})

	t.Run("a_stored_skip_alone_does_not_freeze", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		if err := fx.store.RecordClosureSkip(t.Context(), store.ClosureSkip{
			Design: stageDesign, Reason: "the owner accepts the draft as it stands",
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: stageResearchNow(),
		}); err != nil {
			t.Fatalf("RecordClosureSkip: %v", err)
		}

		stage := ledgerStage(t, fx)
		if !stage.GetClosureSkipped() {
			t.Fatal("closure is not recorded skipped")
		}
		if stage.GetFrozen() {
			t.Fatal("ledger is frozen by a stored closure skip")
		}
		requireFrozen(t, stage, false, false, false, false)

		got, err := disposeLedger(t, fx, "", &v1.DisposeRequest{
			Item: "S1", Disposition: store.DispositionAdopted, Maker: ownerServe(),
		})
		if err != nil {
			t.Fatalf("Dispose S1 adopted after a stored skip: %v", err)
		}
		if got.GetDisposition() != store.DispositionAdopted {
			t.Fatalf("item S1 = %v, want adopted", got)
		}
	})
}
