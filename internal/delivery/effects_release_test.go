package delivery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// again withdraws the Release of a Design and gives its Candidate another one in
// the same batch, as a batch that was set aside and returned does.
func (w *site) again(design string) {
	w.t.Helper()
	w.edit(design, func(s *state) {
		r := s.release(design + "-candidate")
		next := &v1.Release{Candidate: r.Candidate, Revision: r.Revision, Batch: r.Batch}
		s.withdraw(r)
		s.Releases = append(s.Releases, next)
	})
}

// A plan that is made again after its Release ended is another plan. What was
// recorded about the earlier ones stays, however often that happens.
func TestGuardedPlansOfOneCandidateStayApart(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.edit("list", func(s *state) { s.Releases[0].Batch = "ship-1" })
	operations := make([]string, 0, 3)
	for range 3 {
		w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
		operations = append(operations, w.ledgerOf("list").Transitions[0].Operation)
		w.again("list")
	}
	slices.Sort(operations)
	if len(slices.Compact(operations)) != 3 {
		t.Fatalf("plans share an identity: %v", operations)
	}
	if kept := w.state("list").record.Ledgers; len(kept) != 3 {
		t.Fatalf("%d plans were kept, want 3", len(kept))
	}
	other := w.state("list")
	other.Releases = []*v1.Release{{Candidate: "one", Batch: "ship-1"}, {Candidate: "two", Batch: "ship-1"}}
	one, _ := other.guarded("one")
	if two, _ := other.guarded("two"); one.Series == two.Series {
		t.Fatal("two Candidates of one batch have the same operations")
	}
}

// A Release that is followed by another one leaves an operation whose result
// nobody knows. The next Release settles it, which frees its resource.
func TestUnknownOperationOutlivesItsRelease(t *testing.T) {
	w := newSite(t)
	bindings, ok := w.policy["bindings"].([]any)
	if first, isMap := bindings[0].(map[string]any); ok && isMap {
		first["synchronous"] = false
	}
	w.set("api", "v1")
	w.set("skip-api", "")
	w.agree()
	for _, design := range []string{"list", "notes"} {
		w.start(design)
		w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service api")
	}
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "deploy", transitionStopped, "no proof")
	w.edit("list", func(s *state) {
		r := s.release("list-candidate")
		s.shelve(r)
		s.Releases = append(s.Releases, &v1.Release{Candidate: r.Candidate, Revision: r.Revision})
		s.Observations = append(s.Observations, &v1.Observation{Id: "ended", UnixMillis: time.Now().UnixMilli()})
	})
	if err := w.decide("settle", &v1.RolloutDecision{
		Candidate: "list-candidate", Transition: "deploy", Reason: "The run has ended", Settled: "ended",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.world, "skip-api")); err != nil {
		t.Fatal(err)
	}
	w.propose("notes", w.plan("other", w.change("service", "api", "deploy", "v1", "v3")))
	w.settle()
	w.in("notes", "other", transitionDone, "")
}

// A hold of one destination says nothing about the others of the Release.
func TestHoldStaysWithItsResource(t *testing.T) {
	w := newSite(t)
	w.set("canary", "v1")
	w.set("laptop", "v1")
	w.agree()
	w.start("list")
	w.edit("list", func(s *state) { s.Releases[0].Destinations = []string{"service:canary", "service:laptop"} })
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service *", "restore service *")
	w.tell("list", "stop", &v1.ShippingInstruction{Text: "Not the laptop", Hold: true, Destination: "service:laptop"})
	for _, one := range []string{"canary", "laptop"} {
		w.propose("list", w.plan(one, w.change("service", one, "deploy", "v1", "v2")))
	}
	w.settle()
	w.in("list", "canary", transitionDone, "")
	w.in("list", "laptop", transitionWaiting, "hold: list/stop")
	back := w.plan("back", w.change("service", "canary", "restore", "v2", "v1"))
	back.Restores = "canary"
	w.propose("list", back)
	w.settle()
	w.in("list", "back", transitionDone, "")
	w.has("laptop", "v1")
}

// Work that no batch admits still waits for the checks that its project requires.
func TestGuardedOperationWaitsForLocalChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		check  string
		writes int
	}{"passed": {"true", 1}, "failed": {"exit 1", 0}} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			w.set("api", "v1")
			w.policy["local"] = []string{tc.check}
			w.agree()
			w.owing("service:api")
			w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
			_, err := w.ships("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
			if err != nil && tc.writes > 0 {
				t.Fatal(err)
			}
			if err == nil {
				w.edit("list", func(s *state) { w.look(s, "api") })
				w.settle()
			}
			w.writes(tc.writes)
			if !slices.ContainsFunc(w.state("list").Attempts, func(a *v1.CommandAttempt) bool {
				return a.Origin == shippingOrigin && a.Ended != 0
			}) {
				t.Fatal("the project's check never ran")
			}
		})
	}
}

// look lets the pause pass after which a refused operation asks again.
func (w *site) look(s *state, id string) {
	w.t.Helper()
	k := s.Candidates[len(s.Candidates)-1].Submission.Id
	l, err := s.guarded(k)
	if err != nil {
		w.t.Fatal(err)
	}
	l.Find(id).Wait = nil
	data, err := json.Marshal(l)
	if err != nil {
		w.t.Fatal(err)
	}
	s.record.Ledgers[k] = data
}

// The base moves after the first of two operations. What is left is accepted
// again on the new base, as it is for files.
func TestMovedBaseEndsAnOperatedBatch(t *testing.T) {
	w := newSite(t)
	const ref = "refs/remotes/release/main"
	w.policy["base"] = ref
	w.queued("canary", "api")
	w.git("update-ref", ref, w.base)
	w.serves("list", map[string]string{"list": shippedList}, "canary", "api")
	w.placed = append(w.placed, "list")
	w.settle()
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service canary", "deploy service api")
	w.propose("list", w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "canary", transitionDone, "")
	w.git("update-ref", ref, w.commit(w.base, map[string]string{"else": "moved\n"}))
	w.propose("list", w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.writes(1)
	all := w.lane().Batches
	if len(all) != 2 || all[0].State != batchDissolved || !strings.Contains(all[0].Detail, "moved") ||
		all[1].Host != all[1].Id {
		t.Fatalf("the rest was not combined with the new base: %v", all)
	}
}

// The host of a shared Release closes after an operation that had no effect.
// Once nothing can write any more, the other Design ships what it lacks.
func TestClosedHostLeavesTheRestToOthers(t *testing.T) {
	w := newSite(t)
	bindings, ok := w.policy["bindings"].([]any)
	if first, isMap := bindings[0].(map[string]any); ok && isMap {
		first["synchronous"] = false
	}
	w.queued("canary", "api")
	revision := w.commit(w.base, map[string]string{"list": shippedList})
	for _, design := range []string{"list", "notes"} {
		w.design(design, revision, func(d *v1.Design) {
			a := d.Agreements[0]
			a.Artifact, a.Destinations = "", []string{"service:canary", "service:api"}
			a.Publication, a.Audience = publicationRequired, "everybody who uses it"
		})
	}
	w.settle()
	b := w.lane().Batches[0]
	host, rest := b.Host, "notes"
	if host == "notes" {
		rest = "list"
	}
	w.placed = append(w.placed, host)
	for _, design := range []string{"list", "notes"} {
		w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service *")
	}
	w.set("skip-api", "")
	w.propose(host, w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.propose(host, w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in(host, "api", transitionStopped, "no proof")
	w.edit(host, func(s *state) {
		s.Delivered = &v1.Fulfillment{Explanation: "Enough"}
		s.Observations = append(s.Observations, &v1.Observation{Id: "ended", UnixMillis: time.Now().UnixMilli()})
	})
	w.settle()
	if w.lane().Batches[0].State != batchActive {
		t.Fatal("the batch ended while a write could still happen")
	}
	// The writer has stopped but the resource cannot be read. No
	// confirmation is invented, and the other Design must still be able to plan.
	if err := os.Remove(filepath.Join(w.world, "api")); err != nil {
		t.Fatal(err)
	}
	w.edit(host, func(s *state) {
		if err := w.decideTransition(t.Context(), s, owner, "settle", &v1.RolloutDecision{
			Candidate: b.Candidate, Transition: "api", Reason: "The run has ended", Settled: "ended",
		}); err != nil {
			t.Fatal(err)
		}
	})
	w.settle()
	all := w.lane().Batches
	if len(all) != 2 || all[0].State != batchDissolved || all[1].Members[0].Design != rest || len(all[1].Members) != 1 {
		t.Fatalf("the other Design does not ship the rest: %v", all)
	}
}

// The plan of the host takes one of two effects back. The other one stays, with
// its receipt.
func TestGuardedHostRestoresWhatItCan(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("news", "none")
	w.set("answers", "no")
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{},
		"deploy service controller", "announce announcement news", "restore service controller")
	one := w.watched(1)
	one.Changes = append(one.Changes, w.change("announcement", "news", "announce", "none", "v2"))
	one.Apply.Args = append(one.Apply.Args, "news", "none", "v2")
	w.propose("list", one)
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	w.until("the host", func() bool {
		report, err := Recover(w.dir, execution, clock.System{}, false)
		if err != nil {
			t.Fatal(err)
		}
		return report.Recovery != nil
	})
	w.has("controller", "v1")
	w.has("news", "v2")
	w.restart()
	w.settle()
	stopped := w.in("list", "switch", transitionStopped, "earlier state was restored")
	if strings.Contains(stopped.Detail, "health is failed") || stopped.Changes[0].Confirmed ||
		!stopped.Changes[1].Confirmed {
		t.Fatalf("the restoration is not told apart from what stays: %v", stopped)
	}
}

// silentHost never answers, as the inbox of a host that is away.
type silentHost struct{ hostexec.Host }

func (silentHost) RunCommand(ctx context.Context, _ *fleet.CommandWork) (*fleet.CommandAnswer, error) {
	<-ctx.Done()
	return new(fleet.CommandAnswer), ctx.Err()
}

// A command host that is away holds up its own operation only.
func TestAwayHostHoldsUpNothingElse(t *testing.T) {
	w := newSite(t)
	w.steps = enginehost.NewSteps(enginehost.StepsConfig{
		Host: "local", Hosts: hostexec.Map{"builder": silentHost{hostexec.NewLocal()}},
		Placement: enginehost.NewPlacement(enginehost.PlacementConfig{
			Controller: "local", Hosts: map[string]enginehost.Reacher{"builder": offlineHost{}},
		}),
	})
	w.restart()
	bindings, ok := w.policy["bindings"].([]any)
	if !ok {
		t.Fatal("no bindings")
	}
	w.policy["bindings"] = append(bindings, map[string]any{
		"id": "far", "command": []string{"./tools/read"}, "host": "builder",
	})
	w.set("away", "v1")
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service *")
	away := w.plan("away", w.change("service", "away", "deploy", "v1", "v2"))
	away.Changes[0].Read.Binding = rollout.Binding{ID: "far"}
	w.propose("list", away)
	w.propose("list", w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "api", transitionDone, "")
	w.in("list", "away", transitionWaiting, "offline")
}
