package rollout_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

var errCrashed = errors.New("the controller died here")

// world is a disposable set of external systems, a controller's durable record and its commands. What a crash leaves
// is exactly record, held, runs and claims.
type world struct {
	t      *testing.T
	drive  *clock.Driver
	clock  clock.Clock
	record []byte
	// held is what each resource holds, by its key.
	held map[string]string
	// apply is what the command of a transition does to held. It returns its exit status.
	apply map[string]func() int32
	// healthy answers each probe.
	healthy map[string]string
	// unread makes a resource unreadable.
	unread map[string]bool
	// permit answers for authority. Nil permits everything that is asked for.
	permit    func(q rollout.Authority) (rollout.Permit, error)
	questions int
	// crash names the moment at which the controller dies, once.
	crash  string
	kill   context.CancelCauseFunc
	runs   map[string]rollout.Ended
	claims map[string]string
	// recovered is what the host of a command did for itself.
	recovered *rollout.Recovered
	// keeps leaves the record of each command as it is in runs.
	keeps bool
	// unstarted is why the host starts no command.
	unstarted string
	// away refuses to end the watch of a host.
	away error
	// looking runs before each observation.
	looking func()
	// limits are the times that the observations were given.
	limits []time.Duration
	starts []rollout.Start
	writes []string
	events []rollout.Event
}

func newWorld(t *testing.T) *world {
	t.Helper()
	drive, err := clock.NewDriver(t.TempDir(), time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(drive.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := driven.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return &world{
		t: t, drive: drive, clock: driven, held: map[string]string{}, apply: map[string]func() int32{},
		healthy: map[string]string{}, unread: map[string]bool{}, runs: map[string]rollout.Ended{},
		claims: map[string]string{},
	}
}

func (w *world) dies(at string) error {
	if w.crash != at {
		return nil
	}
	w.crash = ""
	w.kill(errCrashed)
	return errCrashed
}

func (w *world) SaveLedger(_ context.Context, l rollout.Ledger) error {
	if held := w.ledger(); l.Version != held.Version+1 {
		return errStale
	}
	data, err := json.Marshal(l)
	if err == nil {
		w.record = data
	}
	return err
}

func (w *world) ledger() rollout.Ledger {
	l := rollout.Ledger{Release: "release"}
	if w.record != nil {
		if err := json.Unmarshal(w.record, &l); err != nil {
			w.t.Fatal(err)
		}
	}
	return l
}

func (w *world) Authorize(_ context.Context, q rollout.Authority) (rollout.Permit, error) {
	w.questions++
	if w.permit != nil {
		return w.permit(q)
	}
	return everything(q), nil
}

func everything(q rollout.Authority) rollout.Permit {
	given := rollout.Permit{Grants: []string{"owner/go"}}
	for _, c := range q.Changes {
		given.Approvals = append(given.Approvals, c.Authority())
	}
	return given
}

func (w *world) Claim(_ context.Context, operation string, resources []rollout.Resource) error {
	for _, r := range resources {
		if by := w.claims[r.Key()]; by != "" && by != operation {
			return &rollout.RefusalError{Reason: r.Key() + " is being changed by " + by}
		}
	}
	for _, r := range resources {
		w.claims[r.Key()] = operation
	}
	return nil
}

func (w *world) Commit(_ context.Context, operation string, resources []rollout.Resource) error {
	for _, r := range resources {
		if w.claims[r.Key()] != operation {
			return &rollout.RefusalError{Reason: "lost claim for " + r.Key()}
		}
	}
	return nil
}

func (w *world) Free(_ context.Context, operation string) error {
	maps.DeleteFunc(w.claims, func(_, by string) bool { return by == operation })
	return nil
}

func (w *world) Prepare(context.Context, rollout.Progress, string) error { return nil }

func (w *world) Dispatch(_ context.Context, p rollout.Progress, d rollout.Dispatch, start rollout.Start) error {
	if err := w.dies("before the dispatch"); err != nil {
		return err
	}
	if w.unstarted != "" {
		return nil
	}
	w.starts = append(w.starts, start)
	w.writes = append(w.writes, p.Transition.ID)
	ended := rollout.Ended{}
	if do := w.apply[p.Transition.ID]; do != nil {
		ended.Result.ExitCode = do()
	} else {
		w.reach(p.Transition)
	}
	ended.Lost = ended.Result.ExitCode < 0
	w.runs[d.Execution] = ended
	return w.dies("after the write")
}

// reach gives every resource of a transition its desired identity.
func (w *world) reach(t rollout.Transition) {
	for _, c := range t.Changes {
		w.held[c.Key()] = c.Desired
	}
}

func (w *world) Await(_ context.Context, _ rollout.Progress, execution string) (rollout.Ended, error) {
	ended, started := w.runs[execution]
	ended.NotStarted = !started
	if !w.keeps {
		ended.Recovered = w.recovered
	}
	if w.unstarted != "" {
		return rollout.Ended{NotStarted: true, Detail: w.unstarted}, nil
	}
	return ended, w.dies("before the receipt")
}

func (w *world) StandDown(context.Context, rollout.Progress, string) (*rollout.Recovered, error) {
	return w.recovered, w.away
}

func (w *world) Run(_ context.Context, call rollout.Call, limit time.Duration) (string, capture.Result, error) {
	w.limits = append(w.limits, limit)
	if w.looking != nil {
		w.looking()
	}
	what := call.Args[0]
	if answer, isProbe := strings.CutPrefix(what, "probe "); isProbe {
		return "probe", capture.Result{Text: cmp.Or(w.healthy[answer], "good")}, nil
	}
	if w.unread[what] {
		return "read", capture.Result{ExitCode: 7, Text: "no route"}, nil
	}
	return "read", capture.Result{Text: w.held[what]}, nil
}

func (w *world) Report(_ context.Context, e rollout.Event) error {
	if !slices.ContainsFunc(w.events, func(o rollout.Event) bool { return o.ID == e.ID }) {
		w.events = append(w.events, e)
	}
	return nil
}

func (w *world) dispatcher() rollout.Dispatcher {
	return rollout.Dispatcher{Clock: w.clock, Commands: w}
}

func (w *world) propose(t rollout.Transition) {
	w.t.Helper()
	if _, err := w.dispatcher().Propose(w.t.Context(), w.ledger(), t); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) refuses(t rollout.Transition, why string) {
	w.t.Helper()
	before := w.ledger().Version
	_, err := w.dispatcher().Propose(w.t.Context(), w.ledger(), t)
	if err == nil || !strings.Contains(err.Error(), why) || w.ledger().Version != before {
		w.t.Fatalf("Propose(%s) = %v, want a refusal with %q and no record", t.ID, err, why)
	}
}

func (w *world) advance() rollout.Ledger {
	w.t.Helper()
	l, err := w.dispatcher().Advance(w.t.Context(), w.ledger())
	if err != nil {
		w.t.Fatal(err)
	}
	return l
}

// crashes advances a controller that dies at a moment. Only its durable record is left.
func (w *world) crashes(at string) {
	w.t.Helper()
	ctx, kill := context.WithCancelCause(w.t.Context())
	defer kill(nil)
	w.crash, w.kill = at, kill
	if _, err := w.dispatcher().Advance(ctx, w.ledger()); !errors.Is(err, errCrashed) && w.crash != "" {
		w.t.Fatalf("the controller did not die %s: %v", at, err)
	}
}

func (w *world) decide(id string, d rollout.Decision) error {
	w.t.Helper()
	d.Actor, d.Reason = "owner", "looked at it"
	_, err := w.dispatcher().Decide(w.t.Context(), w.ledger(), id, d)
	return err
}

func (w *world) mustDecide(id string, d rollout.Decision) {
	w.t.Helper()
	if err := w.decide(id, d); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wrote(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.writes, want) {
		w.t.Fatalf("commands that wrote: %q, want %q", w.writes, want)
	}
}

func (w *world) stopped(id string, outcome rollout.Outcome, why string) *rollout.Progress {
	w.t.Helper()
	l := w.ledger()
	p := l.Find(id)
	if p.Stop == nil || p.Stop.Outcome != outcome || !strings.Contains(p.Stop.Reason, why) {
		w.t.Fatalf("%s: stop %s, want %s with %q", id, show(p), outcome, why)
	}
	return p
}

func (w *world) waits(id, why string) *rollout.Progress {
	w.t.Helper()
	l := w.ledger()
	p := l.Find(id)
	if p.Wait == nil || p.Stop != nil || !strings.Contains(p.Wait.Reason, why) {
		w.t.Fatalf("%s: %s, want a wait with %q", id, show(p), why)
	}
	return p
}

func (w *world) done(id string) *rollout.Progress {
	w.t.Helper()
	l := w.ledger()
	p := l.Find(id)
	if !p.Done() {
		w.t.Fatalf("%s is not done: %s", id, show(p))
	}
	return p
}

func (w *world) pass(d time.Duration) {
	w.t.Helper()
	if err := w.drive.Advance(d); err != nil {
		w.t.Fatal(err)
	}
}

func looks() rollout.Binding { return rollout.Binding{ID: "look", Command: []string{"look"}} }

func change(kind, id, action, from, to string) rollout.Change {
	r := rollout.Resource{Kind: kind, ID: id}
	return rollout.Change{
		Resource: r, Action: action, Expect: from, Desired: to,
		Read: rollout.Read{Call: rollout.Call{Binding: looks(), Args: []string{r.Key()}}, EmptyIsAbsent: true},
	}
}

func probe(name string) rollout.Probe {
	return rollout.Probe{
		Name:   name,
		Call:   rollout.Call{Binding: looks(), Args: []string{"probe " + name}},
		Expect: "good",
	}
}

// transition is an approved command with these effects. The world starts with what it expects.
func (w *world) transition(id string, changes ...rollout.Change) rollout.Transition {
	b := rollout.Binding{ID: "do-" + id, Command: []string{"do"}, Enforces: true, Synchronous: true}
	for _, c := range changes {
		b.Writes = append(b.Writes, rollout.Reach{Kind: c.Kind, ID: c.ID, Action: c.Action})
		if _, known := w.held[c.Key()]; !known {
			w.held[c.Key()] = c.Expect
		}
	}
	return rollout.Transition{
		ID: id, Reason: "the plan", Subject: "revision", Apply: &rollout.Call{Binding: b}, Changes: changes,
		DeadlineSeconds: 600, RetrySeconds: 60,
	}
}

func service(id string) rollout.Change { return change("service", id, "deploy", "v1", "v2") }

// unconfirmed lists the resources whose latest receipt is missing or was taken back.
func unconfirmed(l rollout.Ledger, audience []rollout.Resource) []rollout.Resource {
	var out []rollout.Resource
	for _, r := range audience {
		holds := false
		for n := range l.Transitions {
			if p := &l.Transitions[n]; p.Receipt(r) != nil {
				holds = !p.Transition.Undoes() && p.Reverted() == nil
			}
		}
		if !holds {
			out = append(out, r)
		}
	}
	return out
}

// A trigger is one command with several effects. Each gets its own receipt, and publication is told from health.
func TestLedgerConfirmsEveryEffectOfOneTrigger(t *testing.T) {
	w := newWorld(t)
	migration := change("database", "main", "migrate", "7", "8")
	migration.Indirect = true
	deploy := w.transition("deploy", service("api"), migration)
	deploy.Probes = []rollout.Probe{probe("save")}
	w.healthy["save"] = "broken"
	deploy.RetrySeconds = 0
	w.propose(deploy)
	l := w.advance()

	w.wrote("deploy")
	w.stopped("deploy", rollout.Failed, "probe save")
	audience := deploy.Resources()
	if left := unconfirmed(l, audience); len(left) != 0 || l.Health() != rollout.Failed {
		t.Fatalf("unconfirmed %v with health %s, want published and failed", left, l.Health())
	}
	for _, r := range l.Receipts() {
		if !r.Changed || r.Reconciled || r.Before == r.Identity || r.Operation != l.Transitions[0].Operation {
			t.Fatalf("receipt is %s", show(r))
		}
	}
	if !l.Receipts()[1].Indirect || len(w.claims) != 0 {
		t.Fatalf("receipts %s and claims %v", show(l.Receipts()), w.claims)
	}
	if got := unconfirmed(l, []rollout.Resource{{Kind: "service", ID: "elsewhere"}}); len(got) != 1 {
		t.Fatal("a resource that nobody changed counts as confirmed")
	}

	// Only the health is examined again.
	w.healthy["save"] = "good"
	w.permit = func(rollout.Authority) (rollout.Permit, error) {
		return rollout.Permit{}, &rollout.RefusalError{Reason: "held"}
	}
	w.mustDecide("deploy", rollout.Decision{ID: "again", Verify: true})
	w.advance()
	w.done("deploy")
	w.wrote("deploy")
}

func TestLedgerVerificationNeverAdoptsAnotherIdentity(t *testing.T) {
	w := newWorld(t)
	deploy := w.transition("deploy", service("api"))
	deploy.Probes = []rollout.Probe{probe("save")}
	w.healthy["save"], deploy.RetrySeconds = "broken", 0
	w.propose(deploy)
	w.advance()
	w.healthy["save"], w.held["service:api"] = "good", "v3"
	w.mustDecide("deploy", rollout.Decision{ID: "again", Verify: true})
	w.advance()
	w.stopped("deploy", rollout.Failed, `now holds "v3"`)
	w.wrote("deploy")

	pending := newWorld(t)
	pending.apply["deploy"] = func() int32 { return 1 }
	pending.propose(pending.transition("deploy", service("api")))
	pending.advance()
	if err := pending.decide("deploy", rollout.Decision{ID: "verify", Verify: true}); err == nil {
		t.Fatal("verification was offered for an effect that is not confirmed")
	}
}

// Every effect is authorized before the intent and again at the dispatch. Whatever ends the permit prevents the write.
func TestLedgerAsksForEveryEffectTwice(t *testing.T) {
	announce := change("announcement", "discord", "announce", "absent", "v2")
	announce.Indirect = true
	for name, tc := range map[string]struct {
		answer func(w *world, q rollout.Authority, question int) (rollout.Permit, error)
		reason string
		intent bool
	}{
		"an indirect effect without a grant": {func(_ *world, q rollout.Authority, _ int) (rollout.Permit, error) {
			q.Changes = q.Changes[:1]
			return everything(q), nil
		}, "announce announcement:discord", false},
		"a hold after the intent": {func(_ *world, q rollout.Authority, question int) (rollout.Permit, error) {
			if question == 2 {
				return rollout.Permit{}, &rollout.RefusalError{Reason: "held by the owner"}
			}
			return everything(q), nil
		}, "held by the owner", true},
		"a grant that expires while queued": {func(w *world, q rollout.Authority, question int) (rollout.Permit, error) {
			given := everything(q)
			given.Expires = time.Date(2026, 12, 25, 9, 1, 0, 0, time.UTC)
			if question == 2 {
				w.pass(time.Minute)
			}
			return given, nil
		}, "expired", true},
		"an authority that cannot be read": {func(*world, rollout.Authority, int) (rollout.Permit, error) {
			return rollout.Permit{}, errors.New("no database")
		}, "no database", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.permit = func(q rollout.Authority) (rollout.Permit, error) { return tc.answer(w, q, w.questions) }
			w.propose(w.transition("deploy", service("api"), announce))
			w.advance()
			w.wrote()
			p := w.waits("deploy", tc.reason)
			if (len(p.Attempts) == 1) != tc.intent || tc.intent && p.Attempts[0].Outcome != rollout.NotApplied {
				t.Fatalf("attempts are %s", show(p.Attempts))
			}
			if len(p.Observed) != 2 || len(w.claims) != 0 {
				t.Fatalf("the investigation is missing or a claim is left: %s, %v", show(p.Observed), w.claims)
			}
			w.permit = nil
			w.advance()
			w.done("deploy")
			w.wrote("deploy")
		})
	}
}

// A plan cannot hide what its command does, and a command cannot do what nobody approved.
func TestLedgerRefusesUndefinedTransitions(t *testing.T) {
	restored := func(change func(b *rollout.Binding)) func(t *rollout.Transition) {
		return func(t *rollout.Transition) {
			compatible := probe("storage")
			back := rollout.Binding{ID: "back", Command: []string{"back"}, Enforces: true, Writes: []rollout.Reach{
				{Kind: "service", ID: "api", Action: rollout.RestoreAction},
			}}
			change(&back)
			t.Probes = []rollout.Probe{probe("sessions")}
			t.Recovery = &rollout.Recovery{
				WithinSeconds: 60,
				Health:        probe("answers"),
				Compatible:    &compatible,
				Restore:       &rollout.Call{Binding: back},
			}
		}
	}
	for name, tc := range map[string]struct {
		change func(t *rollout.Transition)
		why    string
	}{
		"hidden effect": {func(t *rollout.Transition) {
			t.Apply.Binding.Writes = append(t.Apply.Binding.Writes,
				rollout.Reach{Kind: "announcement", ID: "*", Action: "announce"})
		}, "which the plan leaves out"},
		"unapproved effect":   {func(t *rollout.Transition) { t.Apply.Binding.Writes[0].ID = "web" }, "not approved to deploy"},
		"unapproved action":   {func(t *rollout.Transition) { t.Changes[0].Action = "delete" }, "not approved to delete"},
		"unguarded write":     {func(t *rollout.Transition) { t.Apply.Binding.Enforces = false }, "does not enforce"},
		"no expected state":   {func(t *rollout.Transition) { t.Changes[0].Expect = "" }, "may be replaced"},
		"observer that write": {func(t *rollout.Transition) { t.Changes[0].Read.Binding = t.Apply.Binding }, "cannot serve"},
		"probe that writes": {func(t *rollout.Transition) {
			t.Probes = []rollout.Probe{{Name: "save", Call: *t.Apply}}
		}, "cannot serve"},
		"restoration in disguise": {func(t *rollout.Transition) { t.Changes[0].Action = rollout.RestoreAction }, "only a transition"},
		"repeated resource":       {func(t *rollout.Transition) { t.Changes = append(t.Changes, t.Changes[0]) }, "appears twice"},
		"unknown predecessor":     {func(t *rollout.Transition) { t.After = []string{"canary"} }, "not in this release"},
		"ambiguous kind":          {func(t *rollout.Transition) { t.Changes[0].Kind = "a:b" }, "without colons"},
		"pattern":                 {func(t *rollout.Transition) { t.Changes[0].Read.Pattern = "v." }, "one group"},
		"deadline":                {func(t *rollout.Transition) { t.DeadlineSeconds = 0 }, "deadline"},
		"unguarded restoration":   {restored(func(b *rollout.Binding) { b.Enforces = false }), "does not enforce"},
		"hidden effect of a restoration": {restored(func(b *rollout.Binding) {
			b.Writes = append(b.Writes, rollout.Reach{Kind: "database", ID: "main", Action: rollout.RestoreAction})
		}), "which the plan leaves out"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			one := w.transition("deploy", service("api"))
			tc.change(&one)
			w.refuses(one, tc.why)
		})
	}
	w := newWorld(t)
	one := w.transition("deploy", service("api"))
	w.propose(one)
	w.propose(one)
	one.Reason = "another"
	w.refuses(one, "is frozen")
}

// A controller that dies anywhere finds out what happened, and never writes twice.
func TestLedgerRecoversWithoutASecondWrite(t *testing.T) {
	for _, at := range []string{"before the dispatch", "after the write", "before the receipt"} {
		t.Run(at, func(t *testing.T) {
			w := newWorld(t)
			w.propose(w.transition("push", change("git-ref", "main", "publish", "a", "b"),
				change("git-ref", "v1", "publish", "absent", "b")))
			w.crashes(at)
			w.advance()
			p := w.done("push")
			w.wrote("push")
			last := p.Attempts[len(p.Attempts)-1]
			if last.Outcome != rollout.Confirmed || len(p.Attempts) > 1 && p.Attempts[0].Outcome != rollout.NotApplied {
				t.Fatalf("attempts are %s", show(p.Attempts))
			}
		})
	}
}

// What is already there needs no permit and no command.
func TestLedgerConfirmsWhatIsAlreadyThere(t *testing.T) {
	w := newWorld(t)
	w.held["service:api"] = "v2"
	w.permit = func(rollout.Authority) (rollout.Permit, error) { return rollout.Permit{}, errors.New("nobody asked") }
	w.propose(w.transition("deploy", service("api")))
	w.advance()
	p := w.done("deploy")
	w.wrote()
	if r := p.Receipts[0]; r.Changed || r.Before != "v2" || w.questions != 0 {
		t.Fatalf("receipt is %s after %d questions", show(r), w.questions)
	}
}

// A lost reply is settled by the resource. An unchanged one proves nothing, and only what is safe is repeated.
func TestLedgerRefusesUnsafeRepetition(t *testing.T) {
	lost := func() int32 { return -1 }
	w := newWorld(t)
	w.apply["deploy"] = lost
	w.propose(w.transition("deploy", service("api")))
	w.advance()
	w.stopped("deploy", rollout.Unknown, "the reply was lost")
	other := w.transition("other", service("api"))
	other.Replaces = []string{"deploy"}
	w.refuses(other, "settle it first")
	if len(w.claims) != 1 {
		t.Fatal("the resource was given up while its write is unknown")
	}
	w.mustDecide("deploy", rollout.Decision{ID: "look"})
	w.advance()
	w.stopped("deploy", rollout.Unknown, "the reply was lost")
	w.wrote("deploy")

	// The effect can still arrive late, and is then recorded.
	w.held["service:api"] = "v2"
	w.mustDecide("deploy", rollout.Decision{ID: "look-again"})
	w.advance()
	if p := w.done("deploy"); !p.Receipts[0].Reconciled || !p.Receipts[0].Changed {
		t.Fatalf("receipt is %s", show(p.Receipts))
	}
	w.wrote("deploy")

	safe := newWorld(t)
	safe.apply["deploy"] = func() int32 { return 1 }
	again := safe.transition("deploy", service("api"))
	again.Apply.Binding.Repeatable = true
	safe.propose(again)
	safe.advance()
	safe.stopped("deploy", rollout.Failed, "exited with 1")
	safe.wrote("deploy")
	delete(safe.apply, "deploy")
	safe.mustDecide("deploy", rollout.Decision{ID: "again"})
	safe.advance()
	safe.done("deploy")
	safe.wrote("deploy", "deploy")
}

// One component of a trigger stays behind. The rest is kept, and only the component is corrected.
func TestLedgerCorrectsOneComponent(t *testing.T) {
	w := newWorld(t)
	migration := change("database", "main", "migrate", "7", "8")
	workflow := w.transition("workflow", service("api"), service("web"), migration)
	workflow.Apply.Binding.Synchronous = false
	w.apply["workflow"] = func() int32 {
		w.held["service:api"], w.held["database:main"] = "v2", "8"
		return 0
	}
	w.propose(workflow)
	w.advance()
	w.waits("workflow", "service:web")
	w.pass(11 * time.Minute)
	w.advance()
	p := w.stopped("workflow", rollout.Unknown, "service:web")
	if len(p.Receipts) != 2 {
		t.Fatalf("receipts are %s", show(p.Receipts))
	}
	w.mustDecide("workflow", rollout.Decision{ID: "ended", Settled: "observation-run-ended"})

	fix := w.transition("fix-web", service("web"))
	w.refuses(fix, "replace that transition")
	fix.Replaces = []string{"workflow"}
	w.propose(fix)
	l := w.advance()
	w.done("fix-web")
	w.wrote("workflow", "fix-web")
	if left := unconfirmed(l, workflow.Resources()); len(left) != 0 || l.Active() {
		t.Fatalf("still owed: %v", left)
	}
}

// A changed target is refused before the write. The refused intent stays, and only its replacement goes on.
func TestLedgerKeepsARefusedIntent(t *testing.T) {
	w := newWorld(t)
	first := w.transition("pin", change("git-ref", "config", "publish", "a", "b"))
	canary := w.transition("canary", service("one"))
	canary.After = []string{"pin"}
	w.propose(first)
	w.propose(canary)
	w.held["git-ref:config"] = "unrelated"
	w.advance()
	if p := w.stopped("pin", rollout.Failed, `holds "unrelated"`); !p.Stop.Changed {
		t.Fatal("the drift is not marked")
	}
	w.waits("canary", "until pin")
	w.mustDecide("pin", rollout.Decision{ID: "again"})
	w.advance()
	w.stopped("pin", rollout.Failed, `holds "unrelated"`)
	w.wrote()

	next := w.transition("pin-2", change("git-ref", "config", "publish", "unrelated", "c"))
	next.Replaces = []string{"pin"}
	w.propose(next)
	w.advance()
	w.done("canary")
	w.wrote("pin-2", "canary")
}

// A resource changes under one operation at a time, whichever Release it belongs to.
func TestLedgerSerializesAResource(t *testing.T) {
	w := newWorld(t)
	w.claims["service:api"] = "operation-of-another-release"
	w.propose(w.transition("deploy", service("web"), service("api")))
	w.advance()
	w.waits("deploy", "operation-of-another-release")
	w.wrote()
	if len(w.claims) != 1 {
		t.Fatalf("claims are %v, want all or nothing", w.claims)
	}
	clear(w.claims)
	w.advance()
	w.done("deploy")
}

// A canary that is stale, unhealthy or no longer what it was holds back what comes after it.
func TestLedgerPromotesOnlyOverAHealthyCanary(t *testing.T) {
	plan := func(w *world) {
		canary := w.transition("canary", service("one"), change("process", "one", "deploy", "p1", "p2"))
		canary.Probes, canary.RetrySeconds = []rollout.Probe{probe("remote")}, 0
		rest := w.transition("rest", service("two"))
		rest.After = []string{"canary"}
		w.propose(canary)
		w.propose(rest)
	}
	stale := newWorld(t)
	stale.apply["canary"] = func() int32 { stale.held["service:one"] = "v2"; return 0 }
	plan(stale)
	stale.advance()
	stale.stopped("canary", rollout.Failed, "process:one")
	stale.waits("rest", "until canary")
	stale.wrote("canary")

	held := newWorld(t)
	plan(held)
	held.permit = func(q rollout.Authority) (rollout.Permit, error) {
		if q.Transition.ID == "rest" {
			return rollout.Permit{}, &rollout.RefusalError{Reason: "held"}
		}
		return everything(q), nil
	}
	held.advance()
	held.done("canary")
	held.waits("rest", "held")
	held.permit, held.healthy["remote"] = nil, "broken"
	held.advance()
	held.stopped("rest", rollout.Failed, "canary is no longer healthy")
	held.healthy["remote"], held.held["process:one"] = "good", "p1"
	held.mustDecide("rest", rollout.Decision{ID: "again"})
	held.advance()
	held.stopped("rest", rollout.Failed, "canary no longer holds")
	held.wrote("canary")
}

// Undoing needs its own grants, replaces only what the Release left, and keeps the record of the failure.
func TestLedgerRestoresSeparately(t *testing.T) {
	w := newWorld(t)
	deploy := w.transition("deploy", service("api"))
	deploy.Probes, deploy.RetrySeconds = []rollout.Probe{probe("save")}, 0
	later := w.transition("later", service("web"))
	w.healthy["save"] = "broken"
	w.propose(deploy)
	w.advance()
	back := w.transition("back", change("service", "api", rollout.RestoreAction, "v2", "v1"))
	back.Restores = "deploy"
	publishing := func(q rollout.Authority) (rollout.Permit, error) {
		if q.Restoring {
			return rollout.Permit{Approvals: []string{"deploy service:api"}}, nil
		}
		return everything(q), nil
	}
	w.permit = publishing
	third := w.transition("third", change("service", "api", rollout.RestoreAction, "v2", "v3"))
	third.Restores = "deploy"
	w.refuses(third, `may put back only what deploy replaced at service:api, "v1"`)
	w.propose(back)
	w.propose(later)
	w.advance()
	w.waits("back", "nobody has permitted to restore service:api")
	w.done("later")
	w.permit = nil
	l := w.advance()
	w.done("back")
	w.wrote("deploy", "later", "back")
	w.stopped("deploy", rollout.Failed, "probe save")
	if left := unconfirmed(l, deploy.Resources()); len(left) != 1 {
		t.Fatalf("what was taken back still counts as published: %s", show(l))
	}
	wrong := w.transition("wrong", change("service", "web", rollout.RestoreAction, "v1", "v0"))
	wrong.Restores = "deploy"
	w.refuses(wrong, "no confirmed change")
}

// Whatever ends first is the limit of a start, and there always is one.
func TestLedgerBoundsEveryStart(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		permitted, expires, start, want time.Duration
	}{
		"by default":       {want: time.Minute},
		"as planned":       {start: 5 * time.Minute, want: 5 * time.Minute},
		"by the permit":    {permitted: 20 * time.Second, expires: 30 * time.Second, want: 20 * time.Second},
		"by the operation": {permitted: time.Hour, expires: 30 * time.Second, start: time.Hour, want: 30 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.permit = func(q rollout.Authority) (rollout.Permit, error) {
				given := everything(q)
				if tc.permitted > 0 {
					given.Expires = now.Add(tc.permitted)
				}
				return given, nil
			}
			one := w.transition("deploy", service("api"))
			one.StartSeconds = int64(tc.start / time.Second)
			if tc.expires > 0 {
				one.Expires = now.Add(tc.expires)
			}
			w.propose(one)
			w.advance()
			w.done("deploy")
			if got := w.starts[0].By.Sub(now); got != tc.want {
				t.Fatalf("the start is bounded by %s, want %s", got, tc.want)
			}
		})
	}
	// The operation ends between the two permits, after its intent was saved.
	w := newWorld(t)
	w.permit = func(q rollout.Authority) (rollout.Permit, error) {
		if w.questions > 1 {
			w.pass(time.Hour)
		}
		return everything(q), nil
	}
	one := w.transition("deploy", service("api"))
	one.Expires = now.Add(time.Minute)
	w.propose(one)
	w.advance()
	w.wrote()
	if p := w.stopped(
		"deploy",
		rollout.Failed,
		"expired",
	); p.Attempts[0].Outcome != rollout.NotApplied ||
		len(w.claims) > 0 {
		t.Fatalf("left behind %s, claims %v", show(p), w.claims)
	}
}

// A return to what was replaced is a restoration, whatever the plan calls it.
func TestLedgerDoesNotPutBackUnderAnotherAction(t *testing.T) {
	w := newWorld(t)
	w.propose(w.transition("deploy", service("api")))
	w.advance()
	w.done("deploy")
	w.refuses(w.transition("again", change("service", "api", "deploy", "v2", "v1")), "would put back")

	// The pin has moved on. A restoration may replace only what the first one left, and a new forward commit is an
	// operation of its own, which the first grant does not cover.
	w.propose(w.transition("pin", change("git-ref", "fleet", "publish", "a", "b")))
	w.advance()
	w.done("pin")
	w.held["git-ref:fleet"] = "theirs"
	back := w.transition("back", change("git-ref", "fleet", rollout.RestoreAction, "theirs", "a"))
	back.Restores = "pin"
	w.refuses(back, "only what pin left")
	w.permit = func(q rollout.Authority) (rollout.Permit, error) {
		if q.Changes[0].Action != "publish" {
			return rollout.Permit{}, &rollout.RefusalError{Reason: "no permit to reverse"}
		}
		return everything(q), nil
	}
	w.propose(w.transition("forward", change("git-ref", "fleet", "reverse", "theirs", "c")))
	w.advance()
	w.waits("forward", "no permit to reverse")
	w.permit = nil
	w.advance()
	if p := w.done("forward"); p.Receipts[0].Before != "theirs" || p.Receipts[0].Identity != "c" {
		t.Fatalf("the receipt is %s", show(p.Receipts))
	}
	w.wrote("deploy", "pin", "forward")
}

// The host of a controller switch keeps what it did while nobody could ask it.
func TestLedgerRecordsWhatTheHostDidAlone(t *testing.T) {
	recovering := func(w *world) rollout.Transition {
		one := w.transition("switch", service("controller"))
		restore := rollout.Binding{
			ID: "switch-back", Command: []string{"back"}, Enforces: true, Writes: []rollout.Reach{
				{Kind: "service", ID: "controller", Action: rollout.RestoreAction},
			},
		}
		compatible := probe("storage")
		one.Probes = []rollout.Probe{probe("sessions")}
		one.Recovery = &rollout.Recovery{
			WithinSeconds: 300,
			Health:        probe("answers"),
			Restore:       &rollout.Call{Binding: restore},
			Compatible:    &compatible,
		}
		return one
	}
	w := newWorld(t)
	w.permit = func(q rollout.Authority) (rollout.Permit, error) {
		given := everything(q)
		given.Expires = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		return given, nil
	}
	w.propose(recovering(w))
	w.crashes("before the receipt")
	if s := w.starts[0]; !s.Restore || s.RecoverAt.Sub(w.clock.Now()) != 5*time.Minute || s.RestoreUntil.Hour() != 10 {
		t.Fatalf("the host was given %s", show(s))
	}
	w.held["service:controller"] = "v1"
	w.recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
	w.advance()
	w.stopped("switch", rollout.Failed, "restored")
	w.wrote("switch")
	if l := w.ledger(); len(l.Receipts()) != 0 || len(w.claims) != 0 {
		t.Fatalf("receipts %s, claims %v", show(l.Receipts()), w.claims)
	}

	alone := newWorld(t)
	alone.permit = func(q rollout.Authority) (rollout.Permit, error) {
		if q.Restoring {
			return rollout.Permit{}, &rollout.RefusalError{Reason: "no permit to restore"}
		}
		return everything(q), nil
	}
	alone.propose(recovering(alone))
	alone.crashes("before the receipt")
	if s := alone.starts[0]; s.Restore || !strings.Contains(s.Unattended, "no permit to restore") {
		t.Fatalf("the host was given %s", show(s))
	}
	alone.recovered = &rollout.Recovered{Outcome: rollout.Unknown, Detail: "somebody has to intervene"}
	alone.advance()
	alone.stopped("switch", rollout.Unknown, "somebody has to intervene")
	alone.wrote("switch")

	// Looking again is an answer to that, and what is there then counts.
	alone.held["service:controller"] = "v1"
	alone.mustDecide("switch", rollout.Decision{ID: "early"})
	alone.advance()
	alone.stopped("switch", rollout.Failed, `service:controller is "v1"`)
	alone.held["service:controller"] = "v2"
	alone.healthy["sessions"] = "broken"
	alone.mustDecide("switch", rollout.Decision{ID: "again"})
	alone.advance()
	alone.waits("switch", "probe sessions")
	alone.healthy["sessions"] = "good"
	alone.pass(time.Minute)
	alone.advance()
	alone.done("switch")
	alone.wrote("switch")
	if len(alone.claims) != 0 {
		t.Fatalf("claims %v", alone.claims)
	}
}

// Without a command, a transition establishes only what is there. An installed file does not make a process serve it.
func TestLedgerTellsInstalledFromServed(t *testing.T) {
	w := newWorld(t)
	w.held["file:bin"], w.held["process:bin"] = "v2", "v1"
	observe := func(id, kind string) rollout.Transition {
		return rollout.Transition{
			ID: id, Reason: "the request", Subject: "revision", DeadlineSeconds: 60,
			Changes: []rollout.Change{change(kind, "bin", "observe", "", "v2")},
		}
	}
	w.propose(observe("installed", "file"))
	w.propose(observe("served", "process"))
	l := w.advance()
	w.done("installed")
	w.stopped("served", rollout.Failed, `process:bin is "v1"`)
	owed := unconfirmed(l, []rollout.Resource{{Kind: "file", ID: "bin"}, {Kind: "process", ID: "bin"}})
	if len(owed) != 1 || owed[0].Kind != "process" {
		t.Fatalf("owed: %v", owed)
	}
}

// Whatever cannot be read is unknown. It neither starts a write nor confirms one.
func TestLedgerNeverGuesses(t *testing.T) {
	w := newWorld(t)
	w.unread["service:api"] = true
	w.propose(w.transition("deploy", service("api")))
	w.advance()
	w.waits("deploy", "no route")
	w.wrote()
	w.unread["service:api"] = false
	w.pass(time.Minute)
	w.apply["deploy"] = func() int32 { w.held["service:api"], w.unread["service:api"] = "v2", true; return 0 }
	w.advance()
	w.waits("deploy", "no route")
	w.pass(11 * time.Minute)
	w.advance()
	w.stopped("deploy", rollout.Unknown, "no proof")

	// A command whose effect shows at once is not given up for one observation that failed.
	once := newWorld(t)
	blind := once.transition("deploy", service("api"))
	blind.RetrySeconds = 0
	once.apply["deploy"] = func() int32 { once.held["service:api"], once.unread["service:api"] = "v2", true; return 0 }
	once.propose(blind)
	once.advance()
	once.waits("deploy", "no route")
	once.unread["service:api"] = false
	once.pass(time.Minute)
	once.advance()
	once.done("deploy")
	once.wrote("deploy")

	third := newWorld(t)
	third.apply["deploy"] = func() int32 { third.held["service:api"] = "v9"; return 0 }
	third.propose(third.transition("deploy", service("api")))
	third.advance()
	third.stopped("deploy", rollout.Failed, `holds "v9"`)
}

// The resources stay taken while the host of a command could still act on them. A Release that may not go on establishes
// the health it is waiting for, and gives them back.
func TestLedgerReadBackEndsTheWatch(t *testing.T) {
	w := newWorld(t)
	one := w.transition("switch", service("controller"))
	one.Probes = []rollout.Probe{probe("sessions")}
	one.Recovery = &rollout.Recovery{WithinSeconds: 3600, Health: probe("answers")}
	w.healthy["sessions"] = "broken"
	w.propose(one)
	w.propose(w.transition("next", service("web")))
	l := w.advance()
	w.waits("switch", "probe sessions")
	if len(l.Receipts()) != 2 || len(w.claims) != 1 {
		t.Fatalf("receipts %s, claims %v", show(l.Receipts()), w.claims)
	}
	w.healthy["sessions"] = "good"
	w.pass(time.Minute)
	if !l.Uncertain() {
		t.Fatal("nobody looks again")
	}
	l, err := w.dispatcher().ReadBack(t.Context(), l)
	if err != nil || l.Uncertain() || len(w.claims) != 0 {
		t.Fatalf("ReadBack = %v, uncertain %v, claims %v", err, l.Uncertain(), w.claims)
	}
	w.done("switch")
	w.wrote("switch", "next")
}

func TestLedgerReadBackWritesNothing(t *testing.T) {
	w := newWorld(t)
	w.propose(w.transition("push", service("api")))
	next := w.transition("next", service("web"))
	w.propose(next)
	w.crashes("after the write")
	l, err := w.dispatcher().ReadBack(t.Context(), w.ledger())
	if err != nil || l.Uncertain() || len(l.Receipts()) != 1 {
		t.Fatalf("ReadBack = %v, %s", err, show(l))
	}
	w.wrote("push")
	if !l.Active() {
		t.Fatal("the next transition is no longer owed")
	}
}

// What a later stage builds on is examined again after any wait, and whatever took its place too.
func TestLedgerPromotesOnlyOnFreshEvidence(t *testing.T) {
	t.Run("the next host was away", func(t *testing.T) {
		w := newWorld(t)
		canary := w.transition("canary", service("one"))
		canary.Probes, canary.RetrySeconds = []rollout.Probe{probe("remote")}, 0
		rest := w.transition("rest", service("two"))
		rest.After = []string{"canary"}
		w.propose(canary)
		w.propose(rest)
		w.unread["service:two"] = true
		w.advance()
		w.done("canary")
		w.waits("rest", "no route")
		w.unread["service:two"], w.healthy["remote"] = false, "broken"
		w.pass(time.Hour)
		w.advance()
		w.stopped("rest", rollout.Failed, "canary is no longer healthy")
		w.wrote("canary")
	})
	for name, breaks := range map[string]func(w *world) string{
		"its replacement drifted": func(w *world) string {
			w.held["service:one"] = "v1"
			return "canary-2 no longer holds"
		},
		"its replacement is unhealthy": func(w *world) string {
			w.healthy["remote"] = "broken"
			return "canary-2 is no longer healthy"
		},
		"what it kept drifted": func(w *world) string {
			w.held["process:one"] = "p1"
			return "canary no longer holds"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			canary := w.transition("canary", service("one"), change("process", "one", "deploy", "p1", "p2"))
			canary.RetrySeconds = 0
			w.apply["canary"] = func() int32 { w.held["process:one"] = "p2"; return 0 }
			rest := w.transition("rest", service("two"))
			rest.After = []string{"canary"}
			w.propose(canary)
			w.propose(rest)
			w.advance()
			w.stopped("canary", rollout.Failed, "service:one")
			again := w.transition("canary-2", service("one"))
			again.Replaces, again.Probes, again.RetrySeconds = []string{"canary"}, []rollout.Probe{probe("remote")}, 0
			w.propose(again)
			w.unread["service:two"] = true
			w.advance()
			w.done("canary-2")
			w.waits("rest", "no route")
			w.unread["service:two"] = false
			why := breaks(w)
			w.pass(time.Hour)
			w.advance()
			w.stopped("rest", rollout.Failed, why)
			w.wrote("canary", "canary-2")
		})
	}
}

// watchedSwitch is a command whose host judges it when the controller does not come back.
func (w *world) watchedSwitch() rollout.Transition {
	one := w.transition("switch", service("controller"))
	one.Probes = []rollout.Probe{probe("sessions")}
	one.Recovery = &rollout.Recovery{WithinSeconds: 300, Health: probe("answers")}
	return one
}

// A host that found no evidence and changed nothing leaves a write that is there. It keeps its receipt, and somebody
// who looked can have its health examined again.
func TestLedgerKeepsTheReceiptOfAnUnjudgedHost(t *testing.T) {
	w := newWorld(t)
	w.propose(w.watchedSwitch())
	w.crashes("before the receipt")
	w.recovered = &rollout.Recovered{Outcome: rollout.Unknown, Detail: "somebody has to intervene"}
	w.advance()
	p := w.stopped("switch", rollout.Unknown, "somebody has to intervene")
	if len(p.Receipts) != 1 || !p.Receipts[0].Changed || !slices.Equal(p.Choices(), []string{"verify"}) ||
		len(w.claims) != 0 {
		t.Fatalf("the write is not on record: %s, claims %v", show(p), w.claims)
	}
	// Putting the earlier state back stays a restoration, with a permission of its own.
	back := w.transition("back", change("service", "controller", "deploy", "v2", "v1"))
	w.refuses(back, "so it must restore that transition")
	back.Replaces = []string{"switch"}
	w.refuses(back, "there is nothing to replace")
	w.healthy["sessions"] = "broken"
	w.mustDecide("switch", rollout.Decision{ID: "early", Verify: true})
	w.advance()
	w.pass(11 * time.Minute)
	w.advance()
	if p = w.stopped("switch", rollout.Unknown, ""); p.Health() == rollout.Healthy {
		t.Fatal("a failed probe was overlooked")
	}
	w.healthy["sessions"] = "good"
	w.mustDecide("switch", rollout.Decision{ID: "repaired", Verify: true})
	w.advance()
	w.done("switch")
	w.wrote("switch")
}

// A host that puts the earlier state back after the receipt was written leaves nothing published, and what a later
// operation does to the same resources replaces the verdict about them.
func TestLedgerForgetsWhatIsNoLongerThere(t *testing.T) {
	t.Run("the host took it back", func(t *testing.T) {
		w := newWorld(t)
		w.healthy["sessions"] = "broken"
		w.propose(w.watchedSwitch())
		w.advance()
		if p := w.waits("switch", "probe sessions"); len(p.Receipts) != 1 {
			t.Fatalf("the write is not on record: %s", show(p))
		}
		w.held["service:controller"] = "v1"
		w.recovered = &rollout.Recovered{Outcome: rollout.NotApplied, Detail: "restored"}
		w.pass(6 * time.Minute)
		l := w.advance()
		w.stopped("switch", rollout.Failed, "restored")
		wanted := []rollout.Resource{{Kind: "service", ID: "controller"}}
		if left := unconfirmed(l, wanted); len(left) != 1 {
			t.Fatalf("what the host took back counts as published: %s", show(l))
		}
	})
	t.Run("a later operation corrected it", func(t *testing.T) {
		w := newWorld(t)
		w.healthy["save"] = "broken"
		first := w.transition("first", service("api"))
		first.Probes, first.RetrySeconds = []rollout.Probe{probe("save")}, 0
		w.propose(first)
		w.advance()
		w.stopped("first", rollout.Failed, "probe save")
		w.healthy["save"] = "good"
		next := w.transition("next", change("service", "api", "deploy", "v2", "v3"))
		next.Probes = []rollout.Probe{probe("save")}
		w.propose(next)
		l := w.advance()
		w.done("next")
		if l.Health() != rollout.Healthy || !l.Corrected(l.Find("first")) || l.Corrected(l.Find("next")) {
			t.Fatalf("the corrected operation still decides the health: %s", show(l))
		}
	})
}

// A command has ended and its effect is awaited. What replaces it gets the resources that it held.
func TestLedgerReplacementGetsTheClaims(t *testing.T) {
	w := newWorld(t)
	first := w.transition("first", service("api"), service("web"))
	w.apply["first"] = func() int32 { w.held["service:web"] = "v2"; return 0 }
	w.propose(first)
	w.advance()
	w.waits("first", "waits for service:api")
	next := w.transition("second", service("api"))
	next.Replaces = []string{"first"}
	w.propose(next)
	if len(w.claims) != 0 {
		t.Fatalf("a replaced operation still holds %v", w.claims)
	}
	w.advance()
	w.done("second")
	w.wrote("first", "second")
}

// A reversal that touches nothing of what it names would end its incident without having done anything.
func TestLedgerRefusesAnEmptyReversal(t *testing.T) {
	w := newWorld(t)
	w.propose(w.transition("deploy", service("api")))
	w.advance()
	w.done("deploy")
	beside := change("service", "web", "undo", "v1", "v2")
	beside.Indirect = true
	empty := w.transition("undo", beside)
	empty.Reverses = "deploy"
	w.refuses(empty, "it reverses nothing")
}
