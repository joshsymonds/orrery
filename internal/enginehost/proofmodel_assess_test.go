package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// assessProbe records every verifier start and returns one scripted answer. Reads come from stageProbe.
type assessProbe struct {
	stageProbe
	starts []StepStart
	answer string
}

func (p *assessProbe) Start(_ context.Context, start StepStart) (string, error) {
	if !start.ReadOnly || !start.Unjudged || start.Caller != (store.EpicCaller{}) ||
		checkStepSchema(start.Schema) != nil {
		return "", proof.ErrForbidden
	}
	p.starts = append(p.starts, start)
	return start.ID, nil
}

func (p *assessProbe) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	sub.Offer(store.StepRow{ID: ids[0], End: stepLoopEndDone, Result: p.answer})
	return sub, nil
}

type assessFixture struct {
	model       ProofModel
	probe       *assessProbe
	judgment    proof.Judgment
	expectation *proof.Record
}

// newAssessFixture binds an applicability request for one ordinary observation to its full citations, as
// proof.ApplicationEvidence.Citations orders them.
func newAssessFixture(answer string) *assessFixture {
	receiver := &v1.ProofRecord_Consumer{
		ConsumerId: "green",
		Phase:      "green",
		Slot:       proto.Uint32(0),
		Scope:      &v1.ProofRecord_Scope{Change: "yes", Repository: "repo", Candidate: "tip"},
	}
	source := proto.CloneOf(receiver)
	source.ConsumerId = "red"
	expect := func(id string, c *v1.ProofRecord_Consumer) *proof.Record {
		return &proof.Record{Id: id, Scope: c.Scope, Payload: &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer: c, Witness: "TestGreeting", Assertion: "prints hello", Member: "greeting",
			},
		}}
	}
	plain := func(id string) *proof.Record { return &proof.Record{Id: id, Scope: receiver.Scope} }
	obs := &proof.Record{Id: "obs", Scope: receiver.Scope, Payload: &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{ManifestId: "source-manifest", AttemptId: "attempt"},
	}}
	exp := expect("green \"exp\"", receiver)
	ev := proof.ApplicationEvidence{
		Source: proof.ApplicationSide{
			Declaration: plain("source-decl"), Obligation: plain("source-ob"),
			Expectation: expect("red-exp", source), Manifest: plain("source-manifest"),
		},
		Receiver: proof.ApplicationSide{
			Declaration: plain("green-decl"), Obligation: plain("green-ob"),
			Expectation: exp, Manifest: plain("green-manifest"),
		},
		Attempt:     plain("attempt"),
		Observation: obs,
	}
	req := &proof.Record{
		Id: "apply-green", RequestId: "apply-green", Actor: "session", Scope: receiver.Scope,
		Reason: "Judge this member independently for the receiving obligation.",
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				Source:             source,
				ObservationId:      "obs",
				SourceManifestId:   "source-manifest",
				ReceiverManifestId: "green-manifest",
				Required: &v1.ProofRecord_Coverage{
					Kind: "member", Basis: "prints hello", Members: []string{"greeting"},
				},
			}},
		}},
	}
	probe := &assessProbe{answer: answer}
	var access proof.Access
	access.Principal.ID = "session"
	return &assessFixture{
		model: ProofModel{
			Steps: probe, Reader: probe, Access: access,
			Start: StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
		},
		probe:       probe,
		judgment:    proof.Judgment{Request: req, Citations: ev.Citations()},
		expectation: exp,
	}
}

func (f *assessFixture) assess(t *testing.T) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	t.Helper()
	return f.model.AssessProof(t.Context(), f.judgment, f.expectation)
}

const assessApplies = `{"status":"done","reason":"same reviewed manifest","action":"SUCCEEDED","basis":"source-manifest covers greeting",` +
	`"execution":"SUCCEEDED","assertion":"FAILED","executionReason":"obs exited 1 after running TestGreeting",` +
	`"assertionReason":"TestGreeting printed before","reviewUncertainties":["second sample not read"]}`

// One verifier start answers applicability, execution and assertion for an ordinary observation.
func TestAssessProofJudgesCoverageAndVerdictInOneStart(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	decision, review, err := f.assess(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.probe.starts) != 1 {
		t.Fatalf("want one verifier start, got %d", len(f.probe.starts))
	}
	start := f.probe.starts[0]
	for _, want := range []string{"Compare both exact manifests", "Judge execution separately", "reviewUncertainties"} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("joint prompt lacks %q", want)
		}
	}
	lines := strings.Split(start.Prompt, "\n")
	own := slices.Index(lines, `Review expectation "green \"exp\""`)
	snapshot := slices.IndexFunc(lines, func(l string) bool {
		return strings.Contains(l, "Snapshot snap index ")
	})
	if own < 0 || snapshot < 0 || own > snapshot {
		t.Fatalf("expectation line %d must precede the snapshot line %d:\n%s", own, snapshot, start.Prompt)
	}
	if !strings.HasSuffix(start.Prompt, "\nEvidence null") || !strings.Contains(start.Prompt, "\nRequest ") {
		t.Fatalf("joint prompt must close with the applicability request and no evidence:\n%s", start.Prompt)
	}
	for _, c := range f.judgment.Citations {
		if !strings.Contains(start.Prompt, `"`+strings.ReplaceAll(c.Id, `"`, `\"`)+`"`) {
			t.Errorf("joint prompt omits citation %s", c.Id)
		}
	}

	app := decision.GetDecision().GetApplicability()
	receiver := f.judgment.Request.GetRequest().Receiver
	if decision.State != proofIntact || app.GetApplicable() != proofIntact || app.ObservationId != "obs" ||
		!proto.Equal(app.Receiver, receiver) || app.GetCoverage().GetBasis() != "source-manifest covers greeting" ||
		!slices.Equal(app.GetCoverage().GetMembers(), []string{"greeting"}) ||
		decision.GetDecision().RequestRecordId != "apply-green" || decision.Reason != "same reviewed manifest" {
		t.Fatalf("applicability decision: %v", decision)
	}
	if len(decision.Uncertainties) != 0 {
		t.Fatalf("review doubts reached applicability: %v", decision.Uncertainties)
	}
	if decision.Id != "apply-green/decision" || decision.RequestId != f.judgment.Request.RequestId ||
		!proto.Equal(decision.Scope, f.judgment.Request.Scope) {
		t.Fatalf("decision is not bound to its request: %v", decision)
	}

	if !proto.Equal(review.GetReceiver(), receiver) {
		t.Fatalf("review receiver: %v", review.GetReceiver())
	}
	for name, v := range map[string]*v1.ProofRecord_Verdict{
		"execution": review.GetExecution(),
		"assertion": review.GetAssertion(),
	} {
		if !slices.Equal(v.GetUncertainties(), []string{"second sample not read"}) ||
			!slices.Equal(v.GetObservationIds(), []string{"obs"}) ||
			!slices.Equal(v.GetExpectationIds(), []string{f.expectation.Id}) ||
			!slices.Equal(v.GetMembers(), []string{"greeting"}) {
			t.Errorf("%s verdict lost its binding or doubts: %v", name, v)
		}
	}
	if review.GetExecution().GetOutcome() != proofIntact ||
		review.GetExecution().GetReason() != "obs exited 1 after running TestGreeting" ||
		review.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
		review.GetAssertion().GetReason() != "TestGreeting printed before" {
		t.Fatalf("review outcomes: %v", review)
	}
}

// Missing applicability records no verdict, and the verifier must say so in both outcomes.
func TestAssessProofMissingCoverageRecordsNoVerdict(t *testing.T) {
	t.Parallel()
	const missing = `{"status":"done","reason":"receiver manifest differs in toolchain","action":"MISSING","basis":"go1.25 against go1.26",` +
		`"execution":"MISSING","assertion":"MISSING","executionReason":"not applicable here","assertionReason":"not applicable here",` +
		`"reviewUncertainties":[]}`
	f := newAssessFixture(missing)
	decision, review, err := f.assess(t)
	if err != nil {
		t.Fatal(err)
	}
	if review != nil {
		t.Fatalf("missing coverage produced a verdict: %v", review)
	}
	if decision.State != proofMissing || decision.GetDecision().GetApplicability().GetApplicable() != proofMissing ||
		!slices.Contains(decision.Uncertainties, "receiver manifest differs in toolchain") {
		t.Fatalf("missing decision: %v", decision)
	}

	for _, outcome := range []string{"SUCCEEDED", "FAILED", "CONTRADICTORY"} {
		f := newAssessFixture(strings.Replace(missing, `"execution":"MISSING"`, `"execution":"`+outcome+`"`, 1))
		if _, _, err := f.assess(t); !errors.Is(err, proof.ErrInvalid) {
			t.Errorf("accepted execution %s without applicability: %v", outcome, err)
		}
		f = newAssessFixture(strings.Replace(missing, `"assertion":"MISSING"`, `"assertion":"`+outcome+`"`, 1))
		if _, _, err := f.assess(t); !errors.Is(err, proof.ErrInvalid) {
			t.Errorf("accepted assertion %s without applicability: %v", outcome, err)
		}
	}
}

// An applicable observation may still fail, contradict or lack the assertion. Each is a completed review.
func TestAssessProofApplicableNegativeVerdicts(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"FAILED", "CONTRADICTORY", "MISSING"} {
		answer := strings.Replace(assessApplies, `"assertion":"FAILED"`, `"assertion":"`+outcome+`"`, 1)
		answer = strings.Replace(answer, `"execution":"SUCCEEDED"`, `"execution":"`+outcome+`"`, 1)
		f := newAssessFixture(answer)
		decision, review, err := f.assess(t)
		if err != nil || decision.State != proofIntact ||
			review.GetExecution().GetOutcome() != proofOutcome(outcome) ||
			review.GetAssertion().GetOutcome() != proofOutcome(outcome) {
			t.Errorf("%s: %v %v %v", outcome, decision, review, err)
		}
	}
}

// A mocked step skips schema validation, so the method itself refuses what the schema forbids.
func TestAssessProofRejectsMalformedAnswers(t *testing.T) {
	t.Parallel()
	var full map[string]any
	if err := json.Unmarshal([]byte(assessApplies), &full); err != nil {
		t.Fatal(err)
	}
	edit := func(key string, value any) string {
		answer := maps.Clone(full)
		if value == nil {
			delete(answer, key)
		} else {
			answer[key] = value
		}
		data, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, answer := range map[string]string{
		"blank reason":                edit("reason", " "),
		"blank basis":                 edit("basis", ""),
		"missing basis":               edit("basis", nil),
		"blank execution reason":      edit("executionReason", "\t"),
		"blank assertion reason":      edit("assertionReason", ""),
		"unknown action":              edit("action", "OK"),
		"unknown execution":           edit("execution", "SKIPPED"),
		"unknown assertion":           edit("assertion", "PASSED"),
		"missing review doubts":       edit("reviewUncertainties", nil),
		"blank review doubt":          edit("reviewUncertainties", []string{" "}),
		"top-level uncertainties":     edit("uncertainties", []string{}),
		"top-level doubts on success": edit("uncertainties", []string{"different host"}),
		"not done":                    edit("status", "working"),
	} {
		f := newAssessFixture(answer)
		decision, review, err := f.assess(t)
		if !errors.Is(err, proof.ErrInvalid) || decision != nil || review != nil {
			t.Errorf("%s: accepted %v %v %v", name, decision, review, err)
		}
	}

	// A request that already lists unresolved gaps can only be MISSING.
	f := newAssessFixture(assessApplies)
	f.judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	if _, _, err := f.assess(t); !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("accepted success over unresolved request gaps: %v", err)
	}
}

// The host binds every identity before any model starts.
func TestAssessProofBindsExpectationBeforeAsking(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*assessFixture){
		"no expectation": func(f *assessFixture) { f.expectation = nil },
		"uncited expectation": func(f *assessFixture) {
			f.expectation = proto.CloneOf(f.expectation)
			f.expectation.Id = "other-exp"
		},
		"edited expectation": func(f *assessFixture) {
			f.expectation = proto.CloneOf(f.expectation)
			f.expectation.GetExpectation().Witness = "TestOther"
		},
		"source expectation": func(f *assessFixture) { f.expectation = f.judgment.Citations[2] },
		"other receiver": func(f *assessFixture) {
			f.judgment.Request.GetRequest().Receiver = proto.CloneOf(f.judgment.Request.GetRequest().Receiver)
			f.judgment.Request.GetRequest().Receiver.ConsumerId = "blue"
		},
		"unrequired member": func(f *assessFixture) {
			f.judgment.Request.GetRequest().GetApplicability().Required.Members = []string{"farewell"}
		},
		"blank assertion": func(f *assessFixture) {
			f.expectation.GetExpectation().Assertion = " "
		},
		"uncited observation": func(f *assessFixture) {
			f.judgment.Request.GetRequest().GetApplicability().ObservationId = "other-obs"
		},
		"observation is not one": func(f *assessFixture) {
			f.judgment.Citations[5] = &proof.Record{Id: "obs"}
		},
		"review request": func(f *assessFixture) {
			f.judgment.Request.GetRequest().Operation = &v1.ProofRecord_Request_Review{
				Review: &v1.ProofRecord_Review{
					ObservationIds: []string{"obs"},
					ExpectationIds: []string{f.expectation.Id},
				},
			}
		},
	} {
		f := newAssessFixture(assessApplies)
		mutate(f)
		decision, review, err := f.assess(t)
		if !errors.Is(err, proof.ErrInvalid) || decision != nil || review != nil || len(f.probe.starts) != 0 {
			t.Errorf("%s: %v %v %v starts=%d", name, decision, review, err, len(f.probe.starts))
		}
	}

	f := newAssessFixture(assessApplies)
	f.judgment.Request.Actor = "someone else"
	if _, _, err := f.assess(t); !errors.Is(err, proof.ErrForbidden) || len(f.probe.starts) != 0 {
		t.Fatalf("unbound actor: %v starts=%d", err, len(f.probe.starts))
	}
}

// The joint return schema keeps applicability doubts out and asks for review doubts separately.
func TestAssessProofReturnSchema(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	if _, _, err := f.assess(t); err != nil {
		t.Fatal(err)
	}
	schema := f.probe.starts[0].Schema
	var parsed struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal([]byte(schema), &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed.Properties["uncertainties"]; ok || slices.Contains(parsed.Required, "uncertainties") {
		t.Fatalf("joint schema asks for top-level uncertainties: %s", schema)
	}
	for _, want := range []string{
		"status", "reason", "action", "basis", "execution", "assertion",
		"executionReason", "assertionReason", "reviewUncertainties",
	} {
		if !slices.Contains(parsed.Required, want) {
			t.Errorf("joint schema does not require %s", want)
		}
	}
	if err := validateReturn(schema, json.RawMessage(assessApplies)); err != nil {
		t.Fatal(err)
	}
	const doubts = `"reviewUncertainties":["second sample not read"]`
	for name, edit := range map[string][2]string{
		"top-level uncertainties": {doubts, `"uncertainties":[],` + doubts},
		"missing review doubts":   {"," + doubts, ""},
		"review doubts not array": {`["second sample not read"]`, `"second sample not read"`},
		"unknown execution":       {`"execution":"SUCCEEDED"`, `"execution":"SKIPPED"`},
		"unknown action":          {`"action":"SUCCEEDED"`, `"action":"FAILED"`},
	} {
		answer := strings.Replace(assessApplies, edit[0], edit[1], 1)
		if answer == assessApplies || validateReturn(schema, json.RawMessage(answer)) == nil {
			t.Errorf("schema accepted %s", name)
		}
	}

	gapped := newAssessFixture(strings.Replace(assessApplies, `"action":"SUCCEEDED"`, `"action":"MISSING"`, 1))
	gapped.judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	_, _, _ = gapped.assess(t)
	if len(gapped.probe.starts) != 1 ||
		validateReturn(gapped.probe.starts[0].Schema, json.RawMessage(assessApplies)) == nil {
		t.Fatal("schema offered SUCCEEDED over unresolved request gaps")
	}
}

func TestAssessProofOutstandingWithNoVerdictDetails(t *testing.T) {
	t.Parallel()
	const missing = `{"status":"done","reason":"receiver toolchain is unknown","action":"MISSING","basis":"",
        "execution":"MISSING","assertion":"MISSING","executionReason":"","assertionReason":"","reviewUncertainties":[]}`
	f := newAssessFixture(missing)
	f.judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	decision, verdicts, err := f.assess(t)
	if err != nil || decision.GetState() != proofMissing || verdicts != nil ||
		!slices.Contains(decision.GetUncertainties(), "receiver toolchain is unknown") {
		t.Errorf("lost coverage gap: decision %v verdicts %v error %v", decision, verdicts, err)
	}
	schema := f.probe.starts[0].Schema
	if err := validateReturn(schema, json.RawMessage(missing)); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"execution", "assertion"} {
		wrong := strings.Replace(missing, `"`+field+`":"MISSING"`, `"`+field+`":"FAILED"`, 1)
		if validateReturn(schema, json.RawMessage(wrong)) == nil {
			t.Errorf("offered a %s verdict for unresolved coverage", field)
		}
	}
}

type reviewWrites struct {
	*proofReplay
	records []*proof.Record
}

func (w *reviewWrites) AppendAuthorizedProofs(
	ctx context.Context,
	a proof.Access,
	in proof.Append,
) (proof.Receipt, error) {
	w.records = in.Records
	return w.proofReplay.AppendAuthorizedProofs(ctx, a, in)
}

func TestAssessProofFilesAttributionAndDoubts(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	decision, pair, err := f.assess(t)
	if err != nil {
		t.Fatal(err)
	}
	obs := f.judgment.Citations[5]
	applied := applicationResult(f.judgment.Request, decision, proof.ApplicationEvidence{Observation: obs})
	writes := &reviewWrites{proofReplay: newProofReplay()}
	writes.host.Ledger = writes
	d := runDriver{host: writes.host, auth: writes.auth}
	owner := proof.Ownership{Receiver: pair.Receiver, Expectation: f.expectation}
	application := applicationRecords(f.judgment.Request, decision, applied, obs.Id, "")
	pending := &pendingReview{records: application, pair: pair}
	if err := d.review(t.Context(), owner, obs, applied, pending); err != nil {
		t.Fatal(err)
	}
	if len(writes.records) != len(application)+3 {
		t.Fatalf("review wrote %d records", len(writes.records))
	}
	req, result := writes.records[len(application)], writes.records[len(application)+2]
	if !strings.Contains(req.Reason, decision.Id) || req.GetRequest().GetReview().GetApplicabilityId() != applied.Id {
		t.Errorf("missing joint judgment attribution: %v", req)
	}
	for _, want := range []*proof.Record{applied, result} {
		got, err := writes.ProofDelivery(t.Context(), d.auth, req.Scope.Change, want.RequestId)
		if err != nil || !proto.Equal(got, want) {
			t.Fatalf("replay of %q: got %q, want %q, error %v", want.RequestId, got.GetId(), want.Id, err)
		}
	}
	recorded := result.GetResult().GetReview()
	if len(applied.Uncertainties) != 0 || !slices.Equal(result.Uncertainties, []string{"second sample not read"}) ||
		cleanVerdict(
			recorded.GetExecution(),
		) || recorded.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
		!proto.Equal(recorded, pair) {
		t.Fatalf("wrong application or verdicts: %v %v", applied, result)
	}
}

func TestAssessProofStageAuthority(t *testing.T) {
	t.Parallel()
	activation, err := proof.FreezeActivation(proof.ActivationSpec{
		Actor: "session", Authority: "pin", Change: "yes", Task: "T1", Slot: proto.Uint32(0),
		Candidate: "new-tip", ExecutionBase: "new-tip", AgreementBase: "agreed", TaskStage: TaskBaseline,
	})
	if err != nil {
		t.Fatal(err)
	}
	model := &newAssessFixture(assessApplies).model
	app := ProofApplicability{Model: model}
	d := runDriver{host: &ProofCoordinator{Services: ProofRunServices{Model: model}}}
	for _, stage := range []string{TaskWitness, TaskCandidate, TaskBaseline, TaskGate} {
		d.auth.Access.Stage = proof.StageKey{Stage: stage}
		if d.canAssessTogether(app) {
			t.Errorf("joint review for unbound %q", stage)
		}
		d.auth.Access.Stage.Activation = activation
		want := stage == TaskBaseline || stage == TaskGate
		if d.canAssessTogether(app) != want {
			t.Errorf("unexpected assessor for %q", stage)
		}
	}
	app.Model = &newAssessFixture(assessApplies).model
	if d.canAssessTogether(app) {
		t.Fatal("combined separate responders")
	}
}

// A bare-base capture can accurately show a test is absent. Only the later
// witness has the overlaid test that can demonstrate the attributable failure.
func TestAssessmentLocatesBaselineBeforeRequest(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{TaskBaseline, TaskGate} {
		f := newAssessFixture(assessApplies)
		f.judgment.Stage.Stage = stage
		if _, _, err := f.assess(t); err != nil {
			t.Fatal(err)
		}
		instruction, _, _ := strings.Cut(f.probe.starts[0].Prompt, "\nRequest ")
		if strings.Contains(instruction, "bare execution base") != (stage == TaskBaseline) {
			t.Errorf("stage %s: misplaced baseline instructions", stage)
		}
	}
}
