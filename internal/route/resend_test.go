package route_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
)

// deskSourceData is the source data of the desk row TestRestartRaisesSending stores beside the sending row.
const deskSourceData = "synthetic desk source"

// otherAlertID is the alert id of that desk row, which keeps an alert id of its own.
const otherAlertID = "n-synthetic-other"

// checkRaisedAnyOrder asserts that i raised the alerts want, in any order. Attach raises each restored row on its own
// goroutine, so the alerts of two restored rows come in no fixed order.
func checkRaisedAnyOrder(t *testing.T, i *fakeInbox, want ...raisedAlert) {
	t.Helper()
	i.mu.Lock()
	ordered := &fakeInbox{alerts: slices.Clone(i.alerts)}
	i.mu.Unlock()
	byID := func(a, b alertinbox.Alert) int { return strings.Compare(a.ID, b.ID) }
	slices.SortFunc(ordered.alerts, byID)
	slices.SortFunc(want, func(a, b raisedAlert) int { return strings.Compare(a.ID, b.ID) })
	ordered.checkRaised(t, want...)
}

func TestRestartRaisesSending(t *testing.T) {
	t.Run("loud", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openStore(t, path)
		// The row of a sending push from before the Inbox, not yet settled.
		if err := s.PutNotice(
			ctx,
			withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowSending, 0)),
		); err != nil {
			t.Fatalf("put row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, nil, nil, nil)
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		checkRows(t, reopened, withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowRaised, 0)))

		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("silent", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openStore(t, path)
		// The row of a silent sending push from before the Inbox, not yet settled.
		if err := s.PutNotice(
			ctx,
			withAlert(withSilent(rowFor(1, testPane, stateDone, clockStart, rowSending, 0))),
		); err != nil {
			t.Fatalf("put row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateDone, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, nil, nil, nil)
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, quietAlert(testPane, stateDone))
		checkRows(t, reopened, withAlert(withSilent(rowFor(1, testPane, stateDone, clockStart, rowRaised, 0))))

		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("a desk row beside it is raised again with no post", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openStore(t, path)
		if err := s.PutNotice(
			ctx,
			withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowSending, 0)),
		); err != nil {
			t.Fatalf("put sending row: %v", err)
		}
		desk := rowFor(2, otherPane, stateDone, clockStart, rowDesk, 0)
		desk.AlertID = otherAlertID
		desk.Source = []byte(deskSourceData)
		if err := s.PutNotice(ctx, desk); err != nil {
			t.Fatalf("put desk row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuild := func(_ context.Context, data []byte, _ int64) (route.Notice, error) {
			if string(data) == deskSourceData {
				return f.notice(otherPane, stateDone, false), nil
			}
			return f.notice(testPane, stateWaiting, false), nil
		}
		r := restoreAt(t, f, inbox, map[string]route.Rebuild{testSourceKind: rebuild}, reopened)
		r.Wait()

		f.check(t, nil, nil, nil)
		f.checkActiveTimers(t, 0)
		checkRaisedAnyOrder(t, inbox,
			paneAlert(testPane, stateWaiting),
			raisedAlert{
				ID: otherAlertID, Key: notice.Key{Pane: otherPane}, State: stateDone, Title: testTitle,
				Body: testBody, Push: phonePush(otherPane, stateDone),
			},
		)
		raisedDesk := desk
		raisedDesk.Phase = rowRaised
		checkRows(t, reopened, withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowRaised, 0)), raisedDesk)

		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("a row whose key saw a Notify before Attach ends changed with no alert", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openStore(t, path)
		if err := s.PutNotice(ctx, rowFor(1, testPane, stateWaiting, clockStart, rowSending, 0)); err != nil {
			t.Fatalf("put row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := newRestoreRouter(f, inbox, rebuilds, nil)
		t.Cleanup(r.Close)
		// A notice silenced before Attach still counts as a Notify for its key, and it writes only its silence.
		silenced := f.notice(testPane, stateWaiting, false)
		silenced.Silent = "synthetic silence"
		r.Notify(ctx, silenced)
		r.Attach(ctx, reopened)
		r.Wait()

		f.check(t, []route.Line{
			lineOf(testPane, clockStart+30, stateWaiting, route.None, "synthetic silence"),
			lineOf(testPane, clockStart+30, stateWaiting, route.None, "changed"),
		}, nil, nil)
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t)
		checkRows(t, reopened)
	})
}
