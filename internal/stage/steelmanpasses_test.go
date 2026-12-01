package stage

import (
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestSteelmanNoBudgetPasses checks that a design's steelman passes have no budget: each call runs the pass its state
// asks for, a discovery while none counts or when fresh is set and otherwise a closure on its delta, each pass's items
// join the ledger open with the ids the ledger gives them, and a pass is refused only while another pass runs.
func TestSteelmanNoBudgetPasses(t *testing.T) {
	t.Parallel()
	t.Run("discovery_runs_while_none_counts", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))

		// A discovery that returns BLOCKED and one that ends with no return leave no discovery counted, so each call
		// after them is a discovery pass too, a delta or none.
		blocked, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
		if err != nil {
			t.Fatalf("Steelman: %v", err)
		}
		returnSteelmanStep(t, fx, blocked.GetStep().GetStep(), ledgerReturn(t, map[string]any{
			"status": "blocked", "pass": "discovery", "verdict": "BLOCKED", "evidence_and_coverage": "no checks",
		}))
		failed, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "a delta"})
		if err != nil {
			t.Fatalf("Steelman after a BLOCKED discovery: %v", err)
		}
		applyStageSteps(t, fx.store,
			store.StepEnd{ID: failed.GetStep().GetStep(), End: "failed", Status: "failed", Reason: "exited"})
		again, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
		if err != nil {
			t.Fatalf("Steelman after a returnless discovery: %v", err)
		}

		if again.GetStep().GetKind() != store.StepDiscovery {
			t.Fatalf("step = %v, want a discovery step while none counts", again.GetStep())
		}
		if len(fx.starter.starts) != 3 {
			t.Fatalf("starts = %d, want three discovery starts", len(fx.starter.starts))
		}
		for i, start := range fx.starter.starts {
			if !strings.HasPrefix(start.Prompt, steelmanContract+discoveryOpening) {
				t.Fatalf("start %d does not open as a discovery pass:\n%s", i, start.Prompt)
			}
		}
		if ledgerStage(t, fx).GetDiscoveryCounted() {
			t.Fatal("discovery counted after only a BLOCKED and a returnless pass")
		}
	})

	t.Run("a_second_closure_runs_and_its_concerns_join_open", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

		first, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "the first delta"})
		if err != nil {
			t.Fatalf("Steelman first closure: %v", err)
		}
		returnSteelmanStep(t, fx, first.GetStep().GetStep(), ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the first concern"}}))

		second, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "the second delta"})
		if err != nil {
			t.Fatalf("Steelman second closure: %v", err)
		}
		if second.GetStep().GetKind() != store.StepClosure || second.GetStep().GetDelta() != "the second delta" {
			t.Fatalf("step = %v, want a closure step carrying the second delta", second.GetStep())
		}
		returnSteelmanStep(t, fx, second.GetStep().GetStep(), ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the second concern"}}))

		stage := ledgerStage(t, fx)
		want := []string{"S1", "S2", "S3", "S4", "C1", "closure-2.C1"}
		if got := ledgerIDsOf(stage); !reflect.DeepEqual(got, want) {
			t.Fatalf("ledger ids = %v, want %v", got, want)
		}
		// The first closure froze the discovery's items and its own concern is frozen by the second closure; the second
		// closure's concern joined open, since no closure came after it.
		requireFrozen(t, stage, true, true, true, true, true, false)
		later := ledgerItemOf(t, stage, "closure-2.C1")
		if later.GetDisposition() != store.DispositionOpen || later.GetImpact() != "the second concern" {
			t.Fatalf("ledger item closure-2.C1 = %v, want open with the second closure's concern", later)
		}
	})

	t.Run("fresh_runs_a_new_discovery_whose_findings_join_open", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

		fresh, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Fresh: true})
		if err != nil {
			t.Fatalf("Steelman fresh: %v", err)
		}
		if fresh.GetStep().GetKind() != store.StepDiscovery {
			t.Fatalf("step = %v, want a discovery step", fresh.GetStep())
		}
		starts := fx.starter.starts
		if len(starts) != 1 || !strings.HasPrefix(starts[0].Prompt, steelmanContract+discoveryOpening) {
			t.Fatalf("starts = %+v, want one discovery start", starts)
		}
		returnSteelmanStep(t, fx, fresh.GetStep().GetStep(),
			passDiscoveryReturn(t, ledgerFinding("S1", "R1"), ledgerFinding("S5", "R3")))

		stage := ledgerStage(t, fx)
		want := []string{"S1", "S2", "S3", "S4", "discovery-2.S1", "discovery-2.S5"}
		if got := ledgerIDsOf(stage); !reflect.DeepEqual(got, want) {
			t.Fatalf("ledger ids = %v, want %v", got, want)
		}
		requireFrozen(t, stage, false, false, false, false, false, false)
		for _, id := range []string{"discovery-2.S1", "discovery-2.S5"} {
			if item := ledgerItemOf(t, stage, id); item.GetDisposition() != store.DispositionOpen {
				t.Fatalf("ledger item %s = %v, want open", id, item)
			}
		}
	})

	t.Run("earlier_dispositions_are_unchanged_by_later_passes", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
		for _, msg := range []*v1.DisposeRequest{
			{Item: "S1", Disposition: store.DispositionAdopted, Maker: ownerServe()},
			{Item: "S2", Disposition: store.DispositionRejected, Reason: "out of scope", Maker: ownerServe()},
			{Item: "S3", Disposition: store.DispositionDeferred, Boundary: "phase two", Maker: ownerServe()},
		} {
			if _, err := disposeLedger(t, fx, "", msg); err != nil {
				t.Fatalf("Dispose %s: %v", msg.GetItem(), err)
			}
		}
		closure, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "R1 now names the queue."})
		if err != nil {
			t.Fatalf("Steelman closure: %v", err)
		}
		returnSteelmanStep(t, fx, closure.GetStep().GetStep(), ledgerClosureReturn(t, nil,
			[]map[string]string{{"id": "C1", "contract": "P1", "text": "the concern"}}))
		before := ledgerStage(t, fx)

		// The later passes are a fresh discovery and a second closure, which gives no earlier item a word.
		fresh, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Fresh: true})
		if err != nil {
			t.Fatalf("Steelman fresh: %v", err)
		}
		returnSteelmanStep(t, fx, fresh.GetStep().GetStep(), passDiscoveryReturn(t, ledgerFinding("S1", "R1")))
		again, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "a later delta"})
		if err != nil {
			t.Fatalf("Steelman second closure: %v", err)
		}
		returnSteelmanStep(t, fx, again.GetStep().GetStep(), ledgerClosureReturn(t, nil, nil))
		after := ledgerStage(t, fx)

		// Each earlier item keeps every field it had, except that the later closure freezes the concern C1.
		unfrozen := func(item *v1.StageLedgerItem) *v1.StageLedgerItem {
			copied, ok := proto.Clone(item).(*v1.StageLedgerItem)
			if !ok {
				t.Fatalf("clone of ledger item %v is not a ledger item", item)
			}
			copied.Frozen = false
			return copied
		}
		for _, id := range []string{"S1", "S2", "S3", "S4", "C1"} {
			got, want := ledgerItemOf(t, after, id), ledgerItemOf(t, before, id)
			if !proto.Equal(unfrozen(got), unfrozen(want)) {
				t.Fatalf("item %s after the later passes = %v, want %v", id, got, want)
			}
			if !got.GetFrozen() {
				t.Fatalf("item %s is not frozen after the later closure", id)
			}
		}
	})

	t.Run("refused_only_while_a_pass_is_running", func(t *testing.T) {
		t.Parallel()
		fx := newStageSteelmanFixture(t)
		proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))

		running, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
		if err != nil {
			t.Fatalf("Steelman: %v", err)
		}
		// While the discovery runs, every request is refused, a fresh discovery and a closure alike.
		for _, msg := range []*v1.SteelmanRequest{{}, {Fresh: true}, {Delta: "a delta"}} {
			_, err = steelmanPass(t, fx, stageDesign, msg)
			requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
				"another pass of the design is still running")
			requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "design_stage shows it")
		}
		if len(fx.starter.starts) != 1 {
			t.Fatalf("starts = %d, want none while the discovery runs", len(fx.starter.starts))
		}

		returnSteelmanStep(t, fx, running.GetStep().GetStep(), ledgerDiscoveryReturn(t))
		closure, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "a delta"})
		if err != nil {
			t.Fatalf("Steelman once the discovery returned: %v", err)
		}
		if closure.GetStep().GetKind() != store.StepClosure {
			t.Fatalf("step = %v, want the closure", closure.GetStep())
		}
		_, err = steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "another delta"})
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "another pass of the design is still running")

		// A closure that ends with no return is no longer running, so the next pass is not refused.
		applyStageSteps(t, fx.store,
			store.StepEnd{ID: closure.GetStep().GetStep(), End: "failed", Status: "failed", Reason: "exited"})
		if _, err = steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Delta: "another delta"}); err != nil {
			t.Fatalf("Steelman once the closure ended: %v", err)
		}
		if len(fx.starter.starts) != 3 {
			t.Fatalf("starts = %d, want the discovery, the closure and the closure after it", len(fx.starter.starts))
		}
	})
}
