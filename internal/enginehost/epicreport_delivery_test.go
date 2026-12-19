package enginehost

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryReportNeedsPublicationEvidence(t *testing.T) {
	t.Parallel()
	flow := store.EpicFlow{
		Epic: store.ChangeRow{
			ID: "greeting", Phase: "released", ProofPin: new(proof.Pin),
			Requirements: []store.ChangeRequirement{{ID: "R1"}},
			Tasks:        []store.ChangeTask{{Seq: 1, Status: "done", Requirements: []string{"R1"}}},
			ReleaseSteps: []store.EpicReleaseStep{{Step: "publish"}},
		},
		Review:   store.Review{Frozen: "head"},
		Evidence: []store.EvidenceRun{{Item: "R1", Passed: true, Phase: evidence.PhaseGreen}},
		Releases: []store.ReleaseRun{{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Passed: false}},
	}
	st := newOrdinaryEpicStore(flow)
	reports := NewEpicReports(EpicReportsConfig{
		Store: st, Haiku: &titleFakeHaiku{err: errNoModelCall},
		Ordinary: &ordinaryFacts{members: map[string]bool{"greeting": true}},
	})
	reports.report(t.Context(), flow.Epic.ID, epicEnding(flow.Epic))
	got := st.reports[flow.Epic.ID]
	if len(got.Shipped) != 0 || !slices.Equal(got.NotShipped, []string{"R1"}) ||
		got.Why != "Ended released. Not shipped R1." {
		t.Fatalf("task evidence credited a failed publication: %+v", got)
	}
}
