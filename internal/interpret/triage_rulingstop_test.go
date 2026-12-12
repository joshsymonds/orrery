package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestRulingStopTriagePromptSaysStoppedByARuling: the prompt of a check a ruling stopped says so with the ruling's
// reason and the check's output, and never that the check ran past its limit. The check also timed out, so the ruling
// is what the prompt must name.
func TestRulingStopTriagePromptSaysStoppedByARuling(t *testing.T) {
	t.Parallel()
	facts := triageFacts{
		nodeKind: kindGate, gate: "check", path: "lint", host: "vermissian", base: "base-1",
		check: store.NodeCheck{
			ID: "c1", Revision: "rev-1", Argv: []string{"just", "check"}, Limit: 1800, Exit: -1, TimedOut: true,
			Stopped:  "a hang the owner ruled broken",
			Stderr:   "internal/a/x_test.go:9: hang\n",
			KeyLines: []string{"--- FAIL: TestHang (300.00s)"},
		},
	}
	prompt := triagePrompt(facts)
	for _, want := range []string{
		"The gate check of gate run lint, at commit rev-1.\n",
		"Stopped by a ruling: a hang the owner ruled broken.\n",
		"### stderr\n```\ninternal/a/x_test.go:9: hang\n```\n",
		"```\n--- FAIL: TestHang (300.00s)\n```\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "ran past its limit") {
		t.Errorf("prompt of a check a ruling stopped says it ran past its limit:\n%s", prompt)
	}
}
