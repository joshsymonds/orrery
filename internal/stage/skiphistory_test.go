package stage

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestSteelmanNoBudgetSkippedDesignReadsNotFrozen checks that a closure skip, now a closure skipped line of the design's
// log, does not freeze a design. A design with a counted discovery and such a line reads as not frozen, its log still
// shows the line, and a closure pass that then runs freezes the items of the discovery.
func TestSteelmanNoBudgetSkippedDesignReadsNotFrozen(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
	if err := fx.store.AppendDesignLog(t.Context(), store.DesignLogLine{
		Design: stageDesign, At: stageResearchNow().Unix(), Maker: store.LogMakerOwner, Session: "conversation-one",
		What: "closure skipped", IDs: []string{}, Words: "The design is settled.",
	}); err != nil {
		t.Fatalf("AppendDesignLog: %v", err)
	}
	skipped := &v1.StageLogLine{
		Seq: 1, At: stageResearchNow().Unix(), Maker: &v1.StageMaker{Kind: store.LogMakerOwner},
		Session: "conversation-one", What: "closure skipped", Words: "The design is settled.",
	}

	stage := ledgerStage(t, fx)
	if stage.GetFrozen() {
		t.Fatal("design with a closure skipped line reads as frozen, want not frozen until a closure pass runs")
	}
	requireFrozen(t, stage, false, false, false, false)
	if log := stage.GetLog(); len(log) != 1 || !proto.Equal(log[0], skipped) {
		t.Fatalf("log = %v, want the closure skipped line %v", log, skipped)
	}

	seedLedgerStep(t, fx, ledgerClosure, store.StepClosure, ledgerClosureReturn(t, nil, nil))
	stage = ledgerStage(t, fx)
	if !stage.GetFrozen() {
		t.Fatal("ledger is not frozen once a closure pass runs after the skipped line")
	}
	requireFrozen(t, stage, true, true, true, true)
	if log := stage.GetLog(); len(log) != 1 || !proto.Equal(log[0], skipped) {
		t.Fatalf("log after the closure pass = %v, want the closure skipped line %v", log, skipped)
	}
}
