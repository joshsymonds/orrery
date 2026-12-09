package releasestep

import (
	"io"
	"testing"
)

// TestReleaseStepLostAtRestartReruns: a command step whose check was lost at a restart runs its check again, as a fresh
// `orrery release-step` at the same candidate. Once a build that holds the candidate runs, that check exits 0, so the
// step says the postcondition held and its run does not run again.
func TestReleaseStepLostAtRestartReruns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	scriptCommands(t, w.machine, func(stdout, _ io.Writer) error {
		_, _ = io.WriteString(stdout, "both units run the candidate\n")
		return nil
	}, func(_, _ io.Writer) error {
		t.Error("run ran on a rerun whose check passed")
		return errFake
	})
	res := w.runStep(KindCommand, commandParams(), w.base)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "both units run the candidate", "the postcondition held, so run was not run")
	wantRuns(t, w, []string{checkCmd, w.base})
}
