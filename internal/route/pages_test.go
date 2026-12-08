package route_test

import (
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
)

// pageCall is one call a Router makes on its PageSink: a Show of note for key, or, when end is set, an End of key.
type pageCall struct {
	end  bool
	key  notice.Key
	note deskstream.Notice
}

func showOf(key notice.Key, note deskstream.Notice) pageCall {
	return pageCall{key: key, note: note}
}

func endOf(key notice.Key) pageCall {
	return pageCall{end: true, key: key}
}

// pageSink records the calls a Router makes on its PageSink, in order.
type pageSink struct {
	mu    sync.Mutex
	calls []pageCall
}

func (p *pageSink) Show(key notice.Key, note deskstream.Notice) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, showOf(key, note))
}

func (p *pageSink) End(key notice.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, endOf(key))
}

// check asserts the calls p has recorded, in order.
func (p *pageSink) check(t *testing.T, want ...pageCall) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.calls, want) {
		t.Errorf("page calls = %+v, want %+v", p.calls, want)
	}
}

func TestShutdownKeepingStoredRowWritesNoLine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	r.Attach(ctx, s)

	n := sourced(f.notice(testPane, stateWaiting, false))
	n.AlertID = testAlertID
	r.Notify(ctx, n)
	r.Wait()
	r.Close()

	// The stored row keeps the raised notice for the next start, so Close writes no shutdown line.
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)
	checkRaisedRow(t, s, testAlertID)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
}

func TestRouterWithoutPagesStillRoutes(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, false))
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)

	r.Seen(t.Context(), notice.Key{Pane: testPane}, clockStart)
	r.Wait()
	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: notice.Key{Pane: testPane}, seen: clockStart})
	f.checkActiveTimers(t, 0)
}
