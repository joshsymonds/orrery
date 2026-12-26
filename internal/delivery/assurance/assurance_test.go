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
	if got := assurance.AwaitedBy(
		r,
		"two",
		"missing",
	); !slices.Equal(
		got,
		[]string{"step missing is not in the plan"},
	) {
		t.Fatalf("an unknown step is not reported: %v", got)
	}
	if err := assess(r, "canary", assurance.Met, 4000, captured("repaired", 3000, 0)); err != nil {
		t.Fatal(err)
	}
	if got := assurance.AwaitedBy(r, "two", ""); len(got) != 0 {
		t.Fatalf("met claims still hold the write: %v", got)
	}
}

// Two steps can change one resource, and the later one can need evidence that only the earlier one brings. Each write
// waits for its own step. One that names none waits for both.
func TestStepsOfOneResource(t *testing.T) {
	r := planned(t)
	share := rollout()
	share.Reason = "One share shows the risk"
	share.Steps = []*v1.PlanStep{
		{Id: "share", Action: "deploy to a share", Resources: []string{"api"}},
		{Id: "all", Action: "promote", Resources: []string{"api"}, Requires: []string{"canary"}},
	}
	if err := assurance.Plan(r, share, "shipper", "share", start()); err != nil {
		t.Fatal(err)
	}
	for step, want := range map[string][]string{"share": nil, "all": {"canary unknown"}, "": {"canary unknown"}} {
		if got := assurance.AwaitedBy(r, "api", step); !slices.Equal(got, want) {
			t.Errorf("step %q waits for %v, want %v", step, got, want)
		}
	}
	// Its confirmed effect does not let the next step through.
	r.Attempts = append(r.Attempts, &v1.Effect{Destination: "api", Confirmed: true})
	if got := assurance.AwaitedBy(r, "api", ""); len(got) != 1 {
		t.Errorf("a promotion waits for %v", got)
	}
	if !assurance.Repeated(r, "api") || assurance.Repeated(r, "two") || assurance.Changes(r, "share", "two") {
		t.Error("the steps of a resource are mixed up")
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

// A new Release of the same software carries its plans and assessments. A claim that was met on a shared Release, or on
// one that was taken back, counts again only once it is assessed again.
func TestInheritLeavesWhatWasMetElsewhere(t *testing.T) {
	old := planned(t)
	if err := assess(old, "canary", assurance.Failed, 2000, captured("broken", 1900, 1)); err != nil {
		t.Fatal(err)
	}
	seen := &v1.Observation{Id: "seen", Actor: "owner", UnixMillis: 1500}
	if err := assess(old, "save", assurance.Met, 2000, seen); err != nil {
		t.Fatal(err)
	}
	own := &v1.Release{}
	assurance.Inherit(own, old)
	if got := assurance.Outstanding(own); !slices.Equal(got, []string{"canary failed"}) {
		t.Fatalf("the evidence about the same software is gone: %v", got)
	}
	for name, undone := range map[string]*v1.Release{
		"shared": {Host: "notes"}, "restored": {Failure: "restored"},
		"taken back": {Attempts: []*v1.Effect{{Destination: "one", Confirmed: true, Rollback: true}}},
	} {
		undone.Plans, undone.Assessments = old.Plans, old.Assessments
		elsewhere := &v1.Release{}
		assurance.Inherit(elsewhere, undone)
		if got := assurance.Outstanding(elsewhere); !slices.Equal(got, []string{"canary failed", "save unknown"}) {
			t.Errorf("%s: a claim met elsewhere still counts: %v", name, got)
		}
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
	if assurance.Standing(r) != "" || assurance.Outstanding(r) != nil || assurance.AwaitedBy(r, "one", "") != nil ||
		assurance.Current(r) != nil || assurance.Step(r, "first") != nil {
		t.Fatal("a routine Release is held to a plan")
	}
}

func TestOldPlanCannotAuthorizeDroppedStep(t *testing.T) {
	r := &v1.Release{Plans: []*v1.ReleasePlan{
		{Steps: []*v1.PlanStep{{Id: "deploy", Resources: []string{"service:api"}}}},
		{Steps: []*v1.PlanStep{{Id: "promote", Resources: []string{"service:api"}, Requires: []string{"ready"}}}},
	}}
	if assurance.Changes(r, "deploy", "service:api") || len(assurance.AwaitedBy(r, "service:api", "deploy")) == 0 {
		t.Fatal("obsolete step still bypasses promotion")
	}
}
