package holder

import (
	"errors"
	"io/fs"
	"path/filepath"
)

// AwaitLockFree returns a channel that receives once no other open file holds the session lock in dir. It receives nil when
// the lock is free, and the lock is then taken and released at once. The wait is a blocking flock on the lock, as awaitFree
// makes it, and it reads no clock. A dir with no lock file has no holder, so the channel receives ErrGone. A blocked flock
// cannot be interrupted, so a caller that stops waiting drops the channel: the wait goes on until the lock frees, and then
// it releases the lock at once.
func AwaitLockFree(dir string) <-chan error {
	done := make(chan error, 1)
	lock, err := openLock(filepath.Join(dir, LockName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		done <- ErrGone
	case err != nil:
		done <- err
	default:
		go func() {
			done <- errors.Join(awaitFree(lock), lock.Close())
		}()
	}
	return done
}
