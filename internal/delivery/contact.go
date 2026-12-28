package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
)

const (
	// silentLimit is how long a connection may move nothing before it is given up and made again. A host is also silent
	// while it verifies or stores a large file, and then starts anew when it is asked again, so a run that meets the limit
	// waits twice as long the next time.
	silentLimit = 2 * time.Minute
	// owedFile marks a run that has ended here while its host has not confirmed that nothing is left of it.
	owedFile = "owed"
	// owedAtMost is the longest pause between two attempts to clean up on a host that does not answer.
	owedAtMost = time.Hour
	// ratedBytes is the smallest transfer that says how fast a connection is.
	ratedBytes = mebibyte
)

// debt is a cleanup that a host still owes.
type debt struct {
	host  string
	pause time.Duration
	next  time.Time
	busy  bool
}

// loadDebts finds the cleanups that an earlier controller had to leave.
func (c *Controller) loadDebts() error {
	root := filepath.Join(c.root, "commands")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list owed cleanups: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if !exists(dir, owedFile) {
			continue
		}
		f, readErr := readRecord[flight](dir, flightFile)
		if readErr == nil && f.Reservation.Request.ID != entry.Name() {
			readErr = fmt.Errorf("cleanup in %s belongs to another request", dir)
		}
		if readErr != nil {
			err = errors.Join(err, fmt.Errorf("load cleanup %s: %w", entry.Name(), readErr))
			continue
		}
		c.owe(f)
	}
	return err
}

func (c *Controller) owe(f *flight) {
	c.placing.Lock()
	defer c.placing.Unlock()
	if c.placing.debts[f.Reservation.Request.ID] != nil {
		return
	}
	c.placing.debts[f.Reservation.Request.ID] = &debt{host: f.Target.Host, pause: retryAfter, next: c.now()}
}

// collectDebts asks for each cleanup that is due, and returns when the next one is. Zero means that none is owed.
func (c *Controller) collectDebts(ctx context.Context) time.Duration {
	c.placing.Lock()
	defer c.placing.Unlock()
	var next time.Duration
	// Serialize cleanups per worker. Its current contact wakes the fleet
	// on completion. Routine capacity samples do not reset retry backoff.
	busy := make(map[string]bool)
	for _, d := range c.placing.debts {
		if d.busy {
			busy[d.host] = true
		}
	}
	for id, d := range c.placing.debts {
		if busy[d.host] {
			continue
		}
		if wait := d.next.Sub(c.now()); wait > 0 {
			next = sooner(next, wait)
			continue
		}
		d.busy, busy[d.host] = true, true
		patience := silentLimit + d.pause
		c.wg.Go(func() {
			contact, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			gone, err := c.collectDebt(contact, id)
			if err != nil && ctx.Err() == nil {
				c.log.InfoContext(ctx, "cleanup is still owed", "execution", id, "host", d.host, "error", err)
			}
			c.placing.Lock()
			d.busy, d.next, d.pause = false, c.now().Add(d.pause), min(d.pause+d.pause, owedAtMost)
			if gone {
				delete(c.placing.debts, id)
			}
			c.placing.Unlock()
			c.wakeFleet()
		})
	}
	return next
}

// sooner returns the shorter of two waits, where zero is no wait at all.
func sooner(a, b time.Duration) time.Duration {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

// collectDebt ends what is left of a settled run on its host and removes its files. It reports a debt that is paid, or
// that nobody can pay any more because the host was rebuilt.
func (c *Controller) collectDebt(ctx context.Context, execution string) (bool, error) {
	dir := c.flightDir(execution)
	f, err := readRecord[flight](dir, flightFile)
	if err != nil {
		return false, err
	}
	if !f.Closed {
		return false, errors.New("the account of the run is still open")
	}
	if f.Reservation.Request.ID != execution {
		return false, fmt.Errorf("cleanup in %s belongs to another request", dir)
	}
	if failure := c.recoverDebt(ctx, dir, f); failure != nil {
		return false, failure
	}
	host := f.Target.Host
	member, err := c.member(ctx, host)
	if err != nil {
		return errors.Is(err, fleet.ErrUnknown), err
	}
	if member.Target.Root != f.Target.Root {
		return true, fmt.Errorf("%w: %s was rebuilt", transport.ErrTarget, host)
	}
	launch := f.Launch
	if failure := c.cleanupScheduled(ctx, f, true); failure != nil {
		// Stop can confirm a launch even when removing the workspace fails.
		if launch != f.Launch {
			return false, errors.Join(failure, c.track(dir, f, f.Reservation))
		}
		return false, failure
	}
	f.Cleaned = true
	if failure := persist(filepath.Join(dir, flightFile), f); failure != nil {
		return false, failure
	}
	if failure := os.Remove(filepath.Join(dir, owedFile)); failure != nil {
		return false, fmt.Errorf("record the cleanup: %w", failure)
	}
	c.wakeSharers([]string{f.Bearer})
	return true, nil
}

// recoverDebt also runs on retries in the same controller. Its placing loop
// can already have cached the original closure before the host replied.
func (c *Controller) recoverDebt(ctx context.Context, dir string, f *flight) error {
	if f.Reservation.Phase != fleet.Interrupted || f.Launch != "" {
		return nil
	}
	r, ok, err := c.ledger.Lookup(ctx, f.Reservation.Request.ID)
	if err != nil {
		return fmt.Errorf("look up interrupted run: %w", err)
	}
	if !ok {
		return nil
	}
	if r.Ticket != f.Reservation.Ticket {
		return fmt.Errorf("%w: cleanup for another reservation", fleet.ErrFenced)
	}
	return c.recoverStart(dir, f, r)
}
