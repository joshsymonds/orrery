package enginehost

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDirectorResumeAfterHarnessChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ saved, current, want, thread string }{
		{"codex", "claude", "codex", "native-thread"},
		{"antigravity", "claude", "antigravity", "native-thread"},
		{"muse", "codex", "muse", "native-thread"},
		{"claude", "codex", "claude", "claude-session"},
		{"", "codex", "claude", "claude-session"},
	} {
		t.Run(tc.saved+"-to-"+tc.current, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			rolestest.Write(t, home, roles.Role{Name: directorRole, Harness: tc.current, Model: "incompatible"})
			host := &selectionHost{}
			m := newDirectorManager(
				t,
				directorEnviron(t, home),
				newDirectorSink(),
				"a",
				map[string]holderhost.Host{"b": host},
			)
			add := store.EngineAdd{
				ID:      stepA,
				Dir:     t.TempDir(),
				State:   stateInterrupted,
				Harness: tc.saved,
				Host:    "b",
				Model:   "original",
			}
			change := store.EngineChanges{ClaudeSession: new("claude-session")}
			if roles.Native(tc.saved) {
				change = store.EngineChanges{NativeThread: new("native-thread")}
			}
			if err := m.writer.Commit(
				t.Context(),
				stepA,
				add,
				store.EngineSet{ID: stepA, Changes: change},
			); err != nil {
				t.Fatal(err)
			}
			err := m.Resume(t.Context(), stepA)
			if got := host.spec; got.Harness != tc.want || got.Resume != tc.thread || got.Model != "original" {
				t.Fatalf("resume launched %+v, err %v; want %s %s original", got, err, tc.want, tc.thread)
			}
		})
	}
}

func TestStepRefusesCrossHarnessResume(t *testing.T) {
	t.Parallel()
	r := newStepRoleRig(t, nil)
	role := reviewerRole("First.")
	r.writeRoles(t, role)
	observer := newStepRoleObserver()
	if err := r.m.StartStep(t.Context(), r.stepOf(stepA, "", stepRoleSchema, observer)); err != nil {
		t.Fatal(err)
	}
	observer.awaitReturn(t)
	if err := r.m.Release(t.Context(), stepA); err != nil {
		t.Fatal(err)
	}
	role.Harness = roles.HarnessCodex
	r.writeRoles(t, role)
	err := r.m.Continue(t.Context(), stepA, StepPrompt{Text: "again"})
	if err == nil || !strings.Contains(err.Error(), "cannot resume claude step with codex") {
		t.Fatalf("cross-harness resume = %v, want explicit refusal", err)
	}
}
