package brief_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// The audience is offered to whoever can still decide it, and an investigating
// Shipper is offered nothing that writes.
func TestScopeInBrief(t *testing.T) {
	required, deferred := v1.AudienceState_AUDIENCE_STATE_REQUIRED, v1.AudienceState_AUDIENCE_STATE_DEFERRED
	resolved := &v1.AudienceDecision{Generation: 1, Source: "inventory", Members: []*v1.AudienceMember{
		{Target: "desk", State: required}, {Target: "laptop", State: deferred, Reason: "at sea"},
	}}
	for name, c := range map[string]struct {
		role     string
		decision *v1.AudienceDecision
		has, not []string
	}{
		"Director resolves": {"Director", nil, []string{"Audience: every host", "the audience is not resolved", "resolves the audience once", "publication stays owed"}, []string{"ownerInstruction", "stops before publication"}},
		"Director amends":   {"Director", resolved, []string{"laptop; deferred; at sea", "ownerInstruction"}, []string{"resolves the audience once"}},
		"Shipper looks":     {"Shipper", nil, []string{"write nothing by yourself", "resolves the audience once", `{"transition"`}, []string{`{"publish"`, `{"rollout":{"reason"`}},
		"Shipper obeys":     {"Shipper", resolved, []string{"desk; required", `{"transition"`, "canary; stopped; deploy service:api; smoke failed; answers with verify; operation-1"}, []string{`{"audience"`}},
		"Engineer":          {"Engineer", nil, nil, []string{`{"audience"`}},
	} {
		t.Run(name, func(t *testing.T) {
			d := record()
			d.Agreements[0].Publication, d.Agreements[0].Audience = v1.Publication_PUBLICATION_REQUIRED, "every host"
			if c.decision != nil {
				d.Audience = []*v1.AudienceDecision{c.decision}
			}
			for _, i := range calls() {
				if i.Role != c.role {
					continue
				}
				d.Releases = []*v1.Release{
					{Candidate: "fixed", Discovery: true, Execution: i.Id, Transitions: []*v1.ReleaseTransition{
						{
							Id:          "canary",
							OperationId: "operation-1",
							State:       "stopped",
							Detail:      "smoke failed",
							Next:        []string{"verify"},
							Changes:     []*v1.ReleaseChange{{Action: "deploy", Kind: "service", Id: "api"}},
						},
					}},
				}
				text := brief.Prompt(d, i)
				contains(t, text, c.has...)
				for _, no := range c.not {
					if strings.Contains(text, no) {
						t.Errorf("the brief offers %q", no)
					}
				}
			}
		})
	}
}

func TestPublicationNoticeAndBrief(t *testing.T) {
	d := record()
	a := d.Agreements[0]
	a.Publication, a.Audience = v1.Publication_PUBLICATION_REQUIRED, "online stores"
	a.DeliveryBounds = &v1.DeliveryBounds{
		Destinations: []string{"service:store"},
		Exclusions:   []string{"pilot"},
		Provenance:   "owner approved",
	}
	d.Instructions = []*v1.ShippingInstruction{
		{Design: "list", Id: "list/begin", Generation: 1, Mandate: true, Text: "Deliver accepted work."},
	}
	notice := &v1.Notice{Cause: "agreement"}
	check := func(text string) {
		contains(t, text, "online stores", "service:store", "pilot", "owner approved", "list/begin")
	}
	check(brief.Notice(d, notice))
	for _, i := range calls() {
		if i.Role == "Director" || i.Role == "Shipper" {
			check(brief.Prompt(d, i))
		}
	}
	d.Instructions = append(d.Instructions, &v1.ShippingInstruction{Withdraw: "list/begin"})
	omits(t, brief.Notice(d, notice), "list/begin")
}
