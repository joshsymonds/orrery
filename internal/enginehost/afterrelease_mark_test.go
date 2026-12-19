package enginehost

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// afterReleaseOfContract returns whether the evidence item of each contract Requirement is marked read after release, in
// contract order.
func afterReleaseOfContract(requirements []*v1.EpicRequirement) []bool {
	marks := make([]bool, 0, len(requirements))
	for _, requirement := range requirements {
		marks = append(marks, requirement.GetItem().GetAfterRelease())
	}
	return marks
}

// afterReleaseOfRows returns whether the evidence item of each stored Requirement is marked read after release, in
// contract order.
func afterReleaseOfRows(requirements []store.ChangeRequirement) []bool {
	marks := make([]bool, 0, len(requirements))
	for _, requirement := range requirements {
		marks = append(marks, requirement.Item.AfterRelease)
	}
	return marks
}

// redNodeOf returns the node the epic's pinned workflow runs its red at: the node with id red, parsed from the pinned
// text the epic stored. It fails the test when the text does not parse or holds no such node.
func redNodeOf(t *testing.T, row store.ChangeRow) workflow.Node {
	t.Helper()
	flow, err := workflow.Parse("pinned/"+row.Workflow.Name+".yaml", []byte(row.Workflow.Text))
	if err != nil {
		t.Fatalf("parse pinned workflow %s: %v", row.Workflow.Name, err)
	}
	i := slices.IndexFunc(flow.Nodes, func(node workflow.Node) bool { return node.ID == "red" })
	if i < 0 {
		t.Fatalf("pinned workflow %s has no red node", row.Workflow.Name)
	}
	return flow.Nodes[i]
}

// TestAfterReleaseMarkReachesStoredRequirement creates an epic from a contract whose second Requirement's item is marked
// read after release. The mark reaches the create's reply, the stored Requirement and GetEpic's Requirement, and the first
// Requirement, whose item is not marked, stays unmarked in each.
func TestAfterReleaseMarkReachesStoredRequirement(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	repo := stepGitTestRepo(t)
	req := fullEpicRequest(repo, epicServiceID)
	req.Contract.Requirements[1].Item.AfterRelease = true
	want := []bool{false, true}

	stored := createEpicOK(t, st, client, req)
	if got := afterReleaseOfContract(stored.GetContract().GetRequirements()); !reflect.DeepEqual(got, want) {
		t.Fatalf("created epic's marks = %v, want %v", got, want)
	}

	row, err := st.Epic(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("store Epic: %v", err)
	}
	if got := afterReleaseOfRows(row.Requirements); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored marks = %v, want %v", got, want)
	}

	got := getEpicOK(t, client)
	if marks := afterReleaseOfContract(got.GetContract().GetRequirements()); !reflect.DeepEqual(marks, want) {
		t.Fatalf("GetEpic marks = %v, want %v", marks, want)
	}
}

// TestAfterReleaseMarkSkipsBaseRed creates an epic whose second Requirement's item is marked read after release, then
// decides its pinned workflow's red at the epic's base. The red starts the run of the first Requirement only, and ends
// passed once that run passed, without the marked Requirement's run. A base red that finds the first Requirement met
// records it met even though the marked Requirement has no red run there.
func TestAfterReleaseMarkSkipsBaseRed(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	repo := stepGitTestRepo(t)
	// This repository explicitly requests a pre-plan baseline.
	stepGitTestCommit(t, repo, map[string]string{
		".orrery/workflows/epic.yaml": "name: epic\nnodes:\n  - id: red\n    kind: evidence\n    at: base\n",
	})
	req := fullEpicRequest(repo, epicServiceID)
	req.Contract.Requirements[1].Item.AfterRelease = true
	createEpicOK(t, st, client, req)

	row, err := st.Epic(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("store Epic: %v", err)
	}
	decide := kinds.Evidence{}
	red := redNodeOf(t, row)
	if red.Kind != "evidence" || red.Settings == nil || red.Settings.At != "base" {
		t.Fatalf("red node = kind %q settings %+v, want an evidence node at base", red.Kind, red.Settings)
	}
	run := store.NodeRun{ID: "red-run", Path: red.ID, Kind: red.Kind, Attempt: 1, Revision: row.Base}
	node := kinds.Node{Def: red, Run: run}
	r1 := store.NodeWorkID(run.ID, run.Attempt, "R1")

	// Nothing has run: the red starts R1's run alone.
	started := kinds.Rows{Epic: row}
	want := kinds.Action{Kind: kinds.ActStart, IDs: []string{r1}, Items: []string{"R1"}}
	if got := decide.Decide(node, started); !reflect.DeepEqual(got, want) {
		t.Fatalf("Decide with nothing run = %+v, want %+v", got, want)
	}

	// R1's red passed and its refs are checked: the red ends passed, naming R1 alone.
	ran := kinds.Rows{
		Epic: row,
		Evidence: []store.EvidenceRun{{
			ID: r1, Item: "R1", Phase: evidence.PhaseRed, State: "ended", Passed: true,
		}},
	}
	node.Run.RefsChecked = true
	ended := kinds.Action{Kind: kinds.ActEnd, Outcome: "passed", Output: "R1 red: passed"}
	if got := decide.Decide(node, ran); !reflect.DeepEqual(got, ended) {
		t.Fatalf("Decide once R1 passed = %+v, want %+v", got, ended)
	}

	// R1's red holds at base without passing, and the marked Requirement has no red run there: R1 is met at base.
	holds := kinds.Rows{
		Epic: row,
		Evidence: []store.EvidenceRun{{
			ID: r1, Item: "R1", Phase: evidence.PhaseRed, State: "ended", Verdict: evidence.VerdictHolds,
		}},
	}
	if got := kinds.MetAtBase(node, holds); !reflect.DeepEqual(got, []string{"R1"}) {
		t.Fatalf("MetAtBase = %v, want [R1]", got)
	}
}
