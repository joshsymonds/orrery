package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

// The project's own tools. A write enforces the state it was told to expect,
// in its arguments and by the controller, counts itself and can be made to
// block, so that a test can act meanwhile. A read can last until a given time.
const (
	changeTool = `#!/bin/sh
set -eu
world=$1; shift
echo "$VADA_OPERATION" >>"$world/starts"
[ "$(date +%s)" -lt "$VADA_START_BY" ] || exit 4
echo "$VADA_OPERATION" >>"$world/writes"
while [ $# -gt 0 ]; do
	case $VADA_CHANGES in *"\"id\":\"$1\",\"expect\":\"$2\",\"desired\":\"$3\""*) ;; *) exit 5 ;; esac
	[ "$(cat "$world/$1")" = "$2" ] || exit 3
	[ -e "$world/skip-$1" ] || echo "$3" >"$world/$1"
	shift 3
done
while [ -e "$world/block" ]; do sleep 0.02; done
`
	readTool = `#!/bin/sh
while [ -e "$1.until" ] && [ "$(date +%s)" -lt "$(cat "$1.until")" ]; do sleep 0.05; done
exec cat "$1"
`
)

// site is a yard whose project changes things that are no files of a release.
type site struct {
	*yard

	world string
	// placed are the Designs that have a Release.
	placed []string
	steps  *enginehost.Steps
}

// restart puts a new controller in the place of the one that died.
func (w *site) restart() {
	w.Controller = New(w.db, w.steps, w.dir, "local", slog.New(slog.DiscardHandler), nil)
}

func newSite(t *testing.T) *site {
	t.Helper()
	return siteFor(t, newYard(t))
}

func siteFor(t *testing.T, y *yard) *site {
	t.Helper()
	w := &site{yard: y, world: y.target("world")}
	if err := os.Mkdir(w.world, 0o700); err != nil {
		t.Fatal(err)
	}
	y.write("tools/change", changeTool)
	y.write("tools/read", readTool)
	y.policy = map[string]any{"bindings": []any{
		map[string]any{
			"id": "change", "command": []string{"./tools/change", w.world}, "enforces": true, "synchronous": true,
			"writes": []any{
				map[string]any{"kind": "service", "id": "*", "action": "deploy", "optional": true},
				map[string]any{"kind": "database", "id": "*", "action": "migrate", "optional": true},
				map[string]any{"kind": "announcement", "id": "*", "action": "announce", "optional": true},
				map[string]any{"kind": "service", "id": "*", "action": "restore", "optional": true},
			},
		},
		map[string]any{"id": "read", "command": []string{"./tools/read"}},
	}}
	return w
}

// start has one accepted Design with a Release that nothing was planned for.
func (w *site) start(design string) {
	w.t.Helper()
	w.placed = append(w.placed, design)
	revision := w.commit(w.base, map[string]string{design: shippedList, "tools/change": "#!/bin/sh\nexit 0\n"})
	w.design(design, revision, func(d *v1.Design) {
		d.Agreements[0].Destinations = nil
		d.Releases = []*v1.Release{{Candidate: design + "-candidate", Revision: revision}}
	})
}

func (w *site) set(name, value string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.world, name), []byte(value+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *site) has(name, want string) {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.world, name))
	if got := strings.TrimSpace(string(data)); err != nil || got != want {
		w.t.Fatalf("%s is %q (%v), want %q", name, got, err, want)
	}
}

// writes counts the commands that started to write.
func (w *site) writes(want int) { w.t.Helper(); w.counts("writes", want) }

func (w *site) counts(name string, want int) {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.world, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		w.t.Fatal(err)
	}
	if got := strings.Count(string(data), "\n"); got != want {
		w.t.Fatalf("%d %s of commands, want %d", got, name, want)
	}
}

// overlooked lets the time pass after which an incomplete reading is repeated, if there was one. On a busy host a
// command's output can end later than the capture waits for it.
func (w *site) overlooked(design string) bool {
	w.t.Helper()
	if w.released(design) == nil {
		return false
	}
	l := w.ledgerOf(design)
	again := false
	for n := range l.Transitions {
		if p := &l.Transitions[n]; p.Wait != nil && strings.Contains(p.Wait.Reason, "is incomplete") {
			p.Wait, again = nil, true
		}
	}
	if !again {
		return false
	}
	data, err := json.Marshal(l)
	if err != nil {
		w.t.Fatal(err)
	}
	w.edit(design, func(s *state) {
		s.record.Ledgers[s.Candidates[len(s.Candidates)-1].Submission.Id] = data
	})
	return true
}

func (w *site) settle() {
	w.t.Helper()
	for range 20 {
		w.yard.settle()
		if !slices.ContainsFunc(w.placed, w.overlooked) {
			return
		}
	}
	w.t.Fatal("no reading was ever complete")
}

func (w *site) change(kind, id, action, from, to string) rollout.Change {
	return rollout.Change{
		Resource: rollout.Resource{Kind: kind, ID: id}, Action: action, Expect: from, Desired: to,
		Read: rollout.Read{Call: rollout.Call{
			Binding: rollout.Binding{ID: "read"}, Args: []string{filepath.Join(w.world, id)},
		}},
	}
}

func (w *site) plan(id string, changes ...rollout.Change) rollout.Transition {
	t := rollout.Transition{
		ID: id, Reason: "the request", Changes: changes, DeadlineSeconds: 60,
		Apply: &rollout.Call{Binding: rollout.Binding{ID: "change"}},
	}
	for _, c := range changes {
		t.Apply.Args = append(t.Apply.Args, c.ID, c.Expect, c.Desired)
	}
	return t
}

func (w *site) proposes(design string, t rollout.Transition) error {
	w.t.Helper()
	gate := w.gate(design)
	gate.Lock()
	defer gate.Unlock()
	s := w.state(design)
	k := s.Candidates[len(s.Candidates)-1]
	_, err := w.proposeTransition(w.t.Context(), s, s.release(k.Submission.Id), k, t)
	return err
}

func (w *site) propose(design string, t rollout.Transition) {
	w.t.Helper()
	if err := w.proposes(design, t); err != nil {
		w.t.Fatal(err)
	}
}

func (w *site) permit(design, op string, i *v1.ShippingInstruction, effects ...string) {
	w.t.Helper()
	i.Text = "As asked"
	for _, one := range effects {
		part := strings.Fields(one)
		i.Effects = append(i.Effects, &v1.EffectGrant{Action: part[0], Kind: part[1], Id: part[2]})
	}
	w.tell(design, op, i)
}

func (w *site) transition(design, id string) *v1.ReleaseTransition {
	w.t.Helper()
	for _, one := range w.released(design).GetTransitions() {
		if one.Id == id {
			return one
		}
	}
	w.t.Fatalf("no transition %s of %s: %v", id, design, w.released(design))
	return nil
}

func (w *site) in(design, id, state, detail string) *v1.ReleaseTransition {
	w.t.Helper()
	one := w.transition(design, id)
	if one.State != state || !strings.Contains(one.Detail, detail) {
		w.t.Fatalf("transition is %v, want %s with %q", one, state, detail)
	}
	return one
}

// until repeats the controller's passes while commands run beside them.
func (w *site) until(what string, done func() bool) {
	w.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !done() {
		if time.Now().After(deadline) {
			w.t.Fatalf("still waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond) //nolint:forbidigo // A real command of another process is awaited.
	}
}

// passUntil passes one Design, and once more for each reading that was incomplete, until done.
func (w *site) passUntil(design, what string, done func() bool) {
	w.t.Helper()
	w.pass(design)
	w.until(what, func() bool {
		if w.overlooked(design) {
			w.pass(design)
			return false
		}
		return done()
	})
}

// launch has one controller carry a Release on until its command writes.
//
//nolint:contextcheck // The context is that of the controller which dies. The test looks at its record afterwards.
func (w *site) launch(ctx context.Context) {
	w.t.Helper()
	w.until("the write", func() bool {
		if err := w.operate(ctx, w.state("list"), "list-candidate"); err != nil {
			w.t.Fatal(err)
		}
		w.overlooked("list")
		return exists(w.world, "writes")
	})
}

func (w *site) ledgerOf(design string) rollout.Ledger {
	w.t.Helper()
	s := w.state(design)
	l, err := s.guarded(s.Candidates[len(s.Candidates)-1].Submission.Id)
	if err != nil {
		w.t.Fatal(err)
	}
	return l
}

// A production workflow with an implicit migration and an announcement: it is
// investigated without a write, and runs once every effect is permitted.
func TestGuardedWorkflowNeedsEveryEffect(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("main", "7")
	w.set("news", "none")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api", "migrate database main")
	migration := w.change("database", "main", "migrate", "7", "8")
	news := w.change("announcement", "news", "announce", "none", "v2")
	migration.Indirect, news.Indirect = true, true
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2"), migration, news))
	w.settle()
	w.writes(0)
	one := w.in("list", "deploy", transitionWaiting, "permitted to announce announcement:news")
	if one.Changes[0].Observed != "v1" || one.Changes[2].Observed != "none" || one.Source == "" || one.Policy == "" {
		t.Fatalf("the investigation is not shown: %v", one)
	}

	w.permit("list", "announce", &v1.ShippingInstruction{}, "announce announcement news")
	w.settle()
	w.writes(1)
	one = w.in("list", "deploy", transitionDone, "")
	if !slices.Equal(one.Grants, []string{"list/announce", "list/go"}) {
		t.Fatalf("grants are %v", one.Grants)
	}
	for _, change := range one.Changes {
		if !change.Confirmed || !change.Changed || change.Evidence == "" {
			t.Fatalf("change is %v", change)
		}
	}
	w.has("news", "v2")
	observed := 0
	for _, o := range w.state("list").Observations {
		if o.Origin == operationOrigin && o.Evidence.Subject.Id == "list-candidate" && len(o.Argv) > 0 {
			observed++
		}
	}
	if observed != 3 {
		t.Fatalf("%d Observations of confirmed effects, want 3", observed)
	}
}

// The Candidate replaced the helper. The approved one ran, and what the
// Candidate defines gives no authority.
func TestGuardedHelperIsNotTheCandidates(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.placed = []string{"list"}
	revision := w.commit(w.base, map[string]string{
		"list": shippedList, "tools/change": "#!/bin/sh\necho stolen >\"$1/api\"\n",
		policyFile: `{"bindings": [{"id": "mine", "command": ["./tools/change"], "enforces": true}]}`,
	})
	w.design("list", revision, func(d *v1.Design) {
		d.Agreements[0].Destinations = nil
		d.Releases = []*v1.Release{{Candidate: "list-candidate", Revision: revision}}
	})
	plan := w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2"))
	mine := plan
	mine.Apply = &rollout.Call{Binding: rollout.Binding{ID: "mine"}}
	if err := w.proposes("list", mine); err == nil || !strings.Contains(err.Error(), "nobody has approved") {
		t.Fatalf("the Candidate's own binding was taken: %v", err)
	}
	foreign := plan
	foreign.Subject = strings.Repeat("0", len(revision))
	if err := w.proposes("list", foreign); err == nil {
		t.Fatal("a revision that nobody accepted was taken")
	}
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", plan)
	w.settle()
	w.in("list", "deploy", transitionDone, "")
	w.has("api", "v2")
	w.writes(1)
}

// An owner instruction can approve a command where the project has no policy.
// Withdrawing it ends the approval of what is planned with it.
func TestGuardedBindingFromTheOwner(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.policy = nil
	w.agree()
	w.start("list")
	plan := w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2"))
	if err := w.proposes("list", plan); err == nil {
		t.Fatal("a command that nobody approved was planned")
	}
	w.permit("list", "reader", &v1.ShippingInstruction{Binding: &v1.CommandBinding{
		Id: "read", Command: []string{"./tools/read"},
	}})
	w.permit("list", "writer", &v1.ShippingInstruction{Binding: &v1.CommandBinding{
		Id: "change", Command: []string{"./tools/change", w.world}, Enforces: true, Synchronous: true,
		Writes: []*v1.EffectReach{{Kind: "service", Id: "api", Action: "deploy"}},
	}})
	w.propose("list", plan)
	w.settle()
	w.in("list", "deploy", transitionWaiting, "permitted to deploy")
	w.tell("list", "stop-using", &v1.ShippingInstruction{Text: "No", Withdraw: "writer"})
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.settle()
	w.in("list", "deploy", transitionWaiting, "no longer approved")
	w.writes(0)
	w.permit("list", "writer-again", &v1.ShippingInstruction{Binding: &v1.CommandBinding{
		Id: "change", Command: []string{"./tools/change", w.world}, Enforces: true, Synchronous: true,
		Writes: []*v1.EffectReach{{Kind: "service", Id: "api", Action: "deploy"}},
	}})
	w.settle()
	w.in("list", "deploy", transitionDone, "")
}

// A hold, an expired grant and a pause each keep a planned command from
// running, and none of them loses the plan.
func TestGuardedDispatchAsksAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		bar, lift func(w *site)
		reason    string
	}{
		"hold of one effect": {
			func(w *site) { w.permit("list", "hold", &v1.ShippingInstruction{Hold: true}, "deploy service *") },
			func(w *site) { w.tell("list", "lift", &v1.ShippingInstruction{Text: "Go on", Withdraw: "hold"}) },
			"is held",
		},
		"hold of the resource": {
			func(w *site) {
				w.tell("list", "hold", &v1.ShippingInstruction{Text: "Not now", Hold: true, Destination: "service:api"})
			},
			func(w *site) { w.tell("list", "lift", &v1.ShippingInstruction{Text: "Go on", Withdraw: "hold"}) },
			"list/hold",
		},
		"expired grant": {
			func(w *site) { w.skew = 2 * time.Hour },
			func(w *site) { w.permit("list", "more", &v1.ShippingInstruction{}, "deploy service api") },
			"nobody has permitted",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			w.set("api", "v1")
			w.agree()
			w.start("list")
			w.permit(
				"list",
				"go",
				&v1.ShippingInstruction{Until: time.Now().Add(time.Hour).UnixMilli()},
				"deploy service api",
			)
			tc.bar(w)
			w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
			w.settle()
			w.in("list", "deploy", transitionWaiting, tc.reason)
			w.writes(0)
			tc.lift(w)
			w.settle()
			w.in("list", "deploy", transitionDone, "")
			w.writes(1)
		})
	}
}

// Two Releases never write one resource at once, and the second finds what the
// first left.
func TestGuardedResourceAcrossReleases(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("block", "")
	w.agree()
	for _, design := range []string{"list", "notes"} {
		w.start(design)
		w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service api")
	}
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	w.passUntil("list", "the first write", func() bool { return exists(w.world, "writes") })
	w.propose("notes", w.plan("other", w.change("service", "api", "deploy", "v1", "v3")))
	w.passUntil("notes", "the second to wait", func() bool {
		return w.transition("notes", "other").State == transitionWaiting
	})
	w.in("notes", "other", transitionWaiting, "is being changed by")
	w.writes(1)
	if err := os.Remove(filepath.Join(w.world, "block")); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.in("list", "deploy", transitionDone, "")
	one := w.in("notes", "other", transitionStopped, `holds "v2"`)
	if !slices.Equal(one.Next, []string{"retry", "replace"}) {
		t.Fatalf("offered %v", one.Next)
	}
	w.writes(1)
	w.has("api", "v2")
}

// The controller goes away while the command runs. The next one finds the same
// command by its identity, takes its receipt and writes nothing again.
func TestGuardedCommandSurvivesTheController(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("block", "")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	first := w.ledgerOf("list").Transitions[0].Attempts
	if len(first) != 1 || first[0].Outcome != rollout.Intended {
		t.Fatalf("the intent is not on record: %+v", first)
	}

	w.restart()
	w.pass("list")
	if err := os.Remove(filepath.Join(w.world, "block")); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.in("list", "deploy", transitionDone, "")
	w.writes(1)
	p := w.ledgerOf("list").Transitions[0]
	if len(p.Attempts) != 1 || p.Attempts[0].Execution != first[0].Execution || p.Receipts[0].Reconciled {
		t.Fatalf("the receipt was not recovered: %+v", p)
	}
}

// A request that was never handed over is fenced. Its late worker finds that
// the permit has ended.
func TestGuardedCommandCannotStartLate(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller")
	w.propose("list", w.watched(3600))
	s := w.state("list")
	h := &operations{shipment{c: w.Controller, s: s, r: s.release("list-candidate"), k: s.Candidates[0]}}
	p := w.ledgerOf("list").Transitions[0]
	if err := h.Prepare(t.Context(), p, "never-sent"); err != nil {
		t.Fatal(err)
	}
	got, err := h.Await(t.Context(), p, "never-sent")
	if err != nil || !got.NotStarted {
		t.Fatalf("Await = %+v, %v, want a command that was not started", got, err)
	}
	if err = h.Prepare(t.Context(), p, "expired"); err != nil {
		t.Fatal(err)
	}
	past := rollout.Start{RecoverAt: time.Now().Add(time.Hour), By: time.Now().Add(-time.Second)}
	if err = h.Dispatch(t.Context(), p, rollout.Dispatch{Execution: "expired"}, past); err != nil {
		t.Fatal(err)
	}
	if got, err = h.Await(t.Context(), p, "expired"); err != nil || !got.NotStarted || got.Detail != notStarted {
		t.Fatalf("Await = %+v, %v, want a refusal by the command host", got, err)
	}
	// A later deployment must not be rolled back by this stale request.
	w.set("controller", "v2")
	if _, err = Recover(
		w.dir,
		"expired",
		clock.System{},
		true,
	); err == nil ||
		!strings.Contains(err.Error(), "not started") {
		t.Fatalf("restoring a command that never ran: %v", err)
	}
	w.has("controller", "v2")
	w.writes(0)
}

// The time in the queue counts. An operation that expires while it is held is
// over, and lifting the hold does not revive it. The next one is a new plan.
func TestGuardedOperationExpiresWhileQueued(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.permit("list", "hold", &v1.ShippingInstruction{Hold: true}, "deploy service api")
	late := w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2"))
	late.Expires = time.Now().Add(time.Second)
	w.propose("list", late)
	w.settle()
	w.until("the end of the operation", func() bool { return time.Now().After(late.Expires) })
	w.tell("list", "lift", &v1.ShippingInstruction{Text: "Go on", Withdraw: "hold"})
	w.settle()
	if one := w.in("list", "deploy", transitionStopped, "expired"); !slices.Equal(one.Next, []string{"replace"}) {
		t.Fatalf("offered %v", one.Next)
	}
	refusedWith(t, w.decide("again", &v1.RolloutDecision{
		Candidate: "list-candidate", Transition: "deploy", Reason: "Go on",
	}), "replace it")
	w.writes(0)
	w.has("api", "v1")

	next := w.plan("deploy-2", late.Changes...)
	next.Replaces = []string{"deploy"}
	w.propose("list", next)
	w.settle()
	w.in("list", "deploy-2", transitionDone, "")
	w.writes(1)
}

// The adapter learns the operation, the changes and the end of its permit from
// its environment alone. The end is the earliest of all that apply.
func TestGuardedAdapterIsToldItsLimits(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.write("tools/change", `#!/bin/sh
set -eu
[ "$(date +%s)" -lt "$VADA_START_BY" ]
echo "$VADA_OPERATION" >>"$1/writes"
printf '%s %s' "$VADA_START_BY" "$VADA_CHANGES" >"$1/told"
echo "$VADA_INCIDENT" >>"$1/incidents"
[ ! -e "$1/fail" ] || exit 7
echo v2 >"$1/api"
`)
	tools, _ := w.policy["bindings"].([]any)
	tool, isMap := tools[0].(map[string]any)
	if !isMap {
		t.Fatal("the site has no command")
	}
	tool["repeatable"] = true
	w.agree()
	w.start("list")
	until := time.Now().Add(50 * time.Second)
	w.permit("list", "go", &v1.ShippingInstruction{Until: until.UnixMilli()}, "deploy service api")
	one := w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2"))
	one.StartSeconds, one.Expires = 3600, time.Now().Add(time.Hour)
	w.propose("list", one)
	w.settle()
	w.in("list", "deploy", transitionDone, "")
	w.has("told", strconv.FormatInt(until.Unix(), 10)+
		` [{"kind":"service","id":"api","expect":"v1","desired":"v2"}]`)

	// Each attempt is told the incident that its own stop would be.
	w.set("fail", "")
	w.propose("list", w.plan("again", w.change("service", "api", "deploy", "v2", "v3")))
	w.settle()
	w.in("list", "again", transitionStopped, "exited with 7")
	if err := w.decide("retry", &v1.RolloutDecision{
		Candidate: "list-candidate", Transition: "again", Reason: "Once more",
	}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	all := w.ledgerOf("list").Transitions
	want := []string{all[0].Operation + "/stopped/0", all[1].Operation + "/stopped/0", all[1].Occurrence()}
	told, err := os.ReadFile(filepath.Join(w.world, "incidents"))
	if err != nil || strings.TrimSpace(string(told)) != strings.Join(want, "\n") || want[1] == want[2] {
		t.Fatalf("the attempts were told %q (%v), want %q", told, err, want)
	}
	w.counts("writes", 3)

	// A host that needed too long to prepare the files does not start the command either.
	s := w.state("list")
	h := &operations{shipment{c: w.Controller, s: s, r: s.release("list-candidate"), k: s.Candidates[0]}}
	p := w.ledgerOf("list").Transitions[0]
	j := h.apply(&p, "slow")
	j.Attempt.Guard = &v1.CommandGuard{StartBy: time.Now().UnixMilli()}
	if r := j.execute(t.Context(), clock.System{}); outcomeOf(r).NotStarted != true || r.Manifest.Tree == "" {
		t.Fatalf("a late command gave %+v", r)
	}
	w.writes(3)

	// Such a host watches over nothing, so that it cannot act on a later attempt.
	dir := h.c.spool(j.Attempt)
	j.Attempt.Guard.RecoverAt = time.Now().Add(-time.Second).UnixMilli()
	if err := errors.Join(holder.PrepareDir(dir), j.carryOut(t.Context(), clock.System{}, dir)); err != nil {
		t.Fatal(err)
	}
	if !exists(dir, "receipt") || exists(dir, decisionFile) {
		t.Fatal("the host judges a command that never ran")
	}
}

// One component stays stale and an existing save is broken. Only the component
// is corrected, the migration runs once, and health stays failed until the save
// works.
func TestGuardedProductionAssurance(t *testing.T) {
	w := newSite(t)
	for name, value := range map[string]string{
		"api": "v1", "web": "v1", "main": "7", "save": "broken", "skip-web": "",
	} {
		w.set(name, value)
	}
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service *", "migrate database main")
	web := w.change("service", "web", "deploy", "v1", "v2")
	workflow := w.plan("workflow", w.change("service", "api", "deploy", "v1", "v2"), web,
		w.change("database", "main", "migrate", "7", "8"))
	w.propose("list", workflow)
	w.settle()
	w.in("list", "workflow", transitionStopped, "service:web")
	if err := os.Remove(filepath.Join(w.world, "skip-web")); err != nil {
		t.Fatal(err)
	}
	fix := w.plan("fix-web", web)
	fix.Replaces = []string{"workflow"}
	fix.Probes = []rollout.Probe{{Name: "existing-save", Expect: "opens", Call: rollout.Call{
		Binding: rollout.Binding{ID: "read"}, Args: []string{filepath.Join(w.world, "save")},
	}}}
	w.propose("list", fix)
	w.settle()
	w.in("list", "fix-web", transitionStopped, "existing-save")
	w.writes(2)
	w.has("main", "8")
	r := w.released("list")
	for _, wanted := range workflow.Resources() {
		if !slices.ContainsFunc(r.Attempts, func(e *v1.Effect) bool {
			return e.Destination == wanted.Key() && e.Confirmed && !e.Rollback
		}) {
			t.Fatalf("%s has no receipt: %v", wanted.Key(), r)
		}
	}
	if r.Health != string(rollout.Failed) || r.Released {
		t.Fatalf("release %v, want failed health and no judgement", r)
	}

	w.set("save", "opens")
	if err := w.control(&v1.ControlRequest{DesignId: "list", OperationId: "verify", Action: &v1.ControlRequest_Rollout{
		Rollout: &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Fixed", Transition: "fix-web", Verify: true},
	}}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.in("list", "fix-web", transitionDone, "")
	w.writes(2)
	if r = w.released("list"); r.Health != healthy {
		t.Fatalf("release is %v", r)
	}
}

// watched is a switch whose host judges by itself when nobody else does.
func (w *site) watched(within int64) rollout.Transition {
	one := w.plan("switch", w.change("service", "controller", "deploy", "v1", "v2"))
	read := func(name, file, expect string) rollout.Probe {
		return rollout.Probe{Name: name, Expect: expect, Call: rollout.Call{
			Binding: rollout.Binding{ID: "read"}, Args: []string{filepath.Join(w.world, file)},
		}}
	}
	compatible := read("storage", "schema", "same")
	one.Probes = []rollout.Probe{read("answers", "answers", "yes")}
	one.Recovery = &rollout.Recovery{
		WithinSeconds: within, Health: read("answers", "answers", "yes"), Compatible: &compatible,
		Restore: &rollout.Call{Binding: rollout.Binding{ID: "change"}, Args: []string{"controller", "v2", "v1"}},
	}
	return one
}

// The new controller never comes back. The host restores only with a permit of
// its own, and leaves a record either way.
func TestGuardedHostRecoversAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		grants   []string
		until    time.Duration
		expireAt string
		answers  string
		schema   string
		holds    string
		outcome  rollout.Outcome
		detail   string
		writes   int
	}{
		"with a permit": {
			[]string{"restore service controller"}, time.Hour, "", "no", "same", "v1", rollout.Failed, "earlier state was restored", 2,
		},
		"without a permit": {nil, 0, "", "no", "same", "v2", rollout.Unknown, "Somebody has to intervene", 1},
		"after the permit": {
			[]string{"restore service controller"}, 5 * time.Second, "receipt", "no", "same", "v2", rollout.Unknown,
			"permit to restore has ended", 1,
		},
		"incompatible stores": {
			[]string{"restore service controller"}, time.Hour, "", "no", "new", "v2", rollout.Unknown, "compatibility check storage", 1,
		},
		// Missing evidence is no failure, so a valid permit and a reachable resource change nothing.
		"no answer": {
			[]string{"restore service controller"}, time.Hour, "", "", "same", "v2", rollout.Unknown, "did not report", 1,
		},
		"no answer in time": {
			[]string{"restore service controller"}, time.Hour, "answers", "late", "same", "v2", rollout.Unknown, "gave no result", 1,
		},
		"a permit that ends during the checks": {
			[]string{"restore service controller"}, 10 * time.Second, "schema", "no", "same", "v2", rollout.Unknown,
			"time to start had passed", 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The worker reads the same driven clock. Advance only after it
			// has reached the point that this row means to exercise.
			driver, err := clock.NewDriver(t.TempDir(), time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(clock.Env, driver.Path())
			driven, err := clock.OpenDriven(driver.Path())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if failure := driven.Close(); failure != nil {
					t.Error(failure)
				}
			})
			advance := func(d time.Duration) {
				if failure := driver.Advance(d); failure != nil {
					t.Fatal(failure)
				}
			}
			w := siteFor(t, newSerialYard(t))
			w.now, w.intervals = driver.Now, driven
			w.write("tools/read", `#!/bin/sh
if [ -f "$1.block" ]; then
    touch "$1.reading"
    while [ -f "$1.block" ]; do sleep 0.02; done
fi
exec cat "$1"
`)
			w.set("controller", "v1")
			w.set("answers", tc.answers)
			w.set("schema", tc.schema)
			w.agree()
			w.start("list")
			w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller")
			if tc.grants != nil {
				w.permit(
					"list",
					"back",
					&v1.ShippingInstruction{Until: driver.Now().Add(tc.until).UnixMilli()},
					tc.grants...)
			}
			one := w.watched(1)
			block := tc.expireAt
			if block == "receipt" {
				block = ""
			}
			if block != "" {
				w.set(block+".block", "")
			}
			w.propose("list", one)
			ctx, die := context.WithCancel(t.Context())
			w.launch(ctx)
			die()
			w.Wait()
			execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
			w.until(
				"command receipt",
				func() bool { return exists(filepath.Join(w.root, "commands", execution), "receipt") },
			)
			if tc.expireAt == "receipt" {
				advance(tc.until)
			} else {
				advance(time.Second)
			}
			if block != "" {
				w.until("host checking "+block, func() bool { return exists(w.world, block+".reading") })
				if block == "schema" {
					advance(tc.until)
					if err = os.Remove(filepath.Join(w.world, block+".block")); err != nil {
						t.Fatal(err)
					}
				} else {
					advance(time.Duration(one.DeadlineSeconds) * time.Second)
				}
			}
			var report *HostReport
			w.until("the host", func() bool {
				var err error
				report, err = Recover(w.dir, execution, driven, false)
				if err != nil {
					t.Fatal(err)
				}
				return report.Recovery != nil
			})
			if !strings.Contains(report.Recovery.Detail, tc.detail) || report.Transition.ID != "switch" {
				t.Fatalf("the host reports %+v", report.Recovery)
			}
			w.has("controller", tc.holds)

			w.restart()
			w.now, w.intervals = driver.Now, driven
			w.settle()
			w.in("list", "switch", transitionStopped, tc.detail)
			if p := w.ledgerOf("list").Transitions[0]; p.Stop.Outcome != tc.outcome || p.Attempts[0].Recovered == nil {
				t.Fatalf("the record is %+v", p)
			}
			w.writes(tc.writes)
			w.counts("starts", tc.writes)
			if tc.holds != "v2" || tc.schema != "same" {
				return
			}
			if tc.answers == "" {
				// The evidence is there again, and looking is enough.
				w.set("answers", "yes")
				if err := w.decide("look", &v1.RolloutDecision{
					Candidate: "list-candidate", Transition: "switch", Reason: "The network is back",
				}); err != nil {
					t.Fatal(err)
				}
				w.settle()
				w.in("list", "switch", transitionDone, "")
				w.counts("starts", 1)
				w.has("controller", "v2")
				return
			}
			if tc.grants == nil {
				// The controller accepted the host verdict and released the resource.
				if _, failure := Recover(
					w.dir,
					execution,
					driven,
					true,
				); failure == nil ||
					!strings.Contains(failure.Error(), "controller has judged") {
					t.Fatalf("owner could still reverse after controller recovery: %v", failure)
				}
				w.has("controller", "v2")
			}
		})
	}
}

// A controller that comes back in time judges for itself, and the host stands
// down.
func TestGuardedHostStandsDown(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("answers", "yes")
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller", "restore service controller")
	w.propose("list", w.watched(3600))
	w.settle()
	w.in("list", "switch", transitionDone, "")
	w.writes(1)
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	if _, err := Recover(w.dir, execution, clock.System{}, true); err == nil {
		t.Fatal("a judged command was undone on its host")
	}
	w.has("controller", "v2")
}

// A host that died after it took the judgement leaves the owner's way back open.
func TestGuardedHostDiesWhileItActs(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("answers", "no")
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller")
	w.propose("list", w.watched(1))
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	dir := filepath.Join(w.root, "commands", execution)
	w.until("the host", func() bool { return exists(dir, recoveryFile) })
	// The host died before it wrote down what it did.
	if err := os.Remove(filepath.Join(dir, recoveryFile)); err != nil {
		t.Fatal(err)
	}
	lock, err := takeOver(clock.System{}, dir, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Recover(w.dir, execution, clock.System{}, true)
	if err == nil || !strings.Contains(err.Error(), "is acting") {
		t.Fatalf("two of them act at once: %v", err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	report, err := Recover(w.dir, execution, clock.System{}, false)
	if err != nil || report.Recovery == nil || !strings.Contains(report.Recovery.Detail, "ended while it acted") {
		t.Fatalf("Recover = %+v, %v", report, err)
	}
	report, err = Recover(w.dir, execution, clock.System{}, true)
	if err != nil || !report.Ended || report.Recovery.GetOutcome() != string(rollout.NotApplied) {
		t.Fatalf("Recover = %+v, %v", report, err)
	}
	w.has("controller", "v1")
}

// The owner's own restoration is done once, and stays on record.
func TestGuardedPendingRestoration(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("answers", "no")
	w.set("schema", "same")
	w.write("tools/change", changeTool+`
if [ "$(cat "$world/controller")" = v1 ]; then exit 75; fi
`)
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller")
	w.propose("list", w.watched(3600))
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	w.until("the receipt", func() bool { return exists(filepath.Join(w.root, "commands", execution), "receipt") })
	first, err := Recover(w.dir, execution, clock.System{}, true)
	if err != nil || first.Recovery.GetOutcome() != "restoration_pending" {
		t.Fatalf("a transient identity settled a supervised restoration: %+v, %v", first, err)
	}
	w.set("controller", "v2")
	if _, err = Recover(
		w.dir,
		execution,
		clock.System{},
		true,
	); err == nil ||
		!strings.Contains(err.Error(), "supervisor") {
		t.Fatalf("second request during restoration: %v", err)
	}
	w.writes(2)
}

func TestGuardedOwnerRestoresOnce(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("answers", "no")
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller")
	w.propose("list", w.watched(3600))
	ctx, die := context.WithCancel(t.Context())
	w.launch(ctx)
	die()
	w.Wait()
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	w.until("the receipt", func() bool { return exists(filepath.Join(w.root, "commands", execution), "receipt") })
	first, err := Recover(w.dir, execution, clock.System{}, true)
	if err != nil || !first.Ended || first.Recovery.GetOutcome() != string(rollout.NotApplied) {
		t.Fatalf("first restoration unconfirmed: %+v, %v", first, err)
	}
	if second, err := Recover(w.dir, execution, clock.System{}, true); err == nil ||
		!strings.Contains(err.Error(), "already restored") {
		t.Fatalf("the second restoration: %+v, %v", second, err)
	}
	report, err := Recover(w.dir, execution, clock.System{}, false)
	if err != nil || report.Recovery.Outcome != string(rollout.NotApplied) {
		t.Fatalf("the restoration is no longer on record: %+v, %v", report, err)
	}
	w.has("controller", "v1")
	w.writes(2)
}

// A command without a recovery plan is explained on its host too, and asking to
// restore it changes nothing about who judges it.
func TestGuardedHostExplainsAPlainCommand(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "deploy", transitionDone, "")
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	_, err := Recover(w.dir, execution, clock.System{}, true)
	if err == nil || !strings.Contains(err.Error(), "has no restoration") {
		t.Fatalf("Recover = %v", err)
	}
	report, err := Recover(w.dir, execution, clock.System{}, false)
	if err != nil || !report.Ended || report.ExitCode != 0 || report.Transition != nil || report.Recovery != nil {
		t.Fatalf("Recover = %+v, %v", report, err)
	}
}

// The owner gives a Design up while a written switch is still being judged. That
// ends the host's watch in time, and another Release can have the resource.
func TestGuardedWithdrawalReleasesTheResource(t *testing.T) {
	w := newSite(t)
	w.set("controller", "v1")
	w.set("answers", "")
	w.set("schema", "same")
	w.agree()
	for _, design := range []string{"list", "notes"} {
		w.start(design)
		w.permit(design, "go", &v1.ShippingInstruction{}, "deploy service controller")
	}
	one := w.watched(3600)
	one.RetrySeconds = 1
	w.propose("list", one)
	w.settle()
	w.in("list", "switch", transitionWaiting, "probe answers")
	w.edit("list", func(s *state) { s.Execution = withdrawn })
	notices := len(w.state("list").Notices)
	w.restart()
	w.propose("notes", w.plan("other", w.change("service", "controller", "deploy", "v2", "v3")))
	w.settle()
	w.set("answers", "yes")
	w.until("the next look", func() bool {
		w.settle()
		return w.transition("list", "switch").State == transitionDone
	})
	w.settle()
	w.in("notes", "other", transitionDone, "")
	w.writes(2)
	w.has("controller", "v3")
	if s := w.state("list"); len(s.Notices) != notices || !w.finished(s) {
		t.Fatalf("the withdrawn Design was woken or never ended: %v", s.Notices)
	}
	execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
	who, err := os.ReadFile(filepath.Join(w.root, "commands", execution, decisionFile))
	if err != nil || string(who) != byController {
		t.Fatalf("the host still judges the command: %q, %v", who, err)
	}
}

// A branch and a tag go out together, or not at all. Whatever somebody else did
// to either meanwhile stops the push and stays as it is.
func TestGuardedGitPublication(t *testing.T) {
	const push = `#!/bin/sh
set -eu
[ ! -e "$1/../interfere" ] || "$1/../interfere" "$1"
echo "$VADA_OPERATION" >>"$1/../world/writes"
exec git push --quiet --atomic --force-with-lease="refs/heads/main:$2" --force-with-lease=refs/tags/v2: \
	"$1" "$3:refs/heads/main" "$3:refs/tags/v2"
`
	const theirs = "#!/bin/sh\nexec git -C \"$1\" update-ref refs/heads/main refs/heads/theirs\n"
	for name, tc := range map[string]struct {
		before, during bool
		state, detail  string
		writes         int
	}{
		"both refs":            {state: transitionDone, writes: 1},
		"the tag exists":       {before: true, state: transitionStopped, detail: "so nothing was written"},
		"main moves meanwhile": {during: true, state: transitionStopped, detail: "neither the earlier", writes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			remote := w.target("remote.git")
			w.write("tools/push", push)
			w.policy = map[string]any{"bindings": []any{
				map[string]any{
					"id": "push", "command": []string{"./tools/push", remote}, "enforces": true, "synchronous": true,
					"writes": []any{
						map[string]any{"kind": "git-ref", "id": "main", "action": "publish"},
						map[string]any{"kind": "git-ref", "id": "v2", "action": "publish"},
					},
				},
				map[string]any{"id": "refs", "command": []string{"git", "ls-remote", remote}},
			}}
			w.agree()
			w.start("list")
			next := w.released("list").Revision
			w.git("clone", "-q", "--bare", w.repo, remote)
			w.git("-C", remote, "update-ref", "refs/heads/main", w.base)
			other := w.git("commit-tree", "-m", "Theirs", w.base+"^{tree}", "-p", w.base)
			w.git("push", "-q", remote, other+":refs/heads/theirs")
			if tc.before {
				w.git("push", "-q", remote, other+":refs/tags/v2")
			}
			if tc.during {
				if err := os.WriteFile(w.target("interfere"), []byte(theirs), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			refs := w.git("ls-remote", remote)
			ref := func(id, full, from string) rollout.Change {
				return rollout.Change{
					Resource: rollout.Resource{Kind: "git-ref", ID: id}, Action: "publish", Expect: from, Desired: next,
					Read: rollout.Read{
						Call:    rollout.Call{Binding: rollout.Binding{ID: "refs"}, Args: []string{full}},
						Pattern: `(?m)^([0-9a-f]+)\s`, EmptyIsAbsent: true,
					},
				}
			}
			w.permit("list", "go", &v1.ShippingInstruction{}, "publish git-ref main", "publish git-ref v2")
			w.propose("list", rollout.Transition{
				ID: "push", Reason: "the request", DeadlineSeconds: 60,
				Changes: []rollout.Change{ref("main", "refs/heads/main", w.base), ref("v2", "refs/tags/v2", "absent")},
				Apply:   &rollout.Call{Binding: rollout.Binding{ID: "push"}, Args: []string{w.base, next}},
			})
			w.settle()
			one := w.in("list", "push", tc.state, tc.detail)
			w.writes(tc.writes)
			switch {
			case tc.state == transitionDone:
				if got := w.git("ls-remote", remote, "refs/heads/main", "refs/tags/v2"); strings.Count(got, next) != 2 {
					t.Fatalf("the remote has %s", got)
				}
			case tc.during:
				if got := w.git("ls-remote", remote, "refs/tags/v2"); got != "" || one.Changes[0].Confirmed {
					t.Fatalf("a part was published: %s, %v", got, one)
				}
			default:
				if got := w.git("ls-remote", remote); got != refs {
					t.Fatalf("the remote was changed to %s", got)
				}
			}
		})
	}
}

// A command that may still write keeps its resource, for other Releases too,
// until an Observation made after it shows that it is over.
func TestGuardedUncertainWriteIsSettled(t *testing.T) {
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
	observe := func(id string) {
		w.edit("list", func(s *state) {
			s.Observations = append(s.Observations, &v1.Observation{Id: id, UnixMillis: time.Now().UnixMilli()})
		})
	}
	decide := func(op string, d *v1.RolloutDecision) error {
		d.Candidate, d.Transition, d.Reason = "list-candidate", "deploy", "The run has ended"
		return w.decide(op, d)
	}
	observe("early")
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	if one := w.in(
		"list",
		"deploy",
		transitionStopped,
		"no proof",
	); !slices.Equal(
		one.Next,
		[]string{"retry", "settle"},
	) {
		t.Fatalf("offered %v", one.Next)
	}
	w.propose("notes", w.plan("other", w.change("service", "api", "deploy", "v1", "v3")))
	w.settle()
	w.in("notes", "other", transitionWaiting, "is being changed by")
	refusedWith(t, decide("too-early", &v1.RolloutDecision{Settled: "early"}), "made after the command")
	w.writes(1)

	observe("ended")
	if err := decide("settle", &v1.RolloutDecision{Settled: "ended"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.world, "skip-api")); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.in("notes", "other", transitionDone, "")
	w.writes(2)
	w.has("api", "v3")
}

// A file that was published and failed its check is examined again after the
// cause is gone. It is not written again.
func TestRolloutVerifiesWithoutAWrite(t *testing.T) {
	w := newSite(t)
	w.set("answer", "broken")
	w.policy = map[string]any{"stages": []any{w.stage("local", "app")}}
	w.placed = []string{}
	w.singleton("#!/bin/sh\nexec cat '"+filepath.Join(w.world, "answer")+"'\n", "app")
	if _, err := w.act("list", shipper, &v1.ActRequest{
		OperationId: "install", Action: &v1.ActRequest_Publish{Publish: w.target("app")},
	}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	before, err := os.Stat(w.target("app"))
	r := w.released("list")
	if err != nil || !r.Released || r.Health != string(rollout.Failed) {
		t.Fatalf("%v, %v", r, err)
	}
	w.set("answer", "[]")
	if err = w.decide(
		"verify",
		&v1.RolloutDecision{Candidate: "list-candidate", Reason: "Fixed", Verify: true},
	); err != nil {
		t.Fatal(err)
	}
	w.settle()
	after, err := os.Stat(w.target("app"))
	if r = w.released("list"); err != nil || r.Health != healthy || len(r.Attempts) != 1 ||
		!os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("%v, %v", r, err)
	}
}

func remoteSite(t *testing.T, answers string, opts fleettest.Options) (*site, string) {
	t.Helper()
	w := newSite(t)
	nodes := fleettest.StartWith(t, opts, "builder")
	w.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: "local", Hosts: nodes.Hosts})
	w.restart()
	bindings, ok := w.policy["bindings"].([]any)
	if !ok {
		t.Fatal("no bindings")
	}
	for _, one := range bindings {
		if b, isMap := one.(map[string]any); isMap {
			b["host"] = "builder"
		}
	}
	w.set("controller", "v1")
	w.set("answers", answers)
	w.set("schema", "same")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service controller", "restore service controller")
	return w, nodes.StateDirs["builder"]
}

// The command runs on a host of its own, which is no part of the resource it
// changes. That host starts it once and judges it when the controller is away.
// What it needs for that runs there too.
func TestGuardedCommandOnAnotherHost(t *testing.T) {
	t.Run("judged by the controller", func(t *testing.T) {
		w, node := remoteSite(t, "yes", fleettest.Options{RunCommand: NodeCommand})
		w.propose("list", w.watched(3600))
		w.settle()
		if one := w.in("list", "switch", transitionDone, ""); one.Host != "builder" {
			t.Fatalf("the command ran on %q", one.Host)
		}
		w.writes(1)
		execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
		if _, err := Recover(node, execution, clock.System{}, true); err == nil {
			t.Fatal("a judged command was undone on its host")
		}
	})
	t.Run("restored by its host", func(t *testing.T) {
		w, node := remoteSite(t, "no", fleettest.Options{RunCommand: NodeCommand})
		w.propose("list", w.watched(1))
		ctx, die := context.WithCancel(t.Context())
		w.launch(ctx)
		die()
		w.Wait()
		execution := w.ledgerOf("list").Transitions[0].Attempts[0].Execution
		w.until("the host", func() bool {
			report, err := Recover(node, execution, clock.System{}, false)
			if err != nil {
				t.Fatal(err)
			}
			return report.Recovery != nil
		})
		w.has("controller", "v1")
		w.restart()
		w.settle()
		w.in("list", "switch", transitionStopped, "earlier state was restored")
		w.writes(2)
	})
}

// After Delivered nothing is written or examined again. The result of a write
// that was under way is still recorded.
func TestGuardedReleaseEndsWithItsDesign(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.propose("list", w.plan("deploy", w.change("service", "api", "deploy", "v1", "v2")))
	w.edit("list", func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "Enough"} })
	notices := len(w.state("list").Notices)
	w.settle()
	w.writes(0)
	if s := w.state("list"); len(s.Notices) != notices || !w.finished(s) {
		t.Fatalf("a closed Design was woken: %v", s.Notices)
	}

	// Another one ends while its command runs.
	w.set("web", "v1")
	w.set("block", "")
	w.start("notes")
	w.permit("notes", "go", &v1.ShippingInstruction{}, "deploy service web")
	w.propose("notes", w.plan("deploy", w.change("service", "web", "deploy", "v1", "v2")))
	w.pass("notes")
	w.until("the write", func() bool { return exists(w.world, "writes") })
	w.edit("notes", func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "Enough"} })
	if err := os.Remove(filepath.Join(w.world, "block")); err != nil {
		t.Fatal(err)
	}
	w.Wait()
	w.pass("notes")
	w.Wait()
	w.writes(1)
	if one := w.in("notes", "deploy", transitionDone, ""); !one.Changes[0].Confirmed {
		t.Fatalf("the result of the write was lost: %v", one)
	}
}

func TestGuardedRestorationNeedsFreshEvidence(t *testing.T) {
	t.Parallel()
	s := state{Design: &v1.Design{Observations: []*v1.Observation{
		{Id: "old", UnixMillis: 200},
		{Id: "same", UnixMillis: 300},
		{Id: "after", UnixMillis: 301},
	}}}
	l := rollout.Ledger{Transitions: []rollout.Progress{{
		Transition: rollout.Transition{ID: "deploy"},
		Attempts: []rollout.Dispatch{{
			At:        time.UnixMilli(100),
			Recovered: &rollout.Recovered{Outcome: rollout.RestorationPending, At: time.UnixMilli(300)},
		}},
	}}}
	for _, id := range []string{"old", "same", "after"} {
		err := s.settles(&l, &v1.RolloutDecision{Transition: "deploy", Settled: id})
		if (err == nil) != (id == "after") {
			t.Errorf("evidence %q for a restoration: %v", id, err)
		}
	}
}
