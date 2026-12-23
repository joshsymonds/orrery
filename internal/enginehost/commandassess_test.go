package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandProbe serves the retained outputs and the authorized task item, and ends its verifier step as told.
type commandProbe struct {
	assessProbe
	outputs map[string]string
	epic    store.ChangeRow
	end     string
	ended   store.StepRow
}

func (p *commandProbe) ReadProofs(
	ctx context.Context, a proof.Access, q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	selector := q.GetArtifact()
	if selector == nil {
		return p.assessProbe.ReadProofs(ctx, a, q)
	}
	if selector.ObservationId != "obs" || q.GetChange() != "yes" {
		return nil, proof.ErrNotFound
	}
	return &v1.ProofsGetResponse{Version: proof.Version, Artifact: []byte(p.outputs[selector.Output.Name])}, nil
}

func (p *commandProbe) Epic(_ context.Context, id string) (store.ChangeRow, error) {
	if id != "yes" {
		return store.ChangeRow{}, proof.ErrForbidden
	}
	return p.epic, nil
}

func (p *commandProbe) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	start := p.starts[len(p.starts)-1]
	p.ended = store.StepRow{
		ID: ids[0], End: p.end, Result: p.answer, Reason: "no terminal results returned", Epic: start.Epic,
		ReadOnly: true, Unjudged: true, Revision: start.Revision,
	}
	sub := NewStepSubscription(ids)
	sub.Offer(p.ended)
	return sub, nil
}

func (p *commandProbe) Step(_ context.Context, id string) (store.StepRow, error) {
	if p.ended.ID != id {
		return store.StepRow{}, store.ErrNoStep
	}
	return p.ended, nil
}

const commandRed = `{"status":"done","reason":"same reviewed manifest","action":"SUCCEEDED","basis":"green-manifest covers greeting",` +
	`"execution":"FAILED","assertion":"SUCCEEDED","executionReason":"exit 1 after running TestGreeting",` +
	`"assertionReason":"TestGreeting failed on its own assertion","reviewUncertainties":[],"recovery":"",` +
	`"relevant":true,"unweakened":true,"testOnly":true,"observed":"--- FAIL: TestGreeting (0.00s)"}`

const commandGreen = `{"status":"done","reason":"same reviewed manifest","action":"SUCCEEDED","basis":"green-manifest covers greeting",` +
	`"execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"exit 0",` +
	`"assertionReason":"TestGreeting passed","reviewUncertainties":[],"recovery":"",` +
	`"relevant":true,"unweakened":true,"observed":"--- PASS: TestGreeting (0.00s)"}`

type commandAssessment struct {
	*assessFixture
	probe *commandProbe
	spec  proof.ActivationSpec
}

// newCommandAssessment binds one complete Task observation: a red run at the base with the solution's test overlaid, or
// the green run at the solution.
func newCommandAssessment(t *testing.T, stage string) *commandAssessment {
	t.Helper()
	red := stage == TaskWitness
	f := &commandAssessment{assessFixture: newAssessFixture("")}
	item := evidence.Item{
		Kind: evidence.KindTest, Tests: []string{"greeting_test.go"}, Conclusion: "prints hello",
		Capture: []string{"go", "test", "-run", "^TestGreeting$"},
	}
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	receiver := f.judgment.Request.GetRequest().Receiver
	receiver.Task, receiver.TaskVersion, receiver.TaskTry = "T1", 1, 1
	receiver.Requirement, receiver.Obligation, receiver.Expectation = "R1", "claims/R1", "claims/R1/primary"
	receiver.Scope.Candidate, receiver.Phase = "tip", evidence.PhaseGreen
	exit, state, line, answer := 0, proofIntact, "--- PASS: TestGreeting (0.00s)", commandGreen
	if red {
		receiver.Scope.Candidate, receiver.Phase = "base", evidence.PhaseRed
		exit, state, line, answer = 1, v1.ProofRecord_OUTCOME_FAILED, "--- FAIL: TestGreeting (0.00s)", commandRed
	}
	claimed := proto.CloneOf(receiver)
	claimed.Scope.Candidate, claimed.Phase = "base", evidence.PhaseRed
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	f.spec = proof.ActivationSpec{
		Actor: "session", Authority: "pin", Change: "yes", Task: "T1", TaskVersion: 1, Try: 1, Slot: receiver.Slot,
		TaskStage: stage, Requirement: "R1", Candidate: receiver.Scope.Candidate, ExecutionBase: "base",
		AgreementBase: "agreed", Solution: "tip", EvidenceDigest: digest, ClaimBasis: proof.Defect,
		Claim: &proof.ClaimExpectation{
			Receiver: claimed, ItemDigest: digest, Conclusion: item.Conclusion,
			Assertion: "TestGreeting fails before the fix and passes after it", Tests: []string{"TestGreeting"},
		},
	}
	if red {
		f.spec.Overlay = []*v1.ProofRecord_Overlay{
			{Path: "greeting_test.go", Operation: "modified", Mode: "100644", Sha256: digest},
		}
	} else {
		f.spec.Witness = "witness/decision"
	}
	output := func(name, text string) *v1.ProofRecord_Output {
		return &v1.ProofRecord_Output{
			Run: "run", Kind: "artifact", Name: name, Size: proto.Int64(int64(len(text))), Integrity: proofIntact,
			Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
		}
	}
	report := "=== RUN   TestGreeting\n" + line + "\n"
	command, err := json.Marshal(map[string]any{"argv": item.Capture, "exitCode": exit})
	if err != nil {
		t.Fatal(err)
	}
	outputs := []*v1.ProofRecord_Output{output("claim-stdout", report), output("claim-command", string(command))}
	obs, attempt, manifest := f.judgment.Citations[5], f.judgment.Citations[4], f.judgment.Citations[9]
	obs.Payload = &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{
		ManifestId: manifest.Id, AttemptId: attempt.Id, ExitCode: proto.Int32(0), Integrity: proofIntact,
		Members: []*v1.ProofRecord_Member{
			{Name: "greeting", Witness: "TestGreeting", State: state, Reason: "go test reported", Outputs: outputs},
		},
	}}
	attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: &v1.ProofRecord_Attempt{
		AttemptId: attempt.Id, Generation: 1, ManifestId: manifest.Id, Run: "run",
	}}
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{
		Argv: []string{"collect"}, ActualOverlays: f.spec.Overlay,
	}}
	for _, record := range f.judgment.Citations {
		record.Scope = receiver.Scope
	}
	// The stage reserved this attempt itself, so source and receiver coincide.
	f.judgment.Citations[3] = manifest
	app := f.judgment.Request.GetRequest().GetApplicability()
	app.Source, app.SourceManifestId = receiver, manifest.Id
	f.expectation.GetExpectation().Consumer = receiver
	activation, err := proof.FreezeActivation(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	f.judgment.Stage = proof.StageKey{Stage: stage, Activation: activation}
	f.probe = &commandProbe{
		assessProbe: assessProbe{answer: answer}, end: stepLoopEndDone,
		outputs: map[string]string{"claim-stdout": report, "claim-command": string(command)},
		epic:    store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1, Version: 1, Evidence: item}}},
	}
	f.model.Steps, f.model.Reader = f.probe, f.probe
	f.model.Start.Revision = receiver.Scope.Candidate
	return f
}

// One verifier start per side answers applicability, execution and assertion against that side's own report.
func TestCommandAssessmentAsksOnce(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{TaskWitness, TaskCandidate} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newCommandAssessment(t, stage)
			decision, pair, err := f.assess(t)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.probe.starts) != 1 {
				t.Fatalf("want one verifier start, got %d", len(f.probe.starts))
			}
			execution, flipped := `"execution":"SUCCEEDED"`, `"execution":"FAILED"`
			want := proofIntact
			if stage == TaskWitness {
				execution, flipped = flipped, execution
				want = v1.ProofRecord_OUTCOME_FAILED
			}
			if decision.GetDecision().GetApplicability().GetApplicable() != proofIntact ||
				pair.GetExecution().GetOutcome() != want || pair.GetAssertion().GetOutcome() != proofIntact ||
				!strings.Contains(pair.GetAssertion().GetReason(), "; observed --- ") {
				t.Fatalf("decision %v verdicts %v", decision, pair)
			}
			start := f.probe.starts[0]
			if start.Revision != "tip" {
				t.Errorf("verifier reads %q, not the solution", start.Revision)
			}
			for _, text := range []string{
				"Compare both exact manifests", "Judge execution separately", "\nReview expectation ",
				"reviewUncertainties", "Inner command exit ", "=== RUN   TestGreeting",
				"TestGreeting fails before the fix",
			} {
				if !strings.Contains(start.Prompt, text) {
					t.Errorf("joint prompt lacks %q", text)
				}
			}
			if strings.Contains(start.Prompt, "entry in uncertainties") {
				t.Error("joint prompt names a field its schema refuses")
			}
			if (stage == TaskWitness) != strings.Contains(start.Prompt, "Set testOnly") {
				t.Error("overlay question asked on the wrong side")
			}
			if err := validateReturn(start.Schema, json.RawMessage(f.probe.answer)); err != nil {
				t.Fatal(err)
			}
			for name, edit := range map[string][2]string{
				"exit contradicting the command": {execution, flipped},
				"no applicability reason":        {`"reason":"same reviewed manifest",`, ""},
				"no relevance":                   {`"relevant":true,`, ""},
				"no quote":                       {`,"observed":"--- `, `,"quoted":"--- `},
			} {
				bad := strings.Replace(f.probe.answer, edit[0], edit[1], 1)
				if bad == f.probe.answer || validateReturn(start.Schema, json.RawMessage(bad)) == nil {
					t.Errorf("schema accepted %s", name)
				}
			}
		})
	}
}

func TestCommandAssessmentRestart(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{TaskWitness, TaskCandidate} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newCommandAssessment(t, stage)
			first, verdicts, err := f.assess(t)
			if err != nil {
				t.Fatal(err)
			}
			next := newCommandAssessment(t, stage)
			next.probe.ended = f.probe.ended
			next.probe.starts = f.probe.starts
			again, pair, err := next.assess(t)
			if err != nil || !proto.Equal(first, again) || !proto.Equal(verdicts, pair) || len(next.probe.starts) != 1 {
				t.Fatalf("same question started %d verifiers, error %v", len(next.probe.starts), err)
			}
			review := commandReview(next.judgment.Request, next.expectation)
			issue := &TaskAssessmentError{Request: review.Id, Stage: stage, Observations: []string{"obs"}}
			ctx := context.WithValue(t.Context(), taskAssessmentKey{}, issue)
			_, _, err = next.model.AssessProof(ctx, next.judgment, next.expectation)
			if err != nil || len(next.probe.starts) != 2 {
				t.Fatalf("rejected answer reused, error %v", err)
			}
		})
	}
}
