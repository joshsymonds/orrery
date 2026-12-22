package enginehost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const deliveryDesign = "example-search"

type deliveryFixture struct {
	store    *store.Store
	client   orreryv1connect.DeliveryClient
	owner    orreryv1connect.DeliveryClient
	proposal *v1.DeliveryDecideRequest
}

func newDeliveryFixture(t *testing.T, blocked bool) deliveryFixture {
	t.Helper()
	ctx := t.Context()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	cfg := contractTestContracts(st)
	cfg.AcceptCheck = func(_ context.Context, id string, accepting []string) (store.AcceptedOpen, error) {
		if blocked && id == epicServiceID && len(accepting) == 1 && accepting[0] == "discovery" {
			return store.AcceptedOpen{Design: deliveryDesign, Discovery: true}, nil
		}
		if id != epicServiceID || len(accepting) != 0 || blocked {
			return store.AcceptedOpen{}, errors.New("discovery is open")
		}
		return store.AcceptedOpen{Design: deliveryDesign}, nil
	}
	design := store.Design{
		ID:           deliveryDesign,
		Title:        "Search",
		Conversation: contractTestHeadless,
		Created:      contractTestAt(),
	}
	if err := st.CreateDesign(ctx, design); err != nil {
		t.Fatal(err)
	}
	repo := stepGitTestRepo(t)
	version, err := contractVersionOf(
		epicServiceID,
		contractTestBody(repo),
		nil,
		"search",
		contractTestHeadless,
		contractTestAt().Unix(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.ProposeContractInDesign(ctx, deliveryDesign, epicServiceID, version); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		ServeConfig{Delivery: st, Contracts: cfg, Epics: st, Host: "controller", ProofStages: archiveService{}},
	)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := orreryv1connect.NewDeliveryClient(server.Client(), server.URL)
	first := deliveryTestSpec(t, repo, "interfaces", "R1", "R2")
	second := deliveryTestSpec(t, stepGitTestRepo(t), "search", "R2", "R1")
	second.After = []*v1.DeliveryDependency{{Change: first.Id, Reason: "Consumes interface"}}
	return deliveryFixture{
		store:  st,
		client: client,
		owner:  deliveryTestOwner(t, st, handler),
		proposal: &v1.DeliveryDecideRequest{
			Contract: epicServiceID, Version: 1, Action: "plan", Reason: "Release the interface before its consumer.",
			Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{first, second}},
		},
	}
}

// Supply the public server's connection identity to the controller. The integration fixture exercises
// the real peer check with separate orrery, orreryd and untrusted client processes.
func deliveryTestOwner(t *testing.T, st *store.Store, handler http.Handler) orreryv1connect.DeliveryClient {
	t.Helper()
	device, err := st.RegisterDevice(t.Context(), "desk", "reader", "web", "Desk", contractTestAt())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(protocol.HeaderOwnerLogin) == "" {
			r.Header.Set(protocol.HeaderOwnerLogin, device.User)
		}
		r.Header.Set(clientinbox.HeaderDevice, device.ID)
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), publicPeerKey{}, true)))
	}))
	t.Cleanup(server.Close)
	return orreryv1connect.NewDeliveryClient(server.Client(), server.URL)
}

func deliveryTestSpec(t *testing.T, repo, name, owns, contributes string) *v1.DeliveryChange {
	t.Helper()
	body := fullEpicRequest(repo, "synthetic-repo-0a1b2c3/"+name).GetContract()
	body.Title = name
	spec, err := protojson.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return &v1.DeliveryChange{
		Id:            body.GetId(),
		Title:         name,
		Repository:    repo,
		Base:          body.GetBase(),
		Target:        "main",
		Host:          "controller",
		Reason:        "Independently released.",
		Owns:          []string{owns},
		Contributes:   []string{contributes},
		Specification: string(spec),
	}
}

func (f deliveryFixture) plan(t *testing.T) *v1.DeliveryDecideRequest {
	t.Helper()
	req := connect.NewRequest(f.proposal)
	headlessCaller(req.Header())
	planned, err := f.client.Decide(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	record := planned.Msg.GetRecord()
	if record.GetPlan().GetRevision() != 1 || record.GetOwnerVersion() != 0 || len(record.GetDecisions()) != 1 ||
		record.Decisions[0].GetActor() != "director" || record.Decisions[0].GetSession() != contractTestHeadless {
		t.Fatalf("proposal attribution or version: %v", record)
	}
	return &v1.DeliveryDecideRequest{
		Contract: epicServiceID,
		Version:  f.proposal.Version,
		Plan:     1,
		Action:   "begin",
		Reason:   "Build as shown.",
	}
}

func (f deliveryFixture) stillProposed(t *testing.T) {
	t.Helper()
	agreement, err := f.store.Contract(t.Context(), epicServiceID)
	if err != nil || agreement.State != store.ContractProposed {
		t.Fatalf("agreement changed: %+v, %v", agreement, err)
	}
	rows, err := f.store.Epics(t.Context())
	if err != nil || len(rows) != 0 {
		t.Fatalf("partial executions: %+v, %v", rows, err)
	}
}

func (f deliveryFixture) prepare(t *testing.T) *v1.DeliveryRecord {
	t.Helper()
	cfg := ServeConfig{Delivery: f.store, Contracts: contractTestContracts(f.store), Epics: f.store, Host: "controller"}
	cfg.ProofStages = archiveService{}
	// A fresh service must be able to resume the committed start.
	if err := newDeliveryService(cfg).drainStarts(t.Context()); err != nil {
		t.Fatal(err)
	}
	r, err := f.store.Delivery(t.Context(), &v1.DeliveryGetRequest{Contract: epicServiceID})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDeliveryBeginPreparesAllRepositoriesThroughExecutionPath(t *testing.T) {
	f := newDeliveryFixture(t, false)
	begin := f.plan(t)
	f.stillProposed(t)
	response, err := f.owner.Decide(t.Context(), connect.NewRequest(begin))
	if err != nil {
		t.Fatal(err)
	}
	if got := response.Msg.GetRecord(); got.State != store.DeliveryPreparing || got.AcceptedPlan != 1 {
		t.Fatal(got)
	}
	if rows, err := f.store.Epics(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal("begin prepared work inline", err)
	}
	active := f.prepare(t)
	if active.GetAcceptedPlan() != 1 || active.GetState() != "active" || active.GetOwnerVersion() != 1 ||
		len(active.GetDecisions()) != 2 ||
		active.Decisions[1].GetActor() != "owner" {
		t.Fatalf("active agreement = %v", active)
	}
	for _, change := range f.proposal.Proposed.Changes {
		row, err := f.store.Epic(t.Context(), change.Id)
		if err != nil || row.Repository != change.Repository || row.Base != change.Base || row.Host != "controller" ||
			row.Steerer != contractTestHeadless ||
			row.Workflow.SHA256 == "" ||
			len(row.Gates) != 2 ||
			len(row.ReleaseSteps) != 2 ||
			len(row.Requirements) != 2 ||
			!row.Created.Equal(contractTestAt()) {
			t.Fatalf("execution %s = %+v, %v", change.Id, row, err)
		}
		read, err := f.client.Get(t.Context(), connect.NewRequest(&v1.DeliveryGetRequest{Change: change.Id}))
		if err != nil || !proto.Equal(active, read.Msg.GetRecord()) {
			t.Fatalf("by change: %v, %v", read, err)
		}
		progress := &v1.DeliveryGetRequest{Change: change.Id, Progress: true}
		live, err := f.client.Get(t.Context(), connect.NewRequest(progress))
		if err != nil || len(live.Msg.GetProgress()) == 0 || live.Msg.GetRecord() != nil || live.Msg.Reference != nil {
			t.Fatalf("live progress: %v, %v", live, err)
		}
		lines := strings.Join(live.Msg.GetProgress(), "\n")
		for _, r := range row.Requirements {
			if !strings.Contains(lines, "\n"+r.ID+" "+r.Text+"\n  no task covers it, before and candidate unknown") {
				t.Fatalf("no before and candidate entry for %s:\n%s", r.ID, lines)
			}
		}
		progress.Snapshot = "past"
		if _, err = f.client.Get(
			t.Context(),
			connect.NewRequest(progress),
		); connect.CodeOf(
			err,
		) != connect.CodeInvalidArgument {
			t.Fatalf("historical progress: %v", err)
		}
	}
	if _, err = f.owner.Decide(t.Context(), connect.NewRequest(begin)); err == nil {
		t.Fatal("repeat begin accepted")
	}
}

func TestDeliveryBeginCannotBypassStageOrStartOnlyFirstChange(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		f := newDeliveryFixture(t, blocked)
		if !blocked {
			f.proposal.Proposed.Changes[1].Host = "unknown"
		}
		begin := f.plan(t)
		_, err := f.owner.Decide(t.Context(), connect.NewRequest(begin))
		if blocked {
			if err == nil || !strings.Contains(err.Error(), "discovery is open") {
				t.Fatal(err)
			}
			f.stillProposed(t)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := f.prepare(
			t,
		); got.State != store.DeliveryPreparationFailed || got.AcceptedPlan != 1 ||
			!strings.Contains(got.Judgment, "host unknown") {
			t.Fatal(got)
		}
		if rows, err := f.store.Epics(t.Context()); err != nil || len(rows) != 0 {
			t.Fatal("partial start", err)
		}
	}
}

func TestDeliveryBeginKeepsExactlyTheNamedOpenSet(t *testing.T) {
	f := newDeliveryFixture(t, true)
	begin := f.plan(t)
	begin.Accepting = []string{"discovery"}
	if _, err := f.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	record, err := f.store.Contract(t.Context(), epicServiceID)
	if err != nil || len(record.States) != 2 || !record.States[1].Open.Discovery ||
		record.States[1].Words != begin.Reason {
		t.Fatalf("acceptance: %v, %v", record, err)
	}
}

func TestDeliveryDelegatedDecisionsDoNotInventOwnerWords(t *testing.T) {
	f := newDeliveryFixture(t, false)
	active := f.begin(t)
	for _, action := range []string{"reject", "accept"} {
		decision := connect.NewRequest(&v1.DeliveryDecideRequest{
			Contract: epicServiceID,
			Version:  1,
			Plan:     1,
			Action:   action,
			Reason:   "Existing delivery covers the original claim.",
		})
		headlessCaller(decision.Header())
		response, err := f.client.Decide(t.Context(), decision)
		if err != nil {
			t.Fatal(err)
		}
		record := response.Msg.GetRecord()
		last := record.GetDecisions()[len(record.GetDecisions())-1]
		if last.GetActor() != "director" || last.GetQuote() != "" || last.GetAction() != action ||
			record.GetOwnerBody() != active.GetOwnerBody() ||
			record.GetPlan().GetRevision() != 1 {
			t.Fatalf("delegated %s: %v", action, record)
		}
	}
}

func TestDeliveryIdentityComesOnlyFromResolvedCaller(t *testing.T) {
	f := newDeliveryFixture(t, false)
	begin := f.plan(t)
	for _, attempt := range []struct{ session, caller, action, quote string }{
		{"missing", "", "begin", ""}, {contractTestHeadless, "owner", "begin", ""},
		{contractTestPane, "", "begin", "I accept"}, {contractTestPane, "", "plan", ""},
		{contractTestHeadless, "", "judge", ""}, {"", "judge", "judge", ""},
		{contractTestHeadless, "", "begin", " "}, {"", "", "judge", ""},
		{contractTestHeadless, "", "begin", "Build both."}, {"", "", "begin", ""}, {"", "", "plan", ""},
	} {
		req := connect.NewRequest(
			&v1.DeliveryDecideRequest{Contract: epicServiceID, Version: 1, Plan: 1, Action: attempt.action,
				Reason: begin.Reason, Caller: attempt.caller, Quote: attempt.quote},
		)
		if attempt.session != "" {
			req.Header().Set(protocol.HeaderSession, attempt.session)
		}
		if _, err := f.client.Decide(t.Context(), req); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%+v: %v, want permission denied", attempt, err)
		}
	}
	spoof := connect.NewRequest(begin)
	spoof.Header().Set(protocol.HeaderOwnerLogin, "reader")
	spoof.Header().Set(clientinbox.HeaderDevice, "desk")
	if _, err := f.client.Decide(t.Context(), spoof); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("untrusted peer with genuine credentials: %v", err)
	}
	spoof.Header().Set(protocol.HeaderOwnerLogin, "wrong-login")
	if _, err := f.owner.Decide(t.Context(), spoof); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("forwarded login mismatched device: %v", err)
	}
	f.stillProposed(t)
}

func TestDeliveryDirectorRecordsOwnerBeginFromInbox(t *testing.T) {
	f := newDeliveryFixture(t, false)
	repo := proposedReference(t, f)
	ctx := t.Context()
	begin := f.plan(t)
	begin.Quote = "Agreed. Start this work."
	req := connect.NewRequest(begin)
	headlessCaller(req.Header())
	if _, err := f.client.Decide(ctx, req); err == nil {
		t.Fatal("accepted an unverified quote")
	}
	if refs := stepGitTestRun(t, repo, "for-each-ref", "refs/orrery/blueprints"); refs != "" {
		t.Fatalf("unverified quote kept refs: %s", refs)
	}
	body, err := proto.Marshal(
		&v1.ClientMessage{
			Id: "approval",
			Body: &v1.ClientMessage_Say{
				Say: &v1.SayRequest{Id: contractTestHeadless, About: deliveryDesign, Text: begin.Quote},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	at := contractTestAt().Unix() + 1
	if _, _, err = f.store.StoreClientMessage(
		ctx,
		store.ClientMessage{
			ID:        "approval",
			Device:    "desk",
			DeviceSeq: 1,
			Kind:      "say",
			Target:    "session:" + contractTestHeadless,
			Body:      body,
			Received:  at,
			State:     "delivered",
			StateAt:   at,
		},
	); err != nil {
		t.Fatal(err)
	}
	begin.Accepting = []string{"discovery"}
	if _, err = f.client.Decide(ctx, req); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("waiver accepted", err)
	}
	begin.Accepting = nil
	begin.Plan++
	if _, err = f.client.Decide(ctx, req); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatal("wrong plan", err)
	}
	begin.Plan--
	res, err := f.client.Decide(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Msg.Record
	if r.State != store.DeliveryPreparing || r.AcceptedPlan != 1 ||
		r.Decisions[1].Actor != store.StageMakerOwnerConversation ||
		r.Decisions[1].Session != contractTestHeadless ||
		!strings.Contains(r.Decisions[1].Reason, "approval") {
		t.Fatal(r)
	}
	if got := f.prepare(t); got.State != "active" {
		t.Fatal(got)
	}
	pruneReferences(t, repo, "original")
	checkReference(t, f, 2, "original")
}

func TestDeliveryPlanBasePinnedBeforeBegin(t *testing.T) {
	f := newDeliveryFixture(t, false)
	change := f.proposal.Proposed.Changes[0]
	want := change.Base
	change.Specification = strings.Replace(change.Specification, want, "main", 1)
	change.Base = "main"
	begin := f.plan(t)
	saved, err := f.store.Delivery(t.Context(), &v1.DeliveryGetRequest{Contract: epicServiceID})
	if err != nil {
		t.Fatal(err)
	}
	first := saved.GetPlan().GetChanges()[0]
	spec, err := store.DeliverySpecification(first)
	if err != nil || first.Base != want || spec.GetBase() != want {
		t.Fatalf("saved base %q, specification base %q, want %q: %v", first.Base, spec.GetBase(), want, err)
	}
	stepGitTestCommit(t, change.Repository, map[string]string{"README": "later\n"})
	if _, err := f.owner.Decide(t.Context(), connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	if got := f.prepare(t); got.State != "active" {
		t.Fatal(got.Judgment)
	}
	row, err := f.store.Epic(t.Context(), change.Id)
	if err != nil || row.Base != want {
		t.Fatalf("started at %q, want %q: %v", row.Base, want, err)
	}
}

func TestDeliveryPlanBaseUnknownRefusesWholeProposal(t *testing.T) {
	f := newDeliveryFixture(t, false)
	change := f.proposal.Proposed.Changes[1]
	change.Specification = strings.Replace(change.Specification, change.Base, "absent", 1)
	change.Base = "absent"
	req := connect.NewRequest(f.proposal)
	headlessCaller(req.Header())
	_, err := f.client.Decide(t.Context(), req)
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), change.Id) {
		t.Fatalf("want invalid base naming %s, got %v", change.Id, err)
	}
	saved, err := f.store.Delivery(t.Context(), &v1.DeliveryGetRequest{Contract: epicServiceID})
	if err != nil || saved.GetPlan().GetRevision() != 0 || len(saved.GetDecisions()) != 0 {
		t.Fatalf("invalid proposal recorded: %v, %v", saved, err)
	}
	f.stillProposed(t)
}
