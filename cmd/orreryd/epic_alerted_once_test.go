package main

import (
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The owner, devices, endpoint and host of this test are invented.
const (
	epicOnceUser     = "synthetic-owner"
	epicOnceHost     = "synthetic-controller"
	epicOnceDesk     = "synthetic-desk"
	epicOncePhone    = "synthetic-phone"
	epicOnceEndpoint = "synthetic-endpoint"
)

// onceClock is the fake clock of TestEpicAlertedOnce. Its time moves only when the test ticks it. Its timers are never
// fired: the inbox and the router stop each timer they start before it could be due, so the test waits on no time.
type onceClock struct {
	mu  sync.Mutex
	now int64
}

// Now reads the fake clock.
func (c *onceClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Unix(c.now, 0)
}

// tick moves the fake clock forward by a second, so each step of the test has a time of its own.
func (c *onceClock) tick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now++
}

// After starts a timer that is never fired, and returns the function that stops it. The stop reports whether it
// stopped the timer before it fired, which is so on the first call only.
func (c *onceClock) After(time.Duration, func()) func() bool {
	var stopped atomic.Bool
	return func() bool {
		return stopped.CompareAndSwap(false, true)
	}
}

// onceServer is one run of orreryd on the store: the alert inbox and the router serve builds with it.
type onceServer struct {
	inbox  *alertinbox.Inbox
	router *route.Router
}

// onceRig is what TestEpicAlertedOnce runs orreryd on: the store, the fake clock, the client inbox's fakes, the push
// relay and the current run of orreryd.
type onceRig struct {
	t         *testing.T
	st        *store.Store
	clock     *onceClock
	sinks     *paneSinks
	registry  *clientinboxtest.Registry
	queue     *clientinboxtest.Queue
	users     *clientinboxtest.Users
	pushRelay *alertinboxtest.Relay
	pages     *inapp.Hub
	viewing   *viewTracker
	logger    *slog.Logger
	srv       *onceServer
}

// newOnceRig returns a rig over st, with the owner's desk in the registry and the phone, whose push is the endpoint
// of the push relay's one subscription. The rig is not running until boot.
func newOnceRig(t *testing.T, st *store.Store) *onceRig {
	t.Helper()
	clock := &onceClock{now: paneClock}
	r := &onceRig{
		t: t, st: st, clock: clock, sinks: newPaneSinks(paneClock, false),
		registry: clientinboxtest.NewRegistry(), queue: clientinboxtest.NewQueue(), users: &clientinboxtest.Users{},
		pushRelay: alertinboxtest.NewRelay(), pages: inapp.NewHub(), viewing: newViewTracker(clock.Now),
		logger: slog.New(slog.DiscardHandler),
	}
	r.registry.SetDevice(&orreryv1.Device{Id: epicOnceDesk, User: epicOnceUser})
	r.registry.SetDevice(&orreryv1.Device{Id: epicOncePhone, User: epicOnceUser, Push: epicOnceEndpoint})
	r.users.SetUsers([]string{epicOnceUser})
	r.pushRelay.SetSubscriptions([]push.Subscription{{Endpoint: epicOnceEndpoint}})
	return r
}

// boot starts an inbox on the store, builds the router serve builds with it, and attaches the router to the store.
func (r *onceRig) boot() {
	r.t.Helper()
	inbox := alertinbox.New(alertinbox.Config{
		Host: epicOnceHost, Registry: r.registry, Queue: r.queue, Users: r.users, Store: r.st, Relay: r.pushRelay,
		Pages: r.pages, Now: r.clock.Now, After: r.clock.After, Logger: r.logger,
	})
	if err := inbox.Start(r.t.Context()); err != nil {
		r.t.Fatalf("start inbox: %v", err)
	}
	hub := newRelay(routeConfig(serveRouteInputs{
		Host: epicOnceHost, Now: r.clock.Now, After: r.clock.After, StoreAfter: r.clock.After, Desk: r.sinks,
		Pages: r.pages, Subscribed: r.sinks.Subscribed, Log: r.sinks, Logger: r.logger, Inbox: inbox,
	}, r.viewing), &relay{})
	hub.router.Attach(r.t.Context(), r.st)
	r.srv = &onceServer{inbox: inbox, router: hub.router}
}

// restart closes the current run of orreryd, its router and inbox, and boots a new one on the same store.
func (r *onceRig) restart() {
	r.t.Helper()
	r.srv.router.Close()
	r.srv.inbox.Close()
	r.boot()
}

// pass runs the epic's attention once on the current router, and waits for the routing and the pushes it started.
func (r *onceRig) pass() {
	r.t.Helper()
	attention := planner.NewAttention(planner.AttentionConfig{
		Store: r.st, Router: r.srv.router, Now: r.clock.Now, Logger: r.logger,
	})
	attention.Pass(r.t.Context())
	r.srv.router.Wait()
	r.srv.inbox.Wait()
}

// onceQuestion is the question the epic asks its owner: one question with two synthetic choices, the first recommended.
func onceQuestion() store.EpicQuestionInput {
	return store.EpicQuestionInput{
		Label: "which-store", Text: "which store?",
		Choices: []store.EpicChoice{
			{ID: "first", Does: "Synthetic first choice."},
			{ID: "second", Does: "Synthetic second choice."},
		},
		Recommended: "first", Why: "Synthetic reason.", Confidence: "medium",
	}
}

// TestEpicAlertedOnce checks that an epic asking its owner a question alerts the owner once. The desk is in the
// foreground when the question is raised, so the push waits for the desk. The desk's stream drops, and the push goes
// to the phone once. The desk takes the alert, and a second Take acks it again. The phone acks the alert delivered,
// the ack repeats, and the phone sees it, which clears the alert. orreryd restarts on the same store, and the epic's
// attention pass runs again. The store then holds one alert, one push, and each device's delivered time, with the
// seeing device's seen time.
func TestEpicAlertedOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newOnceRig(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	rig.boot()
	t.Cleanup(func() {
		rig.srv.router.Close()
		rig.srv.inbox.Close()
	})

	createAttentionEpic(t, rig.st, "")
	turn, err := rig.st.ClaimTurn(ctx, attentionWiringEpic, time.Unix(paneClock, 0))
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := store.EpicPlan{Questions: []store.EpicQuestionInput{onceQuestion()}, Outcome: "wait"}
	if err = rig.st.CompleteTurn(ctx, attentionWiringEpic, turn.Seq, plan, time.Unix(paneClock, 0)); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	// The desk is in the foreground, so the question's push waits for the desk's stream.
	rig.registry.SetForeground(epicOnceDesk, true)
	rig.pass()
	open := openAlertsOf(t, rig.st)
	if len(open) != 1 {
		t.Fatalf("open alerts after the question = %d, want one", len(open))
	}
	id := open[0].ID
	if got := len(rig.pushRelay.Publishes()); got != 0 {
		t.Fatalf("publishes while the desk is in the foreground = %d, want none", got)
	}
	t.Logf("epic %s asks its owner question Q1: alert %s is open, queued to the desk and the phone, and held "+
		"with no push while the desk is in the foreground", attentionWiringEpic, id)

	// The desk's stream drops, and the push goes to the phone once.
	rig.clock.tick()
	pushed := rig.clock.Now().Unix()
	rig.registry.EndStream(epicOnceDesk)
	rig.srv.inbox.Wait()
	if got := len(rig.pushRelay.Publishes()); got != 1 {
		t.Fatalf("publishes after the desk's stream dropped = %d, want one", got)
	}
	t.Logf("desk stream dropped: one push of alert %s published to the phone at %d", id, pushed)

	// The desk takes the alert, and a second Take acks the same item again.
	deskTake := rig.clock.Now().Unix()
	ackTake(t, rig.queue, epicOnceDesk, id)
	rig.clock.tick()
	ackTake(t, rig.queue, epicOnceDesk, id)
	t.Logf("desk took alert %s at %d, and a second Take acked it again", id, deskTake)

	// The phone acks the alert delivered, and the ack repeats. Then the phone sees the alert.
	phoneDelivered := rig.clock.Now().Unix()
	ackAlert(t, rig.srv.inbox, epicOncePhone, id, orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED)
	rig.clock.tick()
	ackAlert(t, rig.srv.inbox, epicOncePhone, id, orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED)
	rig.clock.tick()
	phoneSeen := rig.clock.Now().Unix()
	ackAlert(t, rig.srv.inbox, epicOncePhone, id, orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN)
	rig.srv.inbox.Wait()
	t.Logf("phone acked alert %s delivered at %d, repeated the ack, and saw it at %d", id, phoneDelivered, phoneSeen)

	// orreryd restarts on the same store, and the epic's attention runs again.
	rig.restart()
	rig.pass()
	t.Logf("orreryd restarted on the same store, and the epic's attention ran again")

	if got := historyRowsOf(t, rig.srv.router, epicKey()); got != 1 {
		t.Errorf("notice history rows of the alert = %d, want one", got)
	}
	publishes := rig.pushRelay.Publishes()
	if len(publishes) != 1 {
		t.Fatalf("publishes = %d, want one", len(publishes))
	}
	if got := publishes[0]; got.Endpoint != epicOnceEndpoint || !got.Accepted || got.Notification.ID != id {
		t.Errorf("publish = endpoint %q accepted %v alert %q, want endpoint %q accepted for alert %q",
			got.Endpoint, got.Accepted, got.Notification.ID, epicOnceEndpoint, id)
	}

	acks, err := rig.st.AlertAcks(ctx, id)
	if err != nil {
		t.Fatalf("AlertAcks: %v", err)
	}
	wantAcks := map[string]store.AlertAckRow{
		epicOnceDesk:  {Alert: id, Device: epicOnceDesk, Delivered: deskTake},
		epicOncePhone: {Alert: id, Device: epicOncePhone, Delivered: phoneDelivered, Seen: phoneSeen},
	}
	if len(acks) != len(wantAcks) {
		t.Errorf("acks of alert %s = %+v, want one per device", id, acks)
	}
	for _, ack := range acks {
		if want := wantAcks[ack.Device]; ack != want {
			t.Errorf("ack of device %s = %+v, want %+v", ack.Device, ack, want)
		}
	}

	pushes, err := rig.st.AlertPushes(ctx, id)
	if err != nil {
		t.Fatalf("AlertPushes: %v", err)
	}
	wantPush := store.AlertPushRow{
		Alert: id, Device: epicOncePhone, Endpoint: epicOnceEndpoint, Published: pushed, Accepted: pushed,
	}
	if len(pushes) != 1 || pushes[0] != wantPush {
		t.Errorf("pushes of alert %s = %+v, want exactly %+v", id, pushes, wantPush)
	}
	t.Logf("store after the restart, for alert %s: acks %+v; pushes %+v", id, acks, pushes)
}

// epicKey is the notice history key of the epic that asks the question.
func epicKey() store.NoticeHistoryKey {
	return store.NoticeHistoryKey(notice.Key{Epic: attentionWiringEpic})
}

// openAlertsOf returns the open alerts of st.
func openAlertsOf(t *testing.T, st *store.Store) []store.AlertRow {
	t.Helper()
	open, err := st.OpenAlerts(t.Context())
	if err != nil {
		t.Fatalf("list open alerts: %v", err)
	}
	return open
}

// historyRowsOf returns how many notice history rows of router's history hold key.
func historyRowsOf(t *testing.T, router *route.Router, key store.NoticeHistoryKey) int {
	t.Helper()
	rows, err := router.History(t.Context(), 0)
	if err != nil {
		t.Fatalf("notice history: %v", err)
	}
	count := 0
	for _, row := range rows {
		if row.Key == key {
			count++
		}
	}
	return count
}

// ackTake acknowledges through its sequence number the alert item id queued to device, as a Take does.
func ackTake(t *testing.T, queue *clientinboxtest.Queue, device, id string) {
	t.Helper()
	var seq int64
	for _, queued := range queue.Items() {
		if queued.Item.Device == device && queued.Item.Kind == clientinbox.ItemAlert && queued.Item.Item == id {
			seq = queued.Seq
		}
	}
	if seq == 0 {
		t.Fatalf("no alert item %s queued to device %s", id, device)
	}
	if err := queue.Ack(t.Context(), device, seq); err != nil {
		t.Fatalf("ack of device %s: %v", device, err)
	}
}

// ackAlert records state for alert id by device, through the inbox's AckAlerts as the device's client sends it.
func ackAlert(t *testing.T, inbox *alertinbox.Inbox, device, id string, state orreryv1.AlertAckState) {
	t.Helper()
	caller := clientinbox.Caller{Login: epicOnceUser, Device: device}
	ack := &orreryv1.AlertAck{AlertId: id, State: state}
	if err := inbox.AckAlerts(t.Context(), caller, []*orreryv1.AlertAck{ack}); err != nil {
		t.Fatalf("ack alert %s of device %s: %v", id, device, err)
	}
}
