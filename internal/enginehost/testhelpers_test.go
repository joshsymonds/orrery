package enginehost

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleetctl"
)

// fleetReacher is the Reacher of the host named host in a fleet: its reach as the fleet's Keeper reads it.
type fleetReacher struct {
	keeper *fleetctl.Keeper
	host   string
}

// Reach reports whether the host is reachable now, and returns the channel that closes at its next change.
func (r fleetReacher) Reach() (bool, <-chan struct{}) {
	return r.keeper.Reach(r.host)
}

// Heard returns when the host was last heard from, as the fleet's Keeper reads it.
func (r fleetReacher) Heard() time.Time {
	return r.keeper.Heard(r.host)
}

// gateWaitPidExit blocks until the process pid has exited. Its pidfd turns readable when the process exits, and a
// process that has already been reaped has no pidfd to open (ESRCH), so it is gone at once.
func gateWaitPidExit(pid int) (err error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("pidfd_open: %w", err)
	}
	defer func() {
		if closeErr := unix.Close(fd); closeErr != nil && err == nil {
			err = fmt.Errorf("close pidfd: %w", closeErr)
		}
	}()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(fds, -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("poll pidfd: %w", err)
		}
		return nil
	}
}
