package main

import (
	"cmp"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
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
		orrery: noticeHostController, reads: newReadTimes(), views: newDoneViews(),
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

// wantPushes asserts the pushes sender recorded, in order. Each push's time is the clock's, and is not compared.
func wantPushes(t *testing.T, sender *recordSender, want ...noticeHostPush) {
	t.Helper()
	sender.mu.Lock()
	defer sender.mu.Unlock()
	got := make([]noticeHostPush, 0, len(sender.pushes))
	for _, note := range sender.pushes {
		got = append(got, noticeHostPush{
			host: note.Host, pane: note.Pane, project: note.Project, state: note.State,
			summary: note.Summary, label: note.Label, question: note.Question,
		})
	}
	if !slices.Equal(got, want) {
		t.Errorf("pushes = %+v, want %+v", got, want)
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
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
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
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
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

// noticeHostsWithA is a hosts file that lists one other host, noticeHostA.
const noticeHostsWithA = `[[hosts]]
name = "` + noticeHostA + `"
address = "synthetic-host-a.example:7443"
`

// noticeHostEnv returns the getenv that locates a hosts file under a temp dir: a file holding contents, or no file when
// contents is empty.
func noticeHostEnv(t *testing.T, contents string) func(string) string {
	t.Helper()
	config := t.TempDir()
	if contents != "" {
		dir := filepath.Join(config, "orrery")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("make hosts directory: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(contents), 0o600); err != nil {
			t.Fatalf("write hosts file: %v", err)
		}
	}
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
}

// TestNoticeHostHostlessSeenNoHostsFile checks that a seen report naming the pane %3 and no host is the controller's
// own pane, while the hosts file lists no other host. It ends the controller's pending notice, clears its alert and its
// push, and writes its seen line. It checks a missing hosts file and one that lists no host alike.
func TestNoticeHostHostlessSeenNoHostsFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, hostsFile string }{
		{name: "no hosts.toml"},
		{name: "a hosts.toml that lists no host", hostsFile: `name = "` + noticeHostController + `"` + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
			f := subscribedInbox(t, st)
			hub := newInboxHostRelay(t, f)
			hub.router.Attach(ctx, st)
			controller := notice.Key{Pane: noticeHostPane, Host: noticeHostController}

			// The controller's %3 is raised once: its alert is open and its push is published.
			hub.router.Notify(ctx, viewNotice(controller))
			hub.router.Wait()
			wantInboxPushes(t, f, viewPush())
			if got := f.openAlertIDs(store.NoticeHistoryKey(controller)); len(got) != 1 {
				t.Fatalf("open alerts of the controller's %s = %v, want one", noticeHostPane, got)
			}

			pageNotices, err := controllerPageNotices(
				f.pages, hub.router, f.inbox, noticeHostController, f.clock.Now, noticeHostEnv(t, tc.hostsFile),
			)
			if err != nil {
				t.Fatalf("page notices: %v", err)
			}
			seen := f.clock.Now().Unix()
			pageNotices.Seen(ctx, notice.Key{Pane: noticeHostPane})
			hub.router.Wait()

			if got := f.openAlertIDs(store.NoticeHistoryKey(controller)); len(got) != 0 {
				t.Errorf("open alerts of the controller's %s after the seen = %v, want none", noticeHostPane, got)
			}
			wantInboxClears(t, f, push.Clear{Host: noticeHostController, Pane: noticeHostPane, Seen: seen})
			wantLines(t, f.clock,
				noticeHostLine(route.Inbox, "raised"),
				noticeHostLine(route.None, "seen"),
			)
		})
	}
}

// TestNoticeHostHostlessSeenOtherHostListed checks that a seen report naming the pane %3 and no host is dropped once
// the hosts file lists another host. The controller's %3, host a's %3 and the probe each hold an alert, and the report
// leaves all three open, clears nothing and writes no line. A notice under the bare key %3 is a probe: were the report
// passed on as it came, it would end that notice.
func TestNoticeHostHostlessSeenOtherHostListed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := subscribedInbox(t, st)
	hub := newInboxHostRelay(t, f)
	hub.router.Attach(ctx, st)
	controller := notice.Key{Pane: noticeHostPane, Host: noticeHostController}
	hostA := notice.Key{Pane: noticeHostPane, Host: noticeHostA}
	probe := notice.Key{Pane: noticeHostPane}

	hub.router.Notify(ctx, viewNotice(controller))
	hub.router.Wait()
	hub.observeRemote(ctx, noticeHostA, remoteEvent(noticeHostA, protocol.StateWorking, protocol.StateWaiting))
	hub.router.Wait()
	hub.router.Notify(ctx, viewNotice(probe))
	hub.router.Wait()
	wantInboxPushes(t, f, viewPush(), waitingPush(noticeHostA), viewPush())
	for _, key := range []notice.Key{controller, hostA, probe} {
		if got := f.openAlertIDs(store.NoticeHistoryKey(key)); len(got) != 1 {
			t.Fatalf("open alerts of %+v = %v, want one", key, got)
		}
	}

	pageNotices, err := controllerPageNotices(
		f.pages, hub.router, f.inbox, noticeHostController, f.clock.Now, noticeHostEnv(t, noticeHostsWithA),
	)
	if err != nil {
		t.Fatalf("page notices: %v", err)
	}
	pageNotices.Seen(ctx, notice.Key{Pane: noticeHostPane})
	hub.router.Wait()

	wantInboxClears(t, f)
	for _, key := range []notice.Key{controller, hostA, probe} {
		if got := f.openAlertIDs(store.NoticeHistoryKey(key)); len(got) != 1 {
			t.Errorf("open alerts of %+v after the seen = %v, want its one alert", key, got)
		}
	}
	wantLines(t, f.clock,
		noticeHostLine(route.Inbox, "raised"),
		noticeHostLine(route.Inbox, "raised"),
		noticeHostLine(route.Inbox, "raised"),
	)
}
