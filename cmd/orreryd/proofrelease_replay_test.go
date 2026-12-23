package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// returnedReviews keeps each release review it starts in the Change's own steps, where the next controller finds it.
// Every review returns the candidate to its Engineer.
type returnedReviews struct {
	facts  *releaseFactsFake
	answer string
	starts []string
}

func (*returnedReviews) PromptFrame(context.Context, enginehost.StepStart) (string, string, error) {
	return "", "", nil
}

func (r *returnedReviews) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	r.starts = append(r.starts, start.ID)
	r.facts.attempt.Steps = append(r.facts.attempt.Steps, store.StepRow{
		ID: start.ID, ReadOnly: start.ReadOnly, Unjudged: start.Unjudged, Role: start.Role, Agent: start.Agent,
		Epic: start.Epic, Task: start.Task, Workspace: start.Workspace, Revision: start.Revision, Schema: start.Schema,
		Prompt: start.Prompt, Started: time.Unix(int64(len(r.starts)), 0), End: proofStepDone, Result: r.answer,
	})
	return start.ID, nil
}

func (r *returnedReviews) Step(_ context.Context, id string) (store.StepRow, error) {
	for _, row := range r.facts.attempt.Steps {
		if row.ID == id {
			return row, nil
		}
	}
	return store.StepRow{}, store.ErrNoStep
}

func (r *returnedReviews) Subscribe(ctx context.Context, ids []string) (*enginehost.StepSubscription, error) {
	row, err := r.Step(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	sub := enginehost.NewStepSubscription(ids)
	sub.Offer(row)
	return sub, nil
}

func (*returnedReviews) ReadProofs(
	context.Context, proof.Access, *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	return &v1.ProofsGetResponse{
		Version: proof.Version, Snapshot: "snap", Context: new(v1.ProofsGetResponse_ContextPage),
	}, nil
}

// returnAnswer is a complete review of duties that returns the candidate on one blocking finding.
func returnAnswer(t *testing.T, duties []enginehost.ReleaseDuty) string {
	t.Helper()
	type fields map[string]any
	challenge := func(source, duty string, blocking bool) fields {
		return fields{
			"source": source, "duty": duty, "challenge": "Does it greet?", "finding": "It prints goodbye.",
			"blocking": blocking, "claims": []int{1},
		}
	}
	sources := []string{"agreement", "risk", "destination", "before-after"}
	challenges := make([]fields, 0, len(sources)+len(duties)-1)
	for i, source := range sources {
		challenges = append(challenges, challenge(source, duties[0].Name, i == 0))
	}
	for _, d := range duties[1:] {
		challenges = append(challenges, challenge("risk", d.Name, false))
	}
	data, err := json.Marshal(fields{
		"status": "done", "reason": "The greeting is wrong.", "returnToEngineer": true, "challenges": challenges,
		"claims": []fields{{
			"index": 1, "action": "SUCCEEDED", "basis": "manifest covers the claim", "reason": "same manifest",
			"execution": "SUCCEEDED", "assertion": "FAILED", "executionReason": "exited 0",
			"assertionReason": "it prints goodbye", "reviewUncertainties": []string{},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func returnClaim(t *testing.T, spec proof.ActivationSpec) enginehost.ReleaseClaim {
	t.Helper()
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	scope := &v1.ProofRecord_Scope{Change: spec.Change, Candidate: spec.Candidate}
	receiver := &v1.ProofRecord_Consumer{
		ConsumerId: "release/greeting", Obligation: "greeting", Phase: "check", Slot: proto.Uint32(0), Scope: scope,
	}
	expectation := &proof.Record{Id: "expectation", Scope: scope, Payload: &v1.ProofRecord_Expectation_{
		Expectation: &v1.ProofRecord_Expectation{Consumer: receiver, Member: "greeting", Assertion: "prints hello"},
	}}
	observation := &proof.Record{Id: "observation", Scope: scope, Payload: &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{ManifestId: "manifest", AttemptId: "attempt"},
	}}
	request := &proof.Record{
		Id: "apply-greeting", RequestId: "apply-greeting", Actor: spec.Actor, Scope: scope, Reason: "Judge it.",
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				Source:             receiver,
				ObservationId:      observation.Id,
				SourceManifestId:   "manifest",
				ReceiverManifestId: "manifest",
				Required: &v1.ProofRecord_Coverage{
					Kind:    "member",
					Basis:   "greeting",
					Members: []string{"greeting"},
				},
			}},
		}},
	}
	return enginehost.ReleaseClaim{
		Judgment: proof.Judgment{
			Stage:   proof.StageKey{Activation: activation, Stage: "release"},
			Request: request, Citations: []*proof.Record{expectation, observation},
		},
		Expectation: expectation,
	}
}

// returnedRelease is a commissioned release whose reviewer finished its return before the controller stopped.
type returnedRelease struct {
	facts *releaseFactsFake
	steps *returnedReviews
	spec  proof.ActivationSpec
	first *enginehost.CandidateCorrectionError
}

// ask judges the release as a controller that has just started does: it reads the brief again and asks for the review.
// During runs while the answer is awaited.
func (r *returnedRelease) ask(t *testing.T, during func()) error {
	t.Helper()
	review := &releaseReview{stages: &productionStages{}, facts: r.facts}
	brief, _ := briefOf(t, review, r.spec)
	if !brief.Commissioned {
		t.Fatal("an intervention took correction away from the responsible Engineer")
	}
	if r.steps.answer == "" {
		r.steps.answer = returnAnswer(t, brief.Duties)
	}
	model := enginehost.ProofModel{
		Steps: r.steps, Reader: r.steps, Reviewer: "definition",
		Access: proof.Access{Principal: proof.Principal{Kind: "session", ID: r.spec.Actor}},
		Start: reviewerStart(enginehost.StepStart{
			Agent: "verifier", Epic: r.spec.Change, Workspace: "repo", Revision: r.spec.Candidate,
			Caller: store.EpicCaller{Session: r.spec.Actor},
		}, r.spec),
	}
	_, err := review.judge(t.Context(), r.spec, brief, []enginehost.ReleaseClaim{returnClaim(t, r.spec)},
		func(
			ctx context.Context, brief enginehost.ReleaseBrief, claims []enginehost.ReleaseClaim,
		) ([]enginehost.ReleaseVerdict, error) {
			out, reviewErr := model.ReviewRelease(ctx, brief, claims)
			during()
			return out, reviewErr
		})
	return err
}

func newReturnedRelease(t *testing.T) *returnedRelease {
	t.Helper()
	facts := newReleaseFacts()
	facts.attempt.Epic.ID = "c"
	facts.attempt.Epic.Turns = []store.EpicTurn{{Seq: 1, State: "succeeded"}}
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	r := &returnedRelease{
		facts: facts,
		steps: &returnedReviews{facts: facts},
		spec: proof.ActivationSpec{
			Actor: "director", Authority: "pin", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
			Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
		},
	}
	err := r.ask(t, func() {})
	var ok bool
	if r.first, ok = errors.AsType[*enginehost.CandidateCorrectionError](err); !ok || len(r.steps.starts) != 1 {
		t.Fatalf("fixture: the review did not return the candidate: %v", err)
	}
	return r
}

// The controller stops after the reviewer's return and before the Engineer's work is stored. The next one reads the
// release again, acts on the same decision and starts no other reviewer.
func TestReleaseRestartActsOnTheReviewersReturn(t *testing.T) {
	t.Parallel()
	r := newReturnedRelease(t)
	err := r.ask(t, func() {})
	again, ok := errors.AsType[*enginehost.CandidateCorrectionError](err)
	if !ok || *again != *r.first || again.Step != r.steps.starts[0] {
		t.Fatalf("restart got %v, want %v", err, r.first)
	}
	if len(r.steps.starts) != 1 {
		t.Fatalf("restart started %d reviews", len(r.steps.starts))
	}
}

// A reused return passes the same check of live facts as a new one, so it reopens nothing on a release that moved.
func TestReleaseRestartRechecksAReusedReturn(t *testing.T) {
	t.Parallel()
	r := newReturnedRelease(t)
	err := r.ask(t, func() { r.facts.delivery.Version++ })
	if _, returned := errors.AsType[*enginehost.CandidateCorrectionError](
		err,
	); returned ||
		!errors.Is(err, proof.ErrStale) {
		t.Fatalf("acted on a return for a moved agreement: %v", err)
	}
	if len(r.steps.starts) != 1 {
		t.Fatalf("restart started %d reviews", len(r.steps.starts))
	}
}

// Once facts differ, a later review exists or the return is recorded, the release gets a fresh reviewer that is given
// the earlier finding.
func TestReleaseRestartAsksAgainWhenTheReturnIsSuperseded(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*returnedRelease){
		"recorded return": func(r *returnedRelease) {
			r.facts.attempt.Releases = append(r.facts.attempt.Releases, store.ReleaseRun{
				Part: store.ReleasePartReplan, Attempt: 1, Head: "tip", Evidence: r.steps.starts[0],
			})
		},
		"later review": func(r *returnedRelease) {
			r.facts.attempt.Steps = append(r.facts.attempt.Steps, store.StepRow{
				ID: "later", Role: releaseReviewerRole, ReadOnly: true, Started: time.Unix(1, 0),
			})
		},
		"gate evidence": func(r *returnedRelease) {
			i := slices.IndexFunc(r.facts.attempt.Checks, func(c store.NodeCheck) bool { return c.Revision == "tip" })
			r.facts.attempt.Checks[i].Stdout += " again"
		},
		"exclusion": func(r *returnedRelease) { r.facts.attempt.Epic.Exclusions = []string{"No farewell."} },
		"policy":    func(r *returnedRelease) { r.spec.PolicyDigest = "stricter" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newReturnedRelease(t)
			change(r)
			// The stored answer omits the disposition a second reviewer owes, so only its start matters here.
			err := r.ask(t, func() {})
			if len(r.steps.starts) != 2 {
				t.Fatalf("%d reviews, want a fresh one: %v", len(r.steps.starts), err)
			}
			row, readErr := r.steps.Step(t.Context(), r.steps.starts[1])
			if readErr != nil || !strings.Contains(row.Prompt, `"step":"`+r.steps.starts[0]) {
				t.Fatalf("the fresh reviewer lost the earlier review: %v", readErr)
			}
		})
	}
}
