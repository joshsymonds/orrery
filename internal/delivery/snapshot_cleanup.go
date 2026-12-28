package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// The reader only needs to open the completed pack within this window.
// An open descriptor survives unlink. Packing itself has no time limit.
const snapshotLease = 10 * time.Minute

// The timer covers a vanished controller. A subsequent snapshot also scans
// the private snapshot namespace in case the node itself restarted.
func leaseSnapshot(dir string) error {
	now := time.Now()
	if err := os.Chtimes(dir, now, now); err != nil {
		return fmt.Errorf("date snapshot: %w", err)
	}
	time.AfterFunc(snapshotLease, func() {
		if err := expireSnapshot(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).
				Warn("snapshot expiry failed, will retry on next snapshot", "error", err)
		}
	})
	return nil
}

func sweepSnapshots(parent string) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return fmt.Errorf("list snapshots: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		err = expireSnapshot(filepath.Join(parent, entry.Name()))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("expire snapshot: %w", err)
		}
	}
	return nil
}

func expireSnapshot(dir string) error {
	info, err := os.Stat(dir)
	if err != nil || time.Since(info.ModTime()) < snapshotLease {
		return errors.Join(err)
	}
	lock, err := holder.Lock(filepath.Join(dir, "packing"))
	if errors.Is(err, holder.ErrLocked) {
		return nil
	}
	if err != nil {
		return errors.Join(err)
	}
	defer lock.Close()
	// A writer may have finished between Stat and Lock.
	info, err = os.Stat(dir)
	if err != nil || time.Since(info.ModTime()) < snapshotLease {
		return errors.Join(err)
	}
	return errors.Join(os.RemoveAll(dir))
}

// A failed call may have finished on the node. Recover the host root with
// a read-only probe and leave expiry to the node if still disconnected.
func removeSnapshot(ctx context.Context, target commandTarget, id, root string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), contactLimit)
	defer cancel()
	if root == "" {
		answer, err := target.send(cleanup, &wire.CommandWork{Operation: sampleCommand, Execution: id})
		if err != nil {
			return fmt.Errorf("locate remote snapshot: %w", err)
		}
		root = filepath.Join(answer.Root, "snapshots")
	}
	if !filepath.IsAbs(root) {
		return errors.New("invalid snapshot root")
	}
	if err := target.RemoveAll(cleanup, filepath.Join(root, "commands", id)); err != nil {
		return fmt.Errorf("remove remote snapshot: %w", err)
	}
	return nil
}
