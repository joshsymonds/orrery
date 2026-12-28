package delivery

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A member's own Release resumes what a shared one planned and failed on. A
// claim that was met there is about the combination's revision, so it must be
// assessed again before a write that waits for it may go.
func TestResumedReleaseWaitsForClaimsAgain(t *testing.T) {
	at := time.UnixMilli(1000)
	earlier := &v1.Release{Candidate: "list-candidate", Host: "ship-1"}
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
	if got := assurance.AwaitedBy(
		next,
		"fleet",
		"rest",
	); !slices.Equal(
		got,
		[]string{"canary unknown", "save failed"},
	) {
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

// A share of the traffic shows whether the rest may follow. The first step on a
// service runs without the claim that only it can bring, and the second waits.
func TestOperationWaitsForItsOwnStep(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.owing("service:api")
	w.decides("plan", &v1.ActRequest{Action: &v1.ActRequest_Plan{Plan: &v1.ReleasePlan{
		Outcome: "Everybody has version 2", Reason: "A share shows the risk",
		Claims: []*v1.ReleaseClaim{{Id: "canary", Expected: "The share answers"}},
		Steps: []*v1.PlanStep{
			{Id: "share", Action: "deploy to a share", Resources: []string{"service:api"}},
			{Id: "all", Action: "promote", Resources: []string{"service:api"}, Requires: []string{"canary"}},
		},
	}}})
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.shipping("unnamed", w.proposal("unnamed", "service", "api", "deploy", "v1", "v2"))
	w.in("list", "unnamed", transitionWaiting, "propose this again with the step")
	share := w.proposal("share", "service", "api", "deploy", "v1", "v2")
	share.Step, share.Replaces = "share", []string{"unnamed"}
	w.shipping("share", share)
	w.in("list", "share", transitionDone, "")
	all := w.proposal("all", "service", "api", "deploy", "v2", "v3")
	all.Step = "other"
	_, err := w.ships("wrong", all)
	refusedWith(t, err, "does not change service:api")
	all.Step = "all"
	w.shipping("all", all)
	w.in("list", "all", transitionWaiting, "canary unknown")
	w.has("api", "v2")
	view := w.assured()
	if held := view.Steps[0].Held; held != "service:api is confirmed" {
		t.Errorf("the first step is held by %q", held)
	}
	if held := view.Steps[1].Held; !strings.Contains(held, "service:api is withheld") ||
		!strings.Contains(held, "canary unknown") {
		t.Errorf("the second step is held by %q", held)
	}
}

// A restoration that somebody permitted may go, although what it takes back is confirmed.
func TestViewOffersAPermittedRestoration(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.owing("service:api")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.shipping("up", w.proposal("up", "service", "api", "deploy", "v1", "v2"))
	w.in("list", "up", transitionDone, "")
	at := func() *v1.ResourceView { return w.assured().Resources[0] }
	if got := at(); got.State != resourceConfirmed {
		t.Fatalf("the change is %v", got)
	}
	back := w.proposal("back", "service", "api", "restore", "v2", "v1")
	back.Restores = "up"
	if _, err := w.ships("back", back); err != nil {
		t.Fatal(err)
	}
	if got := at(); got.State != resourceWithheld ||
		!strings.Contains(got.Detail, "nobody has permitted to restore service:api") {
		t.Fatalf("the restoration nobody permitted is %v", got)
	}
	w.permit("list", "undo", &v1.ShippingInstruction{}, "restore service api")
	if got := at(); got.State != resourceAuthorized {
		t.Fatalf("the permitted restoration is %v", got)
	}
}

// A member that takes over from a shared Release reads the instructions that
// the former host selected, although only that record keeps the texts.
func TestInheritedGuidanceStaysReadable(t *testing.T) {
	y := newYard(t)
	y.write(guidance.Guide, "Push to deploy.\n")
	y.agree()
	sharedCommit := y.commit(y.base, map[string]string{"list": shippedList})
	for _, id := range []string{"list", "notes"} {
		y.design(id, sharedCommit, y.to("app"))
	}
	y.settle()
	y.edit("list", func(s *state) {
		if err := y.planGuidance(t.Context(), s, s.release("list-candidate")); err != nil {
			t.Fatal(err)
		}
	})
	host := y.state("list").release("list-candidate")
	if len(host.GetGuidance()) == 0 {
		t.Fatalf("the host selected nothing: %v", host)
	}
	shared := proto.CloneOf(host)
	shared.Candidate, shared.Host = "notes-candidate", "list"
	y.edit("notes", func(s *state) {
		// It was withdrawn and resumed since, by a Release of the member's own.
		s.remember(shared)
		next := &v1.Release{Candidate: "notes-candidate"}
		resume(next, s.record.Withdrawn["notes-candidate"])
		s.Releases = append(s.Releases, next)
	})
	view, err := y.guidanceView(t.Context(), y.state("notes"), nil, &v1.InspectRequest{Id: "notes-candidate"})
	if err != nil {
		t.Fatal(err)
	}
	if text := view.Msg.Guidance[0].Documents[0].Effective.Text; text != "Push to deploy.\n" {
		t.Fatalf("the recorded guide reads %q", text)
	}
}

// One look at a Release answers from one read of the queue and the Designs,
// however many resources it asks the gates about.
func TestViewReadsTheRecordsOnce(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app", "rest")
	ctx := readOnce(t.Context())
	first, _, err := y.laneOf(ctx, y.state("list"))
	if err != nil {
		t.Fatal(err)
	}
	designs, err := y.designs(ctx, first)
	if err != nil || len(designs) == 0 {
		t.Fatalf("read %v, %v", designs, err)
	}
	if _, err = y.permitStep(ctx, y.state("list"), y.released("list"), y.state("list").candidate("list-candidate"),
		y.target("app"), "", false); err != nil {
		t.Fatal(err)
	}
	again, _, err := y.laneOf(ctx, y.state("list"))
	if held := readingsOf(ctx); err != nil || again != first || len(held.lanes) != 1 || len(held.designs) != 1 {
		t.Fatalf("a gate read for itself: %v, %v", held, err)
	}
	if fresh, _, _ := y.laneOf(t.Context(), y.state("list")); fresh == first {
		t.Fatal("a pass answers from an old read")
	}
}
