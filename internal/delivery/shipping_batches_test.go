package delivery

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// together lets two entries share a batch.
func (y *yard) together() {
	y.policy["limit"] = 2
	y.policy["interface"] = []any{map[string]string{
		"id": "both", "command": "./list && grep -q notes notes", "assertion": "Both changes work",
	}}
}

// pair freezes the Designs list and notes as one batch, and returns the ID of
// the combination.
func (y *yard) pair(targets ...string) string {
	y.t.Helper()
	if targets == nil {
		targets = []string{"app"}
	}
	y.together()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.to(targets...))
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), y.to(targets...))
	y.settle()
	b := y.lane().Batches[0]
	if len(b.Members) != 2 || b.Host != b.Id {
		y.t.Fatalf("want one combination of two Designs: %v", b)
	}
	return b.Id
}

// states shows the batches of the lane with their members, oldest first.
func (y *yard) states() string {
	y.t.Helper()
	batches := y.lane().Batches
	out := make([]string, 0, len(batches))
	for _, b := range batches {
		names := append(make([]string, 0, 1+len(b.Members)), b.State)
		for _, m := range b.Members {
			names = append(names, m.Design)
		}
		out = append(out, strings.Join(names, " "))
	}
	return strings.Join(out, "; ")
}

func (y *yard) wantStates(want string) {
	y.t.Helper()
	if got := y.states(); got != want {
		y.t.Fatalf("batches are %q, want %q", got, want)
	}
}

func (y *yard) notices(id, cause string) int {
	y.t.Helper()
	n := 0
	s := y.state(id)
	recipient := owner
	if cause == "combination not assembled" {
		recipient = s.DirectorSession
	}
	for _, notice := range s.Notices {
		if notice.Cause == cause && notice.Recipient == recipient {
			n++
		}
	}
	return n
}

// move commits a file to main, which is the policy's base in some tests.
func (y *yard) move() {
	y.t.Helper()
	y.write("other", "other\n")
	y.git("add", "-A")
	y.git("commit", "-qm", "Move main")
}

// The first wake of a lane that has no row yet survives a full scan that is
// taken with it, and a first decision that failed is repeated.
func TestFirstLaneWakeIsKept(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		d.Changes[0].Commission.Target = targetAccepted
	})
	y.dirty = nil
	y.edit("list", func(s *state) {
		// The Director has returned from the earlier acceptance-only handoff.
		for _, i := range s.Invocations {
			if i.Role == director && i.State == queued {
				i.State = ended
			}
		}
		s.Changes[0].Commission.Target = ""
	})
	y.wakeDesign("")
	if err := y.drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	y.Wait()
	if len(y.lane().Selections) == 0 {
		t.Fatal("the lane never decided about its first work")
	}
}

// Work waits under a policy that cannot be used, and its owner learns why.
func TestLaneReportsUnusablePolicy(t *testing.T) {
	t.Parallel()
	for want, change := range map[string]func(map[string]any){
		"patience": func(p map[string]any) { p["patience"] = 5 },
		"zone": func(p map[string]any) {
			p["windows"] = []any{map[string]string{"start": "09:00", "end": "17:00", "zone": "Europe/Berln"}}
		},
		"start":    func(p map[string]any) { p["windows"] = []any{map[string]string{"start": "9am", "end": "17:00"}} },
		"negative": func(p map[string]any) { p["limit"] = -1 },
		"missing":  func(p map[string]any) { p["base"] = "refs/heads/missing" },
	} {
		t.Run(want, func(t *testing.T) {
			y := newYard(t)
			change(y.policy)
			y.singleton(shippedList, "app")
			y.settle()
			view := y.view("list")
			if n := y.notices("list", "shipping policy invalid"); n != 1 || len(view.Batches) != 0 ||
				!strings.Contains(view.Targets[0].Why, want) {
				t.Fatalf("want one notice and a block that names %q, got %d and %v", want, n, view.Targets)
			}
		})
	}
}

// The owner's limit applies even without a project interface command.
func TestOwnerLimitWithoutInterfaceChecks(t *testing.T) {
	y := newYard(t)
	y.agree()
	two := int64(2)
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.tell("list", "two", &v1.ShippingInstruction{Text: "Two at once", Limit: &two, Repository: true})
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()
	y.wantStates("active list notes")
}

// A batch that needs a correction gives its place to other work and has it
// back afterwards.
func TestConflictLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	owns := func(path string) func(*v1.Design) {
		return func(d *v1.Design) { d.Changes[0].Commission.Owned = []string{path} }
	}
	y.design("first", first, owns("notes"))
	y.design("second", second, owns("notes"))
	y.settle()
	id := y.lane().Batches[0].Id
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.settle()
	y.wantStates("aside first second; active list")
	y.publish("list")
	y.holds("app", shippedList)

	merged := y.resolved(id, first, second, nil)
	y.settle()
	y.wantStates("dissolved first second; released list; active first second")
	again := y.state(y.lane().Batches[2].Id)
	if objective := again.Changes[0].Commission.Objective; !strings.Contains(objective, merged) {
		t.Fatalf("the Engineer does not learn of the earlier correction: %s", objective)
	}
	// This time they keep their place, or they might never ship.
	y.design("more", y.commit(y.base, map[string]string{"other": "more\n"}), nil)
	y.settle()
	y.wantStates("dissolved first second; released list; active first second")
}

// resolved submits the merge of two sources that an Engineer made by hand, and
// accepts it.
func (y *yard) resolved(id, first, second string, extra map[string]string) string {
	y.t.Helper()
	y.git("checkout", "-q", "--detach", first)
	y.git("merge", "-q", "-s", "ours", "-m", "Merge both", second)
	y.write("notes", "one\ntwo notes\n")
	for name, content := range extra {
		y.write(name, content)
	}
	y.git("add", "-A")
	y.git("commit", "-qm", "Keep both")
	merged := y.git("rev-parse", "HEAD")
	y.submitResolution(id, merged)
	return merged
}

func (y *yard) submitResolution(id, merged string) {
	y.t.Helper()
	if err := workspace.Pin(y.t.Context(), y.repo, merged); err != nil {
		y.t.Fatal(err)
	}
	if err := y.Controller.write(y.t.Context(), "engineer", &v1.ActRequest{DesignId: id, OperationId: "fix"},
		new(v1.ActResponse), func(s *state) error {
			k := s.combined("merged", merged)
			s.Candidates = append(s.Candidates, k)
			s.change(combinationChange).Candidate = "merged"
			i := s.invocation(s.change(combinationChange).Engineer)
			i.State, i.Status, i.Revision = ended, ready, merged
			if err := y.resolve(y.t.Context(), s, k.Submission); err != nil {
				return err
			}
			s.engineered(i, y.Controller.now())
			return nil
		}); err != nil {
		y.t.Fatal(err)
	}
}

// The policy's checks change while an Engineer corrects a combination. It owes
// those that it was frozen with, and its repair may need a file that no source
// owns.
func TestCorrectionUnderFrozenChecks(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	owns := func(d *v1.Design) { d.Changes[0].Commission.Owned = []string{"notes"} }
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, owns)
	y.design("second", second, owns)
	y.settle()
	y.policy["interface"] = []any{map[string]string{"id": "new", "command": "exit 1", "assertion": "Never"}}
	y.agree()
	y.design("later", y.commit(y.base, map[string]string{"other": "later\n"}), y.to("elsewhere"))
	y.settle()
	id := y.lane().Batches[0].Id
	y.resolved(id, first, second, map[string]string{"glue": "joins both\n", "list": shippedList})
	y.settle()
	if e := y.publish(id); !e.Confirmed {
		t.Fatalf("the corrected combination did not ship: %v", e)
	}
}

// Work that the owner holds after it was frozen does not hold up the rest.
func TestHeldBatchLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell("list", "wait", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()
	y.publish("notes")
	y.settle()
	y.wantStates("aside list; released notes")
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "wait"})
	y.settle()
	if last := y.lane().Batches[2]; last.Members[0].Design != "list" || last.Host != last.Id {
		t.Fatalf("list comes back on top of notes: %v", last)
	}
}

// When main contains a Candidate, the Shipper verifies its changes survived.
// Other work can proceed while that verification is outstanding.
func TestIncludedCandidateFreesTheTarget(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.agree()
	revision := y.commit(y.base, map[string]string{"list": shippedList})
	y.git("merge", "-q", "--no-ff", "-m", "Merge the list", revision)
	y.design("list", revision, nil)
	y.settle()
	b := y.lane().Batches[0]
	s := y.state(b.Host)
	ch := s.change(combinationChange)
	if b.Host != b.Id || ch == nil || ch.Engineer == "" || len(s.Releases) != 0 || len(s.Reviews) != 0 {
		t.Fatalf("expected the Shipper to verify the integrated target, history %v", s.History)
	}
	y.base = y.git("rev-parse", "main")
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()
	y.wantStates("aside list; active notes")
	if y.state(b.Host).change(combinationChange).Engineer != ch.Engineer ||
		y.notices(b.Host, "combination not assembled") != 0 {
		t.Fatal("expected the same Shipper to continue verification without an assembly failure notice")
	}
}

// Sources agreed on different bases are combined on the newer one.
func TestCombinationOfDifferentBases(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.move()
	y.base = y.git("rev-parse", "main")
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), nil)
	y.settle()
	id := y.lane().Batches[0].Id
	if s := y.state(id); len(s.Candidates) != 1 || s.agreement().Base != y.base {
		t.Fatalf("the sources were not assembled: %v", s.History)
	}
}

// Main and a shared foundation advanced independently. The first source
// started on the foundation, the other carries it as part of its change.
func TestCombinationAcrossDivergedBases(t *testing.T) {
	y := newYard(t)
	y.together()
	y.policy["base"] = "refs/heads/main"
	y.agree()
	foundation := y.commit(y.base, map[string]string{"shared": "foundation\n"})
	first := y.commit(foundation, map[string]string{"list": shippedList})
	second := y.commit(foundation, map[string]string{"notes": "two notes\n"})
	y.move()
	main := y.git("rev-parse", "main")
	y.design("list", first, func(d *v1.Design) {
		d.Agreements[0].Base = foundation
		d.Candidates[0].Submission.Base = foundation
	})
	y.design("notes", second, nil)
	y.settle()
	b := y.lane().Batches[0]
	state := y.state(b.Id)
	if len(b.Members) != 2 || len(state.Candidates) != 1 || state.agreement().Base != main {
		t.Fatalf("expected joint assembly on %s, got %v", main, b)
	}
	for _, input := range []string{main, first, second} {
		y.git("merge-base", "--is-ancestor", input, state.Candidates[0].Revision)
	}
}

// The owner can take a batch apart. Its members then ship one at a time.
func TestOwnerDissolvesBatch(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	refusedWith(
		t,
		y.instruct("typo", &v1.ShippingInstruction{Text: "Split", Dissolve: "ship-other"}),
		"unfinished batch",
	)
	y.tell("list", "split", &v1.ShippingInstruction{Text: "Separately", Dissolve: id})
	y.settle()
	y.wantStates("dissolved list notes; active list")
	if s := y.state(id); !s.closed() {
		t.Fatal("the combination still works")
	}
	y.publish("list")
	y.settle()
	y.wantStates("dissolved list notes; released list; active notes")
}

// Members that were rolled back together do not come back together. What
// changes or is granted again ships.
func TestRestoredBatchStaysOut(t *testing.T) {
	restored := func(t *testing.T) *yard {
		t.Helper()
		y := newYard(t)
		y.install("app", oldList)
		y.part("app", "verify")["checks"] = []any{
			map[string]any{"name": "smoke", "argv": []string{"/bin/sh", "-c", "grep -q good " + y.target("health")}},
		}
		y.part("app", "rollback")["approvals"] = []string{"grant"}
		id := y.pair()
		y.publish(id)
		if err := y.control(&v1.ControlRequest{DesignId: id, OperationId: "back", Action: &v1.ControlRequest_Rollout{
			Rollout: &v1.RolloutDecision{Candidate: id + "-1", Reason: "Broken", Rollback: y.paths("app")},
		}}); err != nil {
			t.Fatal(err)
		}
		y.settle()
		y.holds("app", oldList)
		y.wantStates("dissolved list notes")
		y.install("health", "good\n")
		return y
	}
	t.Run("changed member", func(t *testing.T) {
		y := restored(t)
		y.edit("notes", func(s *state) { s.change("notes-change").Candidate = "" })
		y.settle()
		y.wantStates("dissolved list notes; active list")
		if y.publish("list"); y.released("list").Failure != "" {
			t.Fatalf("the unaffected work did not ship: %v", y.released("list"))
		}
		y.holds("app", shippedList)
	})
	t.Run("granted again", func(t *testing.T) {
		y := restored(t)
		<-time.After(2 * time.Millisecond) // The grant is a later decision than the rollback.
		if err := y.grant("again", false, "app"); err != nil {
			t.Fatal(err)
		}
		y.settle()
		y.wantStates("dissolved list notes; active list notes")
	})
}

// Software that was removed again is no base for later work, although its
// Release was complete.
func TestRemovedSoftwareIsNoBase(t *testing.T) {
	y := newYard(t)
	y.install("app", oldList)
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	y.singleton(brokenList, "app")
	y.publish("list")
	y.settle()
	y.wantStates("released list")
	if err := y.decide("back", &v1.RolloutDecision{
		Candidate: "list-candidate", Reason: "Broken", Rollback: y.paths("app"),
	}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	y.settle()
	y.wantStates("dissolved list; active notes")
	if b := y.lane().Batches[1]; b.Host != "notes" || b.Base != "" {
		t.Fatalf("notes was put on top of the removed software: %v", b)
	}
}

// A destination that an earlier batch reached in a later stage has that
// batch's software, and a Candidate without it must be combined with it.
func TestBaseOfLaterStage(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.publish("list")
	y.settle()
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), y.to("rest"))
	y.settle()
	last := y.lane().Batches[1]
	if last.Host != last.Id || last.Base != y.state("list").Candidates[0].Revision {
		t.Fatalf("notes would replace the newer list: %v", last)
	}
}

// A member that is left over from a dissolved combination gets a Release of
// its own.
func TestSurvivorOfDissolvedCombination(t *testing.T) {
	y := newYard(t)
	later := strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Weekday().String()[:3])
	y.policy["windows"] = []any{map[string]any{"days": []string{later}, "start": "10:00", "end": "11:00"}}
	y.pair()
	y.settle()
	if r := y.released("list"); r.GetHost() == "" {
		t.Fatalf("want the shared Release to be linked while the window is closed: %v", r)
	}
	y.edit("notes", func(s *state) { s.Execution = withdrawn })
	y.settle()
	y.wantStates("dissolved list notes; active list")
	y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", IgnoreWindows: true})
	y.settle()
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("list did not ship: %v", e)
	}
}

// A Candidate that is retained after an amendment continues the rollout that
// it had begun.
func TestRetainedCandidateContinues(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "not-yet", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
	y.publish("list")
	y.edit("list", func(s *state) { s.Generation++ })
	y.settle()
	y.wantStates("dissolved list")
	y.edit("list", func(s *state) {
		s.Candidates[0].RetainedGeneration = s.Generation
		s.Agreements = append(s.Agreements, s.Agreements[0])
	})
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "not-yet"})
	y.settle()
	y.wantStates("dissolved list; released list")
	y.holds("rest", shippedList)
	if r := y.released("list"); installs(r) != 2 {
		t.Fatalf("want one installation at each destination: %v", r)
	}
}

func TestMovedBaseRefusesPublication(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.singleton(shippedList, "app")
	y.move()
	if e := y.publish("list"); e.Confirmed || !strings.Contains(e.Uncertainty, "accept a new assembly") {
		t.Fatalf("a revision for the earlier base was not refused: %v", e)
	}
	y.holds("app", "")
}

// When the base moves during a rollout, the rest of it is combined again.
func TestBaseMovesDuringRollout(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "not-yet", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
	y.publish("list")
	y.move()
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "not-yet"})
	y.settle()
	y.wantStates("dissolved list; active list")
	y.holds("rest", "")
	id := y.lane().Batches[1].Host

	y.settle()
	y.publish(id)
	y.settle()
	y.holds("rest", shippedList)
	if r := y.released("list"); !r.Released || r.Host != id {
		t.Fatalf("list has no receipt of the new combination: %v", r)
	}
	if first := y.state("list").Releases[0]; len(first.Attempts) != 1 || first.Host != "" {
		t.Fatalf("the first receipt is gone: %v", first)
	}
}

// A role corrects a mistaken relation by recording it again or withdrawing it.
func TestRelationIsWithdrawn(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	relate := func(op string, r *v1.ShippingRelation) error {
		_, err := y.act("list", engineer, &v1.ActRequest{OperationId: op, Action: &v1.ActRequest_Relate{Relate: r}})
		return err
	}
	needs := func(design string) *v1.ShippingRelation {
		return &v1.ShippingRelation{
			Kind: "requires", WithDesign: design, WithChange: "notes-change", Reason: "It reads the notes",
		}
	}
	for op, r := range map[string]*v1.ShippingRelation{"wrong": needs("notse"), "right": needs("notes")} {
		if err := relate(op, r); err != nil {
			t.Fatal(err)
		}
	}
	y.settle()
	if y.states() != "" {
		t.Fatalf("list needs notes first: %s", y.states())
	}
	refusedWith(t, relate("no", &v1.ShippingRelation{Withdraw: "other"}), "right")
	for _, op := range []string{"wrong", "right"} {
		if err := relate("not-"+op, &v1.ShippingRelation{Withdraw: op, Reason: "A mistake"}); err != nil {
			t.Fatal(err)
		}
	}
	y.settle()
	y.wantStates("active list")
}

// A required Change counts wherever its Release went, also after its Design
// was Delivered.
func TestRequirementShippedElsewhere(t *testing.T) {
	y := newYard(t)
	y.policy["stages"] = []any{y.stage("server", "server"), y.stage("client", "app")}
	y.agree()
	y.design("server", y.commit(y.base, map[string]string{"list": shippedList}), y.to("server"))
	y.design("list", y.commit(y.base, map[string]string{"notes": "two\n"}), nil)
	if _, err := y.act("list", engineer, &v1.ActRequest{OperationId: "after", Action: &v1.ActRequest_Relate{
		Relate: &v1.ShippingRelation{
			Kind: "requires", WithDesign: "server", WithChange: "server-change", Reason: "It asks the server",
		},
	}}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.wantStates("active server")
	if _, err := y.act("server", shipper, &v1.ActRequest{
		OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target("server")},
	}); err != nil {
		t.Fatal(err)
	}
	y.edit("server", func(s *state) { s.Delivered = &v1.Fulfillment{Releases: []string{"server-candidate"}} })
	y.settle()
	y.wantStates("released server; active list")
}

// The owner can take a destination away until something is written.
func TestGrantNarrowsAWaitingRelease(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	later := strings.ToLower(time.Now().UTC().AddDate(0, 0, 3).Weekday().String()[:3])
	y.policy["windows"] = []any{map[string]any{"days": []string{later}, "start": "10:00", "end": "11:00"}}
	y.singleton(shippedList, "app", "rest")
	if err := y.grant("only-app", false, "app"); err != nil {
		t.Fatal(err)
	}
	y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", IgnoreWindows: true})
	y.settle()
	y.publish("list")
	y.settle()
	y.holds("app", shippedList)
	y.holds("rest", "")
	if r := y.released("list"); !r.Released {
		t.Fatalf("app was all that was left to do: %v", r)
	}
	refusedWith(t, y.grant("more", false, "app", "rest"), "publication has begun")
}

func TestSharedCommitDifferentArtifacts(t *testing.T) {
	y := newYard(t)
	y.agree()
	shared := y.commit(y.base, map[string]string{"list": shippedList, "notes": shippedList + "# notes\n"})
	y.design("list", shared, nil)
	y.design("other", shared, func(d *v1.Design) { d.Agreements[0].Artifact = "notes" })
	y.settle()
	y.wantStates("active list")
	y.publish("list")
	y.settle()
	y.wantStates("released list; active other")
}

func TestSharedCommitOverlappingDestinations(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.destination("rest")["approvals"] = []string{"grant", "owner-publish"}
	y.agree()
	shared := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", shared, nil)
	y.design("other", shared, y.to("app", "rest"))
	y.settle()
	y.wantStates("active list other")
	approve := func(id string) {
		y.tell(id, "yes-"+id, &v1.ShippingInstruction{Text: "Go", Approve: []string{"owner-publish"}})
	}
	approve("list")
	y.publish("other")
	y.settle()
	y.holds("app", shippedList)
	y.holds("rest", "")
	one := y.released("list")
	if !one.Released || len(one.Attempts) != 1 || len(one.Destinations) != 1 {
		t.Fatal(one)
	}
	approve("other")
	y.settle()
	y.holds("rest", shippedList)
	y.wantStates("released list other")
	two := y.released("other")
	if len(two.Attempts) != 2 || one.Attempts[0].OperationId != two.Attempts[0].OperationId {
		t.Fatal(one, two)
	}
}

func TestCombinationCheckOccurrences(t *testing.T) {
	y := newYard(t)
	y.policy["local"] = []string{"./list"}
	y.policy["interface"] = []any{
		map[string]string{"id": "both", "command": "./list", "assertion": "Runs with notes"},
		map[string]string{"id": "again", "command": "./list", "assertion": "Can run twice"},
	}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), nil)
	y.settle()
	b := y.lane().Batches[0]
	if b.Host != b.Id || len(y.state(b.Id).Candidates) != 1 {
		t.Fatal(b)
	}

	y.settle()
	view, err := y.acceptanceView(t.Context(), y.state(b.Id), y.state(b.Id).Candidates[0].Submission.Id)
	if err != nil || !view.Accepted {
		t.Fatal(view, err)
	}
	seen := map[string]bool{}
	for _, item := range view.Items {
		if item.Observation != "" {
			seen[item.Observation] = true
		}
	}
	if len(seen) != 3 {
		t.Fatal(view.Items)
	}
}

// Two Changes of one Design that need each other ship as one batch.
func TestCompanionsOfOneDesign(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	second := y.commit(y.base, map[string]string{"notes": "two notes\n"})
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		d.Changes = append(d.Changes, &v1.Change{
			Commission: &v1.Commission{Id: "more", Owned: []string{"notes"}, Blueprints: []string{"empty"}},
			Generation: 1, Engineer: "list-engineer", Candidate: "more-candidate", Revision: second, Phase: accepted,
		})
		d.Candidates = append([]*v1.Candidate{{
			Submission: &v1.Submission{Id: "more-candidate", Changes: []string{"more"}, Base: y.base},
			Revision:   second, Generation: 1, Assembler: "more", Constituents: map[string]string{"more": second},
		}}, d.Candidates...)
		d.Invocations = append(d.Invocations, &v1.Invocation{
			Id: "more-reviewer", Role: reviewer, State: ended, Generation: 1, Base: second,
			Subject: subject(candidateKind, "more-candidate"), ReviewTask: &v1.ReviewTask{Started: 1},
		})
		d.Reviews = []*v1.Review{{
			Candidate: "more-candidate", Generation: 1, Stage: "decision", Sealed: 1, Execution: "more-reviewer",
			Assignments: []string{"more-reviewer"}, Conclusion: v1.Conclusion_CONCLUSION_ACCEPTED,
		}}
		d.Relations = []*v1.ShippingRelation{
			{
				Id:         "a",
				Kind:       "requires",
				Change:     "list-change",
				WithDesign: "list",
				WithChange: "more",
				Reason:     "Together",
			},
			{
				Id:         "b",
				Kind:       "requires",
				Change:     "more",
				WithDesign: "list",
				WithChange: "list-change",
				Reason:     "Together",
			},
		}
	})
	y.settle()
	b := y.lane().Batches[0]
	if len(b.Members) != 2 {
		t.Fatalf("want both Candidates in one batch: %v", b)
	}

	y.settle()
	y.publish(b.Id)
	y.settle()
	s := y.state("list")
	if !s.release("list-candidate").GetReleased() || !s.release("more-candidate").GetReleased() {
		t.Fatalf("both Candidates need the shared receipt: %v", s.Releases)
	}
}

// Historical Review limits must not constrain a new combination or its recovery.
func TestReviewAllowanceOfCombinations(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.together()
	y.agree()
	now := y.Controller.now()
	agreed := func(timeout uint32) func(*v1.Design) {
		return func(d *v1.Design) {
			d.Agreements[0].ReviewLimits = &v1.ReviewLimits{Starts: 200, Seconds: 7200}
			d.Agreements[0].CheckTimeoutSeconds = timeout
			d.Reviews = []*v1.Review{{
				Candidate: d.Candidates[0].Submission.Id, Generation: 1, Remaining: 150,
				Started: now.UnixMilli(), Deadline: now.Add(90 * time.Minute).UnixMilli(),
			}}
		}
	}
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), agreed(60))
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), agreed(600))
	y.settle()
	first := y.lane().Batches[0].Id
	a := y.state(first).agreement()
	if a.ReviewLimits != nil || a.CheckTimeoutSeconds != 600 {
		t.Fatalf("want what the sources agreed and left: %v and %d", a.ReviewLimits, a.CheckTimeoutSeconds)
	}
	y.edit(first, func(s *state) {
		s.beginReview(s.Candidates[0], s.Changes[0].Engineer, "", now)
		r := s.Reviews[0]
		r.Remaining, r.Deadline = 40, y.Controller.now().Add(10*time.Minute).UnixMilli()
	})
	y.move()
	y.settle()
	second := y.lane().Batches[1].Id
	if limits := y.state(second).agreement().ReviewLimits; limits != nil {
		t.Fatalf("the base moved and the allowance started over: %v", limits)
	}
	y.edit(second, func(s *state) {
		s.beginReview(s.Candidates[0], s.Changes[0].Engineer, "", now)
		s.incomplete(s.Reviews[0], "insufficient time", y.Controller.now())
	})
	y.design("other", y.commit(y.git("rev-parse", "main"), map[string]string{"more": "more\n"}), nil)
	y.settle()
	if b := y.lane().Batches[1]; b.State != batchAside {
		t.Fatalf("an inconclusive combination holds up other work: %v", b)
	}
	if err := y.Controller.write(t.Context(), owner, &v1.ControlRequest{DesignId: second, OperationId: "more"},
		new(v1.ControlResponse), func(s *state) error {
			return y.Controller.control(t.Context(), s, &v1.ControlRequest{Action: &v1.ControlRequest_Discovery{
				Discovery: &v1.DiscoveryGrant{Candidate: s.Candidates[0].Submission.Id, Risk: "Nobody looked yet"},
			}}, new(v1.ControlResponse))
		}); err != nil {
		t.Fatal(err)
	}
	if r := y.state(second).Reviews[1]; r.Remaining != 0 || r.Deadline != 0 || r.Stage != planning {
		t.Fatalf("expected fresh planning without legacy limits: %v", r)
	}
}

// A hosted failure that arrives after the combination shipped still reaches
// the Design that answers for it. A check with no result blames nobody.
func TestLateHostedResult(t *testing.T) {
	y := newYard(t)
	y.policy["local"] = []string{"test -s notes"}
	finish := y.target("finish")
	t.Cleanup(func() {
		// Release the waiting command even if an assertion fails before publication.
		if t.Failed() {
			if err := os.WriteFile(finish, nil, 0o600); err != nil {
				t.Error(err)
			}
			y.Wait()
		}
	})
	y.policy["hosted"] = []any{
		map[string]string{"id": "ci", "command": "until test -e " + finish + "; do sleep 0.01; done; exit 1"},
		map[string]string{"id": "none", "command": "exit 75"},
	}
	id := y.pair()

	// The hosted check runs until the end, so nothing here can wait for quiet.
	until := func(what string, done func() bool) {
		t.Helper()
		limit := time.After(20 * time.Second)
		for !done() {
			select {
			case <-limit:
				t.Fatal("never saw " + what)
			case <-time.After(10 * time.Millisecond):
			}
			y.pass(id)
			y.pass(laneID(y.repo))
		}
	}
	until("a Shipper", func() bool { return y.state(id).release(id+"-1").GetExecution() != "" })
	y.publish(id)
	// The local checks race. The order at selection determines who answers
	// for a late failure, and must be preserved through publication.
	until("the release", func() bool {
		batches := y.lane().Batches
		return len(batches) == 1 && batches[0].Id == id && batches[0].State == batchReleased
	})
	if !slices.Equal(members(y.state(id).combination()), members(y.lane().Batches[0])) {
		t.Fatalf("batch members changed at publication: %s", y.states())
	}
	if y.state(id).closed() {
		t.Fatal("the combination closed before its hosted check ended")
	}
	if err := os.WriteFile(finish, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	y.Wait()
	y.settle()
	members := y.lane().Batches[0].Members
	last := y.state(members[len(members)-1].Design)
	if len(last.Observations) != 2 || last.Observations[1].GetExitCode() != 1 {
		t.Fatalf("want the one failure routed: %v", last.Observations)
	}
	if !y.state(id).closed() || y.notices(id, "hosted check gave no result") != 1 {
		t.Fatalf("want the combination ended and one notice: %v", y.state(id).Notices)
	}
	if !slices.ContainsFunc(
		hostedResults(y.state(id)),
		func(h *v1.HostedResult) bool { return h.State == "no result" },
	) {
		t.Fatal("the view calls a missing result a failure")
	}
}

// The owner still decides about an unhealthy combination after another target
// of the project shipped.
func TestUnhealthyCombinationStaysOpen(t *testing.T) {
	y := newYard(t)
	y.install("app", oldList)
	y.policy["stages"] = []any{y.stage("one", "app", "elsewhere")}
	y.part("app", "verify")["checks"] = []any{
		map[string]any{"name": "smoke", "argv": []string{"/bin/sh", "-c", "exit 1"}},
	}
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	id := y.pair()
	y.publish(id)
	y.design("other", y.commit(y.base, map[string]string{"other": "other\n"}), y.to("elsewhere"))
	y.settle()
	if _, err := y.act("other", shipper, &v1.ActRequest{
		OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target("elsewhere")},
	}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if err := y.control(&v1.ControlRequest{DesignId: id, OperationId: "back", Action: &v1.ControlRequest_Rollout{
		Rollout: &v1.RolloutDecision{Candidate: id + "-1", Reason: "Broken", Rollback: y.paths("app")},
	}}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("app", oldList)
}

// Journey 10 between its two Directors: a controller that stops after it
// linked one member links the other later, without another write.
func TestLinkingResumesBetweenMembers(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.publish(id)
	host, l := y.state(id), y.lane()
	r := host.release(id + "-1")
	if err := y.link(t.Context(), l.Batches[0], l.Batches[0].Members[0], r, nil); err != nil {
		t.Fatal(err)
	}
	first, second := l.Batches[0].Members[0].Design, l.Batches[0].Members[1].Design
	if !y.released(first).GetReleased() || y.released(second).GetReleased() {
		t.Fatal("want exactly one member linked before the controller stops")
	}
	next := New(y.db, nil, y.dir, "local", y.log, nil)
	next.now = y.Controller.now
	y.Controller = next
	y.settle()
	operations := map[string]bool{}
	for _, design := range []string{first, second} {
		s, directors := y.state(design), y.directors(design)
		linked := s.release(design + "-candidate")
		if !linked.GetReleased() || len(linked.Attempts) != 1 || directors != 1 {
			t.Fatalf("%s needs one receipt and one Director, got %v and %d", design, linked, directors)
		}
		operations[linked.Attempts[0].OperationId] = true
	}
	if len(operations) != 1 {
		t.Fatalf("one write has several identities: %v", operations)
	}
}

// Asking for acceptance does not hide a check that fails afterwards.
func TestRequestShowsLaterFailure(t *testing.T) {
	y := newYard(t)
	y.policy["local"] = []string{"exit 3"}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	if _, err := y.act("list", engineer, &v1.ActRequest{
		OperationId: "ask", Action: &v1.ActRequest_Request{Request: "list-candidate"},
	}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	view, err := y.acceptanceView(t.Context(), y.state("list"), "list-candidate")
	if err != nil ||
		!slices.ContainsFunc(view.Items, func(i *v1.AcceptanceItem) bool { return i.Standing == "failed" }) {
		t.Fatalf("the failure is not shown: %v %v", view, err)
	}
}

// A decision about the release queue reads no Design's history.
func TestLaneReadsNoHistory(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	designs, err := y.designs(t.Context(), y.lane())
	if err != nil || len(designs) != 1 {
		t.Fatal(designs, err)
	}
	if n := len(designs[0].History); n != 0 {
		t.Fatalf("read %d entries of the history", n)
	}
}

// One more build is allowed after a failed one, also for a package that the
// Candidate named, and later policies do not change what a Release installs.
func TestNamedPackageIsBuiltAgain(t *testing.T) {
	y := newYard(t)
	ready, trusted := y.target("ready"), y.target("trusted")
	if err := os.Mkdir(trusted, 0o700); err != nil {
		t.Fatal(err)
	}
	y.staged("app", "rest")
	y.policy["artifact"] = map[string]any{
		"configuration": "release", "output": "dist/list", "trusted": trusted, "timeoutSeconds": 60,
		"build": "test -e " + ready + " && mkdir -p dist && cp source dist/list",
	}
	y.write("source", shippedList)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "new\n"}), func(d *v1.Design) {
		d.Agreements[0].Artifact, d.Agreements[0].Destinations = "dist/list", y.paths("app", "rest")
		d.Candidates[0].Submission.Package = &v1.Package{Digest: digest(shippedList), Size: int64(len(shippedList))}
	})
	y.settle()
	if r := y.released("list"); r.Builds != 1 || r.Execution != "" {
		t.Fatalf("want one failed build: %v", r)
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := y.decide("again", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Repaired"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if r := y.released("list"); r.Execution == "" {
		t.Fatalf("the repaired build was not used: %v", r)
	}
	object(t, y.policy["artifact"])["build"] = "make other"
	y.agree()
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), y.to("other"))
	y.settle()
	if err := os.RemoveAll(filepath.Join(y.dir, "packages")); err != nil {
		t.Fatal(err)
	}
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("the established package was not found again: %v", e)
	}
}

// A paused Design that ran the first build does not keep another from asking
// for the next one.
func TestPausedDesignSharesItsBuild(t *testing.T) {
	y := newYard(t)
	ready := y.target("ready")
	y.policy["stages"] = []any{y.stage("one", "app", "elsewhere")}
	y.policy["artifact"] = map[string]any{
		"configuration": "release", "output": "dist/list", "timeoutSeconds": 60,
		"build": "test -e " + ready + " && mkdir -p dist && cp source dist/list",
	}
	y.write("source", shippedList)
	y.agree()
	shared := y.commit(y.base, map[string]string{"notes": "new\n"})
	built := func(target string) func(*v1.Design) {
		return func(d *v1.Design) {
			d.Agreements[0].Artifact, d.Agreements[0].Destinations = "dist/list", y.paths(target)
		}
	}
	y.design("list", shared, built("app"))
	y.settle()
	y.edit("list", func(s *state) { s.Execution = paused })
	y.design("notes", shared, built("elsewhere"))
	y.settle()
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := y.control(&v1.ControlRequest{DesignId: "notes", OperationId: "again", Action: &v1.ControlRequest_Rollout{
		Rollout: &v1.RolloutDecision{Candidate: "notes-candidate", Reason: "Repaired"},
	}}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if r := y.released("notes"); r.Execution == "" {
		t.Fatalf("notes waits for the paused Design: %v", r)
	}
}

// A check that passed on the exact revision, command and environment is not
// run again for another Candidate of that revision.
func TestExactCheckRunsOnce(t *testing.T) {
	y := newYard(t)
	y.together()
	count := y.target("count")
	y.policy["local"] = []string{"echo ran >> " + count + "; test -s notes"}
	y.agree()
	runs := func(want int, why string) {
		t.Helper()
		data, err := os.ReadFile(count)
		if err != nil || strings.Count(string(data), "ran") != want {
			t.Fatalf("%s: want %d runs: %q %v", why, want, data, err)
		}
	}
	revision := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", revision, nil)
	before := y.state("list")
	if !before.reviewAccepted(before.Candidates[0]) || len(before.Candidates[0].Checks) != 0 {
		t.Fatal("the Review should stand before the first local release check runs")
	}
	y.settle()
	runs(1, "first Candidate")
	y.edit("list", func(s *state) {
		again := proto.CloneOf(s.Candidates[0])
		again.Submission.Id, again.Checks = "again", nil
		s.Candidates = append(s.Candidates, again)
		s.Changes[0].Candidate = "again"
	})
	y.acceptSource("list")
	y.settle()
	s := y.state("list")
	runs(1, "the same revision again")
	again := s.candidate("again")
	if !s.reviewAccepted(again) || len(again.Checks) != 1 {
		t.Fatalf("expected the accepted Candidate to carry one reused check: %v", again)
	}
	last := func(o *v1.Observation) bool { return o.Id == again.Checks[0] }
	o := s.Observations[slices.IndexFunc(s.Observations, last)]
	if !slices.Equal(o.Evidence.Observations, []string{s.candidate("list-candidate").Checks[0]}) ||
		o.Evidence.Subject.Id != "again" {
		t.Fatalf("the reused result does not name its source: %v", o)
	}
}

// A combination whose revision is one of its sources has the results that the
// source has.
func TestCombinationReusesItsSource(t *testing.T) {
	y := newYard(t)
	y.together()
	count := y.target("count")
	y.policy["local"] = []string{"echo ran >> " + count + "; test -s notes"}
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	y.design("list", first, func(d *v1.Design) { d.Execution = paused })
	y.design("notes", y.commit(first, map[string]string{"notes": "two notes\n"}), nil)
	y.edit("list", func(s *state) { s.Execution = active })
	y.settle()
	b := y.lane().Batches[0]

	y.settle()
	if y.state(b.Id).Candidates[0].Revision != y.state("notes").Candidates[0].Revision {
		t.Fatalf("want the source's own revision: %v", b)
	}
	data, err := os.ReadFile(count)
	if err != nil || strings.Count(string(data), "ran") != 2 {
		t.Fatalf("want one run for each source and none for the combination: %q %v", data, err)
	}
	if !y.state(b.Id).publishable(y.state(b.Id).Candidates[0]) {
		t.Fatalf("the reused result does not count: %v %v", y.state(b.Id).Candidates, y.state(b.Id).Reviews)
	}
	if taken := y.view("list").Batches[0].Checks; taken != 1 {
		t.Fatalf("the queue reports %d checks for a combination that ran only its interface check", taken)
	}
}

// A reader of the queue waits for the next decision instead of asking again,
// also for one about another Design.
func TestQueueIsReadByVersion(t *testing.T) {
	y := newYard(t)
	y.staged("app")
	y.singleton(shippedList, "elsewhere")
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), y.to("elsewhere"))
	y.settle()
	first, err := y.inspect(t.Context(), "", &v1.InspectRequest{DesignId: "list", Part: shippingPart})
	if err != nil {
		t.Fatal(err)
	}
	next := make(chan *v1.InspectResponse, 1)
	go func() {
		again, waitErr := y.inspect(t.Context(), "", &v1.InspectRequest{
			DesignId: "list", Part: shippingPart, AfterVersion: first.Msg.Version,
		})
		if waitErr == nil {
			next <- again.Msg
		}
	}()
	y.pass(laneID(y.repo))
	select {
	case <-next:
		t.Fatal("nothing changed, and the reader was woken")
	default:
	}
	// This changes what the queue shows and no decision that the lane keeps.
	y.tell("notes", "stop", &v1.ShippingInstruction{Text: "Not yet", Hold: true})
	y.pass(laneID(y.repo))
	select {
	case got := <-next:
		if got.Version <= first.Msg.Version || !slices.ContainsFunc(
			got.Shipping.Targets[0].Ready[1].Blockers,
			func(b *v1.ShippingBlocker) bool { return b.Kind == "hold" },
		) {
			t.Fatalf("the reader does not see the hold: %v", got.Shipping.Targets)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the reader was not told about the new decision")
	}
}

// Records wake each other when they change. Nothing changes once the base has
// moved under half a rollout, so the waking ends.
func TestMovedBaseLeavesTheControllerQuiet(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "not-yet", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
	y.publish("list")
	y.move()
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "not-yet"})
	for range 30 {
		y.mu.Lock()
		woken := slices.Sorted(maps.Keys(y.dirty))
		clear(y.dirty)
		y.mu.Unlock()
		if len(woken) == 0 {
			return
		}
		for _, id := range woken {
			if id != "" {
				y.pass(id)
			}
		}
		y.Wait()
	}
	t.Fatalf("the records still wake each other: %v", y.released("list"))
}
