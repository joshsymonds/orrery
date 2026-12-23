package main

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// A correction gets a fresh reviewer. What the Change's earlier release reviews left unresolved reaches it through the
// steps the release already reads, attributed to the review and candidate it was found on. A clean review, one still
// running and another role's step add nothing.
func TestReleaseBriefKeepsFindingsAcrossCorrections(t *testing.T) {
	t.Parallel()
	facts := newReleaseFacts()
	facts.attempt.Epic.ID = "c"
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	start := reviewerStart(enginehost.StepStart{Epic: "c", ReadOnly: true}, spec)
	if start.Task != facts.flow.Run.Path {
		t.Fatalf(
			"the reviewer step is labeled %q, so the release at %q never reads it",
			start.Task,
			facts.flow.Run.Path,
		)
	}
	reviewed := func(id, end, result string) store.StepRow {
		return store.StepRow{
			ID: id, Epic: start.Epic, Task: start.Task, Role: start.Role, ReadOnly: start.ReadOnly,
			Revision: "older", End: end, Result: result,
		}
	}
	const blocked = `{"status":"done","reason":"stop","challenges":[` +
		`{"source":"risk","duty":"security","challenge":"token scope","finding":"token leaks","blocking":true,"claims":[1]}],` +
		`"claims":[{"index":1,"action":"SUCCEEDED","execution":"SUCCEEDED","assertion":"FAILED","assertionReason":"leaks"}]}`
	const clean = `{"status":"done","reason":"ready","challenges":[],` +
		`"claims":[{"index":1,"action":"SUCCEEDED","execution":"SUCCEEDED","assertion":"SUCCEEDED"}]}`
	other := reviewed("other-role", "done", blocked)
	other.Role = "release-judge"
	facts.attempt.Steps = append(facts.attempt.Steps, reviewed("first", "done", blocked),
		reviewed("second", "done", clean), reviewed("running", "", ""), other)
	brief, _ := briefOf(t, &releaseReview{stages: &productionStages{}, facts: facts}, spec)
	want := []enginehost.ReleasePriorReview{{Step: "first", Revision: "older", Findings: []enginehost.ReleaseFinding{
		{Duty: "security", Challenge: "token scope", Finding: "token leaks"},
	}}}
	if !reflect.DeepEqual(brief.PriorReviews, want) {
		t.Fatalf("earlier reviews %+v, want %+v", brief.PriorReviews, want)
	}
}
