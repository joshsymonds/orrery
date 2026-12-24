package knowledge

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestOwnerSeesStaleReviewWithoutCarryingAcceptance(t *testing.T) {
	d := example(t)
	c := change(d, "render")
	c.Conditions = nil
	c.Candidate = "k1"
	d.Reviews[0].Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
	d.Reviews[0].Generation = 1
	d.History = append(d.History, &v1.HistoryEntry{Actor: d.Reviews[0].Execution, Cause: "return", UnixMillis: 52})
	got := change(view(t, WithConditions(d), "", "", ""), "render")
	if got.AssessedGeneration != 1 || len(got.Conditions) == 0 {
		t.Fatalf("missing old decision on current intent: %v", got)
	}
	var historical, current bool
	for _, f := range got.Conditions {
		if f.Name != "Accepted" {
			continue
		}
		if f.Generation == 1 && f.GetValue() && f.Source == d.Reviews[0].Execution && f.UnixMillis == 52 {
			historical = true
		}
		if f.Generation == 2 && f.Value == nil && f.Reason != "" {
			current = true
		}
	}
	if !historical || !current {
		t.Fatal(got)
	}
}
