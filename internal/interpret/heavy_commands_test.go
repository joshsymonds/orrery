package interpret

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

func TestHeavyCommandsThroughOrreryReleaseIntegrator(t *testing.T) {
	t.Parallel()
	requireHeavyCommandsText(t, "release integrator prompt", integratorRole)
}

func TestHeavyCommandsThroughOrreryTaskIntegrator(t *testing.T) {
	t.Parallel()
	requireHeavyCommandsText(t, "task integrator prompt", taskIntegratorRole)
}

func TestHeavyCommandsThroughOrreryReleaseStep(t *testing.T) {
	t.Parallel()
	step := store.EpicReleaseStep{
		Step:   "1 Push the candidate to origin's main.",
		Target: "github.com/example/widget, branch main",
		Undo:   "Push a revert of the change to main.",
	}
	prompt := releaseStepPrompt(step, "0123abcd", store.ChangeRow{ReleaseThen: "Origin main holds the change."})
	requireHeavyCommandsText(t, "release step prompt", prompt)
}
