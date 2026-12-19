package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

var _ Kind = TakeMain{}

// takeNode returns the take main run of the test run at attempt 1, at revision with result.
func takeNode(revision, result string) Node {
	return Node{Run: store.NodeRun{
		ID: testRunID, Path: store.TakeMainPath(1), Kind: kindTakeMain, Attempt: 1, Revision: revision, Result: result,
	}}
}

// The Results a take main run records before it has a merge commit: a merge that conflicts at a.go and b.go, that
// merge once its resolver gave no commit, and a stored base that already holds origin's commit.
const (
	takeConflicted = `{"base":"base-1","branch":"main","origin":"origin-1","conflicts":["a.go","b.go"]}`
	takeUnresolved = `{"base":"base-1","branch":"main","origin":"origin-1","conflicts":["a.go","b.go"],` +
		`"error":"the resolver could not finish the merge: both sides rewrite a.go"}`
	takeContained = `{"base":"base-1","branch":"main","origin":"origin-1","contained":true}`
)

// TestTakeMainDecidesARunWithNoMergeCommit: a run with no result is prepared, waits while its epic is paused, and ends
// failed with the phase's refusal once its epic is in release or a final phase. A result with an error ends the run
// failed with the error and the conflicted paths, one already contained ends it passed, and a merge that conflicts
// starts its resolver step, waits for it while it runs, and records it once it has ended.
func TestTakeMainDecidesARunWithNoMergeCommit(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: "epic-take", Phase: "building", StoredBase: "base-1"}
	paused, releasing := epic, epic
	paused.Paused = true
	releasing.Phase = store.PhaseReleasing
	step := TakeMainStepID(takeNode("", takeConflicted).Run)
	cases := []struct {
		name   string
		result string
		rows   Rows
		want   Action
	}{
		{"no result", "", Rows{Epic: epic}, Action{Kind: ActPrepare}},
		{"no result, paused", "", Rows{Epic: paused}, Action{Kind: ActNone}},
		{"no result, releasing", "", Rows{Epic: releasing}, Action{
			Kind: ActEnd, Outcome: outcomeFailed, Output: store.TakeMainRefusal("epic-take", store.PhaseReleasing),
		}},
		{
			"unresolved",
			takeUnresolved,
			Rows{Epic: epic},
			Action{
				Kind:    ActEnd,
				Outcome: outcomeFailed,
				Output:  "the resolver could not finish the merge: both sides rewrite a.go; the merge conflicts at a.go, b.go",
			},
		},
		{
			"contained",
			takeContained,
			Rows{Epic: epic},
			Action{
				Kind:    ActEnd,
				Outcome: outcomePassed,
				Output: "origin's main at origin-1 is already in the stored base base-1, so there was nothing to merge and " +
					"nothing moved",
			},
		},
		{"conflicted", takeConflicted, Rows{Epic: epic}, Action{
			Kind: ActResolve, IDs: []string{step}, Items: []string{ResolveStart},
		}},
		{"conflicted, paused", takeConflicted, Rows{Epic: paused}, Action{Kind: ActNone}},
		{"resolver running", takeConflicted, Rows{Epic: epic, Steps: []store.StepRow{{ID: step}}}, Action{
			Kind: ActNone,
		}},
		{"resolver ended", takeConflicted, Rows{Epic: paused, Steps: []store.StepRow{{ID: step, End: "done"}}}, Action{
			Kind: ActResolve, IDs: []string{step}, Items: []string{ResolveRecord},
		}},
	}
	for _, tc := range cases {
		if got := (TakeMain{}).Decide(takeNode("", tc.result), tc.rows); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Decide = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestTakingMainReadsARunningTakeMainRun: only a running take main run counts, whatever the epic's other runs are.
func TestTakingMainReadsARunningTakeMainRun(t *testing.T) {
	t.Parallel()
	ended := []store.NodeRun{
		{Path: "plan", Kind: "plan", State: store.NodeRunning},
		{Path: store.TakeMainPath(1), Kind: kindTakeMain, State: store.NodeEnded},
	}
	if TakingMain(ended) {
		t.Errorf("TakingMain = true with the take main run ended")
	}
	running := []store.NodeRun{
		ended[0], ended[1], {Path: store.TakeMainPath(2), Kind: kindTakeMain, State: store.NodeRunning},
	}
	if !TakingMain(running) {
		t.Errorf("TakingMain = false with a take main run running")
	}
}

func TestTakeMainCaptureRetries(t *testing.T) {
	t.Parallel()
	lost := lostCapture("capture R1")
	node := checkedMerge()
	checkDecisions(t, TakeMain{}, []decideCase{
		{"retry the lost capture", node, restingRows(gatesPassed(), lost),
			Action{Kind: ActCapture, IDs: []string{workID("capture R1 rerun")}, Items: []string{"R1"}}},
		{"wait for the retry", node, restingRows(gatesPassed(), lost, runningCapture("capture R1 rerun")),
			Action{Kind: ActNone}},
		{
			"a second loss stalls",
			node,
			restingRows(gatesPassed(), lost, lostCapture("capture R1 rerun")),
			Action{
				Kind:    ActEnd,
				Outcome: outcomeFailed,
				Output:  "R1 capture failed: not captured: lost at a restart; " + lostStallOf("capture R1"),
			},
		},
		{
			"a passed retry preserves green",
			node,
			restingRows(gatesPassed(), lost, greenCapture("capture R1 rerun", true)),
			Action{Kind: ActAdvance, Output: mergedLine + "R1 green\nR2 not yet green\nR3 not yet green"},
		},
	})
}
