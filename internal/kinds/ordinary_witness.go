package kinds

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

// OrdinaryWitness binds the selected test reproductions to the successful
// integration attempt. Give the independent reviewer the actual outputs. An
// exit code alone cannot establish that a particular test caught the defect,
// and a list of skipped reproductions alone gives the reviewer nothing to inspect.
func OrdinaryWitness(rows Rows) (string, error) {
	for _, run := range slices.Backward(rows.Runs) {
		if run.Kind != kindIntegrate || run.State != store.NodeEnded || run.Outcome != outcomePassed ||
			run.Revision != rows.Epic.StoredBase ||
			run.Revision == "" {
			continue
		}
		choice, _ := recordedVerifications(run.Result)
		if choice == nil {
			break
		}
		tests := choice.reproductionTests(rows.Epic.Requirements)
		if len(tests) == 0 {
			return "", fmt.Errorf("no test reproduction selected on %s for the independent reviewer", run.Revision)
		}
		var facts strings.Builder
		writeSkipped(&facts, choice)
		for _, req := range tests {
			check, _, ok := reproCheck(rows.Checks, run, req.ID)
			if !ok || !completedReproduction(check, req) {
				return "", fmt.Errorf("no completed reproduction for %s on %s", req.ID, run.Revision)
			}
			fmt.Fprintf(
				&facts,
				"Reproduction %s at %s with tests from %s on base %s (overlay %s), argv %q, exit %d, stdout %q, stderr %q\n",
				req.ID,
				check.ID,
				run.Revision,
				rows.Epic.Base,
				check.Revision,
				check.Argv,
				check.Exit,
				failtext.Tail(check.Stdout),
				failtext.Tail(check.Stderr),
			)
		}
		return facts.String(), nil
	}
	return "", errors.New("no current integration for the independent reviewer")
}

func completedReproduction(check store.NodeCheck, req store.ChangeRequirement) bool {
	return check.State == store.NodeEnded && check.NotRun == "" && !check.TimedOut && check.Revision != "" &&
		check.Stopped == "" &&
		check.Exit != store.EnvironmentExit &&
		slices.Equal(check.Argv, req.Item.Capture) &&
		check.Limit == req.Item.Limit
}

func writeSkipped(facts *strings.Builder, choice *Verification) {
	for _, g := range choice.Gates {
		if !g.Run {
			fmt.Fprintf(facts, "Skipped gate %s (%s, turn %d): %s\n", g.Gate, choice.Step, choice.Turn, g.Reason)
		}
	}
	for _, c := range choice.Reproductions {
		if !c.Run && strings.TrimSpace(c.Reason) != "" {
			fmt.Fprintf(facts, "Skipped reproduction %s: %s\n", c.Requirement, c.Reason)
		}
	}
}
