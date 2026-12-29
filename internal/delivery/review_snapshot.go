package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

// Only static Review uses the shared tree. An experiment can capture commands
// and needs its own project environment even though its step is read-only.
func staticReviewer(i *v1.Invocation) bool {
	return i.Role == reviewer && !projectRole(i)
}

func (c *Controller) snapshotDir(s *state, i *v1.Invocation) string {
	key := cmp.Or(i.Host, c.placementHost(s)) + "\x00" + s.roleRepository(i) + "\x00" + i.Base
	return filepath.Join(c.root, fmt.Sprintf("review-%x", sha256.Sum256([]byte(key))))
}

// Different Designs can inspect the same commit. Serialize creation through
// publication of the step row against the last reader's cleanup, never the review.
func (c *Controller) lockSnapshot(dir string) func() {
	c.mu.Lock()
	for c.snapshots[dir] != nil {
		wait := c.snapshots[dir]
		c.mu.Unlock()
		<-wait
		c.mu.Lock()
	}
	c.snapshots[dir] = make(chan struct{})
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		close(c.snapshots[dir])
		delete(c.snapshots, dir)
		c.mu.Unlock()
	}
}

// The portable repository already has an exact detached checkout. Additional
// readers need neither a second tree nor another transfer from the controller.
func placeSnapshot(ctx context.Context, to portable.Location, repo, base string, track roleTracking) error {
	info, err := to.Host.Lstat(ctx, to.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.Join(portable.CopyTracked(ctx, localSource(repo), to, base, track.source()))
	}
	if err != nil {
		return fmt.Errorf("inspect review snapshot %s: %w", to.Dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("review snapshot %s is not a directory", to.Dir)
	}
	return cleanSource(ctx, to, base)
}

// Open step rows survive controller restarts, including held readers. The
// caller holds the snapshot lock. Keep the tree if readership is uncertain.
func (c *Controller) releaseSnapshot(ctx context.Context, repo, host, dir, base string) {
	rows, err := c.db.RunningStepListings(ctx)
	if err != nil {
		c.log.InfoContext(ctx, "kept review snapshot", "directory", dir, "reason", err)
		return
	}
	for _, row := range rows {
		if row.Host == host && row.Worktree == dir {
			return
		}
	}
	if host == c.host {
		c.cleanup(ctx, repo, dir)
		return
	}
	h, err := c.placementFiles(host)
	if err == nil {
		remote, cancel := c.steps.DeliveryContext(ctx, host)
		defer cancel()
		err = discardSource(remote, portable.Location{Host: h, Dir: dir}, base)
	}
	if err != nil && ctx.Err() == nil {
		c.log.InfoContext(ctx, "kept review snapshot", "host", host, "directory", dir, "reason", err)
	}
}
