package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrDeviceNotFound reports that no devices row has the id asked for.
var ErrDeviceNotFound = errors.New("no device has the id")

// ErrDeviceOfAnotherLogin reports that the device id asked for is held by another user.
var ErrDeviceOfAnotherLogin = errors.New("device id is held by another user")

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
func (s *Store) RegisterDevice(ctx context.Context, id, login, kind, name string, now time.Time) (Device, error) {
	var device Device
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertUserIfMissing(ctx, sqlcgen.InsertUserIfMissingParams{
			Login: login, Created: now.Unix(),
		}); err != nil {
			return fmt.Errorf("insert user %s: %w", login, err)
		}
		rows, err := queries.UpsertDevice(ctx, sqlcgen.UpsertDeviceParams{
			ID: id, User: login, Kind: kind, Name: name, Created: now.Unix(), LastSeen: now.Unix(),
		})
		if err != nil {
			return fmt.Errorf("upsert device %s: %w", id, err)
		}
		if rows == 0 {
			return fmt.Errorf("device %s for %s: %w", id, login, ErrDeviceOfAnotherLogin)
		}
		device, err = readDevice(ctx, queries, id)
		return err
	})
	if err != nil {
		return Device{}, err
	}
	return device, nil
}

// TouchDevice sets the last_seen of the device id to now, in one write.
func (s *Store) TouchDevice(ctx context.Context, id string, now time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return touchDevice(ctx, queries, id, now)
	})
}

// Device returns the device row with id. It returns an error that matches ErrDeviceNotFound when none has it.
func (s *Store) Device(ctx context.Context, id string) (Device, error) {
	return readDevice(ctx, sqlcgen.New(s.read), id)
}

// DevicesOf returns the devices of login in id order. A login with none has none.
func (s *Store) DevicesOf(ctx context.Context, login string) ([]Device, error) {
	rows, err := sqlcgen.New(s.read).ListDevicesOf(ctx, login)
	if err != nil {
		return nil, fmt.Errorf("list devices of %s: %w", login, err)
	}
	devices := make([]Device, 0, len(rows))
	for _, row := range rows {
		devices = append(devices, deviceOf(row))
	}
	return devices, nil
}

// Device returns the device row with id as Store.Device does, read through the Reader.
func (r *Reader) Device(ctx context.Context, id string) (Device, error) {
	var device Device
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		device, readErr = readDevice(ctx, queries, id)
		return readErr
	})
	return device, err
}

// QueueDeviceItem queues an item of kind and content item for device, in one write, and returns its Seq. It returns an
// error that matches ErrDeviceNotFound, and queues nothing, when no devices row has device.
func (s *Store) QueueDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (int64, error) {
	var seq int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := readDevice(ctx, queries, device); err != nil {
			return err
		}
		id, err := queries.InsertDeviceInboxItem(ctx, sqlcgen.InsertDeviceInboxItemParams{
			Device: device, Kind: kind, Item: item, Queued: now.Unix(),
		})
		if err != nil {
			return fmt.Errorf("queue item for device %s: %w", device, err)
		}
		seq = id
		return nil
	})
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// QueueDeviceItemOnce queues an item as QueueDeviceItem does, unless device already has one of kind and item, settled or
// not. It reports whether it queued one.
func (s *Store) QueueDeviceItemOnce(ctx context.Context, device, kind, item string, now time.Time) (bool, error) {
	var queued int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := readDevice(ctx, queries, device); err != nil {
			return err
		}
		count, err := queries.InsertDeviceInboxItemOnce(ctx, sqlcgen.InsertDeviceInboxItemOnceParams{
			Device: device, Kind: kind, Item: item, Queued: now.Unix(),
		})
		if err != nil {
			return fmt.Errorf("queue item once for device %s: %w", device, err)
		}
		queued = count
		return nil
	})
	if err != nil {
		return false, err
	}
	return queued > 0, nil
}

// DeviceItems returns the unsettled items of device whose Seq is after after, in Seq order, at most limit of them. It
// returns an error when limit is below 1, because SQLite reads a negative LIMIT as no limit.
func (s *Store) DeviceItems(ctx context.Context, device string, after int64, limit int) ([]DeviceItem, error) {
	if limit < 1 {
		return nil, fmt.Errorf("device items limit %d: must be at least 1", limit)
	}
	rows, err := sqlcgen.New(s.read).ListDeviceItemsAfter(ctx, sqlcgen.ListDeviceItemsAfterParams{
		Device: device, ID: after, Limit: int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list items of device %s: %w", device, err)
	}
	return deviceItemsOf(rows)
}

// SettleDeviceItem settles the unsettled item of device with kind and item, at now, in one write. It reports whether it
// settled any item.
func (s *Store) SettleDeviceItem(ctx context.Context, device, kind, item string, now time.Time) (bool, error) {
	var settled int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		count, err := queries.SettleDeviceItem(ctx, sqlcgen.SettleDeviceItemParams{
			Settled: now.Unix(), Device: device, Kind: kind, Item: item,
		})
		if err != nil {
			return fmt.Errorf("settle item of device %s: %w", device, err)
		}
		settled = count
		return nil
	})
	if err != nil {
		return false, err
	}
	return settled > 0, nil
}

// AckDeviceItems settles, in one write, the unsettled items of device whose Seq is at most through, sets the device's
// last_seen to now, and returns the items it settled in Seq order.
func (s *Store) AckDeviceItems(ctx context.Context, device string, through int64, now time.Time) ([]DeviceItem, error) {
	var items []DeviceItem
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.SettleDeviceItemsThrough(ctx, sqlcgen.SettleDeviceItemsThroughParams{
			Settled: now.Unix(), Device: device, Through: through,
		})
		if err != nil {
			return fmt.Errorf("settle items of device %s through %d: %w", device, through, err)
		}
		settled, err := deviceItemsOf(rows)
		if err != nil {
			return err
		}
		if touchErr := touchDevice(ctx, queries, device, now); touchErr != nil {
			return touchErr
		}
		slices.SortFunc(settled, func(a, b DeviceItem) int { return cmp.Compare(a.Seq, b.Seq) })
		items = settled
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

// ForgetDevices deletes, in one write, up to limit device_inbox rows of the devices whose last_seen is before cutoff
// and whose id is not in open. When no such row remains, it deletes up to limit of those devices rows instead. It
// returns the number of rows it deleted, 0 when none is left. It leaves the users rows alone. It returns an error when
// limit is below 1, because SQLite reads a negative LIMIT as no limit.
func (s *Store) ForgetDevices(ctx context.Context, cutoff time.Time, open []string, limit int) (int, error) {
	if limit < 1 {
		return 0, fmt.Errorf("forget devices limit %d: must be at least 1", limit)
	}
	// A nil open would encode as JSON null, which matches no device, so keep none as an empty array.
	if open == nil {
		open = []string{}
	}
	keep, encodeErr := json.Marshal(open)
	if encodeErr != nil {
		return 0, fmt.Errorf("encode open devices: %w", encodeErr)
	}
	var deleted int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		items, err := queries.DeleteForgottenDeviceItems(ctx, sqlcgen.DeleteForgottenDeviceItemsParams{
			Cutoff: cutoff.Unix(), Open: string(keep), MaxRows: int64(limit),
		})
		if err != nil {
			return fmt.Errorf("delete items of forgotten devices: %w", err)
		}
		if items > 0 {
			deleted = items
			return nil
		}
		devices, err := queries.DeleteForgottenDevices(ctx, sqlcgen.DeleteForgottenDevicesParams{
			Cutoff: cutoff.Unix(), Open: string(keep), MaxRows: int64(limit),
		})
		if err != nil {
			return fmt.Errorf("delete forgotten devices: %w", err)
		}
		deleted = devices
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(deleted), nil
}

// PruneAckedDeviceItems deletes, in one write, up to limit settled device_inbox rows that settled before cutoff, and
// returns the number it deleted. It returns an error when limit is below 1, because SQLite reads a negative LIMIT as no
// limit.
func (s *Store) PruneAckedDeviceItems(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if limit < 1 {
		return 0, fmt.Errorf("prune acked device items limit %d: must be at least 1", limit)
	}
	var deleted int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.DeleteAckedDeviceItems(ctx, sqlcgen.DeleteAckedDeviceItemsParams{
			Cutoff: cutoff.Unix(), MaxRows: int64(limit),
		})
		if err != nil {
			return fmt.Errorf("delete acked device items: %w", err)
		}
		deleted = rows
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(deleted), nil
}

// readDevice returns the devices row with id, read with queries. It returns an error that matches ErrDeviceNotFound
// when no row has it.
func readDevice(ctx context.Context, queries *sqlcgen.Queries, id string) (Device, error) {
	row, err := queries.GetDevice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, fmt.Errorf("device %s: %w", id, ErrDeviceNotFound)
	}
	if err != nil {
		return Device{}, fmt.Errorf("get device %s: %w", id, err)
	}
	return deviceOf(row), nil
}

// deviceOf converts a devices row to a Device.
func deviceOf(row sqlcgen.Device) Device {
	return Device{
		ID: row.ID, User: row.User, Kind: row.Kind, Name: row.Name,
		Created: time.Unix(row.Created, 0), LastSeen: time.Unix(row.LastSeen, 0),
	}
}

// deviceItemsOf converts device_inbox rows to DeviceItems, in the order given.
func deviceItemsOf(rows []sqlcgen.DeviceInbox) ([]DeviceItem, error) {
	items := make([]DeviceItem, 0, len(rows))
	for _, row := range rows {
		settled, err := nullableUnix(row.Settled)
		if err != nil {
			return nil, fmt.Errorf("settled of item %d: %w", row.ID, err)
		}
		items = append(items, DeviceItem{
			Seq: row.ID, Device: row.Device, Kind: row.Kind, Item: row.Item,
			Queued: time.Unix(row.Queued, 0), Settled: settled,
		})
	}
	return items, nil
}

// touchDevice sets the last_seen of the device id to now, within the write queries belong to.
func touchDevice(ctx context.Context, queries *sqlcgen.Queries, id string, now time.Time) error {
	if _, err := queries.TouchDevice(ctx, sqlcgen.TouchDeviceParams{LastSeen: now.Unix(), ID: id}); err != nil {
		return fmt.Errorf("touch device %s: %w", id, err)
	}
	return nil
}
