package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// parkServedOrchestratorReason is the reason of the orchestrator park the stall test gives the epic.
const parkServedOrchestratorReason = "synthetic role does not resolve"

// TestParkServedNotNeedingStallPassesOverAnOrchestratorPark shows that the stall check reads an idle epic with no park,
// and passes over an idle epic that an orchestrator park holds. Both epics have the same open task, so the same pass
// would stall each; the orchestrator park keeps the stall check from reading it, and the park is left as it was made.
func TestParkServedNotNeedingStallPassesOverAnOrchestratorPark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		reason     string
		class      store.ParkClass
		wantStalls int
	}{
		{name: "an idle epic with no park is read for a stall", wantStalls: 1},
		{
			name:       "an idle epic an orchestrator park holds is passed over",
			reason:     parkServedOrchestratorReason,
			class:      store.ParkClassOrchestrator,
			wantStalls: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			rig := newParkRig(t)
			rig.wake.edit = stallOpenTask
			if tc.class != "" {
				if err := rig.store.ParkEpic(ctx, runEpic, tc.class, tc.reason, runClock()); err != nil {
					t.Fatalf("ParkEpic: %v", err)
				}
			}
			rig.runner.Pass(ctx)

			if causes := stallCausesOf(t, rig.store); len(causes) != tc.wantStalls {
				t.Errorf("stall causes = %q, want %d stall trigger(s)", causes, tc.wantStalls)
			}
			_, stalled, err := rig.store.LatestStall(ctx, runEpic)
			if err != nil {
				t.Fatalf("LatestStall: %v", err)
			}
			if stalled != (tc.wantStalls == 1) {
				t.Errorf("stall recorded = %v, want %v", stalled, tc.wantStalls == 1)
			}
			row := epicOf(t, rig.store)
			if row.Parked != tc.reason || row.ParkClass != tc.class {
				t.Errorf("park = %q (%q), want %q (%q) left as made", row.Parked, row.ParkClass, tc.reason, tc.class)
			}
		})
	}
}
