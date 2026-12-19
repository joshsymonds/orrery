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

// TestAfterReleaseNotBeforeBatch: a batch whose composed task claims a Requirement marked read after release and
// contributes to another marked one captures neither at its candidate, while the unmarked Requirement it claims is
// captured as before.
func TestAfterReleaseNotBeforeBatch(t *testing.T) {
	t.Parallel()
	epic := integrateEpic()
	epic.Requirements = []store.ChangeRequirement{
		{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")},
		{ID: "R3", Text: "the release is announced", Item: afterReleaseItem("the release is announced")},
	}
	epic.Tasks = []store.ChangeTask{batchTask(1, []string{"R1", "R2"}, []string{"R3"})}
	cases := []decideCase{
		{
			"a composed task's marked claim and contribution are not captured, its unmarked claim is",
			batchNode(testRev, composedOne(), false),
			Rows{Epic: epic, Checks: gatesPassed()},
			Action{Kind: ActCapture, IDs: []string{workID("capture R1")}, Items: []string{"R1"}},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestAfterReleaseNotBeforeRound: a task integrator's round whose task claims a Requirement marked read after release
// and contributes to another marked one captures neither at its commit, while the unmarked Requirement it claims is
// captured as before.
func TestAfterReleaseNotBeforeRound(t *testing.T) {
	t.Parallel()
	epic := conflictEpic()
	epic.Requirements = []store.ChangeRequirement{
		{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")},
		{ID: "R3", Text: "the release is announced", Item: afterReleaseItem("the release is announced")},
	}
	epic.Tasks[0].Requirements = []string{"R1"}
	epic.Tasks[1].Requirements = []string{"R2", "R1"}
	epic.Tasks[1].Contributes = []string{"R3"}
	run := batchNode("cand-1", unverifiedConflict, true)
	id := VerifyID(run.Run, 2, 1)
	merged := []store.IntegrateRound{recordedRound(1, RoundMerged, "m1", "", "")}
	chosen := withRecorded(unverifiedConflict, &Verification{Step: "v"}, []RoundVerification{{
		Task: 2, Round: 1, Verification: Verification{Step: id, Gates: []GateChoice{
			{Gate: "just check", Run: true, Reason: "code changed"}, {Gate: "just lint", Run: false, Reason: "x"},
		}},
	}})
	cases := []decideCase{
		{
			"a round's marked claim and contribution are not captured, its unmarked claim is",
			batchNode("cand-1", chosen, true),
			Rows{
				Epic:   epic,
				Rounds: merged,
				Checks: []store.NodeCheck{{ID: roundWork("done 1"), State: store.NodeEnded}},
			},
			Action{Kind: ActCapture, IDs: []string{roundWork("capture R1")}, Items: []string{"R1"}, Revision: "m1"},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}

// TestAfterReleaseNotBeforeScope: the scope a batch's verification settles leaves out a Requirement marked read after
// release, and so do the floor and the fallback of a batch and of a round, while the unmarked Requirements stay in.
func TestAfterReleaseNotBeforeScope(t *testing.T) {
	t.Parallel()
	epic := notBeforeScopeEpic()
	run := batchNode(testRev, unverifiedOne, false).Run
	t.Run("only due tests enter reproduction", func(t *testing.T) {
		e := notBeforeScopeEpic()
		for i := range e.Requirements {
			e.Requirements[i].Item.Kind = evidence.KindTest
		}
		rows := Rows{Epic: e}
		scope := VerifyScopeOf(run, rows, 0)
		if !reflect.DeepEqual(scope.Tests, []string{"R1", "R4"}) || len(ReproductionFacts(rows)) != 4 {
			t.Fatal(scope, ReproductionFacts(rows))
		}
		for _, v := range []Verification{{}, FallbackVerification("v", "missing", verifyGates(), scope), {Reproductions: []ReproductionChoice{{Requirement: "R2", Run: true, Reason: "requested"}}}} {
			if got := requirementIDs(v.reproductionTests(e.Requirements)); !reflect.DeepEqual(got, scope.Tests) {
				t.Fatal(got)
			}
		}
	})
	t.Run("a batch's floor and fallback leave a marked claim out", func(t *testing.T) {
		t.Parallel()
		got := VerifyScopeOf(run, Rows{Epic: epic}, 0)
		want := VerifyScope{Items: []string{"R1", "R4"}, Floor: []string{"R1"}, Fallback: []string{"R1"}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("batch scope = %+v, want %+v", got, want)
		}
	})
	t.Run("a round's floor and fallback leave a marked claim out", func(t *testing.T) {
		t.Parallel()
		got := VerifyScopeOf(run, Rows{Epic: epic}, 2)
		want := VerifyScope{
			Items: []string{"R1", "R4"}, Floor: []string{"R1", "R4"}, Fallback: []string{"R1", "R4"}, Round: true,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round scope = %+v, want %+v", got, want)
		}
	})
}

// TestAfterReleaseNotBeforeChoice: a verification choice that names a Requirement marked read after release captures
// nothing for it, and a fallback captures none, while the unmarked Requirement the choice names is captured as before.
func TestAfterReleaseNotBeforeChoice(t *testing.T) {
	t.Parallel()
	scope := VerifyScopeOf(batchNode(testRev, unverifiedOne, false).Run, Rows{Epic: notBeforeScopeEpic()}, 0)
	t.Run("a verification choice naming a marked Requirement captures nothing for it", func(t *testing.T) {
		t.Parallel()
		end := VerifyEnd{Step: "v", Done: true, Return: `{"gates":[],"requirements":[` +
			`{"requirement":"R2","capture":true,"reason":"the release rewrote it"},` +
			`{"requirement":"R4","capture":true,"reason":"lint reads it"}]}`}
		got := SettleVerification(end, verifyGates(), scope)
		wantRequirements := []RequirementChoice{
			{Requirement: "R1", Capture: true, Floor: FloorClaimed},
			{Requirement: "R4", Capture: true, Reason: "lint reads it"},
		}
		if !reflect.DeepEqual(got.Requirements, wantRequirements) {
			t.Errorf("requirements = %+v, want %+v", got.Requirements, wantRequirements)
		}
		wantIgnored := []string{"Requirement R2, which is not a Requirement of the epic that names an evidence item"}
		if !reflect.DeepEqual(got.Ignored, wantIgnored) {
			t.Errorf("ignored = %q, want %q", got.Ignored, wantIgnored)
		}
	})
	t.Run("a fallback captures no marked Requirement", func(t *testing.T) {
		t.Parallel()
		got := FallbackVerification("v", "the return does not decode", verifyGates(), scope)
		want := []RequirementChoice{
			{Requirement: "R1", Capture: true, Floor: FloorFallback},
			{Requirement: "R4", Capture: false, Floor: FloorFallback},
		}
		if !reflect.DeepEqual(got.Requirements, want) {
			t.Errorf("requirements = %+v, want %+v", got.Requirements, want)
		}
	})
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
