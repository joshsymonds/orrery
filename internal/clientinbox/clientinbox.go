package clientinbox

import (
	"context"
	"errors"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// HeaderDevice names the header a Connect request carries its device in: the id the device minted.
const HeaderDevice = "X-Orrery-Device"

// ErrNoDevice is the error for a device no registry knows.
var ErrNoDevice = errors.New("clientinbox: no such device")

// ItemKind is the kind of an item in the device inbox, as device_inbox.kind holds it.
type ItemKind string

const (
	// ItemAlert is an alert raised or changed.
	ItemAlert ItemKind = "alert"
	// ItemCleared is an alert cleared.
	ItemCleared ItemKind = "cleared"
	// ItemReceipt is the receipt of a message the device sent.
	ItemReceipt ItemKind = "receipt"
)

// Item is one item queued for a device: its kind, and the id of the alert, alert cleared or message it is about.
type Item struct {
	Device string
	Kind   ItemKind
	Item   string
}

// Acked is an acknowledgement of a device's items up to a sequence number, and the unsettled items it covered.
type Acked struct {
	Device  string
	Through int64
	Items   []Item
}

// RegistryEvent is a change a Registry reports to its listeners. Device names the device it is about. StreamEnded is
// set when the device's stream ends. ForegroundChanged is set when the device's foreground changes, and Foreground then
// holds its new value. Exactly one of StreamEnded and ForegroundChanged is set in each event.
type RegistryEvent struct {
	Device            string
	StreamEnded       bool
	Foreground        bool
	ForegroundChanged bool
}

// Registry knows the devices that sign in to the client inbox, the user each belongs to and whether each is in the
// foreground.
type Registry interface {
	// Devices returns the devices of user.
	Devices(ctx context.Context, user string) ([]*orreryv1.Device, error)
	// User returns the user of device, and ErrNoDevice when no registry knows the device.
	User(ctx context.Context, device string) (string, error)
	// Foreground reports whether device is in the foreground, and ErrNoDevice when no registry knows the device.
	Foreground(ctx context.Context, device string) (bool, error)
	// Listen calls listener with each change of a device's stream or foreground. stop ends the listening.
	Listen(listener func(RegistryEvent)) (stop func())
}

// Queue holds the items queued for each device until the device settles them or acknowledges them.
type Queue interface {
	// Queue queues item of kind for device and returns its sequence number.
	Queue(ctx context.Context, device string, kind ItemKind, item string) (seq int64, err error)
	// Settle settles one item of device.
	Settle(ctx context.Context, device string, kind ItemKind, item string) error
	// Ack acknowledges the items of device up to through.
	Ack(ctx context.Context, device string, through int64) error
	// Listen calls listener with each acknowledgement and the items it covered. stop ends the listening.
	Listen(listener func(Acked)) (stop func())
}

// Users knows the logins the client inbox knows.
type Users interface {
	// Users returns the logins the client inbox knows.
	Users(ctx context.Context) ([]string, error)
}

// Items turns an item of the device inbox into the response a Take sends for it.
type Items interface {
	// Item returns the response for item of kind, an alert or an alert cleared, with its seq left 0 for the take loop to
	// set.
	Item(ctx context.Context, kind ItemKind, item string) (*orreryv1.InboxTakeResponse, error)
}
