package delivery

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A new Release of the same software resumes what an earlier one planned and
// failed on. A claim that the earlier Release met must be assessed again before
// a write that waits for it may go.
func TestResumedReleaseWaitsForClaimsAgain(t *testing.T) {
	at := time.UnixMilli(1000)
	earlier := &v1.Release{Candidate: "list-candidate"}
	plan := &v1.ReleasePlan{
		Outcome: "The list serves", Reason: "Canary first",
		Claims: []*v1.ReleaseClaim{{Id: "canary", Expected: "canary answers"}, {Id: "save", Expected: "saves open"}},
		Steps: []*v1.PlanStep{
			{Id: "canary-step", Action: "switch the canary", Resources: []string{"canary"}},
			{Id: "rest", Action: "switch the rest", Resources: []string{"fleet"}, Requires: []string{"canary", "save"}},
		},
	}
	if err := assurance.Plan(earlier, plan, "shipper", "plan", at); err != nil {
		t.Fatal(err)
	}
	owner := &v1.Observation{Id: "owner-report", Actor: "owner", UnixMillis: 1500}
	met := &v1.ReleaseAssessment{Claim: "canary", Standing: assurance.Met, Explanation: "owner saw it",
		Observations: []string{owner.Id}}
	if err := assurance.Assess(earlier, met, []*v1.Observation{owner}, []*v1.Observation{owner},
		"shipper", "met", at); err != nil {
		t.Fatal(err)
	}
	broken := &v1.Observation{Id: "broken-save", Actor: "owner", UnixMillis: 1600}
	failed := &v1.ReleaseAssessment{Claim: "save", Standing: assurance.Failed, Explanation: "saves broke",
		Observations: []string{broken.Id}}
	if err := assurance.Assess(earlier, failed, []*v1.Observation{broken}, []*v1.Observation{broken},
		"shipper", "failed", at); err != nil {
		t.Fatal(err)
	}

	next := &v1.Release{Candidate: "list-candidate"}
	resume(next, earlier)
	if got := assurance.AwaitedBy(next, "fleet", "rest"); !slices.Equal(got, []string{"canary unknown", "save failed"}) {
		t.Fatalf("want the resumed Release to wait for both claims again: %v", got)
	}
	if got := assurance.AwaitedBy(next, "canary", "canary-step"); len(got) != 0 {
		t.Fatalf("a step without requirements waits: %v", got)
	}
}

// A combination that dissolves hands back a shared receipt of its member. That
// receipt has no pause of its own, and it must not erase the pause that the
// member's own Release had when it was withdrawn.
func TestRememberKeepsTheEarlierPause(t *testing.T) {
	s := &state{record: &v1.DeliveryRecord{}}
	plan := &v1.ReleasePlan{Outcome: "The list serves"}
	own := &v1.Release{Candidate: "list-candidate", Plans: []*v1.ReleasePlan{plan}, Reassessing: []string{"fleet"}}
	s.remember(own)
	shared := &v1.Release{Candidate: "list-candidate", Host: "notes", Plans: []*v1.ReleasePlan{plan}}
	s.remember(shared)
	got := s.record.Withdrawn["list-candidate"]
	if !slices.Equal(got.GetReassessing(), []string{"fleet"}) {
		t.Fatalf("the pause of the member's Release was lost: %v", got.GetReassessing())
	}
}
