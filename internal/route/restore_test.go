package route_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/route"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	otherSourceKind = "synthetic-other-kind"
	thirdSourceKind = "synthetic-third-kind"
	thirdPane       = "%synthetic-third"
	badPhase        = "bogus"
)

var errRebuild = errors.New("synthetic rebuild failure")

// unlistable is a store whose notices cannot be listed.
type unlistable struct{ *store.Store }

func (unlistable) Notices(context.Context) ([]store.NoticeRow, error) {
	return nil, errStore
}

// seconds is n seconds as a duration.
func seconds(n int64) time.Duration {
	return time.Duration(n * int64(time.Second))
}

// fakeAt returns a fake whose clock starts at at, unix seconds.
func fakeAt(at int64) *fake {
	f := newFake()
	f.now = at
	return f
}

// storeBoundNever arms a store-call bound that never fires. A test that is not about the bound gets each row write in
// full, however long the machine takes over it, so no write reads as late and arms the row retry; the bound's own
// tests arm theirs with bounds, which fires on demand.
func storeBoundNever(time.Duration, func()) func() bool {
	return func() bool { return true }
}

// newRestoreRouter returns a Router wired to f and inbox that restores stored notices with rebuilds and logs to logger,
// or discards when logger is nil. The caller closes it.
func newRestoreRouter(f *fake, inbox *fakeInbox, rebuilds map[string]route.Rebuild, logger *slog.Logger) *route.Router {
	return route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		Desk:       f,
		Log:        f,
		Logger:     logger,
		Rebuild:    rebuilds,
		Inbox:      inbox,
		StoreAfter: storeBoundNever,
	})
}

// restoreAt returns a Router wired to f and inbox that attaches s and restores its notices. It is closed when the test
// ends, so call it after the store is reopened: the cleanups then run in the right order.
func restoreAt(
	t *testing.T,
	f *fake,
	inbox *fakeInbox,
	rebuilds map[string]route.Rebuild,
	s *store.Store,
) *route.Router {
	t.Helper()
	r := newRestoreRouter(f, inbox, rebuilds, nil)
	t.Cleanup(r.Close)
	r.Attach(t.Context(), s)
	return r
}

// rebuildAs returns a Rebuild that rebuilds every stored row as n.
func rebuildAs(n route.Notice) route.Rebuild {
	return func(context.Context, []byte, int64) (route.Notice, error) {
		return n, nil
	}
}

// reopenStore closes s and opens the store at path again, as a restart does.
func reopenStore(t *testing.T, s *store.Store, path string) *store.Store {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	return openStore(t, path)
}

// countJudgeTimers counts the judge delay timers of f that are still waiting.
func countJudgeTimers(f *fake) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, timer := range f.timers {
		if timer.active() && timer.d == route.JudgeDelay {
			count++
		}
	}
	return count
}

func TestRestartResumesEachPhase(t *testing.T) {
	t.Run("deciding is decided at once", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		// The row a Notify wrote before the restart, with no decision after it.
		row := withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowDeciding, clockStart*1000))
		if err := s.PutNotice(ctx, row); err != nil {
			t.Fatalf("put row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := newFake()
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("held writes no second watching line and holds again", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		first.setWatching(true, nil)
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, true)))
		r1.Wait()
		first.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil)
		reopened := reopenStore(t, s, path)

		f := newFake()
		f.setWatching(true, nil)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, true))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, nil, nil)
		f.checkActiveTimers(t, 1)
		checkRows(t, reopened, withAlert(withWatchLogged(rowFor(1, testPane, stateWaiting, clockStart, rowHeld,
			(clockStart+watchSeconds)*1000))))

		f.setWatching(false, nil)
		f.fire(t, route.WatchRecheck)
		r.Wait()
		f.check(t, []route.Line{lineOf(testPane, clockStart+watchSeconds, stateWaiting, route.Inbox, "raised")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("held after its delay is decided at once", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		first.setWatching(true, nil)
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, true)))
		r1.Wait()
		first.fire(t, route.WatchRecheck)
		r1.Wait()
		first.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil)
		checkRows(t, s, withAlert(withWatchLogged(rowFor(1, testPane, stateWaiting, clockStart, rowHeld,
			(clockStart+2*watchSeconds)*1000))))
		reopened := reopenStore(t, s, path)

		// The watch has lapsed by the restart, so the held notice routes at once.
		f := fakeAt(clockStart + 2*watchSeconds)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, true))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, []route.Line{lineOf(testPane, clockStart+2*watchSeconds, stateWaiting, route.Inbox, "raised")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("held after its judge delay is judged at once with no second delay", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		c := &canned{verdict: route.Verdict{Needed: true}}
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		n := first.notice(testPane, stateWaiting, true)
		n.Judge = c.judge
		r1.Notify(ctx, alerted(n))
		r1.Wait()
		// The judge delay is served, then the pane is watched, so the notice is held with its delay already served.
		first.setWatching(true, nil)
		first.fire(t, route.JudgeDelay)
		r1.Wait()
		c.checkCalls(t, 0)
		first.check(t, []route.Line{lineOf(testPane, clockStart+judgeSeconds, stateWaiting, route.None, "watching")},
			nil)
		checkRows(t, s, withAlert(withDelayServed(rowFor(1, testPane, stateWaiting, clockStart, rowHeld,
			(clockStart+judgeSeconds+watchSeconds)*1000))))
		reopened := reopenStore(t, s, path)

		restart := clockStart + judgeSeconds + watchSeconds
		f := fakeAt(restart)
		c2 := &canned{verdict: route.Verdict{Needed: true}}
		rebuilt := f.notice(testPane, stateWaiting, true)
		rebuilt.Judge = c2.judge
		inbox := &fakeInbox{}
		r := restoreAt(t, f, inbox, map[string]route.Rebuild{testSourceKind: rebuildAs(rebuilt)}, reopened)
		r.Wait()

		c2.checkCalls(t, 1)
		if got := countJudgeTimers(f); got != 0 {
			t.Errorf("judge delay timers after restart = %d, want 0", got)
		}
		f.check(t, []route.Line{lineOf(testPane, restart, stateWaiting, route.Inbox, "raised; needed")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("delayed waits out the rest of its due and never serves the judge delay again", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		c := &canned{verdict: route.Verdict{Needed: true}}
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		n := first.notice(testPane, stateWaiting, true)
		n.Judge = c.judge
		r1.Notify(ctx, alerted(n))
		r1.Wait()
		c.checkCalls(t, 0)
		first.check(t, nil, nil)
		wantRow := withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowDelayed, (clockStart+judgeSeconds)*1000))
		wantRow.DelayServed = true
		checkRows(t, s, wantRow)
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 4)
		c2 := &canned{verdict: route.Verdict{Needed: true}}
		rebuilt := f.notice(testPane, stateWaiting, true)
		rebuilt.Judge = c2.judge
		inbox := &fakeInbox{}
		r := restoreAt(t, f, inbox, map[string]route.Rebuild{testSourceKind: rebuildAs(rebuilt)}, reopened)
		r.Wait()

		c2.checkCalls(t, 0)
		if got := countJudgeTimers(f); got != 0 {
			t.Errorf("judge delay timers after restart = %d, want 0", got)
		}
		f.fire(t, seconds(judgeSeconds-4))
		r.Wait()
		c2.checkCalls(t, 1)
		f.check(
			t,
			[]route.Line{lineOf(testPane, clockStart+judgeSeconds, stateWaiting, route.Inbox, "raised; needed")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("delayed past its due is judged at once without a second judge delay", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		c := &canned{verdict: route.Verdict{Needed: true}}
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		n := first.notice(testPane, stateWaiting, true)
		n.Judge = c.judge
		r1.Notify(ctx, alerted(n))
		r1.Wait()
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 60)
		c2 := &canned{verdict: route.Verdict{Needed: true}}
		rebuilt := f.notice(testPane, stateWaiting, true)
		rebuilt.Judge = c2.judge
		inbox := &fakeInbox{}
		r := restoreAt(t, f, inbox, map[string]route.Rebuild{testSourceKind: rebuildAs(rebuilt)}, reopened)
		r.Wait()

		c2.checkCalls(t, 1)
		if got := countJudgeTimers(f); got != 0 {
			t.Errorf("judge delay timers after restart = %d, want 0", got)
		}
		f.check(t, []route.Line{lineOf(testPane, clockStart+60, stateWaiting, route.Inbox, "raised; needed")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("a desk row from before the Inbox is raised again without a line or a post", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		desk := withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0))
		if err := s.PutNotice(ctx, desk); err != nil {
			t.Fatalf("put row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 60)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, nil, nil)
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		checkRows(t, reopened, withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowRaised, 0)))
		inbox.settle()
		checkRows(t, reopened)
	})

	t.Run("a notice made before Attach is restored after a restart", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, false)))
		r1.Wait()
		r1.Attach(ctx, s)
		r1.Wait()
		first.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
			[]deskstream.Notice{deskPost(stateWaiting)})
		checkRows(t, s, withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowRaised, 0)))
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, nil, nil)
		f.checkActiveTimers(t, 0)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
		inbox.settle()
		checkRows(t, reopened)
	})
}

func TestNewerBeatsRestored(t *testing.T) {
	t.Run("a newer notice recorded before Attach ends the restored one as changed", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, false)))
		r1.Wait()
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		f.setWatching(true, nil)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := newRestoreRouter(f, inbox, rebuilds, nil)
		t.Cleanup(r.Close)
		r.Notify(ctx, alerted(f.notice(testPane, stateDone, true)))
		r.Wait()
		r.Attach(ctx, reopened)
		r.Wait()

		f.check(t, []route.Line{
			lineOf(testPane, clockStart+30, stateDone, route.None, "watching"),
			lineOf(testPane, clockStart+30, stateWaiting, route.None, "changed"),
		}, nil)
		inbox.checkRaised(t)
		checkRows(t, reopened, withAlert(withWatchLogged(rowFor(2, testPane, stateDone, clockStart+30, rowHeld,
			(clockStart+30+watchSeconds)*1000))))
	})

	t.Run("a newer notice recorded after Attach ends the restored one as changed", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		first := newFake()
		r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
		r1.Attach(ctx, s)
		r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, false)))
		r1.Wait()
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		f.setWatching(true, nil)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()
		f.check(t, nil, nil)
		inbox.checkRaised(t, paneAlert(testPane, stateWaiting))

		r.Notify(ctx, alerted(f.notice(testPane, stateDone, true)))
		r.Wait()

		f.check(t, []route.Line{
			lineOf(testPane, clockStart+30, stateWaiting, route.None, "changed"),
			lineOf(testPane, clockStart+30, stateDone, route.None, "watching"),
		}, nil)
		checkRows(t, reopened, withAlert(withWatchLogged(rowFor(2, testPane, stateDone, clockStart+30, rowHeld,
			(clockStart+30+watchSeconds)*1000))))
	})

	t.Run("of two rows for one key the lower id ends as changed and the higher resumes", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "vada.db")
		s := openStore(t, path)
		if err := s.PutNotice(ctx, withAlert(rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0))); err != nil {
			t.Fatalf("put lower row: %v", err)
		}
		if err := s.PutNotice(ctx, withAlert(rowFor(2, testPane, stateDone, clockStart, rowDesk, 0))); err != nil {
			t.Fatalf("put higher row: %v", err)
		}
		reopened := reopenStore(t, s, path)

		f := fakeAt(clockStart + 30)
		inbox := &fakeInbox{}
		rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateDone, false))}
		r := restoreAt(t, f, inbox, rebuilds, reopened)
		r.Wait()

		f.check(t, []route.Line{lineOf(testPane, clockStart+30, stateWaiting, route.None, "changed")}, nil)
		inbox.checkRaised(t, paneAlert(testPane, stateDone))
		checkRows(t, reopened, withAlert(rowFor(2, testPane, stateDone, clockStart, rowRaised, 0)))
		inbox.settle()
		checkRows(t, reopened)
	})
}

func TestNotRestoredLine(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openStore(t, path)
	unknownKind := rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0)
	unknownKind.SourceKind = otherSourceKind
	failing := rowFor(2, otherPane, stateWaiting, clockStart, rowDesk, 0)
	unphased := rowFor(3, thirdPane, stateWaiting, clockStart, badPhase, 0)
	unphased.SourceKind = thirdSourceKind
	for _, row := range []store.NoticeRow{unknownKind, failing, unphased} {
		if err := s.PutNotice(ctx, row); err != nil {
			t.Fatalf("put row %d: %v", row.ID, err)
		}
	}
	reopened := reopenStore(t, s, path)

	f := fakeAt(clockStart)
	inbox := &fakeInbox{}
	r := restoreAt(t, f, inbox, map[string]route.Rebuild{
		testSourceKind:  func(context.Context, []byte, int64) (route.Notice, error) { return route.Notice{}, errRebuild },
		thirdSourceKind: rebuildAs(f.notice(thirdPane, stateWaiting, false)),
	}, reopened)
	r.Wait()

	f.check(t, []route.Line{
		lineOf(
			testPane,
			clockStart,
			stateWaiting,
			route.None,
			`not restored: unknown source kind "synthetic-other-kind"`,
		),
		lineOf(otherPane, clockStart, stateWaiting, route.None, "not restored: synthetic rebuild failure"),
		lineOf(thirdPane, clockStart, stateWaiting, route.None, `not restored: unknown phase "bogus"`),
	}, nil)
	f.checkActiveTimers(t, 0)
	inbox.checkRaised(t)
	checkRows(t, reopened)
}

func TestRebuildEndsRestoredNotice(t *testing.T) {
	ends := []struct {
		name   string
		err    error
		reason string
	}{
		{name: "changed", err: route.ErrChanged, reason: "changed"},
		{name: "seen", err: route.ErrSeen, reason: "seen"},
		{name: "wrapped seen", err: fmt.Errorf("synthetic seen check: %w", route.ErrSeen), reason: "seen"},
	}
	for _, end := range ends {
		t.Run(end.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "vada.db")
			s := openStore(t, path)
			row := rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0)
			if err := s.PutNotice(ctx, row); err != nil {
				t.Fatalf("put row: %v", err)
			}
			reopened := reopenStore(t, s, path)

			f := fakeAt(clockStart + 30)
			var gotAt int64
			rebuild := func(_ context.Context, _ []byte, at int64) (route.Notice, error) {
				gotAt = at
				return route.Notice{}, end.err
			}
			inbox := &fakeInbox{}
			r := restoreAt(t, f, inbox, map[string]route.Rebuild{testSourceKind: rebuild}, reopened)
			r.Wait()

			if gotAt != clockStart {
				t.Errorf("Rebuild at = %d, want the row's recorded time %d", gotAt, clockStart)
			}
			f.check(t, []route.Line{lineOf(testPane, clockStart+30, stateWaiting, route.None, end.reason)}, nil)
			f.checkActiveTimers(t, 0)
			inbox.checkRaised(t)
			checkRows(t, reopened)
		})
	}
}

func TestFailedNoticesReadRestoresNothing(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openStore(t, path)
	row := rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0)
	if err := s.PutNotice(ctx, row); err != nil {
		t.Fatalf("put row: %v", err)
	}
	reopened := reopenStore(t, s, path)

	f := fakeAt(clockStart + 30)
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
	logs := &logBuffer{}
	inbox := &fakeInbox{}
	r := newRestoreRouter(f, inbox, rebuilds, slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(r.Close)
	r.Attach(ctx, unlistable{reopened})
	r.Wait()

	f.check(t, nil, nil)
	f.checkActiveTimers(t, 1)
	f.fire(t, route.RowRetry)
	r.Wait()
	f.check(t, nil, nil)
	f.checkActiveTimers(t, 1)
	r.Close()
	f.checkActiveTimers(t, 0)
	inbox.checkRaised(t)
	checkRows(t, reopened, rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0))
	if got := logs.String(); !strings.Contains(got, errStore.Error()) {
		t.Errorf("logs = %q, want the notices read error", got)
	}
}

func TestAttachRetryRespectsLiveNotices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newFlakyRows(t)
	for i, pane := range []string{testPane, otherPane, thirdPane} {
		if err := s.PutNotice(ctx, rowFor(int64(i+1), pane, stateWaiting, clockStart, rowDeciding, 0)); err != nil {
			t.Fatal(err)
		}
	}
	s.set(faults{list: true})
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, map[string]route.Rebuild{
		testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false)),
	})
	r.Attach(ctx, s)
	r.Notify(ctx, alerted(f.notice(testPane, stateDone, false)))
	r.Wait()
	r.Seen(ctx, notice.Key{Pane: otherPane}, clockStart)
	r.Changed(notice.Key{Pane: thirdPane})
	s.set(faults{})
	f.fire(t, route.RowRetry)
	r.Wait()
	f.checkActiveTimers(t, 0)
	inbox.checkRaised(t, paneAlert(testPane, stateDone))
	checkRows(t, s, withAlert(rowFor(4, testPane, stateDone, clockStart, rowRaised, 0)))
}

// A report received before Attach can settle only a row of the same session.
// Nor should a stored notice be rebuilt with a replacement's snapshot.
func TestRestorePaneSeenBySession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "vada.db"))
	f := newFake()
	inbox := &fakeInbox{}
	rebuild := func(pane, session string) route.Rebuild {
		n := f.notice(pane, stateWaiting, false)
		n.AlertID = alertinbox.PaneTarget(n.Key, session).MintID()
		return rebuildAs(n)
	}
	r := newInboxRouter(t, f, inbox, map[string]route.Rebuild{
		testSourceKind:  rebuild(testPane, "current"),
		otherSourceKind: rebuild(otherPane, "current"),
		thirdSourceKind: rebuild(thirdPane, "replacement"),
	})
	want := paneAlert(testPane, stateWaiting)
	for i, pane := range []string{testPane, otherPane, thirdPane} {
		key := notice.Key{Pane: pane}
		row := rowFor(int64(i+1), pane, stateWaiting, clockStart, rowDeciding, 0)
		row.AlertID = alertinbox.PaneTarget(key, "current").MintID()
		switch pane {
		case testPane:
			want.ID = row.AlertID
			r.SeenPane(ctx, key, clockStart, "former")
		case otherPane:
			row.SourceKind = otherSourceKind
			r.SeenPane(ctx, key, clockStart, "current")
		case thirdPane:
			row.SourceKind = thirdSourceKind
		}
		if err := s.PutNotice(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	r.Attach(ctx, s)
	r.Wait()
	inbox.checkRaised(t, want)
	checkRaisedRow(t, s, want.ID)
}
