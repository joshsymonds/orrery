package interpret

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepRoleReleaseGetenv returns a getenv whose role file, role-definitions.toml, defines the roles in defined. Its
// roles.toml names legacy for each release role, so a step that still read roles.toml would start under legacy and not
// under its role's name.
func stepRoleReleaseGetenv(t *testing.T, defined ...roles.Role) func(string) string {
	t.Helper()
	config := t.TempDir()
	rolestest.Write(t, config, defined...)
	legacy := fmt.Sprintf("%s = %q\n%s = %q\n%s = %q\n",
		roleRelease, "legacy", roleJudge, "legacy", roleIntegrator, "legacy")
	if err := os.WriteFile(filepath.Join(config, "orrery", "roles.toml"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy role file: %v", err)
	}
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
}

// stepRoleRole returns the role named name, which the role file defines with the claude harness.
func stepRoleRole(name string) roles.Role {
	return roles.Role{Name: name, Harness: roles.HarnessClaude}
}

// TestStepRoleReleaseStepStartsUnderItsRole: the first release step starts under the name of the release role the role
// file defines, not under the agent roles.toml names for it.
func TestStepRoleReleaseStepStartsUnderItsRole(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	w.runner.getenv = stepRoleReleaseGetenv(t, stepRoleRole(roleRelease))
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()

	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("step starts = %+v, want the first release step started", w.fakes.steps.calls)
	}
	if got := w.fakes.steps.calls[0].Agent; got != roleRelease {
		t.Errorf("release step agent = %q, want the release role %q", got, roleRelease)
	}
}

// TestStepRoleReleaseJudgeStartsUnderItsRole: the release judge starts under the name of the judge role the role file
// defines, not under the agent roles.toml names for it.
func TestStepRoleReleaseJudgeStartsUnderItsRole(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	w.runner.getenv = stepRoleReleaseGetenv(t, stepRoleRole(roleRelease), stepRoleRole(roleJudge))
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()
	w.finishStep(1, "tagged main")
	w.pass()

	if len(w.fakes.steps.calls) != 2 {
		t.Fatalf("step starts = %+v, want the judge started after the step", w.fakes.steps.calls)
	}
	if got := w.fakes.steps.calls[1]; got.ID != w.judgeID() || got.Agent != roleJudge {
		t.Errorf("judge start = %+v, want id %s under the judge role %q", got, w.judgeID(), roleJudge)
	}
}

// TestStepRoleReleaseIntegratorStartsUnderItsRole: the release integrator starts under the integrator role's name when
// the role file defines an integrator table, even though it also defines the release role.
func TestStepRoleReleaseIntegratorStartsUnderItsRole(t *testing.T) {
	t.Parallel()
	w := newConflictWorld(t)
	w.runner.getenv = stepRoleReleaseGetenv(t, stepRoleRole(roleRelease), stepRoleRole(roleIntegrator))
	w.pass()

	if got := w.started(w.integratorID()).Agent; got != roleIntegrator {
		t.Errorf("release integrator agent = %q, want the integrator role %q", got, roleIntegrator)
	}
}

// TestStepRoleReleaseIntegratorFallsBackToReleaseOnlyWithoutItsTable: the release integrator starts under the release
// role's name when the role file has no integrator table, and under no other name.
func TestStepRoleReleaseIntegratorFallsBackToReleaseOnlyWithoutItsTable(t *testing.T) {
	t.Parallel()
	w := newConflictWorld(t)
	w.runner.getenv = stepRoleReleaseGetenv(t, stepRoleRole(roleRelease))
	w.pass()

	if got := w.started(w.integratorID()).Agent; got != roleRelease {
		t.Errorf("release integrator agent = %q, want the release role %q it falls back to", got, roleRelease)
	}
}

// stepRoleRoundWorld returns a round world whose batch is claimed, as newRoundWorld's is, with its role file read through
// getenv.
func stepRoleRoundWorld(t *testing.T, getenv func(string) string) roundWorld {
	t.Helper()
	w := newIntegrateWorld(t)
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	w.runner.getenv = getenv
	first := w.commit(w.base, "b.go", "one\n")
	second := w.commit(w.base, "b.go", "two\n")
	w.pass()
	w.planTurn()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()
	return roundWorld{integrateWorld: w, second: second}
}

// TestStepRoleReleaseTaskIntegratorStartsUnderItsRole: the task integrator starts under the integrator role's name when
// the role file defines an integrator table, even though it also defines the release role.
func TestStepRoleReleaseTaskIntegratorStartsUnderItsRole(t *testing.T) {
	t.Parallel()
	w := stepRoleRoundWorld(t, stepRoleReleaseGetenv(t, stepRoleRole(roleRelease), stepRoleRole(roleIntegrator)))

	if got := w.roundStart(1).Agent; got != roleIntegrator {
		t.Errorf("task integrator agent = %q, want the integrator role %q", got, roleIntegrator)
	}
}

// TestStepRoleReleaseTaskIntegratorFallsBackToReleaseOnlyWithoutItsTable: the task integrator starts under the release
// role's name when the role file has no integrator table, and under no other name.
func TestStepRoleReleaseTaskIntegratorFallsBackToReleaseOnlyWithoutItsTable(t *testing.T) {
	t.Parallel()
	w := stepRoleRoundWorld(t, stepRoleReleaseGetenv(t, stepRoleRole(roleRelease)))

	if got := w.roundStart(1).Agent; got != roleRelease {
		t.Errorf("task integrator agent = %q, want the release role %q it falls back to", got, roleRelease)
	}
}
