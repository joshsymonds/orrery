package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// captureWorktreeHashDigits is how many hex digits of the sha256 of a repository name its capture worktrees.
const captureWorktreeHashDigits = 12

// captureWorktreePath returns the path of the capture worktree at commit of repository, under worktrees, the directory the
// capture worktrees are added under. It names the repository and the commit and no capture, so the captures at one commit
// share it.
func captureWorktreePath(worktrees, repository, commit string) string {
	sum := sha256.Sum256([]byte(repository))
	name := hex.EncodeToString(sum[:])[:captureWorktreeHashDigits] + "-" + commit
	return filepath.Join(worktrees, name)
}

// captureTurnKey names the captures that take turns in one worktree: the captures of one host's epics at one commit of one
// repository.
type captureTurnKey struct {
	host       string
	repository string
	commit     string
}

// captureTurns serializes the captures that share a commit's worktree, and the adds and removals of capture worktrees. A
// capture takes the turn in its worktree before it resets the worktree and asks for its gate pool member, and it gives the
// turn up once its run ends. Different commits have separate turn queues.
//
// mu guards lanes and is never held during a host call. worktrees serializes checkout changes, including proof
// cleanup. A cancelled caller can stop waiting for another host without interrupting that host's operation.
type captureTurns struct {
	worktrees *semaphore.Weighted
	mu        sync.Mutex
	lanes     map[captureTurnKey]*captureLane
}

// captureLane is the state of one worktree while anything uses it: the captures queued for its turn in queue order, the
// id of the capture holding the turn, and how many holds (see Captures.WorktreeAt) keep it. A lane exists only while one of
// those is set.
type captureLane struct {
	queue  []*captureTurnEntry
	holder string
	holds  int
}

// captureTurnEntry is a capture queued for a turn: its id, when it was created, whether it is ahead, which queues a readopted
// capture before the captures that were not readopted, and granted, which closes once the turn is its.
type captureTurnEntry struct {
	id      string
	created time.Time
	ahead   bool
	granted chan struct{}
}

// newCaptureTurns returns the turns of no worktree.
func newCaptureTurns() *captureTurns {
	return &captureTurns{worktrees: semaphore.NewWeighted(1), lanes: map[captureTurnKey]*captureLane{}}
}

// before reports whether a comes before b in the queue: an ahead capture before one that is not, then by creation, then by id.
func (a *captureTurnEntry) before(other *captureTurnEntry) bool {
	if a.ahead != other.ahead {
		return a.ahead
	}
	if !a.created.Equal(other.created) {
		return a.created.Before(other.created)
	}
	return a.id < other.id
}

// take queues capture id, created at created, for the turn in the worktree at key, and waits until it holds the turn. It
// returns the function that gives the turn up. A capture whose ctx ends before it holds the turn leaves the queue, and take
// returns an error that wraps the cause of ctx, so that capture holds no gate pool member.
func (t *captureTurns) take(ctx context.Context, key captureTurnKey, id string, created time.Time) (func(), error) {
	return t.wait(ctx, key, t.queue(key, id, created, false))
}

// queue queues capture id, created at created, for the turn in the worktree at key, and grants the turn at once when nothing
// holds it. An ahead capture is queued before the captures that are not ahead. The caller then waits for the turn with wait,
// or takes the capture out of the queue with leave.
func (t *captureTurns) queue(key captureTurnKey, id string, created time.Time, ahead bool) *captureTurnEntry {
	entry := &captureTurnEntry{id: id, created: created, ahead: ahead, granted: make(chan struct{})}
	t.mu.Lock()
	defer t.mu.Unlock()
	lane := t.laneLocked(key)
	lane.enqueue(entry)
	lane.grant()
	return entry
}

// wait waits until entry holds the turn at key, and returns the function that gives the turn up. When ctx ends first, the
// capture leaves the turn (see leave), and wait returns an error that wraps the cause of ctx.
func (t *captureTurns) wait(ctx context.Context, key captureTurnKey, entry *captureTurnEntry) (func(), error) {
	select {
	case <-entry.granted:
		return func() { t.release(key) }, nil
	case <-ctx.Done():
	}
	t.leave(key, entry)
	return nil, fmt.Errorf("wait for the turn of capture %s: %w", entry.id, context.Cause(ctx))
}

// leave takes entry out of the turns at key: it leaves the queue, or gives up the turn when it holds it.
func (t *captureTurns) leave(key captureTurnKey, entry *captureTurnEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-entry.granted:
		t.releaseLocked(key)
	default:
		t.lanes[key].dequeue(entry)
		t.dropIfIdleLocked(key)
	}
}

// release gives up the turn held at key and grants it to the next queued capture.
func (t *captureTurns) release(key captureTurnKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.releaseLocked(key)
}

// releaseLocked is release, with mu held. The lane of key exists while its turn is held.
func (t *captureTurns) releaseLocked(key captureTurnKey) {
	lane := t.lanes[key]
	lane.holder = ""
	lane.grant()
	t.dropIfIdleLocked(key)
}

// addWorktree adds the capture worktree at path on host, at commit of repo, when it is absent.
func (t *captureTurns) addWorktree(ctx context.Context, host hostexec.Host, repo, commit, path string) error {
	if err := t.worktrees.Acquire(ctx, 1); err != nil {
		return fmt.Errorf("waiting to add capture worktree: %w", err)
	}
	defer t.worktrees.Release(1)
	return captureEnsureWorktree(ctx, host, repo, commit, path)
}

// hold keeps the worktree at key from being removed while the hold lasts, and adds it at path on host when it is absent. It
// does not wait for a turn. A failure to add the worktree takes the hold back.
func (t *captureTurns) hold(ctx context.Context, key captureTurnKey, host hostexec.Host, path string) error {
	t.mu.Lock()
	t.laneLocked(key).holds++
	t.mu.Unlock()
	if err := t.addWorktree(ctx, host, key.repository, key.commit, path); err != nil {
		t.unhold(key)
		return err
	}
	return nil
}

// unhold gives up one hold of the worktree at key.
func (t *captureTurns) unhold(key captureTurnKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lanes[key].holds--
	t.dropIfIdleLocked(key)
}

// removeIfIdle runs remove, which removes the worktree at key, when nothing uses it: no capture is queued for its turn or
// holds it, and no hold keeps it. Otherwise it does nothing.
func (t *captureTurns) removeIfIdle(ctx context.Context, key captureTurnKey, remove func() error) error {
	if err := t.worktrees.Acquire(ctx, 1); err != nil {
		return fmt.Errorf("waiting to retire capture worktree: %w", err)
	}
	defer t.worktrees.Release(1)
	// A user arriving after this check must ensure the checkout under worktrees before using it.
	t.mu.Lock()
	busy := t.lanes[key] != nil
	t.mu.Unlock()
	if busy {
		return nil
	}
	return remove()
}

// laneLocked returns the lane at key, which it makes when there is none. mu is held.
func (t *captureTurns) laneLocked(key captureTurnKey) *captureLane {
	lane := t.lanes[key]
	if lane == nil {
		lane = &captureLane{}
		t.lanes[key] = lane
	}
	return lane
}

// dropIfIdleLocked forgets the lane at key once nothing uses it. mu is held.
func (t *captureTurns) dropIfIdleLocked(key captureTurnKey) {
	lane := t.lanes[key]
	if lane != nil && lane.holder == "" && len(lane.queue) == 0 && lane.holds == 0 {
		delete(t.lanes, key)
	}
}

// enqueue adds entry to the queue of l, in stored order.
func (l *captureLane) enqueue(entry *captureTurnEntry) {
	at := slices.IndexFunc(l.queue, entry.before)
	if at < 0 {
		at = len(l.queue)
	}
	l.queue = slices.Insert(l.queue, at, entry)
}

// dequeue removes entry from the queue of l.
func (l *captureLane) dequeue(entry *captureTurnEntry) {
	l.queue = slices.DeleteFunc(l.queue, func(queued *captureTurnEntry) bool { return queued == entry })
}

// grant gives the turn of l to the first queued capture, when no capture holds it.
func (l *captureLane) grant() {
	if l.holder != "" || len(l.queue) == 0 {
		return
	}
	next := l.queue[0]
	l.queue = l.queue[1:]
	l.holder = next.id
	close(next.granted)
}

// retire removes the capture worktree at key on host once nothing needs it: no capture at its commit is queued or running,
// no hold keeps it, and no captured brief at its commit is open. While any of those holds, the worktree is left in place,
// and the next capture end or hold release at the commit that finds none of them holding removes it. The removal ends with
// ctx, and with EndRetirements, since its host may never answer.
func (c *Captures) retire(ctx context.Context, host hostexec.Host, key captureTurnKey) error {
	open, err := c.store.CountOpenBriefsAt(context.WithoutCancel(ctx), key.repository, key.commit)
	if err != nil {
		return fmt.Errorf("count open briefs at %s: %w", key.commit, err)
	}
	if open > 0 {
		return nil
	}
	path := captureWorktreePath(c.captures.worktrees, key.repository, key.commit)
	removeCtx, cancel := cancelOnClose(ctx, c.retirementsEnded)
	defer cancel()
	return c.turns.removeIfIdle(removeCtx, key, func() error {
		return removeStepWorktree(removeCtx, host, key.repository, path)
	})
}

// retireWorktree retires the worktree capture ran in, once the briefs of capture are settled. A failure is logged, and the
// worktree is left: the next capture at its commit reuses it, and a later end at that commit retires it. It reports whether
// the retirement ran its course, which one that failed once EndRetirements was called did not.
func (c *Captures) retireWorktree(ctx context.Context, capture store.Capture) bool {
	ctx = context.WithoutCancel(ctx)
	name, host, err := hostOfRecord(ctx, c.store, c.hosts, capture.Epic, capture.Host)
	if err == nil {
		key := captureTurnKey{host: name, repository: capture.Repository, commit: capture.Commit}
		err = c.retire(ctx, host, key)
	}
	if err == nil {
		return true
	}
	c.logger.WarnContext(ctx, "capture worktree not retired", "capture", capture.ID, "err", err)
	select {
	case <-c.retirementsEnded:
		return false
	default:
		return true
	}
}

// epicHostNamed returns the name of the host epic is stored on and the Host of that name.
func (c *Captures) epicHostNamed(ctx context.Context, epic string) (string, hostexec.Host, error) {
	name, err := c.store.EpicHost(ctx, epic)
	if err != nil {
		return "", nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	host, err := c.hosts.Host(name)
	if err != nil {
		return "", nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	return name, host, nil
}

// WorktreeAt returns the path of the capture worktree of epic's repository at commit, on the host the epic is stored on,
// and adds it when it is absent. It does not wait for a turn, since it only reads the worktree. The release function gives
// the hold up, and then removes the worktree once nothing else needs it (see retire). ctx covers the release too: the
// gatherers' Close ends it and waits for the release, so a removal that went on without it would hold the shutdown.
// A caller can leave the queue for an add even when a different host has stopped answering.
func (c *Captures) WorktreeAt(ctx context.Context, epic, commit string) (string, func(), error) {
	row, err := c.store.Epic(ctx, epic)
	if err != nil {
		return "", nil, fmt.Errorf("worktree of epic %s: %w", epic, err)
	}
	name, host, err := c.epicHostNamed(ctx, epic)
	if err != nil {
		return "", nil, fmt.Errorf("worktree of epic %s: %w", epic, err)
	}
	resolved, err := stepGitResolve(ctx, host, row.Repository, commit)
	if err != nil {
		return "", nil, fmt.Errorf("worktree of epic %s: commit %q does not resolve: %w", epic, commit, err)
	}
	key := captureTurnKey{host: name, repository: row.Repository, commit: resolved}
	path := captureWorktreePath(c.captures.worktrees, row.Repository, resolved)
	if err = c.turns.hold(ctx, key, host, path); err != nil {
		return "", nil, fmt.Errorf("worktree of epic %s at %s: %w", epic, resolved, err)
	}
	release := func() {
		c.turns.unhold(key)
		if retireErr := c.retire(ctx, host, key); retireErr != nil {
			c.logger.WarnContext(ctx, "worktree not retired", "epic", epic, "commit", resolved, "err", retireErr)
		}
	}
	return path, release, nil
}
