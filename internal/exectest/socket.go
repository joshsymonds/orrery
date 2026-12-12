package exectest

import (
	"syscall"
	"testing"
)

// StaleSocket leaves a unix socket file at path that no listener serves, as a process that ended without removing its
// socket leaves one, so that a dial of path is refused. It binds a socket to path and closes it without ever listening.
// A listener closed after net.Listen is not enough: a child that a parallel test forks before the close holds a copy of
// the listening socket until it execs, and a dial in that window connects.
func StaleSocket(tb testing.TB, path string) {
	tb.Helper()

	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		tb.Fatalf("make a socket for %s: %v", path, err)
	}

	bindErr := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path})
	closeErr := syscall.Close(fd)
	if bindErr != nil {
		tb.Fatalf("bind a socket to %s: %v", path, bindErr)
	}
	if closeErr != nil {
		tb.Fatalf("close the socket bound to %s: %v", path, closeErr)
	}
}
