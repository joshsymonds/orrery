package store

import (
	"context"
	"errors"
	"time"
)

// ErrDeviceNotFound reports that no devices row has the id asked for.
var ErrDeviceNotFound = errors.New("no device has the id")

// ErrDeviceOfAnotherLogin reports that the device id asked for is held by another user.
var ErrDeviceOfAnotherLogin = errors.New("device id is held by another user")

// errDeviceStoreNotBuilt is what each device store method returns until its store task fills it in.
var errDeviceStoreNotBuilt = errors.New("store: device store not built")

// Device is one devices row: a device that reads the client inbox, the login of the user it belongs to, and its kind.
// Kind is the DeviceKind name that devices.kind stores, such as "web" or "android".
type Device struct {
	ID, User, Kind, Name string
	Created, LastSeen    time.Time
}

// DeviceItem is one device_inbox row: an item queued for a device. Seq is the row's id, and Settled is zero while the
// item is unsettled.
type DeviceItem struct {
	Seq                int64
	Device, Kind, Item string
	Queued, Settled    time.Time
}

// RegisterDevice records the device id for login in one write, and returns the device as stored. It inserts the users
// row for login when none exists. It inserts the device, or, when login already holds the device, keeps its created
// time and sets its kind, name and last_seen to now. An id that another login holds returns an error that matches
// ErrDeviceOfAnotherLogin, and nothing is written.
func (s *Store) RegisterDevice(_ context.Context, _, _, _, _ string, _ time.Time) (Device, error) {
	return Device{}, errDeviceStoreNotBuilt
}

// TouchDevice sets the last_seen of the device id to now, in one write.
func (s *Store) TouchDevice(_ context.Context, _ string, _ time.Time) error {
	return errDeviceStoreNotBuilt
}

// Device returns the device row with id. It returns an error that matches ErrDeviceNotFound when none has it.
func (s *Store) Device(_ context.Context, _ string) (Device, error) {
	return Device{}, errDeviceStoreNotBuilt
}

// DevicesOf returns the devices of login in id order. A login with none has none.
func (s *Store) DevicesOf(_ context.Context, _ string) ([]Device, error) {
	return nil, errDeviceStoreNotBuilt
}

// Device returns the device row with id as Store.Device does, read through the Reader.
func (r *Reader) Device(_ context.Context, _ string) (Device, error) {
	return Device{}, errDeviceStoreNotBuilt
}

// QueueDeviceItem queues an item of kind and content item for device, in one write, and returns its Seq. It returns an
// error that matches ErrDeviceNotFound, and queues nothing, when no devices row has device.
func (s *Store) QueueDeviceItem(_ context.Context, _, _, _ string, _ time.Time) (int64, error) {
	return 0, errDeviceStoreNotBuilt
}

// DeviceItems returns the unsettled items of device whose Seq is after after, in Seq order, at most limit of them.
func (s *Store) DeviceItems(_ context.Context, _ string, _ int64, _ int) ([]DeviceItem, error) {
	return nil, errDeviceStoreNotBuilt
}

// SettleDeviceItem settles the unsettled item of device with kind and item, at now, in one write. It reports whether it
// settled any item.
func (s *Store) SettleDeviceItem(_ context.Context, _, _, _ string, _ time.Time) (bool, error) {
	return false, errDeviceStoreNotBuilt
}

// AckDeviceItems settles, in one write, the unsettled items of device whose Seq is at most through, sets the device's
// last_seen to now, and returns the items it settled in Seq order.
func (s *Store) AckDeviceItems(_ context.Context, _ string, _ int64, _ time.Time) ([]DeviceItem, error) {
	return nil, errDeviceStoreNotBuilt
}

// ForgetDevices deletes, in one write, up to limit device_inbox rows of the devices whose last_seen is before cutoff and
// whose id is not in open. When no such row remains, it deletes up to limit of those devices rows instead. It returns
// the number of rows it deleted, 0 when none is left. It leaves the users rows alone.
func (s *Store) ForgetDevices(_ context.Context, _ time.Time, _ []string, _ int) (int, error) {
	return 0, errDeviceStoreNotBuilt
}

// PruneAckedDeviceItems deletes, in one write, up to limit settled device_inbox rows that settled before cutoff, and
// returns the number it deleted.
func (s *Store) PruneAckedDeviceItems(_ context.Context, _ time.Time, _ int) (int, error) {
	return 0, errDeviceStoreNotBuilt
}
