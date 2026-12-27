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
	caller := EngineAdd{
		ID:              "caller",
		PlacementReason: "Default",
		Harness:         "codex",
		Model:           "caller-model",
		Effort:          "high",
	}
	step := EngineAdd{ID: "worker", Kind: KindStep, PlacementReason: "Caller",
		Harness: "codex", Model: "step-model", Effort: "medium"}
	worker := stepAddOf(step.ID)
	worker.Caller.Session = caller.ID
	ops := []EngineOp{
		caller, step, worker,
		EngineSet{ID: caller.ID, Changes: EngineChanges{NativeThread: strOf("thread-caller")}},
		EngineSet{ID: caller.ID, Changes: EngineChanges{State: strOf("idle"), Reason: strOf("cleared")}},
		EngineClearReason{ID: caller.ID, Prefix: "clear"},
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
	if rows[0].NativeThread != "thread-caller" || rows[0].ClaudeSession != "" {
		t.Errorf(
			"caller after restart: native thread %q, Claude session %q",
			rows[0].NativeThread,
			rows[0].ClaudeSession,
		)
	}
	reader := NewReader(path)
	for i, want := range []EngineAdd{caller, step} {
		row, err := s.EngineSession(ctx, want.ID)
		if err != nil || row != rows[i] || row.PlacementReason != want.PlacementReason ||
			row.Harness != want.Harness || row.Model != want.Model ||
			row.Effort != want.Effort {
			t.Errorf("EngineSession %q: %+v, listed %+v, %v; want %+v", want.ID, row, rows[i], err, want)
		}
		history, err := reader.EngineHistory(ctx, want.ID, 0, 10)
		if err != nil || history.PlacementReason != want.PlacementReason ||
			history.Harness != want.Harness || history.Model != want.Model ||
			history.Effort != want.Effort {
			t.Errorf("EngineHistory %q: %+v, %v; want %+v", want.ID, history, err, want)
		}
	}
	listed, err := reader.HeadlessSessions(ctx, 0)
	if err != nil || len(listed) != 1 || listed[0].PlacementReason != caller.PlacementReason ||
		listed[0].Harness != caller.Harness || listed[0].Model != caller.Model ||
		listed[0].Effort != caller.Effort || listed[0].ClaudeSession != "" {
		t.Errorf("HeadlessSessions: %+v, %v; want %+v without a Claude session", listed, err, caller)
	}
	checkStepHarness(t, s, step)
	listings, err := s.RunningStepListings(ctx)
	if err != nil || len(listings) != 1 || listings[0].PlacementReason != step.PlacementReason {
		t.Errorf("RunningStepListings: %+v, %v", listings, err)
	}
	listings, err = s.CallerStepListings(ctx, caller.ID)
	if err != nil || len(listings) != 1 || listings[0].PlacementReason != step.PlacementReason {
		t.Errorf("CallerStepListings: %+v, %v", listings, err)
	}
}

func checkStepHarness(t *testing.T, s *Store, want EngineAdd) {
	t.Helper()
	ctx := t.Context()
	row, err := s.Step(ctx, want.ID)
	if err != nil || row.PlacementReason != want.PlacementReason ||
		row.Harness != want.Harness || row.Model != want.Model {
		t.Errorf("Step: harness %q model %q, %v; want %+v", row.Harness, row.Model, err, want)
	}
	open, err := s.OpenSteps(ctx)
	if err != nil || len(open) != 1 || open[0].PlacementReason != want.PlacementReason ||
		open[0].Harness != want.Harness || open[0].Model != want.Model {
		t.Errorf("OpenSteps: %+v, %v; want %+v", open, err, want)
	}
	if listing := row.Listing(); listing.PlacementReason != want.PlacementReason ||
		listing.Harness != want.Harness || listing.Model != want.Model {
		t.Errorf("StepRow.Listing: %+v; want %+v", listing, want)
	}
}

func TestHarnessUsageReadsSearchByLedgerKey(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	texts := sqlcQueryTexts(t)
	const name = "ListSessionUsesOfClaudeSessions"
	plan := planDetails(t, s.db.DB, name, texts[name])
	if len(plan) == 0 || !strings.HasPrefix(plan[0], "SEARCH sessions USING INDEX sessions_usage_key ") ||
		!strings.Contains(plan[0], "= ANY ($1)") {
		t.Errorf("%s: want indexed ledger key lookup, got %q", name, plan)
	}
}

func TestHarnessUsageByThreadWithoutClaudeRouting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	step := stepAddOf("worker")
	step.Caller.Session = "caller"
	ops := []EngineOp{
		EngineAdd{ID: step.Caller.Session, Dir: "/workspace", Harness: "codex"},
		EngineSet{ID: step.Caller.Session, Changes: EngineChanges{NativeThread: strOf("thread-caller")}},
		EngineAdd{ID: step.ID, Kind: KindStep, Harness: "codex", Model: "step-model"}, step,
		EngineSet{ID: step.ID, Changes: EngineChanges{NativeThread: strOf("thread-step")}},
	}
	if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
		t.Fatal(err)
	}
	listed, err := s.CallerStepListings(ctx, step.Caller.Session)
	if err != nil || len(listed) != 1 || listed[0].Harness != "codex" || listed[0].Model != "step-model" {
		t.Errorf("CallerStepListings: %+v, %v; want the step with its session's harness and model", listed, err)
	}
	r := NewReader(path)
	if key, ok, err := r.SessionClaude(ctx, step.Caller.Session); err != nil || !ok || key != "thread-caller" {
		t.Errorf("caller ledger key: %q, %t, %v", key, ok, err)
	}
	if key, ok, err := s.DueClaudeSession(
		ctx,
		DueResume{Target: step.ID},
	); err != nil || !ok ||
		key != "thread-step" {
		t.Errorf("step due ledger key: %q, %t, %v", key, ok, err)
	}
	ids := []string{"thread-caller", "thread-step"}
	uses, err := r.SessionUses(ctx, ids)
	if err != nil || uses[ids[0]].Kind != KindEngine ||
		uses[ids[1]] != (SessionUse{Kind: KindStep, Agent: step.Agent}) {
		t.Errorf("SessionUses: %+v, %v", uses, err)
	}
	for _, id := range ids {
		if dir, ok, err := r.claudeSessionDirectory(ctx, id); err != nil || ok || dir != "" {
			t.Errorf("native thread %q got Claude route: %q, %t, %v", id, dir, ok, err)
		}
	}
}

func TestHarnessModelChangeFollowsStepAndSurvivesStateChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	step := EngineAdd{ID: "worker", Kind: KindStep, Harness: "codex", Model: "first", Effort: "high"}
	ops := []EngineOp{
		step, stepAddOf(step.ID),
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
		[]EngineOp{step, stepAddOf(step.ID)},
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
