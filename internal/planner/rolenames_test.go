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

// withRoles defines the feature writer and each named judge in a fresh role file under XDG_CONFIG_HOME.
func withRoles(t *testing.T, environ []string, names ...string) []string {
	t.Helper()
	defined := make([]roles.Role, 1, len(names)+1)
	defined[0] = roles.Role{
		Name: "feature", Harness: roles.HarnessClaude, Model: "sonnet", WriterGuide: "Implement one coherent feature.",
	}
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
	epic := store.ChangeRow{
		ID:           "orrery-1234567/demo",
		Requirements: []store.ChangeRequirement{{ID: "R1"}},
		Gates:        []store.EpicGate{commandGate()},
	}
	check := returnCheck(context.Background(), epic, store.Review{}, NewResolver(environ, nil), false, nil)
	return check(t.Context(), returnOfTasks(1, "check", judge))
}

func TestRoleNamesJudgeNamingADefinedRolePasses(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer")
	if err := NewResolver(environ, nil).Judge(t.Context(), store.ChangeRow{}, "implementer"); err != nil {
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

func TestRoleNamesReturnCheckResolvesWriterAndJudgeOfSplitDescendants(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{
		ID:           "orrery-1234567/demo",
		Requirements: []store.ChangeRequirement{{ID: "R1"}, {ID: "R2"}},
		Gates:        []store.EpicGate{commandGate()},
	}
	resolve := NewResolver(withRoles(t, nil, "reviewer"), nil)
	check := returnCheck(t.Context(), epic, store.Review{}, resolve, false, nil)
	parts := []map[string]any{splitPart("One", "internal/one.go"), splitPart("Two", "internal/two.go")}
	for _, part := range parts {
		item := splitEvidence("the change works")
		item.Judge = "reviewer"
		part["evidence"] = item
		part["additional_evidence"] = []any{}
		part["writer"] = "feature"
		part["writer_reason"] = "Implement one independent part."
	}
	if got := check(t.Context(), actionPlan(store.ActionSplit, splitArgs(t, 1, parts))); got != nil {
		t.Fatalf("refusals of split with eligible writers = %q, want none", got)
	}
	parts[1]["writer"] = "reviewer"
	got := check(t.Context(), actionPlan(store.ActionSplit, splitArgs(t, 1, parts)))
	if len(got) != 1 || !strings.Contains(got[0], "reviewer") || !strings.Contains(got[0], "writer") {
		t.Fatalf("refusals of split with reviewer as writer = %q, want one naming the ineligible writer", got)
	}
}

func TestRoleNamesJudgeNamingNoRoleIsRefusedListingTheDefinedRoles(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer", "reviewer")
	err := NewResolver(environ, nil).Judge(t.Context(), store.ChangeRow{}, "nobody")
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(nobody) = %v, want an error wrapping roles.ErrNoRole", err)
	}
	if !strings.Contains(err.Error(), "it defines: feature, implementer, reviewer") {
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
	if !strings.HasPrefix(got[0], prefix) || !strings.Contains(got[0], "it defines: feature, implementer, reviewer") {
		t.Fatalf("return check refusal = %q, want the judge line listing the defined roles", got[0])
	}
}

func TestRoleNamesJudgeReadsNothingOnTheEpicsHost(t *testing.T) {
	t.Parallel()
	environ := withRoles(t, nil, "implementer")
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	resolve := NewResolver(environ, hostexec.Map{"remote": recorder})
	epic := store.ChangeRow{ID: "orrery-1234567/demo", Host: "remote"}
	if err := resolve.Judge(t.Context(), epic, "implementer"); err != nil {
		t.Fatalf("Judge(implementer) = %v, want nil", err)
	}
	if err := resolve.Judge(t.Context(), epic, "nobody"); !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(nobody) = %v, want an error wrapping roles.ErrNoRole", err)
	}
	if calls := recorder.Calls(); len(calls) != 0 {
		t.Fatalf("Judge made host calls %+v, want none", calls)
	}
}
