package kinds

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

var _ Kind = Release{}

// releaseEpicID is the id of the epic the release tests decide.
const releaseEpicID = "epic-1"

// releaseFrozen returns the review of a clean release epic: it froze and holds no verdict, ledger or round, so it names
// no gap.
func releaseFrozen() store.Review {
	return store.Review{Frozen: testRev}
}

// releaseGapped returns the review of a release epic whose security reviewer gave a gap verdict.
func releaseGapped() store.Review {
	return store.Review{
		Frozen: testRev,
		Verdicts: []store.ReviewVerdict{{
			Position: 1, Reviewer: "security", Verdict: "gap", Reason: "security gave no verdict twice: done: boom",
		}},
	}
}

// attemptWorkID returns the id of the work labeled label of the test run at attempt.
func attemptWorkID(attempt int64, label string) string {
	return store.NodeWorkID(testRunID, attempt, label)
}

// releaseNode returns a release node run of the test run at attempt, with revision and result.
func releaseNode(attempt int64, revision, result string) Node {
	return Node{Run: store.NodeRun{
		ID: testRunID, Attempt: attempt, State: store.NodeRunning, Revision: revision, Result: result,
	}}
}

// releaseStep returns a release step with text and undo.
func releaseStep(text, undo string) store.EpicReleaseStep {
	return store.EpicReleaseStep{Step: text, Target: "main", Undo: undo}
}

// releasingEpic returns an epic releasing with steps.
func releasingEpic(steps ...store.EpicReleaseStep) store.ChangeRow {
	return store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseReleasing, ReleaseSteps: steps}
}

// candidateRun returns a candidate run of attempt that passed, at head.
func candidateRun(attempt int64, head string) store.ReleaseRun {
	return store.ReleaseRun{Part: store.ReleasePartCandidate, Attempt: attempt, Head: head, Passed: true}
}

// judgeRun returns a judge run of the first attempt that passed or not, for reason.
func judgeRun(passed bool, reason string) store.ReleaseRun {
	return store.ReleaseRun{Part: store.ReleasePartJudge, Attempt: 1, Passed: passed, Reason: reason}
}

// TestReleasePhases checks the decisions that come before any release run: a released or done epic ends passed, a clean
// epic ends done with no steps or begins its release, and any other phase but releasing gives none.
func TestReleasePhases(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("tag the release", "none")}
	cases := []decideCase{
		{
			"released epic ends passed",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: phaseReleased}},
			Action{Kind: ActEnd, Outcome: outcomePassed},
		},
		{
			"done epic ends passed",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: phaseDone}},
			Action{Kind: ActEnd, Outcome: outcomePassed},
		},
		{
			"clean epic with no release steps ends done with no gaps",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseClean}, Review: releaseFrozen()},
			Action{Kind: ActEnding, Outcome: outcomeDone, Output: EndingBody(phaseDone, nil, nil)},
		},
		{
			"clean epic with no release steps ends done naming the gap its review holds",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseClean}, Review: releaseGapped()},
			Action{
				Kind:    ActEnding,
				Outcome: outcomeDone,
				Output: EndingBody(
					phaseDone,
					[]string{"reviewer security: security gave no verdict twice: done: boom"},
					nil,
				),
			},
		},
		{
			"clean epic with release steps begins its release at once",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseClean, ReleaseSteps: steps}},
			Action{Kind: ActBegin},
		},
		{
			"stopped epic gives none",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseStopped, ReleaseSteps: steps}},
			Action{Kind: ActNone},
		},
		{
			"accepted epic gives none",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: "accepted", ReleaseSteps: steps}},
			Action{Kind: ActNone},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReleaseIdlePhases checks the phases a release run waits in: Idle holds for the phases Decide gives no action in
// whatever the rows, ended_with_gaps among them, and for no phase Decide acts in. Each idle phase is
// decided over rows that would act in every other phase: release steps, a replan of the run's attempt and an ended
// replan plan.
func TestReleaseIdlePhases(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("tag the release", "none")}
	run := releaseNode(1, "", "")
	busy := func(phase string) Rows {
		return Rows{
			Epic: store.ChangeRow{ID: releaseEpicID, Phase: phase, ReleaseSteps: steps},
			Releases: []store.ReleaseRun{
				{Part: store.ReleasePartReplan, Attempt: run.Run.Attempt, Reason: "the candidate needs a change"},
			},
			Runs: []store.NodeRun{{
				Path: ReplanPrefix(run.Run.Path, run.Run.Attempt) + "fix", Kind: kindPlan, State: store.NodeEnded,
			}},
		}
	}
	for _, phase := range []string{phaseEndedWithGaps, "accepted", "reviewing", ""} {
		if !(Release{}).Idle(phase) {
			t.Errorf("Idle(%q) = false, want a release run to wait in it", phase)
		}
		if got := (Release{}).Decide(run, busy(phase)); got.Kind != ActNone {
			t.Errorf("Decide in idle phase %q = %+v, want none", phase, got)
		}
	}
	for _, phase := range []string{
		phaseReleased, phaseDone, store.PhaseClean, store.PhaseReleasing, store.PhaseStopped, phaseCorrecting,
	} {
		if (Release{}).Idle(phase) {
			t.Errorf("Idle(%q) = true, want the phase decided", phase)
		}
		if got := (Release{}).Decide(run, busy(phase)); got.Kind == ActNone {
			t.Errorf("Decide in phase %q over rows that act = none, want an action", phase)
		}
	}
}

// TestReleaseCandidate checks how the candidate is decided: a passed candidate of any attempt is the candidate, unless
// this attempt found origin's main not in it, a failed one of this attempt stops, a prepare that names origin's commit
// hands the merge to the release integrator, and otherwise the candidate is prepared, or recorded with no done gate run.
func TestReleaseCandidate(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("tag the release", "rollback")}
	gated := func(gates ...string) store.ChangeRow {
		return store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseReleasing, DoneGates: gates}
	}
	cases := []decideCase{
		{
			// The interpreter checks that origin's main is in a candidate of an earlier attempt before its first step starts
			// from it, and marks the candidate when it is not. So the reuse holds while no mark of this attempt names it.
			"passed candidate of an earlier attempt that origin's main is in starts the first step from its head",
			releaseNode(2, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidateRun(1, "cand-1")},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"failed candidate of this attempt stops with its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{{
					Part: store.ReleasePartCandidate, Attempt: 1, Reason: "the tree is dirty",
				}},
			},
			Action{Kind: ActStop, Output: "the tree is dirty"},
		},
		{
			"failed candidate of an earlier attempt is prepared again",
			releaseNode(2, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{{
					Part: store.ReleasePartCandidate, Attempt: 1, Reason: "the tree is dirty",
				}},
			},
			Action{Kind: ActPrepare},
		},
		{
			"paused epic without a revision gives none",
			releaseNode(1, "", ""),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseReleasing, Paused: true}},
			Action{Kind: ActNone},
		},
		{
			"paused epic with a result error gives none",
			releaseNode(1, "", `{"error":"fetch failed"}`),
			Rows{Epic: store.ChangeRow{ID: releaseEpicID, Phase: store.PhaseReleasing, Paused: true}},
			Action{Kind: ActNone},
		},
		{
			"result error without a revision stops with the error",
			releaseNode(1, "", `{"error":"fetch failed"}`),
			Rows{Epic: releasingEpic(steps...)},
			Action{Kind: ActStop, Output: "fetch failed"},
		},
		{
			"no revision and no result prepares",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...)},
			Action{Kind: ActPrepare},
		},
		{
			"result without an error prepares",
			releaseNode(1, "", `{"behind":false}`),
			Rows{Epic: releasingEpic(steps...)},
			Action{Kind: ActPrepare},
		},
		{
			"revision not behind records the candidate",
			releaseNode(1, testRev, `{"behind":false}`),
			Rows{Epic: releasingEpic(steps...)},
			Action{Kind: ActRecord, Items: []string{"candidate", testRev}},
		},
		{
			"revision not behind records the candidate without running its done gates",
			releaseNode(1, testRev, `{"behind":false}`),
			Rows{Epic: gated("lint", "test")},
			Action{Kind: ActRecord, Items: []string{"candidate", testRev}},
		},
		{
			"result naming origin's commit with no conflict hands the clean merge to the release integrator",
			releaseNode(1, "", cleanResult),
			Rows{Epic: gated("lint")},
			Action{Kind: ActIntegrator, IDs: []string{attemptWorkID(1, integratorWork)}, Items: []string{"1"}},
		},
		{
			"result naming origin's commit with a revision a prepare once set hands the merge to the release integrator",
			releaseNode(1, testRev, cleanResult),
			Rows{Epic: gated("lint")},
			Action{Kind: ActIntegrator, IDs: []string{attemptWorkID(1, integratorWork)}, Items: []string{"1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReleaseMalformedResultStops checks that a result which is not a JSON object stops the run whether or not the
// run has its revision, since the run cannot tell what the prepare decided.
func TestReleaseMalformedResultStops(t *testing.T) {
	t.Parallel()
	for _, node := range []Node{releaseNode(1, "", "not json"), releaseNode(1, testRev, "not json")} {
		got := Release{}.Decide(node, Rows{Epic: releasingEpic()})
		malformed := strings.HasPrefix(got.Output, "release result is not a JSON object")
		if got.Kind != ActStop || !malformed {
			t.Errorf("Decide() = %+v, want a stop on a malformed result", got)
		}
	}
}

// TestReleaseSteps checks the walk over the release steps in order: a passed step of any attempt moves on, a failed
// step of this attempt stops, and a step with no row starts, whatever its undo, once it has not failed at this attempt.
func TestReleaseSteps(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		releaseStep("build the image", "rollback"),
		releaseStep("push the tag", "rollback"),
	}
	undoNone := []store.EpicReleaseStep{releaseStep("build the image", "none")}
	candidate := candidateRun(1, "cand-1")
	failedFirst := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 1, Attempt: 1, Reason: "push rejected",
	}
	ownerStop := store.ReleaseRun{Part: store.ReleasePartStop, Attempt: 1, Reason: "owner stopped the release"}
	cases := []decideCase{
		{
			"first step with no row starts from the candidate head",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: []store.ReleaseRun{candidate}},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"passed step moves on, and the next step starts from its head",
			releaseNode(1, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{
					candidate,
					store.ReleaseRun{
						Part:     store.ReleasePartStep,
						Position: 1,
						Attempt:  1,
						Head:     "step-1",
						Passed:   true,
					},
				},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 2")}, Items: []string{"release 2", "step-1"}},
		},
		{
			"passed step of an earlier attempt moves on, and its head starts the next step",
			releaseNode(2, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{
					candidate,
					store.ReleaseRun{
						Part:     store.ReleasePartStep,
						Position: 1,
						Attempt:  1,
						Head:     "step-1",
						Passed:   true,
					},
				},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 2")}, Items: []string{"release 2", "step-1"}},
		},
		{
			"failed step of this attempt stops naming the step by number and target, and its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidate, failedFirst},
			},
			Action{Kind: ActStop, Output: "release step 1 (target main) failed:\nlanded: none\npush rejected"},
		},
		{
			"failed step after a passed one stops naming the later step",
			releaseNode(1, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{
					candidate,
					store.ReleaseRun{
						Part:     store.ReleasePartStep,
						Position: 1,
						Attempt:  1,
						Head:     "step-1",
						Passed:   true,
					},
					{Part: store.ReleasePartStep, Position: 2, Attempt: 1, Reason: "tag exists"},
				},
			},
			Action{
				Kind:   ActStop,
				Output: "release step 2 (target main) failed:\nlanded:\n- step 1 (target main), undo: rollback\ntag exists",
			},
		},
		{
			"running step gives none",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidate},
				Steps:    []store.StepRow{{ID: attemptWorkID(1, "release 1")}},
			},
			Action{Kind: ActNone},
		},
		{
			"ended step is recorded with its start",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidate},
				Steps:    []store.StepRow{{ID: attemptWorkID(1, "release 1"), End: "done"}},
			},
			Action{
				Kind:  ActRecord,
				IDs:   []string{attemptWorkID(1, "release 1")},
				Items: []string{"release 1", "cand-1"},
			},
		},
		{
			"step with no row stops when the owner stopped the release",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: []store.ReleaseRun{candidate, ownerStop}},
			Action{
				Kind:   ActStop,
				Output: "release step 1 (build the image) did not start: the owner stopped the release",
			},
		},
		{
			"owner stop of an earlier attempt does not stop the step",
			releaseNode(2, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: []store.ReleaseRun{candidate, ownerStop}},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"step with no row gives none while paused",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpicPaused(releasingEpic(steps...)),
				Releases: []store.ReleaseRun{candidate},
			},
			Action{Kind: ActNone},
		},
		{
			"undo none after an earlier failure starts again",
			releaseNode(2, "", ""),
			Rows{
				Epic:     releasingEpic(undoNone...),
				Releases: []store.ReleaseRun{candidate, failedFirst},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"undo none in any case and spacing after an earlier failure starts again",
			releaseNode(2, "", ""),
			Rows{
				Epic:     releasingEpic(releaseStep("build the image", "  NONE ")),
				Releases: []store.ReleaseRun{candidate, failedFirst},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"undo none with no earlier failure starts",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(undoNone...), Releases: []store.ReleaseRun{candidate}},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"undo rollback after an earlier failure starts again",
			releaseNode(2, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidate, failedFirst},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"step row of another attempt does not count",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: []store.ReleaseRun{candidate},
				Steps:    []store.StepRow{{ID: attemptWorkID(2, "release 1"), End: "done"}},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestStopSaysStepStopNamesLanded checks that the stop of a release step that failed at step 3 names the steps that
// landed before it, steps 1 and 2, each with its target and undo, ahead of the failed run's reason. No step text comes
// before the landed list, so a cut from the end loses only the reason's output lines.
func TestStopSaysStepStopNamesLanded(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		{Step: "fast-forward main to the candidate", Target: "origin's main", Undo: "push a revert"},
		{Step: "push a signed tag", Target: "origin's tags", Undo: "delete the tag on origin"},
		{Step: "pin the flake input", Target: "nix-config's main", Undo: "commit the previous pin"},
	}
	failed := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 3, Attempt: 1, Reason: "the step exited 1\nstderr:\nrefused",
	}
	checkDecisions(t, Release{}, []decideCase{{
		"step 3 fails with steps 1 and 2 landed",
		releaseNode(1, "", ""),
		Rows{
			Epic: releasingEpic(steps...),
			Releases: []store.ReleaseRun{
				candidateRun(1, "cand-1"),
				{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Head: "step-1", Passed: true},
				{Part: store.ReleasePartStep, Position: 2, Attempt: 1, Head: "step-2", Passed: true},
				failed,
			},
		},
		Action{Kind: ActStop, Output: "release step 3 (target nix-config's main) failed:\n" +
			"landed:\n" +
			"- step 1 (target origin's main), undo: push a revert\n" +
			"- step 2 (target origin's tags), undo: delete the tag on origin\n" +
			"the step exited 1\nstderr:\nrefused"},
	}})
}

// TestAnyStopReplansStepWithUndoNoneRunsAgain checks that a release step whose undo is none, which failed at attempt 0,
// starts again at attempt 1, as a step whose undo is not none does: the release does not stop on its undo.
func TestAnyStopReplansStepWithUndoNoneRunsAgain(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("build the image", "none")}
	failedAtZero := store.ReleaseRun{Part: store.ReleasePartStep, Position: 1, Attempt: 0, Reason: "push rejected"}
	cases := []decideCase{
		{
			"undo none step failed at attempt 0 starts at attempt 1",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: []store.ReleaseRun{candidateRun(1, "cand-1"), failedAtZero}},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReleaseJudge checks the judge after the last step: a passed judge of this attempt ends the epic released, a
// failed one stops, and otherwise the judge starts, waits or is recorded like a step.
func TestReleaseJudge(t *testing.T) {
	t.Parallel()
	epic := releasingEpic(releaseStep("build the image", "rollback"))
	candidate := candidateRun(1, "cand-1")
	passedStep := store.ReleaseRun{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Head: "step-1", Passed: true}
	cases := []decideCase{
		{
			"judge after the last step starts with the candidate",
			releaseNode(1, "", ""),
			Rows{Epic: epic, Releases: []store.ReleaseRun{candidate, passedStep}},
			Action{Kind: ActJudge, IDs: []string{attemptWorkID(1, "judge")}, Items: []string{"judge", "cand-1"}},
		},
		{
			"release with no steps judges the candidate",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(), Releases: []store.ReleaseRun{candidate}},
			Action{Kind: ActJudge, IDs: []string{attemptWorkID(1, "judge")}, Items: []string{"judge", "cand-1"}},
		},
		{
			"passed judge of this attempt ends released with no gaps",
			releaseNode(1, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep, judgeRun(true, "")},
				Review:   releaseFrozen(),
			},
			Action{Kind: ActEnding, Outcome: outcomeReleased, Output: EndingBody(phaseReleased, nil, nil)},
		},
		{
			"passed judge of this attempt ends released naming the gap its review holds",
			releaseNode(1, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep, judgeRun(true, "")},
				Review:   releaseGapped(),
			},
			Action{
				Kind:    ActEnding,
				Outcome: outcomeReleased,
				Output: EndingBody(
					phaseReleased,
					[]string{"reviewer security: security gave no verdict twice: done: boom"},
					nil,
				),
			},
		},
		{
			"failed judge of this attempt stops with its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep, judgeRun(false, "the tag is missing")},
			},
			Action{Kind: ActStop, Output: "the tag is missing"},
		},
		{
			"passed judge of an earlier attempt does not count",
			releaseNode(2, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep, judgeRun(true, "")},
			},
			Action{Kind: ActJudge, IDs: []string{attemptWorkID(2, "judge")}, Items: []string{"judge", "cand-1"}},
		},
		{
			"judge with no row stops when the owner stopped the release",
			releaseNode(1, "", ""),
			Rows{
				Epic: epic,
				Releases: []store.ReleaseRun{
					candidate, passedStep,
					{Part: store.ReleasePartStop, Attempt: 1, Reason: "owner stopped the release"},
				},
			},
			Action{Kind: ActStop, Output: "the judge did not start: the owner stopped the release"},
		},
		{
			"judge with no row gives none while paused",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpicPaused(epic),
				Releases: []store.ReleaseRun{candidate, passedStep},
			},
			Action{Kind: ActNone},
		},
		{
			"running judge gives none",
			releaseNode(1, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep},
				Steps:    []store.StepRow{{ID: attemptWorkID(1, "judge")}},
			},
			Action{Kind: ActNone},
		},
		{
			"ended judge is recorded with the candidate",
			releaseNode(1, "", ""),
			Rows{
				Epic:     epic,
				Releases: []store.ReleaseRun{candidate, passedStep},
				Steps:    []store.StepRow{{ID: attemptWorkID(1, "judge"), End: "done"}},
			},
			Action{Kind: ActRecord, IDs: []string{attemptWorkID(1, "judge")}, Items: []string{"judge", "cand-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// releasingEpicPaused returns epic paused.
func releasingEpicPaused(epic store.ChangeRow) store.ChangeRow {
	epic.Paused = true
	return epic
}

// releaseReviewed returns a releasing epic with steps and the default release reviewer, enabled or not as enabled says.
func releaseReviewed(enabled bool, steps ...store.EpicReleaseStep) store.ChangeRow {
	epic := releasingEpic(steps...)
	epic.Reviewers = []reviewers.Reviewer{{
		Name: "release", Enabled: enabled, Stage: []string{reviewers.StageRelease},
		MustNot: []string{"The candidate carries a clear danger to the release's destination."},
	}}
	return epic
}

// releaseReviewRun returns the release reviewer's run of the first attempt, which held the candidate cand-1 or refused it
// for reason. It is the review of the candidate's first generation, at position 1.
func releaseReviewRun(passed bool, reason string) store.ReleaseRun {
	return store.ReleaseRun{
		Part: store.ReleasePartReview, Position: 1, Attempt: 1, Head: "cand-1", Step: "release", Passed: passed,
		End: "done", Reason: reason,
	}
}

// TestReleaseStepOneRunsUnderItsGeneration: the first release step of a candidate prepared again is walked under the id
// of that candidate's generation, so the step row of the candidate it replaces, under the run's own id, cannot decide
// it. The other steps are walked under the run's own id.
func TestReleaseStepOneRunsUnderItsGeneration(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		releaseStep("build the image", "rollback"),
		releaseStep("push the tag", "rollback"),
	}
	replaced := []store.ReleaseRun{
		candidateRun(1, "cand-1"),
		{Part: store.ReleasePartVerify, Attempt: 1, Head: "cand-1"},
		candidateRun(1, "cand-2"),
	}
	gated := store.NodeWorkID(store.ReleaseGatedID(testRunID, 1), 1, "release 1")
	items := []string{"release 1", "cand-2"}
	cases := []decideCase{
		{
			"first step of a candidate prepared again starts under its generation's id",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: replaced},
			Action{Kind: ActStep, IDs: []string{gated}, Items: items},
		},
		{
			"step row under the run's own id, of the candidate replaced, does not decide the first step",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpic(steps...),
				Releases: replaced,
				Steps:    []store.StepRow{{ID: attemptWorkID(1, "release 1"), End: "returned"}},
			},
			Action{Kind: ActStep, IDs: []string{gated}, Items: items},
		},
		{
			"running first step under its generation's id gives none",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: replaced, Steps: []store.StepRow{{ID: gated}}},
			Action{Kind: ActNone},
		},
		{
			"ended first step under its generation's id is recorded with the candidate it started from",
			releaseNode(1, "", ""),
			Rows{Epic: releasingEpic(steps...), Releases: replaced, Steps: []store.StepRow{{ID: gated, End: "done"}}},
			Action{Kind: ActRecord, IDs: []string{gated}, Items: items},
		},
		{
			"second step of a candidate prepared again stays under the run's own id",
			releaseNode(1, "", ""),
			Rows{
				Epic: releasingEpic(steps...),
				Releases: []store.ReleaseRun{
					candidateRun(1, "cand-1"),
					{Part: store.ReleasePartVerify, Attempt: 1, Head: "cand-1"},
					candidateRun(1, "cand-2"),
					{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Head: "step-1", Passed: true},
				},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 2")}, Items: []string{"release 2", "step-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestAnyStopReplansAgainOnRefusalAtSameTip: a release reviewer that refuses a candidate with findings replans even when
// an earlier replan already recorded the branch tip the candidate was made from, since no rule stops a repeat: the planner
// judges the change.
func TestAnyStopReplansAgainOnRefusalAtSameTip(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("build the image", "rollback")}
	const refusal = "the release reviewer refused the candidate: a tag would overwrite a published release"
	tipped := candidateRun(1, "cand-1")
	tipped.Start = "tip-1"
	review := attemptWorkID(1, "review release")
	cases := []decideCase{
		{
			"refusal of a candidate made from the tip an earlier replan recorded replans again",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{
					{Part: store.ReleasePartReplan, Attempt: 0, Head: "tip-1"},
					tipped,
					releaseReviewRun(false, refusal),
				},
				Steps: []store.StepRow{{ID: review, End: "gate_failed", Result: reviewOneFindingReturn}},
			},
			Action{Kind: ActReplan, Output: refusal, Reason: refusal, Items: []string{"replan", "tip-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReleaseReviewerGatesTheFirstStep: the enabled release reviewers review the candidate once before the first release
// step starts from it. The first step starts only once every one has held the candidate, a refusal with findings sends
// the release back to planning, any other failed review stops the release with its reason, and no review gates a later
// step or an epic with no enabled release reviewer.
func TestReleaseReviewerGatesTheFirstStep(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{releaseStep("build the image", "rollback")}
	candidate := candidateRun(1, "cand-1")
	review := attemptWorkID(1, "review release")
	reviewItems := []string{"review", "cand-1", "release", "1"}
	firstStep := Action{
		Kind:  ActStep,
		IDs:   []string{attemptWorkID(1, "release 1")},
		Items: []string{"release 1", "cand-1"},
	}
	const refusal = "the release reviewer refused the candidate: a tag would overwrite a published release"
	tipped := candidateRun(1, "cand-1")
	tipped.Start = "tip-1"
	refusedReview := store.StepRow{ID: review, End: "gate_failed", Result: reviewOneFindingReturn}
	cases := []decideCase{
		{
			"candidate with an enabled release reviewer and no row starts the reviewer at the candidate",
			releaseNode(1, "", ""),
			Rows{Epic: releaseReviewed(true, steps...), Releases: []store.ReleaseRun{candidate}},
			Action{Kind: ActStep, IDs: []string{review}, Items: reviewItems},
		},
		{
			"running release reviewer gives none",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{candidate},
				Steps:    []store.StepRow{{ID: review}},
			},
			Action{Kind: ActNone},
		},
		{
			"ended release reviewer is recorded with the candidate",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{candidate},
				Steps:    []store.StepRow{{ID: review, End: "gate_failed"}},
			},
			Action{Kind: ActRecord, IDs: []string{review}, Items: reviewItems},
		},
		{
			"an interrupted review previously stored as passed cannot start publication after recovery",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{candidate, {
					Part: store.ReleasePartReview, Position: 1, Attempt: 1, Head: "cand-1", Step: "release",
					Passed: true, End: "engine_restarted", Reason: "review ended engine_restarted",
				}},
			},
			Action{Kind: ActStop, Output: "review ended engine_restarted"},
		},
		{
			"release reviewer that held the candidate lets the first step start",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{candidate, releaseReviewRun(true, "")},
			},
			firstStep,
		},
		{
			"release reviewer that refused the candidate with findings replans naming the tip it was made from",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{tipped, releaseReviewRun(false, refusal)},
				Steps:    []store.StepRow{refusedReview},
			},
			Action{Kind: ActReplan, Output: refusal, Reason: refusal, Items: []string{"replan", "tip-1"}},
		},
		{
			"release reviewer that refused a candidate made from a tip an earlier replan moved past replans",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{
					{Part: store.ReleasePartReplan, Attempt: 0, Head: "tip-0"},
					tipped,
					releaseReviewRun(false, refusal),
				},
				Steps: []store.StepRow{refusedReview},
			},
			Action{Kind: ActReplan, Output: refusal, Reason: refusal, Items: []string{"replan", "tip-1"}},
		},
		{
			"release reviewer whose failed review is not a refusal with findings stops naming its reason",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{tipped, releaseReviewRun(false, "review ended stopped")},
				Steps:    []store.StepRow{{ID: review, End: "stopped"}},
			},
			Action{Kind: ActStop, Output: "review ended stopped"},
		},
		{
			"release reviewer that held an earlier attempt does not count",
			releaseNode(2, "", ""),
			Rows{
				Epic:     releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{candidate, releaseReviewRun(true, "")},
			},
			Action{
				Kind:  ActStep,
				IDs:   []string{attemptWorkID(2, "review release")},
				Items: []string{"review", "cand-1", "release", "1"},
			},
		},
		{
			"release reviewer that held a replaced candidate does not count for the candidate prepared again",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseReviewed(true, steps...),
				Releases: []store.ReleaseRun{
					candidateRun(1, "cand-1"),
					{Part: store.ReleasePartVerify, Attempt: 1, Head: "cand-1"},
					candidateRun(1, "cand-2"),
					releaseReviewRun(true, ""),
				},
			},
			Action{
				Kind:  ActStep,
				IDs:   []string{store.NodeWorkID(testRunID+"-generation-1", 1, "review release")},
				Items: []string{"review", "cand-2", "release", "2"},
			},
		},
		{
			"release reviewer gives none while the epic is paused",
			releaseNode(1, "", ""),
			Rows{
				Epic:     releasingEpicPaused(releaseReviewed(true, steps...)),
				Releases: []store.ReleaseRun{candidate},
			},
			Action{Kind: ActNone},
		},
		{
			"first step starts ungated when the release reviewer is disabled",
			releaseNode(1, "", ""),
			Rows{Epic: releaseReviewed(false, steps...), Releases: []store.ReleaseRun{candidate}},
			firstStep,
		},
		{
			"second step starts without a review of its own",
			releaseNode(1, "", ""),
			Rows{
				Epic: releaseReviewed(true,
					releaseStep("build the image", "rollback"), releaseStep("push the tag", "rollback")),
				Releases: []store.ReleaseRun{
					candidate,
					releaseReviewRun(true, ""),
					{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Head: "step-1", Passed: true},
				},
			},
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 2")}, Items: []string{"release 2", "step-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReplanRerunsStepsWalkFromStepOne: a replan starts the release steps over, so the steps passed at attempt 0,
// before the replan, do not count. At attempt 1, with a candidate passed at that attempt and its reviews held, the first
// step starts from the candidate, and each later step starts from the head of the step before it once that has passed
// at attempt 1.
func TestReplanRerunsStepsWalkFromStepOne(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		releaseStep("build the image", "rollback"),
		releaseStep("push the tag", "rollback"),
		releaseStep("publish the release", "rollback"),
	}
	passedAt := func(position, attempt int64, head string) store.ReleaseRun {
		return store.ReleaseRun{
			Part: store.ReleasePartStep, Position: position, Attempt: attempt, Head: head, Passed: true,
		}
	}
	before := []store.ReleaseRun{
		candidateRun(0, "cand-0"),
		passedAt(1, 0, "old-1"),
		passedAt(2, 0, "old-2"),
		passedAt(3, 0, "old-3"),
		{Part: store.ReleasePartReplan, Attempt: 0, Reason: "the candidate needs a change"},
	}
	rows := func(after ...store.ReleaseRun) Rows {
		return Rows{Epic: releaseReviewed(true, steps...), Releases: append(slices.Clone(before), after...)}
	}
	reviewed := []store.ReleaseRun{candidateRun(1, "cand-1"), releaseReviewRun(true, "")}
	cases := []decideCase{
		{
			"after a replan the first step starts again from the candidate passed at this attempt",
			releaseNode(1, "", ""),
			rows(reviewed...),
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 1")}, Items: []string{"release 1", "cand-1"}},
		},
		{
			"step 1 passed at this attempt starts step 2 from its head, the steps before the replan not counting",
			releaseNode(1, "", ""),
			rows(append(slices.Clone(reviewed), passedAt(1, 1, "new-1"))...),
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 2")}, Items: []string{"release 2", "new-1"}},
		},
		{
			"steps 1 and 2 passed at this attempt start step 3 from the head of step 2",
			releaseNode(1, "", ""),
			rows(append(slices.Clone(reviewed), passedAt(1, 1, "new-1"), passedAt(2, 1, "new-2"))...),
			Action{Kind: ActStep, IDs: []string{attemptWorkID(1, "release 3")}, Items: []string{"release 3", "new-2"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}

// TestReplanRerunsStepsPassedAfterReplanStays: a step passed at an attempt after the last replan stays passed. With a
// replan at attempt 0, step 1 passed at attempt 1, so at attempt 2 the release starts step 2 from step 1's head and
// does not run step 1 again. Both steps passed at attempt 0, before the replan, so they run again, and the judge is
// not reached.
func TestReplanRerunsStepsPassedAfterReplanStays(t *testing.T) {
	t.Parallel()
	steps := []store.EpicReleaseStep{
		releaseStep("build the image", "rollback"),
		releaseStep("push the tag", "rollback"),
	}
	rows := Rows{
		Epic: releasingEpic(steps...),
		Releases: []store.ReleaseRun{
			candidateRun(0, "cand-0"),
			{Part: store.ReleasePartStep, Position: 1, Attempt: 0, Head: "old-1", Passed: true},
			{Part: store.ReleasePartStep, Position: 2, Attempt: 0, Head: "old-2", Passed: true},
			{Part: store.ReleasePartReplan, Attempt: 0, Reason: "the candidate needs a change"},
			candidateRun(1, "cand-1"),
			{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Head: "new-1", Passed: true},
		},
	}
	cases := []decideCase{
		{
			"step 1 passed after the replan stays passed, so step 2 starts from its head at the next attempt",
			releaseNode(2, "", ""),
			rows,
			Action{Kind: ActStep, IDs: []string{attemptWorkID(2, "release 2")}, Items: []string{"release 2", "new-1"}},
		},
	}
	checkDecisions(t, Release{}, cases)
}
