package clock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/inotify"
)

// The driven clock is a directory the Driver owns. In it, the file named clockName holds the clock's time in unix
// nanoseconds. Each wait a process arms is a file named waitPrefix followed by a random id, which holds the wait's
// length in nanoseconds, so a Driver sees every armed wait. Every file is written whole under a temporary name and
// renamed into place, so a reader sees the old file or the new one, never a part of either, and each rename is an
// event on the directory that a process watches with inotify.
const (
	clockName   = "clock"
	waitPrefix  = "wait-"
	tempPattern = "tmp-*"
)

// Driven is a process's view of a driven clock: the time in a file that a Driver holds and advances. A Driven is a
// Clock. No wait on a driven clock ends on the real clock: time moves only when the Driver advances it, so After and
// AfterFunc fire only once the Driver has advanced the clock past their delay, and Now reads the Driver's time.
//
// Each Driven watches the clock's directory, and a change to the clock file ends the waits it has armed whose
// deadlines have passed, in deadline order. Two processes end their waits independently, so no order holds between
// them. When the clock file cannot be read, Now reports the time read last, no wait ends until a read succeeds, and
// Close returns the error.
type Driven struct {
	path string
	dir  string
	name string
	root *os.Root
	ino  *inotify.Inotify

	readerDone chan struct{}

	mu     sync.Mutex
	closed bool
	last   int64
	errs   error
	waits  []*wait
}

// wait is one armed wait of a Driven: the clock time it ends at, what it does when it ends, and whether it has ended
// or been stopped.
type wait struct {
	deadline int64
	fire     func(now time.Time)
	done     bool
}

// OpenDriven opens the driven clock in the file at path, which NewDriver made, so that the process reads and waits on
// it. Close ends the process's hold on the clock. It fails when the file cannot be read.
func OpenDriven(path string) (*Driven, error) {
	dir, name := filepath.Dir(path), filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, openError(path, err)
	}
	last, readErr := readClock(root, name)
	if readErr != nil {
		return nil, errors.Join(openError(path, readErr), root.Close())
	}
	ino, inoErr := inotify.New()
	if inoErr != nil {
		return nil, errors.Join(openError(path, inoErr), root.Close())
	}
	if _, addErr := ino.Add(dir, unix.IN_MOVED_TO); addErr != nil {
		return nil, errors.Join(openError(path, addErr), ino.Close(), root.Close())
	}
	driven := &Driven{
		path:       path,
		dir:        dir,
		name:       name,
		root:       root,
		ino:        ino,
		readerDone: make(chan struct{}),
		last:       last,
	}
	go driven.run()
	return driven, nil
}

// Now returns the time the driven clock holds.
func (d *Driven) Now() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Unix(0, d.clockLocked())
}

// After returns a channel that receives once the Driver has advanced the clock d past the time of the call. Arming
// the wait is what Driver.AwaitWait sees.
func (d *Driven) After(delay time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	d.arm(delay, func(now time.Time) { ch <- now })
	return ch
}

// AfterFunc arranges for f to run in its own goroutine once the Driver has advanced the clock d past the time of the
// call. Arming the wait is what Driver.AwaitWait sees. stop ends the arming as Clock's AfterFunc says.
func (d *Driven) AfterFunc(delay time.Duration, f func()) (stop func() bool) {
	w := d.arm(delay, func(time.Time) { go f() })
	return func() bool { return d.stop(w) }
}

// Close ends the process's hold on the driven clock. It does not remove the file, which the Driver's directory owns.
// A wait still armed when Close runs never ends in this process, and a wait armed after it never ends either. Close
// returns the errors the clock met while it was held.
func (d *Driven) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	inoErr := d.ino.Close()
	<-d.readerDone
	rootErr := d.root.Close()
	d.mu.Lock()
	defer d.mu.Unlock()
	return errors.Join(d.errs, closeError(d.path, inoErr), closeError(d.path, rootErr))
}

// run ends the waits whose deadlines have passed each time the directory changes, until Close ends the watch or the
// watch fails. Every change is read the same way, including an overflow of the watch's queue, which says only that
// some change was lost.
func (d *Driven) run() {
	defer close(d.readerDone)
	for {
		_, readErr := d.ino.Read()
		d.mu.Lock()
		if readErr != nil {
			if !d.closed {
				d.errs = errors.Join(d.errs, fmt.Errorf("watch %s: %w", d.dir, readErr))
			}
			d.mu.Unlock()
			return
		}
		d.fireLocked(d.clockLocked())
		d.mu.Unlock()
	}
}

// arm records a wait of length delay where the Driver sees it, and adds it to the waits of this process. It ends at
// once when its deadline has already passed.
func (d *Driven) arm(delay time.Duration, fire func(time.Time)) *wait {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return &wait{done: true}
	}
	// The driver may advance as soon as it sees the wait file, even from
	// another process. Fix the deadline before publishing that signal.
	now := d.clockLocked()
	armed := &wait{deadline: now + int64(delay), fire: fire}
	d.waits = append(d.waits, armed)
	if err := d.record(delay); err != nil {
		d.errs = errors.Join(d.errs, fmt.Errorf("record wait: %w", err))
	}
	d.fireLocked(now)
	return armed
}

// record writes the file that tells a Driver of a wait of length delay.
func (d *Driven) record(delay time.Duration) error {
	id, err := newID()
	if err != nil {
		return err
	}
	return publish(d.dir, waitPrefix+id, strconv.FormatInt(int64(delay), 10)+"\n")
}

// stop ends the arming of target. It reports true when target had not ended and is now stopped, and false when target
// has ended, or when the clock has already reached its deadline, so that it ends whether or not its stop was asked for.
func (d *Driven) stop(target *wait) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if target.done || (!d.closed && d.clockLocked() >= target.deadline) {
		return false
	}
	target.done = true
	for i, other := range d.waits {
		if other == target {
			d.waits = append(d.waits[:i], d.waits[i+1:]...)
			break
		}
	}
	return true
}

// fireLocked ends each armed wait whose deadline is at or before now, in deadline order. The caller holds d.mu.
func (d *Driven) fireLocked(now int64) {
	sort.SliceStable(d.waits, func(i, j int) bool { return d.waits[i].deadline < d.waits[j].deadline })
	var due []*wait
	kept := d.waits[:0]
	for _, w := range d.waits {
		if w.deadline <= now {
			due = append(due, w)
		} else {
			kept = append(kept, w)
		}
	}
	d.waits = kept
	for _, w := range due {
		w.done = true
		w.fire(time.Unix(0, now))
	}
}

// clockLocked returns the time the clock holds. When the clock file cannot be read, it returns the time read last and
// keeps the error for Close. The caller holds d.mu.
func (d *Driven) clockLocked() int64 {
	now, err := readClock(d.root, d.name)
	if err != nil {
		d.errs = errors.Join(d.errs, err)
		return d.last
	}
	d.last = now
	return now
}

// Driver is the test's side of a driven clock. It holds the time that the processes reading the clock see, advances
// it, and waits for processes to arm waits on it. Nothing on the clock ends on the real clock: time moves only through
// Advance. Make a Driver with NewDriver, and set Env in the environment of each process that reads the clock.
type Driver struct {
	dir  string
	path string

	mu  sync.Mutex
	now int64
}

// NewDriver makes a driven clock in a file in dir, with start as its time, and returns the Driver that holds it. The
// caller owns dir and removes it when the test ends.
func NewDriver(dir string, start time.Time) (*Driver, error) {
	d := &Driver{dir: dir, path: filepath.Join(dir, clockName), now: start.UnixNano()}
	if err := publish(dir, clockName, formatClock(d.now)); err != nil {
		return nil, fmt.Errorf("make driven clock: %w", err)
	}
	return d, nil
}

// Path returns the file that holds the driven clock. OpenDriven opens that file, and Env names it.
func (d *Driver) Path() string {
	return d.path
}

// Env returns the environment entry "ORRERY_CLOCK=<path>" that points a process at the driven clock.
func (d *Driver) Env() string {
	return Env + "=" + d.path
}

// Now returns the time the driven clock holds.
func (d *Driver) Now() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Unix(0, d.now)
}

// Advance moves the driven clock forward by delta, and ends each wait on it whose delay has passed. It returns an error
// when delta is negative or the clock's file cannot be written, and then the clock does not move.
func (d *Driver) Advance(delta time.Duration) error {
	if delta < 0 {
		return fmt.Errorf("advance driven clock by %v: negative", delta)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	next := d.now + int64(delta)
	if err := publish(d.dir, clockName, formatClock(next)); err != nil {
		return fmt.Errorf("advance driven clock: %w", err)
	}
	d.now = next
	return nil
}

// followStep is how far apart Follow advances the clock with the wall clock.
const followStep = 100 * time.Millisecond

// Follow advances the clock in step with the wall clock until ctx ends: every followStep it advances the clock by the
// wall time that has passed since its last advance, so a wait on the clock ends once the wall time it asks for has
// passed. Follow blocks. It returns nil once ctx ends, and no advance happens after that. It returns the error of an
// Advance, and then the clock stops following, rather than dropping that error.
func (d *Driver) Follow(ctx context.Context) error {
	ticker := time.NewTicker(followStep)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			if ctx.Err() != nil {
				return nil
			}
			if err := d.Advance(now.Sub(last)); err != nil {
				return fmt.Errorf("follow the wall clock: %w", err)
			}
			last = now
		}
	}
}

// AwaitWait returns once some process waiting on the clock has armed a wait of at least atLeast, and returns the length
// of the shortest such wait. A wait armed before the call counts. It is the signal a test waits on instead of sleeping.
// It returns ctx's error if ctx ends before such a wait is armed.
func (d *Driver) AwaitWait(ctx context.Context, atLeast time.Duration) (time.Duration, error) {
	return d.await(ctx, 1, func(length time.Duration) bool { return length >= atLeast })
}

// AwaitWaitOf returns once some process waiting on the clock has armed a wait of exactly length. A wait armed before the
// call counts, and a wait of any other length does not. It returns ctx's error if ctx ends before such a wait is armed.
func (d *Driver) AwaitWaitOf(ctx context.Context, length time.Duration) error {
	return d.AwaitWaitsOf(ctx, length, 1)
}

// AwaitWaitsOf returns once count waits of exactly length have been armed on the clock. A wait counts from when it is
// armed, and still counts once it has ended, so a process that arms the same wait each time round a loop has finished
// the round its first wait began once a second is armed. It returns ctx's error if ctx ends first.
func (d *Driver) AwaitWaitsOf(ctx context.Context, length time.Duration, count int) error {
	_, err := d.await(ctx, count, func(n time.Duration) bool { return n == length })
	return err
}

// await returns once count armed waits match, and returns the length of the shortest matching wait. It is the watch
// behind AwaitWait, AwaitWaitOf and AwaitWaitsOf.
func (d *Driver) await(
	ctx context.Context, count int, match func(time.Duration) bool,
) (length time.Duration, err error) {
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		return 0, fmt.Errorf("await wait: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("await wait: %w", closeErr))
		}
	}()
	ino, err := inotify.New()
	if err != nil {
		return 0, fmt.Errorf("await wait: %w", err)
	}
	defer func() {
		if closeErr := ino.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("await wait: %w", closeErr))
		}
	}()
	// The watch is added before the first scan, so no wait armed after the scan goes unseen.
	if _, addErr := ino.Add(d.dir, unix.IN_MOVED_TO); addErr != nil {
		return 0, fmt.Errorf("await wait: %w", addErr)
	}
	return d.awaitWait(ctx, root, ino, count, match)
}

// awaitWait scans for matching waits, then reads ino for the next change of the directory, until count waits match or
// ctx ends.
func (d *Driver) awaitWait(
	ctx context.Context, root *os.Root, ino *inotify.Inotify, count int, match func(time.Duration) bool,
) (time.Duration, error) {
	for {
		length, found, err := shortestWait(d.dir, root, match)
		if err != nil || found >= count {
			return length, err
		}
		changed := make(chan error, 1)
		go func() {
			_, readErr := ino.Read()
			changed <- readErr
		}()
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("await wait: %w", ctx.Err())
		case readErr := <-changed:
			if readErr != nil {
				return 0, fmt.Errorf("await wait: %w", readErr)
			}
		}
	}
}

// shortestWait returns the length of the shortest armed wait in dir that match accepts, and how many it accepts.
func shortestWait(dir string, root *os.Root, match func(time.Duration) bool) (time.Duration, int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, fmt.Errorf("await wait: %w", err)
	}
	var shortest time.Duration
	found := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), waitPrefix) {
			continue
		}
		length, readErr := readWait(root, entry.Name())
		if readErr != nil {
			return 0, 0, readErr
		}
		if !match(length) {
			continue
		}
		if found == 0 || length < shortest {
			shortest = length
		}
		found++
	}
	return shortest, found, nil
}

// readWait returns the length the wait record name holds in root.
func readWait(root *os.Root, name string) (time.Duration, error) {
	b, err := root.ReadFile(name)
	if err != nil {
		return 0, fmt.Errorf("await wait: %w", err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("await wait: wait record %s: %w", name, err)
	}
	return time.Duration(n), nil
}

// readClock returns the time the clock file name holds in root, in unix nanoseconds.
func readClock(root *os.Root, name string) (int64, error) {
	b, err := root.ReadFile(name)
	if err != nil {
		return 0, fmt.Errorf("read driven clock: %w", err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read driven clock %s: %w", name, err)
	}
	return n, nil
}

// formatClock is the content of a clock file that holds the unix nanosecond n.
func formatClock(n int64) string {
	return strconv.FormatInt(n, 10) + "\n"
}

// newID returns a random id that no other file in a driven clock's directory has.
func newID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// publish writes content to a new file in dir and renames it to name, so that name appears whole or not at all.
func publish(dir, name, content string) error {
	file, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return fmt.Errorf("publish %s: %w", name, err)
	}
	_, writeErr := file.WriteString(content)
	closeErr := file.Close()
	if joined := errors.Join(writeErr, closeErr); joined != nil {
		return errors.Join(fmt.Errorf("publish %s: %w", name, joined), os.Remove(file.Name()))
	}
	if renameErr := os.Rename(file.Name(), filepath.Join(dir, name)); renameErr != nil {
		return errors.Join(fmt.Errorf("publish %s: %w", name, renameErr), os.Remove(file.Name()))
	}
	return nil
}

// openError is the error OpenDriven returns for the clock at path, which cause makes fail.
func openError(path string, cause error) error {
	return fmt.Errorf("open driven clock %s: %w", path, cause)
}

// closeError is the error Close returns for the clock at path when releasing part of it fails, or nil.
func closeError(path string, cause error) error {
	if cause == nil {
		return nil
	}
	return fmt.Errorf("close driven clock %s: %w", path, cause)
}
