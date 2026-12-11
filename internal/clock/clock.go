// Package clock is the time a process reads and waits on, and the clock a test drives in its place. It serves any
// process and any test. A process reads time through Clock. A test that needs time to pass on its own word sets the
// entry Driver.Env in the environment of each process, and each process then reads a driven clock where it would
// otherwise read the wall clock.
package clock

import (
	"context"
	"time"
)

// Env is the environment variable that names the file of a driven clock. A process whose environment sets it to a
// path reads that file's clock; a process whose environment leaves it unset or empty reads the wall clock.
const Env = "ORRERY_CLOCK"

// Clock supplies the time and the timers a process measures and waits on. Now and After are the methods of
// rpcretry.Clock, so a Clock satisfies it. AfterFunc has the signature of the AfterFunc seam of grants.Config, so a
// Clock's AfterFunc method serves there. A Clock is safe for concurrent use.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// After returns a channel that receives once d has passed on the clock.
	After(d time.Duration) <-chan time.Time
	// AfterFunc arranges for f to run in its own goroutine once d has passed on the clock. stop ends the arming. It
	// reports true when it stopped f from running, and false when f had already started or the arming had already
	// ended, as time.Timer.Stop does.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

// System is the Clock of a running process: the wall clock.
type System struct{}

// Now returns time.Now().
func (System) Now() time.Time {
	return time.Now()
}

// After returns time.After(d).
func (System) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

// AfterFunc arranges for f to run after d by time.AfterFunc, and returns that timer's Stop as stop.
func (System) AfterFunc(d time.Duration, f func()) (stop func() bool) {
	return time.AfterFunc(d, f).Stop
}

// FromEnv returns the clock a process reads. It looks up Env through getenv, which a caller passes as os.Getenv. When
// Env is unset or empty, the clock is System. Otherwise it is the driven clock in the file Env names, opened by
// OpenDriven, and an error from that open is returned as it is. No wait on the driven clock ends on the real clock.
//
//nolint:ireturn // the clock is a System or a *Driven, and a process reads time only through Clock
func FromEnv(getenv func(string) string) (Clock, error) {
	path := getenv(Env)
	if path == "" {
		return System{}, nil
	}
	d, err := OpenDriven(path)
	if err != nil {
		return nil, err
	}
	return d, nil
}

// WithTimeout returns a context that ends once d has passed on c, or once ctx ends, whichever comes first, and the
// cancel function that ends it at once. When d has passed, the context is canceled with context.DeadlineExceeded as
// its cause. The cancel function ends the context at once and releases the wait on c.
func WithTimeout(ctx context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := c.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
	// A context that ends for any other reason, such as its parent's end, releases the wait too.
	context.AfterFunc(ctx, func() { stop() })
	return ctx, func() {
		stop()
		cancel(context.Canceled)
	}
}
