package kinds

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryWitnessRows is a passing integration at the stored base that reproduced R1 and skipped R3 with a reason.
func ordinaryWitnessRows() (Rows, store.NodeCheck) {
	run := batchNode(
		testRev,
		verifiedOne(
			Verification{
				Step:          "planner",
				Turn:          2,
				Gates:         []GateChoice{{Gate: "optional", Reason: "docs only"}},
				Reproductions: []ReproductionChoice{{Requirement: "R3", Reason: "unchanged test"}},
			},
		),
		true,
	).Run
	run.State, run.Outcome = store.NodeEnded, outcomePassed
	epic := reproEpic()
	epic.StoredBase = testRev
	check := failedCheck("repro R1")
	check.Revision = "overlay"
	check.Argv = epic.Requirements[0].Item.Capture
	check.Limit = epic.Requirements[0].Item.Limit
	check.Stdout = "expected red"
	return Rows{Epic: epic, Runs: []store.NodeRun{run}, Checks: []store.NodeCheck{check}}, check
}

func TestOrdinaryWitness(t *testing.T) {
	t.Parallel()
	rows, check := ordinaryWitnessRows()
	got, err := OrdinaryWitness(rows)
	facts, skips := got.Output, got.Skips
	want := fmt.Sprintf(
		"Reproduction R1 at %s with tests from %s on base %s (overlay overlay), argv %q, exit 1, stdout %q, stderr %q\n",
		check.ID,
		testRev,
		rows.Epic.Base,
		check.Argv,
		"expected red",
		"",
	)
	if err != nil || facts != want {
		t.Fatalf("OrdinaryWitness() = %q, %v; want %q", facts, err, want)
	}
	// Each skip reaches the reviewer as its own entry with its reason and the turn that chose it, and none is left
	// for the reviewer to dig out of the reproduction text.
	wantSkips := []PlannedSkip{
		{Kind: SkippedGate, Name: "optional", Reason: "docs only", By: "planner"},
		{Kind: SkippedReproduction, Name: "R3", Reason: "unchanged test", By: "planner"},
	}
	if !reflect.DeepEqual(skips, wantSkips) {
		t.Fatalf("skips %+v, want %+v", skips, wantSkips)
	}
	for label, edit := range map[string]func(*store.NodeCheck){
		"missing":          func(c *store.NodeCheck) { c.ID = "other" },
		"incomplete":       func(c *store.NodeCheck) { c.State = store.NodeRunning },
		"interrupted":      func(c *store.NodeCheck) { c.NotRun = store.LostAtRestart },
		"changed command":  func(c *store.NodeCheck) { c.Argv = []string{"another"} },
		"timeout":          func(c *store.NodeCheck) { c.TimedOut = true },
		"environment":      func(c *store.NodeCheck) { c.Exit = store.EnvironmentExit },
		"stopped":          func(c *store.NodeCheck) { c.Stopped = "cancelled by the owner" },
		"missing revision": func(c *store.NodeCheck) { c.Revision = "" },
		"limit mismatch":   func(c *store.NodeCheck) { c.Limit++ },
	} {
		rows.Checks[0] = check
		edit(&rows.Checks[0])
		if _, failure := OrdinaryWitness(rows); failure == nil {
			t.Errorf("accepted %s reproduction", label)
		}
	}
}

// TestOrdinaryWitnessIntegration: only a passing integration of the stored base that recorded the planner's choice
// can supply the reviewer's evidence.
func TestOrdinaryWitnessIntegration(t *testing.T) {
	t.Parallel()
	for label, edit := range map[string]func(*Rows){
		"old candidate":       func(r *Rows) { r.Runs[0].Revision = "old" },
		"missing revision":    func(r *Rows) { r.Runs[0].Revision, r.Epic.StoredBase = "", "" },
		"missing choice":      func(r *Rows) { r.Runs[0].Result = unverifiedOne },
		"unreadable result":   func(r *Rows) { r.Runs[0].Result = "not json" },
		"failed integration":  func(r *Rows) { r.Runs[0].Outcome = outcomeFailed },
		"running integration": func(r *Rows) { r.Runs[0].State = store.NodeRunning },
		"other kind":          func(r *Rows) { r.Runs[0].Kind = "build" },
		"no integration":      func(r *Rows) { r.Runs = nil },
	} {
		rows, _ := ordinaryWitnessRows()
		edit(&rows)
		if _, err := OrdinaryWitness(rows); err == nil {
			t.Errorf("accepted %s", label)
		}
	}
}

// TestOrdinaryWitnessNoEligibleTests: skip lines alone never stand in for a reproduction. With every test item
// skipped, or no pre-release test item at all, the independent reviewer would have nothing to inspect.
func TestOrdinaryWitnessNoEligibleTests(t *testing.T) {
	t.Parallel()
	for label, edit := range map[string]func(*Rows){
		"every test skipped": func(r *Rows) {
			r.Runs[0].Result = verifiedOne(Verification{Step: "planner", Turn: 2, Gates: []GateChoice{{Gate: "optional", Reason: "docs only"}}, Reproductions: []ReproductionChoice{
				{Requirement: "R1", Reason: "covered by the check gate"},
				{Requirement: "R3", Reason: "unchanged test"},
			}})
		},
		"no test items": func(r *Rows) {
			for i := range r.Epic.Requirements {
				r.Epic.Requirements[i].Item.Kind = evidence.KindCapture
				r.Epic.Requirements[i].Item.Tests = nil
			}
		},
		"only after-release tests": func(r *Rows) {
			for i := range r.Epic.Requirements {
				r.Epic.Requirements[i].Item.AfterRelease = true
			}
		},
	} {
		rows, _ := ordinaryWitnessRows()
		edit(&rows)
		if got, err := OrdinaryWitness(rows); err == nil {
			t.Errorf("accepted %s with facts %q and skips %+v", label, got.Output, got.Skips)
		}
	}
}

func TestOrdinaryWitnessRequiresGateOutputEvenForComposition(t *testing.T) {
	t.Parallel()
	rows, _ := ordinaryWitnessRows()
	epic := rows.Epic
	epic.DoneGates = []string{"verify"}
	epic.Gates = nil
	epic.ProofPin = &proof.Pin{Base: epic.Base, Repository: "repo", Host: "host", SHA256: "pin"}
	epic.Repository, epic.Host = "repo", "host"
	stages, err := proof.PinStages(epic.ProofPin, "object", []byte(`version=1
[[bindings]]
stage="integrate"
scope={required=true,phases=["suite"]}
checks=[{name="verify",phase="suite",argv=["tool","test"],limit=120}]
`))
	if err != nil {
		t.Fatal(err)
	}
	epic.ProofStages = stages
	if checks, err := OrdinaryGateChecks(store.EpicFlow{Epic: epic, Runs: rows.Runs}); err == nil {
		t.Fatalf("a binding alone supplied specialist evidence: %v", checks)
	}
}
