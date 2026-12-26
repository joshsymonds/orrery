package delivery

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	brokenList = "#!/bin/sh\necho broken\n"
	oldList    = "#!/bin/sh\necho old\n"
)

// destination returns the definition of a target in the policy, to edit.
func (y *yard) destination(name string) map[string]any {
	y.t.Helper()
	for _, stage := range list(y.t, y.policy["stages"]) {
		for _, one := range list(y.t, object(y.t, stage)["destinations"]) {
			if d := object(y.t, one); d["path"] == y.target(name) {
				return d
			}
		}
	}
	y.t.Fatalf("no destination %s", name)
	return nil
}

// part returns one object of that definition, such as its verification.
func (y *yard) part(name, key string) map[string]any {
	y.t.Helper()
	return object(y.t, y.destination(name)[key])
}

func object(t *testing.T, v any) map[string]any {
	t.Helper()
	o, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	return o
}

func list(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("%v is not a list", v)
	}
	return l
}

// staged gives the policy one stage for each target.
func (y *yard) staged(targets ...string) {
	stages := make([]any, 0, len(targets))
	for _, target := range targets {
		stages = append(stages, y.stage("stage-"+target, target))
	}
	y.policy["stages"] = stages
}

func (y *yard) paths(targets ...string) []string {
	out := make([]string, 0, len(targets))
	for _, target := range targets {
		out = append(out, y.target(target))
	}
	return out
}

func (y *yard) install(target, content string) {
	y.t.Helper()
	path := y.target(target)
	if err := errors.Join(
		os.MkdirAll(filepath.Dir(path), 0o700),
		os.WriteFile(path, []byte(content), 0o700),
	); err != nil {
		y.t.Fatal(err)
	}
}

// holds asserts the content of a target. Nothing means that no file is there.
func (y *yard) holds(target, want string) {
	y.t.Helper()
	data, err := os.ReadFile(y.target(target))
	if err != nil && !errors.Is(err, os.ErrNotExist) || string(data) != want {
		y.t.Fatalf("%s holds %q (%v), want %q", target, data, err, want)
	}
}

func (y *yard) to(targets ...string) func(*v1.Design) {
	return func(d *v1.Design) { d.Agreements[0].Destinations = y.paths(targets...) }
}

func (y *yard) grant(op string, revoke bool, targets ...string) error {
	return y.control(&v1.ControlRequest{DesignId: "list", OperationId: op, Action: &v1.ControlRequest_Grant{
		Grant: &v1.PublicationGrant{
			Candidate:    "list-candidate",
			Destinations: y.paths(targets...),
			Revoke:       revoke,
		},
	}})
}

func (y *yard) tell(design, op string, i *v1.ShippingInstruction) {
	y.t.Helper()
	if err := y.control(&v1.ControlRequest{
		DesignId: design, OperationId: op, Action: &v1.ControlRequest_Shipping{Shipping: i},
	}); err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) released(design string) *v1.Release {
	y.t.Helper()
	s := y.state(design)
	return cmp.Or(s.release(design+"-candidate"), s.release(design+"-1"))
}

// singleton has one accepted Design ready to publish to the targets.
func (y *yard) singleton(program string, targets ...string) {
	y.t.Helper()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": program}), y.to(targets...))
	y.settle()
}

// The owner decides about each destination by itself, and each write asks.
func TestGrantCoversOneDestination(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	if err := y.grant("not-there", true, "rest"); err != nil {
		t.Fatal(err)
	}
	y.publish("list")
	y.settle()
	y.holds("app", shippedList)
	y.holds("rest", "")
	if r := y.released("list"); !strings.Contains(r.Waiting, "revoked") {
		t.Fatalf("the wait does not say why: %v", r)
	}
	if err := y.grant("there-again", false, "app", "rest"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("rest", shippedList)
}

// One Design's approval is not one for the others in its batch.
func TestApprovalCoversEveryMember(t *testing.T) {
	y := newYard(t)
	y.destination("app")["approvals"] = []string{"grant", "owner-publish"}
	id := y.pair()
	y.accept(id)
	y.settle()
	approve := func(design string) {
		y.tell(design, "yes-"+design, &v1.ShippingInstruction{Text: "Go", Approve: []string{"owner-publish"}})
	}
	approve("list")
	y.publish(id)
	y.holds("app", "")
	approve("notes")
	y.settle()
	y.holds("app", shippedList)
}

// A rollback waits while the owner holds the destination, and "grant" is the
// approval that the publication grants give there too.
func TestRollbackObeysHolds(t *testing.T) {
	y := newYard(t)
	y.install("app", oldList)
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	y.singleton(brokenList, "app")
	y.publish("list")
	y.holds("app", brokenList)
	y.tell("list", "stop", &v1.ShippingInstruction{Text: "Stop", Hold: true, Repository: true})
	if err := y.decide("back", &v1.RolloutDecision{
		Candidate: "list-candidate", Reason: "Broken", Rollback: y.paths("app"),
	}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("app", brokenList)
	y.tell("list", "go", &v1.ShippingInstruction{Text: "Go", Withdraw: "stop"})
	y.settle()
	y.holds("app", oldList)
}

// A requested rollback goes on after a restart, and after the Candidate it
// removes was replaced by a correction.
func TestRollbackGoesOn(t *testing.T) {
	y := newYard(t)
	y.install("app", oldList)
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	y.singleton(brokenList, "app")
	y.publish("list")
	y.edit("list", func(s *state) {
		r, k := s.release("list-candidate"), s.candidate("list-candidate")
		recorded, err := s.rollout("list-candidate")
		if err != nil {
			t.Fatal(err)
		}
		// The controller stops right after this decision is saved.
		if _, err = y.engine(s, r, k).Rollback(t.Context(), *recorded, rollout.Decision{
			ID: "back", Actor: owner, Reason: "Broken", Rollback: y.paths("app"),
		}); err != nil {
			t.Fatal(err)
		}
		s.change("list-change").Candidate = ""
	})
	y.settle()
	y.holds("app", oldList)
	if r := y.released("list"); r.Failure != "restored" {
		t.Fatalf("the rollback is not finished: %v", r)
	}
}

// Rolling back one of two written destinations leaves the other to decide
// about, also when both Designs shipped as one.
func TestPartialRollbackStaysOpen(t *testing.T) {
	y := newYard(t)
	y.policy["stages"] = []any{y.stage("canary", "app", "second"), y.stage("all", "rest")}
	y.part("second", "verify")["checks"] = []any{
		map[string]any{"name": "smoke", "argv": []string{"/bin/sh", "-c", "exit 1"}},
	}
	for _, target := range []string{"app", "second"} {
		y.install(target, oldList)
		y.part(target, "rollback")["approvals"] = []string{"grant"}
	}
	id := y.pair("app", "second", "rest")
	y.accept(id)
	y.settle()
	y.publish(id)
	back := func(op, target string) {
		t.Helper()
		if err := y.control(&v1.ControlRequest{DesignId: id, OperationId: op, Action: &v1.ControlRequest_Rollout{
			Rollout: &v1.RolloutDecision{Candidate: id + "-1", Reason: "Broken", Rollback: y.paths(target)},
		}}); err != nil {
			t.Fatal(err)
		}
		y.settle()
	}
	back("first", "second")
	y.holds("second", oldList)
	y.holds("app", shippedList)
	if r := y.released("list"); r.Failure == "restored" {
		t.Fatalf("app still has the new software: %v", r)
	}
	back("then", "app")
	y.holds("app", oldList)
	if r := y.released("list"); r.Failure != "restored" {
		t.Fatalf("nothing is left of the Release now: %v", r)
	}
}

// A required destination that is away holds back only what comes after it.
func TestAwayDestinationIsReachedLater(t *testing.T) {
	y := newYard(t)
	y.staged("app", "away/laptop", "rest")
	y.singleton(shippedList, "app", "away/laptop", "rest")
	y.publish("list")
	y.holds("app", shippedList)
	y.holds("rest", "")
	if r := y.released("list"); r.Released || !strings.Contains(r.Waiting, "laptop") {
		t.Fatalf("the laptop is still outstanding: %v", r)
	}
	y.install("away/laptop", oldList)
	y.settle()
	y.holds("away/laptop", shippedList)
	y.holds("rest", shippedList)
}

// An optional destination that returns after the Release obeys the grants,
// windows and holds of that moment, and has whatever it had when it left.
func TestOptionalDestinationReturns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ combined, revoked bool }{
		"singleton": {}, "revoked": {revoked: true}, "combination": {combined: true},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.staged("app", "away/laptop")
			y.destination("away/laptop")["optional"] = true
			id := "list"
			if c.combined {
				id = y.pair("app", "away/laptop")
				y.accept(id)
				y.settle()
			} else {
				y.singleton(shippedList, "app", "away/laptop")
			}
			y.publish(id)
			y.settle()
			if b := y.lane().Batches[0]; b.State != batchReleased || !y.released("list").Released {
				t.Fatalf("an optional destination holds nothing back: %v", b)
			}
			want := shippedList
			if c.revoked {
				want = oldList
				if err := y.grant("no", true, "app", "away/laptop"); err != nil {
					t.Fatal(err)
				}
			}
			y.install("away/laptop", oldList)
			y.skew += 2 * lookAgain
			y.settle()
			y.holds("away/laptop", want)
		})
	}
}

// Withdrawing a hold ends its wait at once, whatever time it named.
func TestWithdrawnHoldEndsItsWait(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "later", &v1.ShippingInstruction{
		Text: "Not there this week", Hold: true, Destination: y.target("rest"),
		Until: time.Now().AddDate(0, 0, 7).UnixMilli(),
	})
	y.publish("list")
	y.settle()
	y.holds("rest", "")
	y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", Withdraw: "later"})
	y.settle()
	y.holds("rest", shippedList)
}

// The owner's decisions are recorded while a health check runs, and the next
// write obeys them.
func TestRevocationDuringHealthCheck(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	started, finish := y.target("started"), y.target("finish")
	for _, pipe := range []string{started, finish} {
		if err := unix.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	y.part("app", "verify")["checks"] = []any{map[string]any{
		"name": "slow", "argv": []string{"/bin/sh", "-c", `echo go >"$0"; read -r _ <"$1"`, started, finish},
	}}
	y.singleton(shippedList, "app", "rest")
	published := make(chan struct{})
	go func() {
		defer close(published)
		y.publish("list")
	}()
	if _, err := os.ReadFile(started); err != nil {
		t.Fatal(err)
	}
	decided := make(chan error, 1)
	go func() { decided <- y.grant("no", true, "rest") }()
	select {
	case err := <-decided:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the owner waited for the health check")
	}
	refusedWith(t, y.decide("early", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Again"}), "runs now")
	if err := os.WriteFile(finish, []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	<-published
	y.holds("app", shippedList)
	y.holds("rest", "")
}

// A Release that may not go on now sets no alarm, and an alarm is never due
// already.
func TestAlarmsOfWaitingReleases(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "later", &v1.ShippingInstruction{
		Text: "Later", Hold: true, Destination: y.target("rest"), Until: time.Now().Add(10 * time.Second).UnixMilli(),
	})
	y.publish("list")
	look := func() int64 {
		s := y.state("list")
		return y.nextLook(s, s.release("list-candidate"))
	}
	if at := look(); at == 0 {
		t.Fatal("nobody looks again when the hold ends")
	}
	y.skew = time.Hour
	if at := look(); at <= y.Controller.now().UnixMilli() {
		t.Fatal("an alarm that is due already makes the controller spin")
	}
	y.edit("list", func(s *state) { s.Execution = paused })
	if at := look(); at != 0 {
		t.Fatal("a paused Design has an alarm for work that it does not do")
	}
	y.edit("list", func(s *state) { s.Execution, s.change("list-change").Candidate = active, "" })
	if at := look(); at != 0 {
		t.Fatal("a replaced Candidate has an alarm")
	}
}

// The result of a lost write is established although the Design was withdrawn,
// and then the target is free for others.
func TestLostWriteOfWithdrawnDesign(t *testing.T) {
	y := newYard(t)
	y.staged("away/app")
	away := y.target("away")
	if err := os.Mkdir(away, 0o700); err != nil {
		t.Fatal(err)
	}
	y.singleton(shippedList, "away/app")
	// The host goes offline during the write.
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) {
		recorded, err := s.rollout("list-candidate")
		if err != nil || recorded == nil {
			t.Fatal(recorded, err)
		}
		recorded.Effects[0].Expect = "absent"
		recorded.Effects[0].Attempts = []rollout.Attempt{{At: time.Now(), Before: "absent", Outcome: rollout.Intended}}
		recorded.Version++
		data, err := json.Marshal(recorded)
		if err != nil {
			t.Fatal(err)
		}
		s.record.Rollouts["list-candidate"] = data
		mirror(s.release("list-candidate"), *recorded)
		s.Execution = withdrawn
	})
	y.settle()
	if b := y.lane().Batches[0]; b.State != batchActive {
		t.Fatalf("an unknown write still occupies the target: %v", b)
	}
	y.install("away/app", shippedList)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two\n"}), y.to("away/app"))
	y.settle()
	r := y.released("list")
	if len(r.Attempts) != 1 || !r.Attempts[0].Confirmed {
		t.Fatalf("the lost write was not read back: %v", r)
	}
	if all := y.lane().Batches; all[0].State == batchActive || len(all) != 2 {
		t.Fatalf("the target is not free: %v", all)
	}
}

// The Director judges a publication when its health is known.
func TestDirectorWaitsForHealth(t *testing.T) {
	y := newYard(t)
	ready := y.target("ready")
	verify := y.part("app", "verify")
	verify["retrySeconds"] = 20
	verify["checks"] = []any{map[string]any{"name": "up", "argv": []string{"/bin/sh", "-c", `[ -e "$0" ]`, ready}}}
	y.singleton(shippedList, "app")
	y.publish("list")
	y.settle()
	directed := func() bool {
		return slices.ContainsFunc(
			y.state("list").Invocations,
			func(i *v1.Invocation) bool { return i.Role == director },
		)
	}
	if r := y.released("list"); !r.Released || r.Health != "pending" || directed() {
		t.Fatalf("want a publication without a verdict yet: %v", r)
	}
	refusedWith(t, y.state("list").validateReleases(&v1.Fulfillment{Releases: []string{"list-candidate"}}), "health")
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) {
		recorded, err := s.rollout("list-candidate")
		if err != nil {
			t.Fatal(err)
		}
		// Twenty seconds pass for the rollout's own clock.
		recorded.Effects[0].Verifications[0].Next = time.Time{}
		recorded.Waits = nil
		data, err := json.Marshal(recorded)
		if err != nil {
			t.Fatal(err)
		}
		s.record.Rollouts["list-candidate"] = data
	})
	y.settle()
	if r := y.released("list"); r.Health != healthy || !directed() {
		t.Fatalf("the Director was not told: %v", r)
	}
}
