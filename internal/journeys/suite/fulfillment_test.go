package suite

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

func TestFulfillmentRequiresTheActualReleaseAndCitedEvidence(t *testing.T) {
	t.Parallel()
	rev := strings.Repeat("a", 40)
	change := &v1.DeliveryChange{Id: director.ChangeID, AuthorizedPlan: 1, AuthorizedVersion: 1, ReleasedRevision: rev}
	evidence := &v1.DeliveryProof{
		Change:      director.ChangeID,
		Requirement: "R1",
		Applicable:  true,
		Version:     1,
		Plan:        1,
		Run:         "run",
		Verdict:     "holds",
		Revision:    rev,
	}
	req := &v1.DeliveryRequirement{
		Id:       "R1",
		Owner:    director.ChangeID,
		Evidence: []*v1.DeliveryProof{evidence},
		Verdict:  &v1.DeliveryVerdict{Requirement: "R1", Verdict: "holds", Runs: []string{"run"}},
	}
	r := &v1.DeliveryRecord{
		Design:       director.DesignID,
		Contract:     director.ContractID,
		OwnerVersion: 1,
		AcceptedPlan: 1,
		Version:      1,
		Plan:         &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{change}},
		State:        "fulfilled",
		Snapshot:     "snapshot",
		Requirements: []*v1.DeliveryRequirement{req},
	}
	if fulfilledRevision(r) != rev {
		t.Fatal("missing valid released revision")
	}
	evidence.Applicable = false
	if fulfilledRevision(r) != "" {
		t.Fatal("credited stale evidence")
	}
	evidence.Applicable = true
	evidence.Run = "uncited"
	if fulfilledRevision(r) != "" {
		t.Fatal("credited a different run")
	}
	evidence.Run = "run"
	change.AuthorizedPlan = 2
	if fulfilledRevision(r) != "" {
		t.Fatal("credited a replacement plan")
	}
}

// Only a citation at the released revision of this exact agreement establishes fulfillment.
func fulfilledRevision(r *v1.DeliveryRecord) string {
	if r.GetDesign() != director.DesignID || r.GetContract() != director.ContractID || r.GetOwnerVersion() != 1 ||
		r.GetVersion() != 1 ||
		r.GetAcceptedPlan() != 1 ||
		r.GetPlan().GetRevision() != 1 ||
		r.GetState() != "fulfilled" ||
		r.GetSnapshot() == "" ||
		len(r.GetPlan().GetChanges()) != 1 ||
		len(r.GetRequirements()) != 1 {
		return ""
	}
	change := r.GetPlan().GetChanges()[0]
	req := r.GetRequirements()[0]
	v := req.GetVerdict()
	if change.GetId() != director.ChangeID || change.GetAuthorizedPlan() != 1 || change.GetAuthorizedVersion() != 1 ||
		change.GetReleasedRevision() == "" ||
		req.GetId() != "R1" ||
		req.GetOwner() != director.ChangeID ||
		v.GetRequirement() != req.GetId() ||
		v.GetVerdict() != "holds" ||
		len(v.GetRuns()) == 0 {
		return ""
	}
	for _, id := range v.GetRuns() {
		found := false
		for _, p := range req.GetEvidence() {
			if id != "" && p.GetRun() == id && p.GetChange() == director.ChangeID &&
				p.GetRequirement() == req.GetId() &&
				p.GetApplicable() &&
				p.GetPlan() == 1 &&
				p.GetVersion() == 1 &&
				p.GetVerdict() == "holds" &&
				p.GetRevision() == change.GetReleasedRevision() {
				found = true
			}
		}
		if !found {
			return ""
		}
	}
	return change.GetReleasedRevision()
}

func TestFulfillmentWaitsForBothMeasurementsOfEachRequirement(t *testing.T) {
	t.Parallel()
	run := func(id string) *v1.DeliveryProof {
		return &v1.DeliveryProof{Run: id, Verdict: "holds", Phase: "interaction", Applicable: true}
	}
	first := &v1.DeliveryRequirement{Id: "R1", Evidence: []*v1.DeliveryProof{run("claim1"), run("named1")}}
	second := &v1.DeliveryRequirement{Id: "R2"}
	r := &v1.DeliveryRecord{Requirements: []*v1.DeliveryRequirement{first, second}}
	if combinedReady(r) {
		t.Error("first requirement masked the missing second")
	}
	second.Evidence = []*v1.DeliveryProof{run("claim2"), run("claim2")}
	if combinedReady(r) {
		t.Error("same measurement counted twice")
	}
	second.Evidence[1] = run("named2")
	if !combinedReady(r) {
		t.Fatal("two complete requirements did not wake the Director")
	}
	second.Evidence[0].Applicable = false
	if combinedReady(r) {
		t.Error("historical measurement counted toward readiness")
	}
}
