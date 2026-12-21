package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type stageProbe struct {
	proof.UnavailableRuns
	mu      sync.Mutex
	offers  map[string]proof.RunAuthority
	prompts []string
	schema  string
	judged  int
	answer  string
}

func (p *stageProbe) Offer(_ context.Context, a proof.RunAuthority, sets []proof.MemberSet) ([]proof.RunWork, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := sets[0].RequestID
	p.offers[id] = a
	if id == "broken" {
		return nil, proof.ErrUnavailable
	}
	return []proof.RunWork{{Source: sets[0]}}, nil
}

func (*stageProbe) ReadProofs(
	_ context.Context,
	a proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if a.Principal.ID != "session" {
		return nil, proof.ErrForbidden
	}
	page := &v1.ProofsGetResponse{
		Version:  proof.Version,
		Snapshot: "snap",
		Context:  new(v1.ProofsGetResponse_ContextPage),
	}
	if q.GetContext().GetSection() == "history" && q.Snapshot == "snap" {
		page.Context.Entries = []*v1.ProofsGetResponse_Entry{
			{Fact: &v1.ProofsGetResponse_Entry_History{History: &v1.ProofsGetResponse_History{
				Failure: "partial run", Cost: &v1.ProofRecord_Cost{CpuMicros: proto.Int64(1717)}}}},
		}
	}
	return page, nil
}

func (p *stageProbe) Start(_ context.Context, start StepStart) (string, error) {
	if !start.Unjudged {
		p.judged++
	}
	if !start.ReadOnly || checkStepSchema(start.Schema) != nil || start.Caller != (store.EpicCaller{}) {
		return "", proof.ErrForbidden
	}
	p.prompts = append(p.prompts, start.Prompt)
	p.schema = start.Schema
	p.answer = `{"status":"done","action":"reuse","reason":"same inputs","observation":"obs","basis":"covered","uncertainties":[]}`
	switch {
	case strings.Contains(start.Schema, `"choices"`):
		p.answer = `{"status": "done", "choices": [{"index": 1, "action": "skip", "reason": "proposal", "basis": "covered", "observation": "obs", "uncertainties": []}, {"index": 2, "action": "reuse", "reason": "proposal", "basis": "covered", "observation": "obs", "uncertainties": []}, {"index": 3, "action": "reuse", "reason": "proposal", "basis": "covered", "observation": "obs", "uncertainties": []}, {"index": 4, "action": "reuse", "reason": "proposal", "basis": "covered", "observation": "obs", "uncertainties": []}]}`
	case strings.Contains(start.Schema, `"observed"`):
		p.answer = `{"status":"done","execution":"FAILED","assertion":"CONTRADICTORY","executionReason":"exit 1","assertionReason":"unclear","recovery":"rerun this member","observed":"count=1","relevant":true,"unweakened":true,"uncertainties":[]}`
	case strings.Contains(start.Prompt, "Compare both exact manifests"):
		p.answer = `{"status":"done","reason":"matching sources","action":"SUCCEEDED","basis":"same measured inputs"}`
	case strings.Contains(start.Prompt, "recover-"):
		p.answer = `{"status":"done","reason":"retain measured member","action":"replace","uncertainties":[]}`
		if !strings.Contains(start.Schema, `"replace"`) {
			p.answer = `{"status":"done","reason":"lost while finishing","action":"lost","uncertainties":[]}`
		}
	case strings.Contains(start.Prompt, "/review"):
		p.answer = `{"status":"done","reason":"member observed","execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"exit","assertionReason":"same report","uncertainties":[]}`
	case strings.Contains(start.Prompt, "mandatory/select"):
		p.answer = `{"status":"done","action":"skip","reason":"cheap","observation":"","basis":"","uncertainties":[]}`
	case strings.Contains(start.Prompt, "broken/select"):
		p.answer = "{}"
	}
	return "judge", nil
}

func (p *stageProbe) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	sub.Offer(store.StepRow{ID: ids[0], End: stepLoopEndDone, Result: p.answer})
	return sub, nil
}

func stageFixture(id string, p *proofReplay) StageMember {
	c := proto.CloneOf(p.work.Owners[0].Receiver)
	c.ConsumerId = id
	c.Phase = "green"
	exp := proto.CloneOf(p.work.Owners[0].Expectation)
	exp.Id = id + "-exp"
	exp.GetExpectation().Consumer = c
	ob := &v1.ProofRecord_Obligation{Consumer: c, Required: id == "mandatory", ExpectationIds: []string{exp.Id}}
	record := &proof.Record{Id: id, Payload: &v1.ProofRecord_Obligation_{Obligation: ob}}
	if id == "late" {
		ob.AfterRelease = true
	}
	ex := proto.CloneOf(p.work.Source.Execution)
	ex.Consumers = []*v1.ProofRecord_Consumer{c}
	set := proof.MemberSet{
		RequestID: id,
		Inputs:    proof.ResolvedInputs{InputRequest: proof.InputRequest{Receiver: c}},
		Execution: ex,
	}
	prior := proof.RecordedObservation{
		Attempt: &proof.Record{
			Id:      p.work.Attempt.AttemptId,
			Payload: &v1.ProofRecord_Attempt_{Attempt: p.work.Attempt},
		},
		Observation: p.work.Observations[0],
	}
	return StageMember{Set: set, Obligation: record, Expectation: exp, Prior: []proof.RecordedObservation{prior}}
}

func TestProofStageDecisions(t *testing.T) {
	replay := newProofReplay()
	probe := &stageProbe{offers: map[string]proof.RunAuthority{}}
	t.Cleanup(func() {
		if probe.judged != 0 {
			t.Errorf("requested a generic step judge for %d typed proof decisions", probe.judged)
		}
	})
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	replay.check = func(_ proof.RunAuthority, _, _ string, c *v1.ProofRecord_Consumer) error {
		if c.ConsumerId == "drift" {
			return proof.ErrStale
		}
		return nil
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "check", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "integration", Gate: "suite"}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Gate: key.Gate, Scope: proof.Scope{Phases: []string{"green"}}},
		Floor:   kinds.SelectionFloor{Independent: []string{"control"}},
	}
	for _, id := range []string{"mandatory", "late", "prior", "drift", "control", "broken"} {
		in.Members = append(in.Members, stageFixture(id, replay))
	}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: probe}
	out, err := driver.Drive(t.Context(), replay.auth, key, in)
	if !errors.Is(err, proof.ErrUnavailable) || len(out) != 6 {
		t.Fatal(out, err)
	}
	if len(probe.prompts) == 0 || !strings.Contains(probe.prompts[0], "1717") ||
		!strings.Contains(probe.prompts[0], "partial run") ||
		!strings.Contains(probe.prompts[0], proof.Priorities) {
		t.Fatal(probe.prompts)
	}
	if out[1].Choice.State != v1.ProofRecord_OUTCOME_NOT_APPLICABLE || out[1].Choice.Reason == "" ||
		len(out[1].Work) != 0 {
		t.Fatal(out[1])
	}
	if out[2].Choice.Action != "reuse" ||
		out[2].Review.GetResult().GetReview().GetAssertion().GetActor() != "session" ||
		out[3].Gap == "" ||
		replay.calls != 2 {
		t.Fatal(out, replay.calls)
	}
	if len(probe.offers) != 4 || len(out[0].Work) != 1 || len(out[3].Work) != 1 ||
		!probe.offers["control"].Independent ||
		probe.offers["control"].FreshnessID == "" ||
		out[5].Gap == "" {
		t.Fatal(probe.offers, out)
	}
	for i, m := range in.Members {
		result := replay.filed[m.Set.RequestID+"/select"]
		if result.GetActor() != "session" || out[i].Choice.State == proofIntact ||
			!proto.Equal(result.GetResult().GetSelection().Dispositions[0], out[i].Choice) {
			t.Fatal(result)
		}
	}

	t.Run("selective recovery", func(t *testing.T) {
		replay.work.Remaining = []string{"missing"}
		driver := runDriver{host: replay.host, auth: replay.auth, work: replay.work}
		err := driver.recover(t.Context(), "partial failure")
		prompt := probe.prompts[len(probe.prompts)-1]
		if !strings.Contains(prompt, "same manifest") || strings.Contains(prompt, "Compare cumulative changes") ||
			!strings.Contains(prompt, "planner") {
			t.Error("wrong recovery prompt")
		}
		records := replay.recovered.Records
		if !errors.Is(err, proof.ErrUnavailable) || len(records) != 4 ||
			records[1].GetDecision().GetRecovery().GetInstructions() != "retain measured member" ||
			!slices.Equal(records[3].GetRequest().GetExecution().GetMembers(), []string{"missing"}) ||
			!slices.Equal(records[0].GetRequest().GetRecovery().GetObservationIds(), []string{"obs"}) {
			t.Fatal(records, err)
		}
	})

	t.Run("structured applicability and witness dissent", func(t *testing.T) {
		model := ProofModel{
			Steps:  probe,
			Reader: probe,
			Access: replay.auth.Access,
			Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
		}
		member := in.Members[2]
		source := member.Prior[0]
		owner := member.Set.Inputs.Receiver
		run := runDriver{auth: replay.auth, work: replay.work}
		req, err := run.applicationRequest(
			proof.Ownership{Receiver: owner, Request: run.execution(member.Set), Expectation: member.Expectation},
			source.Observation,
		)
		if err != nil {
			t.Fatal(err)
		}
		decision, err := model.Decide(t.Context(), proof.Judgment{Request: req})
		app := decision.GetDecision().GetApplicability()
		if err != nil || !proto.Equal(app.GetReceiver(), owner) || app.ObservationId != "obs" ||
			app.Applicable != proofIntact ||
			app.Coverage.Basis != "same measured inputs" {
			t.Fatal(decision, err)
		}
		req.GetRequest().Operation = &v1.ProofRecord_Request_Review{
			Review: &v1.ProofRecord_Review{
				ObservationIds: []string{"obs"},
				ExpectationIds: []string{member.Expectation.Id},
			},
		}
		reply, err := model.Review(
			t.Context(),
			proof.ReviewInput{
				Request: req,
				Witness: &proof.WitnessContext{Basis: proof.Defect},
				Assertions: []proof.Assertion{
					{Receiver: owner, Expectation: member.Expectation.GetExpectation(), Observations: member.Prior},
				},
			},
		)
		if err != nil || len(reply.Recovery) != 1 || reply.Recovery[0].AttemptId != "attempt" ||
			!proto.Equal(reply.Recovery[0].Consumers[0], owner) ||
			reply.Verdicts[0].Assertion.Outcome != v1.ProofRecord_OUTCOME_CONTRADICTORY {
			t.Fatal(reply, err)
		}
	})
}

func TestReviewUncertainties(t *testing.T) {
	t.Parallel()
	replay := newProofReplay()
	member := stageFixture("release", replay)
	probe := &inventoryProbe{
		stageProbe: &stageProbe{},
		answerJSON: `{"status":"done","reason":"member observed","execution":"SUCCEEDED","assertion":"SUCCEEDED",
			"executionReason":"exit 0","assertionReason":"member passed","uncertainties":["missing coverage"]}`,
	}
	model := ProofModel{
		Steps: probe, Reader: probe, Access: replay.auth.Access,
		Start: StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	obs := member.Prior[0].Observation
	req := &proof.Record{
		Id: "release/review", Actor: "session", Scope: member.Set.Inputs.Receiver.Scope,
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: member.Set.Inputs.Receiver,
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
				ObservationIds: []string{obs.Id}, ExpectationIds: []string{member.Expectation.Id},
			}},
		}},
	}
	record, err := model.Decide(t.Context(), proof.Judgment{
		Request: req, Citations: []*proof.Record{obs, member.Expectation},
	})
	if err != nil {
		t.Fatal(err)
	}
	pair := record.GetDecision().GetReview()
	for _, verdict := range []*v1.ProofRecord_Verdict{pair.GetExecution(), pair.GetAssertion()} {
		if verdict.GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED ||
			!slices.Equal(verdict.Uncertainties, []string{"missing coverage"}) {
			t.Fatalf("review lost the unresolved uncertainty: %v", verdict)
		}
	}
	for _, want := range []string{"unresolved", "blocks release", "uncertainties", "non-blocking caveats in reason"} {
		if !strings.Contains(probe.prompts[0], want) {
			t.Errorf("review prompt lacks %q", want)
		}
	}
}

// A verifier put a caveat about host placement in uncertainties while ruling
// SUCCEEDED. CheckDecision must reject that combination. Catch it while the
// verifier can still correct its answer, before the proof driver loses a turn.
func TestApplicabilityReturnContract(t *testing.T) {
	req := &proof.Record{Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Operation: &v1.ProofRecord_Request_Applicability{Applicability: new(v1.ProofRecord_Applicability)},
	}}}
	schema, err := proofSchema("action basis", req)
	if err != nil {
		t.Fatal(err)
	}
	req.Uncertainties = []string{"missing witness"}
	gapped, err := proofSchema("action basis", req)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		answer string
		want   bool
	}{
		{"contradictory success", `{"status":"done","action":"SUCCEEDED","basis":"same inputs","reason":"applies","uncertainties":["different host"]}`, false},
		{"unknown action", `{"status":"done","action":"OK","basis":"same inputs","reason":"applies"}`, false},
		{"explained success", `{"status":"done","action":"SUCCEEDED","basis":"same inputs","reason":"different host has no bearing on this clock test"}`, true},
		{"outstanding", `{"status":"done","action":"MISSING","basis":"different inputs","reason":"host matters for this test"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateReturn(schema, []byte(tc.answer)); (err == nil) != tc.want {
				t.Fatalf("want accepted=%t, got %v", tc.want, err)
			}
			if err := validateReturn(gapped, []byte(tc.answer)); (err == nil) != (tc.name == "outstanding") {
				t.Fatalf("request with unresolved gap: %v", err)
			}
		})
	}
}

// TestSelectionJudgePromptFollowsPages drives a selection judgment through the real stage driver and checks that the
// prompt tells the judge how to follow the index and history pages it embeds: the page size, the context sections and
// the continuation.
func TestSelectionJudgePromptFollowsPages(t *testing.T) {
	replay := newProofReplay()
	probe := &inventoryProbe{
		stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}},
		answerJSON: `{"status":"done","choices":[{"index":2,"action":"run","reason":"second reason","uncertainties":[],"basis":"","separateSample":false,"observation":""},{"index":1,"action":"run","reason":"first reason","uncertainties":[],"basis":"","separateSample":false,"observation":""}]}`,
	}
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{stageFixture("first", replay), stageFixture("second", replay)},
	}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: probe}
	if _, err = driver.Drive(t.Context(), replay.auth, key, in); err != nil || len(probe.prompts) != 1 {
		t.Fatalf("want one selection judgment: prompts=%d err=%v", len(probe.prompts), err)
	}
	for _, want := range []string{"pageSize=5", "context=history page below", "continuation"} {
		if !strings.Contains(probe.prompts[0], want) {
			t.Fatalf("selection judge prompt lacks %q to follow its embedded pages: %s", want, probe.prompts[0])
		}
	}
}

// selectionRequest is a selection request carrying one obligation, the shape DecideSelections judges.
func selectionRequest(id string) proof.Judgment {
	return proof.Judgment{Request: &proof.Record{
		Id: id,
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Operation: &v1.ProofRecord_Request_Selection{Selection: &v1.ProofRecord_Selection{
				ObligationIds: []string{"ob-" + id},
			}},
		}},
	}}
}

// TestSelectionChoicesSchemaHasNoBatchUncertainties checks that a choices answer asks for doubts on each row only. A
// batch-level uncertainties field would spread one row's doubt to every selection, so the schema must reject it, while
// the single-selection schema keeps its own verdict field.
func TestSelectionChoicesSchemaHasNoBatchUncertainties(t *testing.T) {
	req := &proof.Record{Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Operation: &v1.ProofRecord_Request_Selection{Selection: &v1.ProofRecord_Selection{}},
	}}}
	schema, err := proofSchema("choices", req)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err = json.Unmarshal([]byte(schema), &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed.Properties["uncertainties"]; ok || slices.Contains(parsed.Required, "uncertainties") {
		t.Fatalf("choices schema still asks for batch uncertainties: %s", schema)
	}
	rowDoubt := `{"index":1,"action":"run","reason":"r","separateSample":false,"observation":"","basis":"","uncertainties":["cost unknown"]}`
	clean := `{"index":2,"action":"reuse","reason":"r","separateSample":false,"observation":"o","basis":"b","uncertainties":[]}`
	for _, tc := range []struct {
		name   string
		answer string
		want   bool
	}{
		{"extra wrapper", `{"status":"done","reason":"inventory","choices":[` + clean + `]}`, false},
		{"row-specific doubts", `{"status":"done","choices":[` + rowDoubt + `,` + clean + `]}`, true},
		{"batch doubt", `{"status":"done","uncertainties":["cost unknown"],"choices":[` + rowDoubt + `,` + clean + `]}`, false},
		{"row without doubts", `{"status":"done","choices":[{"index":1,"action":"run","reason":"r","separateSample":false,"observation":"","basis":""}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateReturn(schema, []byte(tc.answer)); (err == nil) != tc.want {
				t.Fatalf("want accepted=%t, got %v", tc.want, err)
			}
		})
	}

	single, err := proofSchema(actionField+" observation basis", req)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal([]byte(single), &parsed); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(parsed.Required, "uncertainties") {
		t.Fatalf("single selection lost its verdict uncertainties: %s", single)
	}
}

// TestSelectionRowDoubtsStayOnTheirRow decodes a row-specific answer and checks that each doubt lands only on the row
// that holds it.
func TestSelectionRowDoubtsStayOnTheirRow(t *testing.T) {
	js := []proof.Judgment{selectionRequest("a"), selectionRequest("b")}
	js[1].Citations = []*proof.Record{
		{Id: "o", Payload: &v1.ProofRecord_Observation_{Observation: new(v1.ProofRecord_Observation)}},
	}
	var answer proofAnswer
	raw := `{"status":"done","reason":"inventory","choices":[` +
		`{"index":1,"action":"run","reason":"first","observation":"","basis":"","uncertainties":["cost unknown"]},` +
		`{"index":2,"action":"reuse","reason":"second","observation":"o","basis":"b","uncertainties":[]}]}`
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	out := answer.selections(js)
	first := out[0].GetDecision().GetSelection().GetDispositions()
	second := out[1].GetDecision().GetSelection().GetDispositions()
	if len(first) != 1 || len(second) != 1 ||
		!slices.Equal(first[0].Uncertainties, []string{"cost unknown"}) || len(second[0].Uncertainties) != 0 {
		t.Fatalf("doubts leaked across rows: %v", out)
	}
}

// TestSelectionLegacyGlobalDoubtStillPropagates keeps the conservative path: an answer that actually carries a
// batch-level doubt still reaches every row that answers it, next to that row's own doubts.
func TestSelectionLegacyGlobalDoubtStillPropagates(t *testing.T) {
	js := []proof.Judgment{selectionRequest("a"), selectionRequest("b")}
	js[1].Citations = []*proof.Record{
		{Id: "o", Payload: &v1.ProofRecord_Observation_{Observation: new(v1.ProofRecord_Observation)}},
	}
	var answer proofAnswer
	raw := `{"status":"done","reason":"inventory","uncertainties":["sharing unverified"],"choices":[` +
		`{"index":1,"action":"run","reason":"first","observation":"","basis":"","uncertainties":["cost unknown"]},` +
		`{"index":2,"action":"reuse","reason":"second","observation":"o","basis":"b","uncertainties":[]}]}`
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	out := answer.selections(js)
	first := out[0].GetDecision().GetSelection().GetDispositions()[0].Uncertainties
	second := out[1].GetDecision().GetSelection().GetDispositions()[0].Uncertainties
	if !slices.Equal(first, []string{"cost unknown", "sharing unverified"}) ||
		!slices.Equal(second, []string{"sharing unverified"}) {
		t.Fatalf("legacy global doubt not propagated: first=%v second=%v", first, second)
	}
}

// TestSelectionPromptPlacesDoubtsPerRow checks that the batch judge is told where doubts go, what forces an independent
// run, when evidence may be shared, and that the fresh, independent and hidden readers and hard floors stay in force.
func TestSelectionPromptPlacesDoubtsPerRow(t *testing.T) {
	replay := newProofReplay()
	probe := &inventoryProbe{
		stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}},
		answerJSON: `{"status":"done","choices":[{"index":1,"action":"run","reason":"first","observation":"","basis":"","uncertainties":[]},{"index":2,"action":"run","reason":"second","observation":"","basis":"","uncertainties":[]}]}`,
	}
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{stageFixture("first", replay), stageFixture("second", replay)},
	}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: probe}
	if _, err = driver.Drive(t.Context(), replay.auth, key, in); err != nil || len(probe.prompts) != 1 {
		t.Fatalf("want one selection judgment: prompts=%d err=%v", len(probe.prompts), err)
	}
	if strings.Contains(probe.prompts[0], "top-level reason") {
		t.Error("prompt still asks for a batch reason")
	}
	for _, want := range []string{
		"Uncertainties are per row",
		"Put every substantive unresolved risk on each row it affects",
		"a risk shared by several rows goes on all of them",
		"Give a cost you cannot know and other non-blocking context in reason, not in uncertainties",
		"forces an independent run",
		"Where the evidence is compatible, you may share one observation",
		"Fresh, independent and hidden readers and the hard floors of the request stay in force",
	} {
		if !strings.Contains(probe.prompts[0], want) {
			t.Fatalf("selection judge prompt lacks %q: %s", want, probe.prompts[0])
		}
	}
}

// A review decides two outcomes. Reject unsupported answers while the verifier
// can correct them. A negative verdict is still a completed review.
func TestProofReviewReturnOutcomes(t *testing.T) {
	const review = `{"status":"done","reason":"checked both","uncertainties":[],"execution":"FAILED","assertion":"CONTRADICTORY","executionReason":"exit 1","assertionReason":"conflicting observations"}`
	const finding = `,"observed":"","relevant":false,"testOnly":true,"unweakened":true,"resolved":false,"recovery":""}`
	for fields, answer := range map[string]string{
		reviewFields: review,
		reviewFields + " observed relevant testOnly unweakened resolved recovery": strings.Replace(strings.TrimSuffix(review, "}"), `"reason":"checked both",`, "", 1) + finding,
	} {
		schema, err := proofSchema(fields, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateReturn(schema, []byte(answer)); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []string{
			strings.Replace(answer, "FAILED", "SKIPPED", 1),
			strings.Replace(answer, "CONTRADICTORY", "OK", 1),
		} {
			if err := validateReturn(schema, []byte(invalid)); err == nil {
				t.Errorf("accepted unsupported review outcome in %s", invalid)
			}
		}
	}
}

// Identify the claim before the witness runs. Its assertion is prose, but an
// invented basis would be carried into later attempts with no way to use it.
func TestClaimBasisReturnContract(t *testing.T) {
	schema, err := proofSchema("assertion tests literal basis", nil)
	if err != nil {
		t.Fatal(err)
	}
	const answer = `{"status":"done","reason":"test describes the defect","uncertainties":[],"assertion":"missing load stays unknown","tests":["TestLoad"],"literal":"","basis":"defect"}`
	if err := validateReturn(schema, []byte(answer)); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(answer, `"defect"`, `"unspecified"`, 1)
	if err := validateReturn(schema, []byte(bad)); err == nil {
		t.Fatal("accepted an unknown claim basis")
	}
}

func TestRecoveryNoUnresolvedOwner(t *testing.T) {
	t.Parallel()
	r := newProofReplay()
	probe := &stageProbe{}
	r.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: r.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	r.work.Remaining = []string{"missing"}
	r.work.Owners = r.work.Owners[:1]
	r.work.Owners[0].Members = []string{"done"}
	d := runDriver{host: r.host, auth: r.auth, work: r.work}
	err := d.recover(t.Context(), "failed while finishing")
	if len(probe.prompts) != 1 || strings.Contains(probe.schema, `"replace"`) ||
		strings.Contains(probe.prompts[0], "replace reruns") ||
		!strings.Contains(probe.schema, `"lost"`) {
		t.Fatalf("wrong choices with no attached work left: %v, schema %s", err, probe.schema)
	}
}
