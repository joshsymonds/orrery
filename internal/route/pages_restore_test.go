package route_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

var errDeskBuild = errors.New("synthetic desk build failure")

// raisedRowStored records a notice in testPane over a new store, then restarts: it returns the store reopened, holding
// the raised row that notice left.
func raisedRowStored(t *testing.T) *store.Store {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openStore(t, path)
	first := newFake()
	r1 := newRestoreRouter(first, &fakeInbox{}, nil, nil)
	r1.Attach(ctx, s)
	r1.Notify(ctx, alerted(first.notice(testPane, stateWaiting, false)))
	r1.Wait()
	first.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)
	return reopenStore(t, s, path)
}

func TestRestoredDeskBuildRunsOffTheLock(t *testing.T) {
	t.Parallel()
	reopened := raisedRowStored(t)
	f := fakeAt(clockStart + 60)
	inbox := &fakeInbox{}
	building := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	n := f.notice(testPane, stateWaiting, false)
	n.Desk = func(context.Context) (deskstream.Notice, error) {
		close(building)
		<-release
		return deskPost(stateWaiting), nil
	}
	r := newRestoreRouter(f, inbox, map[string]route.Rebuild{testSourceKind: rebuildAs(n)}, nil)
	t.Cleanup(r.Close)
	// Registered after the router's Close, so it runs first and frees a build that a failing run left blocked.
	t.Cleanup(releaseOnce)

	attached := make(chan struct{})
	go func() {
		defer close(attached)
		r.Attach(t.Context(), reopened)
	}()
	<-attached
	<-building
	releaseOnce()
	r.Wait()

	f.check(t, nil, nil, nil)
	inbox.checkRaised(t, paneAlert(testPane, stateWaiting))
}
