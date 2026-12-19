package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// ActAdvance is the composition proof boundary, not permission to move a ref.
func TestTakeMainUnifiedCheck(t *testing.T) {
	t.Parallel()
	node := takeNode("merged", `{"base":"base","origin":"merged","merge":"merged"}`)
	node.Run.RefsChecked = true
	node.Run.Result = withPlanner(node.Run.Result)
	policy := []byte(`version=1
[[bindings]]
stage="take_main"
scope={required=true,phases=["suite"]}
checks=[{name="verify",phase="suite",argv=["tool","test"],limit=120}]
`)
	pin := &proof.Pin{Base: "base", Repository: "repo", Host: "host", SHA256: "pin"}
	stages, err := proof.PinStages(pin, "object", policy)
	if err != nil {
		t.Fatal(err)
	}
	epic := store.ChangeRow{
		ID:          "epic",
		Phase:       "building",
		Base:        "base",
		StoredBase:  "base",
		Host:        "host",
		Repository:  "repo",
		ProofPin:    pin,
		ProofStages: stages,
		DoneGates:   []string{"verify"},
	}
	decide := func(row store.ChangeRow) Action { return (TakeMain{}).Decide(node, Rows{Epic: row}) }
	if got := decide(epic); got.Kind != ActAdvance {
		t.Errorf("starting duplicate command before mandatory proof: %+v", got)
	}
	// An output duty needs an actual check on this attempt, even when the
	// composition binding separately requires proof of the same phase.
	for _, stage := range []string{reviewers.StageEpic, reviewers.StageRelease} {
		row := epic
		row.Reviewers = []reviewers.Reviewer{{Enabled: true, Stage: []string{stage}, GateOutput: true}}
		if got := decide(
			row,
		); got.Kind != ActStart ||
			got.IDs[0] != store.NodeWorkID(node.Run.ID, node.Run.Attempt, donePart(0)) {
			t.Errorf("%s specialist has no command output: %+v", stage, got)
		}
	}
	// Review preparation reads cost samples even when no specialist needs
	// output. A passed composition has no command sample to measure. The
	// review must still require a receipt for any unbound gate.
	run := node.Run
	run.State, run.Outcome = store.NodeEnded, outcomePassed
	choice := SettlePlannedVerification(plannedTurn(),
		`{"gates":[{"gate":"verify","run":true,"reason":"suite"}]}`,
		[]DoneGate{{Name: "verify"}}, VerifyScopeOf(run, Rows{Epic: epic}, 0))
	run.Result = withRecorded(run.Result, &choice, nil)
	flow := store.EpicFlow{Epic: epic, Runs: []store.NodeRun{run}}
	flow.Epic.Base, flow.Epic.StoredBase = "merged", "merged"
	if got, err := OrdinaryGateChecks(flow); err != nil || len(got) != 0 {
		t.Errorf("composition should leave no command sample: %v, %v", got, err)
	}
	flow.Epic.DoneGates = []string{"verify", "other"}
	if _, err := OrdinaryGateChecks(flow); err == nil {
		t.Error("accepted missing opaque command")
	}
	flow.Epic.DoneGates = []string{"verify"}
	flow.Epic.Reviewers = []reviewers.Reviewer{{Enabled: true, Stage: []string{reviewers.StageEpic}, GateOutput: true}}
	if _, err := OrdinaryGateChecks(flow); err == nil {
		t.Error("accepted a composition as specialist output")
	}
	check := passedCheck("done 1")
	check.Path, check.Epic, check.Revision, check.Gate = run.Path, epic.ID, run.Revision, "verify"
	check.Stdout = "merged suite"
	flow.Checks = []store.NodeCheck{check}
	if got, err := OrdinaryGateChecks(flow); err != nil || len(got) != 1 || got[0].Stdout != check.Stdout {
		t.Errorf("missing specialist output: %+v, %v", got, err)
	}
	flow.Epic.Reviewers = nil
	flow.Checks[0].Exit = 1
	if _, err := OrdinaryGateChecks(flow); err == nil {
		t.Error("composition masked a failed command started on this attempt")
	}
	// An extra opaque gate keeps its original work identity.
	extra := epic
	extra.DoneGates = []string{"verify", "other"}
	if got := decide(
		extra,
	); got.Kind != ActStart || got.Items[0] != "other" ||
		got.IDs[0] != store.NodeWorkID(node.Run.ID, node.Run.Attempt, donePart(1)) {
		t.Errorf("opaque gate: %+v", got)
	}
	for _, edit := range []func(*store.ChangeRow){
		func(e *store.ChangeRow) { e.ProofStages = nil },
		func(e *store.ChangeRow) { e.Gates = []store.EpicGate{{Name: "verify", Argv: []string{"other"}}} },
		func(e *store.ChangeRow) { e.Base = "moved" },
		func(e *store.ChangeRow) { e.ProofPin = nil },
	} {
		row := epic
		edit(&row)
		if got := decide(row); got.Kind != ActStart || got.Items[0] != "verify" {
			t.Errorf("lost command: %+v", got)
		}
	}
}
