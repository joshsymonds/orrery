package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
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

func TestUsageLocalWriterSelections(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	seedUsageSQL(t, path, `
	INSERT INTO epic_turns (epic,seq,step,state,seen,started) VALUES
	  ('e',1,'planning','succeeded',1,1), ('e',2,'reopen','succeeded',1,6);
	UPDATE epic_tasks SET kind='design', writer='planned', writer_reason='A small isolated edit.' WHERE epic='e' AND seq=1;
	INSERT INTO epic_task_versions (epic,task,version,source,step,reason,writer,writer_reason,state,created) VALUES
	  ('e',1,2,'grant','','More files.','','','applied',2),
	  ('e',1,3,'orchestrator','rebrief','Rebrief.','big','Cross-package repair.','applied',3),
	  ('e',1,4,'approach','declined','Other plan.','refused','Unused choice.','refused',4),
	  ('e',1,5,'approach','pending','Open.','checking','Pending choice.','checking',5),
	  ('other',1,2,'orchestrator','other-step','Other.','other','Unrelated choice.','applied',2);
	INSERT INTO epic_tasks (epic,seq,turn,title,deliverable,status,kind,revises,writer,writer_reason)
	VALUES ('e',3,2,'Revise T1: one','','open','design',1,'big','Cross-package repair.');
	UPDATE steps SET revision='first-base',prompt='private prompt',prompt_bytes=14 WHERE id='a';
	UPDATE steps SET revision='second-base' WHERE id='b';`)
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--json")
	if err != nil {
		t.Fatal(err)
	}
	type selection struct {
		Version                      int
		Source, Step, Writer, Reason string
	}
	var report struct {
		Rows []struct {
			WriterSelections []selection
			Steps            []struct {
				Agent, Revision string
				PromptBytes     int
				Costs           []localTestCost
			}
		}
		Total localTestCost
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil || len(report.Rows) != 4 {
		t.Fatalf("report: %v: %s", err, out)
	}
	row := report.Rows[1]
	want := []selection{
		{1, "planner", "planning", "planned", "A small isolated edit."},
		{3, "orchestrator", "rebrief", "big", "Cross-package repair."},
	}
	if !slices.Equal(row.WriterSelections, want) || len(report.Rows[0].WriterSelections) != 0 ||
		len(report.Rows[2].WriterSelections) != 0 {
		t.Errorf("wrong applied writer history: %+v", report.Rows)
	}
	inherited := []selection{{1, "inherited", "", "big", "Cross-package repair."}}
	if got := report.Rows[3].WriterSelections; !slices.Equal(got, inherited) {
		t.Errorf("reopening inherits the current writer without a new selection: %+v", got)
	}
	if len(row.Steps) != 3 || row.Steps[0].Revision != "first-base" || row.Steps[0].PromptBytes != 14 ||
		row.Steps[0].Agent != "little" || len(row.Steps[0].Costs) != 2 || row.Steps[0].Costs[0].Model != "first" ||
		row.Steps[1].Revision != "second-base" || report.Total.Requests != 6 || strings.Contains(out, "private prompt") {
		t.Errorf("lost step identity, duplicated usage or exposed prompt: %+v", report)
	}
}

func TestUsageDirectorSelection(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	seedUsageSQL(
		t,
		path,
		"UPDATE epic_tasks SET turn=0, writer='engineer', writer_reason='Direct work.' WHERE epic='e' AND seq=1",
	)
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--json")
	var report struct {
		Rows []struct {
			WriterSelections []struct{ Source, Step string }
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Rows) < 2 {
		t.Fatalf("report: %v: %s", err, out)
	}
	if got := report.Rows[1].WriterSelections; len(got) != 1 || got[0].Source != "director" || got[0].Step != "" {
		t.Errorf("direct assignment attributed to %+v", got)
	}
}
