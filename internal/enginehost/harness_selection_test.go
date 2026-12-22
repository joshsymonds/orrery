package enginehost

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// selectionHost records the actual launch at the host boundary, before any binary starts.
type selectionHost struct {
	holderhost.Host
	spec holderhost.Spec
}

func (h *selectionHost) Launch(_ context.Context, spec holderhost.Spec) (*session.Attached, error) {
	h.spec = spec
	return nil, errors.New("end of launch probe")
}

func TestDirectorHarnessSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, role, harness, model, wantHarness, wantModel string
	}{
		{"Google override", "codex", "antigravity", "gemini-4-neon-high", "antigravity", "gemini-4-neon-high"},
		{"Muse override", "claude", "muse", "muse-ember-1.1", "muse", "muse-ember-1.1"},
		{"native override", "claude", "codex", "gpt-6.3-astra", "codex", "gpt-6.3-astra"},
		{"native default", "claude", "codex", "", "codex", ""},
		{"Director decides", "codex", "", "", "codex", "role-model"},
		{"reverse override", "codex", "claude", "", "claude", ""},
		{"model alone", "claude", "", "other", "claude", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			rolestest.Write(t, home, roles.Role{
				Name: directorRole, Harness: tc.role, Model: "role-model", Prompt: "owner instructions", Effort: "high",
			})
			host := &selectionHost{}
			m := newDirectorManager(
				t,
				directorEnviron(t, home),
				newDirectorSink(),
				"a",
				map[string]holderhost.Host{"b": host},
			)
			id, err := m.Start(t.Context(), StartRequest{
				Dir: t.TempDir(), Prompt: "start", Host: "b", Model: tc.model, Harness: tc.harness,
			})
			if err != nil || id == "" {
				t.Fatalf("Start = %q, %v", id, err)
			}
			if got := host.spec; got.Harness != tc.wantHarness || got.Model != tc.wantModel ||
				got.AppendSystemPrompt != "owner instructions "+activityHint+" "+commandHint {
				t.Errorf("launch %+v, want %s / %q with Director instructions", got, tc.wantHarness, tc.wantModel)
			}
			row, err := m.engineRow(t.Context(), id)
			if err != nil || row.Harness != tc.wantHarness || row.Model != tc.wantModel {
				t.Errorf(
					"stored harness %q model %q err %v, want %s / %q",
					row.Harness,
					row.Model,
					err,
					tc.wantHarness,
					tc.wantModel,
				)
			}
		})
	}
}

func TestDirectorUnknownHarnessRefusedBeforeStart(t *testing.T) {
	t.Parallel()
	if err := checkStart(
		StartRequest{Dir: "/", Prompt: "start", Harness: "other"},
	); !errors.Is(
		err,
		roles.ErrBadHarness,
	) {
		t.Fatalf("unknown harness: got %v, want ErrBadHarness", err)
	}
}

func TestCodexStepUsesNativeResultContract(t *testing.T) {
	t.Parallel()
	observer := newStepRoleObserver()
	live := &liveSession{step: true, agent: "writer", schema: true, observer: observer,
		sess: &session.Attached{Harness: roles.HarnessCodex}}
	observe(live, session.Started{SessionID: "thread"}, false, nil)
	if len(observer.exits) != 0 {
		t.Fatalf("native step refused: %s", <-observer.exits)
	}
}

func TestCodexReadoptKeepsOriginalSelection(t *testing.T) {
	t.Parallel()
	m := newDirectorManager(t, directorEnviron(t, t.TempDir()), newDirectorSink(), "", nil)
	row := store.EngineRow{ID: "original", Harness: roles.HarnessCodex, Model: "gpt-6.3-astra", Effort: "high"}
	sp, err := m.readoptSpec(t.Context(), row)
	if err != nil || sp.harness != row.Harness || sp.model != row.Model || sp.effort != row.Effort {
		t.Fatalf("readopt = %+v, %v; want saved Codex selection", sp, err)
	}
}
