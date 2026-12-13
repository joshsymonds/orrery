package enginehost

import (
	"strings"
	"testing"
)

// TestRulingToolsWardenPromptNamesTheQueryTools checks that the prompt WardenPrompt builds gives the owner's words, says
// the seven query tools read the rest of the prompt's slice, names each tool with the list it reads the rest of, and
// says that a class's instance has no readings. The prompt's lines are joined before the check, so a phrase the role
// text wraps across lines is matched whole.
func TestRulingToolsWardenPromptNamesTheQueryTools(t *testing.T) {
	t.Parallel()
	prompt := strings.Join(strings.Fields(WardenPrompt(wardenTestInput(""))), " ")
	parts := []string{
		"give it some sensible default data, but give it a way to query for both the box performance currently, " +
			"historically, and performance metrics for that command.",
		"So this prompt carries a small default slice of the board and the runs, enough to judge it, and seven query " +
			"tools read the rest.",
		"as the MCP tool of its name, or as orrery tool NAME with its JSON arguments on stdin.",
		"machine_now {\"machine\":...}",
		"It reads the rest of a run's processes beyond the five the prompt shows.",
		"machine_history {\"machine\":...,\"minutes\":...}",
		"at most 60 rows of low, mean and high busy CPUs, memory and gate CPU over a window of the 14 days kept.",
		"command_metrics with {\"grant\":<grant>}",
		"every ruling on a grant beyond the five shown.",
		"failure_list with {\"kind\":\"hang\",\"open\":true}",
		"failure_get with {\"item\":<n>}",
		"the known hangs beyond those the prompt lists.",
		"warden_board {}", "run_estimates", "signals", "fromMs/toMs", "authenticated destination readings",
		"machine_history gives only its runs' loads at start and end.",
		"2026-12-12", "The work should always go to warden", "Keeping prompts and context sizes small",
		"The slice is meant to be enough to judge the board.",
	}
	for _, part := range parts {
		if !strings.Contains(prompt, part) {
			t.Errorf("warden prompt does not contain %q", part)
		}
	}
}
