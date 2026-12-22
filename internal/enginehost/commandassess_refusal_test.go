package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A return the checks refuse is corrected on the same observation. An interrupted verifier returned nothing to correct.
func TestCommandAssessmentRejectsUnusableReturn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, old, edit, end, issue string }{
		{"forged quote", "--- PASS: TestGreeting (0.00s)", "--- PASS: TestInvented", stepLoopEndDone, "contiguous quote"},
		{"no reason", `"reason":"same reviewed manifest"`, `"reason":" "`, stepLoopEndDone, "nonempty reason"},
		{"verdict without coverage", `"action":"SUCCEEDED"`, `"action":"MISSING"`, stepLoopEndDone, "coverage gap"},
		{"no doubts field", `"reviewUncertainties":[],`, "", stepLoopEndDone, "reviewUncertainties"},
		{"refused by its checks", "", "", stepLoopEndChecksFailed, "no terminal results"},
		{"interrupted", "", "", stepRestartedEnd, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCommandAssessment(t, TaskCandidate)
			f.probe.answer = strings.Replace(f.probe.answer, tc.old, tc.edit, 1)
			f.probe.end = tc.end
			decision, pair, err := f.assess(t)
			if err == nil || decision != nil || pair != nil || len(f.probe.starts) != 1 {
				t.Fatalf("decision %v verdicts %v err %v starts %d", decision, pair, err, len(f.probe.starts))
			}
			var d runDriver
			d.auth.Access.Stage = f.judgment.Stage
			review := commandReview(f.judgment.Request, f.expectation)
			rejected := d.rejectedReview(review, err)
			if tc.issue == "" {
				if rejected != nil {
					t.Fatalf("interruption became a rejected return: %v", rejected)
				}
				return
			}
			issue, ok := errors.AsType[*TaskAssessmentError](rejected)
			if !ok || !strings.Contains(issue.Issue, tc.issue) || issue.Request != "apply-green/applied/review" {
				t.Fatalf("want %q on the same review, got %v from %v", tc.issue, rejected, err)
			}
			// The planner's retry reaches this review alone, on the request asked again.
			ctx := WithTaskAssessment(t.Context(), issue)
			asked := proto.CloneOf(f.judgment.Request)
			d.explainRejection(ctx, asked, review)
			if !strings.Contains(asked.Reason, fmt.Sprintf("%q", issue.Issue)) || asked.Id != f.judgment.Request.Id {
				t.Fatalf("retry lost the diagnostic: %s", asked.Reason)
			}
			d.auth.Access.Stage.Stage = TaskWitness
			other := proto.CloneOf(f.judgment.Request)
			d.explainRejection(ctx, other, review)
			if !proto.Equal(other, f.judgment.Request) {
				t.Fatal("another stage received the diagnostic")
			}
		})
	}
}

// The three conclusions stay separate. A coverage gap records no verdict, and a verdict's doubt or failure leaves
// applicability alone.
func TestCommandAssessmentKeepsConclusionsApart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, old, edit string
		want            v1.ProofRecord_Outcome
	}{
		{"failed", `"assertion":"SUCCEEDED"`, `"assertion":"FAILED"`, v1.ProofRecord_OUTCOME_FAILED},
		{"doubt", `"reviewUncertainties":[]`, `"reviewUncertainties":["control unclear"]`, proofMissing},
		{"irrelevant", `"relevant":true`, `"relevant":false`, proofMissing},
		{"further work", `"recovery":""`, `"recovery":"sample again"`, proofMissing},
	} {
		f := newCommandAssessment(t, TaskCandidate)
		f.probe.answer = strings.Replace(f.probe.answer, tc.old, tc.edit, 1)
		decision, pair, err := f.assess(t)
		if err != nil || decision.GetState() != proofIntact || len(decision.GetUncertainties()) != 0 ||
			pair.GetExecution().GetOutcome() != proofIntact || pair.GetAssertion().GetOutcome() != tc.want {
			t.Errorf("%s: decision %v verdicts %v err %v", tc.name, decision, pair, err)
		}
	}
	f := newCommandAssessment(t, TaskWitness)
	f.probe.answer = `{"status":"done","reason":"the toolchain differs","action":"MISSING","basis":"","execution":"MISSING",` +
		`"assertion":"MISSING","executionReason":"","assertionReason":"","reviewUncertainties":[],"relevant":false,` +
		`"unweakened":false,"testOnly":false,"observed":""}`
	decision, pair, err := f.assess(t)
	if err != nil || pair != nil || decision.GetState() != proofMissing ||
		!slices.Contains(decision.GetUncertainties(), "the toolchain differs") {
		t.Fatalf("coverage gap: decision %v verdicts %v err %v", decision, pair, err)
	}
	if err := validateReturn(f.probe.starts[0].Schema, json.RawMessage(f.probe.answer)); err != nil {
		t.Error(err)
	}
}

// Nothing is asked about a report that is not the authorized command's own.
func TestCommandAssessmentBindsReportBeforeAsking(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*commandAssessment){
		"another command": func(f *commandAssessment) {
			f.probe.outputs["claim-command"] = `{"argv":["true"],"exitCode":0}`
		},
		"no exit":         func(f *commandAssessment) { f.probe.outputs["claim-command"] = `{"argv":["go"]}` },
		"revised task":    func(f *commandAssessment) { f.probe.epic.Tasks[0].Version = 2 },
		"another task":    func(f *commandAssessment) { f.probe.epic.Tasks[0].Seq = 2 },
		"another actor":   func(f *commandAssessment) { f.model.Access.Principal.ID = "other" },
		"truncated":       func(f *commandAssessment) { f.judgment.Citations[5].GetObservation().Truncated = true },
		"failed reporter": func(f *commandAssessment) { *f.judgment.Citations[5].GetObservation().ExitCode = 1 },
		"another attempt": func(f *commandAssessment) { f.judgment.Citations[4].Id = "other" },
		"another overlay": func(f *commandAssessment) {
			f.judgment.Citations[9].GetManifest().ActualOverlays = []*v1.ProofRecord_Overlay{{Path: "main.go"}}
		},
		"another producer": func(f *commandAssessment) {
			app := f.judgment.Request.GetRequest().GetApplicability()
			app.Source = proto.CloneOf(app.Source)
			app.Source.ConsumerId = "gate"
		},
		"another scope": func(f *commandAssessment) {
			f.judgment.Citations[5].Scope = &v1.ProofRecord_Scope{Change: "yes", Candidate: "other"}
		},
		"no claim": func(f *commandAssessment) {
			f.spec.Claim = nil
			activation, err := proof.FreezeActivation(f.spec)
			if err == nil {
				f.judgment.Stage.Activation = activation
			}
		},
	} {
		f := newCommandAssessment(t, TaskCandidate)
		mutate(f)
		decision, pair, err := f.assess(t)
		if err == nil || decision != nil || pair != nil || len(f.probe.starts) != 0 {
			t.Errorf("%s: decision %v verdicts %v err %v starts %d", name, decision, pair, err, len(f.probe.starts))
		}
	}
}
