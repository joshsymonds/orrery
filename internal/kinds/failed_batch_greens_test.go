package kinds

import (
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The revisions of the failed-batch tests: the epic's base, the candidate of the first batch, which passed and became
// the stored base, the candidate of the second, which failed, and the candidate of the third, which composed on the
// failed candidate and passed.
const (
	failedEpicBase  = "base-1"
	firstPassed     = "s-1"
	secondFailed    = "f-2"
	thirdPassed     = "s-3"
	failedBatchPath = "plan/S2/integrate"
)

// failedBatchEpic returns an epic whose Requirements R1, R2 and R3 each name an evidence item. T1 claims R1, T2 claims
// R2 and contributes to R1, and T3 claims R3, each claimed by the batch of its own integrate run. Its stored base is
// stored.
func failedBatchEpic(stored string) store.ChangeRow {
	return store.ChangeRow{
		Base:       failedEpicBase,
		StoredBase: stored,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "items are tracked", Item: evidenceItem("items are tracked")},
			{ID: "R2", Text: "the listener settles items", Item: evidenceItem("the listener settles items")},
			{ID: "R3", Text: "facts carry citations", Item: evidenceItem("facts carry citations")},
		},
		Tasks: []store.ChangeTask{
			{Seq: 1, Status: taskDone, Batch: "plan/S1/integrate", Requirements: []string{"R1"}},
			{
				Seq: 2, Status: taskDone, Batch: failedBatchPath, Requirements: []string{"R2"},
				Contributes: []string{"R1"},
			},
			{Seq: 3, Status: taskDone, Batch: "plan/S3/integrate", Requirements: []string{"R3"}},
		},
	}
}

// batchResultOf returns the result of an integrate run that composed task on base into candidate.
func batchResultOf(base, candidate string, task int64) string {
	seq := strconv.FormatInt(task, 10)
	return withPlanner(`{"base":"` + base + `","candidate":"` + candidate + `","composed":[{"task":` + seq +
		`,"commit":"c` + seq + `"}],"leftOut":[]}`)
}

// endedBatch returns the integrate run id at attempt 1 at path, ended with outcome at revision, whose batch composed
// task on base.
func endedBatch(id, path, outcome, base, revision string, task int64) store.NodeRun {
	return store.NodeRun{
		ID: id, Path: path, Kind: kindIntegrate, Attempt: 1, State: store.NodeEnded, Outcome: outcome,
		Revision: revision, Result: batchResultOf(base, revision, task),
	}
}

// batchCapture returns the ended capture of Requirement id by the integrate run run at attempt 1, judged as passed
// says.
func batchCapture(run, id string, passed bool) store.EvidenceRun {
	verdict := evidence.VerdictFails
	if passed {
		verdict = evidence.VerdictHolds
	}
	return store.EvidenceRun{
		ID: store.NodeWorkID(run, 1, "capture "+id), Item: id, Phase: evidence.PhaseGreen, State: runEnded,
		Verdict: verdict, Passed: passed,
	}
}

// Integration cannot prove Requirements. The later batch lands the failed batch's work,
// but neither batch's stray capture can establish green for a subsequent take main.
func TestFailedBatchLandsWithoutIntegrationProof(t *testing.T) {
	t.Parallel()
	rows := Rows{
		Epic: failedBatchEpic(thirdPassed),
		Runs: []store.NodeRun{
			endedBatch("int-1", "plan/S1/integrate", outcomePassed, failedEpicBase, firstPassed, 1),
			endedBatch("int-2", failedBatchPath, outcomeFailed, firstPassed, secondFailed, 2),
		},
		Evidence: []store.EvidenceRun{batchCapture("int-1", "R1", true), batchCapture("int-2", "R2", true)},
	}
	if got := IntegratedUnbuilt(rows); len(got) != 2 {
		t.Fatalf("missing claims before fix = %v, want R2 and R3", got)
	}
	rows.Runs = append(rows.Runs, endedBatch("int-3", "plan/S3/integrate", outcomePassed, secondFailed, thirdPassed, 3))
	if got := IntegratedUnbuilt(rows); len(got) != 0 {
		t.Fatalf("missing claims after fix = %v", got)
	}
	merge := takeNode("merge", withPlanner(`{"base":"s-3","origin":"upstream","merge":"merge"}`))
	merge.Run.RefsChecked = true
	act := (TakeMain{}).Decide(merge, rows)
	if act.Kind != ActAdvance || !strings.Contains(act.Output, "release proves R1, R2, R3") ||
		strings.Contains(act.Output, "green") {
		t.Errorf("merge after repair = %+v, want all proof deferred", act)
	}
}
