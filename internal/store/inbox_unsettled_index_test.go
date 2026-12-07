package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// unsettledIndexName is the partial index migration 00201 builds on host_inbox, over the unsettled items of each host.
const unsettledIndexName = "host_inbox_unsettled"

// TestInboxUnsettledIndexInQueryPlan checks that ListUnsettledInbox, the query that reads a host's unsettled items,
// searches host_inbox_unsettled rather than host_inbox's other indexes. The plan is logged, and the test fails when
// no plan row uses the index.
func TestInboxUnsettledIndexInQueryPlan(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ListUnsettledInbox"]
	if !ok {
		t.Fatalf("query ListUnsettledInbox is not defined in %s", queryPlanSource)
	}
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	details := planDetails(t, s.read.DB, "ListUnsettledInbox", text)
	t.Logf("EXPLAIN QUERY PLAN of ListUnsettledInbox:\n%s", strings.Join(details, "\n"))
	if !slices.ContainsFunc(details, func(detail string) bool {
		return strings.Contains(detail, "USING INDEX "+unsettledIndexName)
	}) {
		t.Fatalf("plan of ListUnsettledInbox %q does not use index %s", details, unsettledIndexName)
	}
}
