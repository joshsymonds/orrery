package suite

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestCommissionGroupedFulfillment(t *testing.T) {
	t.Parallel()
	record := func() *v1.DeliveryRecord {
		r := jointRecord()
		r.Plan.Changes[0].ReleasedRevision = jointSecondRevision
		p := r.Requirements[0].Evidence[1]
		p.Revision, p.Phase = jointSecondRevision, "interaction"
		return r
	}
	if pairFulfilled(record(), true) == nil || jointFulfilled(record()) != nil || pairFulfilled(jointRecord(), true) != nil {
		t.Fatal("lost independent interaction proofs at a single shared revision")
	}
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"missing peer": func(r *v1.DeliveryRecord) { r.Plan.Changes[1].ReleasedRevision = "" },
		"stale":        func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[1].Revision = jointFirstRevision },
		"other owner":  func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Change = r.Plan.Changes[0].Id },
		"local only":   func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[1].Phase = "observation" },
	} {
		r := record()
		change(r)
		if pairFulfilled(r, true) != nil {
			t.Errorf("accepted %s", name)
		}
	}
}
