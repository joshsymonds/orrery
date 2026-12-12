package kinds

import (
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// unverifiedConflict is the result of a batch that composed task 1 onto the candidate cand-1 and left task 2 out for a
// merge conflict at b.go, with no verification choice recorded. conflictNothingComposed is the result of a batch that
// composed nothing and left task 1 out for one.
const (
	unverifiedConflict = `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],` +
		`"leftOut":[{"task":2,"reason":"T2 conflicts with the candidate at b.go","conflicts":["b.go"]}]}`
	conflictNothingComposed = `{"base":"base-1","candidate":"base-1","composed":[],` +
		`"leftOut":[{"task":1,"reason":"T1 conflicts with the base at b.go","conflicts":["b.go"]}]}`
)

// conflictLeftOut returns unverifiedConflict with the verifications of the batch and of each of task 2's three rounds
// recorded as they were decided before a choice was made (asBefore).
func conflictLeftOut() string {
	return asBefore(unverifiedConflict, [2]int64{2, 1}, [2]int64{2, 2}, [2]int64{2, 3})
}

// conflictEpic returns integrateEpic with tasks 1 to 3, each built on its own revision, and tasks 1 and 2 claimed by the
// batch.
func conflictEpic() store.ChangeRow {
	epic := integrateEpic()
	epic.Tasks = []store.ChangeTask{
		{Seq: 1, Status: taskDone, Batch: batchPath, Build: store.TaskBuild{Revision: "rev-1"}},
		{Seq: 2, Status: taskDone, Batch: batchPath, Build: store.TaskBuild{Revision: "rev-2"}},
		{Seq: 3, Status: taskDone, Build: store.TaskBuild{Revision: "rev-3"}},
	}
	return epic
}

// roundWork returns the id of part of the work of the first round of task 2 of the test batch, which that round's checks
// and captures run under, named by the batch's run, the task and the round.
func roundWork(part string) string {
	return store.NodeWorkID(testRunID+"-task-2-1", 1, part)
}

// stepWork returns the id of the step of round of task seq of the test batch.
func stepWork(seq, round int64) string {
	return workID(fmt.Sprintf("task integrator T%d %d", seq, round))
}

// recordedRound returns the recorded round of task 2 of the test batch at round with verdict, head and outcome, and the
// failure it records when it failed.
func recordedRound(round int64, verdict, head, outcome, failure string) store.IntegrateRound {
	return store.IntegrateRound{
		Path: batchPath, Attempt: 1, Task: 2, Round: round, Step: stepWork(2, round), Verdict: verdict,
		Head: head, Outcome: outcome, Failure: failure,
	}
}

// roundChecksPassed returns the Done gates of the first round of task 2 at its commit, passed.
func roundChecksPassed() []store.NodeCheck {
	return []store.NodeCheck{
		{ID: roundWork("done 1"), State: store.NodeEnded},
		{ID: roundWork("done 2"), State: store.NodeEnded},
	}
}

// roundCapturesPassed returns the captures of R1 and R2 of the first round of task 2 at its commit, passed.
func roundCapturesPassed() []store.EvidenceRun {
	return []store.EvidenceRun{
		{
			ID:      roundWork("capture R1"),
			Phase:   evidence.PhaseGreen,
			State:   runEnded,
			Verdict: evidence.VerdictHolds,
			Passed:  true,
		},
		{
			ID:      roundWork("capture R2"),
			Phase:   evidence.PhaseGreen,
			State:   runEnded,
			Verdict: evidence.VerdictHolds,
			Passed:  true,
		},
	}
}

// TestConflictIntegratorStartsRoundOneAtTheCandidate: a conflicting task with no round starts its round 1 at the batch's
// candidate, with task 2's revision and no failure. A round whose step runs waits, and one whose step ended is recorded.
// A paused epic starts no round. A round after a failed one starts with that failure.
func TestConflictIntegratorStartsRoundOneAtTheCandidate(t *testing.T) {
	t.Parallel()
	started := Action{
		Kind: ActTaskIntegrator, IDs: []string{stepWork(2, 1)}, Items: []string{TaskStart, "1", "cand-1", "rev-2"},
		Tasks: []int64{2},
	}
	cases := []decideCase{
		{"no round and no step starts round 1", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic()}, started},
		{"a round whose step runs waits", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Steps: []store.StepRow{{ID: stepWork(2, 1)}}}, Action{Kind: ActNone}},
		{
			"a round whose step ended is recorded",
			batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Steps: []store.StepRow{{ID: stepWork(2, 1), End: "done"}}},
			Action{
				Kind:  ActTaskIntegrator,
				IDs:   []string{stepWork(2, 1)},
				Items: []string{TaskRecord, "1"},
				Tasks: []int64{2},
			},
		},
		{"a paused epic starts no round", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: pausedConflictEpic()}, Action{Kind: ActNone}},
		{
			"a round after a failed round starts with its failure",
			batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: []store.IntegrateRound{
				recordedRound(1, RoundMerged, "m1", outcomeFailed, "Done gate just check failed on commit m1"),
			}},
			Action{
				Kind:   ActTaskIntegrator,
				IDs:    []string{stepWork(2, 2)},
				Items:  []string{TaskStart, "2", "cand-1", "rev-2"},
				Tasks:  []int64{2},
				Output: "Done gate just check failed on commit m1",
			},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// pausedConflictEpic returns conflictEpic paused.
func pausedConflictEpic() store.ChangeRow {
	epic := conflictEpic()
	epic.Paused = true
	return epic
}

// TestConflictIntegratorRoundChecksAtItsCommit: a merged round's Done gates run at its commit under ids of the round's
// own, then its captures there, and a gate or capture that fails ends the round as a failure with its detail. Once they
// all pass, the round composes its task.
func TestConflictIntegratorRoundChecksAtItsCommit(t *testing.T) {
	t.Parallel()
	merged := []store.IntegrateRound{recordedRound(1, RoundMerged, "m1", "", "")}
	gateStarted := Action{
		Kind:     ActStart,
		IDs:      []string{roundWork("done 1")},
		Items:    []string{"just check"},
		Revision: "m1",
	}
	captures := Action{
		Kind: ActCapture, IDs: []string{roundWork("capture R1"), roundWork("capture R2")},
		Items: []string{"R1", "R2"}, Revision: "m1",
	}
	gateFailed := []store.NodeCheck{{
		ID: roundWork("done 1"), State: store.NodeEnded, Exit: 1, Stdout: "boom",
	}}
	notCaptured := []store.EvidenceRun{
		{
			ID: roundWork("capture R1"), Phase: evidence.PhaseGreen, State: runEnded,
			NotCaptured: "the capture did not start",
		},
		{
			ID: roundWork("capture R2"), Phase: evidence.PhaseGreen, State: runEnded,
			Verdict: evidence.VerdictHolds, Passed: true,
		},
	}
	cases := []decideCase{
		{"the first gate starts at the commit", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: merged}, gateStarted},
		{"a gate that fails starts its triage under the round's id at the commit",
			batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: merged, Checks: gateFailed},
			Action{
				Kind: ActTriage, IDs: []string{roundWork("triage done 1"), roundWork("done 1")},
				Items:    []string{TriageStart, "just check"},
				Revision: "m1",
			}},
		{"a gate whose triage finds a change fails the round with its output, the triage's line and the choice",
			batchNode("cand-1", conflictLeftOut(), true),
			Rows{
				Epic: conflictEpic(), Rounds: merged, Checks: gateFailed,
				Triages: []store.GateTriage{changeTriaged(roundWork("done 1"))},
			},
			Action{
				Kind: ActTaskIntegrator, Items: []string{TaskFail, "1", "gate just check exit 1"}, Tasks: []int64{2},
				Output: "Done gate just check failed on commit m1: it exited 1.\n" + changeNote +
					"\nstdout tail:\nboom\n" + roundFallbackLine,
			}},
		{"passed gates start the captures at the commit", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: merged, Checks: roundChecksPassed()}, captures},
		{"a capture that did not run fails the round with its reason", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: merged, Checks: roundChecksPassed(), Evidence: notCaptured},
			Action{
				Kind: ActTaskIntegrator, Items: []string{TaskFail, "1", "captures R1 failed"}, Tasks: []int64{2},
				Output: "The capture of R1 did not run on commit m1: the capture did not start.\n" + roundFallbackLine,
			}},
		{"a round whose checks pass composes its task at its commit", batchNode("cand-1", conflictLeftOut(), true),
			Rows{Epic: conflictEpic(), Rounds: merged, Checks: roundChecksPassed(), Evidence: roundCapturesPassed()},
			Action{Kind: ActTaskIntegrator, Items: []string{TaskCompose, "1", "m1"}, Tasks: []int64{2}}},
	}
	checkDecisions(t, Integrate{}, cases)
}

// signedRound returns record with signature.
func signedRound(record store.IntegrateRound, signature string) store.IntegrateRound {
	record.Signature = signature
	return record
}

// TestConflictIntegratorRoundsEndOnClashOrNoProgress: a clash ends the task's rounds at once, and so does a round whose
// signature is that of any earlier costly round, whatever the text of its failure or explanation. The task is then left
// out and the batch goes on at its candidate, where its Done gate starts. A round that gave no verdict starts the next
// with why, rounds that each fail differently go on past the third, since no count ends them, and a round whose step
// the engine restarted is passed over, the round after it reading what the round before the restart met. A restart is
// free once: two rounds in a row lost at a restart end the rounds, and restarts another round separates do not.
func TestConflictIntegratorRoundsEndOnClashOrNoProgress(t *testing.T) {
	t.Parallel()
	gateAtCandidate := Action{Kind: ActStart, IDs: []string{workID("done 1")}, Items: []string{"just check"}}
	next := func(round int64, output string) Action {
		return Action{
			Kind: ActTaskIntegrator, IDs: []string{stepWork(2, round)},
			Items: []string{TaskStart, roundItem(round), "cand-1", "rev-2"}, Tasks: []int64{2}, Output: output,
		}
	}
	rows := func(rounds ...store.IntegrateRound) Rows { return Rows{Epic: conflictEpic(), Rounds: rounds} }
	failed := func(round int64, failure, signature string) store.IntegrateRound {
		return signedRound(recordedRound(round, RoundMerged, fmt.Sprintf("m%d", round), outcomeFailed, failure),
			signature)
	}
	ended := func(round int64, explanation, signature string) store.IntegrateRound {
		return signedRound(endedRound(round, explanation), signature)
	}
	restarted := ended(2, "the task integrator ended engine_restarted", RoundRestarted)
	node := batchNode("cand-1", conflictLeftOut(), true)
	cases := []decideCase{
		{"a clash ends the rounds, and the batch goes on", node, rows(recordedRound(1, RoundClash, "", "", "")),
			gateAtCandidate},
		{"a round that gave no verdict starts the next with why", node,
			rows(ended(1, "the task integrator ended failed: provider error", "end failed")),
			next(2, "round 1 gave no verdict: the task integrator ended failed: provider error")},
		{"a third failed round that differs from the earlier ones starts a fourth", node,
			rows(failed(1, "one", "gate lint exit 1"), failed(2, "two", "gate test exit 1"),
				failed(3, "three", "captures R1 failed")),
			next(4, "three")},
		{"a failed round whose gate fails as the round before's did, with other output, ends the rounds", node,
			rows(failed(1, "lint at m1 took 3.2s", "gate lint exit 1"),
				failed(2, "lint at m2 took 4.0s", "gate lint exit 1")),
			gateAtCandidate},
		{"a round that repeats an earlier round, not the one before, ends the rounds", node,
			rows(failed(1, "lint", "gate lint exit 1"), failed(2, "test", "gate test exit 1"),
				failed(3, "lint again", "gate lint exit 1")),
			gateAtCandidate},
		{"a round that gave no verdict as an earlier one did ends the rounds", node,
			rows(ended(1, "did not start: no worktree at /a/1", RoundNotStarted),
				ended(2, "did not start: no worktree at /a/2", RoundNotStarted)),
			gateAtCandidate},
		{"a restarted round between two repeated failures still ends the rounds", node,
			rows(failed(1, "lint", "gate lint exit 1"), restarted, failed(3, "lint", "gate lint exit 1")),
			gateAtCandidate},
		{"the round after a restart reads what the round before the restart met", node,
			rows(failed(1, "lint failed at m1", "gate lint exit 1"), restarted),
			next(3, "lint failed at m1")},
		{"two rounds in a row lost at a restart end the rounds", node,
			rows(ended(1, "the task integrator ended engine_restarted", RoundRestarted), restarted),
			gateAtCandidate},
		{"restarts that a failed round separates start the next round", node,
			rows(ended(1, "the task integrator ended engine_restarted", RoundRestarted),
				failed(2, "lint failed at m2", "gate lint exit 1"),
				ended(3, "the task integrator ended engine_restarted", RoundRestarted)),
			next(4, "lint failed at m2")},
		{"rounds with no signature never repeat", node,
			rows(failed(1, "lint", ""), failed(2, "lint", "")), next(3, "lint")},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestConflictIntegratorNothingComposedWaitsForItsRounds: a batch that composed nothing starts its conflicting task's
// round 1 before it ends failed, and once that round clashes the batch ends failed with the task's reason.
func TestConflictIntegratorNothingComposedWaitsForItsRounds(t *testing.T) {
	t.Parallel()
	cases := []decideCase{
		{
			"round 1 starts before the nothing-composed end",
			batchNode("base-1", conflictNothingComposed, true),
			Rows{Epic: conflictEpic()},
			Action{
				Kind:  ActTaskIntegrator,
				IDs:   []string{stepWork(1, 1)},
				Items: []string{TaskStart, "1", "base-1", "rev-1"},
				Tasks: []int64{1},
			},
		},
		{
			"a clash leaves nothing composed, and the batch ends failed",
			batchNode("base-1", conflictNothingComposed, true),
			Rows{Epic: conflictEpic(), Rounds: []store.IntegrateRound{
				{Path: batchPath, Attempt: 1, Task: 1, Round: 1, Step: stepWork(1, 1), Verdict: RoundClash},
			}},
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: "T1 conflicts with the base at b.go"},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestConflictIntegratorNextTaskStartsAtTheComposedCandidate: once a round composed its task, the batch's result lists it
// as composed, and the next conflicting task's round starts at the commit the composed task left the candidate on.
func TestConflictIntegratorNextTaskStartsAtTheComposedCandidate(t *testing.T) {
	t.Parallel()
	composedTwo := `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"},{"task":2,"commit":"m1"}],` +
		`"leftOut":[{"task":3,"reason":"T3 conflicts with the candidate at b.go","conflicts":["b.go"]}]}`
	cases := []decideCase{
		{"the next conflicting task starts round 1 at the composed commit", batchNode("m1", composedTwo, true),
			Rows{Epic: conflictEpic()},
			Action{
				Kind: ActTaskIntegrator, IDs: []string{stepWork(3, 1)}, Items: []string{TaskStart, "1", "m1", "rev-3"},
				Tasks: []int64{3},
			}},
	}
	checkDecisions(t, Integrate{}, cases)
}
