package alertinbox_test

import (
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
)

const (
	// phoneEndpoint is the push endpoint of the phone, and strangerEndpoint one no device of the owner has.
	phoneEndpoint    = "https://push.example/phone"
	strangerEndpoint = "https://push.example/unknown"
)

// fakeClock is the clock of the push tests. Now reads it, After arms a timer on it, and advance moves it forward and
// runs each timer it passes, in time order. No real clock runs.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

// fakeTimer is one timer After armed: it runs f at at, unless it is stopped first.
type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
	fired   bool
}

// newFakeClock returns a fakeClock that starts at the harness's start.
func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(testStart, 0)}
}

// Now returns the clock's time.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After arms f to run once the clock has moved d forward, and returns the stop that cancels it.
func (c *fakeClock) After(d time.Duration, f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, timer)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timer.stopped || timer.fired {
			return false
		}
		timer.stopped = true
		return true
	}
}

// advance moves the clock forward by d, running each timer due by then in time order, with the clock at its time. No
// lock is held while a timer runs, so the timer may arm another.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		timer := c.nextDueLocked(target)
		if timer == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		timer.fired = true
		c.now = timer.at
		c.mu.Unlock()
		timer.f()
	}
}

// nextDueLocked returns the earliest timer, neither stopped nor fired, that is due at or before target, or nil. The
// lock must be held.
func (c *fakeClock) nextDueLocked(target time.Time) *fakeTimer {
	var next *fakeTimer
	for _, timer := range c.timers {
		if timer.stopped || timer.fired || timer.at.After(target) {
			continue
		}
		if next == nil || timer.at.Before(next.at) {
			next = timer
		}
	}
	return next
}

// pushHarness is a harness whose inbox runs on a fakeClock, so a test moves time with advance and sees each timer the
// inbox arms.
type pushHarness struct {
	*harness
	clock *fakeClock
	users *clientinboxtest.Users
}

// newPushHarness returns a pushHarness for the owner, with no device and no subscription. Its inbox waits for each
// publish in flight to finish before the test's store closes.
func newPushHarness(t *testing.T) *pushHarness {
	t.Helper()
	users := &clientinboxtest.Users{}
	users.SetUsers([]string{testOwner})
	p := &pushHarness{harness: newHarness(t), clock: newFakeClock(), users: users}
	p.inbox = p.newInbox()
	t.Cleanup(func() { p.inbox.Wait() })
	return p
}

// newInbox returns an inbox over the harness's fakes, its store and the fake clock.
func (p *pushHarness) newInbox() *alertinbox.Inbox {
	return alertinbox.New(alertinbox.Config{
		Host: testHost, Registry: p.registry, Queue: p.queue, Users: p.users, Store: p.store, Relay: p.relay,
		Now: p.clock.Now, After: p.clock.After, Logger: slog.New(slog.DiscardHandler),
	})
}

// start starts the inbox, so the registry's and the queue's changes reach it.
func (p *pushHarness) start() {
	p.t.Helper()
	if err := p.inbox.Start(p.ctx); err != nil {
		p.t.Fatalf("Start: %v", err)
	}
}

// restart stops the inbox as a crash would, and starts a new one on the same store, which resumes its unfinished
// pushes. The publish in flight, if any, finishes first, so the store is never left mid-write.
func (p *pushHarness) restart() {
	p.t.Helper()
	p.inbox.Wait()
	p.inbox.Close()
	p.inbox = p.newInbox()
	p.start()
}

// addDevice registers device of the owner, whose push subscription has endpoint, or none when endpoint is "".
func (p *pushHarness) addDevice(device, endpoint string) {
	p.registry.SetDevice(&orreryv1.Device{Id: device, User: testOwner, Push: endpoint})
}

// subscribe sets the relay's subscriptions to the endpoints.
func (p *pushHarness) subscribe(endpoints ...string) {
	subs := make([]push.Subscription, 0, len(endpoints))
	for _, endpoint := range endpoints {
		subs = append(subs, push.Subscription{Endpoint: endpoint, P256dh: "p256dh-key", Auth: "auth-secret"})
	}
	p.relay.SetSubscriptions(subs)
}

// raiseWithSignal raises a with a settled callback, and returns the channel the callback closes.
func (p *pushHarness) raiseWithSignal(a alertinbox.Alert) <-chan struct{} {
	p.t.Helper()
	settled := make(chan struct{})
	if err := p.inbox.Raise(p.ctx, a, func() { close(settled) }); err != nil {
		p.t.Fatalf("Raise %s: %v", a.ID, err)
	}
	return settled
}

// requireSettled fails the test unless the raise whose channel is settled has been settled.
func requireSettled(t *testing.T, settled <-chan struct{}) {
	t.Helper()
	select {
	case <-settled:
	default:
		t.Fatal("the raise was not settled")
	}
}

// requireUnsettled fails the test when the raise whose channel is settled has been settled.
func requireUnsettled(t *testing.T, settled <-chan struct{}) {
	t.Helper()
	select {
	case <-settled:
		t.Fatal("the raise was settled while its push is still held")
	default:
	}
}

// waitPublishes waits until the relay has been asked for n publishes, and until the inbox has finished the attempts in
// flight, so the records of the publishes are stored.
func (p *pushHarness) waitPublishes(n int) {
	p.t.Helper()
	if err := p.relay.WaitPublishes(p.ctx, n); err != nil {
		p.t.Fatalf("waiting for %d publishes: %v", n, err)
	}
	p.inbox.Wait()
}

// requirePublishes fails the test unless the relay has been asked for exactly n publishes.
func (p *pushHarness) requirePublishes(n int) {
	p.t.Helper()
	if got := len(p.relay.Publishes()); got != n {
		p.t.Fatalf("relay was asked for %d publishes, want %d", got, n)
	}
}

// requireAccepted fails the test unless the relay accepted exactly n of the publishes.
func (p *pushHarness) requireAccepted(n int) {
	p.t.Helper()
	if got := acceptedCount(p.relay.Publishes()); got != n {
		p.t.Fatalf("relay accepted %d publishes, want %d", got, n)
	}
}

// requireAcceptedPush fails the test unless the store holds exactly one push of alert id, to device at endpoint, and
// the relay accepted it.
func (p *pushHarness) requireAcceptedPush(id, device, endpoint string) {
	p.t.Helper()
	rows, err := p.store.AlertPushes(p.ctx, id)
	if err != nil {
		p.t.Fatalf("AlertPushes %s: %v", id, err)
	}
	if len(rows) != 1 {
		p.t.Fatalf("%d pushes of alert %s stored, want 1", len(rows), id)
	}
	row := rows[0]
	if row.Device != device || row.Endpoint != endpoint {
		p.t.Errorf("push stored to device %q at %s, want device %q at %s", row.Device, row.Endpoint, device, endpoint)
	}
	if row.Accepted == 0 {
		p.t.Errorf("push of alert %s is not accepted, want it accepted", id)
	}
}

// acceptedCount returns how many of the publishes the relay accepted.
func acceptedCount(publishes []alertinboxtest.PublishAttempt) int {
	n := 0
	for _, pub := range publishes {
		if pub.Accepted {
			n++
		}
	}
	return n
}

// TestAlertPushOnce checks that an alert no device holds in the foreground is pushed once, at once, and that nothing
// after it adds a push: a dropped stream, a second take, a repeated ack, a re-raise, or the time passing.
func TestAlertPushOnce(t *testing.T) {
	t.Parallel()
	p := newPushHarness(t)
	p.addDevice(webDevice, "")
	p.addDevice(phoneDevice, phoneEndpoint)
	p.subscribe(phoneEndpoint)
	p.start()

	a := alertOf("n-once", notice.Key{Alert: "once"})
	p.raise(a)
	p.waitPublishes(1)

	p.registry.EndStream(phoneDevice)
	item, ok := p.queuedItem(phoneDevice, clientinbox.ItemAlert, a.ID)
	if !ok {
		t.Fatalf("the phone was not queued alert %s", a.ID)
	}
	if err := p.queue.Ack(p.ctx, phoneDevice, item.Seq); err != nil {
		t.Fatalf("Ack of the alert item: %v", err)
	}
	if _, err := p.inbox.Item(p.ctx, clientinbox.ItemAlert, a.ID); err != nil {
		t.Fatalf("second Take of the alert: %v", err)
	}
	p.ack(phoneDevice, deliveredAck(a.ID, 0))
	p.ack(phoneDevice, deliveredAck(a.ID, 0))
	// A re-raise with a device in the foreground is settled at once: the alert is pushed already, so it holds nothing.
	p.registry.SetForeground(webDevice, true)
	requireSettled(t, p.raiseWithSignal(a))
	p.clock.advance(seenWindow + time.Second)
	p.inbox.Wait()
	p.requirePublishes(1)
}

// TestAlertToldElsewhere checks that an alert the owner heard of by another route is recorded and queued, and that
// neither the raise, a repeated one nor a restart pushes it.
func TestAlertToldElsewhere(t *testing.T) {
	t.Parallel()
	p := newPushHarness(t)
	p.addDevice(phoneDevice, phoneEndpoint)
	p.subscribe(phoneEndpoint)
	p.start()

	a := alertOf("n-told", notice.Key{Alert: "told"})
	a.Quiet, a.Told = true, true
	requireSettled(t, p.raiseWithSignal(a))
	requireSettled(t, p.raiseWithSignal(a))
	p.restart()
	p.clock.advance(seenWindow + time.Second)
	p.inbox.Wait()
	p.requirePublishes(0)
	if row := p.alertRow(a.ID); row.Cleared != 0 {
		t.Fatalf("alert %s is cleared", a.ID)
	}
	if _, ok := p.queuedItem(phoneDevice, clientinbox.ItemAlert, a.ID); !ok {
		t.Fatalf("the phone was not queued alert %s", a.ID)
	}
}

// TestAlertPushHeldByForegroundAck checks that an alert a foreground device acks as delivered is not pushed, and that
// nothing pushes it later.
func TestAlertPushHeldByForegroundAck(t *testing.T) {
	t.Parallel()
	p := newPushHarness(t)
	p.addDevice(webDevice, "")
	p.addDevice(phoneDevice, phoneEndpoint)
	p.subscribe(phoneEndpoint)
	p.registry.SetForeground(webDevice, true)

	a := alertOf("n-held", notice.Key{Alert: "held"})
	decided := p.raiseWithSignal(a)
	requireUnsettled(t, decided)

	p.ack(webDevice, deliveredAck(a.ID, 0))
	requireSettled(t, decided)
	p.clock.advance(alertinbox.AckWait)
	p.inbox.Wait()
	p.requirePublishes(0)
}

// TestAlertPushAfterAckWait checks that a push held for a foreground device goes once, when that device's stream ends,
// when it leaves the foreground, or when AckWait passes with no delivered ack.
func TestAlertPushAfterAckWait(t *testing.T) {
	t.Parallel()
	// held returns a harness whose web device is in the foreground, with a raise of an alert that waits for it.
	held := func(t *testing.T) (*pushHarness, <-chan struct{}) {
		t.Helper()
		p := newPushHarness(t)
		p.addDevice(webDevice, "")
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)
		p.registry.SetForeground(webDevice, true)
		p.start()
		decided := p.raiseWithSignal(alertOf("n-wait", notice.Key{Alert: "wait"}))
		requireUnsettled(t, decided)
		return p, decided
	}

	t.Run("the foreground stream ends", func(t *testing.T) {
		t.Parallel()
		p, decided := held(t)
		p.registry.EndStream(webDevice)
		requireSettled(t, decided)
		p.waitPublishes(1)
		p.clock.advance(alertinbox.AckWait)
		p.inbox.Wait()
		p.requirePublishes(1)
	})

	t.Run("the foreground device leaves the foreground", func(t *testing.T) {
		t.Parallel()
		p, decided := held(t)
		p.registry.SetForeground(webDevice, false)
		requireSettled(t, decided)
		p.waitPublishes(1)
		p.clock.advance(alertinbox.AckWait)
		p.inbox.Wait()
		p.requirePublishes(1)
	})

	t.Run("the foreground device stays silent for 10 seconds", func(t *testing.T) {
		t.Parallel()
		p, decided := held(t)
		p.clock.advance(alertinbox.AckWait - time.Second)
		p.inbox.Wait()
		p.requirePublishes(0)
		requireUnsettled(t, decided)

		p.clock.advance(time.Second)
		requireSettled(t, decided)
		p.waitPublishes(1)
		p.clock.advance(alertinbox.AckWait)
		p.inbox.Wait()
		p.requirePublishes(1)
	})
}

// TestAlertPushRetried checks the publishes the relay does not accept, the records of the pushes, and what the push
// carries.
func TestAlertPushRetried(t *testing.T) {
	t.Parallel()

	t.Run("a relay that refuses then accepts gives one accepted publish", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)
		p.relay.Refuse(1)

		p.raise(alertOf("n-refused", notice.Key{Alert: "refused"}))
		p.waitPublishes(1)
		p.clock.advance(alertinbox.RetryFirst - time.Second)
		p.inbox.Wait()
		p.requirePublishes(1)

		p.clock.advance(time.Second)
		p.requirePublishes(2)
		p.requireAccepted(1)
		p.requireAcceptedPush("n-refused", phoneDevice, phoneEndpoint)
	})

	t.Run("a restart between the record and the acceptance gives one accepted publish", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)
		p.start()
		p.relay.Refuse(1)

		p.raise(alertOf("n-restarted", notice.Key{Alert: "restarted"}))
		p.waitPublishes(1)
		p.restart()
		p.waitPublishes(2)

		p.requireAccepted(1)
		p.requireAcceptedPush("n-restarted", phoneDevice, phoneEndpoint)
		// The stopped inbox's retry is gone with it, so the time passing publishes nothing more.
		p.clock.advance(alertinbox.RetryMax)
		p.inbox.Wait()
		p.requirePublishes(2)
	})

	t.Run("a restart after the acceptance gives no publish more", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)
		p.start()

		p.raise(alertOf("n-accepted", notice.Key{Alert: "accepted"}))
		p.waitPublishes(1)
		p.restart()
		p.inbox.Wait()

		p.requirePublishes(1)
		p.requireAccepted(1)
		p.requireAcceptedPush("n-accepted", phoneDevice, phoneEndpoint)
	})

	t.Run("a seen that stops the retry gives no publish more", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(webDevice, "")
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)
		p.relay.Refuse(1)
		a := alertOf("n-seen-retry", notice.Key{Alert: "seen-retry"})

		p.raise(a)
		p.waitPublishes(1)
		p.ack(webDevice, seenAck(a.ID, 0))
		if row := p.alertRow(a.ID); row.Cleared == 0 {
			t.Fatalf("alert %s was not cleared by its seen ack", a.ID)
		}

		p.clock.advance(alertinbox.RetryFirst)
		p.inbox.Wait()
		p.requirePublishes(1)
	})

	t.Run("a subscription with no device is recorded by its endpoint", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(strangerEndpoint)

		a := alertOf("n-stranger", notice.Key{Alert: "stranger"})
		p.raise(a)
		p.waitPublishes(1)
		p.requireAcceptedPush(a.ID, "", strangerEndpoint)
	})

	t.Run("the payload holds the alert's id", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)

		a := alertOf("n-payload", notice.Key{Alert: "payload"})
		p.raise(a)
		p.waitPublishes(1)
		pub := p.relay.Publishes()[0]
		if pub.Notification.ID != a.ID {
			t.Errorf("payload id = %q, want %q", pub.Notification.ID, a.ID)
		}
		if pub.Notification.Silent {
			t.Error("payload of a loud alert is silent, want it alerting")
		}
	})

	t.Run("a quiet alert is published silent", func(t *testing.T) {
		t.Parallel()
		p := newPushHarness(t)
		p.addDevice(phoneDevice, phoneEndpoint)
		p.subscribe(phoneEndpoint)

		a := alertOf("n-quiet", notice.Key{Alert: "quiet"})
		a.Quiet = true
		p.raise(a)
		p.waitPublishes(1)
		if pub := p.relay.Publishes()[0]; !pub.Notification.Silent {
			t.Error("payload of a quiet alert is not silent")
		}
	})
}
