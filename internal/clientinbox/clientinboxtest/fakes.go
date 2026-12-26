// Package clientinboxtest holds fakes of the client inbox's Registry, Queue, Users and Clock, and a store wrapper that
// counts its writes, for the tests of the packages that use them.
package clientinboxtest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Registry is a fake clientinbox.Registry. A test sets its devices and foreground, and EndStream and SetForeground tell
// its listeners of a change. StreamOpened records each open stream, and the function it returns ends the stream and
// tells the listeners of it. It is safe for concurrent use.
type Registry struct {
	mu         sync.Mutex
	devices    []*orreryv1.Device
	foreground map[string]bool
	streams    map[string]int
	listeners  map[int]func(clientinbox.RegistryEvent)
	nextID     int
}

var (
	_ clientinbox.Registry      = (*Registry)(nil)
	_ clientinbox.StreamTracker = (*Registry)(nil)
)

// NewRegistry returns a Registry with no device.
func NewRegistry() *Registry {
	return &Registry{
		foreground: map[string]bool{},
		streams:    map[string]int{},
		listeners:  map[int]func(clientinbox.RegistryEvent){},
	}
}

// SetDevice records device. Devices returns it for its User, and User and Foreground know it by its Id.
func (r *Registry) SetDevice(device *orreryv1.Device) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.devices = append(r.devices, device)
}

// SetForeground sets whether device is in the foreground, and tells the listeners that its foreground changed.
func (r *Registry) SetForeground(device string, foreground bool) {
	r.mu.Lock()
	r.foreground[device] = foreground
	r.mu.Unlock()
	r.notify(clientinbox.RegistryEvent{Device: device, Foreground: foreground, ForegroundChanged: true})
}

// EndStream tells the listeners that the stream of device has ended.
func (r *Registry) EndStream(device string) {
	r.notify(clientinbox.RegistryEvent{Device: device, StreamEnded: true})
}

// StreamOpened records a stream of device as open, and returns the function that ends it. Ending it removes the stream
// from OpenStreams and tells the listeners that the stream of device has ended. Call the function once.
func (r *Registry) StreamOpened(_ context.Context, device string) (ended func()) {
	r.mu.Lock()
	r.streams[device]++
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.streams[device]--
		r.mu.Unlock()
		r.EndStream(device)
	}
}

// OpenStreams returns the number of streams of device that are open.
func (r *Registry) OpenStreams(device string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.streams[device]
}

// Devices returns the devices whose user is user.
func (r *Registry) Devices(_ context.Context, user string) ([]*orreryv1.Device, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var devices []*orreryv1.Device
	for _, device := range r.devices {
		if device.GetUser() == user {
			devices = append(devices, device)
		}
	}
	return devices, nil
}

// User returns the user of device, and clientinbox.ErrNoDevice when no device has that id.
func (r *Registry) User(_ context.Context, device string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.devices {
		if d.GetId() == device {
			return d.GetUser(), nil
		}
	}
	return "", clientinbox.ErrNoDevice
}

// Foreground reports whether device is in the foreground, and clientinbox.ErrNoDevice when no device has that id.
func (r *Registry) Foreground(_ context.Context, device string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.devices {
		if d.GetId() == device {
			return r.foreground[device], nil
		}
	}
	return false, clientinbox.ErrNoDevice
}

// Listen calls listener with each event the fake reports, until stop is called.
func (r *Registry) Listen(listener func(clientinbox.RegistryEvent)) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextID
	r.nextID++
	r.listeners[id] = listener
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.listeners, id)
	}
}

// notify calls each listener with event. The listeners are called without the lock held.
func (r *Registry) notify(event clientinbox.RegistryEvent) {
	r.mu.Lock()
	listeners := make([]func(clientinbox.RegistryEvent), 0, len(r.listeners))
	for _, listener := range r.listeners {
		listeners = append(listeners, listener)
	}
	r.mu.Unlock()
	for _, listener := range listeners {
		listener(event)
	}
}

// QueuedItem is an item a Queue holds: the item with the sequence number the queue gave it, and whether it is settled.
type QueuedItem struct {
	Seq     int64
	Item    clientinbox.Item
	Settled bool
}

// Queue is a fake clientinbox.Queue. It records each item queued with an increasing sequence number, and tells its
// listeners of each acknowledgement with the unsettled items it covered. It is safe for concurrent use.
type Queue struct {
	mu        sync.Mutex
	seq       int64
	queued    []*QueuedItem
	listeners map[int]func(clientinbox.Acked)
	nextID    int
}

var _ clientinbox.Queue = (*Queue)(nil)

// NewQueue returns a Queue with no item.
func NewQueue() *Queue {
	return &Queue{listeners: map[int]func(clientinbox.Acked){}}
}

// Queue records the item and returns its sequence number.
func (q *Queue) Queue(_ context.Context, device string, kind clientinbox.ItemKind, item string) (int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seq++
	q.queued = append(q.queued, &QueuedItem{
		Seq:  q.seq,
		Item: clientinbox.Item{Device: device, Kind: kind, Item: item},
	})
	return q.seq, nil
}

// QueueOnce records the item unless device was queued it before.
func (q *Queue) QueueOnce(ctx context.Context, device string, kind clientinbox.ItemKind, item string) error {
	for _, queued := range q.Items() {
		if queued.Item == (clientinbox.Item{Device: device, Kind: kind, Item: item}) {
			return nil
		}
	}
	_, err := q.Queue(ctx, device, kind, item)
	return err
}

// Items returns the items queued so far, in sequence order, settled or not.
func (q *Queue) Items() []QueuedItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := make([]QueuedItem, 0, len(q.queued))
	for _, queued := range q.queued {
		items = append(items, *queued)
	}
	return items
}

// Settle settles the first unsettled item that matches device, kind and item. It returns an error when none matches.
func (q *Queue) Settle(_ context.Context, device string, kind clientinbox.ItemKind, item string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, queued := range q.queued {
		if !queued.Settled && queued.Item == (clientinbox.Item{Device: device, Kind: kind, Item: item}) {
			queued.Settled = true
			return nil
		}
	}
	return fmt.Errorf("clientinboxtest: no unsettled %s %s for device %s", kind, item, device)
}

// Ack settles the unsettled items of device up to through, and tells the listeners of the acknowledgement with the
// items it covered.
func (q *Queue) Ack(_ context.Context, device string, through int64) error {
	q.mu.Lock()
	var covered []clientinbox.Item
	for _, queued := range q.queued {
		if !queued.Settled && queued.Item.Device == device && queued.Seq <= through {
			queued.Settled = true
			covered = append(covered, queued.Item)
		}
	}
	listeners := make([]func(clientinbox.Acked), 0, len(q.listeners))
	for _, listener := range q.listeners {
		listeners = append(listeners, listener)
	}
	q.mu.Unlock()
	acked := clientinbox.Acked{Device: device, Through: through, Items: covered}
	for _, listener := range listeners {
		listener(acked)
	}
	return nil
}

// Listen calls listener with each acknowledgement, until stop is called.
func (q *Queue) Listen(listener func(clientinbox.Acked)) func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	id := q.nextID
	q.nextID++
	q.listeners[id] = listener
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.listeners, id)
	}
}

// Users is a fake clientinbox.Users. A test sets the logins it knows with SetUsers. It is safe for concurrent use, and
// its zero value knows no login.
type Users struct {
	mu    sync.Mutex
	users []string
}

var _ clientinbox.Users = (*Users)(nil)

// SetUsers sets the logins Users returns.
func (u *Users) SetUsers(users []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.users = append([]string(nil), users...)
}

// Users returns the logins SetUsers set.
func (u *Users) Users(context.Context) ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.users...), nil
}

// Clock is a fake clientinbox.Clock. Now returns its time, which only Advance moves, and each timer it arms fires only
// when Advance moves the time to or past the timer's deadline. It is safe for concurrent use.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

// fakeTimer is a timer a Clock armed. Done is set once the timer fires or is stopped.
type fakeTimer struct {
	deadline time.Time
	ch       chan time.Time
	done     bool
}

var _ clientinbox.Clock = (*Clock)(nil)

// NewClock returns a Clock whose time is start, with no timer armed.
func NewClock(start time.Time) *Clock {
	return &Clock{now: start}
}

// Now returns the Clock's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer arms a timer that fires when Advance moves the time to or past now plus d. Its stop reports whether it
// stopped the timer before it fired.
func (c *Clock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	stop := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timer.done {
			return false
		}
		timer.done = true
		return true
	}
	return timer.ch, stop
}

// Advance moves the Clock's time forward by d, and fires each timer whose deadline it reaches, sending the new time on
// the timer's channel.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []*fakeTimer
	pending := make([]*fakeTimer, 0, len(c.timers))
	for _, timer := range c.timers {
		switch {
		case timer.done:
		case !now.Before(timer.deadline):
			timer.done = true
			due = append(due, timer)
		default:
			pending = append(pending, timer)
		}
	}
	c.timers = pending
	c.mu.Unlock()
	for _, timer := range due {
		timer.ch <- now
	}
}

// CountingStore wraps a clientinbox.Store and counts the calls of each of its write methods. Each call passes through
// to the wrapped store. It is safe for concurrent use.
type CountingStore struct {
	clientinbox.Store

	mu    sync.Mutex
	calls WriteCalls
}

// WriteCalls counts the calls of each write method of a CountingStore.
type WriteCalls struct {
	RegisterDevice        int
	TouchDevice           int
	QueueDeviceItem       int
	QueueDeviceItemOnce   int
	SettleDeviceItem      int
	AckDeviceItems        int
	ForgetDevices         int
	PruneAckedDeviceItems int
}

var _ clientinbox.Store = (*CountingStore)(nil)

// NewCountingStore returns a CountingStore that wraps st, with no call counted.
func NewCountingStore(st clientinbox.Store) *CountingStore {
	return &CountingStore{Store: st}
}

// Calls returns the calls counted so far.
func (c *CountingStore) Calls() WriteCalls {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// count runs update on the counted calls under the lock.
func (c *CountingStore) count(update func(*WriteCalls)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	update(&c.calls)
}

// RegisterDevice counts the call, and calls the wrapped store's RegisterDevice.
func (c *CountingStore) RegisterDevice(
	ctx context.Context,
	login, id, kind, name string,
	now time.Time,
) (store.Device, error) {
	c.count(func(w *WriteCalls) { w.RegisterDevice++ })
	device, err := c.Store.RegisterDevice(ctx, login, id, kind, name, now)
	return device, counted(err)
}

// TouchDevice counts the call, and calls the wrapped store's TouchDevice.
func (c *CountingStore) TouchDevice(ctx context.Context, id string, now time.Time) error {
	c.count(func(w *WriteCalls) { w.TouchDevice++ })
	return counted(c.Store.TouchDevice(ctx, id, now))
}

// QueueDeviceItem counts the call, and calls the wrapped store's QueueDeviceItem.
func (c *CountingStore) QueueDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (int64, error) {
	c.count(func(w *WriteCalls) { w.QueueDeviceItem++ })
	seq, err := c.Store.QueueDeviceItem(ctx, device, kind, item, now)
	return seq, counted(err)
}

// QueueDeviceItemOnce counts the call, and calls the wrapped store's QueueDeviceItemOnce.
func (c *CountingStore) QueueDeviceItemOnce(
	ctx context.Context,
	device, kind, item string,
	now time.Time,
) (bool, error) {
	c.count(func(w *WriteCalls) { w.QueueDeviceItemOnce++ })
	queued, err := c.Store.QueueDeviceItemOnce(ctx, device, kind, item, now)
	return queued, counted(err)
}

// SettleDeviceItem counts the call, and calls the wrapped store's SettleDeviceItem.
func (c *CountingStore) SettleDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (bool, error) {
	c.count(func(w *WriteCalls) { w.SettleDeviceItem++ })
	settled, err := c.Store.SettleDeviceItem(ctx, device, kind, item, now)
	return settled, counted(err)
}

// AckDeviceItems counts the call, and calls the wrapped store's AckDeviceItems.
func (c *CountingStore) AckDeviceItems(
	ctx context.Context,
	device string,
	through int64,
	now time.Time,
) ([]store.DeviceItem, error) {
	c.count(func(w *WriteCalls) { w.AckDeviceItems++ })
	items, err := c.Store.AckDeviceItems(ctx, device, through, now)
	return items, counted(err)
}

// ForgetDevices counts the call, and calls the wrapped store's ForgetDevices.
func (c *CountingStore) ForgetDevices(ctx context.Context, cutoff time.Time, open []string, limit int) (int, error) {
	c.count(func(w *WriteCalls) { w.ForgetDevices++ })
	deleted, err := c.Store.ForgetDevices(ctx, cutoff, open, limit)
	return deleted, counted(err)
}

// PruneAckedDeviceItems counts the call, and calls the wrapped store's PruneAckedDeviceItems.
func (c *CountingStore) PruneAckedDeviceItems(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	c.count(func(w *WriteCalls) { w.PruneAckedDeviceItems++ })
	deleted, err := c.Store.PruneAckedDeviceItems(ctx, cutoff, limit)
	return deleted, counted(err)
}

// counted wraps an error the wrapped store returned, so the caller sees that it came through a CountingStore. A nil
// error stays nil.
func counted(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("clientinboxtest: counting store: %w", err)
}
