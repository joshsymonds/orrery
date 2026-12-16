package fleettransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ActivityView is the destination's own independent reading of what it runs
// and whether its collection is clear. The owner that holds this
// destination's custody supplies it; the controller never supplies it.
type ActivityView struct {
	Running                   []ActivityIdentity
	Complete, CollectionClear bool
	Authenticated             bool
	ObservedAt, ValidUntil    time.Time
}

// ActivityInventory reads ActivityView. A failed read is uncertain and refuses.
type ActivityInventory interface {
	Inventory(ctx context.Context) (ActivityView, error)
}

// ActivityOwner is the destination side of ActivityExclusion. It holds at
// most one exclusion for the private root. The exclusion is a durable record
// in that root, created without replacement and removed only by an exact
// Release. It never expires. A new owner process keeps the record but reads
// it as stale, so no effect can be claimed until the exact lease is released.
type ActivityOwner struct {
	root       string
	boot       string
	connection uint64
	inventory  ActivityInventory
	now        func() time.Time
	mu         sync.Mutex
}

var _ ActivityExclusion = (*ActivityOwner)(nil)

const (
	activityRecord = "activity-exclusion.json"
	activitySeq    = "activity-generation"
)

// NewActivityOwner binds the exclusion to one private root, one destination
// boot and one owner-process connection. Each argument is required.
func NewActivityOwner(
	root, boot string,
	connection uint64,
	inventory ActivityInventory,
	now func() time.Time,
) (*ActivityOwner, error) {
	if root == "" || boot == "" || connection == 0 || inventory == nil || now == nil {
		return nil, ErrActivityRefused
	}
	return &ActivityOwner{root: root, boot: boot, connection: connection, inventory: inventory, now: now}, nil
}

func (o *ActivityOwner) recordPath() string { return filepath.Join(o.root, activityRecord) }

// load returns the durable lease. A record that cannot be read or parsed is
// an error, never a missing lease.
func (o *ActivityOwner) load() (ActivityLease, bool, error) {
	data, err := os.ReadFile(o.recordPath())
	if errors.Is(err, fs.ErrNotExist) {
		return ActivityLease{}, false, nil
	}
	if err != nil {
		return ActivityLease{}, false, fmt.Errorf("read activity record: %w", err)
	}
	var lease ActivityLease
	if err := json.Unmarshal(data, &lease); err != nil {
		return ActivityLease{}, false, fmt.Errorf("parse activity record: %w", err)
	}
	return lease, true, nil
}

// create publishes the record exclusively: a complete temporary file is linked
// to the record path, which fails when a record already exists.
func (o *ActivityOwner) create(lease ActivityLease) error {
	data, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(o.root, "activity-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), o.recordPath()); err != nil {
		return err
	}
	return o.syncRoot()
}

func (o *ActivityOwner) syncRoot() error {
	dir, err := os.Open(filepath.Clean(o.root))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// nextGeneration advances the durable counter so that a generation is never
// reused, even after the exclusion it named has been released.
func (o *ActivityOwner) nextGeneration() (uint64, error) {
	path := filepath.Join(o.root, activitySeq)
	var current uint64
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return 0, err
	default:
		if current, err = strconv.ParseUint(string(data), 10, 64); err != nil {
			return 0, fmt.Errorf("parse activity generation: %w", err)
		}
	}
	next := current + 1
	tmp, err := os.CreateTemp(o.root, "activity-gen-*.tmp")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.WriteString(strconv.FormatUint(next, 10))
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return 0, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return 0, err
	}
	return next, o.syncRoot()
}

// sole reports whether view proves that want is the only identity running, the
// collection is clear, and the reading is fresh and authenticated at now.
func sole(view ActivityView, want ActivityIdentity, now time.Time) bool {
	return view.Authenticated && view.Complete && view.CollectionClear &&
		!view.ObservedAt.IsZero() && !now.Before(view.ObservedAt) && now.Before(view.ValidUntil) &&
		len(view.Running) == 1 && view.Running[0] == want
}

// Acquire holds exclusion for exactly want when it is the sole running identity
// and collection is clear. It never re-issues while any exclusion is held.
func (o *ActivityOwner) Acquire(ctx context.Context, want ActivityIdentity) (ActivityLease, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !want.Complete() {
		return ActivityLease{}, ErrActivityRefused
	}
	// The exclusive activity lock refuses any competing collection or custody
	// in this root, and any other owner, from the held check through the
	// durable publication below.
	lock, err := lockActivity(o.root, true)
	if err != nil {
		return ActivityLease{}, errors.Join(ErrActivityRefused, err)
	}
	defer func() { _ = lock.Close() }()
	if _, held, err := o.load(); err != nil || held {
		return ActivityLease{}, errors.Join(ErrActivityRefused, err)
	}
	view, err := o.inventory.Inventory(ctx)
	if err != nil || !sole(view, want, o.now()) {
		return ActivityLease{}, errors.Join(ErrActivityRefused, err)
	}
	generation, err := o.nextGeneration()
	if err != nil {
		return ActivityLease{}, errors.Join(ErrActivityRefused, err)
	}
	lease := ActivityLease{Identity: want, BootID: o.boot, Generation: generation, Connection: o.connection}
	if err := o.create(lease); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ActivityLease{}, ErrActivityRefused
		}
		// The record may have been published before the failure was seen.
		return ActivityLease{}, errors.Join(ErrActivityLost, err)
	}
	return lease, nil
}

// Recover returns the durable lease for exactly want. It never acquires.
func (o *ActivityOwner) Recover(_ context.Context, want ActivityIdentity) (ActivityLease, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	lease, held, err := o.load()
	if err != nil {
		return ActivityLease{}, false, errors.Join(ErrActivityLost, err)
	}
	if !held || lease.Identity != want {
		return ActivityLease{}, false, nil
	}
	return lease, true, nil
}

// held reports whether the durable record is exactly lease.
func (o *ActivityOwner) held(lease ActivityLease) error {
	current, held, err := o.load()
	if err != nil {
		return errors.Join(ErrActivityLost, err)
	}
	if !held || current != lease {
		return ErrActivityRefused
	}
	return nil
}

// Read reports the destination's current state under exactly the held lease.
// Only a lease taken by this owner process on this boot reads as current.
// The controller's operator decision is not carried on this route, so the
// reading's Decision stays zero and the controller refuses any interrupt.
func (o *ActivityOwner) Read(ctx context.Context, lease ActivityLease) (ActivityReading, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.held(lease); err != nil {
		return ActivityReading{}, err
	}
	if lease.BootID != o.boot || lease.Connection != o.connection {
		return ActivityReading{}, ErrActivityStale
	}
	view, err := o.inventory.Inventory(ctx)
	if err != nil {
		return ActivityReading{}, errors.Join(ErrActivityLost, err)
	}
	return ActivityReading{
		BootID:          lease.BootID,
		Generation:      lease.Generation,
		Connection:      lease.Connection,
		ObservedAt:      view.ObservedAt,
		ValidUntil:      view.ValidUntil,
		Authenticated:   view.Authenticated,
		Running:         view.Running,
		Complete:        view.Complete,
		CollectionClear: view.CollectionClear,
	}, nil
}

// Release ends exclusion only for the exact durable lease. It is never applied
// to a foreign, stale or uncertain lease, and it does not check the connection
// so that a restarted controller can end what this destination still holds.
// The exact check and removal run under the root's exclusive custody, so no
// independent owner instance can interleave between them; a contended Release
// is refused and may be asked again.
func (o *ActivityOwner) Release(_ context.Context, lease ActivityLease) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	lock, err := lockActivity(o.root, true)
	if err != nil {
		return errors.Join(ErrActivityRefused, err)
	}
	defer func() { _ = lock.Close() }()
	if err := o.held(lease); err != nil {
		return err
	}
	if err := os.Remove(o.recordPath()); err != nil {
		return errors.Join(ErrActivityLost, err)
	}
	return o.syncRoot()
}

// activityExclusionHeld reports whether an exclusion is durable in root. Work
// that competes with a held exclusion is refused from the same custody.
func activityExclusionHeld(root string) (bool, error) {
	owner := ActivityOwner{root: root}
	_, held, err := owner.load()
	return held, err
}

// shareActivity takes the root's shared custody for one effect that competes
// with an exclusion: collection, acknowledgement, cleanup and admission. It is
// refused while an exclusion is held or being decided, and an unreadable record
// refuses too. The caller holds the custody until the effect and its reply are
// delivered, then calls release. Live follow never holds it, so an interrupt
// stays possible.
func shareActivity(root string) (release func(), err error) {
	lock, err := lockActivity(root, false)
	if err != nil {
		return nil, err
	}
	if held, err := activityExclusionHeld(root); err != nil || held {
		return nil, errors.Join(ErrActivityRefused, err, lock.Close())
	}
	return func() { _ = lock.Close() }, nil
}

// activityLockSuffix names the activity lock beside a private root.
const activityLockSuffix = ".activity-lock"

// lockActivity takes the root's activity lock: an advisory flock on a file that
// sits beside the private root and is named for it. Every competing activity and
// the exclusion share that one lock. It is not inside the root, so the root holds
// no extra residue, and it is not the root directory, which the ownership store
// locks exclusively for each save. The lock is held only for one check and
// publication, or one collection's life. The kernel releases it when its holder
// dies, so no crashed holder blocks the root. Exclusive refuses while any holder
// exists, and shared refuses only while an exclusive holder does. The root's
// parent must already exist; the caller initializes the root. The caller closes
// the returned file to release the lock.
func lockActivity(root string, exclusive bool) (*os.File, error) {
	file, err := os.OpenFile(filepath.Clean(root)+activityLockSuffix,
		os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errors.Join(ErrActivityRefused, err)
	}
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	if err := unix.Flock(int(file.Fd()), how|unix.LOCK_NB); err != nil {
		return nil, errors.Join(ErrActivityRefused, err, file.Close())
	}
	return file, nil
}
