package suite

import (
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

const citationCase = "delivery-citations"

func TestFulfillmentCitationSelection(t *testing.T) {
	t.Parallel()
	for _, selector := range []string{"case-"+citationCase,"delivery-fulfillment"} {
		cases, err := selectCases(selector,true)
		if err != nil || !slices.ContainsFunc(cases,func(c journeys.Scenario) bool {
			return c.Name==citationCase && slices.Contains(c.Required,"citation-refusals") &&
				slices.Contains(c.Required,"filed-judgment") && slices.Contains(c.Required,"delivery-work")
		}) {
			t.Fatalf("%s missing citation and work checks: %v",selector,err)
		}
	}
}

func TestFulfillmentDuplicateCitation(t *testing.T) {
	t.Parallel()
	r:=jointRecord()
	v:=r.GetRequirements()[0].GetVerdict()
	v.Runs=append(v.Runs,v.Runs[0])
	if jointFulfilled(r)!=nil { t.Fatal("accepted the same citation twice") }
	r=jointRecord()
	req:=r.GetRequirements()[0]
	req.Evidence=append(req.Evidence,&v1.DeliveryProof{Run:req.GetVerdict().GetRuns()[0],Applicable:true,Verdict:"fails"})
	if jointFulfilled(r)!=nil { t.Fatal("accepted conflicting applicable evidence for the same citation") }
}
