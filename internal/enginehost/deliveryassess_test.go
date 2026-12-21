package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// deskProbe stands in for the controller's rendezvous. It records who asked and what was answered.
type deskProbe struct {
	mu      sync.Mutex
	page    AssessmentPage
	refuse  error
	asked   []string
	answers []string
	// refreshes counts the times the service told waiting assessments a delivery may have moved.
	refreshes int
	// between runs while the read waits, after its first look at the delivered combination.
	between func(context.Context) error
}

func (p *deskProbe) Refresh() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshes++
}

func (p *deskProbe) refreshed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refreshes
}

// Outstanding reads the delivered combination twice, as a read that waited once does, and records the second.
func (p *deskProbe) Outstanding(
	ctx context.Context, director, contract string, current Combination,
) (AssessmentPage, error) {
	if _, _, err := current(ctx); err != nil {
		return AssessmentPage{}, err
	}
	if p.between != nil {
		if err := p.between(ctx); err != nil {
			return AssessmentPage{}, err
		}
	}
	snapshot, verifying, err := current(ctx)
	if err != nil {
		return AssessmentPage{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, fmt.Sprintf("%s %s %s %t", director, contract, snapshot, verifying))
	return p.page, nil
}

func (p *deskProbe) Answer(_ context.Context, director, contract, request string, answer json.RawMessage) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers = append(p.answers, director+" "+contract+" "+request+" "+string(answer))
	return p.refuse
}

type assessCase struct {
	record   *v1.DeliveryRecord
	store    *store.Store
	probe    *deskProbe
	delivery orreryv1connect.DeliveryClient
	proofs   orreryv1connect.ProofsClient
}

func newAssessCase(t *testing.T, installed bool) assessCase {
	t.Helper()
	// The RPC fixture accepts a normal two-Change policy. It installs the
	// assessment service explicitly below, independently of daemon startup.
	f := newDeliveryFixture(t, false)
	ctx := t.Context()
	f.proposal.Proposed.Changes[1].After = nil
	active := f.begin(t)
	for _, change := range active.GetPlan().GetChanges() {
		if err := f.store.EndEpic(ctx, change.Id, "done", "shipped", nil, contractTestAt()); err != nil {
			t.Fatal(err)
		}
	}
	read, err := f.client.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{Contract: epicServiceID}))
	if err != nil {
		t.Fatal(err)
	}
	if read.Msg.GetRecord().GetState() != store.PhaseVerifying {
		t.Fatalf("shipped delivery is %q", read.Msg.GetRecord().GetState())
	}
	c := assessCase{record: read.Msg.GetRecord(), store: f.store, probe: &deskProbe{}}
	cfg := ServeConfig{Delivery: f.store, Contracts: contractTestContracts(f.store), Epics: f.store, Host: "controller"}
	if installed {
		cfg.Assessments = c.probe
	}
	server := httptest.NewServer(NewHandler(cfg))
	t.Cleanup(server.Close)
	c.delivery = orreryv1connect.NewDeliveryClient(server.Client(), server.URL)
	c.proofs = orreryv1connect.NewProofsClient(server.Client(), server.URL)
	return c
}

func (c assessCase) read(ctx context.Context, session string) (*v1.ProofsGetResponse, error) {
	req := connect.NewRequest(&v1.ProofsGetRequest{
		Version: proof.Version,
		Root:    &v1.ProofsGetRequest_Contract{Contract: &v1.ProofRecord_Agreement{Contract: epicServiceID}},
		Selector: &v1.ProofsGetRequest_Context{
			Context: &v1.ProofsGetRequest_ContextSelector{Section: AssessmentSection},
		},
	})
	req.Header().Set(protocol.HeaderSession, session)
	page, err := c.proofs.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	return page.Msg, nil
}

func (c assessCase) answer(ctx context.Context, session, body string) (*v1.DeliveryRecord, error) {
	req := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID, Version: c.record.GetVersion(), Plan: c.record.GetPlan().GetRevision(),
		PendingSeq: c.record.GetPendingSeq(), Action: "assess", Reason: "Read the cited run.", Body: body,
	})
	req.Header().Set(protocol.HeaderSession, session)
	got, err := c.delivery.Decide(ctx, req)
	if err != nil {
		return nil, err
	}
	return got.Msg.GetRecord(), nil
}

func outstandingRequest() *proof.Record {
	return &proof.Record{
		Id: "apply-R1", RequestId: "apply-R1", Actor: contractTestHeadless, Version: proof.Version,
		Scope: &v1.ProofRecord_Scope{Change: "search", Candidate: "tip"},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: &v1.ProofRecord_Consumer{Requirement: "R1", Obligation: "accepted-claim"},
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				ObservationId: "obs",
			}},
		}},
	}
}

// Only the Design's working Director reads what is addressed to it, in its own session.
func TestDirectorReadsOutstandingAssessments(t *testing.T) {
	c := newAssessCase(t, true)
	ctx := t.Context()
	request := outstandingRequest()
	c.probe.page = AssessmentPage{Assessments: []OutstandingAssessment{{
		Request: request, Citations: []string{"obs", "exp"}, Prompt: "Judge the run.\nEvidence null",
		Schema: `{"type":"object"}`,
	}}}
	if _, err := c.read(ctx, contractTestPane); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("another conversation read the Director's assessments: %v", err)
	}
	if len(c.probe.asked) != 0 {
		t.Fatalf("refused read reached the controller: %v", c.probe.asked)
	}
	page, err := c.read(ctx, contractTestHeadless)
	if err != nil {
		t.Fatal(err)
	}
	if want := contractTestHeadless + " " + epicServiceID + " " + c.record.GetSnapshot() + " true"; len(
		c.probe.asked) != 1 ||
		c.probe.asked[0] != want {
		t.Fatalf("asked %v, want %q", c.probe.asked, want)
	}
	entries := page.GetContext().GetEntries()
	if page.GetVersion() != proof.Version || page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_PENDING ||
		!strings.Contains(page.GetContext().GetReason(), "action=assess") || len(entries) != 1 {
		t.Fatalf("page: %v", page)
	}
	e := entries[0]
	if e.GetKey() != "apply-R1" || !proto.Equal(e.GetRecord(), request) ||
		!proto.Equal(e.GetConsumer(), request.GetRequest().GetReceiver()) ||
		strings.Join(e.GetRelatedKeys(), ",") != "obs,exp" ||
		e.GetAvailability() != v1.ProofRecord_OUTCOME_PENDING ||
		e.GetReason() != "Return schema {\"type\":\"object\"}\nJudge the run.\nEvidence null" {
		t.Fatalf("entry: %v", e)
	}

	c.probe.page = AssessmentPage{}
	page, err = c.read(ctx, contractTestHeadless)
	if err != nil || len(page.GetContext().GetEntries()) != 0 ||
		page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("collected: %v %v", page, err)
	}
	c.probe.page = AssessmentPage{Gap: "claim R1: recipe exited 2"}
	page, err = c.read(ctx, contractTestHeadless)
	if err != nil || page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_UNAVAILABLE ||
		!strings.Contains(page.GetContext().GetReason(), "claim R1: recipe exited 2") {
		t.Fatalf("gap: %v %v", page, err)
	}
}

// The assessment page has typed fields for the request and citations. Only a standalone verifier needs those
// serialized into its prompt as well. Keep the schema, pinned index and continuation instructions on every question.
func TestAssessmentEntryCarriesRequestAndCitationsOnce(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	question, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation)
	if err != nil {
		t.Fatal(err)
	}
	page := assessmentResponse(
		&v1.ProofsGetResponse{Version: proof.Version, Context: &v1.ProofsGetResponse_ContextPage{}},
		nil,
		AssessmentPage{Assessments: []OutstandingAssessment{question}},
	)
	data, err := protojson.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("one assessment page: %d JSON bytes", len(data))
	entries := page.GetContext().GetEntries()
	if len(entries) != 1 {
		t.Fatalf("entries: %v", entries)
	}
	e := entries[0]
	request := f.judgment.Request
	if e.GetKey() != request.GetId() || !proto.Equal(e.GetRecord(), request) ||
		!proto.Equal(e.GetConsumer(), request.GetRequest().GetReceiver()) ||
		!slices.Equal(e.GetRelatedKeys(), question.Citations) {
		t.Fatalf("entry lost the request, receiver or citations: %v", e)
	}
	reason := e.GetReason()
	if !strings.HasPrefix(reason, "Return schema "+question.Schema+"\n") ||
		!strings.Contains(reason, "Snapshot snap index ") {
		t.Fatal("missing schema or pinned index")
	}
	for _, line := range []string{"\nRequest ", "\nCitations "} {
		if strings.Contains(reason, line) {
			t.Errorf("question repeats the structured %sline", strings.TrimPrefix(line, "\n"))
		}
	}
	if n := strings.Count(reason, proof.PageRule(request.GetScope().GetChange())); n != 1 {
		t.Errorf("question has %d continuation instructions, want one", n)
	}
}

// A read that no collection can answer returns at once and says why, instead of waiting for nothing: no collection is
// running for the delivery, or the delivery stopped verifying while the read waited.
func TestDirectorReadSaysWhenNothingCollects(t *testing.T) {
	c := newAssessCase(t, true)
	ctx := t.Context()
	c.probe.page = AssessmentPage{Idle: true}
	page, err := c.read(ctx, contractTestHeadless)
	if err != nil || len(page.GetContext().GetEntries()) != 0 ||
		page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_UNAVAILABLE ||
		!strings.Contains(page.GetContext().GetReason(), "No collection") ||
		!strings.Contains(page.GetContext().GetReason(), "plan_get") {
		t.Fatalf("idle: %v %v", page, err)
	}
	c.probe.page = AssessmentPage{Closed: true}
	page, err = c.read(ctx, contractTestHeadless)
	if err != nil || len(page.GetContext().GetEntries()) != 0 ||
		page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_NOT_APPLICABLE ||
		!strings.Contains(page.GetContext().GetReason(), "plan_get") {
		t.Fatalf("closed: %v %v", page, err)
	}
}

// Each look at the delivered combination checks the reader's authority again. When the Design's working conversation
// moves to another session while a read waits, the read is refused instead of returning what is addressed to the
// Director.
func TestDirectorReadRechecksAuthority(t *testing.T) {
	c := newAssessCase(t, true)
	ctx := t.Context()
	c.probe.page = AssessmentPage{Assessments: []OutstandingAssessment{{
		Request: outstandingRequest(), Prompt: "Judge the run.", Schema: `{"type":"object"}`,
	}}}
	c.probe.between = func(ctx context.Context) error {
		return c.store.ContinueDesign(ctx, c.record.GetDesign(), contractTestPane, contractTestAt())
	}
	if page, err := c.read(ctx, contractTestHeadless); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("a read whose reader lost authority while it waited: %v %v", page, err)
	}
	if len(c.probe.asked) != 0 {
		t.Fatalf("the controller answered a read without authority: %v", c.probe.asked)
	}
}

// Only the working Director answers, only after Begin, and only with one request and its answer.
func TestDirectorAnswersAnAssessment(t *testing.T) {
	c := newAssessCase(t, true)
	ctx := t.Context()
	const answer = `{"status":"done","reason":"ran"}`
	body := `{"request":"apply-R1","answer":` + answer + `}`
	if _, err := c.answer(ctx, contractTestPane, body); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("another conversation answered: %v", err)
	}
	for name, bad := range map[string]string{
		"empty":          ``,
		"no request":     `{"answer":` + answer + `}`,
		"no answer":      `{"request":"apply-R1"}`,
		"answer string":  `{"request":"apply-R1","answer":"done"}`,
		"unknown field":  `{"request":"apply-R1","answer":` + answer + `,"verdict":"holds"}`,
		"trailing value": body + `{}`,
		"duplicate":      `{"request":"other",` + body[1:],
		"wrong case":     strings.Replace(body, "request", "Request", 1),
		"stray closer":   body + "]",
	} {
		if _, err := c.answer(ctx, contractTestHeadless, bad); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(c.probe.answers) != 0 {
		t.Fatalf("refused answers reached the controller: %v", c.probe.answers)
	}
	record, err := c.answer(ctx, contractTestHeadless, body)
	if err != nil {
		t.Fatal(err)
	}
	if record.GetContract() != epicServiceID || len(record.GetDecisions()) != len(c.record.GetDecisions()) {
		t.Fatalf("an assessment changed the agreement's decisions: %v", record)
	}
	if want := contractTestHeadless + " " + epicServiceID + " apply-R1 " + answer; len(c.probe.answers) != 1 ||
		c.probe.answers[0] != want {
		t.Fatalf("answers %v, want %q", c.probe.answers, want)
	}
	for refusal, code := range map[error]connect.Code{
		proof.ErrNotFound:  connect.CodeNotFound,
		proof.ErrInvalid:   connect.CodeInvalidArgument,
		proof.ErrForbidden: connect.CodePermissionDenied,
	} {
		c.probe.refuse = refusal
		if _, err = c.answer(ctx, contractTestHeadless, body); connect.CodeOf(err) != code {
			t.Errorf("%v: %v", refusal, err)
		}
	}
}

// A decision that ends verification wakes no collection, so once it commits the service tells every waiting assessment
// to check it is still current. A refused decision and an answered assessment move nothing and tell it nothing.
func TestDeliveryDecisionRefreshesWaitingAssessments(t *testing.T) {
	c := newAssessCase(t, true)
	ctx := t.Context()
	judge := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID, Version: c.record.GetVersion(), Plan: c.record.GetPlan().GetRevision(),
		Action: "judge", Reason: "Need joint evidence.", Snapshot: c.record.GetSnapshot(),
		Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R1", Verdict: "undetermined", Reason: "Need observation."},
			{Requirement: "R2", Verdict: "undetermined", Reason: "Need observation."},
		},
	})
	judge.Header().Set(protocol.HeaderSession, contractTestPane)
	if _, err := c.delivery.Decide(ctx, judge); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("another conversation judged: %v", err)
	}
	if _, err := c.answer(ctx, contractTestHeadless, `{"request":"apply-R1","answer":{}}`); err != nil {
		t.Fatal(err)
	}
	if n := c.probe.refreshed(); n != 0 {
		t.Fatalf("a refusal or an assessment refreshed the desk %d times", n)
	}
	judge.Header().Set(protocol.HeaderSession, contractTestHeadless)
	response, err := c.delivery.Decide(ctx, judge)
	if err != nil {
		t.Fatal(err)
	}
	if state := response.Msg.GetRecord().GetState(); state != "needs_work" {
		t.Fatalf("judged delivery is %q", state)
	}
	if n := c.probe.refreshed(); n != 1 {
		t.Fatalf("the committed decision refreshed the desk %d times, want 1", n)
	}
}

// Production controllers address no assessments to the Director, and say so.
func TestDirectorAssessmentsUnavailableWithoutDesk(t *testing.T) {
	c := newAssessCase(t, false)
	ctx := t.Context()
	if _, err := c.read(ctx, contractTestHeadless); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("read: %v", err)
	}
	if _, err := c.answer(ctx, contractTestHeadless, `{"request":"apply-R1","answer":{}}`); connect.CodeOf(
		err) != connect.CodeUnavailable {
		t.Fatalf("answer: %v", err)
	}
}
