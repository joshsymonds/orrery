package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const identifiedSetup = `{"status":"done","reason":"TestSetup/local is declared. Its result is still unknown.",
	"uncertainties":[],"assertion":"local setup selects provider=local","tests":["TestSetup/local"],
	"literal":"provider=local","basis":"defect"}`

func claimFixture(probe *assessProbe) (ProofModel, *v1.ProofRecord_Consumer, evidence.Item) {
	var access proof.Access
	access.Principal.ID = "session"
	model := ProofModel{
		Steps: probe, Reader: probe, Access: access,
		Start: StepStart{Epic: "change", Caller: store.EpicCaller{Session: "session"}, Revision: "solution-tip"},
	}
	receiver := &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{Change: "change", Candidate: "task-base", Base: "agreement-base"},
		Task:  "setup", TaskVersion: 3, TaskTry: 2, Slot: proto.Uint32(1), Phase: "red", Requirement: "R14",
	}
	item := evidence.Item{
		Kind: evidence.KindTest, Tests: []string{"setup_test.go"},
		Capture:    []string{"go", "test", "-run", "^TestSetup$/^local$"},
		Conclusion: "local setup selects provider=local",
	}
	return model, receiver, item
}

func TestIdentifyClaimUnresolved(t *testing.T) {
	t.Parallel()
	const reason = "check the local selector"
	for _, tc := range []struct {
		name, want, field string
		value             any
	}{
		{"ambiguous", "two matching subtests", "uncertainties", []string{"two matching\nsubtests"}},
		{"missing assertion", "assertion", "assertion", " "},
		{"no tests", "setup_test.go", "tests", []string{}},
		{"blank test", "test", "tests", []string{" "}},
		{"duplicate test", "TestSetup/local", "tests", []string{"TestSetup/local", "TestSetup/local"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var answer map[string]any
			if err := json.Unmarshal([]byte(identifiedSetup), &answer); err != nil {
				t.Fatal(err)
			}
			answer["reason"] = reason
			answer[tc.field] = tc.value
			data, err := json.Marshal(answer)
			if err != nil {
				t.Fatal(err)
			}
			probe := &assessProbe{answer: string(data)}
			model, receiver, item := claimFixture(probe)
			claim, basis, err := model.IdentifyClaim(t.Context(), receiver, item, item.Conclusion)
			if schemaErr := validateReturn(probe.starts[0].Schema, data); schemaErr != nil {
				t.Fatal(schemaErr)
			}
			_, unresolved := errors.AsType[*ClaimIdentificationError](err)
			if claim != nil || basis != "" || !unresolved || !errors.Is(err, proof.ErrUnavailable) ||
				!strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), reason) {
				t.Errorf("got %+v, %q, %v, want unresolved with %q and reason", claim, basis, err, tc.want)
			}
		})
	}
}

type interruptedClaimProbe struct{ assessProbe }

func (*interruptedClaimProbe) Subscribe(context.Context, []string) (*StepSubscription, error) {
	return nil, proof.ErrUnavailable
}

func TestIdentifyClaimInterrupted(t *testing.T) {
	t.Parallel()
	probe := &interruptedClaimProbe{}
	model, receiver, item := claimFixture(&probe.assessProbe)
	model.Steps = probe
	claim, basis, err := model.IdentifyClaim(t.Context(), receiver, item, item.Conclusion)
	_, unresolved := errors.AsType[*ClaimIdentificationError](err)
	if claim != nil || basis != "" || unresolved || !errors.Is(err, proof.ErrUnavailable) {
		t.Errorf("interrupted identification = %+v, %q, %v", claim, basis, err)
	}
}

func TestIdentifyClaimBeforeMeasurement(t *testing.T) {
	t.Parallel()
	probe := &assessProbe{answer: identifiedSetup}
	model, receiver, item := claimFixture(probe)
	const requirement = "setup supports local and remote providers"
	claim, basis, err := model.IdentifyClaim(t.Context(), receiver, item, requirement)
	if err != nil || basis != proof.Defect || claim == nil || claim.Conclusion != item.Conclusion ||
		claim.Assertion != item.Conclusion || claim.Literal != "provider=local" ||
		!slices.Equal(claim.Tests, []string{"TestSetup/local"}) || !proto.Equal(claim.Receiver, receiver) {
		t.Fatalf("identification with advisory caveat = %+v, %q, %v", claim, basis, err)
	}
	start := probe.starts[0]
	for _, want := range []string{
		"Before running the capture, identify the specific assertion",
		"task setup version 3 try 2 slot 1", "solution revision solution-tip",
		"task base task-base", "agreement base is agreement-base", "scope.candidate",
		"this item's contribution", "full Requirement R14", requirement,
		"authorized evidence", "solution source", "Prior attempts", "context only",
		"Do not run the capture", "No observed results are required",
		"explicit absence", "already satisfied", "preservation", "separate proof of the change",
		"each required named test", "compilation", "unreachable",
		"non-blocking caveats in reason", "material unresolved ambiguity", "blocks capture",
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("identification prompt lacks %q", want)
		}
	}
	// The scripted Journey consumes the authorized item on the final Evidence line.
	data, err := json.Marshal(item)
	if err != nil || !strings.HasSuffix(start.Prompt, "\nEvidence "+string(data)) {
		t.Fatalf("missing authorized evidence item: %v", err)
	}
}

func TestIdentifyClaimReportsAmbiguousConclusionBeforeCapture(t *testing.T) {
	t.Parallel()
	probe := &assessProbe{answer: strings.Replace(identifiedSetup, `"literal":"provider=local"`, `"literal":""`, 1)}
	model, receiver, item := claimFixture(probe)
	item.Conclusion = "go test -count=1 -run=TestSetup passes"
	claim, _, err := model.IdentifyClaim(t.Context(), receiver, item, item.Conclusion)
	if _, ok := errors.AsType[*ClaimIdentificationError](err); !ok || claim != nil ||
		!strings.Contains(err.Error(), "-count=1") {
		t.Fatalf("need the ambiguous token before capture, got %v, %v", claim, err)
	}
}

func TestWitnessMeasurementInstructions(t *testing.T) {
	t.Parallel()
	const answer = `{"status":"done","execution":"SUCCEEDED","assertion":"SUCCEEDED",
	"executionReason":"exit 0","assertionReason":"serial baseline","uncertainties":[],"observed":"",
	"relevant":true,"testOnly":false,"unweakened":true,"resolved":false,"recovery":""}`
	for _, tc := range []struct{ path, phase, literal, report string }{
		{TaskWitness, "red", "workers=4", "ok\nworkers=1\n"},
		{TaskCandidate, "green", "workers=4", "ok\nworkers=4\n"},
		{TaskWitness, "red", "", "ok\nserial\n"},
	} {
		probe := &assessProbe{answer: answer}
		model, receiver, _ := claimFixture(probe)
		receiver.Phase = tc.phase
		req := &proof.Record{
			Actor: "session",
			Scope: receiver.Scope,
			Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
				Receiver: receiver, Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
					ObservationIds: []string{"obs"}, ExpectationIds: []string{"exp"},
				}},
			}},
		}
		in := proof.ReviewInput{
			CommandExit: proto.Int32(0),
			Request:     req,
			Assertions: []proof.Assertion{
				{Receiver: receiver, Expectation: &v1.ProofRecord_Expectation{Member: "member"}},
			},
			Witness: &proof.WitnessContext{Path: tc.path, Basis: proof.Direct,
				Claim: &proof.ClaimExpectation{Literal: tc.literal}, Report: tc.report},
		}
		reply, err := model.Review(t.Context(), in)
		if err != nil || reply.Finding.Observed != "" || len(probe.starts) != 1 {
			t.Fatalf("review: %v, %v", reply, err)
		}
		start := probe.starts[0]
		if err := validateReturn(start.Schema, []byte(answer)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(start.Prompt, "caveats in reason") {
			t.Error("witness prompt asks for a third reason")
		}
		if tc.literal == "" {
			if !strings.Contains(start.Prompt, "one contiguous quote") ||
				strings.Contains(start.Prompt, `observed=""`) {
				t.Error("free-form claims must cite the linked report")
			}
		} else if !strings.Contains(start.Prompt, `observed=""`) || !strings.Contains(start.Prompt, "discriminating baseline") ||
			!strings.Contains(start.Prompt, "Green must demonstrate") ||
			strings.Contains(start.Prompt, "observed must be one contiguous quote") {
			t.Errorf("expected mechanical measurement and substantive review, got %s", start.Prompt)
		}
	}
}
