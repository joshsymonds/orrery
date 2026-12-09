package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/roles"
)

// stepRoleCallersWaitReturn is the done return of a warden step that waits for the next check, which the warden tests queue
// for the step a wake starts.
const stepRoleCallersWaitReturn = `{"status":"done","choice":"wait","reason":"memory is settling","nextCheckSeconds":60}`

// stepRoleCallersWardenAgent wakes a warden over a role file of rs, and returns the agent of the one step it starts.
// The step is queued to end done, so the wake returns once that step has ended.
func stepRoleCallersWardenAgent(t *testing.T, rs ...roles.Role) string {
	t.Helper()
	w, f := newWardenTest(t)
	w.cfg.Getenv = wardenTestRoleGetenv(t, rs...)
	f.steps.queue(wardenDoneRow(stepRoleCallersWaitReturn))
	w.Wake(t.Context(), wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
	w.drives.Wait()
	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	return started[0].Agent
}

// TestStepRoleGathererStartsUnderItsRoleName checks the evidence gatherer's step starts under the evidence role's name
// when the role file has that role's table, and not under the planner's, which the file also holds.
func TestStepRoleGathererStartsUnderItsRoleName(t *testing.T) {
	t.Parallel()
	start := gathererTestStarted(t, []roles.Role{gathererTestRole("evidence"), gathererTestRole("planner")})
	if start.Agent != "evidence" {
		t.Fatalf("gatherer step agent = %q, want the evidence role's name evidence", start.Agent)
	}
}

// TestStepRoleGathererFallsBackToPlannerOnlyWhenTableAbsent checks the gatherer's step runs under the planner role
// only when the role file has no evidence table, and under the evidence role when it has one.
func TestStepRoleGathererFallsBackToPlannerOnlyWhenTableAbsent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		rs   []roles.Role
		want string
	}{
		{
			name: "table absent",
			rs:   []roles.Role{gathererTestRole("planner")},
			want: "planner",
		},
		{
			name: "table present",
			rs:   []roles.Role{gathererTestRole("evidence"), gathererTestRole("planner")},
			want: "evidence",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := gathererTestStarted(t, tt.rs).Agent; got != tt.want {
				t.Fatalf("gatherer step agent = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestStepRoleWardenStartsUnderItsRoleName checks the warden's step starts under the warden role's name when the role
// file has that role's table, and not under the planner's, which the file also holds.
func TestStepRoleWardenStartsUnderItsRoleName(t *testing.T) {
	t.Parallel()
	if got := stepRoleCallersWardenAgent(t, wardenTestRole("warden"), wardenTestRole("planner")); got != "warden" {
		t.Fatalf("warden step agent = %q, want the warden role's name warden", got)
	}
}

// TestStepRoleWardenFallsBackToPlannerOnlyWhenTableAbsent checks the warden's step runs under the planner role only
// when the role file has no warden table, and under the warden role when it has one.
func TestStepRoleWardenFallsBackToPlannerOnlyWhenTableAbsent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		rs   []roles.Role
		want string
	}{
		{
			name: "table absent",
			rs:   []roles.Role{wardenTestRole("planner")},
			want: "planner",
		},
		{
			name: "table present",
			rs:   []roles.Role{wardenTestRole("warden"), wardenTestRole("planner")},
			want: "warden",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := stepRoleCallersWardenAgent(t, tt.rs...); got != tt.want {
				t.Fatalf("warden step agent = %q, want %q", got, tt.want)
			}
		})
	}
}
