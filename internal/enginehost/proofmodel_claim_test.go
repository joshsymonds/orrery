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

func (*assessProbe) AuthorizeProof(
	_ context.Context,
	p proof.Principal,
	scope *v1.ProofRecord_Scope,
	_ *v1.ProofRecord_Output,
) error {
	if p.ID != "session" || scope.GetChange() != "change" {
		return proof.ErrForbidden
	}
	return nil
}

func claimFixture(probe *assessProbe) (ProofModel, *v1.ProofRecord_Consumer, evidence.Item) {
	var access proof.Access
	access.Principal.ID = "session"
	access.Authorizer = probe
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
			claim, basis, err := model.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, item.Conclusion)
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
	claim, basis, err := model.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, item.Conclusion)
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
	claim, basis, err := model.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, requirement)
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
	claim, _, err := model.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, item.Conclusion)
	if _, ok := errors.AsType[*ClaimIdentificationError](err); !ok || claim != nil ||
		!strings.Contains(err.Error(), "-count=1") {
		t.Fatalf("need the ambiguous token before capture, got %v, %v", claim, err)
	}
}

func TestWitnessMeasurementInstructions(t *testing.T) {
	t.Parallel()
	const answer = `{"status":"done","execution":"SUCCEEDED","assertion":"SUCCEEDED",
	"executionReason":"exit 0","assertionReason":"serial baseline","uncertainties":[],
	"relevant":true,"unweakened":true}`
	for _, tc := range []struct{ path, phase, literal, report string }{
		{TaskWitness, "red", "workers=4", "ok\nworkers=1\n"},
		{TaskCandidate, "green", "workers=4", "ok\nworkers=4\n"},
		{TaskWitness, "red", "", "ok\nserial\n"},
	} {
		probe := &assessProbe{answer: answer}
		if tc.literal == "" {
			probe.answer = `{"observed":"serial",` + answer[1:]
		}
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
		if err != nil || reply.Finding == nil || len(probe.starts) != 1 {
			t.Fatalf("review: %v, %v", reply, err)
		}
		start := probe.starts[0]
		if err := validateReturn(start.Schema, []byte(probe.answer)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(start.Prompt, "caveats in reason") {
			t.Error("witness prompt asks for a third reason")
		}
		for _, extra := range []string{`"reason":"unused"`, `"resolved":false`, `"testOnly":true`} {
			if validateReturn(start.Schema, []byte("{"+extra+","+probe.answer[1:])) == nil {
				t.Errorf("inapplicable field %s offered", extra)
			}
		}
		if tc.literal == "" {
			if validateReturn(start.Schema, []byte(answer)) == nil || reply.Finding.Observed != "serial" {
				t.Error("free-text observation was optional or discarded")
			}
			if !strings.Contains(start.Prompt, "one contiguous quote") ||
				strings.Contains(start.Prompt, `observed=""`) {
				t.Error("free-form claims must cite the linked report")
			}
		} else if !strings.Contains(start.Prompt, "whole linked report") || !strings.Contains(start.Prompt, "discriminating baseline") ||
			!strings.Contains(start.Prompt, "Green must demonstrate") ||
			strings.Contains(start.Prompt, "observed must be one contiguous quote") {
			t.Errorf("expected mechanical measurement and substantive review, got %s", start.Prompt)
		}
	}
}

func TestWitnessOverlayResolutionAndRecovery(t *testing.T) {
	t.Parallel()
	const answer = `{"status":"done","execution":"FAILED","assertion":"SUCCEEDED",
	"executionReason":"named test failed","assertionReason":"reproduced after checking the earlier report",
	"relevant":true,"testOnly":true,"unweakened":true,"resolved":true,"observed":"FAIL",
	"uncertainties":["clock uncertain"],"recovery":"check the clock"}`
	probe := &assessProbe{answer: answer}
	model, receiver, _ := claimFixture(probe)
	in := proof.ReviewInput{
		CheckTestOnly: true,
		Request: &proof.Record{
			Actor: "session", Scope: receiver.Scope,
			Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
				Receiver: receiver, Operation: &v1.ProofRecord_Request_Review{Review: new(v1.ProofRecord_Review)},
			}},
		},
		Witness: &proof.WitnessContext{
			Basis: proof.Defect, Previous: &proof.Record{State: v1.ProofRecord_OUTCOME_CONTRADICTORY},
		},
		Assertions: []proof.Assertion{{
			Receiver: receiver, Observations: []proof.RecordedObservation{{
				Attempt: &proof.Record{Id: "attempt"}, Observation: &proof.Record{Id: "obs"},
			}},
		}},
	}
	reply, err := model.Review(t.Context(), in)
	if err != nil || !reply.Finding.TestOnly || !reply.Finding.Resolved || len(reply.Recovery) != 1 ||
		reply.Recovery[0].AttemptId != "attempt" || reply.Recovery[0].Interruption != "check the clock" ||
		!slices.Equal(reply.Verdicts[0].Execution.Uncertainties, []string{"clock uncertain"}) ||
		!slices.Equal(reply.Verdicts[0].Assertion.Uncertainties, []string{"clock uncertain"}) {
		t.Fatalf("unbound witness finding: %v %v", reply, err)
	}
	start := probe.starts[0]
	if err := validateReturn(start.Schema, []byte(answer)); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"testOnly", "resolved"} {
		invalid := strings.Replace(answer, `"`+key+`":true,`, "", 1)
		if !strings.Contains(start.Prompt, key) || validateReturn(start.Schema, []byte(invalid)) == nil {
			t.Errorf("missing %s requirement", key)
		}
	}
	probe.answer = `{"reason":"historical wrapper",` + answer[1:]
	if previous, err := model.Review(t.Context(), in); err != nil ||
		!proto.Equal(previous.Verdicts[0], reply.Verdicts[0]) || !proto.Equal(previous.Recovery[0], reply.Recovery[0]) {
		t.Errorf("earlier witness answer changed: %v %v", previous, err)
	}
}

const pairIdentities = `{"status":"done","identities":[
{"index":2,"reason":"setup","uncertainties":[],"assertion":"provider=local","tests":["TestSetup/local"],"literal":"provider=local","basis":"defect"},
{"index":1,"reason":"control","uncertainties":["which control?"],"assertion":"kept","tests":["TestKept"],"literal":"","basis":"preservation"}]}`

func TestBlindIdentitiesSchema(t *testing.T) {
	t.Parallel()
	schema, err := proofSchema("identities", &proof.Record{})
	if err != nil {
		t.Fatal(err)
	}
	if err = validateReturn(schema, []byte(pairIdentities)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(pairIdentities, `"index":2,`, "", 1),
		strings.Replace(pairIdentities, `"defect"`, `"guess"`, 1),
		strings.Replace(pairIdentities, `"tests"`, `"verdict"`, 1),
	} {
		if validateReturn(schema, []byte(bad)) == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestBlindIdentitiesSelectByIndex(t *testing.T) {
	t.Parallel()
	probe := &assessProbe{answer: pairIdentities}
	m, r, item := claimFixture(probe)
	items := []evidence.Item{{Conclusion: "kept"}, item}
	got, basis, err := m.IdentifyClaim(t.Context(), r, items, "whole")
	if err != nil || basis != proof.Defect || got == nil || !proto.Equal(got.Receiver, r) ||
		got.Tests[0] != "TestSetup/local" {
		t.Fatalf("selected %v, %s, %v", got, basis, err)
	}
	r.Slot = proto.Uint32(0)
	if _, _, err = m.IdentifyClaim(
		t.Context(),
		r,
		items,
		"whole",
	); err == nil ||
		!strings.Contains(err.Error(), "which control?") {
		t.Fatalf("lost sibling doubt: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(pairIdentities, `"index":2`, `"index":1`, 1),
		strings.Replace(pairIdentities, `"index":2`, `"index":3`, 1),
		`{"status":"done","identities":[]}`,
	} {
		probe.answer = bad
		if got, _, err := m.IdentifyClaim(t.Context(), r, items, "whole"); err == nil || got != nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestBlindIdentitiesNoIndex(t *testing.T) {
	t.Parallel()
	probe := &assessProbe{answer: identifiedSetup}
	m, r, item := claimFixture(probe)
	pages := newJudgePages()
	m.Reader = pages
	permission := &inventoryPermission{}
	m.Access.Authorizer = permission
	if _, _, err := m.IdentifyClaim(t.Context(), r, []evidence.Item{item}, "whole"); err != nil {
		t.Fatal(err)
	}
	if len(pages.reads) != 0 || strings.Contains(probe.starts[0].Prompt, "proof_get") {
		t.Fatalf("blind judge given access directions or read %v", pages.reads)
	}
	if _, _, err := m.IdentifyClaim(
		t.Context(),
		r,
		[]evidence.Item{item},
		"whole",
	); !errors.Is(err, proof.ErrForbidden) ||
		len(probe.starts) != 1 {
		t.Fatalf("denied verifier started, calls %d: %v", len(probe.starts), err)
	}
}

func TestBlindIdentitiesForRelease(t *testing.T) {
	t.Parallel()
	w := &witnessSteps{
		rows:   map[string]store.StepRow{},
		answer: strings.Replace(pairIdentities, `"which control?"`, "", 1),
	}
	m, r, item := claimFixture(&assessProbe{})
	m.Reader, m.Steps = w, w
	r.Slot = nil
	items := []evidence.Item{{Conclusion: "kept"}, item}
	m.Start.Revision = "first"
	key := ComparisonKey{Assignment: "assignment", Attempts: []string{"release/1"}}
	if _, err := m.ReadComparisons(t.Context(), key, r, items, "whole"); !errors.Is(err, proof.ErrMissingProgress) ||
		w.starts != 0 {
		t.Fatalf("inventory can only read a prior identification, got %d starts: %v", w.starts, err)
	}
	for _, solution := range []string{"first", "first", "changed"} {
		m.Start.Revision = solution
		got, err := m.IdentifyComparisons(t.Context(), key, r, items, "whole")
		if err != nil || len(got) != 2 || got[1].Basis != proof.Defect || got[0].Basis != proof.Preservation ||
			got[1].Structured.Receiver.GetSlot() != 1 {
			t.Fatalf("release identities: %+v %v", got, err)
		}
	}
	if got, err := m.ReadComparisons(t.Context(), key, r, items, "whole"); err != nil || len(got) != 2 {
		t.Fatalf("inventory lost the blind answer: %v", err)
	}
	if w.starts != 2 {
		t.Fatalf("want one blind question per solution, got %d", w.starts)
	}
	w.answer = pairIdentities
	key.Assignment = "another"
	if _, err := m.IdentifyComparisons(t.Context(), key, r, items, "whole"); err == nil ||
		!strings.Contains(err.Error(), "which control?") {
		t.Fatalf("lost unresolved control: %v", err)
	}
}
