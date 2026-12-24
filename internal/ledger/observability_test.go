package ledger_test

import (
	"database/sql"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestInferenceNativeReplay(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	s := ledger.Start{
		Context:         "example-step",
		AgentID:         "example-step",
		AgentType:       "example-role",
		StartedAt:       100,
		RequestedModel:  "requested",
		ReasoningEffort: "high",
	}
	for range 2 {
		for _, u := range []session.Usage{
			{ThreadID: "thread", TurnID: "turn", InputTokens: 10, CachedTokens: 3, OutputTokens: 4, ReasoningTokens: 2},
			{ThreadID: "thread", TurnID: "turn", InputTokens: 14, CachedTokens: 4, OutputTokens: 6, ReasoningTokens: 3},
		} {
			if err := l.RecordCodex(ctx, ledger.NativeStart("host", s, u), u); err != nil {
				t.Fatal(err)
			}
		}
		for _, h := range []string{"antigravity", "muse"} {
			if err := l.RecordCompletion(
				ctx,
				h,
				"host",
				s,
				session.TurnUsage{
					Thread:     h,
					ID:         "one",
					Model:      "actual",
					Input:      2,
					Output:     5,
					CacheWrite: 4,
					Reasoning:  1,
				},
			); err != nil {
				t.Fatal(err)
			}
		}
		l.reopen(t)
	}
	db, err := sql.Open("sqlite3", l.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for kind, want := range map[string][5]int{"codex_advance": {2, 10, 6, 0, 3}, "turn_summary": {1, 2, 5, 4, 1}, "model_completion": {1, 2, 5, 4, 1}} {
		var got [5]int
		err = db.QueryRow(`SELECT count(*),sum(input_tokens),sum(output_tokens),sum(cache_write_tokens),sum(reasoning_tokens) FROM llm_trace WHERE kind=? AND session_id='example-step' AND step_id=session_id AND role='example-role' AND started_ms IS NULL AND first_ms IS NULL AND ended_ms IS NULL AND usage_state='complete' AND billed_cost_nano_usd IS NULL`, kind).
			Scan(&got[0], &got[1], &got[2], &got[3], &got[4])
		if err != nil || got != want {
			t.Errorf("%s: %v, %v", kind, got, err)
		}
	}
}

func TestInferenceMigration(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	id, err := l.Start(ctx, ledger.Start{StartedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(ctx, id, ledger.Finish{CompletedAt: 2, InputTokens: 17}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", l.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrations, err := fs.Sub(ledger.MigrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.DownTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM requests WHERE id=? AND input_tokens=17 AND NOT EXISTS(SELECT 1 FROM llm_trace)`, id).
		Scan(&n); err != nil ||
		n != 1 {
		t.Fatalf("migration lost history or invented observations: %d %v", n, err)
	}
}

func TestInferenceRecoveryAndOverlap(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	id, err := l.Start(ctx, ledger.Start{Attempt: &ledger.Attempt{StartedMS: 10001}})
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Dispatch(ctx, id, 10003); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", l.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(
		`CREATE TRIGGER drop_finish BEFORE UPDATE ON requests BEGIN SELECT RAISE(ABORT,'private');END`,
	); err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(
		ctx,
		id,
		ledger.Finish{CompletedAt: 15, Attempt: &ledger.Attempt{Kind: "gateway", EndedMS: 15000, Outcome: "success"}},
	); err == nil {
		t.Fatal("expected rollback")
	}
	l.reopen(t)
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE kind='gateway' AND outcome='incomplete' AND ended_ms IS NULL AND dispatch_ms=10003`).
		Scan(&count); err != nil ||
		count != 1 {
		t.Errorf("unfinalized: %d %v", count, err)
	}
	if err = l.Observe(ctx, []ledger.Execution{
		{Action: "session", Session: "s"},
		{Action: "prompt", Session: "s", Ref: "w", At: 100},
		{Action: "retry", Session: "s", Ref: "retry", At: 110},
		{Action: "tool", Session: "s", Ref: "a", At: 120},
		{Action: "tool", Session: "s", Ref: "b", At: 125},
		{Action: "result", Session: "s", Ref: "a", At: 145, Outcome: "success"},
		{Action: "result", Session: "s", Ref: "b", At: 150, Outcome: "success"},
		{Action: "turn_end", Session: "s", At: 160, Outcome: "success"},
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM llm_trace WHERE (kind='queue' AND ended_ms IS NOT NULL) OR (kind='retry' AND ended_ms<>120)`).
		Scan(&count); err != nil ||
		count != 0 {
		t.Errorf("invented queue duration or missed retry close: %d %v", count, err)
	}
	if err = db.QueryRow(`SELECT elapsed_ms FROM llm_elapsed WHERE session_id='s' AND kind='tool'`).
		Scan(&count); err != nil ||
		count != 30 {
		t.Errorf("overlap: %d %v", count, err)
	}
}

func TestInferenceClaudeSuperseded(t *testing.T) {
	l := observations(t)
	first := session.ClaudeReport(
		[]byte(`{"type":"assistant","uuid":"first","message":{"id":"a","usage":{"input_tokens":3}}}`),
	)
	next := session.ClaudeReport(
		[]byte(
			`{"type":"assistant","uuid":"next","supersedes":["first"],"message":{"id":"b","usage":{"input_tokens":3,"output_tokens":7}}}`,
		),
	)
	for range 2 {
		for _, r := range []*session.Report{first, next} {
			if err := l.RecordClaude(t.Context(), "s", 10, r); err != nil {
				t.Fatal(err)
			}
		}
		l.reopen(t)
	}
	db, err := sql.Open("sqlite3", l.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM llm_trace WHERE kind='claude_completion' AND superseded_by IS NOT NULL AND output_tokens IS NULL`).
		Scan(&count); err != nil ||
		count != 1 {
		t.Fatalf("superseded: %d %v", count, err)
	}
}

func TestInferenceIncompleteBridge(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	s := ledger.Start{StartedAt: 10, Context: "step", AgentType: "reviewer", AgentID: "step"}
	for range 2 {
		for _, r := range []session.TurnUsage{
			{Thread: "t", ID: "partial", Model: "m", Input: 5, Reasoning: 3, MissingOutput: true},
			{Thread: "t", ID: "empty", Model: "m", MissingInput: true, MissingOutput: true, MissingRead: true, MissingWrite: true, MissingReasoning: true},
		} {
			if err := l.RecordCompletion(ctx, "muse", "host", s, r); err != nil {
				t.Error(err)
			}
		}
		l.reopen(t)
	}
	totals, err := ledger.NewReader(l.path).ModelSessionTotals(ctx, 0, 20)
	if err != nil || len(totals) != 1 || totals[0].Requests != 2 || totals[0].PartialUsage != 1 ||
		totals[0].MissingUsage != 1 ||
		totals[0].ReasoningTokens != 3 ||
		totals[0].InputTokens != 5 {
		t.Errorf("bridge totals: %+v %v", totals, err)
	}
}
