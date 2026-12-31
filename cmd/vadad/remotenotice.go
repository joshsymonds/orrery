package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/daemon"
	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/route"
	"github.com/joshsymonds/vada/internal/summary"
)

// remotePanes reads the newest snapshot a host sent of its pane whose tmux pane id is pane. It reports false when the
// host holds no such pane. fleetctl.Keeper satisfies it.
type remotePanes interface {
	PaneSnapshot(ctx context.Context, host, pane string) (node.PaneSnapshot, bool, error)
}

// observeRemote routes one event of host's pane watch: the one path every host's pane notices take, the controller's own
// node's included. The event's pane is a pane of host, and the event carries its Pane and its Transition, as
// fleetctl.Keeper passes it. The pane's notice is keyed by host and pane. An end forgets the pane's read time and done
// view under that key, and marks the pane changed. A transition to waiting routes the pane's notice. A transition to done
// checks the pane's closure, keeps its done view for the notice's first watching check, routes the notice, and wakes the
// caller-event delivery, since a pane caller's event may now go. Any other transition marks the pane changed. Nothing
// here reads a tmux or a file system of this controller: each read goes through the host's file ops or the snapshots the
// host sent. The summary, the seen mark and the done view of a pane are its node's, which reports them with the event.
func (r *relay) observeRemote(ctx context.Context, host string, event node.PaneEvent) {
	transition := remoteTransition(host, event)
	key := notice.Key{Pane: transition.PaneID, Host: host}
	switch transition.To {
	case "":
		r.reads.forget(key)
		r.views.forget(key)
		r.router.Changed(key)
	case protocol.StateWaiting:
		r.router.Notify(ctx, r.remoteNotice(ctx, transition, *event.Pane))
	case protocol.StateDone:
		r.views.put(key, remoteView(event.Transition))
		r.checkRemoteClosure(ctx, transition, *event.Pane)
		r.router.Notify(ctx, r.remoteNotice(ctx, transition, *event.Pane))
		r.wakeCallerOnDone()
	default:
		r.router.Changed(key)
	}
}

// remoteTransition returns the daemon.Transition of event, one of host's pane watch: the pane's id, the states and the
// facts of its update, with Host set to host. Server is zero, since the pane is not on this controller's tmux.
func remoteTransition(host string, event node.PaneEvent) daemon.Transition {
	change := event.Transition
	return daemon.Transition{
		PaneID:      event.Pane.Pane,
		Host:        host,
		From:        change.From,
		To:          change.To,
		Cwd:         change.Cwd,
		BaseURL:     change.BaseURL,
		Transcript:  change.Transcript,
		LastMessage: change.LastMessage,
		Failed:      change.Failed,
		APIError:    change.APIError,
	}
}

// remoteView returns the done view that a remote pane's done transition carries: whether a client of its host's tmux
// showed the pane with recent input, and the error of that check when it failed.
func remoteView(change *node.PaneTransition) doneView {
	view := doneView{viewing: change.Viewed}
	if change.ViewError != "" {
		view.err = errors.New(change.ViewError)
	}
	return view
}

// remoteNotice is the notice of a remote pane's transition to waiting or done, keyed by the transition's host and pane.
// Its desk and push text come from the newest snapshot the host sent of the pane, or from snapshot, the one the event
// carried, when no newer one is held. So a done notice carries the summary the host wrote for its turn when that lands
// before the notice routes. A done notice is judged, unless it is a StopFailure or the relay has no done judge. Its
// first watching check reads the done view its transition kept (see remoteWatching). Its source names the transition,
// so a restart rebuilds it (see rebuildRemotePane).
func (r *relay) remoteNotice(
	ctx context.Context, transition daemon.Transition, snapshot node.PaneSnapshot,
) route.Notice {
	failure, failed := stopFailureText(transition)
	key := notice.Key{Pane: transition.PaneID, Host: transition.Host}
	target := alertinbox.PaneTarget(key, snapshot.ID)
	if snapshot.ID == "" && snapshot.Fields.ClaudeSession != "" {
		if changed, err := strconv.ParseInt(snapshot.Fields.Changed, 10, 64); err == nil && changed > 0 {
			target = alertinbox.LivePaneTarget(key, snapshot.Fields.ClaudeSession, changed)
		}
	}
	incoming := route.Notice{
		AlertID:  target.MintID(),
		Key:      key,
		State:    string(transition.To),
		Watching: r.remoteWatching(key, transition.To == protocol.StateDone),
		Desk: func(deskCtx context.Context) (deskstream.Notice, error) {
			desk := remoteDesk(transition, snapshotText(r.newestSnapshot(deskCtx, transition.Host, snapshot)))
			if failed {
				desk.Body = failure
			}
			return desk, nil
		},
		Push: func(pushCtx context.Context) (push.Notification, error) {
			note := paneNotification(transition, snapshotText(r.newestSnapshot(pushCtx, transition.Host, snapshot)))
			if failed {
				note.Summary = failure
			}
			return note, nil
		},
	}
	if transition.To == protocol.StateDone && !failed && r.judge != nil {
		incoming.Judge = r.remoteJudge(transition)
	}
	data, err := encodePaneSource(transition)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode pane notice", "pane", transition.PaneID, "error", err)
	} else {
		incoming.Source = route.Source{Kind: paneSourceKind, Data: data}
	}
	return incoming
}

// newestSnapshot takes newer text only from the session that made this notice.
// A missing snapshot or a failed read leaves the original text in place.
func (r *relay) newestSnapshot(ctx context.Context, host string, snapshot node.PaneSnapshot) node.PaneSnapshot {
	if r.panes == nil {
		return snapshot
	}
	newest, ok, err := r.panes.PaneSnapshot(ctx, host, snapshot.Pane)
	if err != nil {
		r.logger.ErrorContext(ctx, "read pane snapshot", "host", host, "pane", snapshot.Pane, "error", err)
		return snapshot
	}
	if !ok || newest.ID != snapshot.ID ||
		(snapshot.ID == "" && newest.Fields.ClaudeSession != snapshot.Fields.ClaudeSession) {
		return snapshot
	}
	return newest
}

// remoteWatching returns the Watching check of a remote pane's notice under key. A done notice's first check answers
// from the done view its transition kept (see observeRemote): the pane is watched when a client showed it, or a read
// report named it within readWindow. A view whose check failed watches the pane only by a recent read, and when the
// view was not kept the check does the same. Every later check, and a waiting notice's, watches by a recent read alone,
// since the host's tmux is not asked again.
func (r *relay) remoteWatching(key notice.Key, done bool) func(context.Context) (bool, error) {
	var first atomic.Bool
	first.Store(done)
	return func(context.Context) (bool, error) {
		recent := r.reads.recent(key, r.clock())
		if !first.Swap(false) {
			return recent, nil
		}
		checked, ok := r.views.take(key)
		switch {
		case !ok:
			return recent, nil
		case checked.err == nil:
			return checked.viewing || recent, nil
		case recent:
			return true, nil
		default:
			return false, checked.err
		}
	}
}

// remoteJudge returns the Judge of a remote pane's done transition. It reads the context stamp of the transition's cwd
// through its host's file ops, and asks the judge in that cwd, as judgeDone does for the controller's own panes. A host
// that is not routed fails the judge.
func (r *relay) remoteJudge(transition daemon.Transition) func(context.Context) (route.Verdict, error) {
	return func(ctx context.Context) (route.Verdict, error) {
		files, err := r.hostFiles.host(transition.Host)
		if err != nil {
			return route.Verdict{}, fmt.Errorf("done judge: %w", err)
		}
		return r.judgeOn(transition, files, func(context.Context) string { return transition.Cwd })(ctx)
	}
}

// checkRemoteClosure starts the closure check of a remote pane's done transition. The check reads the pane's id and
// change time from snapshot, and its transcript and context stamp through its host's file ops. A host that is not
// routed starts no check, and the failure is logged.
func (r *relay) checkRemoteClosure(ctx context.Context, transition daemon.Transition, snapshot node.PaneSnapshot) {
	files, err := r.hostFiles.host(transition.Host)
	if err != nil {
		r.logger.ErrorContext(ctx, "closure check", "pane", transition.PaneID, "error", err)
		return
	}
	site := closureSite{
		key: func(context.Context) (string, string, error) {
			return snapshot.ID, snapshot.Fields.Changed, nil
		},
		files: files,
		recent: func(ctx context.Context, transcript, lastMessage string) (string, error) {
			excerpt, err := summary.ReadExcerptVia(ctx, files, transcript, lastMessage)
			if err != nil {
				return "", fmt.Errorf("read transcript excerpt: %w", err)
			}
			return excerpt.Text, nil
		},
	}
	r.startClosure(ctx, func(ctx context.Context) { r.judgeClosure(ctx, transition, site) })
}

// rebuildRemotePane is the rebuild of a remote pane's stored transition. It checks the pane against the newest snapshot
// its host sent (see checkRemotePane), and rebuilds the notice of transition from that snapshot.
func (r *relay) rebuildRemotePane(ctx context.Context, transition daemon.Transition, at int64) (route.Notice, error) {
	snapshot, err := r.checkRemotePane(ctx, transition, at)
	if err != nil {
		return route.Notice{}, err
	}
	return r.remoteNotice(ctx, transition, snapshot), nil
}

// checkRemotePane returns the newest snapshot of transition's pane on its host, once the pane is checked: route.ErrChanged
// when the host holds no such pane, or it is in another state than transition's To, and route.ErrSeen when the pane was
// seen at or after at, the notice's recorded time in unix seconds. A relay with no snapshots fails the check.
func (r *relay) checkRemotePane(
	ctx context.Context, transition daemon.Transition, at int64,
) (node.PaneSnapshot, error) {
	pane := fmt.Sprintf("pane %s of %s", transition.PaneID, transition.Host)
	if r.panes == nil {
		return node.PaneSnapshot{}, fmt.Errorf("%s: no snapshots to check it against", pane)
	}
	snapshot, ok, err := r.panes.PaneSnapshot(ctx, transition.Host, transition.PaneID)
	if err != nil {
		return node.PaneSnapshot{}, fmt.Errorf("read %s: %w", pane, err)
	}
	if !ok {
		return node.PaneSnapshot{}, fmt.Errorf("%s is gone: %w", pane, route.ErrChanged)
	}
	if snapshot.Fields.State != string(transition.To) {
		return node.PaneSnapshot{}, fmt.Errorf("%s is %q, not %q: %w",
			pane, snapshot.Fields.State, transition.To, route.ErrChanged)
	}
	seen, err := seenAt(snapshot.Fields.Seen)
	if err != nil {
		return node.PaneSnapshot{}, fmt.Errorf("%s: %w", pane, err)
	}
	if seen >= at {
		return node.PaneSnapshot{}, fmt.Errorf("%s seen at %d: %w", pane, seen, route.ErrSeen)
	}
	return snapshot, nil
}

// seenAt parses the seen stamp of a snapshot, which is unix seconds, or "" when the pane was never seen.
func seenAt(stamp string) (int64, error) {
	if stamp == "" {
		return 0, nil
	}
	seen, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("seen stamp %q: %w", stamp, err)
	}
	return seen, nil
}

// snapshotText returns the text a remote pane's notice carries, as its snapshot holds it: the summary, label and
// question its options mirror, and the session and window that locate it.
func snapshotText(snapshot node.PaneSnapshot) paneText {
	return paneText{
		summary:  snapshot.Fields.Summary,
		label:    snapshot.Fields.Label,
		question: snapshot.Fields.Question,
		session:  snapshot.Session,
		window:   snapshot.Window,
	}
}

// remoteDesk returns the desk notice of a remote pane's transition, built from its snapshot text. Its body is the
// question when the pane waits and the summary when it is done, each with its fallback when empty, and its title names
// the project, session and window.
func remoteDesk(transition daemon.Transition, text paneText) deskstream.Notice {
	body, fallback := text.question, waitingBody
	if transition.To == protocol.StateDone {
		body, fallback = text.summary, doneBody
	}
	if body == "" {
		body = fallback
	}
	return deskstream.Notice{
		State: string(transition.To),
		Title: deskstream.PaneTitle(filepath.Base(transition.Cwd), text.session, text.window),
		Body:  body,
	}
}
