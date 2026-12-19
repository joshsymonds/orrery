package main

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestWithdrawnPeerRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate"})
	a, b := peers[0], peers[1]
	members := []string{"selected-lint", "selected-race", "selected-sockets"}
	a.placement.coverage = map[string][]string{"go-selected": members}
	if err := a.driver.RunBinding(ctx, a.a, a.spec, a.binding, *a.pin, "", members, nil); err != nil {
		t.Fatal(err)
	}
	b.placement.changedMember = members[0]
	reopenReceiver(t, b)
	drive := func() []proof.StageProgress {
		t.Helper()
		if err := b.p.drive(ctx, b.a, b.key, b.spec, b.binding, members); err != nil {
			t.Fatal(err)
		}
		rows, err := b.p.InspectDelivery(ctx, b.a, b.key.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range members {
			if row := groupRow(rows, id); row == nil || !row.Resolved() {
				t.Fatalf("unresolved %s", id)
			}
		}
		return rows
	}
	before := drive()
	if b.placement.launches.Load() != 2 {
		t.Fatal("expected one shared and one local measurement")
	}
	const reason = "origin merge withdrawn"
	if err := a.p.st.InvalidateStage(ctx, a.a, a.key.Activation, reason); err != nil {
		t.Fatal(err)
	}
	if _, err := b.p.InspectDelivery(ctx, b.a, b.key.Activation); err == nil ||
		!strings.Contains(err.Error(), a.spec.Change) || !strings.Contains(err.Error(), reason) {
		t.Errorf("missing withdrawn source and reason: %v", err)
	}
	reopenReceiver(t, b)
	after := drive()
	for i, id := range members {
		old, current := groupRow(before, id), groupRow(after, id)
		if i == 0 {
			if old.Revision != current.Revision || old.ApplicationID != current.ApplicationID ||
				old.VerdictID != current.VerdictID {
				t.Error("unrelated local decision changed")
			}
			continue
		}
		cited := current.Verdicts.Execution.ObservationIds
		if current.Revision <= old.Revision || current.ApplicationID == old.ApplicationID ||
			current.VerdictID == old.VerdictID || len(cited) != 1 || cited[0] != "controlled-observation-controlled-capture-3" {
			t.Errorf("%s did not settle on the new local attempt: %+v", id, current)
		}
	}
	drive()
	if got := b.placement.launches.Load(); got != 3 {
		t.Fatalf("expected one replacement launch, total = %d", got)
	}
}
