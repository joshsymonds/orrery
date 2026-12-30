package main

import (
	"cmp"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/enginehost"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/route"
	"github.com/joshsymonds/vada/internal/store"
)

// Synthetic values only. The controller and the two hosts each run a pane %3, so the notices of the three must stay
// apart by host.
const (
	noticeHostController = "synthetic-controller"
	noticeHostA          = "synthetic-host-a"
	noticeHostB          = "synthetic-host-b"
	noticeHostPane       = "%3"
	noticeHostCwd        = "/synthetic/project"
	noticeHostProject    = "project"
	noticeHostStart      = int64(1_800_000_000)
	// inboxEndpoint is the one push endpoint the inbox tests subscribe, so each alert is published to it once.
	inboxEndpoint = "https://synthetic.example/push"
)

// noticeHostPush is the part of a push a notice host test checks: the host and pane the push names, and its text.
type noticeHostPush struct {
	host, pane, project string
	state               protocol.State
	summary, label      string
	question            string
}

// remoteEvent returns the event of host's pane %3 moving from one state to another, with the facts of its update. Its
// snapshot's texts name host, so each host's notice can be told from the other's.
func remoteEvent(host string, from, to protocol.State) node.PaneEvent {
	return node.PaneEvent{
		Pane: &node.PaneSnapshot{
			Server:  "-L synthetic-server",
			Pane:    noticeHostPane,
			ID:      "synthetic-id-" + host,
			Session: "synthetic-session-" + host,
			Window:  2,
			Fields: store.Fields{
				State:    string(to),
				Summary:  "synthetic summary of " + host,
				Label:    "synthetic label of " + host,
				Question: "synthetic question of " + host,
			},
		},
		Transition: &node.PaneTransition{From: from, To: to, Cwd: noticeHostCwd},
	}
}

// waitingDesk is the desk notice of the waiting pane %3 on host, as its snapshot builds it.
func waitingDesk(host string) deskstream.Notice {
	return deskstream.Notice{
		State: string(protocol.StateWaiting),
		Title: deskstream.PaneTitle(noticeHostProject, "synthetic-session-"+host, 2),
		Body:  "synthetic question of " + host,
	}
}

// waitingPush is the push of the waiting pane %3 on host, as its snapshot builds it.
func waitingPush(host string) noticeHostPush {
	return noticeHostPush{
		host:     host,
		pane:     noticeHostPane,
		project:  noticeHostProject,
		state:    protocol.StateWaiting,
		summary:  "synthetic summary of " + host,
		label:    "synthetic label of " + host,
		question: "synthetic question of " + host,
	}
}

// viewPush is the push viewNotice builds for the controller's pane %3: its state and summary, and no project or texts.
func viewPush() noticeHostPush {
	return noticeHostPush{
		host: noticeHostController, pane: noticeHostPane, state: protocol.StateWaiting, summary: "synthetic summary",
	}
}

// subscribedInbox returns the inbox fixture over st, as newInboxFixture builds it, with one push subscription, so each
// alert the inbox raises is published to it once.
func subscribedInbox(t *testing.T, st *store.Store) *inboxFixture {
	t.Helper()
	f := newInboxFixture(t, st)
	f.relay.SetSubscriptions([]push.Subscription{{Endpoint: inboxEndpoint}})
	return f
}

// newInboxHostRelay returns the controller's relay for the notice host tests over the inbox f holds: newNoticeHostRelay's
// router with f's inbox as its Config.Inbox and no phone, so each notice is raised as an alert. Its clock and desk are
// f's clock. The router is closed when the test ends.
func newInboxHostRelay(t *testing.T, f *inboxFixture) *relay {
	t.Helper()
	hub := newRelay(route.Config{
		Host:       noticeHostController,
		Now:        f.clock.Now,
		After:      f.clock.After,
		StoreAfter: f.clock.After,
		Desk:       f.clock,
		Log:        f.clock,
		Logger:     slog.New(slog.DiscardHandler),
		Inbox:      f.inbox,
	}, &relay{
		controllerName: noticeHostController, reads: newReadTimes(), views: newDoneViews(),
		logger: slog.New(slog.DiscardHandler), now: f.clock.Now,
	})
	t.Cleanup(hub.router.Close)
	return hub
}

// wantDesk asserts the desk notices the sinks posted. Notices that route at once decide on their own goroutines, so
// their posts come in no fixed order, and the posts are compared sorted by body.
func wantDesk(t *testing.T, sinks *paneSinks, want ...deskstream.Notice) {
	t.Helper()
	sinks.mu.Lock()
	got := slices.Clone(sinks.posts)
	sinks.mu.Unlock()
	byBody := func(a, b deskstream.Notice) int { return strings.Compare(a.Body, b.Body) }
	slices.SortFunc(got, byBody)
	slices.SortFunc(want, byBody)
	if !slices.Equal(got, want) {
		t.Errorf("desk posts = %+v, want %+v", got, want)
	}
}

// wantInboxPushes asserts the pushes the relay of f published, once the inbox's publishes have finished. Each push's
// time is the clock's, and is not compared. The publishes run on their own goroutines, so the pushes are compared
// sorted by host, pane and summary, not in the order they were raised.
func wantInboxPushes(t *testing.T, f *inboxFixture, want ...noticeHostPush) {
	t.Helper()
	f.inbox.Wait()
	attempts := f.relay.Publishes()
	got := make([]noticeHostPush, 0, len(attempts))
	for _, attempt := range attempts {
		note := attempt.Notification
		got = append(got, noticeHostPush{
			host: note.Host, pane: note.Pane, project: note.Project, state: note.State,
			summary: note.Summary, label: note.Label, question: note.Question,
		})
	}
	byText := func(a, b noticeHostPush) int {
		return cmp.Or(
			strings.Compare(a.host, b.host),
			strings.Compare(a.pane, b.pane),
			strings.Compare(a.summary, b.summary),
		)
	}
	slices.SortFunc(got, byText)
	slices.SortFunc(want, byText)
	if !slices.Equal(got, want) {
		t.Errorf("published pushes = %+v, want %+v", got, want)
	}
}

// wantInboxClears asserts the clears the relay of f sent, in order, by the host, pane and seen time each names.
func wantInboxClears(t *testing.T, f *inboxFixture, want ...push.Clear) {
	t.Helper()
	f.inbox.Wait()
	clears := f.relay.Clears()
	got := make([]push.Clear, 0, len(clears))
	for _, attempt := range clears {
		got = append(got, push.Clear{Host: attempt.Clear.Host, Pane: attempt.Clear.Pane, Seen: attempt.Clear.Seen})
	}
	if !slices.Equal(got, want) {
		t.Errorf("cleared pushes = %+v, want %+v", got, want)
	}
}

// noticeHostLine is the line the controller writes for a waiting pane %3 notice, at the fake clock's start, routed as
// routed with reason.
func noticeHostLine(routed, reason string) route.Line {
	return route.Line{
		Time: paneClock, Host: noticeHostController, Pane: noticeHostPane, State: string(protocol.StateWaiting),
		Route: routed, Reason: reason,
	}
}

// wantLines asserts the lines the sinks recorded, in order.
func wantLines(t *testing.T, sinks *paneSinks, want ...route.Line) {
	t.Helper()
	sinks.mu.Lock()
	got := slices.Clone(sinks.lines)
	sinks.mu.Unlock()
	if !slices.Equal(got, want) {
		t.Errorf("lines = %+v, want %+v", got, want)
	}
}

// TestNoticeHostTwoPanes checks that the waiting pane %3 on host a and the waiting pane %3 on host b are two alerts
// apart. A change of a's pane ends a's notice alone and leaves b's alert open, and a seen mark of b clears b's alert
// alone, so a's alert is not cleared.
func TestNoticeHostTwoPanes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "vada.db")))
	sinks := f.clock
	hub := newInboxHostRelay(t, f)

	// Each waiting pane is raised as it waits, so its alert is open and its push is published, one after the other.
	hub.observeRemote(ctx, noticeHostA, remoteEvent(noticeHostA, protocol.StateWorking, protocol.StateWaiting))
	hub.router.Wait()
	hub.observeRemote(ctx, noticeHostB, remoteEvent(noticeHostB, protocol.StateWorking, protocol.StateWaiting))
	hub.router.Wait()
	wantDesk(t, sinks, waitingDesk(noticeHostA), waitingDesk(noticeHostB))
	wantInboxPushes(t, f, waitingPush(noticeHostA), waitingPush(noticeHostB))
	aKey := store.NoticeHistoryKey{Host: noticeHostA, Pane: noticeHostPane}
	bKey := store.NoticeHistoryKey{Host: noticeHostB, Pane: noticeHostPane}
	if got := f.openAlertIDs(aKey); len(got) != 1 {
		t.Fatalf("open alerts of host a's pane = %v, want one", got)
	}
	if got := f.openAlertIDs(bKey); len(got) != 1 {
		t.Fatalf("open alerts of host b's pane = %v, want one", got)
	}

	// a's pane starts working, which ends a's notice alone. b's alert is still open.
	hub.observeRemote(ctx, noticeHostA, remoteEvent(noticeHostA, protocol.StateWaiting, protocol.StateWorking))
	hub.router.Wait()
	if got := f.openAlertIDs(bKey); len(got) != 1 {
		t.Errorf("open alerts of host b's pane after a's change = %v, want its one alert", got)
	}

	// A seen mark of b's pane clears b's alert and its push alone.
	seen := sinks.Now().Unix()
	hub.router.Seen(ctx, notice.Key{Pane: noticeHostPane, Host: noticeHostB}, seen)
	hub.router.Wait()
	wantInboxClears(t, f, push.Clear{Host: noticeHostB, Pane: noticeHostPane, Seen: seen})
	if got := f.openAlertIDs(aKey); len(got) != 1 {
		t.Errorf("open alerts of host a's pane after b's seen = %v, want its one alert: a's push is not cleared", got)
	}
	if got := f.openAlertIDs(bKey); len(got) != 0 {
		t.Errorf("open alerts of host b's pane after its seen = %v, want none", got)
	}
	wantLines(t, sinks,
		noticeHostLine(route.Inbox, "raised"),
		noticeHostLine(route.Inbox, "raised"),
		noticeHostLine(route.None, "changed"),
		noticeHostLine(route.None, "seen"),
	)
}

// TestNoticeHostPaneOnlyReports checks that a seen or read report of the controller's node naming %3 alone touches only
// the controller's %3. Its seen report ends the controller's alert and leaves the alert of %3 on host a open, and its
// read time is kept for the controller's %3 alone.
func TestNoticeHostPaneOnlyReports(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "vada.db")))
	sinks := f.clock
	hub := newInboxHostRelay(t, f)
	controller := notice.Key{Pane: noticeHostPane, Host: noticeHostController}
	hostA := notice.Key{Pane: noticeHostPane, Host: noticeHostA}

	hub.router.Notify(ctx, viewNotice(controller))
	hub.router.Wait()
	hub.observeRemote(ctx, noticeHostA, remoteEvent(noticeHostA, protocol.StateWorking, protocol.StateWaiting))
	hub.router.Wait()
	wantInboxPushes(t, f, viewPush(), waitingPush(noticeHostA))
	if got := f.openAlertIDs(store.NoticeHistoryKey(controller)); len(got) != 1 {
		t.Fatalf("open alerts of the controller's %s = %v, want one", noticeHostPane, got)
	}
	if got := f.openAlertIDs(store.NoticeHistoryKey(hostA)); len(got) != 1 {
		t.Fatalf("open alerts of host %s's %s = %v, want one", noticeHostA, noticeHostPane, got)
	}

	hub.router.Seen(ctx, controller, noticeHostStart)
	hub.router.Wait()
	if got := f.openAlertIDs(store.NoticeHistoryKey(controller)); len(got) != 0 {
		t.Errorf("open alerts of the controller's %s after the seen report = %v, want none", noticeHostPane, got)
	}
	if got := f.openAlertIDs(store.NoticeHistoryKey(hostA)); len(got) != 1 {
		t.Errorf(
			"open alerts of host %s's %s after the seen report = %v, want its one alert",
			noticeHostA,
			noticeHostPane,
			got,
		)
	}
	wantInboxClears(t, f, push.Clear{Host: noticeHostController, Pane: noticeHostPane, Seen: noticeHostStart})

	now := sinks.Now()
	fleetReports{reads: hub.reads}.Read(ctx, controller, now.Unix())
	if !hub.reads.recent(controller, now) {
		t.Errorf("read time of the controller's %s is not kept", noticeHostPane)
	}
	if hub.reads.recent(hostA, now) {
		t.Errorf("the read report of %s was kept for host %s's %s", noticeHostPane, noticeHostA, noticeHostPane)
	}
}

// A queued report can reach the controller after the pane changes hands in the same second.
func TestNoticeHostDelayedSeenAfterPaneReuse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "vada.db")))
	hub := newInboxHostRelay(t, f)
	srv := httptest.NewServer(enginehost.NewHandler(enginehost.ServeConfig{
		Fleet: &enginehost.Fleet{Router: hub.router},
	}))
	t.Cleanup(srv.Close)
	client := fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
	key := store.NoticeHistoryKey{Host: noticeHostController, Pane: noticeHostPane}
	report := func(session string) {
		t.Helper()
		req := connect.NewRequest(&fleetv1.ReportSeenRequest{
			Pane: key.Pane, ExpectedSession: session, Seen: paneClock,
		})
		req.Header().Set(protocol.HeaderHost, key.Host)
		if _, err := client.ReportSeen(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	event := remoteEvent(key.Host, protocol.StateWorking, protocol.StateWaiting)
	newer := *event.Pane
	newer.ID = "subsequent-owner"
	newer.Fields.Question = "unrelated question"
	hub.panes = everyHostPanes{snapshot: newer}
	hub.observeRemote(ctx, key.Host, event)
	hub.router.Wait()
	wantInboxPushes(t, f, waitingPush(key.Host))
	open := f.openAlertIDs(key)
	if len(open) != 1 {
		t.Fatalf("replacement alerts = %v, want one", open)
	}
	raised := noticeHostLine(route.Inbox, "raised")
	report("former-owner")
	if got := f.openAlertIDs(key); !slices.Equal(got, open) {
		t.Errorf("former owner's report changed replacement alerts from %v to %v", open, got)
	}
	wantLines(t, f.clock, raised)
	wantInboxClears(t, f)
	report(event.Pane.ID)
	if got := f.openAlertIDs(key); len(got) != 0 {
		t.Errorf("replacement alerts after matching report = %v, want none", got)
	}
	wantLines(t, f.clock, raised, noticeHostLine(route.None, "seen"))
	wantInboxClears(t, f, push.Clear{Host: key.Host, Pane: key.Pane, Seen: paneClock})
}
