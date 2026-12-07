// Package clientinboxtest holds fakes of the client inbox's Registry, Queue and Users, for the tests of the packages
// that use them.
package clientinboxtest

import (
	"context"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Registry is a fake clientinbox.Registry. A test sets its devices and foreground, and EndStream and SetForeground tell
// its listeners of a change. It is safe for concurrent use.
type Registry struct {
	mu         sync.Mutex
	devices    []*orreryv1.Device
	foreground map[string]bool
	listeners  map[int]func(clientinbox.RegistryEvent)
	nextID     int
}

var _ clientinbox.Registry = (*Registry)(nil)

// NewRegistry returns a Registry with no device.
func NewRegistry() *Registry {
	return &Registry{
		foreground: map[string]bool{},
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
