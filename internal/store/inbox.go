package store

import (
	"context"
	"errors"
	"time"
)

// errInboxNotYet is what the inbox methods return until their bodies are written.
var errInboxNotYet = errors.New("host inbox: not implemented yet")

// InboxItem is one item of a host's inbox. ID is the item's id, which the host names in its Result. Host is the host
// whose inbox holds it, Kind the kind of work and Work the marshaled orrery.fleet.v1.Work. Queued is when the item was
// queued. Taken and Settled are when the host took the item and when its Result arrived, zero when not yet; Result is
// the marshaled orrery.fleet.v1.Result, nil when the item is not settled.
type InboxItem struct {
	ID      int64
	Host    string
	Kind    string
	Work    []byte
	Queued  time.Time
	Taken   time.Time
	Settled time.Time
	Result  []byte
}

// InboxStat summarizes a host's untaken inbox items: Untaken is how many there are, and OldestUntaken when the oldest
// of them was queued.
type InboxStat struct {
	Untaken       int
	OldestUntaken time.Time
}

// QueueWork adds work of kind to the inbox of host, queued at now, and returns the id the new item takes. The item
// starts untaken and unsettled.
func (s *Store) QueueWork(_ context.Context, _, _ string, _ []byte, _ time.Time) (int64, error) {
	return 0, errInboxNotYet
}

// UnsettledWork returns the items of host's inbox that no Result has settled, in id order, taken or not.
func (s *Store) UnsettledWork(_ context.Context, _ string) ([]InboxItem, error) {
	return nil, errInboxNotYet
}

// MarkTaken records that the host took item id from its inbox at now. It takes no action on an item that host does
// not hold.
func (s *Store) MarkTaken(_ context.Context, _ string, _ int64, _ time.Time) error {
	return errInboxNotYet
}

// SettleWork records result as the Result of item id in host's inbox, settled at now. The bool reports whether this
// call settled the item: it is false when the item was already settled or host does not hold it.
func (s *Store) SettleWork(_ context.Context, _ string, _ int64, _ []byte, _ time.Time) (bool, error) {
	return false, errInboxNotYet
}

// InboxStats returns, for each host with untaken inbox items, how many there are and when the oldest was queued. A
// host with none is absent from the map. It reads on the store's read connection and returns an error that matches
// ErrUnavailable when the store file is missing or the database is busy.
func (r *Reader) InboxStats(_ context.Context) (map[string]InboxStat, error) {
	return nil, errInboxNotYet
}
