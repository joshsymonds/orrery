package build

import (
	"slices"
	"testing"
)

// TestDeclaredFilesNoRuleGrant: an implementer's needs_context return is a request to the orchestrator whatever files
// it declares, with no file granted by rule and no task version stored from the implementer's step. A return that
// carries needs_files fails the implementer schema, and one that declares its files in declared_files passes it.
func TestDeclaredFilesNoRuleGrant(t *testing.T) {
	t.Parallel()
	t.Run("a needs_context return declaring a file the task does not own is a request", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.writeRoles("orchestrator = \"" + orchAgent + "\"\n")
		guardStartImplementer(f)
		before := f.task()
		f.returnRequest(0, "needs_context", "the spec is short", "internal/other/a.go")
		f.pass()
		task := f.task()
		if task.Build.Stage != StageOrchestrate || task.Build.Rerun != before.Build.Rerun {
			t.Errorf("build stage %s rerun %d, want orchestrate at rerun %d", task.Build.Stage, task.Build.Rerun,
				before.Build.Rerun)
		}
		if !slices.Equal(task.Files, before.Files) {
			t.Errorf("Files = %v, want %v: the declared file is not granted by rule", task.Files, before.Files)
		}
		if len(task.Versions) != len(before.Versions) {
			t.Errorf("Versions = %+v, want the %d stored before: no task version comes from the implementer's step",
				task.Versions, len(before.Versions))
		}
		if start := f.lastStart(); start.ID != orchID(0, 0) {
			t.Errorf("last start %s, want the orchestrator %s deciding the request", start.ID, orchID(0, 0))
		}
	})
	t.Run("a needs_context return declaring a file the task does not own decides a request", func(t *testing.T) {
		t.Parallel()
		view := owning(needsFilesView(
			"needs_context",
			`{"status":"needs_context","summary":"the spec is short",`+
				`"declared_files":[{"path":"internal/other/a.go","reason":"the spec needs it"}]}`,
		), "a.go")
		next := view.Task.Build
		next.Stage, next.NoVerdicts = StageOrchestrate, ""
		runDecideCases(t, Decide, []decideCase{{
			name: "the build moves to orchestrate on the implementer's step, granting nothing",
			view: view,
			want: Action{Kind: ActMove, Next: next},
		}})
	})
	t.Run("a return that carries needs_files fails the implementer schema", func(t *testing.T) {
		t.Parallel()
		if err := implementerReturnError(
			t, `{"status":"needs_context","summary":"stuck","needs_files":["internal/other/a.go"]}`,
		); err == nil {
			t.Error("schema accepted a return with needs_files, want a refusal")
		}
	})
	t.Run("a return that declares its files in declared_files passes the implementer schema", func(t *testing.T) {
		t.Parallel()
		ret := `{"status":"needs_context","summary":"stuck",` +
			`"declared_files":[{"path":"internal/other/a.go","reason":"the spec needs it"}]}`
		if err := implementerReturnError(t, ret); err != nil {
			t.Fatalf("schema refused a return with declared_files: %v", err)
		}
	})
}
