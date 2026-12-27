package clientinbox

import (
	"context"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// EmptyRegistry is the Registry of an orreryd with no client inbox. It knows no device.
type EmptyRegistry struct{}

var _ Registry = EmptyRegistry{}

// Devices returns no device for any user.
func (EmptyRegistry) Devices(context.Context, string) ([]*orreryv1.Device, error) {
	return nil, nil
}

// User returns ErrNoDevice, since no device is known.
func (EmptyRegistry) User(context.Context, string) (string, error) {
	return "", ErrNoDevice
}

// Foreground returns ErrNoDevice, since no device is known.
func (EmptyRegistry) Foreground(context.Context, string) (bool, error) {
	return false, ErrNoDevice
}

// Listen returns a stop that does nothing, since no device changes.
func (EmptyRegistry) Listen(func(RegistryEvent)) func() {
	return func() {}
}

// EmptyQueue is the Queue of an orreryd with no client inbox. It knows no device and keeps no item.
type EmptyQueue struct{}

var _ Queue = EmptyQueue{}

// Queue returns ErrNoDevice and queues nothing.
func (EmptyQueue) Queue(context.Context, string, ItemKind, string) (int64, error) {
	return 0, ErrNoDevice
}

// QueueOnce returns ErrNoDevice and queues nothing.
func (EmptyQueue) QueueOnce(context.Context, string, ItemKind, string) error {
	return ErrNoDevice
}

// Settle returns ErrNoDevice, since no device is known.
func (EmptyQueue) Settle(context.Context, string, ItemKind, string) error {
	return ErrNoDevice
}

// Ack returns ErrNoDevice, since no device is known.
func (EmptyQueue) Ack(context.Context, string, int64) error {
	return ErrNoDevice
}

// Listen returns a stop that does nothing, since no acknowledgement is made.
func (EmptyQueue) Listen(func(Acked)) func() {
	return func() {}
}

// EmptyUsers is the Users of an orreryd with no client inbox. It knows no user.
type EmptyUsers struct{}

var _ Users = EmptyUsers{}

// Users returns no login, since no user is known.
func (EmptyUsers) Users(context.Context) ([]string, error) {
	return nil, nil
}
