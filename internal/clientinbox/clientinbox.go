package clientinbox

import (
	"context"
	"errors"
	"time"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// HeaderDevice names the header a Connect request carries its device in: the id the device minted.
const HeaderDevice = "X-Orrery-Device"

// Keepalive is the time without an item after which a Take stream sends a keepalive.
const Keepalive = 5 * time.Second

// PresenceWindow is the time after a device's last presence report during which the device counts as viewing.
const PresenceWindow = 60 * time.Second

// TakePage is the most items one page of a Take stream reads from the store at a time.
const TakePage = 100

// TidyBatch is the most rows one call of Tidy deletes from the store at a time.
const TidyBatch = 500

// ErrNoDevice is the error for a device no registry knows.
var ErrNoDevice = errors.New("clientinbox: no such device")

// ErrItemGone is the error for an item that is no longer in the queue, because it was settled or forgotten.
var ErrItemGone = errors.New("clientinbox: item is gone")

// Store is the part of the store that the client inbox's registry and queue use.
type Store interface {
	// RegisterDevice records the device id for login, with its kind and name, and returns the device as stored.
	RegisterDevice(ctx context.Context, login, id, kind, name string, now time.Time) (store.Device, error)
	// TouchDevice sets the last_seen of the device id to now.
	TouchDevice(ctx context.Context, id string, now time.Time) error
	// Device returns the device row with id.
	Device(ctx context.Context, id string) (store.Device, error)
	// DevicesOf returns the devices of login in id order.
	DevicesOf(ctx context.Context, login string) ([]store.Device, error)
	// QueueDeviceItem queues an item of kind and content item for device, and returns its seq.
	QueueDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (int64, error)
	// QueueDeviceItemOnce queues an item unless device has one of kind and item, settled or not, and reports whether it did.
	QueueDeviceItemOnce(ctx context.Context, device, kind, item string, now time.Time) (bool, error)
	// DeviceItems returns the unsettled items of device after the seq after, at most limit of them, in seq order.
	DeviceItems(ctx context.Context, device string, after int64, limit int) ([]store.DeviceItem, error)
	// SettleDeviceItem settles the unsettled item of device with kind and item, and reports whether it settled one.
	SettleDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (bool, error)
	// AckDeviceItems settles the unsettled items of device up to through, and returns the items it settled.
	AckDeviceItems(ctx context.Context, device string, through int64, now time.Time) ([]store.DeviceItem, error)
	// ForgetDevices deletes up to limit rows of the devices last seen before cutoff whose id is not in open.
	ForgetDevices(ctx context.Context, cutoff time.Time, open []string, limit int) (int, error)
	// PruneAckedDeviceItems deletes up to limit settled items that settled before cutoff.
	PruneAckedDeviceItems(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

var _ Store = (*store.Store)(nil)

// Clock is the time the client inbox reads and the timers it arms.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// NewTimer arms a timer that sends on its channel once, after d, and returns the timer's stop, which reports
	// whether it stopped the timer before it fired.
	NewTimer(d time.Duration) (<-chan time.Time, func() bool)
}

// SystemClock is the Clock of the running process: time.Now, and timers from time.NewTimer.
type SystemClock struct{}

var _ Clock = SystemClock{}

// Now returns time.Now.
func (SystemClock) Now() time.Time {
	return time.Now()
}

// NewTimer arms a time.Timer of duration d, and returns its channel and its Stop.
func (SystemClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	timer := time.NewTimer(d)
	return timer.C, timer.Stop
}

// StreamTracker records the streams a device has open on the client inbox. StreamOpened returns ended, which the
// caller calls once when the stream ends.
type StreamTracker interface {
	// StreamOpened records that a stream of device is open, and returns the function that ends it.
	StreamOpened(ctx context.Context, device string) (ended func())
}

// Renderers renders each kind of item into the response a Take stream sends for it, by the item's kind.
type Renderers map[ItemKind]func(ctx context.Context, item Item) (*orreryv1.InboxTakeResponse, error)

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
	// QueueOnce queues item of kind for device, unless device was queued it before. A caller can repeat it after a crash.
	QueueOnce(ctx context.Context, device string, kind ItemKind, item string) error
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

// Receipts knows the current receipt of each client message a device sent, so a Take can render a receipt item, whose
// Item names the message's id.
type Receipts interface {
	// Receipt returns the current receipt of the client message id.
	Receipt(ctx context.Context, id string) (*orreryv1.MessageReceipt, error)
}
