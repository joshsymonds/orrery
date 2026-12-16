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
	if !strings.Contains(plan, "SEARCH r USING COVERING INDEX proof_runs_recovery (isolation=? AND <expr>=?)") {
		t.Errorf("attached obligations must seek by isolation and stage:\n%s", plan)
	}
	for _, d := range details {
		if strings.HasPrefix(d, "SCAN r") {
			t.Errorf("attached obligations scan the reservations: %s\n%s", d, plan)
		}
	}
}
