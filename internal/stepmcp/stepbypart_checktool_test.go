package stepmcp

import (
	"context"
	"fmt"
	"slices"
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

// logLine returns line i of a log whose lines start with prefix. Each 10th line also says FAIL.
func logLine(prefix string, i int) string {
	line := fmt.Sprintf("%s %03d", prefix, i)
	if i%10 == 0 {
		line += " FAIL"
	}
	return line
}

// numberedLines returns the lines from through to of a log that logLine numbers with prefix.
func numberedLines(prefix string, from, to int) []string {
	var lines []string
	for i := from; i <= to; i++ {
		lines = append(lines, logLine(prefix, i))
	}
	return lines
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
// and its head check once. Round 1 stored five lines, round 2 a hundred, under a line naming each stream. The header
// names the round and whether it passed, the detail follows, and the slice is the last lines of the stored output,
// bounded by lines and before, filtered by match. A check with no output shows the two stream names alone. An unknown check and a call without
// check are tool errors.
func TestStepByPartCheckTool(t *testing.T) {
	row := store.StepRow{
		ID:     "s1",
		Agent:  "reviewer",
		Status: "fail",
		End:    "checks_failed",
		Checks: []store.StepCheck{
			{
				Round: 1, Name: "schema", OK: false, Detail: "round one detail",
				Stderr: strings.Join(numberedLines("round one", 1, 5), "\n") + "\n",
			},
			{
				Round: 2, Name: "schema", OK: false, Detail: "round two detail",
				Stderr: strings.Join(numberedLines("line", 1, 100), "\n") + "\n",
			},
			{Round: 2, Name: "head", OK: false, Detail: "HEAD is elsewhere"},
			{
				Round: 2, Name: "owned", OK: false, Detail: "2 paths",
				Stdout: "owned: 2 paths\n", Stderr: "owned: exit 1\n",
			},
		},
	}
	p := newPeer(t, startDaemon(t, checkSteps{Steps: &enginehost.Steps{}, row: row}))
	roundTwo := []string{"schema round 2: failed", "round two detail"}

	t.Run("header, detail and last 40 lines of the stored output", func(t *testing.T) {
		args := `{"id":"s1","check":"schema"}`
		want := strings.Join(slices.Concat(
			roundTwo,
			[]string{"[output lines 63-102 of 102]"},
			numberedLines("line", 61, 100),
			[]string{"[earlier lines: continue with before 63]"},
		), "\n")
		expectCheckText(t, args, p.tool("step_check", args), want)
	})

	t.Run("lines and before page backward to the first line", func(t *testing.T) {
		for _, tc := range []struct {
			args string
			want []string
		}{
			{
				args: `{"id":"s1","check":"schema","lines":10}`,
				want: slices.Concat(
					roundTwo,
					[]string{"[output lines 93-102 of 102]"},
					numberedLines("line", 91, 100),
					[]string{"[earlier lines: continue with before 93]"},
				),
			},
			{
				args: `{"id":"s1","check":"schema","lines":10,"before":93}`,
				want: slices.Concat(
					roundTwo,
					[]string{"[output lines 83-92 of 102]"},
					numberedLines("line", 81, 90),
					[]string{"[earlier lines: continue with before 83]"},
				),
			},
			{
				args: `{"id":"s1","check":"schema","lines":10,"before":13}`,
				want: slices.Concat(
					roundTwo,
					[]string{"[output lines 3-12 of 102]"},
					numberedLines("line", 1, 10),
					[]string{"[earlier lines: continue with before 3]"},
				),
			},
			{
				args: `{"id":"s1","check":"schema","lines":10,"before":1}`,
				want: slices.Concat(roundTwo, []string{"[no output lines]"}),
			},
		} {
			expectCheckText(t, tc.args, p.tool("step_check", tc.args), strings.Join(tc.want, "\n"))
		}
	})

	t.Run("match keeps only matching lines", func(t *testing.T) {
		args := `{"id":"s1","check":"schema","match":"FAIL"}`
		var failing []string
		for i := 10; i <= 100; i += 10 {
			failing = append(failing, fmt.Sprintf("line %03d FAIL", i))
		}
		want := strings.Join(slices.Concat(
			roundTwo,
			[]string{"[output lines 1-10 of 10]"},
			failing,
		), "\n")
		expectCheckText(t, args, p.tool("step_check", args), want)
	})

	t.Run("a match no line holds reads as no output lines match", func(t *testing.T) {
		args := `{"id":"s1","check":"schema","match":"NOPE"}`
		want := strings.Join(append(slices.Clone(roundTwo), `[no output lines match "NOPE"]`), "\n")
		expectCheckText(t, args, p.tool("step_check", args), want)
	})

	t.Run("round defaults to the last round, and an earlier round is read when named", func(t *testing.T) {
		defaulted := `{"id":"s1","check":"schema","lines":1}`
		wantDefault := strings.Join(slices.Concat(
			roundTwo,
			[]string{"[output lines 102-102 of 102]"},
			numberedLines("line", 100, 100),
			[]string{"[earlier lines: continue with before 102]"},
		), "\n")
		expectCheckText(t, defaulted, p.tool("step_check", defaulted), wantDefault)

		named := `{"id":"s1","check":"schema","round":1}`
		wantNamed := strings.Join(slices.Concat(
			[]string{"schema round 1: failed", "round one detail"},
			[]string{"[output lines 1-7 of 7]", "== stdout ==", "== stderr =="},
			numberedLines("round one", 1, 5),
		), "\n")
		expectCheckText(t, named, p.tool("step_check", named), wantNamed)
	})

	t.Run("both streams are read under their names", func(t *testing.T) {
		args := `{"id":"s1","check":"owned"}`
		want := strings.Join([]string{
			"owned round 2: failed",
			"2 paths",
			"[output lines 1-4 of 4]",
			"== stdout ==",
			"owned: 2 paths",
			"== stderr ==",
			"owned: exit 1",
		}, "\n")
		expectCheckText(t, args, p.tool("step_check", args), want)
	})

	t.Run("a check with no output shows its detail and the stream names", func(t *testing.T) {
		args := `{"id":"s1","check":"head"}`
		want := strings.Join([]string{
			"head round 2: failed",
			"HEAD is elsewhere",
			"[output lines 1-2 of 2]",
			"== stdout ==",
			"== stderr ==",
		}, "\n")
		expectCheckText(t, args, p.tool("step_check", args), want)
	})

	t.Run("an unknown check is a tool error naming the checks", func(t *testing.T) {
		args := `{"id":"s1","check":"nope"}`
		outcome := p.tool("step_check", args)
		if !outcome.isError {
			t.Fatalf("step_check %s = %q, want a tool error", args, outcome.text)
		}
		if !strings.Contains(outcome.text, "its checks are schema, head, owned") {
			t.Fatalf("step_check %s error = %q, want it to name the checks schema, head and owned", args, outcome.text)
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
