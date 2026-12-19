package cli_test

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestUsageLocalNativeThreadOwnership(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	// The first writer also has a stale Claude key. The second writer's key
	// collides with a native thread on a Change outside the filter.
	seedUsageSQL(t, path, `
	UPDATE sessions SET native_thread='thread-a' WHERE id='a';
	UPDATE sessions SET native_thread='two' WHERE id='d';`)
	writer, err := ledger.Open(t.Context(), ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	start := ledger.Start{StartedAt: 1, ReasoningEffort: "high"}
	sample := session.Usage{ThreadID: "thread-a", Model: "example-native", InputTokens: 12, CachedTokens: 8}
	for _, usage := range []session.Usage{sample, sample} {
		if err = writer.RecordCodex(t.Context(), start, usage); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--task", "T1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rows []struct {
			MissingUsageSteps int
			Steps             []struct {
				ID    string
				Costs []localTestCost
			}
		}
		Total struct{ Requests, Unpriced, Unbilled, ListNanoUSD int64 }
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil || len(report.Rows) != 1 {
		t.Fatalf("report: %v: %s", err, out)
	}
	row := report.Rows[0]
	if len(row.Steps) != 3 || row.MissingUsageSteps != 1 ||
		row.Steps[0].ID != "a" || len(row.Steps[0].Costs) != 1 ||
		row.Steps[0].Costs[0].Model != "example-native" || row.Steps[0].Costs[0].Effort != "high" ||
		row.Steps[1].ID != "b" || len(row.Steps[1].Costs) != 0 {
		t.Errorf("wrong step attribution: %+v", row)
	}
	if total := report.Total; total.Requests != 2 || total.Unpriced != 1 || total.Unbilled != 1 ||
		total.ListNanoUSD != 8_000_000_000 {
		t.Errorf("want one native advance and one gateway review: %+v", total)
	}
}
