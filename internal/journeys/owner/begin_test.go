package owner

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestBeginPinsOnlyTheOfferedPair(t *testing.T) {
	t.Parallel()
	rec := &v1.DeliveryRecord{
		Contract: "greeting",
		Version:  1,
		Plan: &v1.DeliveryPlan{
			Revision: 2,
			Changes:  []*v1.DeliveryChange{{Id: "edit", AuthorizedVersion: 1, AuthorizedPlan: 2}},
		},
		OpenItems: []*v1.ContractLeft{{Kind: "discovery", Ref: "discovery"}},
	}
	got, err := decision(rec)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetVersion() != 1 || got.GetPlan() != 2 || got.GetContract() != "greeting" || got.GetAction() != "begin" ||
		len(got.GetAccepting()) != 1 ||
		got.GetAccepting()[0] != "discovery" {
		t.Fatal("owner did not name the offered versions and discovery")
	}
	for name, mutate := range map[string]func(*v1.DeliveryRecord){
		"moved": func(r *v1.DeliveryRecord) { r.PendingSeq = 3 },
		"question": func(r *v1.DeliveryRecord) {
			r.OpenItems = append(r.OpenItems, &v1.ContractLeft{Kind: "question", Ref: "scope"})
		},
		"started":  func(r *v1.DeliveryRecord) { r.Plan.Changes[0].Phase = "planning" },
		"foreign":  func(r *v1.DeliveryRecord) { r.Plan.Changes[0].AuthorizedPlan = 1 },
		"accepted": func(r *v1.DeliveryRecord) { r.AcceptedPlan = 2 },
		"absent":   func(r *v1.DeliveryRecord) { r.Plan = nil },
	} {
		other := proto.CloneOf(rec)
		mutate(other)
		if _, err := decision(other); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestRefusalsRequireBothTheRightErrorAndNoPartialEffect(t *testing.T) {
	t.Parallel()
	before := &v1.DeliveryRecord{
		Contract: "greeting",
		Version:  1,
		Plan: &v1.DeliveryPlan{
			Revision: 1,
			Changes:  []*v1.DeliveryChange{{Id: "edit", AuthorizedVersion: 1, AuthorizedPlan: 2}},
		},
	}
	after := proto.CloneOf(before)
	if !unchanged(before, after) {
		t.Fatal("unchanged proposal treated as begun")
	}
	after.Plan.Changes[0].Phase = "planning"
	if unchanged(before, after) {
		t.Fatal("partial start escaped notice")
	}
}
