package planner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// withRoles returns environ with XDG_CONFIG_HOME naming a new config home whose role file defines each of names.
func withRoles(t *testing.T, environ []string, names ...string) []string {
	t.Helper()
	defined := make([]roles.Role, 0, len(names))
	for _, name := range names {
		defined = append(defined, roles.Role{
			Name: name, Harness: roles.HarnessClaude, Model: "sonnet", Prompt: "Judge the change.",
		})
	}
	configHome := t.TempDir()
	rolestest.Write(t, configHome, defined...)
	return append(environ, "XDG_CONFIG_HOME="+configHome)
}

// roleNamesReturn returns the refusals of a planner return of one task that names the command gate check and the judge
// judge, from the return check of an epic with that gate, resolved under environ.
func roleNamesReturn(t *testing.T, environ []string, judge string) []string {
	t.Helper()
	epic := store.EpicRow{
		ID:           "orrery-1234567/demo",
		Requirements: []store.EpicRequirement{{ID: "R1"}},
		Gates:        []store.EpicGate{commandGate("check")},
	}
	check := returnCheck(context.Background(), epic, store.Review{}, NewResolver(environ, nil), false, nil)
	return check(returnOfTasks(1, "check", judge))
}

func TestRoleNamesJudgeNamingADefinedRolePasses(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer")
	if err := NewResolver(environ, nil).Judge(store.EpicRow{}, "implementer"); err != nil {
		t.Fatalf("Judge(implementer) = %v, want nil", err)
	}
}

func TestRoleNamesReturnCheckPassesAJudgeNamingADefinedRole(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer")
	if got := roleNamesReturn(t, environ, "implementer"); got != nil {
		t.Fatalf("return check refusals = %q, want none", got)
	}
}

func TestRoleNamesJudgeNamingNoRoleIsRefusedListingTheDefinedRoles(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer", "reviewer")
	err := NewResolver(environ, nil).Judge(store.EpicRow{}, "nobody")
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(nobody) = %v, want an error wrapping roles.ErrNoRole", err)
	}
	if !strings.Contains(err.Error(), "it defines: implementer, reviewer") {
		t.Fatalf("Judge(nobody) = %q, want it to list the defined roles", err)
	}
}

func TestRoleNamesReturnCheckRefusesAJudgeNamingNoRoleListingTheDefinedRoles(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer", "reviewer")
	got := roleNamesReturn(t, environ, "nobody")
	if len(got) != 1 {
		t.Fatalf("return check refusals = %q, want one refusal for the judge", got)
	}
	const prefix = `tasks[0] "Task 0" evidence.judge: resolve judge: `
	if !strings.HasPrefix(got[0], prefix) || !strings.Contains(got[0], "it defines: implementer, reviewer") {
		t.Fatalf("return check refusal = %q, want the judge line listing the defined roles", got[0])
	}
}

func TestRoleNamesJudgeReadsNothingOnTheEpicsHost(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer")
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	resolve := NewResolver(environ, hostexec.Map{"remote": recorder})
	epic := store.EpicRow{ID: "orrery-1234567/demo", Host: "remote"}
	if err := resolve.Judge(epic, "implementer"); err != nil {
		t.Fatalf("Judge(implementer) = %v, want nil", err)
	}
	if err := resolve.Judge(epic, "nobody"); !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(nobody) = %v, want an error wrapping roles.ErrNoRole", err)
	}
	if calls := recorder.Calls(); len(calls) != 0 {
		t.Fatalf("Judge made host calls %+v, want none", calls)
	}
}
