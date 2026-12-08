package clock

import (
	"context"
	"time"
)

// Driven is a process's view of a driven clock: the time in a file that a Driver holds and advances. A Driven is a
// Clock. No wait on a driven clock ends on the real clock: time moves only when the Driver advances it, so After and
// AfterFunc fire only once the Driver has advanced the clock past their delay, and Now reads the Driver's time.
type Driven struct{}

// OpenDriven opens the driven clock in the file at path, which NewDriver made, so that the process reads and waits on
// it. Close ends the process's hold on the clock.
func OpenDriven(_ string) (*Driven, error) {
	return nil, errNotImplemented
}

// Now returns the time the driven clock holds.
func (*Driven) Now() time.Time {
	return time.Time{}
}

// After returns a channel that receives once the Driver has advanced the clock d past the time of the call. Arming
// the wait is what Driver.AwaitWait sees.
func (*Driven) After(time.Duration) <-chan time.Time {
	return nil
}

// AfterFunc arranges for f to run in its own goroutine once the Driver has advanced the clock d past the time of the
// call. Arming the wait is what Driver.AwaitWait sees. stop ends the arming as Clock's AfterFunc says.
func (*Driven) AfterFunc(time.Duration, func()) (stop func() bool) {
	return func() bool { return false }
}

// Close ends the process's hold on the driven clock. It does not remove the file, which the Driver's directory owns.
func (*Driven) Close() error {
	return errNotImplemented
}

// Driver is the test's side of a driven clock. It holds the time that the processes reading the clock see, advances
// it, and waits for processes to arm waits on it. Nothing on the clock ends on the real clock: time moves only through
// Advance. Make a Driver with NewDriver, and set Env in the environment of each process that reads the clock.
type Driver struct{}

// NewDriver makes a driven clock in a file in dir, with start as its time, and returns the Driver that holds it. The
// caller owns dir and removes it when the test ends.
func NewDriver(_ string, _ time.Time) (*Driver, error) {
	return nil, errNotImplemented
}

// Path returns the file that holds the driven clock. OpenDriven opens that file, and Env names it.
func (*Driver) Path() string {
	return ""
}

// Env returns the environment entry "ORRERY_CLOCK=<path>" that points a process at the driven clock.
func (*Driver) Env() string {
	return ""
}

// Now returns the time the driven clock holds.
func (*Driver) Now() time.Time {
	return time.Time{}
}

// Advance moves the driven clock forward by d, and ends each wait on it whose delay has passed. It returns an error
// when d is negative or the clock's file cannot be written.
func (*Driver) Advance(time.Duration) error {
	return errNotImplemented
}

// AwaitWait returns once some process waiting on the clock has armed a wait of at least atLeast, and returns that
// wait's length. A wait armed before the call counts. It is the signal a test waits on instead of sleeping. It returns
// ctx's error if ctx ends before such a wait is armed.
func (*Driver) AwaitWait(context.Context, time.Duration) (time.Duration, error) {
	return 0, errNotImplemented
}
