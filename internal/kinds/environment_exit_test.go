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

// environmentCapture returns an ended green capture of the work part of the test run that exited store.EnvironmentExit,
// as enginehost records it: not captured, with its exit, and stderr as the hash of its stderr log.
func environmentCapture(part, stderr string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: workID(part), Phase: evidence.PhaseGreen, State: runEnded, Revision: testRev, Exit: store.EnvironmentExit,
		NotCaptured: store.NotCapturedEnvironment, StderrHash: stderr,
	}
}

// environmentRunOf returns an ended green evidence run of the test run's part that exited store.EnvironmentExit, with
// stderr as the hash of its stderr log.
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

// noSlot and lostBox are the stderr of two different environment exits of a gate: no slot on the box, and a box that went
// away mid-run.
const (
	noSlot  = "gate-remote: cannot hold a slot on box-1; the run ends without a slot (exit 75)"
	lostBox = "gate-remote: box-1 went away after the command started (exit 75)"
)

// alternating returns count checks of part that each exited store.EnvironmentExit, the first and then each rerun, with
// a stderr that differs from the run before it each time.
func alternating(part string, count int) []store.NodeCheck {
	checks := make([]store.NodeCheck, 0, count)
	for k := range count {
		stderr := noSlot
		if k%2 == 1 {
			stderr = lostBox
		}
		checks = append(checks, environmentCheck(runWork(part, k), stderr))
	}
	return checks
}

// TestExitSeventyFiveIsTriagedAtADoneGate: a Done gate that exits 75 is triaged like any other failure, an environment
// verdict reruns it however many runs came before while each triage quotes something new, and a verdict that repeats
// the last triage's, quoting the same evidence, fails the batch with that fact for the planner instead of parking.
func TestExitSeventyFiveIsTriagedAtADoneGate(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	five := alternating("done 1", 5)
	fiveTriages := make([]store.GateTriage, 0, len(five))
	for k, check := range five {
		evidence := noSlot
		if k%2 == 1 {
			evidence = lostBox
		}
		fiveTriages = append(fiveTriages, triaged(check.ID, TriageEnvironment, evidence))
	}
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
					environmentCheck("done 1", noSlot), environmentCheck("done 1 rerun", noSlot+"\nretrying"),
				},
				Triages: []store.GateTriage{
					triaged(workID("done 1"), TriageEnvironment, noSlot),
					triaged(workID("done 1 rerun"), TriageEnvironment, "  "+noSlot),
				},
			},
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: "Done gate just check failed; triage: environment, quoting \"  " + noSlot + "\"; the gate " +
					"was rerun on its earlier triages' verdicts (environment) and failed again; its triage answered " +
					"environment quoting the same evidence as the triage of the run before it, at the same commit, " +
					"so the rerun changed nothing and the gate was not run again",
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
// verdict, and ends failed when its verdict repeats the last one on the same evidence, the way a change failure does,
// so the planner takes it up; it never parks.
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
						environmentCheck("check", noSlot), environmentCheck("check rerun", noSlot),
					},
					Triages: []store.GateTriage{
						triaged(workID("check"), TriageEnvironment, noSlot),
						triaged(workID("check rerun"), TriageEnvironment, noSlot),
					},
				},
				Action{
					Kind: ActEnd, Outcome: outcomeFailed,
					Output: "triage: environment, quoting \"" + noSlot + "\"; the gate was rerun on its earlier " +
						"triages' verdicts (environment) and failed again; its triage answered environment " +
						"quoting the same evidence as the triage of the run before it, at the same commit, so the " +
						"rerun changed nothing and the gate was not run again\n" + noSlot,
				},
			},
		}
		checkDecisions(t, kind, cases)
	}
}

// TestCostEnvironmentExit: a cost check, which no triage judges, reruns on an exit of 75 however often while each run
// fails otherwise than the one before it, and ends passed, measured as it ran, once a run repeats the one before it.
func TestCostEnvironmentExit(t *testing.T) {
	t.Parallel()
	cases := []decideCase{
		{
			"a fifth exit of 75 that differs from the fourth reruns",
			gateNode("cost", false),
			Rows{Checks: alternating("check", 5)},
			Action{Kind: ActStart, IDs: []string{workID(runWork("check", 5))}},
		},
		{
			"an exit of 75 with the same stderr as the run before it ends with why",
			gateNode("cost", true),
			Rows{Checks: []store.NodeCheck{environmentCheck("check", noSlot), environmentCheck("check rerun", noSlot)}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed,
				Output: "it exited 75, its gate's word that its environment failed it, as the run before it did at " +
					"the same commit with the same stderr, so nothing changed between the runs and it was not run " +
					"again; its stderr says what failed\n" + noSlot,
			},
		},
	}
	checkDecisions(t, Cost{}, cases)
}

// TestIntegrateEnvironmentExitCaptures: a capture that exits 75 reruns however often while each run fails otherwise
// than the one before it, and one that repeats the run before it, with the same stderr at the same commit, fails the
// batch with that fact, a cause the planner reads, and never parks.
func TestIntegrateEnvironmentExitCaptures(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	five := make([]store.EvidenceRun, 0, 6)
	for k := range 5 {
		five = append(five, environmentCapture(runWork("capture R1", k), []string{"slot", "box"}[k%2]))
	}
	cases := []decideCase{
		{
			"capture that exits 75 reruns",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"), greenCapture("capture R2", true),
			}},
			Action{Kind: ActCapture, IDs: []string{workID("capture R1 rerun")}, Items: []string{"R1"}},
		},
		{
			"a fifth exit of 75 that differs from the fourth reruns",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: append(five, greenCapture("capture R2", true))},
			Action{
				Kind: ActCapture, IDs: []string{workID(runWork("capture R1", 5))}, Items: []string{"R1"},
			},
		},
		{
			"rerun that exits 75 waits while it runs",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"), runningCapture("capture R1 rerun"),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActNone},
		},
		{
			"capture that exits 75 as the run before it did fails the batch with why",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"), environmentCapture("capture R1 rerun", "slot"),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "R1 capture failed: it exited 75, its gate's word " +
				"that its environment failed it, as the run before it did at the same commit with the same stderr, " +
				"so nothing changed between the runs and it was not run again; the stderr log kept with run " +
				workID("capture R1 rerun") + " says what failed"},
		},
		{
			"rerun that passes stands for its capture that exited 75",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				environmentCapture("capture R1", "slot"),
				greenCapture("capture R1 rerun", true),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActAdvance, Output: "R1 green\nR2 green\nR3 not yet green"},
		},
		{
			"capture that exits 1 is not rerun and is not green",
			batchNode(testRev, composedOne(), true),
			Rows{Epic: epic, Checks: gatesPassed(), Evidence: []store.EvidenceRun{
				failedCapture("capture R1"),
				greenCapture("capture R2", true),
			}},
			Action{Kind: ActAdvance, Output: "R1 not yet green\nR2 green\nR3 not yet green"},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestEvidenceEnvironmentExit: an evidence node's capture that exits 75 reruns while it fails otherwise than the run
// before it, and one that repeats the run before it ends the node failed with why, so a top-level node takes the
// planner's node park and never a question to the owner.
func TestEvidenceEnvironmentExit(t *testing.T) {
	t.Parallel()
	r1 := store.EpicRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	epic := store.EpicRow{Requirements: []store.EpicRequirement{r1}}
	cases := []decideCase{
		{
			"capture that exits 75 reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{environmentRunOf("R1", "slot")}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun")}, Items: []string{"R1"}},
		},
		{
			"a third exit of 75 that differs from the second reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", "slot"), environmentRunOf("R1 rerun", "box"),
				environmentRunOf("R1 rerun rerun", "slot"),
			}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun rerun rerun")}, Items: []string{"R1"}},
		},
		{
			"capture that exits 75 as the run before it did ends the node failed with why",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				environmentRunOf("R1", "slot"), environmentRunOf("R1 rerun", "slot"),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "R1 green: failed; it exited 75, its gate's word " +
				"that its environment failed it, as the run before it did at the same commit with the same stderr, " +
				"so nothing changed between the runs and it was not run again; the stderr log kept with run " +
				workID("R1 rerun") + " says what failed"},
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
			"capture lost at a restart a third time reruns",
			nodeWith(testRev, false),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				lostCapture("R1"), lostCapture("R1 rerun"), lostCapture("R1 rerun rerun"),
			}},
			Action{Kind: ActStart, IDs: []string{workID("R1 rerun rerun rerun")}, Items: []string{"R1"}},
		},
		{
			"capture that exits 1 fails at once",
			nodeWith(testRev, true),
			Rows{Epic: epic, Evidence: []store.EvidenceRun{
				failedCapture("R1"),
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "R1 green: failed"},
		},
	}
	checkDecisions(t, Evidence{}, cases)
}

// TestRerunsAfter: a run lost at a restart, an untriaged exit of 75 that differs from the run before it, and a triaged
// environment or flake verdict are each followed by a rerun, with no count; every other end decides its part.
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
		checks = append(checks, environmentCheck(runWork("check", k), strings.Repeat("x", k)))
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
			"check lost at a restart a third time reruns again",
			gateNode("gate", true),
			Rows{
				Checks: []store.NodeCheck{lostCheck("check"), lostCheck("check rerun"), lostCheck("check rerun rerun")},
			},
			Action{Kind: ActStart, IDs: []string{workID("check rerun rerun rerun")}},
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
