package enginehost

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepRoleRefusedDefined is the list of the roles the step tests' role file defines, as the refusal's error names them.
const stepRoleRefusedDefined = "implementer, reviewer"

// TestStepRoleRefusedUndefinedRoleStoresNothing starts a step whose agent the role file does not define, with the
// step's ops in the call. The start is refused with an error wrapping roles.ErrNoRole that names the role file and
// lists the roles it defines, and neither the step's row nor its session row is written.
func TestStepRoleRefusedUndefinedRoleStoresNothing(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	dir := t.TempDir()
	const agent = "nobody"
	err := f.manager.StartStep(t.Context(), StepSession{Files: hostexec.NewLocal(),
		ID: stepA, Dir: dir, Prompt: "hi", Agent: agent, Schema: stepSchema,
		Ops: []store.EngineOp{store.StepAdd{ID: stepA, Agent: agent, Prompt: "hi", Schema: stepSchema}},
	})
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("StartStep error = %v, want it to match %v", err, roles.ErrNoRole)
	}
	file := filepath.Join(stepConfigHome(f.home), "orrery", "role-definitions.toml")
	for _, place := range []string{agent, file, stepRoleRefusedDefined} {
		if !strings.Contains(err.Error(), place) {
			t.Errorf("StartStep error = %v, want it to name %s", err, place)
		}
	}
	rows, rowsErr := f.manager.store.EngineSessions(t.Context())
	if rowsErr != nil {
		t.Fatalf("EngineSessions: %v", rowsErr)
	}
	if len(rows) != 0 {
		t.Errorf("engine rows = %+v, want none after a refused start", rows)
	}
	if _, stepErr := f.manager.store.Step(t.Context(), stepA); !errors.Is(stepErr, store.ErrNoStep) {
		t.Errorf("step row of %s: err = %v, want it to match %v", stepA, stepErr, store.ErrNoStep)
	}
}

// TestStepRoleRefusedStartOverServiceIsInvalidArgument calls the Steps service's StartStep for a step whose agent the
// role file does not define. The call answers InvalidArgument, and its message names the roles the file defines.
func TestStepRoleRefusedStartOverServiceIsInvalidArgument(t *testing.T) {
	t.Parallel()
	f := newRefusalFixture(t)
	// The call's caller must name a sessions row, or the start is refused as having no caller.
	const caller = "session-7"
	if err := f.writer.Commit(t.Context(), caller, store.EngineAdd{
		ID: caller, Dir: t.TempDir(), State: "working", Kind: store.KindEngine,
	}); err != nil {
		t.Fatalf("record caller %s: %v", caller, err)
	}
	service := &stepService{steps: f.steps}
	req := connect.NewRequest(&v1.StartStepRequest{
		Agent: "nobody", Prompt: "check", Schema: stepRoleSchema, Workspace: stepGitTestRepo(t), Revision: "HEAD",
		ReadOnly: true,
	})
	req.Header().Set(protocol.HeaderSession, caller)

	_, err := service.StartStep(t.Context(), req)
	if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
		t.Fatalf("StartStep code = %v, want %v (error %v)", got, connect.CodeInvalidArgument, err)
	}
	if !strings.Contains(err.Error(), stepRoleRefusedDefined) {
		t.Errorf("StartStep error = %v, want it to list the roles %s", err, stepRoleRefusedDefined)
	}
}

// TestStepRoleRefusedRespawnOfRemovedRoleFailsStep releases a step whose role the file defines, removes that role from
// the file, and continues the step. The respawn is refused with an error wrapping roles.ErrNoRole, and the step's row
// is recorded failed with that error as its reason, so no second claude starts. The turn end is awaited on the step's
// own signal.
func TestStepRoleRefusedRespawnOfRemovedRoleFailsStep(t *testing.T) {
	t.Parallel()
	m, path := newStepManager(t, fakeClaudePath(t), &fakeSink{})
	obs := newStepRoleObserver()
	step := testStep(stepA, t.TempDir())
	step.Observer = obs
	if err := m.StartStep(t.Context(), step); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	obs.awaitReturn(t)
	if err := m.Release(t.Context(), stepA); err != nil {
		t.Fatalf("Release: %v", err)
	}

	home, _ := environValue(m.environ, "HOME")
	rolestest.Write(t, stepConfigHome(home), roles.Role{Name: "implementer", Harness: roles.HarnessClaude})

	err := m.Continue(t.Context(), stepA, StepPrompt{Text: "again"})
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Continue with the role removed: err = %v, want it to match %v", err, roles.ErrNoRole)
	}
	history := historyOf(t, path, stepA)
	if got := lastState(t, history); got != stateFailed {
		t.Fatalf("state after the refused respawn = %q, want %q", got, stateFailed)
	}
	if !strings.Contains(history.Reason, "reviewer") {
		t.Errorf("reason of the failed step = %q, want it to name the removed role reviewer", history.Reason)
	}
	if n := countRows(t, path, "sessions"); n != 1 {
		t.Errorf("session rows = %d, want the step's one row", n)
	}
}
