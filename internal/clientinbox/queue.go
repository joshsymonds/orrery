package clientinbox

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"connectrpc.com/connect"
)

// DeviceQueue is the client inbox's Queue. It keeps the items queued for each device in the store until the device
// settles or acknowledges them, and it serves the Take and AckThrough parts of the client inbox.
type DeviceQueue struct {
	st       Store
	registry Registry
	streams  StreamTracker
	clock    Clock
	render   Renderers

	// mu guards wakes and listeners.
	mu sync.Mutex
	// wakes holds, for each device, the channel that closes when an item is next queued for it.
	wakes     map[string]chan struct{}
	listeners map[int]func(Acked)
	nextID    int
}

var _ Queue = (*DeviceQueue)(nil)

// NewQueue returns a DeviceQueue that keeps its items in st. It finds each device's user in registry, records the
// streams its Take calls open in streams, reads the time from clock, and renders each item with render.
func NewQueue(st Store, registry Registry, streams StreamTracker, clock Clock, render Renderers) *DeviceQueue {
	return &DeviceQueue{
		st:        st,
		registry:  registry,
		streams:   streams,
		clock:     clock,
		render:    render,
		wakes:     map[string]chan struct{}{},
		listeners: map[int]func(Acked){},
	}
}

// Queue queues an item of kind for device and returns its sequence number. It then wakes the Take loops of device
// that are waiting for an item.
func (q *DeviceQueue) Queue(ctx context.Context, device string, kind ItemKind, item string) (int64, error) {
	seq, err := q.st.QueueDeviceItem(ctx, device, string(kind), item, q.clock.Now())
	if err != nil {
		return 0, fmt.Errorf("queue %s item for device %s: %w", kind, device, err)
	}
	q.wakeDevice(device)
	return seq, nil
}

// QueueOnce queues an item of kind for device and wakes its Take loops, unless device was queued that item before.
func (q *DeviceQueue) QueueOnce(ctx context.Context, device string, kind ItemKind, item string) error {
	queued, err := q.st.QueueDeviceItemOnce(ctx, device, string(kind), item, q.clock.Now())
	if err != nil {
		return fmt.Errorf("queue %s item once for device %s: %w", kind, device, err)
	}
	if queued {
		q.wakeDevice(device)
	}
	return nil
}

// Settle settles one unsettled item of device with kind and item. Settling an item that is already settled, or was
// never queued, is not an error.
func (q *DeviceQueue) Settle(ctx context.Context, device string, kind ItemKind, item string) error {
	if _, err := q.st.SettleDeviceItem(ctx, device, string(kind), item, q.clock.Now()); err != nil {
		return fmt.Errorf("settle %s item of device %s: %w", kind, device, err)
	}
	return nil
}

// Ack acknowledges the items of device up to through in one write, which also sets the device's last seen. It then
// tells each listener of the acknowledgement and the unsettled items it covered.
func (q *DeviceQueue) Ack(ctx context.Context, device string, through int64) error {
	covered, err := q.st.AckDeviceItems(ctx, device, through, q.clock.Now())
	if err != nil {
		return internalError("clientinbox: acknowledge device items", err)
	}
	items := make([]Item, 0, len(covered))
	for _, stored := range covered {
		items = append(items, Item{Device: stored.Device, Kind: ItemKind(stored.Kind), Item: stored.Item})
	}
	q.tell(Acked{Device: device, Through: through, Items: items})
	return nil
}

// Listen calls listener with each acknowledgement, until stop is called.
func (q *DeviceQueue) Listen(listener func(Acked)) (stop func()) {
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

// AckThrough records the caller's acknowledgement of the inbox items of its device up to through. It refuses a device
// that another login holds, and an unknown device, before it acknowledges anything.
func (q *DeviceQueue) AckThrough(ctx context.Context, caller Caller, through int64) error {
	if err := q.owns(ctx, caller); err != nil {
		return err
	}
	return q.Ack(ctx, caller.Device, through)
}

// owns returns nil when caller's device belongs to caller's login. It returns a NotFound error when no registry knows
// the device, and a PermissionDenied error when another login holds it.
func (q *DeviceQueue) owns(ctx context.Context, caller Caller) error {
	user, err := q.registry.User(ctx, caller.Device)
	switch {
	case errors.Is(err, ErrNoDevice):
		return connectError(connect.CodeNotFound, "clientinbox: no such device", nil)
	case err != nil:
		return operationError(ctx, "clientinbox: read device", err)
	case user != caller.Login:
		return connectError(connect.CodePermissionDenied, "clientinbox: device of another login", nil)
	default:
		return nil
	}
}

// wakeChan returns the channel that closes the next time an item is queued for device. A take loop takes it before it
// reads the device's items, so an item queued after the read still ends the loop's wait at once.
func (q *DeviceQueue) wakeChan(device string) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	wake, ok := q.wakes[device]
	if !ok {
		wake = make(chan struct{})
		q.wakes[device] = wake
	}
	return wake
}

// wakeDevice closes the wake channel of device, if a take loop holds one, so each such loop reads the device's items
// again.
func (q *DeviceQueue) wakeDevice(device string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if wake, ok := q.wakes[device]; ok {
		close(wake)
		delete(q.wakes, device)
	}
}

// tell calls each listener with acked. The listeners are called without the lock held.
func (q *DeviceQueue) tell(acked Acked) {
	q.mu.Lock()
	listeners := make([]func(Acked), 0, len(q.listeners))
	for _, listener := range q.listeners {
		listeners = append(listeners, listener)
	}
	q.mu.Unlock()
	for _, listener := range listeners {
		listener(acked)
	}
}

// connectError is the connect error a call or stream ends with, with code and a fixed message. cause, when set, stays in
// the error's chain for the log, and its text is not sent to the client.
func connectError(code connect.Code, message string, cause error) error {
	return errors.Join(connect.NewError(code, errors.New(message)), cause)
}

// internalError is the Internal connectError of message, with cause.
func internalError(message string, cause error) error {
	return connectError(connect.CodeInternal, message, cause)
}

// Cancellation can interrupt a PostgreSQL socket write before the driver
// returns the context error. Keep failures on a live request visible.
func operationError(ctx context.Context, message string, err error) error {
	if cause := ctx.Err(); cause != nil {
		return fmt.Errorf("%s: %w", message, cause)
	}
	return internalError(message, err)
}
