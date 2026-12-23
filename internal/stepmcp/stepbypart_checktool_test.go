package stepmcp

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkSteps is the daemon's steps for the check tool. Its Status answers row. Every other command is the embedded
// Steps', which the tool never reaches.
type checkSteps struct {
	*enginehost.Steps
	row store.StepRow
}

// Status answers the fake's row whatever the id.
func (f checkSteps) Status(context.Context, string) (store.StepRow, error) {
	return f.row, nil
}

// expectCheckText fails t unless outcome is a result, not a tool error, whose text is want.
func expectCheckText(t *testing.T, args string, outcome toolOutcome, want string) {
	t.Helper()
	if outcome.isError {
		t.Fatalf("step_check %s reported an error: %s", args, outcome.text)
	}
	if outcome.text != want {
		t.Fatalf("step_check %s = %q, want %q", args, outcome.text, want)
	}
}

// TestStepByPartCheckTool checks step_check over MCP against a daemon whose step failed its schema check in two rounds
// and passed its head check. The first line names the check, its round and whether it passed, and the detail follows when
// there is one. An unknown check and a call without check are tool errors.
func TestStepByPartCheckTool(t *testing.T) {
	row := store.StepRow{
		ID:     "s1",
		Agent:  "reviewer",
		Status: "fail",
		End:    "checks_failed",
		Checks: []store.StepCheck{
			{Round: 1, Name: "schema", OK: false, Detail: "round one detail"},
			{Round: 2, Name: "schema", OK: false, Detail: "round two detail"},
			{Round: 2, Name: "head", OK: true},
		},
	}
	p := newPeer(t, startDaemon(t, checkSteps{Steps: &enginehost.Steps{}, row: row}))

	for _, tc := range []struct{ name, args, want string }{
		{
			name: "round defaults to the last round",
			args: `{"id":"s1","check":"schema"}`,
			want: "schema round 2: failed\nround two detail",
		},
		{
			name: "an earlier round is read when named",
			args: `{"id":"s1","check":"schema","round":1}`,
			want: "schema round 1: failed\nround one detail",
		},
		{
			name: "a check with no detail is one line",
			args: `{"id":"s1","check":"head"}`,
			want: "head round 2: passed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expectCheckText(t, tc.args, p.tool("step_check", tc.args), tc.want)
		})
	}

	t.Run("an unknown check is a tool error naming the checks", func(t *testing.T) {
		args := `{"id":"s1","check":"nope"}`
		outcome := p.tool("step_check", args)
		if !outcome.isError {
			t.Fatalf("step_check %s = %q, want a tool error", args, outcome.text)
		}
		if !strings.Contains(outcome.text, "its checks are schema, head") {
			t.Fatalf("step_check %s error = %q, want it to name the checks schema and head", args, outcome.text)
		}
	})

	t.Run("a call without check is refused", func(t *testing.T) {
		args := `{"id":"s1"}`
		outcome := p.tool("step_check", args)
		if !outcome.isError {
			t.Fatalf("step_check %s = %q, want a tool error", args, outcome.text)
		}
		if !strings.Contains(outcome.text, "check is required") {
			t.Fatalf("step_check %s error = %q, want it to contain %q", args, outcome.text, "check is required")
		}
	})
}
