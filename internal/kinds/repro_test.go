package kinds

import (
	"strconv"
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

// TestDisagreement checks that only a judge's ruling names a disagreement: a fails ruling on a reproduction at the
// epic's base names the Requirement, the base and the judge's reason, and a holds ruling, a judge with no verdict, a
// judge that did not start and a reproduction with no ruling, whatever it exited, give nothing.
func TestDisagreement(t *testing.T) {
	t.Parallel()
	integrated := store.NodeRun{
		ID:       "int-run",
		Kind:     "integrate",
		Outcome:  outcomePassed,
		Revision: "base-1",
		Attempt:  1,
	}
	const reason = "TestSuite passes on the base: it asserts nothing the base lacks"
	const disagree = "R1: the judge ruled that its reproduction at the epic's base base-1 contradicts red: " + reason
	r1 := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: reproItem("the suite passes")}
	r2 := store.ChangeRequirement{ID: "R2", Text: "lint is clean", Item: evidenceItem("lint is clean")}
	epic := store.ChangeRow{
		Base: "base-1", StoredBase: "base-1", Requirements: []store.ChangeRequirement{r1, r2},
	}
	exit0 := store.NodeCheck{ID: store.NodeWorkID("int-run", 1, "repro R1"), State: store.NodeEnded}
	// ruling returns the ruling of judge on exit0, under a step of its own, with verdict and reason.
	ruling := func(judge int64, verdict, reason string) store.ReproRuling {
		return store.ReproRuling{
			Check: exit0.ID, Judge: judge, Step: "judge-" + strconv.FormatInt(judge, 10), Verdict: verdict,
			Reason: reason,
		}
	}
	fails := ruling(0, evidence.VerdictFails, reason)
	amended := store.EvidenceAmendment{
		Seq: 1, Requirement: "R1", Item: r1.Item, State: store.AmendmentApplied, Base: "base-1", StoredBase: "base-1",
		GreenRun: "green-1", ReproCheck: exit0.ID,
	}
	ruledRows := func(rulings ...store.ReproRuling) Rows {
		row := epic
		row.Amendments = []store.EvidenceAmendment{amended}
		return Rows{Epic: row, Checks: []store.NodeCheck{exit0}, Rulings: rulings}
	}
	stale := ruledRows(fails)
	stale.Epic.StoredBase = "new-base"
	running := ruledRows(fails)
	running.Checks[0].State = store.NodeRunning
	cases := []struct {
		name string
		rows Rows
		id   string
		want string
	}{
		{"a ruling that the reproduction contradicts red names it", ruledRows(fails), "R1",
			disagree},
		{
			"a ruling with no reason names the disagreement alone",
			ruledRows(ruling(0, evidence.VerdictFails, "")),
			"R1",
			"R1: the judge ruled that its reproduction at the epic's base base-1 contradicts red",
		},
		{
			"a second judge's ruling that it contradicts red names it",
			ruledRows(ruling(0, "", "overtime"), ruling(1, evidence.VerdictFails, reason)),
			"R1",
			disagree,
		},
		{
			"a ruling that the reproduction does not contradict red gives nothing",
			ruledRows(ruling(0, evidence.VerdictHolds, "the task only renames")),
			"R1",
			"",
		},
		{"a reproduction that exited 0 with no ruling gives nothing", ruledRows(), "R1", ""},
		{
			"judges that gave no verdict give nothing",
			ruledRows(ruling(0, "", "overtime"), ruling(1, "", "engine_restarted")),
			"R1",
			"",
		},
		{
			"a judge that did not start gives nothing",
			ruledRows(store.ReproRuling{Check: exit0.ID, Reason: "refused"}),
			"R1",
			"",
		},
		{"an older amendment gives nothing", stale, "R1", ""},
		{"a check still running gives nothing", running, "R1", ""},
		{
			"integration sends output to review and never supplies a ruling",
			Rows{
				Epic:    epic,
				Runs:    []store.NodeRun{integrated},
				Checks:  []store.NodeCheck{exit0},
				Rulings: []store.ReproRuling{fails},
			},
			"R1",
			"",
		},
		{
			"Requirement that names a capture item gives nothing",
			Rows{Epic: epic, Runs: []store.NodeRun{integrated}, Checks: []store.NodeCheck{
				{ID: store.NodeWorkID("int-run", 1, "repro R2"), State: store.NodeEnded},
			}, Rulings: []store.ReproRuling{{
				Check: store.NodeWorkID("int-run", 1, "repro R2"), Step: "judge", Verdict: evidence.VerdictFails,
			}}},
			"R2",
			"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Disagreement(tc.rows, tc.id); got != tc.want {
				t.Errorf("Disagreement() = %q, want %q", got, tc.want)
			}
		})
	}
}
