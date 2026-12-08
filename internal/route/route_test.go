package route_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

const (
	clockStart   = int64(1_700_000_000)
	otherPane    = "%synthetic-other"
	stateWaiting = "waiting"
	stateDone    = "done"
	quietReason  = "quiet hours"
	testTitle    = "synthetic title"
	testBody     = "synthetic body"
	testSummary  = "synthetic summary"
	testWhy      = "synthetic why"
)

// fake is the desk, the log, the clock, and the timers at once. Its timers run only when a test fires them, and firing
// one advances the clock by the wait it was set for.
type fake struct {
	mu       sync.Mutex
	now      int64
	timers   []*fakeTimer
	watching bool
	watchErr error
	logErr   error
	posts    []deskstream.Notice
	lines    []route.Line
}

type fakeTimer struct {
	d       time.Duration
	f       func()
	stopped bool
	fired   bool
}

func (t *fakeTimer) active() bool {
	return !t.stopped && !t.fired
}

type seenCall struct {
	key  notice.Key
	seen int64
}

func newFake() *fake {
	return &fake{now: clockStart}
}

func (f *fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return time.Unix(f.now, 0)
}

func (f *fake) After(d time.Duration, fn func()) func() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	timer := &fakeTimer{d: d, f: fn}
	f.timers = append(f.timers, timer)
	return func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !timer.active() {
			return false
		}
		timer.stopped = true
		return true
	}
}

func (f *fake) Post(n deskstream.Notice) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts = append(f.posts, n)
}

func (f *fake) Write(line route.Line) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
	return f.logErr
}

func (f *fake) Watching(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.watching, f.watchErr
}

func (f *fake) setWatching(watching bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watching = watching
	f.watchErr = err
}

func (f *fake) setLogErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logErr = err
}

// fire runs the one active timer set for d, advancing the clock by d as if that wait had ended.
func (f *fake) fire(t *testing.T, d time.Duration) {
	t.Helper()
	f.mu.Lock()
	var due []*fakeTimer
	for _, timer := range f.timers {
		if timer.active() && timer.d == d {
			due = append(due, timer)
		}
	}
	if len(due) != 1 {
		f.mu.Unlock()
		t.Fatalf("active timers waiting %v = %d, want 1", d, len(due))
	}
	due[0].fired = true
	f.now += int64(d / time.Second)
	fn := due[0].f
	f.mu.Unlock()
	fn()
}

func (f *fake) activeTimers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, timer := range f.timers {
		if timer.active() {
			count++
		}
	}
	return count
}

// check asserts every line and desk post the fake recorded, in order.
func (f *fake) check(t *testing.T, lines []route.Line, posts []deskstream.Notice) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.lines, lines) {
		t.Errorf("lines = %+v, want %+v", f.lines, lines)
	}
	if !slices.Equal(f.posts, posts) {
		t.Errorf("desk posts = %+v, want %+v", f.posts, posts)
	}
}

func (f *fake) checkActiveTimers(t *testing.T, want int) {
	t.Helper()
	if got := f.activeTimers(); got != want {
		t.Errorf("active timers = %d, want %d", got, want)
	}
}

// notice builds a pane notice. It is watched when watched is set, and its desk and push builds succeed.
func (f *fake) notice(pane, state string, watched bool) route.Notice {
	n := route.Notice{
		Key:   notice.Key{Pane: pane},
		State: state,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskPost(state), nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return phonePush(pane, state), nil
		},
	}
	if watched {
		n.Watching = f.Watching
	}
	return n
}

func deskPost(state string) deskstream.Notice {
	return deskstream.Notice{State: state, Title: testTitle, Body: testBody}
}

func phonePush(pane, state string) push.Notification {
	return push.Notification{Pane: pane, Summary: testSummary, State: protocol.State(state)}
}

func lineOf(pane string, at int64, state, routed, reason string) route.Line {
	return route.Line{Time: at, Host: testHost, Pane: pane, State: state, Route: routed, Reason: reason}
}

func TestSilentNoticeWritesSilenceAndSendsNothing(t *testing.T) {
	f := newFake()
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	r.Notify(t.Context(), route.Notice{Key: notice.Key{Pane: testPane}, State: stateDone, Silent: quietReason})
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateDone, route.None, quietReason)}, nil)
	f.checkActiveTimers(t, 0)
}

func TestSilentSessionNoticeLineNamesTheSession(t *testing.T) {
	f := newFake()
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	r.Notify(t.Context(), route.Notice{Key: notice.Key{Session: testSession}, State: stateDone, Silent: quietReason})
	r.Wait()

	want := route.Line{
		Time:    clockStart,
		Host:    testHost,
		Session: testSession,
		State:   stateDone,
		Route:   route.None,
		Reason:  quietReason,
	}
	f.check(t, []route.Line{want}, nil)
}

func TestSilentNoticeEndsPendingNoticeAsChanged(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	r.Notify(t.Context(), route.Notice{Key: notice.Key{Pane: testPane}, State: stateDone, Silent: quietReason})
	r.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "changed"),
		lineOf(testPane, clockStart, stateDone, route.None, quietReason),
	}, nil)
	f.checkActiveTimers(t, 0)
}

func TestNewNoticeReplacesPendingNoticeAsChanged(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	replacement := f.notice(testPane, stateDone, false)
	replacement.AlertID = testAlertID
	r.Notify(t.Context(), replacement)
	r.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "changed"),
		lineOf(testPane, clockStart, stateDone, route.Inbox, "raised"),
	}, []deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestWatchingHoldsThenRoutesWhenItLapses(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := f.notice(testPane, stateWaiting, true)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil)

	f.fire(t, route.WatchRecheck)
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil)
	f.checkActiveTimers(t, 1)

	f.setWatching(false, nil)
	f.fire(t, route.WatchRecheck)
	r.Wait()
	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart+10, stateWaiting, route.Inbox, "raised"),
	}, []deskstream.Notice{deskPost(stateWaiting)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	f.checkActiveTimers(t, 0)
}

func TestWatchingEndedBySeen(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := notice.Key{Pane: testPane}

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	r.Seen(t.Context(), key, clockStart)
	r.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, nil)
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart})
	f.checkActiveTimers(t, 0)
}

func TestSeenBeforeNoticeDoesNotEndIt(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := notice.Key{Pane: testPane}

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	r.Seen(t.Context(), key, clockStart-1)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil)
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart - 1})
	f.checkActiveTimers(t, 1)
}

func TestWatchingEndedByChanged(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	r.Changed(notice.Key{Pane: testPane})
	r.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "changed"),
	}, nil)
	f.checkActiveTimers(t, 0)
}

func TestChangedDuringWatchCheckWritesNoSecondLine(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	f := newFake()
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	n := f.notice(testPane, stateWaiting, false)
	n.Watching = func(context.Context) (bool, error) {
		close(started)
		<-release
		return true, nil
	}
	r.Notify(t.Context(), n)
	<-started

	r.Changed(notice.Key{Pane: testPane})
	close(release)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "changed")}, nil)
	f.checkActiveTimers(t, 0)
}

func TestRaisedNoticeEndedBySeen(t *testing.T) {
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := notice.Key{Pane: testPane}
	n := f.notice(testPane, stateWaiting, false)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)})

	r.Seen(t.Context(), key, clockStart)
	r.Wait()
	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, []deskstream.Notice{deskPost(stateWaiting)})
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart})
	f.checkActiveTimers(t, 0)
}

func TestFailedDeskBuildRaisesWithoutDeskNotice(t *testing.T) {
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateWaiting, false)
	n.AlertID = testAlertID
	n.Desk = func(context.Context) (deskstream.Notice, error) {
		return deskstream.Notice{}, errors.New("synthetic desk build failure")
	}
	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised; desk notice failed")},
		nil)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, Push: phonePush(testPane, stateWaiting),
	})
	f.checkActiveTimers(t, 0)
}

func TestErrorsReadAsDefaults(t *testing.T) {
	f := newFake()
	err := errors.New("synthetic read failure")
	f.setWatching(true, err)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := f.notice(testPane, stateWaiting, true)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	f.checkActiveTimers(t, 0)
}

func TestLogErrorStillRoutes(t *testing.T) {
	f := newFake()
	f.setLogErr(errors.New("synthetic log failure"))
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := f.notice(testPane, stateWaiting, false)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
}

func TestCloseWritesShutdownForEachPendingNoticeAndStopsTimers(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	other := f.notice(otherPane, stateDone, false)
	other.AlertID = testAlertID
	r.Notify(t.Context(), other)
	r.Wait()

	r.Close()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(otherPane, clockStart, stateDone, route.Inbox, "raised"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "shutdown"),
		lineOf(otherPane, clockStart, stateDone, route.None, "shutdown"),
	}, []deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: otherPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(otherPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

// canned is a Judge that answers with one verdict and one error, and counts its calls.
type canned struct {
	mu      sync.Mutex
	calls   int
	verdict route.Verdict
	err     error
}

func (c *canned) judge(context.Context) (route.Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.verdict, c.err
}

func (c *canned) checkCalls(t *testing.T, want int) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls != want {
		t.Errorf("judge calls = %d, want %d", c.calls, want)
	}
}

// fireJudgeDelayAsync fires the route.JudgeDelay timer on its own goroutine, since its callback runs the judge, which
// blocks until the test releases it. The returned channel closes when the callback returns.
func fireJudgeDelayAsync(t *testing.T, f *fake) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.fire(t, route.JudgeDelay)
	}()
	return done
}

// quietDonePost is the quiet desk notice an unneeded done posts.
func quietDonePost() deskstream.Notice {
	n := deskPost(stateDone)
	n.Quiet = true
	return n
}

// silentDonePush is the silent push an unneeded done sends for testPane.
func silentDonePush() push.Notification {
	n := phonePush(testPane, stateDone)
	n.Silent = true
	return n
}

// TestJudgeWaitsTheConfiguredDelay proves that Config.JudgeDelay replaces the JudgeDelay constant as the wait of an
// unwatched judged notice: the one timer armed waits the configured delay, and firing it runs the judge.
func TestJudgeWaitsTheConfiguredDelay(t *testing.T) {
	const delay = 3 * time.Second
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: true}}
	r := route.New(route.Config{
		Host: testHost, Now: f.Now, After: f.After, JudgeDelay: delay,
		Desk: f, Inbox: &fakeInbox{}, Log: f,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	r.Notify(t.Context(), n)
	r.Wait()
	c.checkCalls(t, 0)
	if got := countJudgeTimers(f); got != 0 {
		t.Fatalf("timers waiting the %v default = %d, want 0", route.JudgeDelay, got)
	}

	f.fire(t, delay)
	r.Wait()
	c.checkCalls(t, 1)
}

// TestJudgeAtOnceWithNoJudgeDelay proves that Config.JudgeDelay NoJudgeDelay arms the judge's wait with no delay: the
// one timer armed waits zero, and firing it runs the judge.
func TestJudgeAtOnceWithNoJudgeDelay(t *testing.T) {
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: true}}
	r := route.New(route.Config{
		Host: testHost, Now: f.Now, After: f.After, JudgeDelay: route.NoJudgeDelay,
		Desk: f, Inbox: &fakeInbox{}, Log: f,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	r.Notify(t.Context(), n)
	r.Wait()
	c.checkCalls(t, 0)

	f.fire(t, 0)
	r.Wait()
	c.checkCalls(t, 1)
}

func TestJudgeNoCallBeforeDelayThenNeededRaises(t *testing.T) {
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: true}}
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	n.AlertID = testAlertID
	r.Notify(t.Context(), n)
	r.Wait()
	c.checkCalls(t, 0)
	f.check(t, nil, nil)
	f.checkActiveTimers(t, 1)

	f.fire(t, route.JudgeDelay)
	r.Wait()
	c.checkCalls(t, 1)
	f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.Inbox, "raised; needed")},
		[]deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestJudgeUnneededGoesQuietToInbox(t *testing.T) {
	cases := []struct {
		name      string
		why       string
		deskFails bool
		reason    string
		posts     []deskstream.Notice
		alert     raisedAlert
	}{
		{
			name:   "with why",
			why:    testWhy,
			reason: "unneeded: synthetic why",
			posts:  []deskstream.Notice{quietDonePost()},
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
				Quiet: true, Push: silentDonePush(),
			},
		},
		{
			name:   "without why",
			reason: "unneeded",
			posts:  []deskstream.Notice{quietDonePost()},
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
				Quiet: true, Push: silentDonePush(),
			},
		},
		{
			name:      "a failed desk build raises the push alone",
			why:       testWhy,
			deskFails: true,
			reason:    "unneeded: synthetic why; desk notice failed",
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, Quiet: true, Push: silentDonePush(),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			c := &canned{verdict: route.Verdict{Needed: false, Why: tc.why}}
			inbox := &fakeInbox{}
			r := newInboxRouter(t, f, inbox, nil)

			n := f.notice(testPane, stateDone, false)
			n.Judge = c.judge
			n.AlertID = testAlertID
			if tc.deskFails {
				n.Desk = func(context.Context) (deskstream.Notice, error) {
					return deskstream.Notice{}, errors.New("synthetic desk build failure")
				}
			}
			r.Notify(t.Context(), n)
			r.Wait()
			f.fire(t, route.JudgeDelay)
			r.Wait()

			c.checkCalls(t, 1)
			f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.Inbox, tc.reason)},
				tc.posts)
			inbox.checkRaised(t, tc.alert)
			f.checkActiveTimers(t, 0)
		})
	}
}

func TestJudgeNeededRaisesWithVerdictClause(t *testing.T) {
	cases := []struct {
		name      string
		why       string
		deskFails bool
		reason    string
		posts     []deskstream.Notice
		alert     raisedAlert
	}{
		{
			name:   "with why",
			why:    testWhy,
			reason: "raised; needed: synthetic why",
			posts:  []deskstream.Notice{deskPost(stateDone)},
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
				Push: phonePush(testPane, stateDone),
			},
		},
		{
			name:   "without why",
			reason: "raised; needed",
			posts:  []deskstream.Notice{deskPost(stateDone)},
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
				Push: phonePush(testPane, stateDone),
			},
		},
		{
			name:      "failed desk build keeps the clause",
			why:       testWhy,
			deskFails: true,
			reason:    "raised; needed: synthetic why; desk notice failed",
			alert: raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, Push: phonePush(testPane, stateDone),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			c := &canned{verdict: route.Verdict{Needed: true, Why: tc.why}}
			inbox := &fakeInbox{}
			r := newInboxRouter(t, f, inbox, nil)

			n := f.notice(testPane, stateDone, false)
			n.Judge = c.judge
			n.AlertID = testAlertID
			if tc.deskFails {
				n.Desk = func(context.Context) (deskstream.Notice, error) {
					return deskstream.Notice{}, errors.New("synthetic desk build failure")
				}
			}
			r.Notify(t.Context(), n)
			r.Wait()
			f.fire(t, route.JudgeDelay)
			r.Wait()

			c.checkCalls(t, 1)
			f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.Inbox, tc.reason)},
				tc.posts)
			inbox.checkRaised(t, tc.alert)
			f.checkActiveTimers(t, 0)
		})
	}
}

func TestJudgeFailureRoutesAsNeededWithReason(t *testing.T) {
	f := newFake()
	inbox := &fakeInbox{}
	c := &canned{err: errors.New("synthetic judge failure")}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	n.AlertID = testAlertID
	r.Notify(t.Context(), n)
	r.Wait()
	f.fire(t, route.JudgeDelay)
	r.Wait()

	c.checkCalls(t, 1)
	f.check(
		t,
		[]route.Line{
			lineOf(testPane, clockStart+10, stateDone, route.Inbox, "raised; judge failed: synthetic judge failure"),
		},
		[]deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestJudgeLateRoutesAsNeededWithReasonWhateverJudgeReturned(t *testing.T) {
	started := make(chan struct{})
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateDone, false)
	n.AlertID = testAlertID
	n.Judge = func(ctx context.Context) (route.Verdict, error) {
		close(started)
		<-ctx.Done()
		return route.Verdict{Needed: false, Why: testWhy}, nil
	}
	r.Notify(t.Context(), n)
	r.Wait()
	done := fireJudgeDelayAsync(t, f)
	<-started
	f.fire(t, route.JudgeTimeout)
	<-done
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart+25, stateDone, route.Inbox, "raised; judge late")},
		[]deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

// TestConfigJudgeTimeoutBoundsTheJudge checks that Config.JudgeTimeout, when set, is the judge's bound in place of the
// JudgeTimeout constant: the judge's timer waits that long, and its firing makes the judge late.
func TestConfigJudgeTimeoutBoundsTheJudge(t *testing.T) {
	const bound = 40 * time.Second
	started := make(chan struct{})
	f := newFake()
	inbox := &fakeInbox{}
	r := route.New(route.Config{
		Host:         testHost,
		Now:          f.Now,
		After:        f.After,
		JudgeTimeout: bound,
		Desk:         f,
		Inbox:        inbox,
		Log:          f,
		StoreAfter:   storeBoundNever,
	})
	t.Cleanup(r.Close)

	n := f.notice(testPane, stateDone, false)
	n.AlertID = testAlertID
	n.Judge = func(ctx context.Context) (route.Verdict, error) {
		close(started)
		<-ctx.Done()
		return route.Verdict{}, ctx.Err()
	}
	r.Notify(t.Context(), n)
	r.Wait()
	done := fireJudgeDelayAsync(t, f)
	<-started
	f.fire(t, bound)
	<-done
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart+50, stateDone, route.Inbox, "raised; judge late")},
		[]deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestJudgeTimeoutCancelsJudgeContext(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan error, 1)
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateDone, false)
	n.AlertID = testAlertID
	n.Judge = func(ctx context.Context) (route.Verdict, error) {
		close(started)
		<-ctx.Done()
		canceled <- ctx.Err()
		return route.Verdict{}, ctx.Err()
	}
	r.Notify(t.Context(), n)
	r.Wait()
	done := fireJudgeDelayAsync(t, f)
	<-started
	f.fire(t, route.JudgeTimeout)
	<-done
	r.Wait()

	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("judge context error = %v, want %v", err, context.Canceled)
		}
	default:
		t.Error("judge context was not canceled")
	}
	f.check(t, []route.Line{lineOf(testPane, clockStart+25, stateDone, route.Inbox, "raised; judge late")},
		[]deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
}

func TestJudgeEndedWhileRunningWritesNothingMore(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	f := newFake()
	r := newInboxRouter(t, f, &fakeInbox{}, nil)

	n := f.notice(testPane, stateDone, false)
	n.Judge = func(context.Context) (route.Verdict, error) {
		close(started)
		<-release
		return route.Verdict{Needed: false, Why: testWhy}, nil
	}
	r.Notify(t.Context(), n)
	r.Wait()
	done := fireJudgeDelayAsync(t, f)
	<-started
	r.Changed(notice.Key{Pane: testPane})
	close(release)
	<-done
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.None, "changed")}, nil)
	f.checkActiveTimers(t, 0)
}

func TestJudgeWatchedAfterDelayHoldsWithoutCallThenJudgedWithoutSecondDelay(t *testing.T) {
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: true}}
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := f.notice(testPane, stateDone, true)
	n.Judge = c.judge
	n.AlertID = testAlertID
	r.Notify(t.Context(), n)
	r.Wait()
	f.checkActiveTimers(t, 1)

	f.setWatching(true, nil)
	f.fire(t, route.JudgeDelay)
	r.Wait()
	c.checkCalls(t, 0)
	f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.None, "watching")}, nil)
	f.checkActiveTimers(t, 1)

	f.setWatching(false, nil)
	f.fire(t, route.WatchRecheck)
	r.Wait()
	c.checkCalls(t, 1)
	f.check(t, []route.Line{
		lineOf(testPane, clockStart+10, stateDone, route.None, "watching"),
		lineOf(testPane, clockStart+15, stateDone, route.Inbox, "raised; needed"),
	}, []deskstream.Notice{deskPost(stateDone)})
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestJudgeWaitEnded(t *testing.T) {
	cases := []struct {
		name string
		end  func(ctx context.Context, r *route.Router, key notice.Key)
		want []route.Line
	}{
		{
			name: "changed",
			end: func(_ context.Context, r *route.Router, key notice.Key) {
				r.Changed(key)
			},
			want: []route.Line{lineOf(testPane, clockStart, stateDone, route.None, "changed")},
		},
		{
			name: "seen",
			end: func(ctx context.Context, r *route.Router, key notice.Key) {
				r.Seen(ctx, key, clockStart)
			},
			want: []route.Line{lineOf(testPane, clockStart, stateDone, route.None, "seen")},
		},
		{
			name: "superseded",
			end: func(ctx context.Context, r *route.Router, key notice.Key) {
				r.Notify(ctx, route.Notice{Key: key, State: stateDone, Silent: quietReason})
			},
			want: []route.Line{
				lineOf(testPane, clockStart, stateDone, route.None, "changed"),
				lineOf(testPane, clockStart, stateDone, route.None, quietReason),
			},
		},
		{
			name: "closed",
			end: func(_ context.Context, r *route.Router, _ notice.Key) {
				r.Close()
			},
			want: []route.Line{lineOf(testPane, clockStart, stateDone, route.None, "shutdown")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			c := &canned{verdict: route.Verdict{Needed: false}}
			r := newInboxRouter(t, f, &fakeInbox{}, nil)

			n := f.notice(testPane, stateDone, false)
			n.Judge = c.judge
			r.Notify(t.Context(), n)
			r.Wait()
			tc.end(t.Context(), r, notice.Key{Pane: testPane})
			r.Wait()

			c.checkCalls(t, 0)
			f.check(t, tc.want, nil)
			f.checkActiveTimers(t, 0)
		})
	}
}

// newDeskRouter returns a Router wired to f with no Inbox, so each routed notice is posted to the desk alone. It is closed
// when the test ends, and its store-call bounds never fire.
func newDeskRouter(t *testing.T, f *fake) *route.Router {
	t.Helper()
	r := route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		Desk:       f,
		Log:        f,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)
	return r
}

// TestWithoutInboxNoticePostsToTheDeskAlone checks that a router with no Inbox posts a routed notice to the desk, and
// writes one line with route desk and reason no inbox. Nothing else is raised.
func TestWithoutInboxNoticePostsToTheDeskAlone(t *testing.T) {
	f := newFake()
	r := newDeskRouter(t, f)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, false))
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Desk, "no inbox")},
		[]deskstream.Notice{deskPost(stateWaiting)})
	f.checkActiveTimers(t, 0)
}

// TestWithoutInboxJudgedNoticeKeepsItsVerdict checks that a needed verdict stays in the reason of a notice that goes to
// the desk alone, and that the notice is posted once the judge delay has run.
func TestWithoutInboxJudgedNoticeKeepsItsVerdict(t *testing.T) {
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: true, Why: testWhy}}
	r := newDeskRouter(t, f)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	r.Notify(t.Context(), n)
	r.Wait()
	c.checkCalls(t, 0)
	f.check(t, nil, nil)

	f.fire(t, route.JudgeDelay)
	r.Wait()
	c.checkCalls(t, 1)
	f.check(t, []route.Line{lineOf(testPane, clockStart+10, stateDone, route.Desk, "no inbox; needed: synthetic why")},
		[]deskstream.Notice{deskPost(stateDone)})
	f.checkActiveTimers(t, 0)
}

// TestWithoutInboxUnneededNoticePostsQuietly checks that an unneeded verdict posts the desk notice quietly, and that its
// reason names both the desk-only route and the verdict.
func TestWithoutInboxUnneededNoticePostsQuietly(t *testing.T) {
	f := newFake()
	c := &canned{verdict: route.Verdict{Needed: false, Why: testWhy}}
	r := newDeskRouter(t, f)

	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	r.Notify(t.Context(), n)
	r.Wait()
	f.fire(t, route.JudgeDelay)
	r.Wait()

	f.check(t,
		[]route.Line{lineOf(testPane, clockStart+10, stateDone, route.Desk, "no inbox; unneeded: synthetic why")},
		[]deskstream.Notice{quietDonePost()})
	f.checkActiveTimers(t, 0)
}

// TestWithoutInboxFailedDeskBuildWritesNoneAndPostsNothing checks that a desk notice that fails to build reaches no
// sink: the line is a silence, and its reason names the failure.
func TestWithoutInboxFailedDeskBuildWritesNoneAndPostsNothing(t *testing.T) {
	f := newFake()
	r := newDeskRouter(t, f)

	n := f.notice(testPane, stateWaiting, false)
	n.Desk = func(context.Context) (deskstream.Notice, error) {
		return deskstream.Notice{}, errors.New("synthetic desk build failure")
	}
	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "no inbox; desk notice failed")},
		nil)
	f.checkActiveTimers(t, 0)
}

// TestWithoutInboxSeenEndsAHeldNotice checks that a seen mark ends a held notice with no Inbox to tell, as it does with
// one: the notice ends with the line seen, and nothing is posted.
func TestWithoutInboxSeenEndsAHeldNotice(t *testing.T) {
	f := newFake()
	f.setWatching(true, nil)
	r := newDeskRouter(t, f)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, true))
	r.Wait()
	r.Seen(t.Context(), notice.Key{Pane: testPane}, clockStart)
	r.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, nil)
	f.checkActiveTimers(t, 0)
}
