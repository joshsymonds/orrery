package delivery

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// otherList works like shippedList and is another executable.
const otherList = "#!/bin/sh\necho '[]' # other\n"

func (y *yard) hold(design string) {
	y.t.Helper()
	y.tell(design, "wait", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.settle()
}

// unhold ends the hold of list.
func (y *yard) unhold() {
	y.t.Helper()
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "wait"})
	y.settle()
}

// ships publishes a Design's work and expects the executable to be there.
func (y *yard) ships(design, content string) {
	y.t.Helper()
	y.publish(design)
	y.settle()
	y.holds("app", content)
}

// A batch that was planned and then set aside replaces what the batch that
// shipped meanwhile has left at the destination.
func TestResumedBatchFollowsAnotherRelease(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.singleton(shippedList, "app")
	y.hold("list")
	y.design("notes", y.commit(y.base, map[string]string{"list": otherList}), nil)
	y.settle()
	y.ships("notes", otherList)
	y.unhold()
	y.wantStates("active list; released notes")
	y.ships("list", shippedList)
	y.wantStates("released list; released notes")
	if r := y.released("list"); installs(r) != 1 || r.Waiting != "" {
		t.Fatalf("want one installation and nothing left to decide: %v", r)
	}
}

// A batch that was set aside and can go on takes the place of one that cannot.
func TestAsideBatchReplacesAnImpededOne(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.hold("list")
	y.design("notes", y.commit(y.base, map[string]string{"list": otherList}), nil)
	y.settle()
	y.wantStates("aside list; active notes")
	y.hold("notes")
	y.wantStates("aside list; active notes")
	y.unhold()
	y.wantStates("active list; aside notes")
	y.ships("list", shippedList)
}

// The base of later work is what was written last, whatever froze first.
func TestBaseIsTheLatestWrite(t *testing.T) {
	y := newYard(t)
	y.agree()
	notes := y.commit(y.base, map[string]string{"list": otherList})
	revision := y.commit(notes, map[string]string{"list": shippedList})
	y.design("list", revision, nil)
	y.settle()
	y.hold("list")
	y.design("notes", notes, nil)
	y.settle()
	y.ships("notes", otherList)
	y.unhold()
	y.ships("list", shippedList)
	y.wantStates("released list; released notes")

	y.design("more", y.commit(notes, map[string]string{"other": "more\n"}), nil)
	y.settle()
	if last := y.lane().Batches[2]; last.Host != last.Id || last.Base != revision {
		t.Fatalf("more would remove the released list: %v", last)
	}
}

// aside has an accepted combination of list and notes planned and then held,
// while the Design third, whose work it contains, has the target. It returns
// the ID of the combination.
func (y *yard) aside() string {
	y.t.Helper()
	y.part("app", "verify")["checks"] = []any{map[string]any{"name": "runs", "argv": []string{y.target("app")}}}
	id := y.pair()
	y.accept(id)
	y.settle()
	y.hold("list")
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	if n := len(y.state(id).Releases); n != 0 {
		y.t.Fatalf("the batch that was set aside keeps %d Releases", n)
	}
	return id
}

// A combination that comes back is planned again, for what the destination
// holds then, and written once. Its acceptance still stands.
func TestResumedCombinationIsPlannedAgain(t *testing.T) {
	y := newYard(t)
	id := y.aside()
	const earlier = "#!/bin/sh\necho null\n"
	y.ships("third", earlier)
	before := y.state(id)
	y.unhold()
	y.wantStates("active list notes; released third")

	s := y.state(id)
	r := hosted([]*state{s}, y.lane().Batches[0])
	if r == nil {
		t.Fatal("the combination has its target and no Release")
	}
	plan, err := s.rollout(r.Candidate)
	if err != nil || plan == nil {
		t.Fatalf("want a plan: %v %v", plan, err)
	}
	if got := plan.Plan.Stages[0].Destinations[0].Expect; got != digest(earlier) {
		t.Fatalf("the plan replaces %s, and third left %s", got, digest(earlier))
	}
	if i := s.invocation(r.Execution); i.GetState() != queued || before.invocation(i.Id) != nil {
		t.Fatalf("want a new Shipper: %v", i)
	}
	if len(s.Reviews) != len(before.Reviews) || len(s.Candidates) != len(before.Candidates) ||
		len(s.Attempts) != len(before.Attempts) {
		t.Fatal("the combination was accepted again")
	}

	y.ships(id, shippedList)
	y.wantStates("released list notes; released third")
	s = y.state(id)
	if len(s.Releases) != 1 || len(s.Releases[0].Attempts) != 1 || installs(s.Releases[0]) != 1 {
		t.Fatalf("want one Release with one effect: %v", s.Releases)
	}
	for _, design := range []string{"list", "notes"} {
		if shared := y.released(design); !shared.GetReleased() || len(shared.Attempts) != 1 ||
			!proto.Equal(shared.Attempts[0], s.Releases[0].Attempts[0]) {
			t.Fatalf("%s lacks the shared receipt: %v", design, shared)
		}
	}
}

// A combination that comes back during its Review ships only once accepted.
func TestResumedCombinationAwaitsItsAcceptance(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.hold("list")
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.publish("third")
	y.settle()
	y.unhold()
	y.wantStates("active list notes; released third")
	if n := len(y.state(id).Releases); n != 0 {
		t.Fatalf("%d Releases without an acceptance", n)
	}
	y.accept(id)
	y.settle()
	y.ships(id, shippedList)
	if n := len(y.state(id).Releases); n != 1 {
		t.Fatalf("want one Release, got %d", n)
	}
}

// A combination whose member changed while it was aside never comes back.
func TestStaleCombinationStaysWithdrawn(t *testing.T) {
	y := newYard(t)
	id := y.aside()
	y.edit("notes", func(s *state) { s.change("notes-change").Candidate = "newer" })
	y.settle()
	y.ships("third", "#!/bin/sh\necho null\n")
	y.unhold()
	if s := y.state(id); !s.closed() || len(s.Releases) != 0 {
		t.Fatalf("the stale combination can still ship: %v", s.Releases)
	}
	if b := y.lane().Batches[0]; b.State != batchDissolved {
		t.Fatalf("the stale batch is %s", b.State)
	}
}

// A combination that resumed is what the destination has. Its record stays
// open for the owner's decision about its health.
func TestResumedCombinationStaysOpen(t *testing.T) {
	y := newYard(t)
	y.part("app", "verify")["checks"] = []any{
		map[string]any{"name": "smoke", "argv": []string{"/bin/sh", "-c", "grep -q good " + y.target("health")}},
	}
	id := y.pair()
	y.accept(id)
	y.settle()
	y.hold("list")
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.install("health", "good\n")
	y.publish("third")
	y.settle()
	y.unhold()
	y.wantStates("active list notes; released third")
	y.install("health", "bad\n")
	y.ships(id, shippedList)
	if s := y.state(id); s.closed() || s.Releases[0].Health != "failed" {
		t.Fatalf("nobody can decide about the failed combination: %v", s.Releases)
	}
}

// A rollout that stopped before it wrote needs a decision, so other work goes
// first. The decision takes what the destination holds then.
func TestStoppedRolloutLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.singleton(shippedList, "app")
	y.install("app", "#!/bin/sh\necho mine\n")
	y.publish("list")
	y.settle()
	if r := y.released("list"); !strings.Contains(r.Waiting, "stopped") || len(r.Attempts) != 0 {
		t.Fatalf("an unexpected program was replaced: %v", r)
	}
	y.design("notes", y.commit(y.base, map[string]string{"list": otherList}), nil)
	y.settle()
	y.wantStates("aside list; active notes")
	y.ships("notes", otherList)
	y.wantStates("aside list; released notes")
	if err := y.decide("again", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Replace it"}); err != nil {
		t.Fatal(err)
	}
	// The Shipper had asked for it already, so it goes on by itself.
	y.settle()
	y.wantStates("released list; released notes")
	y.holds("app", shippedList)
}

// Looking again after an unexpected change replaces what is there now.
func TestRetryReplacesWhatTheDestinationHolds(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.install("app", "#!/bin/sh\necho mine\n")
	y.publish("list")
	y.holds("app", "#!/bin/sh\necho mine\n")
	if err := y.decide("again", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Replace it"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("app", shippedList)
}

// The queue shows a batch that was set aside however many finished after it.
func TestViewShowsOldAsideBatch(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	l := y.lane()
	l.Batches[0].State = batchAside
	for n := range recentBatches + 1 {
		l.Batches = append(l.Batches, &v1.ShippingBatch{Id: "done-" + strconv.Itoa(n), State: batchReleased})
	}
	if err := y.saveLane(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(y.view("notes").Batches, func(b *v1.ShippingBatchView) bool {
		return b.Batch.State == batchAside
	}) {
		t.Fatal("nobody sees that list waits")
	}
}

// A Release says nothing about work that its Change has moved on to.
func TestReleaseLeavesNewerWorkOpen(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.edit("list", func(s *state) {
		k := s.candidate("list-candidate")
		s.change("list-change").Candidate = "newer"
		s.publicationDone(k)
		if s.change("list-change").Phase == released {
			t.Error("the newer work counts as released")
		}
	})
}

// A combination that already gave up its place once keeps it while a failed
// check is corrected.
func TestFailedCheckKeepsThePlace(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	owns := func(d *v1.Design) { d.Changes[0].Commission.Owned = []string{"notes"} }
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, owns)
	y.design("second", second, owns)
	y.settle()
	shipped := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", shipped, nil)
	y.settle()
	y.ships("list", shippedList)
	y.resolved(y.lane().Batches[0].Id, first, second, nil)
	y.settle()
	y.wantStates("dissolved first second; released list; active first second")

	y.git("checkout", "-q", "--detach", shipped)
	y.git("merge", "-q", "-s", "ours", "-m", "Merge the first", first)
	y.resolved(y.lane().Batches[2].Id, y.git("rev-parse", "HEAD"), second,
		map[string]string{"list": "#!/bin/sh\nexit 1\n"})
	y.settle()
	y.design("more", y.commit(shipped, map[string]string{"other": "more\n"}), nil)
	y.settle()
	b := y.lane().Batches[2]
	if why := y.state(b.Id).impediment(); why != failedCheck {
		t.Fatalf("want a failed check, got %q", why)
	}
	y.wantStates("dissolved first second; released list; active first second")
}
