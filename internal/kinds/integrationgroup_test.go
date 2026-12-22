package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// groupFailedBatch is the path of an earlier integrate run that ended failed in the integration group cases.
const groupFailedBatch = "plan/S9/integrate"

// grouped returns task seq of integration group 1 with status, claimed by batch.
func grouped(seq int64, status, batch string) store.ChangeTask {
	return store.ChangeTask{
		Seq: seq, Status: status, Batch: batch, IntegrationGroup: 1,
		Build: store.TaskBuild{Revision: "rev"},
	}
}

// groupRun returns the ended integrate run at groupFailedBatch with outcome, at revision, whose result is composed on base and
// composed tasks, given as JSON entries.
func groupRun(outcome, revision, composed string) store.NodeRun {
	const base = "base-1"
	const path = groupFailedBatch
	return store.NodeRun{
		ID: "run " + path, Path: path, Kind: kindIntegrate, State: runEnded, Outcome: outcome, Revision: revision,
		Result: `{"base":"` + base + `","candidate":"` + revision + `","composed":[` + composed + `],"leftOut":[]}`,
	}
}

// groupPair is the composed entries of tasks 1 and 2.
const groupPair = `{"task":1,"commit":"c1"},{"task":2,"commit":"c2"}`

// TestIntegrationGroupBatchTakesWholeGroups: a batch takes a done task of a group only once every peer is done, or its
// work is already carried by a batch. An unrelated done task never waits for the group.
func TestIntegrationGroupBatchTakesWholeGroups(t *testing.T) {
	t.Parallel()
	unrelated := store.ChangeTask{Seq: 3, Status: taskDone}
	failed := groupRun(outcomeFailed, "bad", groupPair)
	passed := groupRun(outcomePassed, "good", groupPair)
	cases := []struct {
		name  string
		tasks []store.ChangeTask
		runs  []store.NodeRun
		want  []int64
	}{
		{
			name:  "a peer that still builds holds the first contribution",
			tasks: []store.ChangeTask{grouped(1, taskDone, ""), grouped(2, taskOpen, ""), unrelated},
			want:  []int64{3},
		},
		{
			name:  "the whole group is taken once its peers are done",
			tasks: []store.ChangeTask{grouped(1, taskDone, ""), grouped(2, taskDone, ""), unrelated},
			want:  []int64{1, 2, 3},
		},
		{
			name: "a split peer is replaced by its descendants",
			tasks: []store.ChangeTask{
				grouped(1, taskDone, ""), grouped(2, store.TaskSplit, ""), grouped(4, taskDone, ""),
				grouped(5, taskOpen, ""), unrelated,
			},
			want: []int64{3},
		},
		{
			name: "every descendant done completes the group",
			tasks: []store.ChangeTask{
				grouped(1, taskDone, ""), grouped(2, store.TaskSplit, ""), grouped(4, taskDone, ""),
				grouped(5, taskDone, ""),
			},
			want: []int64{1, 4, 5},
		},
		{
			name:  "a peer that ended as a gap holds the contribution",
			tasks: []store.ChangeTask{grouped(1, taskDone, ""), grouped(2, taskGap, ""), unrelated},
			want:  []int64{3},
		},
		{
			name:  "a corrected peer joins the contribution a failed batch composed",
			tasks: []store.ChangeTask{grouped(1, taskDone, groupFailedBatch), grouped(2, taskDone, "")},
			runs:  []store.NodeRun{failed},
			want:  []int64{2},
		},
		{
			name:  "a late correction joins the peer that landed",
			tasks: []store.ChangeTask{grouped(1, taskDone, groupFailedBatch), grouped(2, taskDone, "")},
			runs:  []store.NodeRun{passed},
			want:  []int64{2},
		},
		{
			name:  "a task of another group is not a peer",
			tasks: []store.ChangeTask{grouped(1, taskDone, ""), {Seq: 2, Status: taskOpen, IntegrationGroup: 2}},
			want:  []int64{1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			act := Integrate{}.Decide(
				batchNode("", "", false),
				Rows{Epic: store.ChangeRow{Tasks: tc.tasks}, Runs: tc.runs},
			)
			if act.Kind != ActPrepare || !reflect.DeepEqual(act.Tasks, tc.want) {
				t.Errorf("Decide() = %+v, want a prepare of %v", act, tc.want)
			}
		})
	}
}

// groupBatchNode returns the integrate run at batchPath on candidate cand-1 whose composed entries and leftOut entries
// are given, with a planner selection for the batch and task 2's first round.
func groupBatchNode(composed, leftOut string) Node {
	return batchNode("cand-1", withPlanner(
		`{"base":"base-1","candidate":"cand-1","composed":[`+composed+`],"leftOut":[`+leftOut+`]}`, [2]int64{2, 1},
	), true)
}

// groupEpic returns integrateEpic with tasks in place of its own.
func groupEpic(tasks ...store.ChangeTask) store.ChangeRow {
	epic := integrateEpic()
	epic.Tasks = tasks
	return epic
}

// TestIntegrationGroupIncompleteCandidateFails: a candidate that holds a contribution without its whole group ends
// failed with the peer it lacks, before any gate starts and whatever its gates said, and never advances.
func TestIntegrationGroupIncompleteCandidateFails(t *testing.T) {
	t.Parallel()
	const (
		one      = `{"task":1,"commit":"c1"}`
		conflict = `{"task":2,"reason":"T2 conflicts with the candidate at b.go","conflicts":["b.go"]}`
		wrongFor = `{"task":2,"reason":"T2 was built on base-0, not on the batch base base-1"}`
	)
	peers := []store.ChangeTask{grouped(1, taskDone, batchPath), grouped(2, taskDone, batchPath)}
	reopened := []store.ChangeTask{grouped(1, taskDone, groupFailedBatch), grouped(2, taskOpen, ""), {
		Seq: 3, Status: taskDone, Batch: batchPath,
	}}
	below := groupRun(outcomeFailed, "bad", groupPair)
	onBelow := batchNode("cand-1", withPlanner(
		`{"base":"bad","candidate":"cand-1","composed":[{"task":3,"commit":"c3"}],"leftOut":[]}`), true)
	onMerged := batchNode("cand-1", withPlanner(
		`{"base":"merged","joined":"bad","candidate":"cand-1","composed":[{"task":3,"commit":"c3"}],"leftOut":[]}`,
	), true)
	gates := []store.NodeCheck{passedCheck("done 1"), passedCheck("done 2")}
	cases := []struct {
		name string
		node Node
		rows Rows
	}{
		{"a peer claimed outside this candidate", groupBatchNode(one, ""), Rows{
			Epic: groupEpic(grouped(1, taskDone, batchPath), grouped(2, taskDone, groupFailedBatch)),
			Runs: []store.NodeRun{below}, Checks: gates,
		}},
		{"a peer left out for its base", groupBatchNode(one, wrongFor), Rows{Epic: groupEpic(peers...)}},
		{"a peer whose rounds clashed", groupBatchNode(one, conflict), Rows{
			Epic: groupEpic(peers...), Rounds: []store.IntegrateRound{recordedRound(1, RoundClash, "", "", "")},
		}},
		{"a retry of a candidate whose peer was sent back", groupBatchNode(groupPair, ""), Rows{
			Epic: groupEpic(grouped(1, taskDone, batchPath), grouped(2, taskOpen, "")), Checks: gates,
		}},
		{"unrelated work on a failed candidate whose peer was sent back", onBelow, Rows{
			Epic: groupEpic(reopened...), Runs: []store.NodeRun{below}, Checks: gates,
		}},
		{"unrelated work on a failed candidate merged with a moved base", onMerged, Rows{
			Epic: groupEpic(reopened...), Runs: []store.NodeRun{below}, Checks: gates,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			act := Integrate{}.Decide(tc.node, tc.rows)
			if act.Kind != ActEnd || act.Outcome != outcomeFailed ||
				!strings.HasPrefix(act.Output, "T1 integrates only together with T2, ") {
				t.Errorf("Decide() = %+v, want ended failed naming the peer T2", act)
			}
		})
	}
}

// TestIntegrationGroupConflictingPeerGoesFirst: a peer left out for a conflict still gets its integrator rounds, and
// before an unrelated conflicting task, whose round would otherwise be gated on a candidate that lacks the peer.
func TestIntegrationGroupConflictingPeerGoesFirst(t *testing.T) {
	t.Parallel()
	node := groupBatchNode(
		`{"task":1,"commit":"c1"}`,
		`{"task":3,"reason":"T3 conflicts","conflicts":["c.go"]},{"task":4,"reason":"T4 conflicts","conflicts":["b.go"]}`,
	)
	rows := Rows{Epic: groupEpic(
		grouped(1, taskDone, batchPath), store.ChangeTask{Seq: 3, Status: taskDone, Batch: batchPath},
		grouped(4, taskDone, batchPath),
	)}
	act := Integrate{}.Decide(node, rows)
	if act.Kind != ActTaskIntegrator || !reflect.DeepEqual(act.Tasks, []int64{4}) {
		t.Errorf("Decide() = %+v, want round 1 of the peer T4", act)
	}
}

// TestIntegrationGroupLetsStartedWorkEnd: a gate already running on a candidate whose peer was sent back is waited for
// before the batch fails.
func TestIntegrationGroupLetsStartedWorkEnd(t *testing.T) {
	t.Parallel()
	rows := Rows{
		Epic:   groupEpic(grouped(1, taskDone, batchPath), grouped(2, taskOpen, "")),
		Checks: []store.NodeCheck{runningCheck("done 1")},
	}
	if act := (Integrate{}).Decide(groupBatchNode(groupPair, ""), rows); act.Kind != ActNone {
		t.Errorf("Decide() = %+v, want none while the gate runs", act)
	}
}

// TestIntegrationGroupCompleteCandidateAdvances: a candidate that holds the whole group, one peer composed now and the
// other by the failed batch it builds on, passes its gates and advances.
func TestIntegrationGroupCompleteCandidateAdvances(t *testing.T) {
	t.Parallel()
	node := batchNode("cand-1", withPlanner(
		`{"base":"bad","candidate":"cand-1","composed":[{"task":2,"commit":"c2"}],"leftOut":[]}`), true)
	rows := Rows{
		Epic:   groupEpic(grouped(1, taskDone, groupFailedBatch), grouped(2, taskDone, batchPath)),
		Runs:   []store.NodeRun{groupRun(outcomeFailed, "bad", `{"task":1,"commit":"c1"}`)},
		Checks: []store.NodeCheck{passedCheck("done 1"), passedCheck("done 2")},
	}
	if act := (Integrate{}).Decide(node, rows); act.Kind != ActAdvance {
		t.Errorf("Decide() = %+v, want an advance", act)
	}
}

func TestIntegrationGroupConsumerWaitsForCorrection(t *testing.T) {
	t.Parallel()
	consumer := store.ChangeTask{Seq: 3, Status: taskOpen, DependsOn: []int64{1}}
	rows := Rows{
		Epic: groupEpic(grouped(1, taskDone, groupFailedBatch), grouped(2, taskOpen, ""), consumer),
		Runs: []store.NodeRun{groupRun(outcomeFailed, "bad", groupPair)}, Stranded: []int64{1},
	}
	if act, waiting := awaitDependencies(consumer, rows); !waiting || act.Kind != ActNone {
		t.Fatalf("consumer should wait quietly during correction: %+v", act)
	}
	rows.Epic.Tasks[1].Status = taskDone
	if act, waiting := awaitDependencies(consumer, rows); !waiting || act.Kind != ActNone {
		t.Fatalf("consumer should wait while the finished correction awaits composition: %+v", act)
	}
	rows.Epic.Tasks[1].Status = taskGap
	if act, waiting := awaitDependencies(consumer, rows); !waiting || act.Kind != ActWake {
		t.Fatalf("lost peer needs recovery: %+v", act)
	}
}
