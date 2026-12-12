package main

import (
	"log/slog"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values for the standing notice tests. The host, the causes and the words are invented.
const (
	standingHost       = "standing-host"
	standingCause      = "queue starved"
	standingOtherCause = "capture past forecast"
	standingBoard      = "\nBoard of host standing-host, read at 2026-12-11T10:00:00Z.\n"
)

// standingFixture is a warden's owner over the alert inbox and the router serve builds, on a real store. The inbox has
// one push subscription and no device in the foreground, so each alert it raises is published at once.
type standingFixture struct {
	*inboxFixture

	owner  wardenOwner
	warden string
	wait   func()
}

// newStandingFixture returns the fixture, with no notice of the warden standing.
func newStandingFixture(t *testing.T) *standingFixture {
	t.Helper()
	f := newInboxFixture(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	f.subscribe()
	router := f.router(f.clock, nil)
	router.Attach(t.Context(), f.store)
	return &standingFixture{
		inboxFixture: f,
		owner:        wardenOwner{router: router, alerts: f.inbox, logger: slog.New(slog.DiscardHandler)},
		warden:       enginehost.QueueWardenName(standingHost),
		wait:         router.Wait,
	}
}

// tell tells the owner words under cause, waits for the router, and returns whether the owner was alerted.
func (f *standingFixture) tell(cause, words string) bool {
	alerted := f.owner.Tell(f.t.Context(), f.warden, cause, words+standingBoard)
	f.wait()
	return alerted
}

// openID returns the id of the warden's one open alert, failing the test unless exactly one is open.
func (f *standingFixture) openID() string {
	f.t.Helper()
	ids := f.openAlertIDs(store.NoticeHistoryKey{Alert: f.warden})
	if len(ids) != 1 {
		f.t.Fatalf("open alerts of %s = %v, want one", f.warden, ids)
	}
	return ids[0]
}

// alert returns the stored alert id.
func (f *standingFixture) alert(id string) store.AlertRow {
	f.t.Helper()
	row, err := f.store.Alert(f.t.Context(), id)
	if err != nil {
		f.t.Fatalf("read alert %s: %v", id, err)
	}
	return row
}

// deskPosts returns how many notices the desk was posted.
func (f *standingFixture) deskPosts() int {
	f.clock.mu.Lock()
	defer f.clock.mu.Unlock()
	return len(f.clock.posts)
}

// TestWardenTellOfStandingCauseChangesNoticeWithoutPush checks the tells of one warden through the alert inbox. The first
// tell under a cause raises one alert, titled with the warden and the cause, and publishes it once. A tell under that
// cause again changes the alert's body in place and queues it to each device as changed: it raises no alert, publishes
// nothing and posts nothing to the desk. A tell under another cause raises a new alert, which supersedes the first and
// is published once.
func TestWardenTellOfStandingCauseChangesNoticeWithoutPush(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	if told, standing := f.owner.Told(t.Context(), f.warden); standing {
		t.Fatalf("a notice stands before any tell: %+v", told)
	}

	if !f.tell(standingCause, "req-1 has waited an hour with nothing running") {
		t.Errorf("the first tell under %q did not alert the owner", standingCause)
	}
	first := f.openID()
	f.wantPublishes(first)
	f.wantQueuedOnce(first)
	told, standing := f.owner.Told(t.Context(), f.warden)
	wantText := "req-1 has waited an hour with nothing running" + standingBoard
	if !standing || told.Cause != standingCause || told.Text != wantText || !told.At.Equal(time.Unix(paneClock, 0)) {
		t.Errorf("standing notice = %+v, %v; want cause %q, text %q, told at %d",
			told, standing, standingCause, wantText, paneClock)
	}
	if row := f.alert(first); row.Title != f.warden+": "+standingCause || row.State != firing {
		t.Errorf("alert = title %q, state %q; want the warden and its cause, firing", row.Title, row.State)
	}

	if f.tell(standingCause, "req-1 has now waited two hours") {
		t.Errorf("a repeat tell under %q alerted the owner", standingCause)
	}
	if got := f.openID(); got != first {
		t.Errorf("open alert after the repeat = %s, want the standing alert %s", got, first)
	}
	if row := f.alert(first); row.Body != "req-1 has now waited two hours"+standingBoard {
		t.Errorf("standing alert's body after the repeat = %q, want the repeat's words", row.Body)
	}
	f.wantPublishes(first)
	if got, want := f.queuedAlertsOf(
		first,
	), (map[string]int{inboxDeviceA: 2, inboxDeviceB: 2}); !maps.Equal(
		got,
		want,
	) {
		t.Errorf("standing alert queued %v, want %v: raised once and changed once to each device", got, want)
	}
	if got := f.deskPosts(); got != 1 {
		t.Errorf("desk was posted %d notices, want the one the first tell made", got)
	}

	if !f.tell(standingOtherCause, "cap-7 has run three times its forecast") {
		t.Errorf("a tell under the new cause %q did not alert the owner", standingOtherCause)
	}
	second := f.openID()
	if second == first {
		t.Fatalf("the new cause kept alert %s, want a new alert", first)
	}
	if row := f.alert(first); row.ClearedReason != "superseded" {
		t.Errorf("first alert cleared as %q, want superseded", row.ClearedReason)
	}
	f.wantPublishes(first, second)
	if told, standing := f.owner.Told(t.Context(), f.warden); !standing || told.Cause != standingOtherCause {
		t.Errorf("standing notice after the new cause = %+v, %v; want cause %q", told, standing, standingOtherCause)
	}
}

// TestWardenClearAlertsOwnerOnce checks that clearing a warden's standing notice raises one resolved alert under the
// standing cause, published once, after which no notice stands: a second clear raises nothing, and a tell under the
// cleared cause alerts the owner again.
func TestWardenClearAlertsOwnerOnce(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	if f.owner.Clear(t.Context(), f.warden, "Cleared: nothing stood"+standingBoard) {
		t.Errorf("a clear with no notice standing reported one")
	}
	f.wait()
	f.wantPublishes()

	f.tell(standingCause, "req-1 has waited an hour with nothing running")
	first := f.openID()
	f.wantPublishes(first)
	if !f.owner.Clear(t.Context(), f.warden, "Cleared: req-1 was granted"+standingBoard) {
		t.Errorf("a clear of the standing notice reported none")
	}
	f.wait()
	cleared := f.openID()
	row := f.alert(cleared)
	if cleared == first || row.State != resolved || row.Title != f.warden+": "+standingCause+", cleared" ||
		row.Body != "Cleared: req-1 was granted"+standingBoard {
		t.Errorf("alert after the clear = %+v, want a new resolved alert titled as %q cleared, with the clear's words",
			row, standingCause)
	}
	f.wantPublishes(first, cleared)
	if told, standing := f.owner.Told(t.Context(), f.warden); standing {
		t.Errorf("a notice stands after the clear: %+v", told)
	}

	if f.owner.Clear(t.Context(), f.warden, "Cleared: again"+standingBoard) {
		t.Errorf("a second clear reported a standing notice")
	}
	f.wait()
	f.wantPublishes(first, cleared)

	if !f.tell(standingCause, "req-9 has waited an hour with nothing running") {
		t.Errorf("a tell under the cleared cause did not alert the owner")
	}
	f.wantPublishes(first, cleared, f.openID())
}

// TestWardenStandingNoticeOutlivesSeen checks that a standing notice the owner has seen still stands: its alert is
// cleared as seen, and a repeat tell under its cause changes its body and alerts no one, on no device.
func TestWardenStandingNoticeOutlivesSeen(t *testing.T) {
	t.Parallel()
	f := newStandingFixture(t)
	f.tell(standingCause, "req-1 has waited an hour with nothing running")
	first := f.openID()
	f.wantPublishes(first)
	f.owner.router.Seen(t.Context(), notice.Key{Alert: f.warden}, paneClock)
	f.wait()
	if row := f.alert(first); row.ClearedReason != "seen" {
		t.Fatalf("alert after it was seen cleared as %q, want seen", row.ClearedReason)
	}

	if f.tell(standingCause, "req-1 has now waited two hours") {
		t.Errorf("a repeat tell under a seen cause alerted the owner")
	}
	if ids := f.openAlertIDs(store.NoticeHistoryKey{Alert: f.warden}); len(ids) != 0 {
		t.Errorf("open alerts after the repeat = %v, want none: the seen alert stays cleared", ids)
	}
	if row := f.alert(first); row.Body != "req-1 has now waited two hours"+standingBoard {
		t.Errorf("seen alert's body after the repeat = %q, want the repeat's words", row.Body)
	}
	f.wantPublishes(first)
	f.wantQueuedOnce(first)
}
