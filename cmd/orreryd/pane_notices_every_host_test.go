package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// everyHosts returns the two hosts each test drives its pane's events from: one named as the controller, and another.
// Each has a pane %3, so the notices, read times and done views of the two must stay apart by host.
func everyHosts() []string {
	return []string{noticeHostController, noticeHostA}
}

// everyHostTranscript is the transcript a fake host holds: one earlier exchange, as closureTranscript writes it.
const everyHostTranscript = `{"type":"user","message":{"content":"` + closurePrompt + `"}}` + "\n" +
	`{"type":"assistant","message":{"content":"` + closureEarlier + `"}}` + "\n"

// everyHostPath is the transcript path a remote done names. No file of this name exists on the controller, so a read
// that reached the controller's own file system would fail.
const everyHostPath = "/synthetic/host/session.jsonl"

// everyHostFiles is the file ops of a fake host. It reads each path as its transcript, and records each path it reads.
// Its embedded hostexec.Host is nil, so a call to any other method panics, and the test fails.
type everyHostFiles struct {
	hostexec.Host
	mu    sync.Mutex
	reads []string
}

// ReadFile returns the transcript for any path, and records the path.
func (h *everyHostFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads = append(h.reads, path)
	return []byte(everyHostTranscript), nil
}

// readPaths returns the paths the fake host has read.
func (h *everyHostFiles) readPaths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.reads)
}

// everyHostPanes is a remotePanes that answers each pane with snapshot.
type everyHostPanes struct {
	snapshot node.PaneSnapshot
}

// PaneSnapshot returns the snapshot, as the host's newest of its pane.
func (p everyHostPanes) PaneSnapshot(context.Context, string, string) (node.PaneSnapshot, bool, error) {
	return p.snapshot, true, nil
}

// everyHostSnapshot returns the snapshot of host's pane %3 in state done, with summary as its summary.
func everyHostSnapshot(host, summary string) node.PaneSnapshot {
	return node.PaneSnapshot{
		Server:  "-L synthetic-server",
		Pane:    noticeHostPane,
		ID:      "synthetic-id-" + host,
		Session: "synthetic-session-" + host,
		Window:  2,
		Fields: store.Fields{
			State:    string(protocol.StateDone),
			Summary:  summary,
			Label:    "synthetic label of " + host,
			Question: "synthetic question of " + host,
		},
	}
}

// donePush is the push of host's done pane %3, as its snapshot builds it.
func donePush(host string) noticeHostPush {
	return noticeHostPush{
		host:     host,
		pane:     noticeHostPane,
		project:  noticeHostProject,
		state:    protocol.StateDone,
		summary:  "synthetic summary of " + host,
		label:    "synthetic label of " + host,
		question: "synthetic question of " + host,
	}
}

// noticeHostRelay returns the controller's relay over f's inbox, for the notice host tests: the controller's relay, with
// its own pane's read times and done views, and f's clock.
func noticeHostRelay(f *inboxFixture) *relay {
	return f.routeRelay(f.clock, &relay{
		orrery: noticeHostController, reads: newReadTimes(), views: newDoneViews(),
		logger: slog.New(slog.DiscardHandler), now: f.clock.Now,
	})
}

// pushOf returns the part of a published notification the notice host tests check.
func pushOf(note push.Notification) noticeHostPush {
	return noticeHostPush{
		host: note.Host, pane: note.Pane, project: note.Project, state: note.State,
		summary: note.Summary, label: note.Label, question: note.Question,
	}
}

// wantPublished fails the test unless the inbox published each of the pushes want names, once, and no other. Each
// publish's alert is waited for first, and the pushes are compared sorted by host, since publishes come in no fixed order.
func wantPublished(t *testing.T, f *inboxFixture, want ...noticeHostPush) {
	t.Helper()
	attempts := f.publishes()
	got := make([]noticeHostPush, 0, len(attempts))
	for _, p := range attempts {
		got = append(got, pushOf(p.Notification))
	}
	byHost := func(a, b noticeHostPush) int { return strings.Compare(a.host, b.host) }
	slices.SortFunc(got, byHost)
	sorted := slices.Clone(want)
	slices.SortFunc(sorted, byHost)
	if !slices.Equal(got, sorted) {
		t.Errorf("published pushes = %+v, want %+v", got, sorted)
	}
}

// checkEveryHostNotify drives host's pane %3 from working to state, and checks the desk post and the alert the pane's
// notice raises: the alert is queued to each device, and the inbox publishes it once, keyed by host.
func checkEveryHostNotify(
	t *testing.T, host string, state protocol.State, desk deskstream.Notice, want noticeHostPush,
) {
	t.Helper()
	ctx := t.Context()
	f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
	f.subscribe()
	hub := noticeHostRelay(f)

	hub.observeRemote(ctx, host, remoteEvent(host, protocol.StateWorking, state))
	hub.router.Wait()
	wantDesk(t, f.clock, desk)
	ids := f.openAlertIDs(store.NoticeHistoryKey{Host: host, Pane: noticeHostPane})
	if len(ids) != 1 {
		t.Fatalf("open alerts of %s's pane = %v, want one", host, ids)
	}
	f.wantQueuedOnce(ids[0])
	wantPublished(t, f, want)
}

// TestPaneNoticesEveryHostPathNotifies checks that a waiting and a done transition of a host's pane notify, keyed by the
// host's name: the desk posts the pane's notice, and the alert it raises is published once, naming the same host.
func TestPaneNoticesEveryHostPathNotifies(t *testing.T) {
	t.Parallel()
	for _, host := range everyHosts() {
		t.Run("waiting/"+host, func(t *testing.T) {
			t.Parallel()
			checkEveryHostNotify(t, host, protocol.StateWaiting, waitingDesk(host), waitingPush(host))
		})
		t.Run("done/"+host, func(t *testing.T) {
			t.Parallel()
			checkEveryHostNotify(t, host, protocol.StateDone, remoteDoneDesk(host), donePush(host))
		})
	}
}

// TestPaneNoticesEveryHostPathClosure checks that a host's done transition stores its closure verdict under the id and
// change time of the snapshot the event carried, and that the transcript the closure call reads is read through the
// host's file ops.
func TestPaneNoticesEveryHostPathClosure(t *testing.T) {
	t.Parallel()
	for _, host := range everyHosts() {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
			hub := noticeHostRelay(f)
			caller := &closureCaller{reply: json.RawMessage(closureReply)}
			writer := &closureWriter{}
			var verdicts verdictStore = writer
			hub.closures = closurejudge.New(caller, nil)
			hub.verdicts.Store(&verdicts)
			files := &everyHostFiles{}
			hub.hostFiles.set(hostexec.Map{host: files})

			event := remoteEvent(host, protocol.StateWorking, protocol.StateDone)
			event.Pane.Fields.Changed = closureChanged
			event.Transition.Transcript = everyHostPath
			event.Transition.LastMessage = closureFinal
			hub.observeRemote(ctx, host, event)
			hub.closing.Wait()
			hub.router.Wait()

			if got := files.readPaths(); !slices.Equal(got, []string{everyHostPath}) {
				t.Errorf("paths read through %s's file ops = %q, want the transcript %q", host, got, everyHostPath)
			}
			if len(caller.calls) != 1 {
				t.Fatalf("closure calls = %d, want 1", len(caller.calls))
			}
			if input := caller.calls[0].input; !strings.Contains(input, "User: "+closurePrompt) {
				t.Errorf("closure input = %q, want the transcript the host holds", input)
			}
			if len(writer.writes) != 1 {
				t.Fatalf("verdict writes = %d, want 1", len(writer.writes))
			}
			got := writer.writes[0]
			want := store.ClosureVerdict{
				Session: "synthetic-id-" + host, Changed: closureChangedAt, Closed: true, Why: closureWhy,
			}
			if got.verdict != want {
				t.Errorf("stored verdict = %+v, want %+v", got.verdict, want)
			}
			if !got.at.Equal(f.clock.Now()) {
				t.Errorf("stored at = %v, want the relay's clock %v", got.at, f.clock.Now())
			}
		})
	}
}

// TestPaneNoticesEveryHostPathEndForgets checks that an end of a host's pane forgets that host's read time and done view
// for the pane. The other host's pane, with the same id, keeps both.
func TestPaneNoticesEveryHostPathEndForgets(t *testing.T) {
	t.Parallel()
	for _, ended := range everyHosts() {
		t.Run(ended, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
			hub := noticeHostRelay(f)
			now := f.clock.Now()
			for _, host := range everyHosts() {
				key := notice.Key{Pane: noticeHostPane, Host: host}
				hub.reads.note(key, now.Unix())
				hub.views.put(key, doneView{viewing: true})
			}

			hub.observeRemote(ctx, ended, remoteEvent(ended, protocol.StateWorking, ""))
			hub.router.Wait()

			endedKey := notice.Key{Pane: noticeHostPane, Host: ended}
			if hub.reads.recent(endedKey, now) {
				t.Errorf("read time of %s's pane kept after its end", ended)
			}
			if _, ok := hub.views.take(endedKey); ok {
				t.Errorf("done view of %s's pane kept after its end", ended)
			}
			for _, host := range everyHosts() {
				if host == ended {
					continue
				}
				key := notice.Key{Pane: noticeHostPane, Host: host}
				if !hub.reads.recent(key, now) {
					t.Errorf("read time of %s's pane forgotten by the end of %s's", host, ended)
				}
				if view, ok := hub.views.take(key); !ok || !view.viewing {
					t.Errorf("done view of %s's pane forgotten by the end of %s's", host, ended)
				}
			}
		})
	}
}

// TestPaneNoticesEveryHostPathDoneView checks that a host's done is watched when its transition was viewed, or when the
// host reported a recent read of the pane. A done that is neither is not watched, and is raised as an alert.
func TestPaneNoticesEveryHostPathDoneView(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		viewed  bool
		read    bool
		watched bool
	}{
		{name: "viewed", viewed: true, watched: true},
		{name: "host read recently", read: true, watched: true},
		{name: "neither", watched: false},
	}
	for _, tc := range tests {
		for _, host := range everyHosts() {
			t.Run(tc.name+"/"+host, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
				hub := noticeHostRelay(f)
				key := notice.Key{Pane: noticeHostPane, Host: host}
				if tc.read {
					hub.reads.note(key, f.clock.Now().Unix())
				}

				event := remoteEvent(host, protocol.StateWorking, protocol.StateDone)
				event.Transition.Viewed = tc.viewed
				hub.observeRemote(ctx, host, event)
				hub.router.Wait()

				if !tc.watched {
					wantDesk(t, f.clock, remoteDoneDesk(host))
					if got := f.openAlertIDs(store.NoticeHistoryKey(key)); len(got) != 1 {
						t.Errorf("open alerts of %s's pane = %v, want one: the done notice is raised", host, got)
					}
					return
				}
				wantDesk(t, f.clock)
				if got := f.openAlertIDs(store.NoticeHistoryKey(key)); len(got) != 0 {
					t.Errorf("open alerts of %s's pane = %v, want none: the done notice is held", host, got)
				}
				if got := f.clock.activeTimers(route.WatchRecheck); got != 1 {
					t.Errorf("watch rechecks waiting = %d, want 1: the done notice of %s's pane is held", got, host)
				}
			})
		}
	}
}

// TestPaneNoticesEveryHostPathSummary checks that a host's done notice carries the summary of the pane's newest snapshot.
// The done transition's own snapshot holds the summary before the turn; the summary the host wrote for the turn lands as
// a newer snapshot, before the judge routes the notice, and the notice takes it.
func TestPaneNoticesEveryHostPathSummary(t *testing.T) {
	t.Parallel()
	for _, host := range everyHosts() {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), noticeHostStart)
			hub := noticeHostRelay(f)
			caller := &paneJudgeCaller{}
			hub.judge = donejudge.New(caller, nil)
			hub.hostFiles.set(hostexec.Map{host: &everyHostFiles{}})
			const turnSummary = "synthetic summary written for the turn"
			hub.panes = everyHostPanes{snapshot: everyHostSnapshot(host, turnSummary)}

			event := remoteEvent(host, protocol.StateWorking, protocol.StateDone)
			event.Transition.LastMessage = closureFinal
			hub.observeRemote(ctx, host, event)
			hub.router.Wait()
			wantDesk(t, f.clock)
			f.clock.fire(t, route.JudgeDelay)
			hub.router.Wait()

			want := deskstream.Notice{
				State: string(protocol.StateDone),
				Title: deskstream.PaneTitle(noticeHostProject, "synthetic-session-"+host, 2),
				Body:  turnSummary,
			}
			wantDesk(t, f.clock, want)
			if open := f.openAlerts(); len(open) != 1 || open[0].Body != turnSummary {
				t.Errorf("open alerts = %+v, want one raised with the turn's summary %q", open, turnSummary)
			}
			if len(caller.inputs) != 1 {
				t.Errorf("judge calls = %d, want 1", len(caller.inputs))
			}
		})
	}
}
