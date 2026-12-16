package proof

import (
	"strings"
	"testing"
)

// TestGuideStatesTheExactContinuation checks that the guide a judge reads names the page size the index is pinned
// with, and that an omitted page size is not that size, so a bare follow-up read is not taken for the same page.
func TestGuideStatesTheExactContinuation(t *testing.T) {
	guide := Guide("chg-1")
	for _, want := range []string{
		"pageSize=5",
		"change=chg-1",
		"context=index",
		"omitted",
	} {
		if !strings.Contains(guide, want) {
			t.Fatalf("guide lacks %q: %s", want, guide)
		}
	}
}
