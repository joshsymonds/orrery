package server_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// disposePageDesign is the invented design the dispose tests decide the findings of, and disposePageStep its counted
// discovery step.
const (
	disposePageDesign = "design-dispose-page"
	disposePageStep   = "step-dispose-discovery"
)

// The reason and boundary the dispose tests give, and the risk they accept.
const (
	disposePageReason   = "the draft already names the store"
	disposePageBoundary = "after the v2 release"
	disposePageRisk     = "the owner accepts a slow scan as a risk"
)

// disposePageClosure is the counted closure step of disposePageDesign, which judges the discovery's findings, and
// disposePageClosureReturn its return: a closure with no ledger entries and no concerns.
const (
	disposePageClosure       = "step-dispose-closure"
	disposePageClosureReturn = `{"status":"done","pass":"closure","verdict":"STILL_OPEN","ledger":[],"concerns":[],` +
		`"evidence_and_coverage":"read the revision"}`
)

// disposePageDiscoveryReturn is a counted discovery return with three findings, S1, S2 and S3, which concern R1, R2 and
// P1.
const disposePageDiscoveryReturn = `{"status":"done","pass":"discovery","verdict":"REVISE",` +
	`"strongest_case":"the draft holds","strongest_alternative":"a queue",` +
	`"findings":[` +
	`{"id":"S1","contract":"R1","impact":"impact of S1","evidence":"evidence of S1","change":"change S1"},` +
	`{"id":"S2","contract":"R2","impact":"impact of S2","evidence":"evidence of S2","change":"change S2"},` +
	`{"id":"S3","contract":"P1","impact":"impact of S3","evidence":"evidence of S3","change":"change S3"}],` +
	`"evidence_and_coverage":"read the repository"}`

// seedDisposePageDesign creates disposePageDesign in st, whose working conversation is designSession, with a sessions
// row for that conversation, and a counted discovery step that holds the open findings S1, S2 and S3. The stage
// service stamps the records it makes with designAnswerTime, through serveStageEngine.
func seedDisposePageDesign(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	if err := st.CreateDesign(ctx, store.Design{
		ID: disposePageDesign, Title: "Synthetic dispose", Conversation: designSession,
		Created: time.Unix(designAnswerTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	seedContractSession(t, st, designSession)
	started := time.Unix(designAnswerTime, 0)
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.StepAdd{
			ID: disposePageStep, Agent: "steelman-agent", Prompt: "work the packet", Workspace: "/synthetic/repo",
			ReadOnly: true, DoneValue: "done",
		},
		store.StepReturn{ID: disposePageStep, Result: disposePageDiscoveryReturn},
		store.StepEnd{ID: disposePageStep, End: "done", Status: "done", Reason: "returned"},
	}, started); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	if err := st.AddDesignStep(ctx, store.DesignStep{
		Step: disposePageStep, Design: disposePageDesign, Kind: store.StepDiscovery,
		Subject: "Find the gaps in the scout.", Repository: "/synthetic/repo", Revision: "abc1234", Created: started,
	}); err != nil {
		t.Fatalf("AddDesignStep: %v", err)
	}
}

// closeDisposePageDesign records a counted closure step of disposePageDesign, after its discovery step, through the
// store. The closure judges the ledger's items, so it freezes them.
func closeDisposePageDesign(t *testing.T, st *store.Store) {
	t.Helper()
	closed := time.Unix(designAnswerTime, 0).Add(time.Second)
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: disposePageClosure, Agent: "steelman-agent", Prompt: "judge the ledger", Workspace: "/synthetic/repo",
			ReadOnly: true, DoneValue: "done",
		},
		store.StepReturn{ID: disposePageClosure, Result: disposePageClosureReturn},
		store.StepEnd{ID: disposePageClosure, End: "done", Status: "done", Reason: "returned"},
	}, closed); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	if err := st.AddDesignStep(t.Context(), store.DesignStep{
		Step: disposePageClosure, Design: disposePageDesign, Kind: store.StepClosure,
		Subject: "Judge the ledger.", Repository: "/synthetic/repo", Revision: "abc1234", Delta: "the revision",
		Created: closed,
	}); err != nil {
		t.Fatalf("AddDesignStep: %v", err)
	}
}

// disposePageItem returns the ledger item of discovery finding id, which concerns contract, before any disposition.
func disposePageItem(id, contract string) *orreryv1.DesignLedgerItem {
	return &orreryv1.DesignLedgerItem{
		Id: id, Contract: contract, Origin: "discovery", Impact: "impact of " + id, Evidence: "evidence of " + id,
		Change: "change " + id, Disposition: store.DispositionOpen,
	}
}

// disposePage asks client, as serve does with no session, to store the disposition of item of disposePageDesign. It
// returns the reply, or the error the call returns.
func disposePage(
	t *testing.T, client orreryv1connect.DesignsClient, item, disposition, reason, boundary string,
) (*orreryv1.DesignsDisposeResponse, error) {
	t.Helper()
	reply, err := client.Dispose(t.Context(), connect.NewRequest(&orreryv1.DesignsDisposeRequest{
		Design: disposePageDesign, Item: item, Disposition: disposition, Reason: reason, Boundary: boundary,
	}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// requireDisposePageRefusal fails the test unless err is a refusal with code whose text contains message.
func requireDisposePageRefusal(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want code %v naming %q", code, message)
	}
	if got := connect.CodeOf(err); got != code {
		t.Fatalf("code = %v, want %v (err %v)", got, code, err)
	}
	if !strings.Contains(err.Error(), message) {
		t.Fatalf("error = %v, want it to name %q", err, message)
	}
}

// disposePageClient returns a Designs client over st at path, whose Dispose calls reach a stage service over st.
func disposePageClient(t *testing.T, st *store.Store, path string) orreryv1connect.DesignsClient {
	t.Helper()
	return designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveStageEngine(t, st)))
}

// TestDisposeFromPageStoresBeforeFreezeAsOwnerServe checks that Designs.Dispose stores an adopted, a rejected with a
// reason and a deferred with a boundary before the freeze, each as the owner through serve, and answers each item as
// stored, with its disposition, reason, boundary and maker.
func TestDisposeFromPageStoresBeforeFreezeAsOwnerServe(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDisposePageDesign(t, st)
	client := disposePageClient(t, st, path)

	for _, dispose := range []struct {
		item, contract, disposition, reason, boundary string
	}{
		{"S1", "R1", store.DispositionAdopted, "", ""},
		{"S2", "R2", store.DispositionRejected, disposePageReason, ""},
		{"S3", "P1", store.DispositionDeferred, "", disposePageBoundary},
	} {
		reply, err := disposePage(t, client, dispose.item, dispose.disposition, dispose.reason, dispose.boundary)
		if err != nil {
			t.Fatalf("Dispose %s %s: %v", dispose.item, dispose.disposition, err)
		}
		want := disposePageItem(dispose.item, dispose.contract)
		want.Disposition, want.Reason, want.Boundary = dispose.disposition, dispose.reason, dispose.boundary
		want.Maker = &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}
		want.Dispositions = []*orreryv1.DesignDisposition{{
			Disposition: dispose.disposition, Reason: dispose.reason, Boundary: dispose.boundary,
			Maker: &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}, Time: designAnswerTime,
		}}
		want.Disposed = designAnswerTime
		if !proto.Equal(reply.GetItem(), want) {
			t.Fatalf("Dispose %s item = %v, want %v", dispose.item, reply.GetItem(), want)
		}
	}

	stored, err := st.DesignDispositions(t.Context(), disposePageDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	if len(stored) != 3 {
		t.Fatalf("stored dispositions = %+v, want the three made", stored)
	}
	for i, want := range []struct{ item, disposition, reason, boundary string }{
		{"S1", store.DispositionAdopted, "", ""},
		{"S2", store.DispositionRejected, disposePageReason, ""},
		{"S3", store.DispositionDeferred, "", disposePageBoundary},
	} {
		got := stored[i]
		if got.Item != want.item || got.Disposition != want.disposition || got.Reason != want.reason ||
			got.Boundary != want.boundary || got.Maker.Kind != store.StageMakerOwnerServe || got.Session != "" {
			t.Fatalf("stored disposition %d = %+v, want %+v made by owner_serve with no session", i, got, want)
		}
	}
}

// TestDisposeFromPageRaisesEngineDesignEventToWorkingConversation checks that each disposition Designs.Dispose stores
// before the freeze raises an engine_design event owed to the working conversation, whose line is the disposed line
// naming the item and the disposition with its reason or boundary.
func TestDisposeFromPageRaisesEngineDesignEventToWorkingConversation(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDisposePageDesign(t, st)
	client := disposePageClient(t, st, path)

	for _, dispose := range []struct {
		item, disposition, reason, boundary string
	}{
		{"S1", store.DispositionAdopted, "", ""},
		{"S2", store.DispositionRejected, disposePageReason, ""},
		{"S3", store.DispositionDeferred, "", disposePageBoundary},
	} {
		_, err := disposePage(t, client, dispose.item, dispose.disposition, dispose.reason, dispose.boundary)
		if err != nil {
			t.Fatalf("Dispose %s: %v", dispose.item, err)
		}
	}

	events, err := st.DesignEvents(t.Context())
	if err != nil {
		t.Fatalf("DesignEvents: %v", err)
	}
	want := []struct{ item, words string }{
		{"S1", "adopted"},
		{"S2", "rejected: " + disposePageReason},
		{"S3", "deferred: " + disposePageBoundary},
	}
	if len(events) != len(want) {
		t.Fatalf("design events = %+v, want one event for each disposition", events)
	}
	for i, event := range events {
		seq := int64(i + 1)
		if event.ID != store.DesignLineEvent(disposePageDesign, seq) || event.Recipient.ID != designSession ||
			event.Line.What != "disposed" || event.Line.Maker != store.LogMakerOwner ||
			event.Line.Words != want[i].words || len(event.Line.IDs) != 1 || event.Line.IDs[0] != want[i].item {
			t.Fatalf("design event %d = %+v, want the disposed line of %s as %q owed to %s",
				i, event, want[i].item, want[i].words, designSession)
		}
	}
}

// TestDisposeFromPageRefusesRejectWithoutReasonAndDeferWithoutBoundary checks that Designs.Dispose refuses a rejection
// with no reason and a deferral with no boundary, naming the missing field, and stores nothing for either.
func TestDisposeFromPageRefusesRejectWithoutReasonAndDeferWithoutBoundary(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDisposePageDesign(t, st)
	client := disposePageClient(t, st, path)

	_, err := disposePage(t, client, "S1", store.DispositionRejected, "", "")
	requireDisposePageRefusal(t, err, connect.CodeInvalidArgument, "reason is required")
	_, err = disposePage(t, client, "S2", store.DispositionDeferred, "", "")
	requireDisposePageRefusal(t, err, connect.CodeInvalidArgument, "boundary is required")

	stored, err := st.DesignDispositions(t.Context(), disposePageDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	if len(stored) != 0 {
		t.Fatalf("stored dispositions = %+v, want none after the refusals", stored)
	}
}

// TestDisposeFromPageAfterFreezeTakesRevisedAndAcceptedAsRisk checks that, once a closure step has judged the ledger's
// items, Designs.Dispose takes revised_after_closure and accepted_as_risk with a reason on an open item, as the owner
// through serve.
func TestDisposeFromPageAfterFreezeTakesRevisedAndAcceptedAsRisk(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDisposePageDesign(t, st)
	closeDisposePageDesign(t, st)
	client := disposePageClient(t, st, path)

	for _, dispose := range []struct{ item, contract, disposition, reason string }{
		{"S1", "R1", store.DispositionRevisedAfterClosure, disposePageReason},
		{"S2", "R2", store.DispositionAcceptedAsRisk, disposePageRisk},
	} {
		reply, err := disposePage(t, client, dispose.item, dispose.disposition, dispose.reason, "")
		if err != nil {
			t.Fatalf("Dispose %s %s: %v", dispose.item, dispose.disposition, err)
		}
		want := disposePageItem(dispose.item, dispose.contract)
		want.Disposition, want.Reason = dispose.disposition, dispose.reason
		want.Maker = &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}
		want.Dispositions = []*orreryv1.DesignDisposition{{
			Disposition: dispose.disposition, Reason: dispose.reason,
			Maker: &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe}, Time: designAnswerTime,
		}}
		want.Disposed = designAnswerTime
		if !proto.Equal(reply.GetItem(), want) {
			t.Fatalf("Dispose %s item = %v, want %v", dispose.item, reply.GetItem(), want)
		}
	}

	stored, err := st.DesignDispositions(t.Context(), disposePageDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	if len(stored) != 2 || stored[0].Disposition != store.DispositionRevisedAfterClosure ||
		stored[1].Disposition != store.DispositionAcceptedAsRisk || stored[0].Maker.Kind != store.StageMakerOwnerServe ||
		stored[1].Maker.Kind != store.StageMakerOwnerServe {
		t.Fatalf("stored dispositions = %+v, want the two taken, made by owner_serve", stored)
	}
}

// TestDisposeFromPageAfterFreezeRefusesOtherDispositions checks that, once a closure has judged the item,
// Designs.Dispose refuses every disposition but revised_after_closure and accepted_as_risk with the rule's message,
// refuses a revision with no reason, and refuses accepted_as_risk on an item already disposed, all without storing
// anything beyond the one revision taken.
func TestDisposeFromPageAfterFreezeRefusesOtherDispositions(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDisposePageDesign(t, st)
	closeDisposePageDesign(t, st)
	client := disposePageClient(t, st, path)

	for _, dispose := range []struct{ disposition, reason, boundary string }{
		{store.DispositionAdopted, "", ""},
		{store.DispositionRejected, disposePageReason, ""},
		{store.DispositionDeferred, "", disposePageBoundary},
		{store.DispositionOpen, "", ""},
	} {
		_, err := disposePage(t, client, "S1", dispose.disposition, dispose.reason, dispose.boundary)
		requireDisposePageRefusal(t, err, connect.CodeFailedPrecondition, "refused after closure")
	}
	_, err := disposePage(t, client, "S1", store.DispositionRevisedAfterClosure, "", "")
	requireDisposePageRefusal(t, err, connect.CodeInvalidArgument, "reason is required")

	if _, err = disposePage(t, client, "S1", store.DispositionRevisedAfterClosure, disposePageReason, ""); err != nil {
		t.Fatalf("Dispose S1 %s: %v", store.DispositionRevisedAfterClosure, err)
	}
	_, err = disposePage(t, client, "S1", store.DispositionAcceptedAsRisk, disposePageRisk, "")
	requireDisposePageRefusal(t, err, connect.CodeFailedPrecondition, "only an open item takes a disposition")

	stored, err := st.DesignDispositions(t.Context(), disposePageDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	if len(stored) != 1 || stored[0].Item != "S1" || stored[0].Disposition != store.DispositionRevisedAfterClosure {
		t.Fatalf("stored dispositions = %+v, want only the revision of S1", stored)
	}
}
