package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestBaseCostFailuresCarryTheCheckModule checks that the failure each failed cost check at base records carries the
// module its check stored when it ended, as its own, so the pass reads no go.mod to key the record's package.
func TestBaseCostFailuresCarryTheCheckModule(t *testing.T) {
	t.Parallel()
	const path = "cost"
	rows := kinds.Rows{
		Epic: store.ChangeRow{ID: runEpic, DoneGates: []string{"lint"}},
		Checks: []store.NodeCheck{
			{
				ID: "cost-check-first", Path: path, State: store.NodeEnded, Exit: 1,
				Module: "example.com/synthetic/first",
			},
			{
				ID: "cost-check-second", Path: path, State: store.NodeEnded, Exit: 2,
				Module: "example.com/synthetic/second",
			},
		},
	}
	want := make(map[string]string, len(rows.Checks))
	for _, check := range rows.Checks {
		want[check.ID] = check.Module
	}

	recs := baseCostFailures(rows, path)
	if len(recs) != len(want) {
		t.Fatalf("baseCostFailures returned %d records, want one for each of the %d failed checks",
			len(recs), len(want))
	}
	for _, rec := range recs {
		module, ok := want[rec.Source]
		if !ok {
			t.Errorf("record of source %q, want a record of one of the failed checks", rec.Source)
			continue
		}
		if rec.Module != module {
			t.Errorf(
				"record of check %s has module %q, want the check's stored module %q",
				rec.Source, rec.Module, module,
			)
		}
	}
}
