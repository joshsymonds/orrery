package knowledge

import (
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestScopeResultsStayTogether(t *testing.T) {
	first := &v1.Invocation{Id: "one", State: "ended", Status: "done", Summary: "opinion", ReviewTask: &v1.ReviewTask{
		Stage:        "scope",
		Sealed:       1,
		Expectations: "baseline",
		ScopeReport:  &v1.ScopeReport{Concerns: []*v1.ScopeConcern{{Counterexample: "persuasion"}}},
	}}
	second := &v1.Invocation{Id: "two", State: "running", ReviewTask: &v1.ReviewTask{Stage: "scope"}}
	d := &v1.Design{Invocations: []*v1.Invocation{first, second}}
	ids := []string{"one", "two"}
	for _, draft := range []bool{true, false} {
		if draft {
			d.Deliberations = []*v1.Deliberation{{ScopeReviewers: ids}}
		} else {
			d.Deliberations = nil
			d.Reviews = []*v1.Review{{Assignments: ids}}
		}
		second.State, second.ReviewTask.Sealed = "running", 0
		second.ReviewTask.ScopeReport = nil
		for _, part := range []string{"index", "work"} {
			got := view(t, d, "", part, first.Id).Invocations[0]
			if got.Summary != "" || got.ReviewTask.ScopeReport != nil || got.ReviewTask.Expectations != "" {
				t.Fatalf("unjoined opinion in %s: %v", part, got)
			}
		}
		second.State, second.ReviewTask.Sealed = "ended", 2
		if got := view(t, d, "", "work", first.Id).Invocations[0]; got.ReviewTask.ScopeReport != nil {
			t.Fatal("sealing a missing return revealed the other report")
		}
		second.Summary, second.Status = "no concerns", "done"
		second.ReviewTask.Expectations = "baseline"
		second.ReviewTask.ScopeReport = &v1.ScopeReport{}
		if view(t, d, "", "index", "").Invocations[0].ReviewTask.ScopeReport != nil {
			t.Fatal("index copied the comparison ledger")
		}
		if view(t, d, "", "work", first.Id).Invocations[0].ReviewTask.ScopeReport == nil {
			t.Fatal("joined report unavailable")
		}
	}
}
