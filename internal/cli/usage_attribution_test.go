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
		Total struct {
			recordedTokens
			Requests, Unpriced, Unbilled, ListNanoUSD int64
		}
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
		total.ListNanoUSD != 8_000_000_000 || total.recordedTokens != (recordedTokens{4, 0, 8, 0, 1}) {
		t.Errorf("want one native advance and one gateway review: %+v", total)
	}
}

type recordedTokens struct {
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens, RequestsWithoutTokens int64
}

func TestUsageLocalRecordedTokens(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	// Same profile, model and effort across attempts. The unknown-price
	// request still has usage. Keep a finalized review with no counters.
	seedUsageSQL(t, path, "UPDATE steps SET agent='little' WHERE id='b'")
	seedUsageSQL(t, ledger.Path(path), `
	UPDATE requests SET resolved_model='first', reasoning_effort='high' WHERE claude_session='two';
	UPDATE requests SET input_tokens=completed_at, output_tokens=1, cache_read_tokens=2, cache_write_tokens=3
	  WHERE claude_session IN ('one','two') AND completed_at IS NOT NULL;
	UPDATE requests SET input_tokens=999, cache_read_tokens=888
	  WHERE completed_at IS NULL OR claude_session IN ('shared','last','');`)
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--task", "T1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rows []struct {
			Steps []struct{ Costs []recordedTokens }
			Costs []recordedTokens
			Total recordedTokens
		}
		Total    recordedTokens
		ByChange map[string]recordedTokens
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil || len(report.Rows) != 1 {
		t.Fatalf("report: %v: %s", err, out)
	}
	row := report.Rows[0]
	want := recordedTokens{14, 4, 8, 12, 1}
	if row.Total != want || report.Total != want || report.ByChange["e"] != want {
		t.Errorf("want recorded counters once and one request without tokens: %+v", report)
	}
	if len(row.Steps) != 3 || len(row.Steps[0].Costs) != 2 || len(row.Steps[1].Costs) != 1 ||
		row.Steps[0].Costs[0] != (recordedTokens{5, 2, 4, 6, 0}) ||
		row.Steps[1].Costs[0] != (recordedTokens{5, 1, 2, 3, 0}) ||
		len(row.Costs) != 3 || row.Costs[0] != (recordedTokens{10, 3, 6, 9, 0}) {
		t.Errorf("wrong per-attempt or combined costs: %+v", row)
	}
}
