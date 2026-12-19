package main

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestCaptureWithReleaseAndFulfillmentPolicy(t *testing.T) {
	files := project.Files()
	p, pin, stages, _ := productionFixtureFiles(t, files[proof.StagePolicyPath], files[proof.DeclarationPath])
	p.host.stopFlow()
	<-p.host.flowDone
	row := activationDelivery(
		t,
		p,
		pin,
		stages,
		[]store.EpicGate{{Name: "check", Argv: []string{"/bin/true"}, Limit: 60}},
	)
	for _, stage := range []string{enginehost.TaskBaseline, enginehost.TaskCandidate} {
		req := enginehost.TaskProofRequest{
			Change: row.ID, Stage: stage, Slot: new(uint32),
			Item: evidence.Item{Kind: evidence.KindTest, Capture: []string{"scripts/check"}},
		}
		plan, err := p.ResolveTaskProof(t.Context(), req)
		if err != nil || !plan.Unbound {
			t.Errorf("capture at %s needs no additional task assessment: %+v, %v", stage, plan, err)
		}
	}
}
