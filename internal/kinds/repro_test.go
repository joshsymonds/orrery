package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// reproItem returns a test item, which names its test files, so a Requirement that names it is a test item.
func reproItem(conclusion string) evidence.Item {
	item := evidenceItem(conclusion)
	item.Kind = evidence.KindTest
	item.Tests = []string{"repro_test.go"}
	return item
}

// reproEpic returns an epic at base-1 stored at base-1 with the Done gates of integrateEpic, whose task T1 claims R1 and
// R3 and contributes to R2. R1 and R3 name test items and R2 names a capture item, so only R1 and R3 get a
// reproduction.
func reproEpic() store.ChangeRow {
	return store.ChangeRow{
		Base:       "base-1",
		StoredBase: "base-1",
		DoneGates:  []string{"just check", "just lint"},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the suite passes", Item: reproItem("the suite passes")},
			{ID: "R2", Text: "lint is clean", Item: evidenceItem("lint is clean")},
			{ID: "R3", Text: "the parser reads", Item: reproItem("the parser reads")},
		},
		Tasks: []store.ChangeTask{batchTask(1, []string{"R1", "R3"}, []string{"R2"})},
	}
}

func TestIntegrateRepro(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	// checks returns the Done gates of epic, passed, with extra.
	checks := func(extra ...store.NodeCheck) []store.NodeCheck {
		return append(gatesPassed(), extra...)
	}
	cases := []decideCase{
		{
			"passed gates start the reproduction of every test item at once",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: gatesPassed()},
			Action{Kind: ActRepro, IDs: []string{workID("repro R1"), workID("repro R3")}, Items: []string{"R1", "R3"}},
		},
		{
			"missing reproduction starts while another runs",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: checks(runningCheck("repro R1"))},
			Action{Kind: ActRepro, IDs: []string{workID("repro R3")}, Items: []string{"R3"}},
		},
		{
			"running reproduction waits",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: checks(runningCheck("repro R1"), passedCheck("repro R3"))},
			Action{Kind: ActNone},
		},
		{
			"reproduction lost at a restart reruns",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: checks(lostCheck("repro R1"), passedCheck("repro R3"))},
			Action{Kind: ActRepro, IDs: []string{workID("repro R1 rerun")}, Items: []string{"R1"}},
		},
		{
			"rerun of a lost reproduction waits while it runs",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: checks(
				lostCheck("repro R1"), runningCheck("repro R1 rerun"), passedCheck("repro R3"),
			)},
			Action{Kind: ActNone},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}
