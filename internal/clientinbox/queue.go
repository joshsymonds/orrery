package clientinbox

import (
	"context"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// DeviceQueue is the client inbox's Queue. It keeps the items queued for each device in the store until the device
// settles or acknowledges them, and it serves the Take and AckThrough parts of the client inbox.
type DeviceQueue struct {
	st       Store
	registry Registry
	streams  StreamTracker
	clock    Clock
	render   Renderers
}

var _ Queue = (*DeviceQueue)(nil)

// NewQueue returns a DeviceQueue that keeps its items in st. It finds each device's user and foreground in registry,
// records the streams its Take calls open in streams, reads the time from clock, and renders each item with render.
func NewQueue(st Store, registry Registry, streams StreamTracker, clock Clock, render Renderers) *DeviceQueue {
	return &DeviceQueue{st: st, registry: registry, streams: streams, clock: clock, render: render}
}

// Queue queues an item of kind for device and returns its sequence number. It is not built yet.
func (q *DeviceQueue) Queue(_ context.Context, _ string, _ ItemKind, _ string) (int64, error) {
	return 0, errNotBuilt
}

// Settle settles one item of device. It is not built yet.
func (q *DeviceQueue) Settle(_ context.Context, _ string, _ ItemKind, _ string) error {
	return errNotBuilt
}

// Ack acknowledges the items of device up to through. It is not built yet.
func (q *DeviceQueue) Ack(_ context.Context, _ string, _ int64) error {
	return errNotBuilt
}

// Listen returns a stop that does nothing. It is not built yet.
func (q *DeviceQueue) Listen(_ func(Acked)) (stop func()) {
	return func() {}
}

// Take streams the inbox items after req's sequence number to send, for its caller. It is a TakePart. It is not built
// yet.
func (q *DeviceQueue) Take(
	_ context.Context,
	_ Caller,
	_ *orreryv1.InboxTakeRequest,
	_ func(*orreryv1.InboxTakeResponse) error,
) error {
	return errNotBuilt
}

// AckThrough records the caller's acknowledgement of the inbox items up to through. It is an AckThrough. It is not
// built yet.
func (q *DeviceQueue) AckThrough(_ context.Context, _ Caller, _ int64) error {
	return errNotBuilt
}
