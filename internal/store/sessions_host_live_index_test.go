package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sessionsHostLiveIndexName is the partial index migration 00207 builds on sessions, over the pane sessions of each
// host and server.
const sessionsHostLiveIndexName = "sessions_host_live"

// TestSessionsHostLiveIndexInQueryPlan checks that ListServerSessions and ListHostSessions, the reads a heartbeat makes
// inside its write, search sessions_host_live rather than scanning sessions. Each plan is logged, and the test fails
// when no row of a plan uses the index.
func TestSessionsHostLiveIndexInQueryPlan(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	for _, name := range []string{"ListServerSessions", "ListHostSessions"} {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
		}
		details := planDetails(t, s.read.DB, name, text)
		t.Logf("EXPLAIN QUERY PLAN of %s:\n%s", name, strings.Join(details, "\n"))
		if !slices.ContainsFunc(details, func(detail string) bool {
			return strings.Contains(detail, "USING INDEX "+sessionsHostLiveIndexName)
		}) {
			t.Errorf("plan of %s %q does not use index %s", name, details, sessionsHostLiveIndexName)
		}
	}
}
