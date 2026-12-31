package delivery

import (
	"fmt"
	"slices"
	"testing"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func audienceRelease(size int, shared bool) (*state, *approvals, *v1.ShippingMember, *v1.Release) {
	e := &v1.AudienceDecision{Generation: 1}
	r := &v1.Release{Candidate: "k"}
	for i := range size {
		target := fmt.Sprintf("host:%d", i)
		route := target
		if shared {
			route = "service:all"
		}
		e.Members = append(
			e.Members,
			&v1.AudienceMember{
				Target:       target,
				State:        v1.AudienceState_AUDIENCE_STATE_REQUIRED,
				Destinations: []string{route},
			},
		)
		if !shared || i == 0 {
			r.Destinations = append(r.Destinations, route)
		}
	}
	s := &state{id: "d", controller: &Controller{}, Design: &v1.Design{
		Generation: 1,
		Agreements: []*v1.AgreeRequest{
			{DesignId: "d", Publication: v1.Publication_PUBLICATION_REQUIRED, AuthorizeWork: true},
		},
		Instructions: []*v1.ShippingInstruction{{Id: "deliver", Design: "d", Generation: 1, Mandate: true}},
		Audience:     []*v1.AudienceDecision{e},
		Candidates:   []*v1.Candidate{{Submission: &v1.Submission{Id: "k"}, Generation: 1}},
		Releases:     []*v1.Release{r},
	}}
	a := &approvals{lane: &lane{ShippingLane: &v1.ShippingLane{Repository: "repo"}}, designs: []*state{s}}
	return s, a, &v1.ShippingMember{Design: "d", Candidate: "k"}, r
}

func TestMandateAudienceRoutes(t *testing.T) {
	s, a, m, r := audienceRelease(3, false)
	members := s.Audience[0].Members
	members[0].State = v1.AudienceState_AUDIENCE_STATE_EXCLUDED
	members[0].Destinations = []string{"host:2", "host:0"}
	if got := s.deliveryTargets(s.Candidates[0]); !slices.Equal(got, []string{"host:2", "host:1"}) {
		t.Fatal(got)
	}
	r.Dropped = []string{"host:0"}
	if err := s.checkDestinations(t.Context(), a, m, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.Audience = append(s.Audience, &v1.AudienceDecision{Generation: 1, Members: []*v1.AudienceMember{
		{Target: "host:2", State: v1.AudienceState_AUDIENCE_STATE_DEFERRED},
	}})
	if err := s.checkDestinations(t.Context(), a, m, r, time.Now()); err == nil {
		t.Fatal("accepted deferred route")
	}
}

func TestMandateUnresolvedAudience(t *testing.T) {
	s, a, m, r := audienceRelease(1, false)
	s.agreement().Destinations = r.Destinations
	s.Audience[0].Members[0].State = v1.AudienceState_AUDIENCE_STATE_EXCLUDED
	if err := s.checkDestinations(t.Context(), a, m, r, time.Now()); err == nil {
		t.Fatal("explicit authority cannot override an exclusion")
	}
	s.Audience = nil
	if err := s.checkDestinations(t.Context(), a, m, r, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkMandateAudience(b *testing.B) {
	for _, shared := range []bool{true, false} {
		for _, size := range []int{64, 256} {
			b.Run(fmt.Sprintf("shared=%t/%d", shared, size), func(b *testing.B) {
				s, a, m, r := audienceRelease(size, shared)
				now := time.Now()
				for b.Loop() {
					if got := s.deliveryTargets(s.Candidates[0]); !slices.Equal(got, r.Destinations) {
						b.Fatal(got)
					}
					if err := s.checkDestinations(b.Context(), a, m, r, now); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
