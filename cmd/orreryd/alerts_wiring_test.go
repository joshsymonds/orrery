package main

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/alerts"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic values only. The alert, its summary and the webhook's other fields are invented.
const (
	alertsWiringName    = "synthetic-alert-a"
	alertsWiringSummary = "synthetic summary a"
	alertsWiringBody    = `{
  "version": "4",
  "status": "firing",
  "receiver": "synthetic-receiver",
  "groupLabels": {"alertname": "synthetic-alert-a"},
  "commonAnnotations": {"runbook": "https://synthetic.example/runbook"},
  "externalURL": "https://synthetic.example/alertmanager",
  "alerts": [
    {
      "status": "firing",
      "labels": {"alertname": "synthetic-alert-a", "severity": "synthetic-severity", "instance": "synthetic-instance"},
      "annotations": {"summary": "synthetic summary a", "description": "synthetic description a", "runbook": "https://synthetic.example/runbook"},
      "generatorURL": "https://synthetic.example/prometheus/graph",
      "fingerprint": "synthetic-fingerprint-a"
    }
  ]
}`
)

// TestAlertsPostReachesDeskAsOneNotice checks that a webhook with one firing alert POSTed to the --metrics-listen of a
// --sessions orreryd reaches the desk stream as one notice line carrying the alert name and summary and nothing else
// from the webhook, and that GET /metrics still answers on the same listener.
func TestAlertsPostReachesDeskAsOneNotice(t *testing.T) {
	t.Parallel()
	addr, socket, release := metricsWiringHeld(t, "")
	close(release)
	// The session socket binds once reconcile is released, after the metrics listener.
	waittest.Until(t, nil, "the session socket listens", func() bool { return sessionSocketUp(socket) })

	desk := deskWatch(t, socket)
	if !desk.Receive() {
		t.Fatalf("no desk hello line: %v", desk.Err())
	}
	if got := desk.Msg().GetLineKind(); got != fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO {
		t.Fatalf("first desk line kind = %v, want hello", got)
	}

	client := &http.Client{}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		"http://"+addr+"/alerts", strings.NewReader(alertsWiringBody))
	if err != nil {
		t.Fatalf("request /alerts: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /alerts: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Errorf("close POST /alerts body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /alerts status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	if !desk.Receive() {
		t.Fatalf("no desk notice line: %v", desk.Err())
	}
	want := &fleetv1.WatchDeskResponse{
		LineKind: fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE,
		Host:     desk.Msg().GetHost(),
		Title:    alertsWiringName,
		Body:     alertsWiringSummary,
	}
	if !proto.Equal(desk.Msg(), want) {
		t.Errorf("desk notice line = %v, want exactly %v", desk.Msg(), want)
	}

	families := metricsWiringFamilies(t, addr)
	if got := metricsWiringValue(t, families, metricsWiringStart, nil); got == 0 {
		t.Errorf("%s = 0 on the listener that took the alert, want the start time", metricsWiringStart)
	}
}

// inboxPaneKey returns the key of the test pane's notices: the controller's host and the pane.
func inboxPaneKey() notice.Key {
	return notice.Key{Host: inboxHost, Pane: inboxPane}
}

// Synthetic values only. The user, devices, host, sessions, directory and epic of the inbox tests are invented.
const (
	inboxUser     = "synthetic-owner"
	inboxHost     = "synthetic-controller"
	inboxDeviceA  = "synthetic-device-a"
	inboxDeviceB  = "synthetic-device-b"
	inboxSessionA = "synthetic-session-a"
	inboxSessionB = "synthetic-session-b"
	inboxEpic     = "synthetic-epic"
	inboxPane     = "%7"
	inboxDir      = "/synthetic/project"
	inboxQuestion = "synthetic question"
)

// inboxFixture is the alert inbox a test builds with its fakes: a client registry that holds two devices of one user,
// the queue those devices take from, the user list, a fake push relay, the inapp pages and the viewing tracker. The
// clock is a paneSinks, so each wait of the router is a fake timer, and the store is the real one the test opens.
type inboxFixture struct {
	t        *testing.T
	store    *store.Store
	clock    *paneSinks
	registry *clientinboxtest.Registry
	queue    *clientinboxtest.Queue
	users    *clientinboxtest.Users
	relay    *alertinboxtest.Relay
	pages    *inapp.Hub
	viewing  *viewTracker
	inbox    *alertinbox.Inbox
}

// newInboxFixture returns the fixture over st, with its inbox built and started on the fake clock, which starts at
// paneClock. The inbox closes when the test ends.
func newInboxFixture(t *testing.T, st *store.Store) *inboxFixture {
	t.Helper()
	return newInboxFixtureAt(t, st, paneClock)
}

// newInboxFixtureAt returns the fixture over st, as newInboxFixture does, on a fake clock that starts at start, in unix
// seconds.
func newInboxFixtureAt(t *testing.T, st *store.Store, start int64) *inboxFixture {
	t.Helper()
	clock := newPaneSinks(start, false)
	f := &inboxFixture{
		t: t, store: st, clock: clock, registry: clientinboxtest.NewRegistry(), queue: clientinboxtest.NewQueue(),
		users: &clientinboxtest.Users{}, relay: alertinboxtest.NewRelay(), pages: inapp.NewHub(),
		viewing: newViewTracker(clock.Now),
	}
	for _, device := range []string{inboxDeviceA, inboxDeviceB} {
		f.registry.SetDevice(&orreryv1.Device{Id: device, User: inboxUser})
	}
	f.users.SetUsers([]string{inboxUser})
	f.inbox = alertinbox.New(alertinbox.Config{
		Host: inboxHost, Registry: f.registry, Queue: f.queue, Users: f.users, Store: st, Relay: f.relay,
		Pages: f.pages, Now: clock.Now, After: clock.After, Logger: slog.New(slog.DiscardHandler),
	})
	if err := f.inbox.Start(t.Context()); err != nil {
		t.Fatalf("start inbox: %v", err)
	}
	t.Cleanup(f.inbox.Close)
	return f
}

// router returns the router serve builds with the inbox, as routeRelay builds it. webhook, when not nil, is the
// Alertmanager intake the router attaches. The router is closed when the test ends.
func (f *inboxFixture) router(desk route.DeskSink, webhook *alerts.Webhook) *route.Router {
	f.t.Helper()
	return f.routeRelay(desk, &relay{webhook: webhook}).router
}

// routeRelay returns hub with the router serve builds with the inbox: routeConfig with the inbox, and newRelay around
// it, with the fixture's clock, pages and viewing, and desk as its desk. The router is closed when the test ends.
func (f *inboxFixture) routeRelay(desk route.DeskSink, hub *relay) *relay {
	f.t.Helper()
	hub = newRelay(routeConfig(serveRouteInputs{
		Host:       inboxHost,
		Now:        f.clock.Now,
		After:      f.clock.After,
		StoreAfter: f.clock.After,
		Desk:       desk,
		Pages:      f.pages,
		Subscribed: f.clock.Subscribed,
		Log:        f.clock,
		Logger:     slog.New(slog.DiscardHandler),
		Inbox:      f.inbox,
	}, f.viewing), hub)
	f.t.Cleanup(hub.router.Close)
	return hub
}

// inboxEndpoint is the push endpoint of the one subscription subscribe gives the fake relay.
const inboxEndpoint = "synthetic-endpoint"

// reasonRaised is the reason of the log line a notice writes when the router raises it as an alert in the inbox.
const reasonRaised = "raised"

// subscribe gives the fake relay one push subscription, so the inbox publishes each alert it raises to it.
func (f *inboxFixture) subscribe() {
	f.relay.SetSubscriptions([]push.Subscription{{Endpoint: inboxEndpoint}})
}

// publishes waits for the inbox's publish attempts in flight, and returns each publish the fake relay recorded.
func (f *inboxFixture) publishes() []alertinboxtest.PublishAttempt {
	f.inbox.Wait()
	return f.relay.Publishes()
}

// wantPublishes fails the test unless the inbox published each alert with ids once, and no other alert.
func (f *inboxFixture) wantPublishes(ids ...string) {
	f.t.Helper()
	attempts := f.publishes()
	got := make([]string, 0, len(attempts))
	for _, p := range attempts {
		got = append(got, p.Notification.ID)
	}
	want := slices.Clone(ids)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		f.t.Errorf("published alerts = %v, want %v", got, want)
	}
}

// wantClears fails the test unless the relay was sent a clear of each alert with ids once, and of no other alert.
func (f *inboxFixture) wantClears(ids ...string) {
	f.t.Helper()
	clears := f.relay.Clears()
	got := make([]string, 0, len(clears))
	for _, c := range clears {
		got = append(got, c.Clear.ID)
	}
	want := slices.Clone(ids)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		f.t.Errorf("cleared alerts sent to the relay = %v, want %v", got, want)
	}
}

// openAlerts returns the open alerts of the store.
func (f *inboxFixture) openAlerts() []store.AlertRow {
	f.t.Helper()
	open, err := f.store.OpenAlerts(f.t.Context())
	if err != nil {
		f.t.Fatalf("list open alerts: %v", err)
	}
	return open
}

// openAlertIDs returns the ids of the open alerts of key.
func (f *inboxFixture) openAlertIDs(key store.NoticeHistoryKey) []string {
	f.t.Helper()
	var ids []string
	for _, row := range f.openAlerts() {
		if row.Key == key {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

// queuedAlertsOf returns how many alert items for the alert id each device was queued, by device.
func (f *inboxFixture) queuedAlertsOf(id string) map[string]int {
	counts := map[string]int{}
	for _, q := range f.queue.Items() {
		if q.Item.Kind == clientinbox.ItemAlert && q.Item.Item == id {
			counts[q.Item.Device]++
		}
	}
	return counts
}

// wantQueuedOnce fails unless the alert id was queued exactly once to each of the two devices.
func (f *inboxFixture) wantQueuedOnce(id string) {
	f.t.Helper()
	want := map[string]int{inboxDeviceA: 1, inboxDeviceB: 1}
	if got := f.queuedAlertsOf(id); !maps.Equal(got, want) {
		f.t.Errorf("alert %s queued %v, want once to each device %v", id, got, want)
	}
}

// inboxSessionNotice returns the waiting notice of session, built as enginehost rebuilds it from its source. The
// source is the notice's own, so the router stores it with the notice and a restart restores it.
func inboxSessionNotice(t *testing.T, session string) route.Notice {
	t.Helper()
	data, err := json.Marshal(enginehost.Notice{Session: session, Dir: inboxDir, State: "waiting", Body: inboxQuestion})
	if err != nil {
		t.Fatalf("encode session source: %v", err)
	}
	n, err := enginehost.RestoreNotice(t.Context(), data, paneClock)
	if err != nil {
		t.Fatalf("build session notice: %v", err)
	}
	n.Source = route.Source{Kind: enginehost.SessionSource, Data: data}
	return n
}

// pendingAlertID returns the alert id the pending row of session's notice keeps. It fails the test when no row holds
// it.
func pendingAlertID(t *testing.T, st *store.Store, session string) string {
	t.Helper()
	rows, err := st.Notices(t.Context())
	if err != nil {
		t.Fatalf("list notice rows: %v", err)
	}
	for _, row := range rows {
		if row.Session == session {
			return row.AlertID
		}
	}
	t.Fatalf("no pending row for session %s", session)
	return ""
}

// postAlertmanager posts the Alertmanager webhook body to webhook, and fails the test unless the webhook accepts it.
func postAlertmanager(t *testing.T, webhook *alerts.Webhook) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/alerts", strings.NewReader(alertsWiringBody))
	webhook.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /alerts status = %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestAlertEntersInbox routes a pane, a session, an epic and an Alertmanager notice through the router serve builds
// with an inbox. Each makes one open alert, queued once to each of the owner's two devices. A session's notice held on
// a viewed key then survives a restart of the router on the store: the restart keeps its alert id, and the router
// raises the notice under that id once the key is no longer viewed.
func TestAlertEntersInbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newInboxFixture(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	webhook := alerts.New()
	router := f.router(f.clock, webhook)
	router.Attach(ctx, f.store)

	router.Notify(ctx, viewNotice(inboxPaneKey()))
	router.Notify(ctx, inboxSessionNotice(t, inboxSessionA))
	router.Notify(ctx, viewNotice(notice.Key{Epic: inboxEpic}))
	postAlertmanager(t, webhook)
	router.Wait()

	wantKeys := []store.NoticeHistoryKey{
		{Host: inboxHost, Pane: inboxPane}, {Session: inboxSessionA}, {Epic: inboxEpic}, {Alert: alertsWiringName},
	}
	if open := f.openAlerts(); len(open) != len(wantKeys) {
		t.Errorf("open alerts = %d, want %d: one for each routed notice", len(open), len(wantKeys))
	}
	for _, key := range wantKeys {
		ids := f.openAlertIDs(key)
		if len(ids) != 1 {
			t.Errorf("open alerts of %+v = %v, want one", key, ids)
			continue
		}
		f.wantQueuedOnce(ids[0])
	}

	// The viewed key holds the session's notice, so it stays pending in its row, with its alert id, until the key is no
	// longer viewed.
	f.viewing.noteFrom(inboxHost, paneClock, protocol.ViewKey{Session: inboxSessionB})
	router.Notify(ctx, inboxSessionNotice(t, inboxSessionB))
	router.Wait()
	id := pendingAlertID(t, f.store, inboxSessionB)
	router.Close()

	restarted := f.router(f.clock, nil)
	restarted.Attach(ctx, f.store)
	restarted.Wait()
	if got := pendingAlertID(t, f.store, inboxSessionB); got != id {
		t.Errorf("pending alert id after the restart = %q, want the id it had, %q", got, id)
	}
	f.viewing.noteFrom(inboxHost, paneClock, protocol.ViewKey{})
	f.clock.fire(t, route.WatchRecheck)
	restarted.Wait()

	if got := f.openAlertIDs(store.NoticeHistoryKey{Session: inboxSessionB}); !slices.Equal(got, []string{id}) {
		t.Errorf("open alerts of the restarted session = %v, want only %q", got, id)
	}
	f.wantQueuedOnce(id)
}

// TestNoticesCallsReadAlerts checks that the four Notices calls answer from the alerts of the inbox, through the
// PageNotices serve builds with one: Watch shows the open alerts on pages, List lists the alert history, Seen clears
// the alerts of the key it names, and ReadAll clears every open alert.
func TestNoticesCallsReadAlerts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newInboxFixture(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	router := f.router(f.clock, nil)
	router.Attach(ctx, f.store)
	notices, err := controllerPageNotices(f.pages, router, f.inbox, inboxHost, f.clock.Now, noticeHostEnv(t, ""))
	if err != nil {
		t.Fatalf("page notices: %v", err)
	}

	router.Notify(ctx, viewNotice(inboxPaneKey()))
	router.Notify(ctx, inboxSessionNotice(t, inboxSessionA))
	router.Wait()
	paneIDs := f.openAlertIDs(store.NoticeHistoryKey{Host: inboxHost, Pane: inboxPane})
	if len(paneIDs) != 1 {
		t.Fatalf("open alerts of the pane = %v, want one", paneIDs)
	}

	shown, _, stop := notices.Watch()
	defer stop()
	wantShown := map[notice.Key]bool{inboxPaneKey(): true, {Session: inboxSessionA}: true}
	gotShown := map[notice.Key]bool{}
	for _, n := range shown {
		gotShown[n.Key] = true
	}
	if !maps.Equal(gotShown, wantShown) {
		t.Errorf("shown on pages = %v, want the open alerts %v", gotShown, wantShown)
	}

	history, err := notices.List(ctx)
	if err != nil {
		t.Fatalf("list notices: %v", err)
	}
	gotKeys := map[store.NoticeHistoryKey]bool{}
	for _, row := range history {
		gotKeys[row.Key] = true
	}
	if len(history) != 2 || !gotKeys[store.NoticeHistoryKey{Host: inboxHost, Pane: inboxPane}] ||
		!gotKeys[store.NoticeHistoryKey{Session: inboxSessionA}] {
		t.Errorf("notice history = %+v, want the two alerts", history)
	}

	notices.Seen(ctx, inboxPaneKey())
	if got := f.openAlertIDs(store.NoticeHistoryKey{Host: inboxHost, Pane: inboxPane}); len(got) != 0 {
		t.Errorf("open alerts of the pane after Seen = %v, want none", got)
	}
	if cleared, err := f.store.Alert(ctx, paneIDs[0]); err != nil || cleared.ClearedReason != "seen" {
		t.Errorf("pane alert after Seen = %+v, %v; want cleared as seen", cleared, err)
	}

	router.Notify(ctx, viewNotice(notice.Key{Epic: inboxEpic}))
	router.Wait()
	if err := notices.ReadAll(ctx); err != nil {
		t.Fatalf("read all notices: %v", err)
	}
	if open := f.openAlerts(); len(open) != 0 {
		t.Errorf("open alerts after ReadAll = %+v, want none", open)
	}
}

// TestDeskStreamUnchanged routes a waiting pane notice to the desk stream and checks the line the stream sends for it:
// the same kind, host, state, title and body it has always carried, with no quiet flag.
func TestDeskStreamUnchanged(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newInboxFixture(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	desk := deskstream.NewHub(inboxHost, slog.New(slog.DiscardHandler))
	t.Cleanup(desk.Close)
	sub := desk.Subscribe()
	t.Cleanup(sub.Close)
	router := f.router(desk, nil)
	router.Attach(ctx, f.store)

	router.Notify(ctx, viewNotice(inboxPaneKey()))
	router.Wait()
	// The hello line comes first, then the routed notice's line. The notice's line is queued before Wait returns.
	select {
	case <-sub.Lines():
	default:
		t.Fatal("no hello line on the desk stream")
	}
	var raw []byte
	select {
	case raw = <-sub.Lines():
	default:
		t.Fatal("no notice line on the desk stream")
	}
	want := deskstream.Line{
		Kind: deskstream.KindNotice, Host: inboxHost, State: string(protocol.StateWaiting),
		Title: "synthetic title", Body: "synthetic body",
	}
	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("encode the expected line: %v", err)
	}
	if string(raw) != string(wantRaw)+"\n" {
		t.Errorf("desk line = %q, want %q", raw, string(wantRaw)+"\n")
	}
}
