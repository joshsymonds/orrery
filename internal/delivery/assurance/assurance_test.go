package assurance_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func start() time.Time { return time.UnixMilli(1000) }

func claim(id string) *v1.ReleaseClaim {
	return &v1.ReleaseClaim{Id: id, Expected: id + " works"}
}

func rollout() *v1.ReleasePlan {
	return &v1.ReleasePlan{
		Outcome: "Both hosts serve it", Reason: "One host shows the risk",
		Claims: []*v1.ReleaseClaim{claim("canary"), claim("save")},
		Steps: []*v1.PlanStep{
			{Id: "first", Action: "switch one", Resources: []string{"one"}},
			{Id: "rest", Action: "switch the other", Resources: []string{"two"}, Requires: []string{"canary"}},
		},
	}
}

func planned(t *testing.T) *v1.Release {
	t.Helper()
	r := &v1.Release{Attempts: []*v1.Effect{{Destination: "one", Confirmed: true}}}
	if err := assurance.Plan(r, rollout(), "shipper", "plan", start()); err != nil {
		t.Fatal(err)
	}
	return r
}

func captured(id string, at, exit int32) *v1.Observation {
	return &v1.Observation{Id: id, Actor: "shipper", UnixMillis: int64(at), ExitCode: proto.Int32(exit)}
}

func assess(r *v1.Release, id, standing string, at int64, cited ...*v1.Observation) error {
	a := &v1.ReleaseAssessment{Claim: id, Standing: standing, Explanation: "It says so"}
	for _, o := range cited {
		a.Observations = append(a.Observations, o.Id)
	}
	return assurance.Assess(r, a, cited, "shipper", "assess", time.UnixMilli(at))
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, assurance.ErrRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("want a refusal with %q, got %v", want, err)
	}
}

func TestOnlyObservedEvidenceMeetsAClaim(t *testing.T) {
	r := planned(t)
	account := &v1.Observation{Id: "account", Actor: "shipper", UnixMillis: 1500}
	unfinished := captured("unfinished", 1500, -1)
	refused(t, assess(r, "save", assurance.Met, 2000), "cite a captured result")
	refused(t, assess(r, "save", assurance.Met, 2000, account, unfinished), "cite a captured result")
	refused(t, assess(r, "save", assurance.Failed, 2000), "cite the observation of the failure")
	refused(t, assess(r, "save", "fine", 2000), "give the standing")
	refused(t, assess(r, "other", assurance.Unknown, 2000), "no claim of this Release")
	if got := assurance.Standing(r); got != assurance.Unknown || len(r.Assessments) != 0 {
		t.Fatalf("refusals changed the record: %s %v", got, r.Assessments)
	}
	seen := &v1.Observation{Id: "seen", Actor: "owner", UnixMillis: 1500}
	if err := assess(r, "save", assurance.Met, 2000, seen); err != nil {
		t.Fatal(err)
	}
	if got := assurance.Outstanding(r); !slices.Equal(got, []string{"canary unknown"}) {
		t.Fatalf("want only the canary open, got %v", got)
	}
}

// A failure is answered by newer evidence. Neither the evidence that showed it, nor a pause at unknown, nor a new plan
// removes it.
func TestFailureCountsUntilNewEvidence(t *testing.T) {
	r := planned(t)
	broken, early := captured("broken", 1900, 1), captured("early", 1800, 0)
	for _, standing := range []string{assurance.Failed, assurance.Unknown} {
		if err := assess(r, "canary", standing, 2000, broken); err != nil {
			t.Fatal(err)
		}
		refused(t, assess(r, "canary", assurance.Met, 2500, broken, early), "since then")
		loose := rollout()
		loose.Reason, loose.Steps[1].Requires = "Quicker", nil
		refused(t, assurance.Plan(r, loose, "shipper", "loose", start()), "keep that requirement")
	}
	receipts := proto.CloneOf(r).Attempts
	shorter := &v1.ReleasePlan{Outcome: "Both hosts serve it", Reason: "Saves are checked elsewhere"}
	if err := assurance.Plan(r, shorter, "shipper", "shorter", start()); err != nil {
		t.Fatal(err)
	}
	if got := assurance.Awaited(r, "two"); !slices.Equal(got, []string{"canary unknown"}) {
		t.Fatalf("a step left out of the plan lost its requirement: %v", got)
	}
	if err := assess(r, "canary", assurance.Met, 4000, captured("repaired", 3000, 0)); err != nil {
		t.Fatal(err)
	}
	all := assurance.Claims(r)
	if len(all) != 1 || !all[0].Carried || all[0].Standing != assurance.Met || len(all[0].Contrary) != 2 {
		t.Fatalf("the answered failure is no longer visible: %v", all)
	}
	if len(assurance.Awaited(r, "two")) != 0 || len(r.Plans) != 2 || len(r.Assessments) != 3 ||
		!slices.EqualFunc(r.Attempts, receipts, func(a, b *v1.Effect) bool { return proto.Equal(a, b) }) {
		t.Fatalf("a new plan changed what was established: %v", r)
	}
}

func TestPlanRefused(t *testing.T) {
	for want, change := range map[string]func(*v1.ReleasePlan){
		"what outcome is owed":   func(p *v1.ReleasePlan) { p.Outcome = " " },
		"why the plan changed":   func(p *v1.ReleasePlan) { p.Reason = "" },
		"each claim its own id":  func(p *v1.ReleasePlan) { p.Claims[1].Id = "canary" },
		"criterion its own id":   func(p *v1.ReleasePlan) { p.Claims[0].Expected = "the process exists" },
		"each step its own id":   func(p *v1.ReleasePlan) { p.Steps[1].Id = "first" },
		"no claim of this Relea": func(p *v1.ReleasePlan) { p.Steps[0].Requires = []string{"typo"} },
	} {
		r, next := planned(t), rollout()
		change(next)
		refused(t, assurance.Plan(r, next, "shipper", "next", start()), want)
		if len(r.Plans) != 1 {
			t.Fatalf("%s: the refused plan is in force", want)
		}
	}
}

func TestInheritKeepsWhatIsThere(t *testing.T) {
	old := planned(t)
	if err := assess(old, "canary", assurance.Failed, 2000, captured("broken", 1900, 1)); err != nil {
		t.Fatal(err)
	}
	next := &v1.Release{}
	assurance.Inherit(next, old)
	if assurance.Standing(next) != assurance.Failed || len(next.Attempts) != 0 {
		t.Fatalf("want the plan and the failure without receipts: %v", next)
	}
	next.Plans[0].Outcome = "changed"
	if old.Plans[0].Outcome == "changed" {
		t.Fatal("two Releases share one plan")
	}
	assurance.Inherit(next, planned(t))
	assurance.Inherit(next, nil)
	if assurance.Standing(next) != assurance.Failed {
		t.Fatal("a Release lost its own evidence")
	}
}

func TestReleaseWithoutPlan(t *testing.T) {
	r := &v1.Release{Released: true}
	if assurance.Standing(r) != "" || assurance.Outstanding(r) != nil || assurance.Awaited(r, "one") != nil ||
		assurance.Current(r) != nil || assurance.Step(r, "first") != nil {
		t.Fatal("a routine Release is held to a plan")
	}
}
