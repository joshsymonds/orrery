package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

var _ Kind = Integrate{}

// batchPath is the path of the integrate run the tests decide, and the Results an integrate run records: one commit
// composed and nothing left out, unverified with no verification choice recorded yet, one composed with a task left out,
// and nothing composed.
const (
	batchPath       = "plan/S1/integrate"
	unverifiedOne   = `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],"leftOut":[]}`
	nothingComposed = `{"base":"base-1","candidate":"base-1","composed":[],` +
		`"leftOut":[{"task":1,"reason":"T1 was built on base-0, not on the batch base base-1"}]}`
)

// composedOne records a planner selection on the composed batch.
func composedOne() string {
	return withPlanner(unverifiedOne)
}

// composedLeftOut returns the result of a batch that composed task 1 and left task 2 out, with a verification recorded
// as composedOne's.
func composedLeftOut() string {
	return withPlanner(`{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],` +
		`"leftOut":[{"task":2,"reason":"T2 overlaps T1 at a.go"}]}`)
}

// batchNode returns the integrate run at batchPath of the test run at attempt 1, at revision with result, and
// refsChecked when its refs were compared.
func batchNode(revision, result string, refsChecked bool) Node {
	return Node{Run: store.NodeRun{
		ID: testRunID, Path: batchPath, Kind: "integrate", Attempt: 1,
		Revision: revision, Result: result, RefsChecked: refsChecked,
	}}
}

// integrateEpic returns an epic at base-1 stored at base-1, with the Done gates just check and just lint, the
// Requirements R1 and R2 that name evidence items, and R3 that names none. Its task T1, the one composedOne composes,
// claims R1 and contributes to R2, so both are due at release.
func integrateEpic() store.ChangeRow {
	return store.ChangeRow{
		Base:       "base-1",
		StoredBase: "base-1",
		DoneGates:  []string{"just check", "just lint"},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
			{ID: "R2", Text: "lint is clean", Item: evidenceItem("lint is clean")},
			{ID: "R3", Text: "the docs read well"},
		},
		Tasks: []store.ChangeTask{batchTask(1, []string{"R1"}, []string{"R2"})},
	}
}

// batchTask returns the done task seq that the integrate run at batchPath claimed, claiming requirements and
// contributing to contributes.
func batchTask(seq int64, requirements, contributes []string) store.ChangeTask {
	return store.ChangeTask{
		Seq: seq, Status: taskDone, Batch: batchPath, Requirements: requirements, Contributes: contributes,
	}
}

// passedCheck returns an ended check of the work part of the test run that exited 0.
func passedCheck(part string) store.NodeCheck {
	return store.NodeCheck{ID: workID(part), State: store.NodeEnded}
}

// failedCheck returns an ended check of the work part of the test run that exited 1.
func failedCheck(part string) store.NodeCheck {
	return store.NodeCheck{ID: workID(part), State: store.NodeEnded, Exit: 1}
}

// timedOutCheck returns an ended check of the work part of the test run that timed out.
func timedOutCheck(part string) store.NodeCheck {
	return store.NodeCheck{ID: workID(part), State: store.NodeEnded, TimedOut: true}
}

// runningCheck returns a check of the work part of the test run that is still running.
func runningCheck(part string) store.NodeCheck {
	return store.NodeCheck{ID: workID(part), State: store.NodeRunning}
}

// lostCheck returns an ended check of the work part of the test run that was lost at a restart.
func lostCheck(part string) store.NodeCheck {
	return store.NodeCheck{ID: workID(part), State: store.NodeEnded, NotRun: store.LostAtRestart}
}

// greenCapture returns an ended green capture of the work part of the test run that passed or not.
func greenCapture(part string, passed bool) store.EvidenceRun {
	verdict := evidence.VerdictFails
	if passed {
		verdict = evidence.VerdictHolds
	}
	return store.EvidenceRun{
		ID: workID(part), Phase: evidence.PhaseGreen, State: runEnded, Verdict: verdict, Passed: passed,
	}
}

// runningCapture returns a capture of the work part of the test run that is still capturing.
func runningCapture(part string) store.EvidenceRun {
	return store.EvidenceRun{ID: workID(part), Phase: evidence.PhaseGreen, State: "capturing"}
}

// lostCapture returns an ended capture of the work part of the test run that was lost at a restart.
func lostCapture(part string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: workID(part), Phase: evidence.PhaseGreen, State: runEnded, NotCaptured: store.LostAtRestart,
	}
}

// gatesPassed returns the checks of both Done gates of integrateEpic, passed.
func gatesPassed() []store.NodeCheck {
	return []store.NodeCheck{passedCheck("done 1"), passedCheck("done 2")}
}

func TestIntegratePrepare(t *testing.T) {
	t.Parallel()
	claimedElsewhere := store.ChangeTask{Seq: 1, Status: taskDone, Batch: "plan/S2/integrate"}
	cases := []decideCase{
		{
			"paused epic gives none",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Paused: true, Tasks: []store.ChangeTask{{Seq: 1, Status: taskDone}}}},
			Action{Kind: ActNone},
		},
		{
			"parked epic gives none",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{
				Parked: "waiting on the operator", Tasks: []store.ChangeTask{{Seq: 1, Status: taskDone}},
			}},
			Action{Kind: ActNone},
		},
		{"no tasks ends passed with the note", batchNode("", "", false), Rows{},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: "no accepted task to integrate"}},
		{
			"open task is not accepted",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1, Status: taskOpen}}}},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: "no accepted task to integrate"},
		},
		{
			"accepted tasks prepare in seq order",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Tasks: []store.ChangeTask{
				{Seq: 3, Status: taskDone}, {Seq: 1, Status: taskDone}, {Seq: 2, Status: taskOpen},
			}}},
			Action{Kind: ActPrepare, Tasks: []int64{1, 3}},
		},
		{
			"tasks the run claimed are its batch, not the unclaimed accepted ones",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Tasks: []store.ChangeTask{
				{Seq: 1, Status: taskDone, Batch: batchPath}, {Seq: 2, Status: taskDone},
			}}},
			Action{Kind: ActPrepare, Tasks: []int64{1}},
		},
		{
			"claimed tasks prepare in seq order",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Tasks: []store.ChangeTask{
				{Seq: 4, Status: taskDone, Batch: batchPath}, {Seq: 2, Status: taskDone, Batch: batchPath},
			}}},
			Action{Kind: ActPrepare, Tasks: []int64{2, 4}},
		},
		{
			"tasks another run claimed are not accepted",
			batchNode("", "", false),
			Rows{Epic: store.ChangeRow{Tasks: []store.ChangeTask{claimedElsewhere}}},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: "no accepted task to integrate"},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

func TestIntegrateBatch(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	cases := []decideCase{
		{
			"result that is not JSON ends failed",
			batchNode(testRev, "", false),
			Rows{},
			Action{Kind: ActEnd, Outcome: outcomeFailed,
				Output: "integrate result is not a JSON compose result: unexpected end of JSON input"},
		},
		{
			"nothing composed ends failed with the left-out lines",
			batchNode(testRev, nothingComposed, false),
			Rows{Epic: epic},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed, Output: "T1 was built on base-0, not on the batch base base-1",
			},
		},
		{
			"first Done gate not started starts its check",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic},
			Action{Kind: ActStart, IDs: []string{workID("done 1")}, Items: []string{"just check"}},
		},
		{
			"running Done gate waits",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{runningCheck("done 1")}},
			Action{Kind: ActNone},
		},
		{
			"second Done gate starts once the first passed",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{passedCheck("done 1")}},
			Action{Kind: ActStart, IDs: []string{workID("done 2")}, Items: []string{"just lint"}},
		},
		{
			"Done gate lost at a restart reruns",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{lostCheck("done 1")}},
			Action{Kind: ActStart, IDs: []string{workID("done 1 rerun")}, Items: []string{"just check"}},
		},
		{
			"rerun of a lost Done gate waits while it runs",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{lostCheck("done 1"), runningCheck("done 1 rerun")}},
			Action{Kind: ActNone},
		},
		{
			"Done gate lost at a restart twice in a row fails the batch with why",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: []store.NodeCheck{lostCheck("done 1"), lostCheck("done 1 rerun")}},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed, Output: "Done gate just check failed; " + lostStallOf("done 1"),
			},
		},
		{
			"rerun that passed stands for its lost Done gate",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{lostCheck("done 1"), passedCheck("done 1 rerun")}},
			Action{Kind: ActStart, IDs: []string{workID("done 2")}, Items: []string{"just lint"}},
		},
		{
			"failed Done gate ends red with the captures skipped",
			batchNode(testRev, composedLeftOut(), true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{failedCheck("done 1")},
				Triages: []store.GateTriage{changeTriaged(workID("done 1"))},
			},
			Action{Kind: ActEnd, Outcome: outcomeFailed,
				Output: "Done gate just check failed; " + changeNote + "\nT2 overlaps T1 at a.go"},
		},
		{
			"failed Done gate checks refs before it ends red",
			batchNode(testRev, composedOne(), false),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{failedCheck("done 1")},
				Triages: []store.GateTriage{changeTriaged(workID("done 1"))},
			},
			Action{Kind: ActRefs},
		},
		{
			"timed out Done gate fails",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{passedCheck("done 1"), timedOutCheck("done 2")},
				Triages: []store.GateTriage{changeTriaged(workID("done 2"))},
			},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "Done gate just lint failed; " + changeNote},
		},
		{
			"Done gate that did not run fails",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: []store.NodeCheck{{
				ID: workID("done 1"), State: store.NodeEnded, NotRun: "no gate named just check",
			}}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "Done gate just check failed"},
		},
		{
			"advance lists deferred proof and the left-out lines",
			batchNode(testRev, composedLeftOut(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				greenCapture("capture R1", true), greenCapture("capture R2", true),
			}},
			Action{
				Kind:   ActAdvance,
				Output: "no Requirement is proven at integration; the release proves R1, R2 on the integrated candidate\nT2 overlaps T1 at a.go",
			},
		},
		{
			"gates passed with refs not checked gives refs",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				greenCapture("capture R1", true), greenCapture("capture R2", true),
			}},
			Action{Kind: ActRefs},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

func TestGreenAt(t *testing.T) {
	t.Parallel()
	integrated := store.NodeRun{
		ID:       "int-run",
		Kind:     kindTakeMain,
		Outcome:  outcomePassed,
		Revision: "base-1",
		Attempt:  1,
	}
	greenR1 := store.EvidenceRun{
		ID: store.NodeWorkID("int-run", 1, "capture R1"), Phase: evidence.PhaseGreen,
		State: runEnded, Verdict: evidence.VerdictHolds, Passed: true,
	}
	cases := []struct {
		name     string
		rows     Rows
		revision string
		want     map[string]bool
	}{
		{
			"passed capture of a passed take main run at the revision is green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{integrated}, Evidence: []store.EvidenceRun{greenR1}},
			"base-1",
			map[string]bool{"R1": true},
		},
		{
			"rerun takes the place of a lost capture",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{integrated}, Evidence: []store.EvidenceRun{
				{ID: store.NodeWorkID("int-run", 1, "capture R1"), NotCaptured: store.LostAtRestart, State: runEnded},
				{
					ID: store.NodeWorkID("int-run", 1, "capture R1 rerun"), Phase: evidence.PhaseGreen,
					State: runEnded, Verdict: evidence.VerdictHolds, Passed: true,
				},
			}},
			"base-1",
			map[string]bool{"R1": true},
		},
		{
			"lost capture without a rerun is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{integrated}, Evidence: []store.EvidenceRun{
				{ID: store.NodeWorkID("int-run", 1, "capture R1"), NotCaptured: store.LostAtRestart, State: runEnded},
			}},
			"base-1",
			map[string]bool{},
		},
		{
			"capture that did not pass is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{integrated}, Evidence: []store.EvidenceRun{
				{
					ID: store.NodeWorkID("int-run", 1, "capture R1"), Phase: evidence.PhaseGreen, State: runEnded,
					Verdict: evidence.VerdictFails,
				},
			}},
			"base-1",
			map[string]bool{},
		},
		{
			"failed take main run is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{{
				ID: "int-run", Kind: kindTakeMain, Outcome: outcomeFailed, Revision: "base-1", Attempt: 1,
			}}, Evidence: []store.EvidenceRun{greenR1}},
			"base-1",
			map[string]bool{},
		},
		{
			"take main run at another revision is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{integrated}, Evidence: []store.EvidenceRun{greenR1}},
			"cand-1",
			map[string]bool{},
		},
		{
			"capture of another attempt is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{{
				ID: "int-run", Kind: kindTakeMain, Outcome: outcomePassed, Revision: "base-1", Attempt: 2,
			}}, Evidence: []store.EvidenceRun{greenR1}},
			"base-1",
			map[string]bool{},
		},
		{
			"capture of a run that is not an take main run is not green",
			Rows{Epic: integrateEpic(), Runs: []store.NodeRun{{
				ID: "int-run", Kind: "evidence", Outcome: outcomePassed, Revision: "base-1", Attempt: 1,
			}}, Evidence: []store.EvidenceRun{greenR1}},
			"base-1",
			map[string]bool{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := GreenAt(tc.rows, tc.revision); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GreenAt() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMetAtBase(t *testing.T) {
	t.Parallel()
	node := Node{Run: store.NodeRun{ID: testRunID, Kind: "evidence", Attempt: 1}}
	holds := func(part string) store.EvidenceRun {
		return store.EvidenceRun{
			ID: workID(part), Phase: evidence.PhaseRed, State: runEnded,
			Verdict: evidence.VerdictHolds, Passed: false,
		}
	}
	passed := func(part string) store.EvidenceRun {
		return store.EvidenceRun{
			ID: workID(part), Phase: evidence.PhaseRed, State: runEnded,
			Verdict: evidence.VerdictFails, Passed: true,
		}
	}
	r1 := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	r2 := store.ChangeRequirement{ID: "R2", Text: "lint is clean", Item: evidenceItem("lint is clean")}
	bare := store.ChangeRequirement{ID: "R3", Text: "the docs read well"}
	cases := []struct {
		name string
		rows Rows
		want []string
	}{
		{"no red run is not met", Rows{Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{r1}}}, nil},
		{
			"red run whose verdict holds is met",
			Rows{
				Epic:     store.ChangeRow{Requirements: []store.ChangeRequirement{r1}},
				Evidence: []store.EvidenceRun{holds("R1")},
			},
			[]string{"R1"},
		},
		{
			"red run whose verdict fails is not met",
			Rows{
				Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{r1}},
				Evidence: []store.EvidenceRun{{
					ID: workID("R1"), Phase: evidence.PhaseRed, State: runEnded, Verdict: evidence.VerdictFails,
				}},
			},
			nil,
		},
		{
			"green run whose verdict holds is not a red run",
			Rows{
				Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{r1}},
				Evidence: []store.EvidenceRun{{
					ID: workID("R1"), Phase: evidence.PhaseGreen, State: runEnded, Verdict: evidence.VerdictHolds,
				}},
			},
			nil,
		},
		{
			"red run of another attempt is not met",
			Rows{
				Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{r1}},
				Evidence: []store.EvidenceRun{{
					ID: store.NodeWorkID(testRunID, 2, "R1"), Phase: evidence.PhaseRed, State: runEnded,
					Verdict: evidence.VerdictHolds,
				}},
			},
			nil,
		},
		{
			"met Requirements come in contract order",
			Rows{
				Epic:     store.ChangeRow{Requirements: []store.ChangeRequirement{r1, bare, r2}},
				Evidence: []store.EvidenceRun{holds("R2"), holds("R1")},
			},
			[]string{"R1", "R2"},
		},
		{
			"Requirement that names no item is never met",
			Rows{
				Epic:     store.ChangeRow{Requirements: []store.ChangeRequirement{bare}},
				Evidence: []store.EvidenceRun{holds("R3")},
			},
			nil,
		},
		{
			"met Requirement beside a passed red is met",
			Rows{
				Epic:     store.ChangeRow{Requirements: []store.ChangeRequirement{r1, r2}},
				Evidence: []store.EvidenceRun{holds("R1"), passed("R2")},
			},
			[]string{"R1"},
		},
		{
			"met Requirement beside a red that gave no verdict is not met, so the node fails as it did",
			Rows{
				Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{r1, r2}},
				Evidence: []store.EvidenceRun{holds("R1"), {
					ID: workID("R2"), Phase: evidence.PhaseRed, State: runEnded,
				}},
			},
			nil,
		},
		{
			"met Requirement beside a Requirement with no red run is not met",
			Rows{
				Epic:     store.ChangeRow{Requirements: []store.ChangeRequirement{r1, r2}},
				Evidence: []store.EvidenceRun{holds("R1")},
			},
			nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := MetAtBase(node, tc.rows); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("MetAtBase() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestGreenAtTracksTakeMainBases checks that verdicts only carry when a capture ran cleanly.
func TestGreenAtTracksTakeMainBases(t *testing.T) {
	t.Parallel()
	passed := func(id, revision, base string) store.NodeRun {
		result := ""
		if base != "" {
			result = `{"base":"` + base + `","candidate":"` + revision + `","composed":[{"task":1,"commit":"c1"}],` +
				`"leftOut":[]}`
		}
		return store.NodeRun{
			ID: id, Kind: kindTakeMain, Outcome: outcomePassed, Revision: revision, Attempt: 1, Result: result,
		}
	}
	capture := func(run, requirement string, ok bool) store.EvidenceRun {
		verdict := evidence.VerdictFails
		if ok {
			verdict = evidence.VerdictHolds
		}
		return store.EvidenceRun{
			ID: store.NodeWorkID(run, 1, "capture "+requirement), Phase: evidence.PhaseGreen,
			State: runEnded, Verdict: verdict, Passed: ok,
		}
	}
	cases := []struct {
		name     string
		runs     []store.NodeRun
		evidence []store.EvidenceRun
		revision string
		want     map[string]bool
	}{
		{
			"missing capture cannot carry green",
			[]store.NodeRun{passed("first", "base-1", ""), passed("second", "cand-1", "base-1")},
			[]store.EvidenceRun{capture("first", "R1", true)},
			"cand-1",
			map[string]bool{},
		},
		{
			"clean captures with no verdict carry down a chain of bases",
			[]store.NodeRun{
				passed("first", "base-1", ""),
				passed("second", "cand-1", "base-1"),
				passed("third", "cand-2", "cand-1"),
			},
			[]store.EvidenceRun{
				capture("first", "R1", true),
				undeterminedRun(store.NodeWorkID("second", 1, "capture R1")),
				undeterminedRun(store.NodeWorkID("third", 1, "capture R1")),
			},
			"cand-2",
			map[string]bool{"R1": true},
		},
		{
			"a captured Requirement that did not pass is not green, though its base held it",
			[]store.NodeRun{passed("first", "base-1", ""), passed("second", "cand-1", "base-1")},
			[]store.EvidenceRun{capture("first", "R1", true), capture("second", "R1", false)},
			"cand-1",
			map[string]bool{},
		},
		{
			"an uncaptured Requirement not green at the base is not green",
			[]store.NodeRun{passed("first", "base-1", ""), passed("second", "cand-1", "base-1")},
			[]store.EvidenceRun{capture("second", "R2", true)},
			"cand-1",
			map[string]bool{"R2": true},
		},
		{
			"bases that lead back to each other end the walk",
			[]store.NodeRun{passed("first", "cand-1", "cand-2"), passed("second", "cand-2", "cand-1")},
			[]store.EvidenceRun{
				undeterminedRun(store.NodeWorkID("first", 1, "capture R1")),
				undeterminedRun(store.NodeWorkID("second", 1, "capture R1")),
			},
			"cand-1",
			map[string]bool{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := Rows{Epic: integrateEpic(), Runs: tc.runs, Evidence: tc.evidence}
			if got := GreenAt(rows, tc.revision); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GreenAt() = %v, want %v", got, tc.want)
			}
		})
	}
}
