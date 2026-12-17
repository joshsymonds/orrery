package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ActAdvance is the composition proof boundary, not permission to move a ref.
func TestTakeMainUnifiedCheck(t *testing.T) {
	t.Parallel()
	node := takeNode("merged", `{"base":"base","origin":"merged","merge":"merged"}`)
	node.Run.RefsChecked = true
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
