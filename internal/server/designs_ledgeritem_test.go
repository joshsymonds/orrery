package server_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented design the ledger item tests serve, its conversation's session, its two contracts, and the ids of its
// discovery and closure steps.
const (
	ledgerServedDesign    = "design-ledger-served"
	ledgerServedSession   = "session-ledger-served"
	ledgerServedContractA = "contract-ledger-a"
	ledgerServedContractB = "contract-ledger-b"
	ledgerServedDiscovery = "step-ledger-discovery"
	ledgerServedClosure   = "step-ledger-closure"
)

// ledgerServedStart is the unix second the tests' discovery pass ends at. The tests stamp the questions, dispositions
// and closure pass that follow it with the seconds after it.
const ledgerServedStart int64 = 1_700_000_500

// The revision note and reason the ledger item tests give a disposition.
const (
	ledgerServedNote   = "R1 now names the store, and P1 follows it"
	ledgerServedReject = "the rows sit outside the contract"
)

// ledgerServedDiscoveryReturn is a counted discovery return with two findings: S1, which concerns contract A and
// affects R1 of A and P1 of B, and S2, which concerns contract B and affects no row.
const ledgerServedDiscoveryReturn = `{"status":"done","pass":"discovery","verdict":"REVISE",` +
	`"strongest_case":"the draft holds","strongest_alternative":"a queue",` +
	`"findings":[` +
	`{"id":"S1","contract":"contract-ledger-a","impact":"impact of S1","evidence":"evidence of S1",` +
	`"change":"change S1",` +
	`"affects":[{"contract":"contract-ledger-a","row":"R1"},{"contract":"contract-ledger-b","row":"P1"}]},` +
	`{"id":"S2","contract":"contract-ledger-b","impact":"impact of S2","evidence":"evidence of S2",` +
	`"change":"change S2"}],` +
	`"evidence_and_coverage":"read the repository"}`

// ledgerServedClosureReturn is a counted closure return with no ledger entries and one concern, C1, which concerns
// contract B, with its evidence, its smallest change and the row P2 of B it affects.
const ledgerServedClosureReturn = `{"status":"done","pass":"closure","verdict":"STILL_OPEN","ledger":[],` +
	`"concerns":[{"id":"C1","contract":"contract-ledger-b","text":"the limit now bites the retry path",` +
	`"evidence":"evidence of C1","change":"change C1",` +
	`"affects":[{"contract":"contract-ledger-b","row":"P2"}]}],` +
	`"evidence_and_coverage":"read the revision"}`

// seedLedgerServedDesign creates the invented design ledgerServedDesign in st, whose conversation is
// ledgerServedSession, with the sessions row for that conversation.
func seedLedgerServedDesign(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.CreateDesign(t.Context(), store.Design{
		ID: ledgerServedDesign, Title: "Synthetic ledger", Conversation: ledgerServedSession,
		Created: time.Unix(ledgerServedStart, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	seedContractSession(t, st, ledgerServedSession)
}

// seedLedgerServedPass stores step as a steelman step of kind that started and ended at the unix second at, with
// result as its kept return, and stores its design_steps row on ledgerServedDesign.
func seedLedgerServedPass(t *testing.T, st *store.Store, step, kind, subject, result string, at int64) {
	t.Helper()
	started := time.Unix(at, 0)
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: step, Agent: "steelman-agent", Prompt: "work the packet", Workspace: "/synthetic/repo",
			ReadOnly: true, DoneValue: "done",
		},
		store.StepReturn{ID: step, Result: result},
		store.StepEnd{ID: step, End: "done", Status: "done", Reason: "returned"},
	}, started); err != nil {
		t.Fatalf("ApplyEngine %s: %v", step, err)
	}
	if err := st.AddDesignStep(t.Context(), store.DesignStep{
		Step: step, Design: ledgerServedDesign, Kind: kind, Subject: subject, Repository: "/synthetic/repo",
		Revision: "abc1234", Created: started,
	}); err != nil {
		t.Fatalf("AddDesignStep %s: %v", step, err)
	}
}

// ledgerServedAsk asks a question of ledgerServedDesign as the conversation at the unix second at, raised for the
// finding given, or for none when finding is "", and returns the question's id.
func ledgerServedAsk(
	t *testing.T, stages enginev1connect.StageClient, clock *sayClock, at int64, finding string,
) int64 {
	t.Helper()
	clock.set(at)
	req := connect.NewRequest(&enginev1.AskRequest{
		Design: ledgerServedDesign, Text: "Which rows does the finding touch?",
		Options: []string{"Keep the rows", "Drop the rows"}, Recommendation: "Keep the rows", Finding: finding,
	})
	req.Header().Set(protocol.HeaderSession, ledgerServedSession)
	reply, err := stages.Ask(t.Context(), req)
	if err != nil {
		t.Fatalf("Ask for %q: %v", finding, err)
	}
	return reply.Msg.GetQuestion().GetId()
}

// ledgerServedDispose stores the disposition msg names on ledgerServedDesign, as the owner through serve, at the unix
// second at. msg's design and maker are set here.
func ledgerServedDispose(
	t *testing.T, stages enginev1connect.StageClient, clock *sayClock, at int64, msg *enginev1.DisposeRequest,
) {
	t.Helper()
	clock.set(at)
	msg.Design = ledgerServedDesign
	msg.Maker = &enginev1.StageMaker{Kind: store.StageMakerOwnerServe}
	if _, err := stages.Dispose(t.Context(), connect.NewRequest(msg)); err != nil {
		t.Fatalf("Dispose %s %s: %v", msg.GetItem(), msg.GetDisposition(), err)
	}
}

// ledgerServedStage answers the stage of ledgerServedDesign as the Designs service gives it through client.
func ledgerServedStage(t *testing.T, client orreryv1connect.DesignsClient) *orreryv1.DesignStage {
	t.Helper()
	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: ledgerServedDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return reply.Msg.GetStage()
}

// ledgerServedOpenFinding is the ledger item of discovery finding id, which concerns contract, before any disposition
// and with no affected row.
func ledgerServedOpenFinding(id, contract string) *orreryv1.DesignLedgerItem {
	return &orreryv1.DesignLedgerItem{
		Id: id, Contract: contract, Origin: "discovery", Impact: "impact of " + id, Evidence: "evidence of " + id,
		Change: "change " + id, Disposition: store.DispositionOpen,
	}
}

// requireLedgerServedItems fails the test unless the ledger of stage holds want, item for item, in order.
func requireLedgerServedItems(t *testing.T, stage *orreryv1.DesignStage, want []*orreryv1.DesignLedgerItem) {
	t.Helper()
	got := stage.GetLedger()
	if len(got) != len(want) {
		t.Fatalf("ledger = %v, want %d items", got, len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("ledger item %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// TestDesignsGetLedgerItemServedFindingAndDispositions checks that Designs.Get serves a discovery finding with the
// contract rows it affects, the newest question raised for it, every disposition it was given oldest first with its
// maker and time, and the newest disposition as the item's own, with its revision note and time. The clock is set to
// each second the questions and dispositions are made at, and the finding S2 that nothing was raised for serves 0.
func TestDesignsGetLedgerItemServedFindingAndDispositions(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedLedgerServedDesign(t, st)
	seedLedgerServedPass(t, st, ledgerServedDiscovery, store.StepDiscovery, "Find the gaps in the draft.",
		ledgerServedDiscoveryReturn, ledgerServedStart)
	clock := &sayClock{}
	stages := serveSayStageEngine(t, st, clock)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), stages))

	ledgerServedAsk(t, stages, clock, ledgerServedStart+1, "S1")
	newest := ledgerServedAsk(t, stages, clock, ledgerServedStart+2, "S1")
	ledgerServedDispose(t, stages, clock, ledgerServedStart+3, &enginev1.DisposeRequest{
		Item: "S1", Disposition: store.DispositionRejected, Reason: ledgerServedReject,
	})
	ledgerServedDispose(t, stages, clock, ledgerServedStart+4, &enginev1.DisposeRequest{
		Item: "S1", Disposition: store.DispositionAdopted, Revised: ledgerServedNote,
	})

	s1 := ledgerServedOpenFinding("S1", ledgerServedContractA)
	s1.Affects = []*orreryv1.DesignRowRef{
		{Contract: ledgerServedContractA, Row: "R1"}, {Contract: ledgerServedContractB, Row: "P1"},
	}
	s1.Question = newest
	s1.Disposition, s1.Maker = store.DispositionAdopted, &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}
	s1.Revised, s1.Disposed = ledgerServedNote, ledgerServedStart+4
	s1.Dispositions = []*orreryv1.DesignDisposition{
		{
			Disposition: store.DispositionRejected, Reason: ledgerServedReject,
			Maker: &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}, Time: ledgerServedStart + 3,
		},
		{
			Disposition: store.DispositionAdopted, Revised: ledgerServedNote,
			Maker: &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}, Time: ledgerServedStart + 4,
		},
	}
	requireLedgerServedItems(t, ledgerServedStage(t, client), []*orreryv1.DesignLedgerItem{
		s1, ledgerServedOpenFinding("S2", ledgerServedContractB),
	})
}

// TestDesignsGetLedgerItemServedClosureConcernEvidenceAndChange checks that Designs.Get serves a closure concern with
// the evidence, the smallest change and the contract rows its closure return gave it, as a discovery finding serves
// its own.
func TestDesignsGetLedgerItemServedClosureConcernEvidenceAndChange(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedLedgerServedDesign(t, st)
	seedLedgerServedPass(t, st, ledgerServedDiscovery, store.StepDiscovery, "Find the gaps in the draft.",
		ledgerServedDiscoveryReturn, ledgerServedStart)
	seedLedgerServedPass(t, st, ledgerServedClosure, store.StepClosure, "Check the revision.",
		ledgerServedClosureReturn, ledgerServedStart+5)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveSayStageEngine(t, st, &sayClock{})))

	s1 := ledgerServedOpenFinding("S1", ledgerServedContractA)
	s1.Affects = []*orreryv1.DesignRowRef{
		{Contract: ledgerServedContractA, Row: "R1"}, {Contract: ledgerServedContractB, Row: "P1"},
	}
	concern := &orreryv1.DesignLedgerItem{
		Id: "C1", Contract: ledgerServedContractB, Origin: "closure", Impact: "the limit now bites the retry path",
		Evidence: "evidence of C1", Change: "change C1", Disposition: store.DispositionOpen,
		Affects: []*orreryv1.DesignRowRef{{Contract: ledgerServedContractB, Row: "P2"}},
	}
	requireLedgerServedItems(t, ledgerServedStage(t, client), []*orreryv1.DesignLedgerItem{
		s1, ledgerServedOpenFinding("S2", ledgerServedContractB), concern,
	})
}

// TestDesignsGetSteelmanTimesServeDispositionAndPassEnd checks that Designs.Get serves each disposition's time, as the
// clock stamped it, and each pass's end time, the second its step ended. The discovery pass ends at ledgerServedStart,
// two dispositions of S1 and one of S2 follow it, and the closure pass ends last.
func TestDesignsGetSteelmanTimesServeDispositionAndPassEnd(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedLedgerServedDesign(t, st)
	seedLedgerServedPass(t, st, ledgerServedDiscovery, store.StepDiscovery, "Find the gaps in the draft.",
		ledgerServedDiscoveryReturn, ledgerServedStart)
	clock := &sayClock{}
	stages := serveSayStageEngine(t, st, clock)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), stages))

	const first, second, third, closureEnd = ledgerServedStart + 10, ledgerServedStart + 20, ledgerServedStart + 30,
		ledgerServedStart + 40
	ledgerServedDispose(t, stages, clock, first, &enginev1.DisposeRequest{
		Item: "S1", Disposition: store.DispositionRejected, Reason: ledgerServedReject,
	})
	ledgerServedDispose(t, stages, clock, second, &enginev1.DisposeRequest{
		Item: "S1", Disposition: store.DispositionAdopted,
	})
	ledgerServedDispose(t, stages, clock, third, &enginev1.DisposeRequest{
		Item: "S2", Disposition: store.DispositionDeferred, Boundary: "after the v2 release",
	})
	seedLedgerServedPass(t, st, ledgerServedClosure, store.StepClosure, "Check the revision.",
		ledgerServedClosureReturn, closureEnd)

	stage := ledgerServedStage(t, client)
	if len(stage.GetSteps()) != 2 {
		t.Fatalf("steps = %v, want the discovery and closure passes", stage.GetSteps())
	}
	if got := stage.GetSteps()[0].GetEnded(); got != ledgerServedStart {
		t.Errorf("discovery pass ended = %d, want %d", got, ledgerServedStart)
	}
	if got := stage.GetSteps()[1].GetEnded(); got != closureEnd {
		t.Errorf("closure pass ended = %d, want %d", got, closureEnd)
	}

	ledger := stage.GetLedger()
	if len(ledger) < 2 {
		t.Fatalf("ledger = %v, want the findings S1 and S2", ledger)
	}
	s1, s2 := ledger[0], ledger[1]
	if len(s1.GetDispositions()) != 2 || s1.GetDispositions()[0].GetTime() != first ||
		s1.GetDispositions()[1].GetTime() != second {
		t.Errorf("S1 dispositions = %v, want two at %d and %d", s1.GetDispositions(), first, second)
	}
	if len(s2.GetDispositions()) != 1 || s2.GetDispositions()[0].GetTime() != third {
		t.Errorf("S2 dispositions = %v, want one at %d", s2.GetDispositions(), third)
	}
}
