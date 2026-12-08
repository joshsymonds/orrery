package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// showQuestion respawns pane to print paneQuestion and then sleep, and waits until the question is on the pane's
// screen, where a decline reads it.
func showQuestion(t *testing.T, client *tmuxctl.Client, pane string) {
	t.Helper()
	ctx := t.Context()
	command := "printf '%s\\n' '" + paneQuestion + "'; " + testCommand
	if _, err := client.Run(ctx, "respawn-pane", "-k", "-t", pane, command); err != nil {
		t.Fatalf("respawn-pane: %v", err)
	}
	waittest.Until(t, nil, "the question on the pane's screen", func() bool {
		screen, err := client.Run(ctx, "capture-pane", "-p", "-t", pane)
		return err == nil && strings.Contains(screen, paneQuestion)
	})
}

// pendingDecline is a waiting pane showing its question, whose waiting notice is pending as an alert, and the host that
// declines it. f is the inbox the notice is raised in, and alert is the id of that alert.
type pendingDecline struct {
	pane   string
	client *tmuxctl.Client
	f      *inboxFixture
	alert  string
	host   *sessionHost
}

// key is the key of the pane's notice.
func (d pendingDecline) key() notice.Key {
	return notice.Key{Pane: d.pane, Host: paneHost}
}

// startPendingDecline starts a waiting pane that shows paneQuestion, with its waiting notice raised as an alert, and a
// host that declines panes through the same router. The host stops when the test ends. Each test that calls it runs one
// at a time, since startPane sets LC_ALL with t.Setenv.
func startPendingDecline(t *testing.T) pendingDecline {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
	server, client, pane := startWaitingPane(t, home)
	showQuestion(t, client, pane)
	setPaneChanged(t, client, pane, notNowChanged)
	getenv, path := evidenceWiringEnv(t)
	st := openPaneStore(t, path)
	f := newInboxFixtureAt(t, st, notNowClock)
	f.subscribe()
	hub := notNowRelay(f)

	transition := controllerTransition(pane, protocol.StateWaiting, filepath.Join(home, paneProject), paneWaitingHook)
	hub.observeRemote(ctx, paneHost, controllerEvent(transition))
	hub.router.Wait()
	ids := f.openAlertIDs(store.NoticeHistoryKey{Host: paneHost, Pane: pane})
	if len(ids) != 1 {
		t.Fatalf("open alerts of pane %s = %v, want one", pane, ids)
	}

	host := startNotNowHost(t, getenv, server, st, hub.router)
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	d := pendingDecline{pane: pane, client: client, f: f, alert: ids[0], host: host}
	d.checkPending(t)
	return d
}

// checkPending asserts that the notice is still pending: its one inbox line, its one desk post, its alert still open and
// published once, and no clear of that alert sent to the relay.
func (d pendingDecline) checkPending(t *testing.T) {
	t.Helper()
	d.f.clock.check(t,
		[]route.Line{viewLine(d.key(), notNowClock, route.Inbox, reasonRaised)},
		[]deskstream.Notice{expectedPost(protocol.StateWaiting, paneQuestion)}, nil)
	if got := d.f.openAlertIDs(store.NoticeHistoryKey(d.key())); !slices.Equal(got, []string{d.alert}) {
		t.Errorf("open alerts of the pane = %v, want %s", got, d.alert)
	}
	d.f.wantPublishes(d.alert)
	d.f.wantClears()
}

// TestDeclinePaneEndsPendingNoticeOnDeskAndPhone declines the question on a pending notice. The pane is sent its Escape
// and reported seen, so the notice ends on the log, its alert is cleared as seen, and the relay is sent the clear.
func TestDeclinePaneEndsPendingNoticeOnDeskAndPhone(t *testing.T) {
	d := startPendingDecline(t)

	if err := d.host.manager.DeclinePane(t.Context(), "", d.pane, protocol.QuestionHash(paneQuestion)); err != nil {
		t.Fatalf("decline pane: %v", err)
	}
	d.f.clock.check(t,
		[]route.Line{
			viewLine(d.key(), notNowClock, route.Inbox, reasonRaised),
			viewLine(d.key(), notNowClock, route.None, reasonSeen),
		},
		[]deskstream.Notice{expectedPost(protocol.StateWaiting, paneQuestion)}, nil)
	cleared, err := d.f.store.Alert(t.Context(), d.alert)
	if err != nil || cleared.ClearedReason != "seen" {
		t.Errorf("alert after the decline = %+v, %v; want cleared as seen", cleared, err)
	}
	d.f.wantClears(d.alert)
}

// TestDeclinePaneRefusedInCopyModeKeepsNotice puts the pane in copy mode, which takes the Escape key in place of the
// pane. The decline is refused as ErrPaneInMode, so the notice stays pending and the pane stays in copy mode.
func TestDeclinePaneRefusedInCopyModeKeepsNotice(t *testing.T) {
	ctx := t.Context()
	d := startPendingDecline(t)
	if _, err := d.client.Run(ctx, "copy-mode", "-t", d.pane); err != nil {
		t.Fatalf("copy-mode: %v", err)
	}

	err := d.host.manager.DeclinePane(ctx, "", d.pane, protocol.QuestionHash(paneQuestion))
	if !errors.Is(err, enginehost.ErrPaneInMode) {
		t.Fatalf("decline in copy mode = %v, want ErrPaneInMode", err)
	}
	t.Logf("decline in copy mode refused: %v", err)
	d.checkPending(t)

	mode, err := d.client.Run(ctx, "display-message", "-p", "-t", d.pane, "#{pane_in_mode}")
	if err != nil {
		t.Fatalf("pane_in_mode: %v", err)
	}
	if got := strings.TrimSpace(mode); got != "1" {
		t.Errorf("#{pane_in_mode} = %q, want 1", got)
	}
}

// TestDeclinePaneRefusedStaleHashKeepsNotice declines with the hash of a question the pane does not ask. The decline is
// refused as ErrQuestionNotOpen, so the notice stays pending.
func TestDeclinePaneRefusedStaleHashKeepsNotice(t *testing.T) {
	d := startPendingDecline(t)

	err := d.host.manager.DeclinePane(t.Context(), "", d.pane, protocol.QuestionHash("synthetic other question"))
	if !errors.Is(err, enginehost.ErrQuestionNotOpen) {
		t.Fatalf("decline with another question's hash = %v, want ErrQuestionNotOpen", err)
	}
	t.Logf("decline with another question's hash refused: %v", err)
	d.checkPending(t)
}
