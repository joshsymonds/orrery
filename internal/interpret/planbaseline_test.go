package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestPlanBaselineFailure(t *testing.T) {
	t.Parallel()
	checks := []store.NodeCheck{
		{
			ID:         "receiver",
			Path:       "cost",
			Revision:   "base",
			Argv:       []string{"check"},
			State:      store.NodeEnded,
			Exit:       1,
			Stderr:     "failure",
			Sample:     "producer",
			SampleKey:  "scope",
			SampleNote: "shared plan baseline on host",
		},
	}
	rows := kinds.Rows{Epic: store.ChangeRow{ID: "reader", DoneGates: []string{"check"}}, Checks: checks}
	recs := baseCostFailures(rows, "cost")
	if len(recs) != 1 || recs[0].Source != "producer" || recs[0].Epic != "reader" {
		t.Fatal(recs)
	}
	runs := gateRuns(checks)
	if len(runs) != 1 || runs[0].Stderr != "failure" || !strings.Contains(runs[0].Label, "sample producer") {
		t.Fatal(runs)
	}
}
