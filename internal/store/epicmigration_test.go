package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// epicTableColumns returns, keyed by table, the columns in declaration order of every table migrations 00014, 00016,
// 00019, 00028, 00030, 00035, 00036, 00037, 00038, 00040, 00041, 00043, 00044, 00049, 00051, 00052, 00079, 00081 and
// 00186 create, and of the columns those migrations and 00020, 00021, 00022, 00025, 00029, 00033, 00034, 00035, 00039, 00040,
// 00042, 00044, 00045, 00048, 00050, 00051, 00052, 00053, 00054, 00057, 00065, 00070, 00078, 00079, 00080, 00081,
// 00083, 00085, 00157, 00161, 00165, 00177, 00181, 00182, 00183, 00184 and 00222 add to epic tables.
func epicTableColumns() map[string][]string {
	return map[string][]string{
		"epics": {
			"id", "repository", "title", "approved", "intent", "care", "approach", "release_then", "checks",
			"phase", "created", "changed", "paused", "parked", "retried", "base", "branch", "workflow",
			"workflow_text", "workflow_sha256", "pause_source", "stored_base", "candidate", "summary", "phase_at",
			"report_phase", "report_shipped", "report_not_shipped", "report_why",
			// R6: closed_by and superseded_by, the closer and the epic that replaces it, are 00048_change_close.sql.
			"closed_by", "superseded_by",
			// park_class, the class of the park, which says who answers it, is 00050_park_class.sql.
			"park_class",
			// steerer, the session that steers the epic, is 00080_epic_steerer.sql.
			"steerer",
			// host, the host the epic's work lives on, is 00097_engine_hosts.sql.
			"host",
			// release_tag, the tag the epic's release tag step names, is 00161_epics_notices_activity.sql.
			"release_tag",
			// number, colour_index, short_title, description, sigil and landing are 00209_magnum_columns.sql.
			"number", "colour_index", "short_title", "description", "sigil", "landing",
		},
		// Each epic's revision, which 00072_epic_revisions_table.sql moves out of epics.
		"epic_revisions": {"epic", "revision"},
		// verb, how the epic answers a failure, and survives, whether a premise's ask survives it being wrong, are
		// 00157_contract_fields.sql.
		"epic_failures":  {"epic", "position", "id", "text", "rating", "response", "verb"},
		"epic_additions": {"epic", "position", "location", "what", "why", "cost"},
		// dropped_by, which 00044_met_at_base_question.sql added, is dropped by 00155_drop_met_at_base_park.sql.
		"epic_requirements": {"epic", "position", "id", "text", "evidence", "kind", "item"},
		"epic_premises":     {"epic", "position", "id", "text", "if_wrong", "survives"},
		"epic_exclusions":   {"epic", "position", "text"},
		"epic_alternatives": {"epic", "position", "alternative", "why_not", "reconsider"},
		// source, where the step was read from, is 00181_release_step_source.sql.
		"epic_release_steps": {"epic", "position", "step", "target", "undo", "kind", "params", "source"},
		"epic_gates": {
			"epic", "position", "name", "argv", "limit_seconds", "needs", "agent", "must", "must_not", "always", "note",
			// cores, memory, gpu and vram, the gate's starting requirement, are 00222_gate_starting.sql.
			"cores", "memory", "gpu", "vram",
		},
		"epic_gate_lists": {"epic", "list", "position", "gate"},
		// The recipient an owner's decision is owed to, from 00081_epic_actions.sql.
		"epic_decisions": {
			"epic", "seq", "client_id", "text", "time", "question", "maker", "maker_session", "recipient",
		},
		// The epic's action log: each move and owner or orreryd control, from 00081_epic_actions.sql.
		"epic_actions": {
			"epic", "seq", "kind", "maker", "maker_session", "from_session", "to_session", "recipient", "at",
		},
		"epic_triggers": {"epic", "id", "cause", "state", "turn", "created"},
		"epic_turns": {
			"epic", "seq", "step", "state", "reason", "seen", "outline", "outcome", "started", "ended",
			"told", "stop", "resets",
		},
		"epic_turn_decisions": {"epic", "turn", "position", "text"},
		"epic_tasks": {
			"epic", "seq", "turn", "title", "deliverable", "status", "gate", "evidence", "stage", "base", "attempt",
			"rerun", "held", "step", "red_run", "green_run", "revision", "failure", "review", "refs",
			"gate_pos", "finding_pos", "batch", "guard", "needs_files", "decisions", "after_tasks", "question",
			// The declared gate-needed changes, from 00065_task_gate_changes.sql.
			"gate_changes",
			// The key of the last orchestrator decision carried out, from 00137_task_build_repeats.sql, which renames
			// the rebriefs column of 00077_gambit_ladder.sql.
			"decided",
			// The notes a task's build holds, a JSON list, from 00078_task_review_undetermined.sql.
			"notes",
			// The task's reopen generation, from 00087_task_generation.sql.
			"generation",
			// The seqs of the tasks the task depends on, from 00088_task_depends_on.sql.
			"depends_on",
			// The task's kind and the seq of the design task it revises, from 00091_task_kind.sql.
			"kind",
			"revises",
			// The seq of the task this task was split from, from 00104_task_split_test_runs.sql.
			"split_from",
			// The no verdicts of the build's current unit, from 00137_task_build_repeats.sql, which drops the no_verdict
			// count of 00021_task_build.sql.
			"no_verdicts",
			// The infrastructure failure the task's build last reran its unit for, from 00138_step_ends.sql.
			"fault",
			// A task park's class, reason and the id of the trigger that woke the planner, from 00184_task_parks.sql.
			"park_class", "park", "park_wake",
			// The files an implementer declared beyond the owned files with a reason each, from 00195_task_declared_files.sql.
			"declared_files",
			"writer", "writer_reason", "additional_evidence", "proof_pos", "proof_runs",
		},
		"epic_task_files":        {"epic", "task", "position", "path"},
		"epic_task_requirements": {"epic", "task", "position", "requirement"},
		"epic_task_contributes":  {"epic", "task", "position", "requirement"},
		"epic_task_test_changes": {"epic", "task", "position", "path"},
		// The task spec versions, from 00063_task_versions.sql.
		"epic_task_versions": {
			"epic", "task", "version", "source", "decision", "step", "reason", "deliverable", "files", "test_changes",
			"gate", "evidence", "state", "red_run", "refusal", "created", "settled", "writer", "writer_reason",
		},
		// The reason a review gate with no holds or fails verdict ended so, from 00078_task_review_undetermined.sql. The
		// generation each review, finding, rung and outcome was written under is from 00087_task_generation.sql.
		"epic_task_reviews": {
			"epic", "task", "generation", "attempt", "position", "gate", "step", "verdict", "reason",
		},
		"epic_task_findings": {
			"epic", "task", "generation", "attempt", "review", "position", "id", "claim", "citation", "location",
			"evidence", "verify_by", "step", "result", "reason", "unverified",
		},
		// The task ladder's rungs and their outcomes, from 00070_task_ladder.sql.
		"epic_task_rungs": {
			"epic", "task", "generation", "rung", "kind", "moved_by", "cause", "gate", "assertion", "step", "created",
		},
		// The tree and signature a failed try's outcome records, from 00182_task_tries.sql, and the moved_by, gate,
		// assertion and step of the failure it ended with, from 00183_task_try_moves.sql.
		"epic_task_rung_outcomes": {
			"epic", "task", "generation", "rung", "outcome", "reason", "ended", "tree", "signature", "moved_by", "gate",
			"assertion", "step",
		},
		// The files orchestrator decisions refused per task, from 00074_task_repairs.sql.
		"epic_task_refused": {"epic", "task", "path", "decision", "created"},
		"epic_reviewers": {
			"epic", "position", "name", "enabled", "stage", "must", "must_not", "prompt", "agent", "model", "tools",
			"effort", "limit_seconds", "verify",
			// gate_output, whether the reviewer is given the gate output, is 00177_reviewer_gate_output.sql.
			"gate_output",
			// The inline reviewer's harness is 00237_session_harness.sql.
			"harness",
		},
		"epic_workflow_nodes": {"epic", "position", "id", "parent", "kind"},
		"epic_node_runs": {
			"source_ordinal",
			"epic",
			"path",
			"id",
			"node",
			"kind",
			"task",
			"round",
			"state",
			"outcome",
			"loop_round",
			"granted",
			"mark",
			"started",
			"ended",
			"attempt",
			"revision",
			"refs",
			"refs_checked",
			"result",
			"output",
		},
		// The step a gate's test run belongs to, from 00144_gate_test_runs.sql, which also drops the
		// epic_task_test_runs table 00104_task_split_test_runs.sql made.
		"epic_node_checks": {
			"source_ordinal",
			"id",
			"epic",
			"path",
			"revision",
			"argv",
			"limit_seconds",
			"needs",
			"state",
			"grant_id",
			"holder",
			"exit",
			"timed_out",
			"not_run",
			"stdout",
			"stderr",
			"created",
			"ended",
			"key_lines",
			"on_controller",
			"step",
			// cpu_usec and peak_bytes, the gate's cost, are 00165_gate_cost.sql.
			"cpu_usec",
			"peak_bytes",
			// gate, the name of the gate a check runs, is 00199_node_check_gate.sql.
			"gate",
			// The Go module path the check ended with, from 00200_node_check_module.sql.
			"module",
			// The build of the orreryd that ended the check, from 00215_node_check_build.sql.
			"build",
			// The reason of the ruling that ended the check, from 00229_ruling_memory.sql.
			"stopped",
			// Physical measurement and reader identity from 00256_plan_baselines.sql.
			"sample",
			"sample_key",
			"sample_note",
		},
		"epic_release_runs": {
			"epic", "part", "position", "attempt", "step", "start", "head", "finish", "commits", "evidence",
			"passed", "reason", "at",
		},
		"epic_tells":  {"epic", "seq", "text", "at", "told", "question", "steerer_delivered", "audience"},
		"epic_stalls": {"epic", "seq", "at", "tasks", "runs", "actions", "parked", "park", "base", "halted"},
		"epic_questions": {
			"epic", "seq", "turn", "text", "state", "label", "choices", "recommended", "why", "confidence", "replaces",
			"replaced_by", "choice",
			// The escalation of a question, from 00085_question_escalation.sql.
			"escalated", "escalation_reason", "escalation_maker", "escalation_session", "escalation_told",
			// Whether the question offers other, from 00167_epic_waits.sql.
			"offers_other",
			// difference, need_key and reversibility are 00209_magnum_columns.sql.
			"difference", "need_key", "reversibility",
		},
		// The call each planner turn made on an open question a planner turn asked, from 00123_epic_question_calls.sql.
		"epic_question_calls": {"epic", "question", "turn", "call", "reason"},
		// The waits an epic holds, from 00167_epic_waits.sql.
		"epic_waits": {
			"epic", "seq", "words", "until", "decision", "start", "check_every", "max_wait", "next_check", "deadline",
			"checks", "wakes", "seen", "state", "ended", "ended_by", "deadline_question",
		},
		"epic_reviews":         {"epic", "frozen", "clean"},
		"epic_review_verdicts": {"epic", "position", "reviewer", "step", "verdict", "reason"},
		"epic_ledger": {
			"epic", "id", "position", "reviewer", "finding", "claim", "citation", "location", "evidence", "verify_by",
			"step", "result", "unverified", "reason",
		},
		"epic_review_rounds": {"epic", "round", "revision", "tasks", "outcome"},
		"epic_closures":      {"epic", "round", "finding", "step", "result", "reason"},
		"epic_review_holds":  {"epic", "step"},
		"epic_sessions":      {"epic", "session", "call", "at", "creator"},
		"epic_seen":          {"epic", "at"},
		// The node run each park question names, from 00071_park_question_runs.sql.
		"epic_park_question_runs": {"epic", "question", "path"},
		// The slowdowns an epic's review stored at its freeze, from 00201_review_slowdowns.sql.
		"epic_review_slowdowns": {"epic", "revision", "slowdowns"},
		// R2: the actions a planner turn returned, from 00049_planner_actions.sql. park, the planner park an action
		// answers, is 00051_park_bound.sql. requirement and item, what an amend_evidence action asks for, are
		// 00052_evidence_amendments.sql. deliverable, what a change_approach action asks for, is 00070_task_ladder.sql.
		// files and remove_files, the files a change_approach action adds and removes, are 00077_gambit_ladder.sql.
		// reviewer, the reviewer a rerun_review action names, is 00079_gap_reconcile.sql.
		"planner_actions": {
			"epic", "turn", "position", "kind", "node", "task", "close_kind", "by_epic", "reason", "state",
			"refusal", "park", "requirement", "item", "deliverable", "files", "remove_files", "reviewer",
			// The tasks a split action's descendants are, from 00104_task_split_test_runs.sql.
			"split_tasks",
		},
		// The gaps a planner turn declared it cannot resolve without the owner, from 00079_gap_reconcile.sql.
		"planner_unresolvable": {"epic", "turn", "position", "gap", "reason", "recommended"},
		// The planner turns each gap was given, and the reruns of the review a rerun_review action asked for, from
		// 00079_gap_reconcile.sql. Each turn's base and signature are from 00146_gap_turn_base_signature.sql, and each
		// turn's stall mark, its tasks, runs and actions, from 00168_gap_turn_marks.sql.
		"epic_gap_turns": {
			"epic",
			"gap",
			"turn",
			"reason",
			"created",
			"base",
			"signature",
			"tasks",
			"runs",
			"actions",
		},
		"epic_review_reruns": {"epic", "reviewer", "turn", "position", "created"},
		"epic_main_takes":    {"epic", "seq", "path", "created"},
		// The amendments of the epics' Requirement evidence items, from 00052_evidence_amendments.sql.
		"epic_amendments": {
			"epic", "seq", "requirement", "amender", "turn", "position", "prior_item", "item", "reason", "base",
			"state", "red_attempt", "red_run", "stored_base", "green_attempt", "green_run", "repro_check", "refusal",
			"created", "settled",
		},
		// R5: the planner-class parks of each epic and their chains, from 00051_park_bound.sql. stored_base and
		// candidate, the epic's heads when the park was stored, are 00118_park_chain_calls.sql. state, who answers
		// the park, is dropped by 00130_drop_park_bound.sql and added back by 00170_park_state_hand_over.sql.
		"epic_parks": {
			"epic", "seq", "class", "subject", "chain", "reason", "created", "stored_base", "candidate", "state",
		},
		// The host calls an epic's host work runs off the interpreter's pass, from 00186_epic_host_calls.sql.
		"epic_host_calls": {
			"epic", "seq", "call", "key", "host", "started_at", "ended_at", "outcome", "detail", "result",
		},
		"engine_rate_limits": {"session_id", "status", "kind", "resets_at", "at"},
		"evidence_runs": {
			"source_ordinal",
			"id",
			"epic",
			"item",
			"revision",
			"phase",
			"source",
			"state",
			"spec",
			"grant_id",
			"holder",
			"exit",
			"timed_out",
			"not_captured",
			"log_hash",
			"log_bytes",
			"judge_step",
			"judges",
			"verdict",
			"judge_reason",
			"passed",
			"created",
			"ended",
			"stderr_hash",
			"stderr_bytes",
			"capture",
			"gatherer",
			"retried",
		},
		"evidence_artifacts":  {"run", "position", "path", "state", "hash", "blob", "size"},
		"pushed_epic_notices": {"epic", "time"},
	}
}

// columnsOf returns the column names of table in declaration order.
func columnsOf(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT column_name FROM information_schema.columns
 WHERE table_schema='public' AND table_name=$1 ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatalf("list columns of %s: %v", table, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan column of %s: %v", table, err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate columns of %s: %v", table, err)
	}
	return names
}

// rowsOf reads each fixture in physical insertion order, each as the values of its columns in declaration order.
func rowsOf(t *testing.T, db *sql.DB, table string) [][]any {
	t.Helper()
	return orderedRows(t, db, table, "ctid")
}

func orderedRows(t *testing.T, db *sql.DB, table, order string) [][]any {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM ` + table + ` ORDER BY ` + order)
	if err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %s: %v", table, err)
	}
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		out = append(out, vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s: %v", table, err)
	}
	return out
}

// seededEpic is the id of the epic seedEpic inserts.
const seededEpic = "orrery-0123456/epic-one"

// seedEpic inserts the epic seededEpic with one decision, the rows the append-only triggers guard.
func seedEpic(t *testing.T, db sqlcgen.DBTX) {
	t.Helper()
	const id = seededEpic
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO epics
		(id, repository, title, approved, intent, care, approach, release_then, checks, phase, created, changed)
		VALUES ($1, '/work/repo', 'Epic one', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
		'accepted', 1700000000, 1700000000)`, id); err != nil {
		t.Fatalf("insert epic: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO epic_decisions (epic, seq, client_id, text, time)
		VALUES ($1, 1, 'D1', 'Use the store', 1700000000)`, id); err != nil {
		t.Fatalf("insert decision: %v", err)
	}
}

func TestEpicTablesCreatedOnFreshOpen(t *testing.T) {
	t.Parallel()
	// The migrated image is the file Open makes of a fresh path, so the store opened from it is a fresh Open's.
	s := openEpicStore(t)

	tables := tableNames(t, s)
	columns := epicTableColumns()
	for name, want := range columns {
		if !tables[name] {
			t.Errorf("table %q missing after migration", name)
			continue
		}
		if got := columnsOf(t, s, name); !reflect.DeepEqual(got, want) {
			t.Errorf("columns of %s = %v, want %v", name, got, want)
		}
	}
	for name := range tables {
		if strings.HasPrefix(name, "epic") && columns[name] == nil {
			t.Errorf("unexpected epic table %q", name)
		}
	}
}

func TestPlannerControlColumnsDefaultOnFreshOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The migrated image is the file Open makes of a fresh path, so the store opened from it is a fresh Open's.
	s := openEpicStore(t)

	added := []struct {
		table, column, typ, dflt string
	}{
		{"epics", "retried", "BIGINT", "0"},
		{"epics", "stored_base", "TEXT", "''"},
		{"epics", "candidate", "TEXT", "''"},
		{"epic_tasks", "writer", "TEXT", "''"},
		{"epic_tasks", "writer_reason", "TEXT", "''"},
		{"epic_tasks", "additional_evidence", "TEXT", "'[]'"},
		{"epic_tasks", "proof_pos", "BIGINT", "0"},
		{"epic_tasks", "proof_runs", "TEXT", "''"},
		{"epic_task_versions", "writer", "TEXT", "''"},
		{"epic_task_versions", "writer_reason", "TEXT", "''"},
		{"epic_tasks", "batch", "TEXT", "''"},
		{"epic_turns", "told", "BIGINT", "0"},
		{"epic_turns", "stop", "BIGINT", "0"},
		{"epic_turns", "resets", "BIGINT", "0"},
		{"epic_decisions", "question", "BIGINT", "0"},
		{"pending_notices", "epic", "TEXT", "''"},
		{"epic_questions", "label", "TEXT", "''"},
		{"epic_questions", "choices", "TEXT", "'[]'"},
		{"epic_questions", "recommended", "TEXT", "''"},
		{"epic_questions", "why", "TEXT", "''"},
		{"epic_questions", "confidence", "TEXT", "''"},
		{"epic_questions", "replaces", "BIGINT", "0"},
		{"epic_questions", "replaced_by", "BIGINT", "0"},
		{"epic_questions", "choice", "TEXT", "''"},
		{"epic_questions", "offers_other", "BIGINT", "1"},
		{"epic_tells", "question", "BIGINT", "0"},
		{"epic_reviewers", "gate_output", "BIGINT", "0"},
		{"epic_reviewers", "harness", "TEXT", "''"},
		{"sessions", "harness", "TEXT", "''"},
		{"sessions", "model", "TEXT", "''"},
		{"sessions", "effort", "TEXT", "''"},
		{"sessions", "native_thread", "TEXT", "''"},
	}
	for _, c := range added {
		var typ, dflt string
		var notNull int
		if err := s.db.QueryRowContext(ctx,
			`SELECT upper(data_type), (is_nullable='NO')::int, replace(column_default,'::text','')
 FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name=$2`,
			c.table, c.column).Scan(&typ, &notNull, &dflt); err != nil {
			t.Fatalf("read column %s.%s: %v", c.table, c.column, err)
		}
		if typ != c.typ || notNull != 1 || dflt != c.dflt {
			t.Errorf("%s.%s = type %q, notnull %d, default %q; want type %q, NOT NULL, default %q",
				c.table, c.column, typ, notNull, dflt, c.typ, c.dflt)
		}
	}
}

func TestPushedEpicNoticesKeepOneRowPerEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	// The constraint under test is in the migrated schema, so the store starts from the migrated image.
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	const epic = "orrery-0123456/epic-one"
	insert := func(at int64) error {
		_, err := s.fixtureExec(ctx, `INSERT INTO pushed_epic_notices (epic, time) VALUES ($1, $2)`, epic, at)
		return err
	}
	if err := insert(1700000000); err != nil {
		t.Fatalf("first pushed notice of %s: %v", epic, err)
	}
	err = insert(1700000100)
	if !hasStoreSQLState(err, "23505") {
		t.Fatalf("second pushed notice of %s: err = %v, want the one-row-per-epic refusal", epic, err)
	}
	want := [][]any{{epic, int64(1700000000)}}
	if got := rowsOf(t, s.db.DB, "pushed_epic_notices"); !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed notices after refused insert = %v, want %v", got, want)
	}
}

func TestEpicTriggerStateAcceptsOnlyPendingClaimedConsumed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	// The constraint under test is in the migrated schema, so the store starts from the migrated image.
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	const epic = "orrery-0123456/epic-one"
	insert := func(id, state string) error {
		_, err := s.fixtureExec(ctx, `INSERT INTO epic_triggers (epic, id, cause, state, created)
			VALUES ($1, $2, 'epic created', $3, 1700000000)`, epic, id, state)
		return err
	}

	accepted := []string{"pending", "claimed", "consumed"}
	for _, state := range accepted {
		if err := insert("trigger-"+state, state); err != nil {
			t.Fatalf("insert trigger in state %q: %v", state, err)
		}
	}
	refused := []string{"", "open", "Pending", "free", "running"}
	for i, state := range refused {
		err := insert(fmt.Sprintf("refused-%d", i), state)
		if !hasStoreSQLState(err, "23514") {
			t.Fatalf("insert trigger in state %q: err = %v, want the state CHECK refusal", state, err)
		}
	}

	want := [][]any{
		{epic, "trigger-pending", "epic created", "pending", int64(0), int64(1700000000)},
		{epic, "trigger-claimed", "epic created", "claimed", int64(0), int64(1700000000)},
		{epic, "trigger-consumed", "epic created", "consumed", int64(0), int64(1700000000)},
	}
	if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, want) {
		t.Fatalf("triggers after refused inserts = %v, want %v", got, want)
	}
}

func TestEpicTurnsRefuseSecondRunningTurnPerEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	// The constraint under test is in the migrated schema, so the store starts from the migrated image.
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	const first, second = "orrery-0123456/epic-one", "orrery-0123456/epic-two"
	turn := func(epic string, seq int, state string) error {
		_, err := s.fixtureExec(ctx, `INSERT INTO epic_turns (epic, seq, state, seen, started)
			VALUES ($1, $2, $3, 0, 1700000000)`, epic, seq, state)
		return err
	}

	if err := turn(first, 1, "running"); err != nil {
		t.Fatalf("first running turn of %s: %v", first, err)
	}
	if err := turn(second, 1, "running"); err != nil {
		t.Fatalf("running turn of %s while %s runs: %v", second, first, err)
	}
	err = turn(first, 2, "running")
	if !hasStoreSQLState(err, "23505") {
		t.Fatalf("second running turn of %s: err = %v, want the one-running-turn refusal", first, err)
	}
	for seq, state := range []string{"succeeded", "failed", "free"} {
		if err := turn(first, seq+2, state); err != nil {
			t.Fatalf("%s turn of %s while a turn runs: %v", state, first, err)
		}
	}
}

func TestEpicDecisionsRefuseUpdateAndDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	// The constraint under test is in the migrated schema, so the store starts from the migrated image.
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	const id = seededEpic
	seedEpic(t, fixtureDB{s: s})
	want := [][]any{{id, int64(1), "D1", "Use the store", int64(1700000000), int64(0), "", "", ""}}

	if got := rowsOf(t, s.db.DB, "epic_decisions"); !reflect.DeepEqual(got, want) {
		t.Fatalf("seeded decisions = %v, want %v", got, want)
	}

	_, err = s.fixtureExec(ctx, `UPDATE epic_decisions SET text = 'rewritten' WHERE epic = $1`, id)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("UPDATE on epic_decisions: err = %v, want the append-only refusal", err)
	}
	_, err = s.fixtureExec(ctx, `DELETE FROM epic_decisions WHERE epic = $1`, id)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("DELETE on epic_decisions: err = %v, want the append-only refusal", err)
	}

	if got := rowsOf(t, s.db.DB, "epic_decisions"); !reflect.DeepEqual(got, want) {
		t.Fatalf("decisions after refused UPDATE and DELETE = %v, want %v", got, want)
	}
}
