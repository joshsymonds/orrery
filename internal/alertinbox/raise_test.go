package alertinbox_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	testHost    = "host-a"
	testOwner   = "owner@example.com"
	webDevice   = "dev-web"
	phoneDevice = "dev-phone"
	tabletDev   = "dev-tablet"
	// testStart is the unix second the fake clock starts at.
	testStart = 1_700_000_000
	// seenWindow is the 5 minutes an alert delivered and never seen is left listed for.
	seenWindow = 5 * time.Minute
)

// harness is an alert inbox over a real store in a temp dir. Its devices, queue and relay are the client inbox's and
// the alert inbox's fakes, and its clock is a fake that moves only when a test advances it.
type harness struct {
	t        *testing.T
	ctx      context.Context
	store    *store.Store
	registry *clientinboxtest.Registry
	queue    *clientinboxtest.Queue
	relay    *alertinboxtest.Relay
	clock    time.Time
	inbox    *alertinbox.Inbox
}

// newHarness returns a harness whose inbox knows testOwner, whose devices are the given ones of testOwner.
func newHarness(t *testing.T, devices ...string) *harness {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	h := &harness{
		t: t, ctx: ctx, store: s, registry: clientinboxtest.NewRegistry(), queue: clientinboxtest.NewQueue(),
		relay: alertinboxtest.NewRelay(), clock: time.Unix(testStart, 0),
	}
	users := &clientinboxtest.Users{}
	users.SetUsers([]string{testOwner})
	for _, device := range devices {
		h.registry.SetDevice(&orreryv1.Device{Id: device, User: testOwner})
	}
	h.inbox = alertinbox.New(alertinbox.Config{
		Host: testHost, Registry: h.registry, Queue: h.queue, Users: users, Store: s, Relay: h.relay,
		Now:    func() time.Time { return h.clock },
		After:  func(time.Duration, func()) func() bool { return func() bool { return false } },
		Logger: slog.New(slog.DiscardHandler),
	})
	return h
}

// advance moves the fake clock forward by d.
func (h *harness) advance(d time.Duration) {
	h.clock = h.clock.Add(d)
}

// now returns the fake clock's unix second.
func (h *harness) now() int64 {
	return h.clock.Unix()
}

// alertOf returns an alert of id keyed by key, with the content of a waiting notice.
func alertOf(id string, key notice.Key) alertinbox.Alert {
	return alertinbox.Alert{
		ID: id, Key: key, State: "waiting", Title: "Claude is waiting", Body: "the session has been idle",
	}
}

// raise raises a and fails the test when the raise fails.
func (h *harness) raise(a alertinbox.Alert) {
	h.t.Helper()
	if err := h.inbox.Raise(h.ctx, a, func() {}); err != nil {
		h.t.Fatalf("Raise %s: %v", a.ID, err)
	}
}

// ack records acks from device and fails the test when they fail.
func (h *harness) ack(device string, acks ...*orreryv1.AlertAck) {
	h.t.Helper()
	caller := clientinbox.Caller{Login: testOwner, Device: device}
	if err := h.inbox.AckAlerts(h.ctx, caller, acks); err != nil {
		h.t.Fatalf("AckAlerts by %s: %v", device, err)
	}
}

// list returns the open alerts device lists and fails the test when the list fails.
func (h *harness) list(device string) *orreryv1.InboxListResponse {
	h.t.Helper()
	resp, err := h.inbox.List(h.ctx, clientinbox.Caller{Login: testOwner, Device: device}, &orreryv1.InboxListRequest{})
	if err != nil {
		h.t.Fatalf("List by %s: %v", device, err)
	}
	return resp
}

// queuedOf returns the items of kind the queue holds, settled or not, in sequence order.
func (h *harness) queuedOf(kind clientinbox.ItemKind) []clientinboxtest.QueuedItem {
	var out []clientinboxtest.QueuedItem
	for _, q := range h.queue.Items() {
		if q.Item.Kind == kind {
			out = append(out, q)
		}
	}
	return out
}

// queuedItem returns the item of device of kind about item, and whether the queue holds one.
func (h *harness) queuedItem(device string, kind clientinbox.ItemKind, item string) (clientinboxtest.QueuedItem, bool) {
	want := clientinbox.Item{Device: device, Kind: kind, Item: item}
	for _, q := range h.queue.Items() {
		if q.Item == want {
			return q, true
		}
	}
	return clientinboxtest.QueuedItem{}, false
}

// alertRow returns the alert of id and fails the test when it is not stored.
func (h *harness) alertRow(id string) store.AlertRow {
	h.t.Helper()
	row, err := h.store.Alert(h.ctx, id)
	if err != nil {
		h.t.Fatalf("Alert %s: %v", id, err)
	}
	return row
}

// deliveredAck is device's delivered ack of alert id at at, and seenAck its seen ack. A time of 0 is the inbox's now.
func deliveredAck(id string, at int64) *orreryv1.AlertAck {
	return &orreryv1.AlertAck{AlertId: id, State: orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED, Time: at}
}

func seenAck(id string, at int64) *orreryv1.AlertAck {
	return &orreryv1.AlertAck{AlertId: id, State: orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN, Time: at}
}

// devicesOf returns the sorted devices the items are for.
func devicesOf(items []clientinboxtest.QueuedItem) []string {
	devices := make([]string, 0, len(items))
	for _, q := range items {
		devices = append(devices, q.Item.Device)
	}
	slices.Sort(devices)
	return devices
}

func TestAlertSupersededByKey(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	key := notice.Key{Alert: "disk-full"}
	older := alertOf("n-older", key)
	h.raise(older)
	h.ack(webDevice, deliveredAck(older.ID, 0))
	h.ack(phoneDevice, deliveredAck(older.ID, 0))

	newer := alertOf("n-newer", key)
	h.raise(newer)

	if got := h.alertRow(older.ID); got.Cleared == 0 || got.ClearedReason != "superseded" {
		t.Errorf("older alert cleared at %d for %q, want cleared for superseded", got.Cleared, got.ClearedReason)
	}
	cleared := h.queuedOf(clientinbox.ItemCleared)
	want := []string{phoneDevice, webDevice}
	if got := devicesOf(cleared); !slices.Equal(got, want) {
		t.Errorf("cleared items for devices %v, want one each for %v", got, want)
	}
	for _, q := range cleared {
		if q.Item.Item != older.ID {
			t.Errorf("cleared item is about %s, want %s", q.Item.Item, older.ID)
		}
	}
	for _, device := range want {
		if _, ok := h.queuedItem(device, clientinbox.ItemAlert, newer.ID); !ok {
			t.Errorf("device %s was not queued the newer alert", device)
		}
	}
}

func TestRaiseQueuesOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	a := alertOf("n-once", notice.Key{Alert: "disk-full"})
	h.raise(a)
	h.raise(a)

	if got := len(h.queue.Items()); got != 2 {
		t.Errorf("queued %d items for a resent alert, want 2: one per device", got)
	}
	if open, err := h.store.OpenAlerts(h.ctx); err != nil || len(open) != 1 {
		t.Errorf("open alerts = %d, %v; want one row for the resent alert", len(open), err)
	}

	h.inbox.SeenKey(h.ctx, a.Key, h.clock.Unix())
	before := len(h.queue.Items())
	settled := 0
	if err := h.inbox.Raise(h.ctx, a, func() { settled++ }); err != nil {
		t.Fatalf("Raise of a cleared alert: %v", err)
	}
	if settled != 1 {
		t.Errorf("settled %d times for a cleared alert, want 1 at once", settled)
	}
	if got := len(h.queue.Items()); got != before {
		t.Errorf("queued %d items for a cleared alert, want none", got-before)
	}
}

func TestInboxList(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	pane := alertinbox.Alert{
		ID: "n-pane", Key: notice.Key{Pane: "%3", Host: testHost}, State: "waiting", Title: "Claude is waiting",
		Body: "the session has been idle", Block: "step-7", Message: 42,
	}
	h.raise(pane)
	h.advance(time.Minute)
	design := alertinbox.Alert{
		ID: "n-design", Key: notice.Key{Design: "d1", DesignContract: "c1"}, State: "failed", Title: "Contract failed",
		Body: "the contract stopped", Quiet: true,
	}
	h.raise(design)
	h.ack(webDevice, deliveredAck(pane.ID, 0))
	// Another user's alert, which Raise never writes: List leaves it out for the owner.
	if _, err := h.store.RecordAlert(h.ctx, store.AlertRow{
		ID: "n-other", User: "someone@example.com", Key: store.NoticeHistoryKey{Alert: "other"}, State: "waiting",
		Time: h.now(),
	}); err != nil {
		t.Fatalf("RecordAlert of another user's alert: %v", err)
	}

	want := &orreryv1.InboxListResponse{Alerts: []*orreryv1.Alert{
		{
			Id: pane.ID, Key: "pane:host-a:%3", State: "waiting", Title: "Claude is waiting",
			Body: "the session has been idle", Block: "step-7", Message: 42, Time: testStart,
		},
		{
			Id: design.ID, Key: "design:d1:contract:c1", State: "failed", Title: "Contract failed",
			Body: "the contract stopped", Time: testStart + 60, Quiet: true,
		},
	}}
	if got := h.list(webDevice); !proto.Equal(want, got) {
		t.Errorf("List = %v, want %v", got, want)
	}
}

func TestInboxItem(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	a := alertOf("n-item", notice.Key{Session: "s1"})
	h.raise(a)
	h.ack(phoneDevice, deliveredAck(a.ID, testStart+10))
	h.ack(webDevice, seenAck(a.ID, testStart+30))

	alert, err := h.inbox.Item(h.ctx, clientinbox.ItemAlert, a.ID)
	if err != nil {
		t.Fatalf("Item(alert): %v", err)
	}
	wantAlert := &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Alert{Alert: &orreryv1.Alert{
		Id: a.ID, Key: "session:s1", State: "waiting", Title: "Claude is waiting", Body: "the session has been idle",
		Time: testStart, Seen: testStart + 30,
	}}}
	if !proto.Equal(wantAlert, alert) {
		t.Errorf("Item(alert) = %v, want %v", alert, wantAlert)
	}

	cleared, err := h.inbox.Item(h.ctx, clientinbox.ItemCleared, a.ID)
	if err != nil {
		t.Fatalf("Item(cleared): %v", err)
	}
	wantCleared := &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Cleared{
		Cleared: &orreryv1.AlertCleared{Id: a.ID, Reason: "seen", Seen: testStart + 30},
	}}
	if !proto.Equal(wantCleared, cleared) {
		t.Errorf("Item(cleared) = %v, want %v", cleared, wantCleared)
	}

	if _, err := h.inbox.Item(h.ctx, clientinbox.ItemReceipt, a.ID); err == nil {
		t.Error("Item of a receipt kind succeeded, want an error")
	}
}

// TestChangeUpdatesAlertInPlace checks that a change of an open alert's body keeps the alert, queues it to each device
// again as an alert changed, and publishes nothing, and that a change of a cleared alert changes its body and queues
// it to no device.
func TestChangeUpdatesAlertInPlace(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	h.relay.SetSubscriptions([]push.Subscription{{Endpoint: "https://push.example/owner"}})
	key := notice.Key{Alert: "queue warden on box"}
	if _, found, err := h.inbox.Newest(h.ctx, key); err != nil || found {
		t.Fatalf("Newest of a key with no alert = found %v, %v; want none", found, err)
	}
	a := alertOf("n-standing", key)
	h.raise(a)
	h.inbox.Wait()
	if got := len(h.relay.Publishes()); got != 1 {
		t.Fatalf("%d publishes after the raise, want one", got)
	}
	raised := h.alertRow(a.ID)

	if err := h.inbox.Change(h.ctx, a.ID, "the queue has now waited two hours"); err != nil {
		t.Fatalf("Change: %v", err)
	}
	h.inbox.Wait()
	want := raised
	want.Body = "the queue has now waited two hours"
	if got := h.alertRow(a.ID); got != want {
		t.Errorf("alert after the change = %+v, want the raised alert with the new body %+v", got, want)
	}
	newest, found, err := h.inbox.Newest(h.ctx, key)
	if err != nil || !found || newest != want {
		t.Errorf("Newest = %+v, %v, %v; want the changed alert", newest, found, err)
	}
	if got := devicesOf(h.queuedOf(clientinbox.ItemAlert)); !slices.Equal(got,
		[]string{phoneDevice, phoneDevice, webDevice, webDevice}) {
		t.Errorf("alert items for devices %v, want two for each device: the raise and the change", got)
	}
	if got := len(h.queuedOf(clientinbox.ItemCleared)); got != 0 {
		t.Errorf("%d cleared items after the change, want none", got)
	}
	if got := len(h.relay.Publishes()); got != 1 {
		t.Errorf("%d publishes after the change, want still the one of the raise", got)
	}

	h.ack(webDevice, seenAck(a.ID, 0))
	if got := h.alertRow(a.ID); got.Cleared == 0 {
		t.Fatalf("alert after a seen ack = %+v, want it cleared", got)
	}
	queued := len(h.queuedOf(clientinbox.ItemAlert))
	if err = h.inbox.Change(h.ctx, a.ID, "the queue has now waited three hours"); err != nil {
		t.Fatalf("Change of the cleared alert: %v", err)
	}
	h.inbox.Wait()
	if got := h.alertRow(a.ID); got.Body != "the queue has now waited three hours" || got.Cleared == 0 {
		t.Errorf("cleared alert after the change = %+v, want the new body and its clear kept", got)
	}
	if got := len(h.queuedOf(clientinbox.ItemAlert)); got != queued {
		t.Errorf("%d alert items after the change of a cleared alert, want still %d", got, queued)
	}
	if got := len(h.relay.Publishes()); got != 1 {
		t.Errorf("%d publishes after the change of a cleared alert, want still one", got)
	}
	if err = h.inbox.Change(h.ctx, "n-missing", "words"); !errors.Is(err, store.ErrNoAlert) {
		t.Errorf("Change of an unknown alert: %v, want store.ErrNoAlert", err)
	}
}
