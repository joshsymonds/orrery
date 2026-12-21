package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type blueprintStepStore struct {
	*store.Store
	context store.BlueprintContext
	err     error
	change  string
}

func (s *blueprintStepStore) ChangeBlueprints(_ context.Context, id string) (store.BlueprintContext, error) {
	s.change = id
	return s.context, s.err
}

func changeDrawings() store.BlueprintContext {
	return store.BlueprintContext{
		Contract: "C1", Version: 3, Plan: 5, Original: 2, Requirements: []string{"R1", "R2"},
		Blueprints: []*enginev1.DesignBlueprint{
			{Id: "card", Revision: 4, Title: "Card", Clarifications: []string{"Long explanation"},
				References: []*enginev1.EvidenceSource{{Path: "example.svg"}},
				Scenarios: []*enginev1.BlueprintScenario{
					{Id: "tap", Expected: "Full text from the drawing", Requirements: []string{"R1", "R8"}},
					{Id: "trace", Simulated: "Mock clock", Requirements: []string{"R2"}, OwnerJudgment: true},
					{Id: "color", Open: "Palette still undecided"},
					{Id: "sibling", Requirements: []string{"R9"}},
				}},
			{
				Id:        "panel",
				Revision:  2,
				Scenarios: []*enginev1.BlueprintScenario{{Id: "toggle", Requirements: []string{"R2"}}},
			},
			{
				Id:        "unrelated",
				Revision:  1,
				Scenarios: []*enginev1.BlueprintScenario{{Id: "zoom", Requirements: []string{"R9"}}},
			},
		},
	}
}

func TestBlueprintStepPrompts(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	projection := &blueprintStepStore{Store: f.store, context: changeDrawings()}
	f.steps.store = projection
	repo := stepGitTestRepo(t)
	for _, tc := range []struct{ role, outcome string }{
		{"planner", "cannot-proceed"}, {"implementer", "blocked"}, {"orchestrator", "Director"},
		{"task-integrator", "clash"}, {"take-main", "clash"}, {"release-integrator", "blocked"},
		{"task-verifier", "pinned original"}, {"closure-verifier", "pinned original"},
		{"epic-reviewer", "finding"}, {"release-reviewer", "reviewUncertainties"},
	} {
		start := stepStartReadOnly(repo, "HEAD")
		start.Role, start.Epic = tc.role, "yes"
		start.Prompt = "Existing instructions\nEvidence null"
		projection.change = ""
		id, err := f.steps.Start(t.Context(), start)
		if err != nil {
			t.Fatal(err)
		}
		row, err := f.store.Step(t.Context(), id)
		if err != nil || projection.change != start.Epic {
			t.Fatalf("%s: got Change %q, err %v", tc.role, projection.change, err)
		}
		for _, want := range []string{tc.outcome, "## Accepted Blueprints",
			`plan_get {"change":"yes","version":3,"plan":5,"part":"blueprint","key":"card"}`,
			"card@4", "tap[R1]", "trace[R2,simulated,owner]", "color[open]", "panel@2", "toggle[R2]",
			"ownerBlueprint", "version 2", "clarifications", "expected", "immaterial", "omission", "real", start.Prompt} {
			if !strings.Contains(row.Prompt, want) {
				t.Errorf("%s lacks %q in %s", tc.role, want, row.Prompt)
			}
		}
		for _, omitted := range []string{"sibling", "unrelated", "R8", "R9", "Long explanation", "Full text from", "Mock clock", "example.svg"} {
			if strings.Contains(row.Prompt, omitted) {
				t.Errorf("%s leaked %q in %s", tc.role, omitted, row.Prompt)
			}
		}
		if tc.role == "release-reviewer" && (!strings.HasSuffix(row.Prompt, "Evidence null") ||
			!strings.Contains(row.Prompt, "blocking") || !strings.Contains(row.Prompt, "passing tests") ||
			!strings.Contains(row.Prompt, "after-release") || !strings.Contains(row.Prompt, "proof_get")) {
			t.Errorf("review must challenge the candidate while retaining the claim framing: %s", row.Prompt)
		}
	}
}

func TestBlueprintStepReadFailureAndPlainStart(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	projection := &blueprintStepStore{Store: f.store, err: errors.New("agreement unavailable")}
	f.steps.store = projection
	start := stepStartReadOnly(stepGitTestRepo(t), "HEAD")
	start.Role, start.Epic = "planner", "yes"
	if _, err := f.steps.Start(t.Context(), start); !errors.Is(err, projection.err) || f.sessions.startCalls() != 0 {
		t.Fatalf("started without the agreement: %v", err)
	}
	projection.err = nil
	if _, err := f.steps.Start(t.Context(), start); err != nil || f.sessions.first(t).Prompt != start.Prompt {
		t.Fatalf("plain prompt changed: %v", err)
	}
}

func TestBlueprintReleaseDiscrepancyDespitePassingTest(t *testing.T) {
	t.Parallel()
	const difference = "card@4 tap omits the accepted confirmation"
	answer := editRelease(t, func(a map[string]any) {
		ch := challengeAnswer(a, 0)
		ch["challenge"], ch["finding"] = "Does tap match the pinned drawing?", difference
		ch["blocking"], ch["claims"] = true, []int{1}
		c := claimAnswer(a, 0)
		c["assertion"], c["assertionReason"] = "FAILED", difference
		a["reason"] = difference
	})
	f := newReleaseFixture(answer)
	verdicts, err := f.review(t)
	if err != nil || len(f.probe.starts) != 1 || len(verdicts) != 2 {
		t.Fatalf("review: %v, %v", verdicts, err)
	}
	first := verdicts[0]
	if first.Err != nil || !cleanVerdict(first.Verdicts.GetExecution()) ||
		first.Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
		!strings.Contains(
			first.Decision.GetReason(),
			difference,
		) || !cleanVerdict(verdicts[1].Verdicts.GetAssertion()) {
		t.Fatalf("lost independent refusal or the passing witness: %v", verdicts)
	}
}

func TestBlueprintEvidencePaths(t *testing.T) {
	t.Parallel()
	agreement := changeDrawings()
	if text := blueprintSection(
		agreement,
		"yes",
		blueprintInstruction("release-reviewer"),
	); !strings.Contains(text, `"part":"reference","reference":0`) ||
		!strings.Contains(text, "observationId") ||
		!strings.Contains(text, "orrery tool plan_get") {
		t.Errorf("reviewer needs the pinned original and actual observation: %s", text)
	}
	if text := FulfillmentBlueprints(agreement); !strings.Contains(text, `"part":"reference","reference":0`) ||
		!strings.Contains(text, "observationId") || !strings.Contains(text, "context=assessment") ||
		!strings.Contains(text, "snapshot") {
		t.Errorf("Director needs the full inspection and judgment path: %s", text)
	}
	agreement.Requirements = []string{"R10"}
	if text := blueprintSection(agreement, "another", blueprintInstruction("planner")); text != "" {
		t.Errorf("open areas supplied unrelated work: %s", text)
	}
}

func TestBlueprintInstructionsRespectRoleReturns(t *testing.T) {
	t.Parallel()
	text := blueprintSection(changeDrawings(), "yes", blueprintInstruction(guidanceRoleImplementer))
	if !strings.Contains(text, "needs_context") || !strings.Contains(text, "blocked with a reason") ||
		strings.Contains(text, "blocked with evidence") {
		t.Errorf("a Blueprint must distinguish a missing decision from an impossible task: %s", text)
	}
	review := blueprintInstruction("release-reviewer")
	if strings.Contains(review, "writer's account") || !strings.Contains(review, "independently") {
		t.Errorf("release review should need only the actual outputs and the agreement: %s", review)
	}
}
