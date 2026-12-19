package kinds

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// environmentCheck returns an ended check of the work part of the test run that exited store.EnvironmentExit, with
// stderr as its stderr tail.
func environmentCheck(part, stderr string) store.NodeCheck {
	return store.NodeCheck{
		ID: workID(part), State: store.NodeEnded, Revision: testRev, Exit: store.EnvironmentExit, Stderr: stderr,
	}
}

// environmentCapture returns an ended green capture of the work part of the test run that exited store.EnvironmentExit
// with stderr, as enginehost records it: not captured, with its exit, and a reason that quotes stderr.
func environmentCapture(part, stderr string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: workID(part), Phase: evidence.PhaseGreen, State: runEnded, Revision: testRev, Exit: store.EnvironmentExit,
		NotCaptured: store.EnvironmentNotCaptured("", stderr),
	}
}

// environmentRunOf returns an ended green evidence run of the test run's part that exited store.EnvironmentExit with
// stderr.
func environmentRunOf(part, stderr string) store.EvidenceRun {
	run := environmentCapture(part, stderr)
	run.Item = part
	return run
}

// failedCapture returns an ended green capture of the work part of the test run that exited 1 and failed its conclusion.
func failedCapture(part string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: workID(part), Phase: evidence.PhaseGreen, State: runEnded, Verdict: evidence.VerdictFails, Exit: 1,
	}
}

// gateNode returns a gate or command node of kind at the test run's revision, at path plan/S1/unit, with refsChecked when
// its refs were compared.
func gateNode(kind string, refsChecked bool) Node {
	return Node{
		Def: workflow.Node{Kind: kind},
		Run: store.NodeRun{
			ID: testRunID, Path: "plan/S1/unit", Kind: kind, Attempt: 1, State: store.NodeRunning,
			Revision: testRev, RefsChecked: refsChecked,
		},
	}
}

// noSlot and lostBox are the stderr of two different environment exits of a gate: no slot on the box, and a box that
// went away mid-run. noSlotAt and noSlotAgain are one more environment exit, a gate that waited for a slot in vain, as
// two runs of it print it: their load figures, box ids and waits differ, and nothing else.
const (
	noSlot      = "gate-remote: cannot hold a slot on box-1; the run ends without a slot (exit 75)"
	lostBox     = "gate-remote: box-1 went away after the command started (exit 75)"
	noSlotAt    = "gate-remote: load 3.12 2.80 2.11 nproc 64; no slot on i-0abc1234 after 12s (exit 75)"
	noSlotAgain = "gate-remote: load 41.07 39.90 30.00 nproc 64; no slot on i-0fed9876 after 1m2.5s (exit 75)"
)

// distinctStderrs are the stderr of environment exits that each failed otherwise than every other.
func distinctStderrs() []string {
	return []string{
		noSlot,
		lostBox,
		"gate-remote: ssh to the box was refused (exit 75)",
		"gate-remote: the run was killed on the box (exit 75)",
		"gate-remote: the box ran out of disk (exit 75)",
		"gate-remote: the box lost its network (exit 75)",
	}
}

// distinct returns count checks of part that each exited store.EnvironmentExit, the first and then each rerun, each
// with a stderr that differs from every other's (distinctStderrs).
func distinct(part string, count int) []store.NodeCheck {
	checks := make([]store.NodeCheck, 0, count)
	for k := range count {
		checks = append(checks, environmentCheck(runWork(part, k), distinctStderrs()[k]))
	}
	return checks
}

// stall is why a run that exited 75 was not run again when it repeated the earlier run whose work is part.
func stall(part string) string {
	return "it exited 75, its gate's word that its environment failed it, as the earlier run " + workID(part) +
		" did at the same commit with the same stderr, so nothing changed between the runs and it was not run again"
}

// triageStallOf is why a check whose triage answered verdict was not run again when its triage repeated the triage of
// the earlier check whose work is part.
func triageStallOf(verdict, part string) string {
	return "its triage answered " + verdict + " as the triage of the earlier run " + workID(part) + " did, which " +
		"exited the same way at the same commit with the same failure in its output, so rerunning changed nothing and " +
		"the gate was not run again"
}

// lostStallOf returns why a run lost at a restart just after the run of part was is not run again.
func lostStallOf(part string) string {
	return "it was lost at a restart as the run " + workID(part) + " before it was, at the same commit with no run " +
		"between them getting further, so it may be what takes orreryd down and it was not run again"
}

// TestExitSeventyFiveIsTriagedAtADoneGate: a Done gate that exits 75 is triaged like any other failure, an environment
// verdict reruns it however many runs came before while each triage quotes something no earlier triage did, and a
// verdict that repeats an earlier triage's, quoting the same evidence but for its numbers and ids, on a check that
// exited the same way, fails the batch with that fact for the planner instead of parking. The earlier triage need not
// be the one just before it. A check that exited otherwise than the earlier one is rerun on the same evidence.
func TestExitSeventyFiveIsTriagedAtADoneGate(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	five := distinct("done 1", 5)
	fiveTriages := make([]store.GateTriage, 0, len(five))
	for _, check := range five {
		fiveTriages = append(fiveTriages, triaged(check.ID, TriageEnvironment, check.Stderr))
	}
	exitOne := environmentCheck("done 1 rerun", noSlotAgain)
	exitOne.Exit = 1
	before := make([]string, 0, len(five))
	for _, check := range five {
		before = append(before, check.ID)
	}
	cases := []decideCase{
		{
			"Done gate that exits 75 starts its triage",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{environmentCheck("done 1", noSlot)}},
			triageStart("done 1", nil, "just check"),
		},
		{
			"Done gate that exits 75 and times out starts its triage",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: []store.NodeCheck{{
				ID: workID("done 1"), State: store.NodeEnded, Exit: store.EnvironmentExit, TimedOut: true,
			}}},
			triageStart("done 1", nil, "just check"),
		},
		{
			"an environment verdict on a fifth exit of 75 reruns the gate a sixth time",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: five, Triages: fiveTriages},
			Action{
				Kind: ActStart, IDs: []string{workID(runWork("done 1", 5))}, Items: []string{"just check"},
			},
		},
		{
			"a sixth exit of 75 starts its own triage",
			batchNode(testRev, composedOne(), false),
			Rows{
				Epic: epic, Checks: append(five, environmentCheck(runWork("done 1", 5), noSlot)),
				Triages: fiveTriages,
			},
			triageStart(runWork("done 1", 5), before, "just check"),
		},
		{
			"an environment verdict quoting the last triage's evidence fails the batch for the planner",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic,
				Checks: []store.NodeCheck{
					environmentCheck("done 1", noSlotAt), environmentCheck("done 1 rerun", noSlotAgain+"\nretrying"),
				},
				Triages: []store.GateTriage{
					triaged(workID("done 1"), TriageEnvironment, noSlotAt),
					triaged(workID("done 1 rerun"), TriageEnvironment, "  "+noSlotAgain),
				},
			},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: "Done gate just check failed; triage: environment, quoting \"  " + noSlotAgain + "\"; the " +
					"gate was rerun on its earlier triages' verdicts (environment) and failed again; " +
					triageStallOf(TriageEnvironment, "done 1"),
			},
		},
		{
			"an environment verdict quoting an earlier triage's evidence, after another, fails the batch",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic,
				Checks: []store.NodeCheck{
					environmentCheck("done 1", noSlotAt), environmentCheck("done 1 rerun", lostBox),
					environmentCheck("done 1 rerun rerun", noSlotAgain),
				},
				Triages: []store.GateTriage{
					triaged(workID("done 1"), TriageEnvironment, noSlotAt),
					triaged(workID("done 1 rerun"), TriageEnvironment, lostBox),
					triaged(workID("done 1 rerun rerun"), TriageEnvironment, noSlotAgain),
				},
			},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: "Done gate just check failed; triage: environment, quoting \"" + noSlotAgain + "\"; the " +
					"gate was rerun on its earlier triages' verdicts (environment, environment) and failed again; " +
					triageStallOf(TriageEnvironment, "done 1"),
			},
		},
		{
			"the same evidence on a check that exited otherwise reruns the gate",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic:   epic,
				Checks: []store.NodeCheck{environmentCheck("done 1", noSlotAt), exitOne},
				Triages: []store.GateTriage{
					triaged(workID("done 1"), TriageEnvironment, noSlotAt),
					triaged(exitOne.ID, TriageEnvironment, noSlotAgain),
				},
			},
			Action{
				Kind: ActStart, IDs: []string{workID("done 1 rerun rerun")}, Items: []string{"just check"},
			},
		},
		{
			"a change verdict on an exit of 75 fails the batch",
			batchNode(testRev, composedOne(), true),
			Rows{
				Epic: epic, Checks: []store.NodeCheck{environmentCheck("done 1", noSlot)},
				Triages: []store.GateTriage{changeTriaged(workID("done 1"))},
			},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "Done gate just check failed; " + changeNote},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestExitSeventyFiveIsTriagedAtAGate: a gate or command check that exits 75 is triaged, reruns on an environment
// verdict, and ends failed when its verdict repeats an earlier one on the same evidence but for its numbers and ids,
// the way a change failure does, so the planner takes it up; it never parks.
func TestExitSeventyFiveIsTriagedAtAGate(t *testing.T) {
	t.Parallel()
	for _, kind := range []Kind{Gate{}, Command{}} {
		cases := []decideCase{
			{
				"check that exits 75 starts its triage",
				gateNode("gate", false),
				Rows{Checks: []store.NodeCheck{environmentCheck("check", noSlot)}},
				triageStart("check", nil, ""),
			},
			{
				"environment verdict reruns the check",
				gateNode("gate", false),
				Rows{
					Checks:  []store.NodeCheck{environmentCheck("check", noSlot)},
					Triages: []store.GateTriage{triaged(workID("check"), TriageEnvironment, noSlot)},
				},
				Action{Kind: ActStart, IDs: []string{workID("check rerun")}},
			},
			{
				"rerun that passes passes",
				gateNode("gate", true),
				Rows{
					Checks:  []store.NodeCheck{environmentCheck("check", noSlot), passedCheck("check rerun")},
					Triages: []store.GateTriage{triaged(workID("check"), TriageEnvironment, noSlot)},
				},
				Action{Kind: ActEnd, Outcome: outcomePassed},
			},
			{
				"a repeated verdict on the same evidence ends the check failed",
				gateNode("gate", true),
				Rows{
					Checks: []store.NodeCheck{
						environmentCheck("check", noSlotAt), environmentCheck("check rerun", noSlotAgain),
					},
					Triages: []store.GateTriage{
						triaged(workID("check"), TriageEnvironment, noSlotAt),
						triaged(workID("check rerun"), TriageEnvironment, noSlotAgain),
					},
				},
				Action{
					Kind: ActEnd, Outcome: outcomeFailed,
					Output: "triage: environment, quoting \"" + noSlotAgain + "\"; the gate was rerun on its earlier " +
						"triages' verdicts (environment) and failed again; " +
						triageStallOf(TriageEnvironment, "check") + "\n" + noSlotAgain,
				},
			},
		}
		checkDecisions(t, kind, cases)
	}
}

// TestCostEnvironmentExit: a cost check, which no triage judges, reruns on an exit of 75 however often while each run
// fails otherwise than every run before it, and ends passed, measured as it ran, once a run repeats an earlier one, its
// stderr the same but for its numbers and ids: the one just before it, or one before that.
func TestCostEnvironmentExit(t *testing.T) {
	t.Parallel()
	cases := []decideCase{
		{
			"a fifth exit of 75 that differs from every earlier one reruns",
			gateNode("cost", false),
			Rows{Checks: distinct("check", 5)},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 5))}},
		},
		{
			"an exit of 75 with the same stderr as the run before it ends with why",
			gateNode("cost", true),
			Rows{Checks: []store.NodeCheck{
				environmentCheck("check", noSlotAt), environmentCheck("check rerun", noSlotAgain),
			}},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: stall("check") + "\n" + noSlotAgain},
		},
		{
			"an exit of 75 with the same stderr as a run before the one before it ends with why",
			gateNode("cost", true),
			Rows{Checks: []store.NodeCheck{
				environmentCheck("check", noSlotAt), environmentCheck("check rerun", lostBox),
				environmentCheck("check rerun rerun", noSlotAgain),
			}},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: stall("check") + "\n" + noSlotAgain},
		},
	}
	checkDecisions(t, Cost{}, cases)
}

// TestTakeMainEnvironmentExitCaptures: a capture that exits 75 reruns however often while each run fails otherwise
// than every run before it, and one that repeats an earlier run, with the same stderr but for its numbers and ids at
// the same commit, fails the merge with that fact and the stderr, a cause the planner reads, and never parks.
func TestTakeMainEnvironmentExitCaptures(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	five := make([]store.EvidenceRun, 0, 6)
	for k := range 5 {
		five = append(five, environmentCapture(runWork("capture R1", k), distinctStderrs()[k]))
	}
	repeated := func(earlier string) string {
		return "R1 capture failed: not captured: " + store.EnvironmentNotCaptured(
			"",
			noSlotAgain,
		) + "; " + stall(
			earlier,
		)
	}
	cases := []decideCase{
		{
			"capture that exits 75 reruns",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"), greenCapture("capture R2", true),
			}},
			Action{Kind: ActCapture, IDs: []string{workID("capture R1 rerun")}, Items: []string{"R1"}},
		},
		{
			"a fifth exit of 75 that differs from every earlier one reruns",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: append(five, greenCapture("capture R2", true))},
			Action{
				Kind: ActCapture, IDs: []string{workID(runWork("capture R1", 5))}, Items: []string{"R1"},
			},
		},
		{
			"rerun that exits 75 waits while it runs",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"), runningCapture("capture R1 rerun"),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActNone},
		},
		{
			"capture that exits 75 as the run before it did fails the merge with why",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", noSlotAt), environmentCapture("capture R1 rerun", noSlotAgain),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: repeated("capture R1")},
		},
		{
			"capture that exits 75 as a run before the one before it did fails the merge with why",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", noSlotAt), environmentCapture("capture R1 rerun", lostBox),
				environmentCapture("capture R1 rerun rerun", noSlotAgain), greenCapture("capture R2", true),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: repeated("capture R1")},
		},
		{
			"rerun that passes stands for its capture that exited 75",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"),
				greenCapture("capture R1 rerun", true),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActAdvance, Output: mergedLine + "R1 green\nR2 not yet green\nR3 not yet green"},
		},
		{
			"capture that exits 1 is not rerun and is not green",
			checkedMerge(),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				failedCapture("capture R1"),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "R1 regressed from green at the stored base base-1"},
		},
	}
	for i := range cases {
		base, green := greenBatch()
		cases[i].rows.Runs = []store.NodeRun{base}
		cases[i].rows.Evidence = append(cases[i].rows.Evidence, green)
	}
	checkDecisions(t, TakeMain{}, cases)
}

// TestEvidenceEnvironmentExit: an evidence node's capture that exits 75 reruns while it fails otherwise than every run
// before it, and one that repeats an earlier run, the one before it or one before that, ends the node failed with its
// stderr and why, so a top-level node takes the planner's node park and never a question to the owner.
func TestEvidenceEnvironmentExit(t *testing.T) {
	t.Parallel()
	r1 := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	epic := store.ChangeRow{Requirements: []store.ChangeRequirement{r1}}
	repeated := "R1 green: failed: not captured: " + store.EnvironmentNotCaptured("", noSlotAgain) + "; " + stall("R1")
	cases := []decideCase{
		{
			"capture that exits 75 reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{environmentRunOf("R1", "slot")}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun")}, Items: []string{"R1"}},
		},
		{
			"a third exit of 75 that differs from both before it reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", noSlot), environmentRunOf("R1 rerun", lostBox),
				environmentRunOf("R1 rerun rerun", distinctStderrs()[2]),
			}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun rerun rerun")}, Items: []string{"R1"}},
		},
		{
			"capture that exits 75 as the run before it did ends the node failed with why",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", noSlotAt), environmentRunOf("R1 rerun", noSlotAgain),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: repeated},
		},
		{
			"capture that exits 75 as a run before the one before it did ends the node failed with why",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", noSlotAt), environmentRunOf("R1 rerun", "box"),
				environmentRunOf("R1 rerun rerun", noSlotAgain),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: repeated},
		},
		{
			"rerun that passes passes the evidence node",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", "slot"),
				{ID: workID("R1 rerun"), Item: "R1", Phase: evidence.PhaseGreen, State: "ended", Passed: true},
			}},
			Action{Kind: ActEnd, Outcome: outcomePassed, Output: "R1 green: passed"},
		},
		{
			"capture lost at a restart again after a run that got further reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				lostCapture("R1"), environmentRunOf("R1 rerun", noSlot), lostCapture("R1 rerun rerun"),
			}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun rerun rerun")}, Items: []string{"R1"}},
		},
		{
			"capture lost at a restart twice in a row ends the node failed with why",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{lostCapture("R1"), lostCapture("R1 rerun")}},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: "R1 green: failed: not captured: lost at a restart; " + lostStallOf("R1"),
			},
		},
		{
			"capture that exits 1 fails at once",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				failedCapture("R1"),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "R1 green: failed: judged fails"},
		},
	}
	checkDecisions(t, Evidence{}, cases)
}

// TestRerunsAfter: a run lost at a restart, an untriaged exit of 75 that differs from every run before it, and a
// triaged environment or flake verdict are each followed by a rerun, with no count; every other end decides its part.
func TestRerunsAfter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		outcome chainOutcome
		want    bool
	}{
		{chainNone, false},
		{chainRunning, false},
		{chainLost, true},
		{chainEnvironment, true},
		{chainEnded, false},
		{chainTriage, false},
		{chainTriagedEnvironment, true},
		{chainTriagedFlake, true},
	}
	for _, tc := range cases {
		if got := rerunsAfter(tc.outcome); got != tc.want {
			t.Errorf("rerunsAfter(%d) = %v, want %v", tc.outcome, got, tc.want)
		}
	}
}

// TestChainWalkHasNoCount: a walk over a part's runs passes over many lost runs and changing exits of 75 alike, and
// stops only at a run that decides.
func TestChainWalkHasNoCount(t *testing.T) {
	t.Parallel()
	run := store.NodeRun{ID: testRunID, Attempt: 1}
	var checks []store.NodeCheck
	for k := range 12 {
		if k%3 == 0 {
			checks = append(checks, lostCheck(runWork("check", k)))
			continue
		}
		checks = append(
			checks,
			environmentCheck(runWork("check", k), "gate-remote: cause "+strings.Repeat("x", k)+" (exit 75)"),
		)
	}
	checks = append(checks, passedCheck(runWork("check", 12)))
	check, end := checkChain(run, Rows{Checks: checks}, "check", false)
	if end.id != workID(runWork("check", 12)) || len(end.before) != 12 || !checkPassed(check) || end.stalled != "" {
		t.Errorf("checkChain stopped at %s after %d runs (stalled %q), want the passed thirteenth run", end.id,
			len(end.before), end.stalled)
	}
}

// TestGateCheckLostAtARestartReruns: a gate or command check lost at a restart, which is never the change's doing, is
// run again however many times a restart lost it, where it failed the node before.
func TestGateCheckLostAtARestartReruns(t *testing.T) {
	t.Parallel()
	cases := []decideCase{
		{
			"check lost at a restart reruns",
			gateNode("gate", true),
			Rows{Checks: []store.NodeCheck{lostCheck("check")}},
			Action{Kind: ActStart, IDs: []string{workID("check rerun")}},
		},
		{
			"check lost at a restart again after a run that got further reruns",
			gateNode("gate", true),
			Rows{
				Checks: []store.NodeCheck{
					lostCheck("check"), environmentCheck("check rerun", noSlot), lostCheck("check rerun rerun"),
				},
				Triages: []store.GateTriage{triaged(workID("check rerun"), TriageEnvironment, noSlot)},
			},
			Action{Kind: ActStart, IDs: []string{workID("check rerun rerun rerun")}},
		},
		{
			"check lost at a restart twice in a row fails with why",
			gateNode("gate", true),
			Rows{Checks: []store.NodeCheck{lostCheck("check"), lostCheck("check rerun")}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "lost at a restart; " + lostStallOf("check")},
		},
		{
			"rerun that passes stands for the lost check",
			gateNode("gate", true),
			Rows{Checks: []store.NodeCheck{lostCheck("check"), passedCheck("check rerun")}},
			Action{Kind: ActEnd, Outcome: outcomePassed},
		},
	}
	checkDecisions(t, Gate{}, cases)
	checkDecisions(t, Command{}, cases)
}
