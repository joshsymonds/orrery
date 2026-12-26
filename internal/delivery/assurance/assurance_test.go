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

// assessWith records a judgement, reading the observations in seen as the Shipper can.
func assessWith(r *v1.Release, id, standing string, at int64, seen []*v1.Observation, cited ...*v1.Observation) error {
	a := &v1.ReleaseAssessment{Claim: id, Standing: standing, Explanation: "It says so"}
	for _, o := range cited {
		a.Observations = append(a.Observations, o.Id)
	}
	return assurance.Assess(r, a, cited, seen, "shipper", "assess", time.UnixMilli(at))
}

func assess(r *v1.Release, id, standing string, at int64, cited ...*v1.Observation) error {
	return assessWith(r, id, standing, at, cited, cited...)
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

// A failure is answered by evidence newer than what the failure cited. Evidence from before that, or cited by the
// failure itself, does not answer it.
func TestFailureCountsUntilNewEvidence(t *testing.T) {
	r := planned(t)
	broken, early := captured("broken", 1900, 1), captured("early", 1800, 0)
	seen := []*v1.Observation{broken, early}
	for _, standing := range []string{assurance.Failed, assurance.Unknown} {
		if err := assess(r, "canary", standing, 2000, broken); err != nil {
			t.Fatal(err)
		}
		refused(t, assessWith(r, "canary", assurance.Met, 2500, seen, broken, early), "since then")
	}
	// Evidence newer than the cited one answers the failure, even when it is older than the failure's record.
	between := captured("between", 1950, 0)
	if err := assess(r, "canary", assurance.Failed, 2000, broken); err != nil {
		t.Fatal(err)
	}
	if err := assessWith(r, "canary", assurance.Met, 2500, []*v1.Observation{broken, between}, between); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", "rest"); len(got) != 0 {
		t.Fatalf("evidence newer than the cited failure did not answer it: %v", got)
	}
}

// A new plan may leave out a failed claim when its step is corrective. The failure stays visible until new evidence
// answers it.
func TestCorrectiveStepNeedsNoFailedClaim(t *testing.T) {
	r := planned(t)
	if err := assess(r, "canary", assurance.Failed, 2000, captured("broken", 1900, 1)); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", "rest"); !slices.Equal(got, []string{"canary failed"}) {
		t.Fatalf("the step waits for the failed claim: %v", got)
	}
	corrective := rollout()
	corrective.Reason, corrective.Steps[1].Requires = "Quicker", nil
	if err := assurance.Plan(r, corrective, "shipper", "corrective", start()); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", "rest"); len(got) != 0 {
		t.Fatalf("the corrective step still waits: %v", got)
	}
	if got := assurance.Standing(r); got != assurance.Failed {
		t.Fatalf("the failure stopped counting: %s", got)
	}
}

// A step left out of a later plan keeps the requirements it had, and a write waits only for the claims of the step
// that carries it out.
func TestRequirementsOfTheStepThatWrites(t *testing.T) {
	r := planned(t)
	shorter := &v1.ReleasePlan{Outcome: "Both hosts serve it", Reason: "Saves are checked elsewhere"}
	if err := assurance.Plan(r, shorter, "shipper", "shorter", start()); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", ""); !slices.Equal(got, []string{"canary unknown"}) {
		t.Fatalf("a step left out of the plan lost its requirement: %v", got)
	}
	if got := assurance.AwaitedBy(r, "one", "first"); len(got) != 0 {
		t.Fatalf("a step without requirements waits: %v", got)
	}
	if got := assurance.AwaitedBy(r, "two", "missing"); !slices.Equal(got, []string{"step missing is not in the plan"}) {
		t.Fatalf("an unknown step is not reported: %v", got)
	}
	if err := assess(r, "canary", assurance.Met, 4000, captured("repaired", 3000, 0)); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", ""); len(got) != 0 {
		t.Fatalf("met claims still hold the write: %v", got)
	}
}

// The first step of a resource that is not confirmed decides what waits, when no step is named.
func TestUnnamedStepIsTheFirstUnconfirmed(t *testing.T) {
	r := planned(t)
	if got := assurance.AwaitedBy(r, "one", ""); len(got) != 0 {
		t.Fatalf("a confirmed resource waits: %v", got)
	}
	if got := assurance.AwaitedBy(r, "two", ""); !slices.Equal(got, []string{"canary unknown"}) {
		t.Fatalf("the first step of two does not wait for canary: %v", got)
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

// A new Release of the same software carries its plans and its failures. A claim it met elsewhere counts again only
// once it is assessed again.
func TestInheritKeepsOnlyFailures(t *testing.T) {
	old := planned(t)
	if err := assess(old, "canary", assurance.Failed, 2000, captured("broken", 1900, 1)); err != nil {
		t.Fatal(err)
	}
	seen := &v1.Observation{Id: "seen", Actor: "owner", UnixMillis: 1500}
	if err := assess(old, "save", assurance.Met, 2000, seen); err != nil {
		t.Fatal(err)
	}
	next := &v1.Release{}
	assurance.Inherit(next, old)
	if assurance.Standing(next) != assurance.Failed || len(next.Attempts) != 0 {
		t.Fatalf("want the plan and the failure without receipts: %v", next)
	}
	if got := assurance.Outstanding(next); !slices.Equal(got, []string{"canary failed", "save unknown"}) {
		t.Fatalf("a claim met elsewhere still counts: %v", got)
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
	if assurance.Standing(r) != "" || assurance.Outstanding(r) != nil || assurance.AwaitedBy(r, "one", "") != nil ||
		assurance.Current(r) != nil || assurance.Step(r, "first") != nil {
		t.Fatal("a routine Release is held to a plan")
	}
}
