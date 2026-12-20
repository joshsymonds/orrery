package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// requireHeavyCommandsText fails t for each phrase text lacks of what a text says of a heavy command: its form, that
// the command waits for a machine with room, that it prints the output and that it exits with the command's exit. It
// also fails t for each phrase the text still says of the remote machine and the machine's wrapper, which the texts
// named before the verb.
func requireHeavyCommandsText(t *testing.T, name, text string) {
	t.Helper()
	for _, phrase := range []string{
		"orrery command run --limit S -- COMMAND ARGS...",
		"waits for a machine with room",
		"prints the command's output",
		"exits with the command's exit",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("%s does not contain %q", name, phrase)
		}
	}
	for _, phrase := range []string{"remote machine", "machine's wrapper"} {
		if strings.Contains(text, phrase) {
			t.Errorf("%s still contains %q", name, phrase)
		}
	}
}

func TestHeavyCommandsThroughOrreryBrief(t *testing.T) {
	t.Parallel()
	brief := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
	requireHeavyCommandsText(t, "implementer brief", brief)
}

func TestHeavyCommandsThroughOrreryDesignJudge(t *testing.T) {
	t.Parallel()
	prompt := DesignJudgePrompt(briefEpic(), briefTask())
	requireHeavyCommandsText(t, "design judge prompt", prompt)
}

func TestHeavyCommandsThroughOrreryVerifier(t *testing.T) {
	t.Parallel()
	task := verifierTask()
	subject := Subject{Epic: verifierEpic(), Task: &task, Base: "base111", Revision: "rev222"}
	start := VerifierStart(subject, verifierFinding(), nil, verifyStepID, verifyAgent)
	if !start.ReadOnly || start.Scratch {
		t.Fatal("expected a read-only finding verifier")
	}
	requireHeavyCommandsText(t, "verifier prompt", start.Prompt)
	for _, want := range []string{
		"Inspect existing results before diagnosing or rerunning", "reviewer's key lines and tails",
		"your own command", "command_result", "absolute byte offset", "first retained page",
	} {
		if !strings.Contains(VerifierCommon, want) {
			t.Errorf("shared verifier guidance lacks %q", want)
		}
	}
	if strings.Contains(start.Prompt, "command_start") {
		t.Error("read-only verifier cannot start asynchronous commands")
	}
}
