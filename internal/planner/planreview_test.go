package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestPlanReviewRequest(t *testing.T) {
	t.Parallel()
	raw := handOverReturn(`{"kind":"request_plan_review","args":"{}","reason":"Consider separate maintenance."}`)
	if got := checkHandOverReturn(t, raw); len(got) != 0 {
		t.Errorf("review request refused: %q", got)
	}
	raw = handOverReturn(`{"kind":"request_plan_review","args":"{\"task\":2}","reason":"Review"}`)
	if got := checkHandOverReturn(t, raw); len(got) == 0 {
		t.Error("accepted spare task")
	}
	body := designBody(
		store.DesignLogLine{
			Design: "reports",
			Maker:  store.LogMakerOrreryd,
			What:   "plan review",
			Words:  "Consider separate maintenance.",
		},
	)
	if strings.Contains(body, "the owner") || !strings.Contains(body, "Consider separate maintenance.") {
		t.Errorf("wrong speaker %q", body)
	}
}

func TestDependencyEditCannotAnswerUnrelatedPark(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{store.ActionPlanReview, store.ActionReviseDependencies} {
		ret := Return{Actions: []EngineAction{{Kind: kind}}}
		if len(checkPark(ret, "base checkout failed", false)) == 0 {
			t.Errorf("%s alone answered an unrelated park", kind)
		}
	}
}
