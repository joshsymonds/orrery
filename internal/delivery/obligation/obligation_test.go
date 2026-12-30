package obligation_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/obligation"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	unstated       = v1.Publication_PUBLICATION_UNSPECIFIED
	owed           = v1.Publication_PUBLICATION_REQUIRED
	acceptanceOnly = v1.Publication_PUBLICATION_ACCEPTANCE_ONLY

	required = v1.AudienceState_AUDIENCE_STATE_REQUIRED
	deferred = v1.AudienceState_AUDIENCE_STATE_DEFERRED
	excluded = v1.AudienceState_AUDIENCE_STATE_EXCLUDED
)

// TestPublishes lists the older meaning of a target and an artifact beside the stated decisions, which override both.
func TestPublishes(t *testing.T) {
	for _, c := range []struct {
		stated           v1.Publication
		artifact, target string
		want             bool
	}{
		{unstated, "", "", false},
		{unstated, "list", "", true},
		{unstated, "list", "Accepted", false},
		{unstated, "", "Released", true},
		{unstated, "", "Delivered", true},
		{owed, "", "Accepted", true},
		{owed, "", "", true},
		{acceptanceOnly, "list", "", false},
		{acceptanceOnly, "list", "Released", false},
	} {
		a := &v1.AgreeRequest{Publication: c.stated, Artifact: c.artifact}
		if got := obligation.Publishes(a, &v1.Commission{Target: c.target}); got != c.want {
			t.Errorf("%v with artifact %q and target %q publishes: %t", c.stated, c.artifact, c.target, got)
		}
	}
}

func decision(members ...*v1.AudienceMember) *v1.AudienceDecision {
	return &v1.AudienceDecision{Id: "d", Generation: 1, Recorded: 5, Source: "inventory", Members: members}
}

func member(target string, state v1.AudienceState, destinations ...string) *v1.AudienceMember {
	return &v1.AudienceMember{Target: target, State: state, Reason: "a reason", Destinations: destinations}
}

func design() *v1.Design {
	return &v1.Design{
		Generation: 1,
		Agreements: []*v1.AgreeRequest{{DesignId: "list", Publication: owed, Audience: "every host"}},
		Changes: []*v1.Change{
			{Commission: &v1.Commission{Id: "render", Target: "Accepted"}, Generation: 1, Candidate: "k"},
		},
		Candidates: []*v1.Candidate{{Submission: &v1.Submission{Id: "k", Changes: []string{"render"}}, Generation: 1}},
		Reviews:    []*v1.Review{{Candidate: "k", Generation: 1, Conclusion: v1.Conclusion_CONCLUSION_ACCEPTED}},
	}
}

func TestRecordRefusesWhatSaysNothing(t *testing.T) {
	unowed := design()
	unowed.Agreements[0].Publication, unowed.Agreements[0].Audience = unstated, ""
	for name, c := range map[string]struct {
		d    *v1.Design
		e    *v1.AudienceDecision
		want string
	}{
		"nothing is owed": {unowed, decision(member("a", required)), "publication is required"},
		"no source":       {design(), &v1.AudienceDecision{Members: []*v1.AudienceMember{member("a", required)}}, "established"},
		"nobody":          {design(), decision(), "name the members"},
		"named twice":     {design(), decision(member("a", required), member("a", deferred)), "once"},
		"no state":        {design(), decision(member("a", 0)), "say whether a"},
		"no reason":       {design(), decision(&v1.AudienceMember{Target: "a", State: deferred}), "say why a"},
		"all excluded":    {design(), decision(member("a", excluded)), "acceptance-only"},
		"seen later": {
			design(), &v1.AudienceDecision{Source: "s", Recorded: 1, Observed: 2, Members: []*v1.AudienceMember{member("a", required)}},
			"future",
		},
	} {
		if err := obligation.Record(c.d, c.e, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
		if len(c.d.Audience) != 0 {
			t.Errorf("%s: the refused decision was kept", name)
		}
	}
}

// TestMembershipFreezes follows one audience through its resolution, the owner's changes and new words.
func TestMembershipFreezes(t *testing.T) {
	d := design()
	if err := obligation.Record(d, decision(member("a", required, "/a"), member("b", required)), false); err != nil {
		t.Fatal(err)
	}
	if err := obligation.Record(d, decision(member("c", required)), false); err == nil {
		t.Fatal("a host that joined later was added without the owner")
	}
	for name, m := range map[string]*v1.AudienceMember{
		"another state": member("b", deferred), "a named place less": member("a", required, "/other"),
	} {
		m.Reason = "it is simpler"
		if err := obligation.Record(d, decision(m), false); err == nil {
			t.Fatalf("%s was recorded without the owner", name)
		}
	}
	// How a member is reached can be found out later. It says nothing new about who is owed the outcome.
	if err := obligation.Record(d, decision(member("b", required, "service:b")), false); err != nil {
		t.Fatal(err)
	}
	if err := obligation.Record(d, decision(member("a", deferred)), true); err != nil {
		t.Fatal(err)
	}
	if obligation.Needs(d, "/a") || !obligation.Needs(d, "service:b") || obligation.Needs(d, "b") ||
		obligation.Needs(d, "c") {
		t.Fatal("only the required members want a publication")
	}
	if got := obligation.Destinations(obligation.Members(d)[0]); !slices.Equal(got, []string{"/a"}) {
		t.Fatalf("a deferral lost how the member is reached: %v", got)
	}
	amend := func(a *v1.AgreeRequest) {
		d.Agreements, d.Generation = append(d.Agreements, a), d.Generation+1
	}
	amend(&v1.AgreeRequest{DesignId: "list", Publication: owed, Audience: "every host"})
	if len(obligation.Members(d)) != 2 {
		t.Fatal("an amendment that keeps the audience lost its membership")
	}
	amend(&v1.AgreeRequest{DesignId: "list", Publication: owed, Audience: "the canary"})
	if len(obligation.Members(d)) != 0 || !slices.Contains(obligation.Of(d).Outstanding, obligation.Unresolved) {
		t.Fatal("new words kept the old membership")
	}
}

// One destination can serve two members. It is wanted until neither needs it, and each is judged by itself.
func TestMembersShareADestination(t *testing.T) {
	d := design()
	shared := decision(member("web", required, "service:api"), member("mobile", required, "service:api"))
	if err := obligation.Record(d, shared, false); err != nil {
		t.Fatal(err)
	}
	if err := obligation.Record(d, decision(member("web", excluded)), true); err != nil {
		t.Fatal(err)
	}
	if !obligation.Needs(d, "service:api") || len(obligation.Of(d).Outstanding) != 1 {
		t.Fatalf("excluding one member decided about the other: %v", obligation.Of(d))
	}
}

// Work that was submitted for one place only is owed there. A place that no work names lacks all of it, and leaving out
// every Change establishes nothing.
func TestWorkIsOwedWhereItBelongs(t *testing.T) {
	d := design()
	d.Changes = append(d.Changes, &v1.Change{Commission: &v1.Commission{Id: "web"}, Generation: 1, Candidate: "w"})
	d.Candidates[0].Submission.Destinations = []string{"service:api"}
	d.Candidates = append(d.Candidates, &v1.Candidate{
		Submission: &v1.Submission{
			Id:           "w",
			Changes:      []string{"web"},
			Destinations: []string{"service:web"},
		},
		Generation: 1,
	})
	d.Reviews = append(
		d.Reviews,
		&v1.Review{Candidate: "w", Generation: 1, Conclusion: v1.Conclusion_CONCLUSION_ACCEPTED},
	)
	if err := obligation.Record(
		d,
		decision(member("service:api", required), member("service:web", required)),
		false,
	); err != nil {
		t.Fatal(err)
	}
	d.Releases = []*v1.Release{
		{Candidate: "k", Attempts: []*v1.Effect{{Destination: "service:api", Confirmed: true}}},
	}
	if left := obligation.Outstanding(d); len(left) != 1 || !strings.Contains(left[0], "service:web") {
		t.Fatalf("want only the web service owed: %v", left)
	}
	d.Releases = append(d.Releases, &v1.Release{
		Candidate: "w", Attempts: []*v1.Effect{{Destination: "service:web", Confirmed: true}},
	})
	if left := obligation.Outstanding(d); len(left) != 0 {
		t.Fatalf("each service has its own work: %v", left)
	}
	if left := obligation.Outstanding(d, "render", "web"); len(left) == 0 {
		t.Fatal("leaving out every Change established the publication")
	}
	if err := obligation.Record(d, decision(member("service:jobs", required)), true); err != nil {
		t.Fatal(err)
	}
	if !obligation.Owes(d, "k", "service:jobs") || !obligation.Owes(d, "w", "service:jobs") ||
		obligation.Owes(d, "w", "service:api") {
		t.Fatal("a service that no work names has to get all of it")
	}
	if got := obligation.Targets(d, "w"); !slices.Equal(got, []string{"service:web", "service:jobs"}) {
		t.Fatalf("web work should reach web and the unassigned service, got %v", got)
	}
}

// TestReleasedIsNotHealthy keeps publication, health and a rollback apart.
func TestReleasedIsNotHealthy(t *testing.T) {
	d := design()
	if err := obligation.Record(d, decision(member("a", required), member("b", required)), false); err != nil {
		t.Fatal(err)
	}
	wrote := func(dest, health string) *v1.Effect {
		return &v1.Effect{Destination: dest, Confirmed: true, Health: health}
	}
	r := &v1.Release{
		Candidate: "k",
		Attempts:  []*v1.Effect{wrote("a", "healthy"), {Destination: "b", Uncertainty: "lost"}},
	}
	d.Releases = []*v1.Release{r}
	if got := obligation.Of(d); got.Released || len(got.Outstanding) != 1 || got.Members[1].Confirmed {
		t.Fatalf("an uncertain write was called published: %v", got)
	}
	r.Attempts = append(r.Attempts, wrote("b", "failed"))
	if got := obligation.Of(d); !got.Released || got.Health != "failed" || got.Members[0].Health != "healthy" {
		t.Fatalf("want published and failed health: %v", got)
	}
	back := wrote("b", "healthy")
	back.Rollback = true
	r.Attempts = append(r.Attempts, back)
	if got := obligation.Of(d); got.Released || got.Members[1].Health != "" {
		t.Fatalf("a rolled back host still counts: %v", got)
	}
}

// TestOlderAgreementsKeepTheirMeaning derives the decision that nobody stated.
func TestOlderAgreementsKeepTheirMeaning(t *testing.T) {
	d := design()
	a := d.Agreements[0]
	a.Publication, a.Audience, a.Artifact, a.Destinations = unstated, "", "list", []string{"/a"}
	if got := obligation.Of(d); got.Stated || got.Publication != acceptanceOnly || len(got.Outstanding) != 0 {
		t.Fatalf("an explicit Accepted target must win over the artifact: %v", got)
	}
	d.Changes[0].Commission.Target = ""
	if got := obligation.Of(d); got.Stated || got.Publication != owed || len(got.Members) != 1 {
		t.Fatalf("an artifact owes its authorized destinations: %v", got)
	}
}
