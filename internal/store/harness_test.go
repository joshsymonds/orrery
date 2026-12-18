package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHarnessIdentitySurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	director := EngineAdd{ID: "director", Harness: "codex", Model: "director-model", Effort: "high"}
	step := EngineAdd{ID: "worker", Kind: KindStep, Harness: "codex", Model: "step-model", Effort: "medium"}
	ops := []EngineOp{
		director, step, labelledStepOf(step.ID, "example/epic", "T1"),
		EngineSet{ID: director.ID, Changes: EngineChanges{NativeThread: strOf("thread-director")}},
		EngineSet{ID: director.ID, Changes: EngineChanges{State: strOf("idle"), Reason: strOf("cleared")}},
		EngineClearReason{ID: director.ID, Prefix: "clear"},
	}
	if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.EngineSessions(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("EngineSessions: %v, %v", rows, err)
	}
	if rows[0].NativeThread != "thread-director" || rows[0].ClaudeSession != "" {
		t.Errorf(
			"director after restart: native thread %q, Claude session %q",
			rows[0].NativeThread,
			rows[0].ClaudeSession,
		)
	}
	reader := NewReader(path)
	for i, want := range []EngineAdd{director, step} {
		row, err := s.EngineSession(ctx, want.ID)
		if err != nil || row != rows[i] || row.Harness != want.Harness || row.Model != want.Model ||
			row.Effort != want.Effort {
			t.Errorf("EngineSession %q: %+v, listed %+v, %v; want %+v", want.ID, row, rows[i], err, want)
		}
		history, err := reader.EngineHistory(ctx, want.ID, 0, 10)
		if err != nil || history.Harness != want.Harness || history.Model != want.Model ||
			history.Effort != want.Effort {
			t.Errorf("EngineHistory %q: %+v, %v; want %+v", want.ID, history, err, want)
		}
	}
	listed, err := reader.HeadlessSessions(ctx, 0)
	if err != nil || len(listed) != 1 || listed[0].Harness != director.Harness || listed[0].Model != director.Model ||
		listed[0].Effort != director.Effort || listed[0].ClaudeSession != "" {
		t.Errorf("HeadlessSessions: %+v, %v; want %+v without a Claude session", listed, err, director)
	}
	checkStepHarness(t, s, step)
}

func checkStepHarness(t *testing.T, s *Store, want EngineAdd) {
	t.Helper()
	ctx := t.Context()
	row, err := s.Step(ctx, want.ID)
	if err != nil || row.Harness != want.Harness || row.Model != want.Model {
		t.Errorf("Step: harness %q model %q, %v; want %+v", row.Harness, row.Model, err, want)
	}
	open, err := s.OpenSteps(ctx)
	if err != nil || len(open) != 1 || open[0].Harness != want.Harness || open[0].Model != want.Model {
		t.Errorf("OpenSteps: %+v, %v; want %+v", open, err, want)
	}
	listed, err := s.StepListings(ctx, "example/epic", "T1")
	if err != nil || len(listed) != 1 || listed[0].Harness != want.Harness || listed[0].Model != want.Model {
		t.Errorf("StepListings: %+v, %v; want %+v", listed, err, want)
	}
	if listing := row.Listing(); listing.Harness != want.Harness || listing.Model != want.Model {
		t.Errorf("StepRow.Listing: %+v; want %+v", listing, want)
	}
}

func TestHarnessUsageReadsSearchByLedgerKey(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	texts := sqlcQueryTexts(t)
	for _, name := range []string{"ListSessionUsesOfClaudeSessions", "ListStepEpicsOfClaudeSessions"} {
		plan := planDetails(t, s.db.DB, name, texts[name])
		if len(plan) == 0 || !strings.HasPrefix(plan[0], "SEARCH sessions USING INDEX sessions_usage_key ") ||
			!strings.Contains(plan[0], "= ANY ($1)") {
			t.Errorf("%s: want indexed ledger key lookup, got %q", name, plan)
		}
	}
}

func TestHarnessUsageByThreadWithoutClaudeRouting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	step := labelledStepOf("worker", "example/epic", "T1")
	step.Caller.Session = "director"
	ops := []EngineOp{
		EngineAdd{ID: step.Caller.Session, Dir: "/workspace", Harness: "codex"},
		EngineSet{ID: step.Caller.Session, Changes: EngineChanges{NativeThread: strOf("thread-director")}},
		EngineAdd{ID: step.ID, Kind: KindStep, Harness: "codex"}, step,
		EngineSet{ID: step.ID, Changes: EngineChanges{NativeThread: strOf("thread-step")}},
	}
	if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
		t.Fatal(err)
	}
	r := NewReader(path)
	if key, ok, err := r.SessionClaude(ctx, step.Caller.Session); err != nil || !ok || key != "thread-director" {
		t.Errorf("director ledger key: %q, %t, %v", key, ok, err)
	}
	if key, ok, err := s.DueClaudeSession(
		ctx,
		DueResume{Kind: dueKindStep, Target: step.ID},
	); err != nil || !ok ||
		key != "thread-step" {
		t.Errorf("step due ledger key: %q, %t, %v", key, ok, err)
	}
	ids := []string{"thread-director", "thread-step"}
	uses, err := r.SessionUses(ctx, ids)
	if err != nil || uses[ids[0]].Kind != KindEngine ||
		uses[ids[1]] != (SessionUse{Kind: KindStep, Agent: step.Agent}) {
		t.Errorf("SessionUses: %+v, %v", uses, err)
	}
	epics, err := r.StepEpics(ctx, ids)
	if err != nil || len(epics) != 1 || len(epics[ids[1]]) != 1 || epics[ids[1]][0] != step.Epic {
		t.Errorf("StepEpics: %+v, %v", epics, err)
	}
	for _, id := range ids {
		if dir, ok, err := r.claudeSessionDirectory(ctx, id); err != nil || ok || dir != "" {
			t.Errorf("native thread %q got Claude route: %q, %t, %v", id, dir, ok, err)
		}
	}
	checkEpic := func() {
		t.Helper()
		usage, err := r.EpicUsageSessions(ctx, step.Epic)
		if err != nil || len(usage) != 2 || usage[0] != (EpicUsageSession{Session: step.ID, ClaudeSession: ids[1]}) ||
			usage[1] != (EpicUsageSession{Session: step.Caller.Session, ClaudeSession: ids[0], Shared: true}) {
			t.Errorf("EpicUsageSessions: %+v, %v", usage, err)
		}
	}
	checkEpic()
	epic := fullEpic(step.Epic)
	epic.Steerer = step.Caller.Session
	createEpic(t, s, epic)
	checkEpic()
}

func TestHarnessModelChangeFollowsStepAndSurvivesStateChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	step := EngineAdd{ID: "worker", Kind: KindStep, Harness: "codex", Model: "first", Effort: "high"}
	ops := []EngineOp{
		step, labelledStepOf(step.ID, "example/epic", "T1"),
		EngineSet{ID: step.ID, Changes: EngineChanges{Model: strOf("second")}},
		EngineSet{ID: step.ID, Changes: EngineChanges{State: strOf("idle"), Reason: strOf("cleared")}},
		EngineClearReason{ID: step.ID, Prefix: "clear"},
	}
	if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
		t.Fatal(err)
	}
	step.Model = "second"
	row, err := s.EngineSession(ctx, step.ID)
	if err != nil || row.Model != step.Model || row.Harness != step.Harness || row.Effort != step.Effort ||
		row.Reason != "" {
		t.Errorf("EngineSession after switch: %+v, %v; want %+v", row, err, step)
	}
	checkStepHarness(t, s, step)
}

func TestHarnessRelaunchTracksCurrentRoleSettings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	step := EngineAdd{ID: "worker", Kind: KindStep, Harness: "claude", Model: "first", Effort: "high"}
	if err := s.ApplyEngine(
		ctx,
		[]EngineOp{step, labelledStepOf(step.ID, "example/epic", "T1")},
		engineNowAt(),
	); err != nil {
		t.Fatal(err)
	}
	launch := EngineLaunch{ID: step.ID, Model: "second", Effort: "medium"}
	if err := s.ApplyEngine(ctx, []EngineOp{launch, step}, engineNowAt()); err == nil {
		t.Fatal("duplicate step should roll back the launch")
	}
	row, err := s.EngineSession(ctx, step.ID)
	if err != nil || row.Tracked || row.Model != step.Model || row.Effort != step.Effort {
		t.Fatalf("failed launch changed row: %+v, %v", row, err)
	}
	for _, current := range []EngineLaunch{launch, {ID: step.ID}} {
		if err := s.ApplyEngine(ctx, []EngineOp{current}, engineNowAt()); err != nil {
			t.Fatal(err)
		}
		row, err = s.EngineSession(ctx, step.ID)
		if err != nil || !row.Tracked || row.Model != current.Model || row.Effort != current.Effort ||
			row.Harness != step.Harness {
			t.Fatalf("row after launch: %+v, %v; want %+v", row, err, current)
		}
		step.Model = current.Model
		checkStepHarness(t, s, step)
	}
}

func TestHarnessInlineReviewerRoundTrip(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	epic := fullEpic("example/epic")
	epic.Reviewers[0].Harness = "codex"
	createEpic(t, s, epic)
	got, err := s.Epic(t.Context(), epic.ID)
	if err != nil || len(got.Reviewers) != 2 || got.Reviewers[0].Harness != "codex" || got.Reviewers[1].Harness != "" {
		t.Fatalf("reviewers after storage: %+v, %v", got.Reviewers, err)
	}
}

func TestHarnessMigrationKeepsExistingSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 236)
	if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO sessions (id, server, pane, kind, claude_session)
		VALUES ('director', '', '', 'engine', 'existing')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO epic_reviewers
		(epic, position, name, enabled, stage, must, must_not, prompt, agent, model, tools, effort, limit_seconds, verify)
		VALUES ('example/epic', 1, 'floor', 1, '[]', '[]', '[]', 'review', '', 'model', '[]', 'high', 60, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("apply harness migration: %v", err)
	}
	row, err := s.EngineSession(ctx, "director")
	if err != nil || row.ClaudeSession != "existing" || row.NativeThread != "" || row.Harness != "" ||
		row.Model != "" ||
		row.Effort != "" {
		t.Fatalf("session after migration: %+v, %v", row, err)
	}
	if harness := readText(t, s, `SELECT harness FROM epic_reviewers WHERE name = 'floor'`); harness != "" {
		t.Fatalf("existing reviewer migrated with harness %q", harness)
	}
}
