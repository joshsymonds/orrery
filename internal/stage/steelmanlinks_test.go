package stage

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// askFor asks the question of the tests on stageDesign, raised for finding, through the service of fx. It returns the
// question Ask replies with, or the error it returns.
func askFor(t *testing.T, fx stageResearchFixture, finding string) (*v1.StageQuestion, error) {
	t.Helper()
	reply, err := fx.service.Ask(t.Context(), connect.NewRequest(&v1.AskRequest{
		Design: stageDesign, Text: questionText, Options: questionOptions(), Recommendation: questionRecommendation,
		Finding: finding,
	}))
	if err != nil {
		return nil, err
	}
	return reply.Msg.GetQuestion(), nil
}

// TestSteelmanLinksStoredAskRaisesQuestionForFinding checks that a question asked for a ledger item stores that item's
// id and serves it on the question Ask replies with and on the stage, while a question asked with no finding has none.
func TestSteelmanLinksStoredAskRaisesQuestionForFinding(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

	raised, err := askFor(t, fx, "S2")
	if err != nil {
		t.Fatalf("Ask for S2: %v", err)
	}
	if got := raised.GetFinding(); got != "S2" {
		t.Fatalf("Ask finding = %q, want S2", got)
	}
	none := askQuestion(t, fx)
	if got := none.GetFinding(); got != "" {
		t.Fatalf("question with no finding has finding %q, want none", got)
	}

	stored := storedQuestions(t, fx)
	if len(stored) != 2 || stored[0].Finding != "S2" || stored[1].Finding != "" {
		t.Fatalf("stored questions = %+v, want the finding S2 then none", stored)
	}
	served := ledgerStage(t, fx).GetQuestions()
	if len(served) != 2 || served[0].GetFinding() != "S2" || served[1].GetFinding() != "" {
		t.Fatalf("served questions = %v, want the finding S2 then none", served)
	}
}

// TestSteelmanLinksStoredAskRefusesFindingNotInLedger checks that a question asked for an id the design's ledger does not
// hold is refused as an invalid argument that names the id and the design, and that nothing is stored.
func TestSteelmanLinksStoredAskRefusesFindingNotInLedger(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

	_, err := askFor(t, fx, "S9")
	requireLedgerRefusal(t, err, connect.CodeInvalidArgument, "finding: S9 is not an item of design "+stageDesign)
	if stored := storedQuestions(t, fx); len(stored) != 0 {
		t.Fatalf("stored questions = %+v, want none after the refusal", stored)
	}
}

// TestSteelmanLinksStoredDisposeStoresRevisionNote checks that each disposition keeps the revision note it is given,
// whatever its disposition, and that a disposition given no note stores none.
func TestSteelmanLinksStoredDisposeStoresRevisionNote(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))

	disposals := []*v1.DisposeRequest{
		{Item: "S1", Disposition: store.DispositionAdopted, Revised: "R1 now names the queue", Maker: ownerServe()},
		{Item: "S2", Disposition: store.DispositionRejected, Reason: "outside the owner's words",
			Revised: "R2 drops the queue", Maker: ownerServe()},
		{Item: "S3", Disposition: store.DispositionDeferred, Boundary: "after the v2 release",
			Revised: "P1 moves the release", Maker: ownerServe()},
		{Item: "S4", Disposition: store.DispositionOpen, Maker: ownerServe()},
	}
	for _, msg := range disposals {
		if _, err := disposeLedger(t, fx, "", msg); err != nil {
			t.Fatalf("Dispose of %s: %v", msg.GetItem(), err)
		}
	}

	stored, err := fx.store.DesignDispositions(t.Context(), stageDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	want := []store.DesignDisposition{
		{Design: stageDesign, Seq: 1, Item: "S1", Disposition: store.DispositionAdopted,
			Revised: "R1 now names the queue", Maker: store.StageMaker{Kind: store.StageMakerOwnerServe},
			At: stageResearchNow()},
		{Design: stageDesign, Seq: 2, Item: "S2", Disposition: store.DispositionRejected,
			Reason: "outside the owner's words", Revised: "R2 drops the queue",
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: stageResearchNow()},
		{Design: stageDesign, Seq: 3, Item: "S3", Disposition: store.DispositionDeferred,
			Boundary: "after the v2 release", Revised: "P1 moves the release",
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: stageResearchNow()},
		{Design: stageDesign, Seq: 4, Item: "S4", Disposition: store.DispositionOpen,
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: stageResearchNow()},
	}
	if !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored dispositions = %+v, want %+v", stored, want)
	}
}
