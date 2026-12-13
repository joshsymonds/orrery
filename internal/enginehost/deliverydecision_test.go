package enginehost

import (
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryUnplannedDirectCreateCannotBypassBegin(t *testing.T) {
	st := epicTestStore(t)
	body := contractTestBody(stepGitTestRepo(t))
	acceptEpicContract(t, st, body)
	server := httptest.NewServer(NewHandler(ServeConfig{
		Delivery: st, Contracts: contractTestContracts(st), Epics: st, Steering: fixedSteering{},
	}))
	t.Cleanup(server.Close)
	client := enginev1connect.NewEpicsClient(server.Client(), server.URL)
	_, err := client.CreateEpic(t.Context(), connect.NewRequest(&enginev1.CreateEpicRequest{
		Id: epicServiceID, Base: body.GetBase(),
	}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "plan") {
		t.Fatalf("direct create: %v, want plan requirement", err)
	}
	if rows, err := st.Epics(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("direct create stored work: %v, %v", rows, err)
	}
}

func (f deliveryFixture) begin(t *testing.T) *v1.DeliveryRecord {
	t.Helper()
	begin := connect.NewRequest(f.plan(t))
	begin.Msg.Quote = "Build both changes as shown."
	response, err := f.owner.Decide(t.Context(), begin)
	if err != nil {
		t.Fatal(err)
	}
	record := response.Msg.GetRecord()
	last := record.GetDecisions()[len(record.GetDecisions())-1]
	if last.GetSession() != "" || last.GetActor() != "owner" ||
		last.GetQuote() != begin.Msg.GetQuote() {
		t.Fatalf("public owner attribution: %v", last)
	}
	return f.prepare(t)
}

func TestDeliveryAcceptPreparesStoredQuestionOnly(t *testing.T) {
	f := newDeliveryFixture(t, false)
	active := f.begin(t)
	next := proto.CloneOf(active.GetPlan())
	addition := deliveryTestSpec(t, stepGitTestRepo(t), "audit", "R1", "R2")
	addition.Owns = nil
	addition.Contributes = []string{"R1", "R2"}
	next.Changes = append(next.Changes, addition)
	ask := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID,
		Version:  1,
		Plan:     1,
		Action:   "ask",
		Reason:   "Include the audit repository?",
		Proposed: next,
	})
	headlessCaller(ask.Header())
	asked, err := f.client.Decide(t.Context(), ask)
	if err != nil {
		t.Fatal(err)
	}
	pending := asked.Msg.GetRecord()
	if pending.GetPendingSeq() == 0 || len(pending.GetPendingPlan().GetChanges()) != 3 ||
		pending.GetPlan().GetRevision() != 1 {
		t.Fatalf("pending plan: %v", pending)
	}
	accept := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID, Version: 1, Plan: 1, Action: "accept", Reason: "Add the audit repository.",
	})
	if _, err = f.owner.Decide(t.Context(), accept); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale decision = %v", err)
	}
	accept.Msg.PendingSeq = pending.GetPendingSeq()
	for _, action := range []string{"accept", "reject"} {
		spoof := connect.NewRequest(proto.CloneOf(accept.Msg))
		spoof.Msg.Action = action
		if _, err = f.client.Decide(t.Context(), spoof); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("private %s = %v", action, err)
		}
		headlessCaller(spoof.Header())
		spoof.Msg.Quote = "Do this."
		if _, err = f.client.Decide(t.Context(), spoof); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("Director %s with a quote = %v", action, err)
		}
	}
	accept.Msg.Proposed = active.GetPlan()
	if _, err = f.owner.Decide(t.Context(), accept); err == nil {
		t.Fatal("accepted a substituted plan")
	}
	rows, err := f.store.Epics(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatalf("question launched work: %v, %v", rows, err)
	}
	accept.Msg.Proposed = nil
	accepted, err := f.owner.Decide(t.Context(), accept)
	if err != nil {
		t.Fatal(err)
	}
	if got := accepted.Msg.GetRecord(); got.GetPendingSeq() != 0 || got.GetPlan().GetRevision() != 2 ||
		got.GetVersion() != 1 {
		t.Fatalf("accepted plan: %v", got)
	}
	row, err := f.store.Epic(t.Context(), addition.Id)
	if err != nil || row.Repository != addition.Repository || row.Workflow.SHA256 == "" {
		t.Fatalf("new execution: %v, %v", row, err)
	}
}

func TestDeliveryRevisionChecksAgreementBeforeChangingPlan(t *testing.T) {
	f := newDeliveryFixture(t, false)
	active := f.begin(t)
	body := contractTestBody(f.proposal.Proposed.Changes[0].Repository)
	body.Intent = ""
	bodyJSON, err := protojson.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	revise := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID, Version: 1, Plan: 1, Action: "revise", Reason: "Clarify existing work.",
		Body: string(bodyJSON), Proposed: active.GetPlan(),
	})
	headlessCaller(revise.Header())
	if _, err = f.client.Decide(
		t.Context(),
		revise,
	); connect.CodeOf(err) != connect.CodeInvalidArgument ||
		!strings.Contains(err.Error(), "intent") {
		t.Fatalf("invalid revision: %v", err)
	}
	body.Intent = "Clarify the whole result without changing ownership."
	bodyJSON, err = protojson.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	revise.Msg.Body = string(bodyJSON)
	updated, err := f.client.Decide(t.Context(), revise)
	if err != nil {
		t.Fatal(err)
	}
	record := updated.Msg.GetRecord()
	if record.GetVersion() != 2 || record.GetPlan().GetRevision() != 2 || record.GetOwnerVersion() != 1 ||
		record.GetOwnerBody() != active.GetBody() ||
		record.GetIntent() != body.Intent {
		t.Fatalf("revised agreement: %v", record)
	}
}

func TestDeliveryOnlyBoundOrchestratorCanReplan(t *testing.T) {
	f := newDeliveryFixture(t, false)
	active := f.begin(t)
	id := active.Plan.Changes[0].Id
	for _, step := range []store.StepAdd{
		{ID: "writer", Epic: id, Role: "implementer"}, {ID: "elsewhere", Epic: "other", Role: "orchestrator"},
		{ID: "orchestrating", Epic: id, Role: "orchestrator"},
	} {
		if err := f.store.ApplyEngine(t.Context(), []store.EngineOp{
			store.EngineAdd{ID: step.ID, Dir: t.TempDir(), State: "working", Kind: store.KindStep}, step,
		}, contractTestAt()); err != nil {
			t.Fatal(err)
		}
	}
	proposal := proto.CloneOf(f.proposal)
	proposal.Plan = 1
	proposal.Reason = "Use the same checkouts and reverse the display order."
	changes := proposal.Proposed.Changes
	changes[0], changes[1] = changes[1], changes[0]
	request := connect.NewRequest(proposal)
	for _, session := range []string{"writer", "elsewhere"} {
		request.Header().Set(protocol.HeaderSession, session)
		if _, err := f.client.Decide(t.Context(), request); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("%s replanning: %v", session, err)
		}
	}
	request.Header().Set(protocol.HeaderSession, "orchestrating")
	response, err := f.client.Decide(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	record := response.Msg.GetRecord()
	last := record.GetDecisions()[len(record.GetDecisions())-1]
	if last.GetActor() != "orchestrator" || last.GetSession() != "orchestrating" ||
		record.GetPlan().GetRevision() != 2 ||
		record.GetAcceptedPlan() != 1 {
		t.Fatalf("replan: %v", record)
	}
}
