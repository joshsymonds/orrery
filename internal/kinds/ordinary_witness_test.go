package kinds

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestOrdinaryWitness(t *testing.T) {
	t.Parallel()
	run := batchNode(
		testRev,
		verifiedOne(Verification{Reproductions: []ReproductionChoice{{Requirement: "R3", Reason: "unchanged test"}}}),
		true,
	).Run
	run.State, run.Outcome = store.NodeEnded, outcomePassed
	epic := reproEpic()
	epic.StoredBase = testRev
	check := failedCheck("repro R1")
	check.Revision = "overlay"
	check.Argv = epic.Requirements[0].Item.Capture
	check.Limit = epic.Requirements[0].Item.Limit
	check.Stdout = "expected red"
	rows := Rows{Epic: epic, Runs: []store.NodeRun{run}, Checks: []store.NodeCheck{check}}
	facts, err := OrdinaryWitness(rows)
	if err != nil || !strings.Contains(facts, "expected red") || !strings.Contains(facts, "overlay") ||
		!strings.Contains(facts, "unchanged test") {
		t.Fatalf("missing evidence %q %v", facts, err)
	}
	for label, edit := range map[string]func(*store.NodeCheck){
		"missing":         func(c *store.NodeCheck) { c.ID = "other" },
		"incomplete":      func(c *store.NodeCheck) { c.State = store.NodeRunning },
		"interrupted":     func(c *store.NodeCheck) { c.NotRun = store.LostAtRestart },
		"changed command": func(c *store.NodeCheck) { c.Argv = []string{"another"} },
		"timeout":         func(c *store.NodeCheck) { c.TimedOut = true },
		"environment":     func(c *store.NodeCheck) { c.Exit = store.EnvironmentExit },
	} {
		rows.Checks[0] = check
		edit(&rows.Checks[0])
		if _, failure := OrdinaryWitness(rows); failure == nil {
			t.Errorf("accepted %s", label)
		}
	}
	rows.Checks[0] = check
	rows.Runs[0].Revision = "old"
	if _, failure := OrdinaryWitness(rows); failure == nil {
		t.Fatal("credited old candidate")
	}
}
