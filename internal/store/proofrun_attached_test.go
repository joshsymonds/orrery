package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAttachedObligationsPlan pins the attached-obligation lookup to one stage in one isolation. A scan of the
// reservations would decode nothing new, but it would read every stage's reservation text.
func TestAttachedObligationsPlan(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "attached.db"))
	details := planDetails(t, s.db.DB, "attachedObligationsQuery", attachedObligationsQuery)
	plan := strings.Join(details, "\n")
	if !strings.Contains(plan, "SEARCH proof_runs USING INDEX proof_runs_recovery ") ||
		!strings.Contains(plan, "isolation = $1") ||
		!strings.Contains(plan, "{stage}") ||
		!strings.Contains(plan, "= $2") {
		t.Errorf("attached obligations must seek by isolation and stage:\n%s", plan)
	}
	for _, d := range details {
		if strings.HasPrefix(d, "SCAN proof_runs ") {
			t.Errorf("attached obligations scan the reservations: %s\n%s", d, plan)
		}
	}
}
