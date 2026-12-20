package cli_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func seedUsageSQL(t *testing.T, path, statements string) {
	t.Helper()
	if _, err := os.Stat(path + ".postgres"); err == nil {
		pgtest.Populate(t, path, statements)
		return
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), statements)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

// The two tasks share a requirement, and two writers worked on T1. The session shared by steps of
// different epics remains ambiguous even when a filter selects only one of the steps.
func pipelineStore(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "controller #1.db")
	storetest.Seed(t, path)
	seedUsageSQL(t, path, `
	INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
	VALUES ('e','','','','','','','','','released',1,1), ('other','','','','','','','','','building',1,1);
	INSERT INTO epic_tasks (epic,seq,turn,title,deliverable,status)
	VALUES ('e',1,1,'one','','done'), ('e',2,1,'two','','failed'), ('other',1,1,'three','','open');
	INSERT INTO epic_requirements (epic,position,id,text,evidence,kind,item)
	VALUES ('e',1,'R1','','','','{}'), ('e',2,'R2','','','','{}');
	INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created,passed)
	VALUES ('green','e','R1','','green','captured','ended','{}',1,1),
	       ('stale','e','R2','','green','captured','ended','{"limit":1}',1,1);
	INSERT INTO epic_task_requirements (epic,task,position,requirement) VALUES ('e',1,1,'R1'), ('e',2,1,'R2');
	INSERT INTO epic_task_contributes (epic,task,position,requirement) VALUES ('e',1,1,'R2');
	INSERT INTO epic_task_reviews (epic,task,generation,attempt,position,gate,step,verdict)
	VALUES ('e',1,0,1,1,'lint','review','fails'), ('e',1,0,2,1,'lint','again','holds');
	INSERT INTO epic_review_rounds (epic,round,revision,tasks,outcome) VALUES ('e',1,'','[1]','closed');
	INSERT INTO epic_review_verdicts (epic,position,reviewer,step,verdict,reason)
	VALUES ('e',1,'last','epic-review','holds','');
	WITH work(id,epic,task,role,agent) AS (VALUES
	 ('a','e','T1','implementer','little'), ('b','e','T1','implementer','big'),
	 ('review','e','T1','review-gate','critic'), ('epic-review','e','','reviewer','critic'),
	 ('c','e','T2','implementer','big'), ('d','other','T1','implementer','big'), ('lost','e','T2','',''))
	INSERT INTO steps (id,epic,task,role,agent,prompt,output_schema,workspace,revision,worktree,done_value,
	 read_only,owned,gate,gate_limit,started,checks,result,status,end_value,reason,ended)
	SELECT id,epic,task,role,agent,'','','','','','',false,'','',0,1,'','','','','',1 FROM work;
	INSERT INTO sessions (id,server,pane,claude_session) VALUES ('a','','','one'), ('b','','','two'),
	 ('review','','','critic'), ('epic-review','','','last'), ('c','','','shared'), ('d','','','shared');
	INSERT INTO process_runs (kind,epic,task,step,gate,round,ended,cpu_usec) VALUES
	 ('step gate','e','T1','a','check',1,5,200), ('step gate','e','T1','a','check',2,6,300),
	 ('step gate','e','T1','b','check',1,7,NULL), ('step gate','e','T1','b','check',2,NULL,900),
	 ('node check','e','','','done',1,8,400), ('command','e','T1','a','',0,1,800);`)
	return path
}

func pipelineLedger(t *testing.T, path string) {
	t.Helper()
	writer, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	seedUsageSQL(t, path, `
	WITH work(session,model,effort,price,billed,ended) AS (VALUES
	 ('one','first','high',1000000000,0,2), ('one','first','high',NULL,NULL,3),
	 ('one','first','low',2000000000,1000000000,4), ('one','first','high',999,999,NULL),
	 ('two','second','',4000000000,0,5), ('critic','judge','medium',8000000000,0,6),
	 ('last','judge','medium',16000000000,0,7), ('shared','ambiguous','',999,999,2), ('','empty','',999,999,2))
	INSERT INTO requests (started_at,completed_at,account,seat,context,requested_model,resolved_model,
	 reasoning_effort,claude_session,agent_id,agent_type,list_cost_nano_usd,billed_cost_nano_usd)
	SELECT 1,ended,'','','','asked',model,effort,session,'','',price,billed FROM work;`)
}

type localTestCost struct {
	Role, Agent, Model, Effort      string
	Requests, Unpriced, ListNanoUSD int64
}

func TestUsageLocalOutcomes(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Total struct{ Requests, ListNanoUSD, BilledNanoUSD, Unpriced, Unbilled int64 }
		Rows  []struct {
			Change, Phase, Task, Status                                           string
			Attempts, Reviews, FailedReviews, CorrectionRounds, MissingUsageSteps int
			Gates, GateRetries, GateCPUUsec, UnmeasuredGates                      int
			Profiles, Requirements                                                []string
			Costs                                                                 []localTestCost
		}
		Requirements []struct{ Change, Requirement, State string }
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if total := report.Total; total.Requests != 6 || total.ListNanoUSD != 31_000_000_000 ||
		total.BilledNanoUSD != 1_000_000_000 || total.Unpriced != 1 || total.Unbilled != 1 {
		t.Errorf("wrong sums: %s", out)
	}
	if len(report.Rows) != 3 || len(report.Requirements) != 2 || report.Requirements[0].State != "green" ||
		report.Requirements[1].State != "pending" {
		t.Fatalf("expected change-only, T1 and T2, and current evidence only: %s", out)
	}
	overhead, task, failed := report.Rows[0], report.Rows[1], report.Rows[2]
	if overhead.Task != "" || overhead.Reviews != 1 || overhead.CorrectionRounds != 1 || overhead.GateCPUUsec != 400 ||
		len(overhead.Costs) != 1 || overhead.Costs[0].ListNanoUSD != 16_000_000_000 {
		t.Errorf("wrong change overhead: %+v", overhead)
	}
	if task.Change != "e" || task.Phase != "released" || task.Task != "T1" || task.Status != "done" ||
		task.Attempts != 2 || task.Reviews != 2 || task.FailedReviews != 1 || task.CorrectionRounds != 1 ||
		task.Gates != 3 || task.GateRetries != 1 || task.GateCPUUsec != 500 || task.UnmeasuredGates != 1 ||
		!slices.Equal(
			task.Profiles,
			[]string{"big", "little"},
		) || !slices.Equal(task.Requirements, []string{"R1", "R2"}) {
		t.Errorf("wrong task: %+v", task)
	}
	if len(task.Costs) != 4 || !slices.ContainsFunc(task.Costs, func(c localTestCost) bool {
		return c.Role == "implementer" && c.Agent == "little" && c.Model == "first" && c.Effort == "high" &&
			c.Requests == 2 && c.Unpriced == 1 && c.ListNanoUSD == 1_000_000_000
	}) {
		t.Errorf("missing resolved model and effort group: %+v", task.Costs)
	}
	if failed.Status != "failed" || failed.MissingUsageSteps != 2 || len(failed.Costs) != 0 {
		t.Errorf("lost the failed task or charged ambiguous requests: %+v", failed)
	}
}

func TestUsageLocalUnfinishedRequests(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	// Writer a has two finalized effort groups and one open request. Leave b
	// with only an open request, and keep ambiguous and empty keys unassigned.
	seedUsageSQL(t, ledger.Path(path), `
	UPDATE requests SET completed_at=NULL WHERE claude_session IN ('two','shared','');`)
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rows []struct {
			MissingUsageSteps int
			Steps             []struct {
				ID                 string
				UnfinishedRequests int
				Costs              []localTestCost
			}
		}
		Total localTestCost
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil || len(report.Rows) != 3 {
		t.Fatalf("report: %v: %s", err, out)
	}
	task, failed := report.Rows[1], report.Rows[2]
	if len(task.Steps) != 3 || task.Steps[0].ID != "a" || task.Steps[0].UnfinishedRequests != 1 ||
		task.Steps[1].ID != "b" || task.Steps[1].UnfinishedRequests != 1 || task.Steps[2].UnfinishedRequests != 0 {
		t.Fatalf("want one unfinished request per writer: %+v", task.Steps)
	}
	if len(failed.Steps) != 2 || failed.Steps[0].UnfinishedRequests != 0 || failed.Steps[1].UnfinishedRequests != 0 {
		t.Errorf("attributed ambiguous or empty keys: %+v", failed.Steps)
	}
	if task.MissingUsageSteps != 1 || len(task.Steps[0].Costs) != 2 || len(task.Steps[1].Costs) != 0 ||
		report.Total.Requests != 5 || report.Total.ListNanoUSD != 27_000_000_000 {
		t.Errorf("unfinished requests changed finalized usage: %+v", report)
	}
}

func TestUsageLocalAttributesRepeatedAttemptsAndGateTime(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	seedUsageSQL(t, path, `
	UPDATE steps SET agent='little', started=10, ended=30, end_value='gate_failed' WHERE id='a';
	UPDATE steps SET agent='little', started=29, ended=45, end_value='done' WHERE id='b';
	UPDATE steps SET role='orchestrator', started=25, ended=29 WHERE id='review';
	UPDATE steps SET ended=0 WHERE id='c';
	UPDATE process_runs SET run_usec=round*1000 WHERE step IN ('a','b');`)
	seedUsageSQL(t, ledger.Path(path), `
	UPDATE requests SET resolved_model='first', reasoning_effort='high' WHERE claude_session='two';`)
	out, err := runUsage(t, "--local", "--store", path, "--change", "e", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rows []struct {
			Task                    string
			StepSpanSeconds         *int64
			GateRunUsec, Recoveries int64
			Costs                   []localTestCost
			Steps                   []struct {
				ID, Role, Agent, End string
				Started, Ended       int64
				Costs                []localTestCost
			}
		}
	}
	if err = json.Unmarshal([]byte(out), &report); err != nil || len(report.Rows) != 3 {
		t.Fatalf("report: %v: %s", err, out)
	}
	row := report.Rows[1]
	if row.Task != "T1" || row.GateRunUsec != 4000 || row.Recoveries != 1 || row.StepSpanSeconds == nil ||
		*row.StepSpanSeconds != 35 || report.Rows[2].StepSpanSeconds != nil {
		t.Fatalf("wrong recorded intervals or recovery count: %s", out)
	}
	if len(row.Steps) != 3 || row.Steps[0].ID != "a" || row.Steps[0].End != "gate_failed" ||
		row.Steps[0].Started != 10 || row.Steps[0].Ended != 30 || len(row.Steps[0].Costs) != 2 ||
		row.Steps[1].Role != "orchestrator" || row.Steps[2].ID != "b" || row.Steps[2].Agent != "little" ||
		len(row.Steps[2].Costs) != 1 || row.Steps[2].Costs[0].ListNanoUSD != 4_000_000_000 ||
		row.Steps[2].Costs[0].Model != "first" || row.Steps[2].Costs[0].Effort != "high" {
		t.Fatalf("lost attempt detail: %+v", row.Steps)
	}
	if len(row.Costs) != 3 || !slices.ContainsFunc(row.Costs, func(cost localTestCost) bool {
		return cost.Agent == "little" && cost.Effort == "high" && cost.Requests == 3 &&
			cost.ListNanoUSD == 5_000_000_000
	}) {
		t.Fatalf("lost aggregate: %+v", row.Costs)
	}
}

func TestUsageLocalFilters(t *testing.T) {
	path := pipelineStore(t)
	other := filepath.Join(t.TempDir(), "ledger #2.db")
	pipelineLedger(t, other)
	args := []string{"--local", "--store", path, "--ledger", other, "--change", "e"}
	for _, filter := range [][]string{{"--profile", "little"}, {"--task", "T1"}, {"--requirement", "R1"}} {
		out, err := runUsage(t, append(slices.Clone(args), filter...)...)
		if err != nil {
			t.Fatal(err)
		}
		requireUsageRow(t, out, "total", "5", "$15.00", "$1.00", "1", "1")
		for _, want := range []string{"big,little", "R1,R2", "first", "high", "low", "shared", "known"} {
			if !strings.Contains(out, want) {
				t.Errorf("%q: missing %q: %s", filter, want, out)
			}
		}
		if strings.Contains(out, "T2") || strings.Contains(out, "last") {
			t.Errorf("%q: leaked another task or change overhead: %s", filter, out)
		}
	}
	out, err := runUsage(t, append(args, "--task", "T2", "--requirement", "R2", "--profile", "big")...)
	if err != nil || !strings.Contains(out, "failed") || strings.Contains(out, "T1") {
		t.Errorf("contributor and owner filters: %v: %s", err, out)
	}
}

func TestUsageLocalBeforeEffortWasRecorded(t *testing.T) {
	path := pipelineStore(t)
	seedUsageSQL(t, path, `
	INSERT INTO integrate_rounds (epic,path,attempt,task,round,step,verdict,created)
	VALUES ('e','integrate',1,1,1,'review','merged',1), ('e','integrate',1,1,2,'review','merged',2);
	UPDATE steps SET task = 'integrate' WHERE id = 'review';
	UPDATE steps SET task = 'release/step' WHERE id = 'epic-review';`)
	seedUsageSQL(t, ledger.Path(path), `
	CREATE TABLE requests(id INTEGER PRIMARY KEY, claude_session TEXT, completed_at INTEGER, resolved_model TEXT,
	 list_cost_nano_usd INTEGER, billed_cost_nano_usd INTEGER);
	INSERT INTO requests VALUES (1,'critic',1,'resolved',2000000000,0), (2,'last',2,'resolved',1000000000,0);`)
	out, err := runUsage(t, "--local", "--store", path, "--requirement", "R2")
	if err != nil {
		t.Fatal(err)
	}
	requireUsageRow(t, out, "e", "T1", "review-gate", "critic", "resolved", "-", "1", "$2.00", "$0.00", "0", "0")
	requireUsageRow(t, out, "total", "1", "$2.00", "$0.00", "0", "0")
	if !strings.Contains(out, "T2") {
		t.Errorf("missing requirement owner: %s", out)
	}
	out, err = runUsage(t, "--local", "--store", path)
	if err != nil {
		t.Fatal(err)
	}
	requireUsageRow(t, out, "e", "-", "reviewer", "critic", "resolved", "-", "1", "$1.00", "$0.00", "0", "0")
	requireUsageRow(t, out, "total", "2", "$3.00", "$0.00", "0", "0")
	db, err := sql.Open("sqlite3", ledger.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	var migrated int
	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_table_info('requests')
	 WHERE name = 'reasoning_effort'`).Scan(&migrated)
	if err = errors.Join(err, db.Close()); err != nil || migrated != 0 {
		t.Errorf("ledger schema changed: %d: %v", migrated, err)
	}
}

func TestUsageLocalReadOnly(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "orrery", "orrery.db")
	for _, missing := range []string{path, ledger.Path(path)} {
		if _, err := runUsage(t, "--local"); err == nil {
			t.Errorf("expected error for absent %s", missing)
		}
		if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("report created %s: %v", missing, err)
		}
		storetest.Seed(t, path)
	}
	for _, args := range [][]string{
		{"--local", "--epic", "e"}, {"--local", "--url", "http://serve.invalid"}, {"--local", "--days", "7"},
		{"--url", "http://serve.invalid", "--change", "e"}, {"--local", "--task", "bad"},
	} {
		if _, err := runUsage(t, args...); !errors.Is(err, cli.ErrUsage) {
			t.Errorf("Usage(%q) = %v, want a usage error", args, err)
		}
	}
}

// A replan keeps one change and adds a second. Spend belongs to the original authorization once,
// even on a shared task. Historical work without a Plan keeps its own recorded parent.
func TestUsageLocalDeliveryAttribution(t *testing.T) {
	filename := pipelineStore(t)
	pipelineLedger(t, ledger.Path(filename))
	seedUsageSQL(t, filename, `
	INSERT INTO contracts(id,created) VALUES ('agreement',1), ('legacy',1);
	INSERT INTO contract_versions(contract,version,repository,title,care,body,decisions,open_decisions,words,writer,at,changed_rows,changed_sections)
	VALUES ('agreement',1,'','','','{}','[]',0,'','',1,'[]','[]'), ('agreement',2,'','','','{}','[]',0,'','',2,'[]','[]');
	INSERT INTO delivery_agreements(design,contract) VALUES ('project','agreement');
	INSERT INTO delivery_plans(contract,revision,version,body) VALUES ('agreement',1,1,'{}'),('agreement',2,2,'{}');
	INSERT INTO delivery_changes(change_id,contract,revision,version,number,colour_index,authorized_version,authorized_plan)
	VALUES ('e','agreement',1,1,1,0,1,1),('e','agreement',2,2,1,0,1,1),('other','agreement',2,2,2,1,2,2);
	INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
	VALUES ('legacy','','','','','','','','','released',1,1);
	UPDATE sessions SET claude_session='extra' WHERE id='d';`)
	seedUsageSQL(t, ledger.Path(filename), `
	INSERT INTO requests (started_at,completed_at,account,seat,context,requested_model,resolved_model,
	reasoning_effort,claude_session,agent_id,agent_type,list_cost_nano_usd,billed_cost_nano_usd)
	VALUES(1,2,'','','','asked','consumer','','extra','','',1000000000,0);`)
	args := []string{"--local", "--store", filename, "--json"}
	for _, filter := range [][]string{{"--design", "project"}, {"--contract", "agreement"}} {
		out, err := runUsage(t, append(slices.Clone(args), filter...)...)
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Rows []struct {
				Design, Contract, Change          string
				AuthorizedVersion, AuthorizedPlan int
			}
			ByDesign, ByContract, ByChange map[string]localTestCost
			Total                          localTestCost
		}
		if err = json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		const sum = 32_000_000_999
		if len(report.Rows) != 5 || report.Total.ListNanoUSD != sum || report.ByDesign["project"].ListNanoUSD != sum ||
			report.ByContract["agreement"].ListNanoUSD != sum ||
			report.ByChange["e"].ListNanoUSD != 31_000_000_999 ||
			report.ByChange["other"].ListNanoUSD != 1_000_000_000 {
			t.Fatalf("%v: %s", filter, out)
		}
		for _, row := range report.Rows {
			want := 1
			if row.Change == "other" {
				want = 2
			}
			if row.Design != "project" || row.Contract != "agreement" || row.AuthorizedVersion != want ||
				row.AuthorizedPlan != want {
				t.Errorf("wrong lineage: %+v", row)
			}
		}
	}
	out, err := runUsage(t, "--local", "--store", filename, "--design", "project", "--contract", "legacy")
	if err != nil || strings.Contains(out, "R1") || strings.Contains(out, "released") {
		t.Fatalf("leaked another agreement: %v: %s", err, out)
	}
	out, err = runUsage(t, "--local", "--store", filename, "--contract", "legacy")
	if err != nil || !strings.Contains(out, "released") || strings.Contains(out, "R1") {
		t.Fatalf("lost historical parent: %v: %s", err, out)
	}
}

func TestUsageLocalBeforeChange(t *testing.T) {
	path := pipelineStore(t)
	pipelineLedger(t, ledger.Path(path))
	seedUsageSQL(t, path, `
 INSERT INTO designs(id,title,conversation,created) VALUES
 ('sketch','','original',1), ('empty','','',1);
 INSERT INTO contracts(id,created) VALUES ('standalone',1);
 INSERT INTO contract_versions(contract,version,repository,title,care,body,decisions,open_decisions,words,writer,at,changed_rows,changed_sections)
 VALUES ('standalone',1,'','','','{}','[]',0,'','elsewhere',1,'[]','[]');
 INSERT INTO design_conversations(design,seq,session,previous,at) VALUES
 ('sketch',1,'director','original',2), ('sketch',2,'elsewhere','director',5);
 INSERT INTO sessions(id,server,pane,claude_session) VALUES ('director','','','director-usage');
 UPDATE steps SET epic='',task='',role='',prompt_bytes=123 WHERE id <> 'b';
 UPDATE steps SET caller='elsewhere' WHERE id IN ('a','d');
 UPDATE steps SET caller='director',started=3,ended=4 WHERE id IN ('b','review');
 UPDATE steps SET caller='elsewhere',started=6,ended=7 WHERE id='epic-review';
 INSERT INTO steps(id,caller,agent,prompt,output_schema,workspace,revision,worktree,done_value,read_only,
 owned,gate,gate_limit,started,checks,result,status,end_value,reason,ended)
 VALUES ('after-handoff','original','','','','','','','',true,'','',0,3,'','','','','',4);
 INSERT INTO design_steps(step,design,kind,subject,repository,revision,delta,created) VALUES
 ('a','sketch','research','','','','',1),('c','sketch','closure','','','','',2),
 ('b','sketch','reproduce','','','','',3);`)
	base := []string{"--local", "--store", path}
	args := append(slices.Clone(base), "--json", "--design", "sketch")
	out, err := runUsage(t, args...)
	type spend struct{ Requests, ListNanoUSD int64 }
	type designReport struct {
		Rows []struct {
			Design, Change, Phase string
			Steps                 []struct {
				ID, Role    string
				PromptBytes int
			}
			MissingUsageSteps int
			Total             spend
		}
		Scope                          string
		UnattributedSteps              *int
		Total                          spend
		ByDesign, ByContract, ByChange map[string]spend
	}
	var report designReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Rows) != 1 {
		t.Fatalf("missing pre-Change design: %v %s", err, out)
	}
	row := report.Rows[0]
	if row.Change != "" || row.Phase != "design" || row.Design != "sketch" || len(row.Steps) != 3 ||
		row.Steps[0].Role != "research" ||
		row.Steps[0].PromptBytes != 123 ||
		row.Steps[1].Role != "closure" ||
		row.Steps[2].ID != "review" || row.Steps[2].Role != "commissioned" ||
		row.MissingUsageSteps != 1 || report.UnattributedSteps != nil ||
		row.Total != (spend{Requests: 4, ListNanoUSD: 11_000_000_000}) ||
		report.Total != row.Total ||
		report.ByDesign["sketch"] != row.Total ||
		len(report.ByContract)+len(report.ByChange) != 0 {
		t.Fatalf("wrong design spend %+v", report)
	}
	// A step with both links stays on the Change. An explicit Design beats the caller.
	// At step start, elsewhere worked on one Design for d and two for epic-review.
	out, err = runUsage(t, append(slices.Clone(base), "--json")...)
	var all designReport
	if err != nil || json.Unmarshal([]byte(out), &all) != nil {
		t.Fatalf("read controller totals: %v %s", err, out)
	}
	_, standalone := all.ByDesign["standalone"]
	if !standalone ||
		all.UnattributedSteps == nil || *all.UnattributedSteps != 3 || !strings.Contains(all.Scope, "unattributedSteps") ||
		all.Total != (spend{Requests: 5, ListNanoUSD: 15_000_000_000}) ||
		all.ByDesign["sketch"] != row.Total || len(all.ByDesign) != 2 ||
		all.ByChange["e"].Requests != 1 {
		t.Fatalf("wrong controller totals: %v %s", err, out)
	}
	out, err = runUsage(t, base...)
	if err != nil || !strings.Contains(out, "Unattributed steps: 3") {
		t.Errorf("missing unattributed count: %v %s", err, out)
	}
	for _, filter := range [][]string{{"--task", "T1"}, {"--requirement", "R1"}, {"--profile", "little"}, {"--contract", "sketch"}, {"--change", "e"}} {
		filtered, filterErr := runUsage(t, append(slices.Clone(args), filter...)...)
		var got designReport
		if filterErr != nil || json.Unmarshal([]byte(filtered), &got) != nil || len(got.Rows) != 0 {
			t.Errorf("design charged to %v: %v %s", filter, filterErr, filtered)
		}
	}
}
