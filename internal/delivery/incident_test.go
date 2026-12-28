package delivery

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/push"
)

const phone = "https://push.example/phone"

// receiver is the owner's real alert inbox over the yard's store, with a
// disposable phone and web page.
type receiver struct {
	*alertinbox.Inbox

	y     *yard
	relay *alertinboxtest.Relay
	queue *clientinboxtest.Queue
	// registry says which devices are in the foreground. A push that waits for one is held until it leaves.
	registry *clientinboxtest.Registry
}

// alerted gives the controller an inbox.
func (y *yard) alerted() *receiver {
	y.t.Helper()
	const login = "owner@example.com"
	registry, users := clientinboxtest.NewRegistry(), &clientinboxtest.Users{}
	r := &receiver{y: y, relay: alertinboxtest.NewRelay(), queue: clientinboxtest.NewQueue(), registry: registry}
	users.SetUsers([]string{login})
	registry.SetDevice(&orreryv1.Device{Id: "phone", User: login, Push: phone})
	registry.SetDevice(&orreryv1.Device{Id: "web", User: login})
	r.relay.SetSubscriptions([]push.Subscription{{Endpoint: phone}})
	r.Inbox = alertinbox.New(alertinbox.Config{
		Host: "local", Registry: registry, Queue: r.queue, Users: users, Store: y.db, Relay: r.relay,
		Now:    time.Now,
		After:  func(time.Duration, func()) func() bool { return func() bool { return true } },
		Logger: slog.New(slog.DiscardHandler),
	})
	y.Alerts = r
	return r
}

// open lists the alerts that a device shows.
func (r *receiver) open() []*orreryv1.Alert {
	r.y.t.Helper()
	out, err := r.List(r.y.t.Context(), clientinbox.Caller{}, nil)
	if err != nil {
		r.y.t.Fatal(err)
	}
	return out.Alerts
}

// one returns the only open alert that is not quiet.
func (r *receiver) one() *orreryv1.Alert {
	r.y.t.Helper()
	loud := slices.DeleteFunc(r.open(), (*orreryv1.Alert).GetQuiet)
	if len(loud) != 1 {
		r.y.t.Fatalf("want one open alert, got %v", loud)
	}
	return loud[0]
}

// pages counts the pushes that made the phone ring.
func (r *receiver) pages() int {
	r.Wait()
	n := 0
	for _, p := range r.relay.Publishes() {
		if !p.Notification.Silent {
			n++
		}
	}
	return n
}

func (r *receiver) wantPages(want int) {
	r.y.t.Helper()
	if got := r.pages(); got != want {
		r.y.t.Fatalf("the phone rang %d times, want %d: %v", got, want, r.relay.Publishes())
	}
}

// restart replaces the controller, as after a crash.
func (y *yard) restart(alerts Alerts) {
	next := New(y.db, nil, y.dir, "local", y.log, nil)
	next.now, next.Alerts = y.Controller.now, alerts
	y.Controller = next
}

func (y *yard) incident(id string) *v1.ReleaseIncident {
	y.t.Helper()
	all := y.state(id).Incidents
	if len(all) != 1 {
		y.t.Fatalf("%s: want one incident, got %v", id, all)
	}
	return all[0]
}

func (y *yard) directors(id string) int {
	n := 0
	s := y.state(id)
	for _, i := range s.Notices {
		if i.Recipient == s.DirectorSession {
			n++
		}
	}
	return n
}

// fails makes the health check of app fail until the returned file exists.
// What the check prints must not reach a device.
func (y *yard) fails() string {
	ready := y.target("ready-app")
	y.part("app", "verify")["checks"] = []any{map[string]any{
		"name": "smoke", "argv": []string{"/bin/sh", "-c", `[ -e "$0" ] || { echo private output; exit 1; }`, ready},
	}}
	return ready
}

// broken stops a rollout of two stages at the first one.
func (y *yard) broken() (ready string) {
	y.t.Helper()
	y.staged("app", "rest")
	y.install("app", oldList)
	y.install("rest", oldList)
	ready = y.fails()
	y.singleton(shippedList, "app", "rest")
	y.publish("list")
	y.settle()
	return ready
}

func (y *yard) answers(op string, a *v1.IncidentAction) error {
	y.t.Helper()
	m := &v1.ControlRequest{DesignId: a.Design, OperationId: op}
	switch c := a.Control.(type) {
	case *v1.IncidentAction_Rollout:
		m.Action = &v1.ControlRequest_Rollout{Rollout: c.Rollout}
	case *v1.IncidentAction_Grant:
		m.Action = &v1.ControlRequest_Grant{Grant: c.Grant}
	case *v1.IncidentAction_Shipping:
		m.Action = &v1.ControlRequest_Shipping{Shipping: c.Shipping}
	default:
		y.t.Fatalf("no control for %v", a)
	}
	return y.control(m)
}

func action(t *testing.T, i *v1.ReleaseIncident, name string) *v1.IncidentAction {
	t.Helper()
	n := slices.IndexFunc(i.Actions, func(a *v1.IncidentAction) bool { return a.Name == name })
	if n < 0 {
		t.Fatalf("no choice %q in %v", name, i.Actions)
	}
	return i.Actions[n]
}

// A stop of a shared Release reaches the owner once, whatever repeats it, and
// both Directors before anything is Released.
func TestSharedStopAlertsOnce(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.install("app", oldList)
	y.staged("app", "rest")
	y.fails()
	id := y.pair("app", "rest")
	y.accept(id)
	y.settle()
	y.publish(id)
	// The Shipper still runs when the health check has failed.
	y.edit(id, func(s *state) { s.invocation(s.release(id + "-1").Execution).State = running })
	y.settle()
	a := in.one()
	in.wantPages(1)
	if !strings.Contains(a.Body, "list, notes") && !strings.Contains(a.Body, "notes, list") ||
		!strings.Contains(a.Body, "Untouched: "+y.target("rest")) || strings.Contains(a.Body, "private output") {
		t.Fatalf("the alert misses its Designs or facts, or shows output: %s", a.Body)
	}
	host := y.incident(id)
	for _, design := range []string{"list", "notes"} {
		if linked := y.incident(design); linked.Id != host.Id || linked.Alert != a.Id || y.directors(design) != 0 {
			t.Fatalf("%s: want the shared incident and no wake while the Shipper works: %v", design, linked)
		}
	}
	y.edit(id, func(s *state) { s.invocation(s.release(id + "-1").Execution).State = ended })
	y.settle()
	y.restart(in)
	for _, design := range []string{"list", "notes"} {
		// A Director that ended is not started again for the same stop.
		y.edit(design, func(s *state) { s.Invocations[len(s.Invocations)-1].State = ended })
	}
	y.edit(id, func(s *state) { s.notify(owner, id, "something else") })
	y.settle()
	for _, design := range []string{"list", "notes"} {
		if n := y.directors(design); n != 1 {
			t.Fatalf("%s: %d Directors for one stop", design, n)
		}
	}
	in.wantPages(1)
	if in.one().Id != a.Id || len(in.relay.Publishes()) != 1 {
		t.Fatal("a repeated look raised another alert")
	}
	if view := y.view("list").Batches[0]; len(view.Incidents) != 1 || view.Incidents[0].Id != host.Id {
		t.Fatalf("the queue does not show the incident: %v", view.Incidents)
	}
}

// The members learn of the recovery before their combination closes, also when
// the stopped version was still exposed at the last look.
func TestSharedRecoveryReachesEveryMember(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.staged("app", "rest")
	y.destination("app")["exposes"] = []any{map[string]string{"resource": y.target("rest"), "how": "a switch"}}
	ready := y.fails()
	id := y.pair("app", "rest")
	y.accept(id)
	y.settle()
	y.publish(id)
	y.settle()
	if i := y.incident("notes"); len(i.Exposures) != 1 {
		t.Fatalf("want a linked warning: %v", i)
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := y.answers("again", action(t, y.incident(id), "retry verification")); err != nil {
		t.Fatal(err)
	}
	// The queue finishes the batch before the record itself looks again.
	for range 3 {
		y.pass(laneID(y.repo))
	}
	y.settle()
	for _, design := range []string{id, "list", "notes"} {
		if i := y.incident(design); !i.Recovered || len(i.Exposures) != 0 {
			t.Errorf("%s still shows the stop: %v", design, i)
		}
	}
	in.wantPages(1)
}

// Dissolving a combination that wrote nothing ends what it waited for, on
// every member too.
func TestDissolvedBatchEndsItsIncident(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.destination("app")["approvals"] = []string{"grant", "announcement"}
	id := y.pair()
	y.accept(id)
	y.settle()
	if s := y.state(id); len(s.Releases) == 1 && s.Releases[0].Execution != "" {
		if _, err := y.act(id, shipper, &v1.ActRequest{
			OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target("app")},
		}); err != nil {
			t.Fatal(err)
		}
		y.settle()
	}
	waits := y.incident("notes")
	if waits.Condition != incidentAuthority || len(waits.Actions) != 2 || in.one().Id != waits.Alert {
		t.Fatalf("want one missing approval with a choice for each Design: %v", waits)
	}
	in.wantPages(1)
	y.tell("list", "apart", &v1.ShippingInstruction{Text: "Ship them one by one", Dissolve: id})
	for range 3 {
		y.pass(laneID(y.repo))
	}
	y.settle()
	for _, design := range []string{id, "list", "notes"} {
		if i := y.state(design).Incidents[0]; i.Resolved == 0 {
			t.Errorf("%s still waits: %v", design, i)
		}
	}
	for _, a := range in.open() {
		if a.Id == waits.Alert {
			t.Errorf("the alert of a dissolved batch stays: %v", a)
		}
	}
}

// deaf fails to raise until it hears, as a controller that crashes does.
type deaf struct {
	*receiver

	after bool
	hears bool
}

func (d *deaf) Raise(ctx context.Context, a alertinbox.Alert, settled func()) error {
	if d.hears {
		return d.receiver.Raise(ctx, a, settled)
	}
	if d.after {
		if err := d.receiver.Raise(ctx, a, settled); err != nil {
			return err
		}
	}
	return os.ErrDeadlineExceeded
}

// A crash before or after the inbox took the alert leaves exactly one.
func TestCrashAroundTheAlert(t *testing.T) {
	t.Parallel()
	for name, after := range map[string]bool{"before the inbox": false, "after the inbox": true} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			in := y.alerted()
			y.staged("app", "rest")
			y.fails()
			y.singleton(shippedList, "app", "rest")
			lost := &deaf{receiver: in, after: after}
			y.Alerts = lost
			y.publish("list")
			s := y.state("list")
			if err := y.shipments(t.Context(), s); err == nil {
				t.Fatal("the lost alert went unnoticed")
			}
			if i := y.incident("list"); i.Alerted != 0 {
				t.Fatalf("an unconfirmed alert counts as raised: %v", i)
			}
			y.restart(in)
			y.settle()
			in.wantPages(1)
			if i := y.incident("list"); in.one().Id != i.Alert || i.Alerted == 0 {
				t.Fatalf("want the one alert of %v", i)
			}
		})
	}
}

// While a screen is open, the inbox holds the push to the phone in its memory.
// Orrery stops meanwhile, and the phone still rings, once.
func TestRestartKeepsAHeldPage(t *testing.T) {
	stops := func(t *testing.T) (*yard, *receiver) {
		t.Helper()
		y := newYard(t)
		in := y.alerted()
		if err := in.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(in.Close)
		in.registry.SetForeground("web", true)
		y.staged("app", "rest")
		y.fails()
		y.singleton(shippedList, "app", "rest")
		y.publish("list")
		y.settle()
		if i := y.incident("list"); in.pages() != 0 || i.Alerted != 0 || in.one().Id != i.Alert {
			t.Fatalf("the page is not held: %v", i)
		}
		return y, in
	}
	t.Run("restarted", func(t *testing.T) {
		y, before := stops(t)
		before.Close()
		after := y.alerted()
		y.restart(after)
		y.settle()
		after.wantPages(1)
		if y.incident("list").Alerted == 0 {
			t.Fatal("the alert is raised forever")
		}
	})
	t.Run("the screen is closed", func(t *testing.T) {
		y, in := stops(t)
		in.registry.SetForeground("web", false)
		y.settle()
		in.wantPages(1)
		if y.incident("list").Alerted == 0 {
			t.Fatal("the alert is raised forever")
		}
	})
}

// lose raises the first alert of list through an inbox whose answer never arrives.
func (y *yard) lose(alerts Alerts) {
	y.t.Helper()
	y.restart(alerts)
	if err := y.shipments(y.t.Context(), y.state("list")); err == nil {
		y.t.Fatal("the lost alert went unnoticed")
	}
}

// A Release can recover after a crash and before the raise is repeated. The
// inbox then decides what is left: an alert that it took is cleared on the
// devices and replaced quietly, and one that it never took stays unsaid. The
// next occurrence still rings.
func TestRecoveryBeforeTheRetry(t *testing.T) {
	t.Parallel()
	for name, after := range map[string]bool{"before the inbox": false, "after the inbox": true} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			in := y.alerted()
			y.staged("app", "rest")
			ready := y.fails()
			y.part("rest", "verify")["checks"] = []any{map[string]any{
				"name": "smoke", "argv": []string{"/bin/sh", "-c", "exit 1"},
			}}
			y.singleton(shippedList, "app", "rest")
			y.tell("list", "later", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
			y.publish("list")
			y.lose(&deaf{receiver: in, after: after})
			alert, rang := y.incident("list").Alert, 0
			if after {
				rang = 1
				if err := in.AckAlerts(t.Context(), clientinbox.Caller{Device: "phone"}, []*orreryv1.AlertAck{{
					AlertId: alert, State: orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED,
				}}); err != nil {
					t.Fatal(err)
				}
			}
			in.wantPages(rang)

			// The canary recovers and the next stage stops while the inbox is out of reach.
			y.restart(nil)
			if err := os.WriteFile(ready, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := y.answers("again", action(t, y.incident("list"), "retry verification")); err != nil {
				t.Fatal(err)
			}
			y.settle()
			y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", Withdraw: "later"})
			y.settle()
			all := y.state("list").Incidents
			if len(all) != 2 || !all[0].Recovered || all[0].Alerted != 0 || all[0].Settled != 0 ||
				all[1].Resolved != 0 {
				t.Fatalf("want an unconfirmed recovery and a new stop: %v", all)
			}

			// The first pass that reaches the inbox is lost as well.
			y.lose(&deaf{receiver: in, after: after})
			for range 2 {
				y.restart(in)
				y.settle()
			}
			in.wantPages(rang + 1)
			if a := in.one(); a.Id != all[1].Alert {
				t.Errorf("want the later stop as the only alert, got %v", a)
			}
			quiet := slices.DeleteFunc(in.open(), func(a *orreryv1.Alert) bool { return !a.Quiet })
			if len(quiet) != rang || after && !strings.Contains(quiet[0].Title, "recovered") {
				t.Errorf("want %d quiet recoveries, got %v", rang, quiet)
			}
			if clears := in.relay.Clears(); len(clears) != rang || after && clears[0].Clear.ID != alert {
				t.Errorf("want %d clears of the phone's notification, got %v", rang, clears)
			}
			cleared := 0
			for _, q := range in.queue.Items() {
				switch {
				case q.Item.Item != alert:
				case q.Item.Kind == clientinbox.ItemCleared && q.Item.Device == "phone":
					cleared++
				case q.Item.Device == "web" && !q.Settled:
					t.Errorf("the web page still gets the old alert: %v", q)
				}
			}
			if cleared != rang {
				t.Errorf("the phone was told %d times that the alert is over, want %d", cleared, rang)
			}
		})
	}
}

// An answer that arrives before the raise is repeated clears the alert too.
// Nothing recovered, so nothing replaces it.
func TestAnswerBeforeTheRetry(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		d.Agreements[0].Destinations = nil
		d.Changes[0].Commission.Target = released
	})
	y.lose(&deaf{receiver: in, after: true})
	if a := in.one(); a.Id != y.incident("list").Alert {
		t.Fatalf("the inbox did not take the alert: %v", a)
	}
	if err := y.grant("yes", false, "app"); err != nil {
		t.Fatal(err)
	}
	y.restart(in)
	y.settle()
	if i := y.incident("list"); i.Resolved == 0 || i.Settled == 0 || len(in.open()) != 0 {
		t.Fatalf("the grant leaves a stale alert: %v %v", i, in.open())
	}
	in.wantPages(1)
}

// A decision taken on a stale device changes nothing, and each new failure
// after a decision is a new occurrence.
func TestStaleAnswerIsRefused(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	ready := y.broken()
	first := y.incident("list")
	again := action(t, first, "retry verification")
	if err := y.answers("one", again); err != nil {
		t.Fatal(err)
	}
	y.settle()
	all := y.state("list").Incidents
	if len(all) != 2 || all[0].Resolved == 0 || all[1].Resolved != 0 || all[0].Id == all[1].Id {
		t.Fatalf("want a new occurrence after the decision: %v", all)
	}
	in.wantPages(2)
	if a := in.one(); a.Id != all[1].Alert {
		t.Fatalf("the earlier alert is still open: %v", a)
	}
	writes := len(y.released("list").Attempts)
	refusedWith(t, y.answers("two", again), "over")
	refusedWith(t, y.answers("three", action(t, first, "restore")), "over")
	_, err := y.act("list", shipper, &v1.ActRequest{OperationId: "four", Action: &v1.ActRequest_Rollout{
		Rollout: &v1.RolloutDecision{Reason: "again", Incident: first.Id},
	}})
	refusedWith(t, err, "over")
	if s := y.state("list"); len(s.release("list-candidate").Attempts) != writes || len(s.Incidents) != 2 {
		t.Fatal("a stale answer did something")
	}
	if err = os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = y.answers("five", action(t, all[1], "retry verification")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	last := y.state("list").Incidents[1]
	if !last.Recovered || last.Settled == 0 || len(last.Actions) != 0 {
		t.Fatalf("the recovery is not recorded: %v", last)
	}
	in.wantPages(2)
	if open := in.open(); len(open) != 1 || !open[0].Quiet || !strings.Contains(open[0].Body, "verified healthy") {
		t.Fatalf("want one quiet recovery: %v", open)
	}
	y.holds("rest", shippedList)
}

// A shared pin keeps offering the stopped version to the controller. The
// warning stays until the pin itself was reversed with its own approval.
func TestPublishedPinKeepsItsWarning(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.staged("pin", "app", "main")
	for _, target := range []string{"pin", "app", "main"} {
		y.install(target, oldList)
	}
	exposes := make([]any, 0, 2)
	for _, target := range []string{"app", "main"} {
		exposes = append(exposes, map[string]string{"resource": y.target(target), "how": "an ordinary switch"})
	}
	y.destination("pin")["exposes"] = exposes
	y.fails()
	y.singleton(shippedList, "pin", "app", "main")
	y.publish("list")
	y.settle()
	i := y.incident("list")
	if len(i.Exposures) != 1 || i.Exposures[0].Resource != y.target("main") ||
		!slices.Equal(i.Untouched, y.paths("main")) {
		t.Fatalf("want only the untouched controller at risk: %v", i)
	}
	if body := in.one().Body; !strings.Contains(
		body,
		y.target("main")+" can still pick this version up from "+y.target("pin"),
	) {
		t.Fatalf("the alert does not warn: %s", body)
	}
	var canary, pin *v1.IncidentAction
	for _, a := range i.Actions {
		if back := a.GetRollout().GetRollback(); slices.Equal(back, y.paths("app")) {
			canary = a
		} else if slices.Equal(back, y.paths("pin")) {
			pin = a
		}
	}
	if canary == nil || pin == nil || !slices.Equal(pin.Needs, []string{"owner-rollback"}) {
		t.Fatalf("want both restorations and what they need: %v", i.Actions)
	}
	if err := y.answers("canary", canary); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("app", shippedList)
	if err := y.answers("yes", action(t, i, "approve")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("app", oldList)
	y.holds("pin", shippedList)
	i = y.incident("list")
	if i.Resolved != 0 || len(i.Exposures) != 2 || in.one().Id != i.Alert {
		t.Fatalf("the pin still offers the version to both: %v", i)
	}
	if err := y.answers("pin", action(t, i, "restore")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.holds("pin", oldList)
	if i = y.incident(
		"list",
	); !i.Recovered || len(i.Exposures) != 0 ||
		!strings.Contains(i.Resolution, "not shipped to") {
		t.Fatalf("want a recovery that says what is owed: %v", i)
	}
	in.wantPages(1)
}

// The owner heard of an interrupted activation from a watch that needs no
// controller. Recovery files it under the same ID, rings no phone and gives
// nobody authority.
func TestIndependentDeliveryIsReconciled(t *testing.T) {
	y := newYard(t)
	y.broken()
	in := y.alerted()
	recorded, err := y.state("list").rollout("list-candidate")
	if err != nil {
		t.Fatal(err)
	}
	report := &v1.IndependentDelivery{
		Incident: recorded.Occurrence(recorded.Stop.Effect), Candidate: "list-candidate", Route: "watch",
		Detail: "no answer before the deadline", Delivered: time.Now().UnixMilli(),
	}
	tell := func(op string, d *v1.IndependentDelivery) error {
		m := &v1.ControlRequest{
			DesignId: "list", OperationId: op, Action: &v1.ControlRequest_DeliveredElsewhere{DeliveredElsewhere: d},
		}
		return y.Controller.write(t.Context(), owner, m, new(v1.ControlResponse), func(s *state) error {
			return y.Controller.control(t.Context(), s, m, new(v1.ControlResponse))
		})
	}
	refusedWith(t, tell("other", &v1.IndependentDelivery{
		Incident: "effect-other/stopped/0", Candidate: "list-candidate", Route: "watch", Delivered: 1,
	}), "name an incident")
	// The incident was recorded without an inbox, and the watch reports before the restart reaches it.
	for _, op := range []string{"watch", "watch-again"} {
		if err = tell(op, report); err != nil {
			t.Fatal(err)
		}
	}
	y.restart(in)
	y.settle()
	i := y.incident("list")
	if i.Id != report.Incident || i.Condition != incidentStopped || i.Elsewhere.GetRoute() != "watch" {
		t.Fatalf("want one incident under the watch's ID: %v", i)
	}
	if open := in.open(); len(open) != 1 || open[0].Id != i.Alert || !open[0].Quiet || len(in.relay.Publishes()) != 0 {
		t.Fatalf("want a quiet record and no push: %v %v", open, in.relay.Publishes())
	}
	y.holds("app", shippedList)
	if s := y.state("list"); len(s.release("list-candidate").Attempts) != 1 {
		t.Fatal("a report caused a write")
	}
}

// A report of a partition, with no stop on record, decides nothing.
func TestPartitionAloneRestoresNothing(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.staged("app", "rest")
	y.install("app", oldList)
	y.singleton(shippedList, "app", "rest")
	y.tell("list", "later", &v1.ShippingInstruction{Text: "Later", Hold: true, Destination: y.target("rest")})
	y.publish("list")
	y.settle()
	in.wantPages(0)
	recorded, err := y.state("list").rollout("list-candidate")
	if err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) {
		if err = s.deliveredElsewhere(&v1.IndependentDelivery{
			Incident: recorded.Occurrence(recorded.Effects[1].ID), Candidate: "list-candidate", Route: "watch",
			Detail: "the controller does not answer", Delivered: 1,
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	y.settle()
	i := y.incident("list")
	if i.Condition != incidentUnreported || i.Resolved != 0 || len(i.Actions) != 0 {
		t.Fatalf("a partition is an unknown outcome without a choice to restore: %v", i)
	}
	y.holds("app", shippedList)
	y.tell("list", "now", &v1.ShippingInstruction{Text: "Now", Withdraw: "later"})
	y.settle()
	y.holds("rest", shippedList)
	if i = y.incident("list"); !i.Recovered {
		t.Fatalf("the healthy destination does not end it: %v", i)
	}
	in.wantPages(0)
}

// Work that waits for a grant or a definition alerts before any Release
// exists. A hold and a revoked grant are the owner's own and stay quiet.
func TestWaitsBeforePublication(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		d.Agreements[0].Destinations = nil
		d.Changes[0].Commission.Target = released
	})
	y.settle()
	i := y.incident("list")
	if i.Condition != incidentAuthority || in.one().Id != i.Alert {
		t.Fatalf("missing authority is not alerted: %v", i)
	}
	if err := y.grant("yes", false, "app"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if i = y.incident("list"); i.Resolved == 0 || len(in.open()) != 0 {
		t.Fatalf("the grant leaves a stale alert: %v", i)
	}
	if err := y.grant("no", true, "app"); err != nil {
		t.Fatal(err)
	}
	y.tell("list", "hold", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.settle()
	in.wantPages(1)
}

// Work in the queue that has no publisher alerts once, however often the
// queue looks.
func TestQueueWithoutAPublisher(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.policy["stages"] = []any{y.stage("one", "elsewhere")}
	y.singleton(shippedList, "app")
	y.settle()
	i := y.incident("list")
	if i.Condition != incidentBlocked || !strings.Contains(i.Observed, "no publisher") {
		t.Fatalf("want the missing publisher: %v", i)
	}
	y.edit("list", func(s *state) { s.notify(owner, "list", "something else") })
	y.restart(in)
	y.settle()
	in.wantPages(1)
	y.edit("list", func(s *state) { s.Execution = withdrawn })
	y.settle()
	if i = y.incident("list"); i.Resolved == 0 || len(in.open()) != 0 {
		t.Fatalf("a withdrawn Design leaves an alert: %v", i)
	}
}

// A Shipper that dies before it published leaves a decision for the owner.
func TestShipperDeath(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.singleton(shippedList, "app")
	y.settle()
	y.edit("list", func(s *state) {
		i := s.invocation(s.release("list-candidate").Execution)
		i.State, i.Fault = ended, "lost"
	})
	y.settle()
	i := y.incident("list")
	if i.Condition != incidentUnresolved || action(t, i, "retry").GetRetry() == "" || y.directors("list") != 0 {
		t.Fatalf("want a choice for the owner and no other work: %v", i)
	}
	in.wantPages(1)
}

// A Shipper that named the event it waits for needs nobody else.
func TestShipperWaitsForAnEvent(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.singleton(shippedList, "app")
	y.settle()
	y.edit("list", func(s *state) {
		i := s.invocation(s.release("list-candidate").Execution)
		i.State, i.Status = ended, blocked
		s.Waits = append(s.Waits, &v1.Dependency{
			OperationId: "device", Recipient: i.Id, Reason: &v1.Signal{Event: "connected", Detail: "device is away"},
		})
	})
	y.settle()
	if all := y.state("list").Incidents; len(all) != 0 {
		t.Fatalf("an expected wait raised an alert: %v", all)
	}
	in.wantPages(0)
}

// What a program prints stays in the record. A device gets the outcome.
func TestProgramOutputStaysInTheRecord(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.singleton("#!/bin/sh\necho private output\nexit 1\n", "app")
	y.publish("list")
	y.settle()
	recorded, err := y.state("list").rollout("list-candidate")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recorded.Stop.Reason, "private output") {
		t.Fatalf("the record misses the evidence: %s", recorded.Stop.Reason)
	}
	if a := in.one(); strings.Contains(a.Title+a.Body, "private") || !strings.Contains(a.Body, "exited with 1") {
		t.Fatalf("want the outcome without the output: %s", a.Body)
	}
}

// Released and health stay separate, and nothing is delivered by itself.
func TestUnhealthyReleaseWakesItsDirectorOnce(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.fails()
	y.singleton(shippedList, "app")
	y.publish("list")
	y.settle()
	s := y.state("list")
	if r := s.release("list-candidate"); !r.Released || r.Health != "failed" || s.Delivered != nil {
		t.Fatalf("want Released with failed health and an open Design: %v", r)
	}
	if n := y.directors("list"); n != 1 {
		t.Fatalf("%d Directors for one unhealthy Release", n)
	}
	in.wantPages(1)
}

// Work that is owed to a named audience and that nothing may publish asks the owner for the grant, once its
// investigation ended. The offered grant publishes it.
func TestInvestigationAsksForAuthority(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	r := y.alerted()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes())
	y.settle()
	r.wantPages(0)
	if err := y.audience("list", "resolve", y.audienceOf("app")); err != nil {
		t.Fatal(err)
	}
	y.returns(blocked)
	r.wantPages(1)
	i := y.incident("list")
	if i.Condition != incidentAuthority || len(i.Actions) != 1 ||
		!slices.Equal(i.Actions[0].GetGrant().GetDestinations(), y.paths("app")) {
		t.Fatalf("want one grant to offer: %v", i)
	}
	if err := y.control(&v1.ControlRequest{OperationId: "go", Action: &v1.ControlRequest_Grant{
		Grant: i.Actions[0].GetGrant(),
	}}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if i = y.state("list").Incidents[0]; i.Resolved == 0 {
		t.Fatalf("the incident outlives its cause: %v", i)
	}
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("the offered grant published nothing: %v", e)
	}
}
