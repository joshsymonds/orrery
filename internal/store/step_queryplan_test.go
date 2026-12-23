package store

import (
	"path/filepath"
	"testing"
)

// TestStepQueryPlans fails when a query that lists the open steps, their listings or the step ends a caller has not read
// scans steps, or scans it through an index that is not partial. steps holds every step's prompt, result and checks, so
// a scan of it reads the whole history. The limit notices and caller events list theirs on every pass, and each list of
// the running steps reads their listings. A search of steps is not a scan and passes.
func TestStepQueryPlans(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "steps")
	names := map[string]bool{"steps": true}
	for _, name := range []string{"ListOpenSteps", "ListOpenStepListings", "ListPendingCallerSteps"} {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
		}
		for _, detail := range planDetails(t, s.db.DB, name, text) {
			if index, scans := eventsScan(detail, names); scans && !partial[index] {
				t.Errorf("query %s: plan row %q scans steps without a partial index", name, detail)
			}
		}
	}
}
