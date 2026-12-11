package grants

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// watchClock is the clock of a remote watch test. Each wait a watch arms is announced on arms with its delay, and
// advance moves the clock on, firing each armed wait whose time has come.
type watchClock struct {
	arms chan time.Duration

	mu    sync.Mutex
	now   time.Duration
	waits []*watchWait
}

// watchWait is one wait a watch armed: when it is due on the clock, and its function.
type watchWait struct {
	at      time.Duration
	f       func()
	fired   bool
	stopped bool
}

// newWatchClock returns a watchClock with no wait armed.
func newWatchClock() *watchClock {
	return &watchClock{arms: make(chan time.Duration, 64)}
}

// AfterFunc arms f to run once the clock has moved d on, and announces d on arms. Its stop ends the wait, and reports
// whether it did so before the wait fired, as time.AfterFunc's Stop does.
func (c *watchClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	w := &watchWait{at: c.now + d, f: f}
	c.waits = append(c.waits, w)
	c.mu.Unlock()
	c.arms <- d
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if w.fired || w.stopped {
			return false
		}
		w.stopped = true
		return true
	}
}

// advance moves the clock on by d, and fires each armed wait the clock has reached.
func (c *watchClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due []func()
	for _, w := range c.waits {
		if !w.fired && !w.stopped && w.at <= c.now {
			w.fired = true
			due = append(due, w.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// quietHost is the processes of a host the test controls. Each ask is announced on asks with its context, and then
// waits for the test to answer it on answers, or for its context to end, which withdraws it. outstanding counts the
// asks that have not returned, and withdrawn is sent on by each ask that ends withdrawn.
type quietHost struct {
	asks        chan context.Context
	answers     chan bool
	withdrawn   chan struct{}
	outstanding atomic.Int32
}

// newQuietHost returns a quietHost with no ask made.
func newQuietHost() *quietHost {
	return &quietHost{
		asks:      make(chan context.Context, 64),
		answers:   make(chan bool),
		withdrawn: make(chan struct{}, 64),
	}
}

// ProcessAlive asks the host whether the client lives. It answers with the test's answer, or ends withdrawn when its
// context ends.
func (h *quietHost) ProcessAlive(ctx context.Context, _ int, _ int64) (bool, error) {
	h.outstanding.Add(1)
	h.asks <- ctx
	select {
	case alive := <-h.answers:
		h.outstanding.Add(-1)
		return alive, nil
	case <-ctx.Done():
		h.outstanding.Add(-1)
		h.withdrawn <- struct{}{}
		return false, ctx.Err()
	}
}

// HolderAlive fails: these tests ask the host about clients only, so a holder ask here is a mistake of the watch.
func (h *quietHost) HolderAlive(context.Context, string) (bool, error) {
	return false, errors.New("quietHost is asked about clients, not holders")
}

// syncBuffer is a bytes.Buffer that several goroutines may write to and read from.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the buffer.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns what the buffer holds.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// watchLog returns a logger that writes to a new syncBuffer, and the buffer.
func watchLog() (*slog.Logger, *syncBuffer) {
	var buf syncBuffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

// TestWatchAskUnboundedSilentHostLeavesOneAskOutstanding starts a remote client watch on a host that never answers,
// and advances the clock well past the 15 seconds a bounded ask would have had. The one ask stays outstanding and no
// clock bound cancels it, the watch arms no further wait while it is outstanding, and no failure is logged.
func TestWatchAskUnboundedSilentHostLeavesOneAskOutstanding(t *testing.T) {
	host := newQuietHost()
	clock := newWatchClock()
	logger, logs := watchLog()
	exited, stop, _ := remoteClientWatch(t.Context(), logger, clock.AfterFunc, host, controllerPID, 777)
	t.Cleanup(stop)

	if d := <-clock.arms; d != remotePoll {
		t.Fatalf("watch armed a wait of %v, want remotePoll %v", d, remotePoll)
	}
	clock.advance(remotePoll)
	ctx := <-host.asks
	if _, bounded := ctx.Deadline(); bounded {
		t.Fatal("ask has a deadline, want none: no clock bounds an ask of a host")
	}
	clock.advance(time.Minute)
	if err := ctx.Err(); err != nil {
		t.Fatalf("ask ended with %v after the clock moved on, want it outstanding", err)
	}
	if n := host.outstanding.Load(); n != 1 {
		t.Fatalf("%d asks outstanding, want one", n)
	}
	select {
	case <-host.asks:
		t.Fatal("the watch asked again while its ask is outstanding, want one ask per watch")
	default:
	}
	select {
	case d := <-clock.arms:
		t.Fatalf("the watch armed a wait of %v while its ask is outstanding, want none", d)
	default:
	}
	select {
	case <-exited:
		t.Fatal("exited closed for a host that never answered")
	default:
	}
	if got := logs.String(); strings.Contains(got, "remote exit watch failed") {
		t.Fatalf("watch logged a failed ask for a silent host: %s", got)
	}
}

// TestWatchAskUnboundedAnswerCompletesTheAsk answers the watch's ask: a host that answers the client lives ends the
// ask, and the watch waits remotePoll before it asks again. The host then answers the client gone, and exited closes.
func TestWatchAskUnboundedAnswerCompletesTheAsk(t *testing.T) {
	host := newQuietHost()
	clock := newWatchClock()
	logger, logs := watchLog()
	exited, stop, done := remoteClientWatch(t.Context(), logger, clock.AfterFunc, host, controllerPID, 777)
	t.Cleanup(stop)

	<-clock.arms
	clock.advance(remotePoll)
	<-host.asks
	host.answers <- true
	if d := <-clock.arms; d != remotePoll {
		t.Fatalf("watch armed a wait of %v after the answer, want remotePoll %v", d, remotePoll)
	}
	if n := host.outstanding.Load(); n != 0 {
		t.Fatalf("%d asks outstanding after the answer, want none", n)
	}
	select {
	case <-exited:
		t.Fatal("exited closed while the host says the client lives")
	default:
	}

	clock.advance(remotePoll)
	<-host.asks
	host.answers <- false
	<-exited
	<-done
	if got := logs.String(); strings.Contains(got, "remote exit watch failed") {
		t.Fatalf("watch logged a failed ask for a host that answered: %s", got)
	}
}

// TestWatchAskUnboundedStopWithdrawsTheAsk stops a watch whose one ask is outstanding on a silent host. The stop ends
// the ask, which returns withdrawn with nothing outstanding, the watch's goroutine ends, and no wait is armed after it.
func TestWatchAskUnboundedStopWithdrawsTheAsk(t *testing.T) {
	host := newQuietHost()
	clock := newWatchClock()
	logger, logs := watchLog()
	exited, stop, done := remoteClientWatch(t.Context(), logger, clock.AfterFunc, host, controllerPID, 777)

	<-clock.arms
	clock.advance(remotePoll)
	ctx := <-host.asks
	stop()
	<-host.withdrawn
	<-done
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ask context after stop = %v, want canceled", err)
	}
	if n := host.outstanding.Load(); n != 0 {
		t.Fatalf("%d asks outstanding after stop, want none", n)
	}
	select {
	case <-exited:
		t.Fatal("exited closed by a stop, want it left open")
	default:
	}
	select {
	case d := <-clock.arms:
		t.Fatalf("the watch armed a wait of %v after stop, want none", d)
	default:
	}
	if got := logs.String(); strings.Contains(got, "remote exit watch failed") {
		t.Fatalf("stop logged a failed ask: %s", got)
	}
}

// TestWatchAskUnboundedReclaimWithdrawsTheAsk restores a grant whose client lives on a silent host, and whose watch
// has its ask outstanding. A call that reclaims the grant ends the watch, so the ask is withdrawn, and the reclaim
// holds the grant.
func TestWatchAskUnboundedReclaimWithdrawsTheAsk(t *testing.T) {
	s := openStore(t)
	builds := awakePool(t, "builds", 1, "m1")
	const callerPID = 8400
	req := remoteRequest(builds, callerPID, "")
	host := newQuietHost()
	local := &localProcesses{live: map[int]bool{}}
	hosts := map[string]HostProcesses{otherHost: host}
	clock := newWatchClock()
	cfg := clientConfig(s, local, hosts)
	cfg.AfterFunc = clock.AfterFunc
	grantAndClose(t, clientConfig(s, local, hosts), req)
	rows := storedGrants(t, s)
	if len(rows) != 1 {
		t.Fatalf("stored grants = %+v, want the one remote grant", rows)
	}

	b := restoreBroker(t, cfg)
	<-clock.arms
	clock.advance(remotePoll)
	<-host.asks

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reclaim := req
	reclaim.GrantID = rows[0].ID
	c := start(ctx, b, reclaim)
	if e := c.next(t); e.Grant == nil {
		t.Fatalf("reclaim event = %+v, want the reclaimed grant", e)
	}
	<-host.withdrawn
	if n := host.outstanding.Load(); n != 0 {
		t.Fatalf("%d asks outstanding after the reclaim, want none", n)
	}
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaimed Acquire after its context ended = %v, want context.Canceled", err)
	}
}
