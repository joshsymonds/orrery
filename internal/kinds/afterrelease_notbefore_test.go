package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// headNode returns an evidence node at head, which is not at base, at revision: the test run at attempt 1.
func headNode(revision string) Node {
	node := nodeWith(revision, false)
	node.Def = workflow.Node{Settings: &workflow.Settings{At: "head"}}
	return node
}

func TestAfterReleaseNotBeforeScope(t *testing.T) {
	t.Parallel()
	rows := Rows{Epic: notBeforeScopeEpic()}
	for i := range rows.Epic.Requirements {
		rows.Epic.Requirements[i].Item.Kind = evidence.KindTest
	}
	run := batchNode(testRev, unverifiedOne, false).Run
	scope := VerifyScopeOf(run, rows, 0)
	if !reflect.DeepEqual(scope.Tests, []string{"R1", "R4"}) {
		t.Fatal(scope)
	}
	if got := VerifyScopeOf(run, rows, 2); !reflect.DeepEqual(got, VerifyScope{Round: true}) {
		t.Fatal(got)
	}
	choice := SettlePlannedVerification(
		plannedTurn(),
		`{"gates":[],"reproductions":[{"requirement":"R2","run":true,"reason":"requested"}]}`,
		nil,
		scope,
	)
	if !reflect.DeepEqual(choice.Ignored, []string{"reproduction outside the batch test items: R2"}) {
		t.Fatal(choice)
	}
	rows.Checks = gatesPassed()
	run.Result = verifiedOne(choice)
	act := (Integrate{}).Decide(Node{Run: run}, rows)
	if act.Kind != ActRepro || !reflect.DeepEqual(act.Items, scope.Tests) {
		t.Fatalf("unexpected reproductions: %+v", act)
	}
}

// TestAfterReleaseNotBeforeEvidenceNode: an evidence node that is not at base starts no run for a Requirement marked
// read after release, starts the run of an unmarked one as before, and ends passed when every item it would run is
// marked.
func TestAfterReleaseNotBeforeEvidenceNode(t *testing.T) {
	t.Parallel()
	plain := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	marked := store.ChangeRequirement{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")}
	cases := []decideCase{
		{
			"a node not at base starts a run for an unmarked Requirement only",
			headNode(testRev),
			Rows{Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{plain, marked}}},
			Action{Kind: ActStart, IDs: []string{workID("R1")}, Items: []string{"R1"}},
		},
		{
			"a node not at base whose every item is marked ends passed with the note",
			headNode(testRev),
			Rows{Epic: store.ChangeRow{Requirements: []store.ChangeRequirement{marked}}},
			Action{
				Kind: ActEnd, Outcome: outcomePassed,
				Output: "every Requirement's evidence item is read after release, so none runs before release",
			},
		},
	}
	checkDecisions(t, Evidence{}, cases)
}

// TestAfterReleaseNotBeforeReleaseCandidate: an evidence node that a release decides at its candidate, before the
// release's steps run, starts no run for a Requirement marked read after release, and starts the run of an unmarked
// one.
func TestAfterReleaseNotBeforeReleaseCandidate(t *testing.T) {
	t.Parallel()
	epic := releasingEpic(releaseStep("tag the release", "delete the tag"))
	epic.Requirements = []store.ChangeRequirement{
		{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")},
	}
	cases := []decideCase{
		{
			"a release candidate before its steps starts an unmarked Requirement only",
			headNode("cand-1"),
			Rows{Epic: epic, Releases: []store.ReleaseRun{candidateRun(1, "cand-1")}},
			Action{Kind: ActStart, IDs: []string{workID("R1")}, Items: []string{"R1"}},
		},
	}
	checkDecisions(t, Evidence{}, cases)
}

// TestAfterReleaseNotBeforeAfterRelease: once a release's steps and judge have passed, the after-release check starts
// for the Requirement marked read after release, as before, while an evidence node at head that runs before the release
// starts no run for it.
func TestAfterReleaseNotBeforeAfterRelease(t *testing.T) {
	t.Parallel()
	epic := releasingEpic(releaseStep("tag the release", "delete the tag"))
	epic.Requirements = []store.ChangeRequirement{
		afterReleaseRequirement(),
		{ID: "R2", Text: "the suite passes", Item: evidenceItem("the suite passes")},
	}
	judged := []store.ReleaseRun{candidateRun(1, "cand-1"), passedStep(1), judgeRun(true, "")}
	checkDecisions(t, Release{}, []decideCase{{
		"the judged release starts the after-release check of the marked Requirement",
		releaseNode(1, "", ""),
		Rows{Epic: epic, Releases: judged, Review: releaseFrozen()},
		Action{
			Kind: ActAfterRelease, IDs: []string{attemptWorkID(1, "after release R1")},
			Items: afterReleaseItems("cand-1"),
		},
	}})
	checkDecisions(t, Evidence{}, []decideCase{{
		"the node at head before the release starts the unmarked Requirement only",
		headNode("cand-1"),
		Rows{Epic: epic},
		Action{Kind: ActStart, IDs: []string{workID("R2")}, Items: []string{"R2"}},
	}})
}

// notBeforeScopeEpic returns an epic whose Requirements R1 and R4 name items and are not marked, and whose R2 is marked
// read after release. Its task T1 claims R1 and R2, and its task T2 claims R4 and R2, so the batch that composes T1 and
// the round of T2 each touch the marked R2.
func notBeforeScopeEpic() store.ChangeRow {
	epic := integrateEpic()
	epic.Requirements = []store.ChangeRequirement{
		{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")},
		{ID: "R4", Text: "lint is clean", Item: evidenceItem("lint is clean")},
	}
	epic.Tasks = []store.ChangeTask{
		batchTask(1, []string{"R1", "R2"}, nil),
		batchTask(2, []string{"R4", "R2"}, nil),
	}
	return epic
}
