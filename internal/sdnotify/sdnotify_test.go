package sdnotify

import (
	"errors"
	"net"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// readOneDatagram listens on a unixgram socket and returns the single datagram Ready sends. It fails the test if a
// second one follows. The wait for the first has no deadline of its own.
func readOneDatagram(t *testing.T, ln *net.UnixConn, send func() error) string {
	t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- send() }()

	buf := make([]byte, 64)
	n, _, err := ln.ReadFromUnix(buf)
	if err != nil {
		t.Fatalf("ReadFromUnix: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("Ready: %v", err)
	}

	// Ready has returned, so a second datagram it sent would already be queued: one read that does not wait finds it.
	raw, err := ln.SyscallConn()
	if err != nil {
		t.Fatalf("SyscallConn: %v", err)
	}
	extra, readErr := 0, error(nil)
	if err := raw.Control(func(fd uintptr) {
		extra, _, readErr = unix.Recvfrom(int(fd), buf, unix.MSG_DONTWAIT)
	}); err != nil {
		t.Fatalf("Control: %v", err)
	}
	if readErr == nil {
		t.Fatalf("got a second datagram %q, want exactly one", buf[:extra])
	}
	if !errors.Is(readErr, unix.EAGAIN) {
		t.Fatalf("read a second datagram: %v", readErr)
	}
	return string(buf[:n])
}

func TestReadyPathSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notify.sock")
	ln, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatalf("ListenUnixgram: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	got := readOneDatagram(t, ln, func() error { return Ready(path) })
	if got != "READY=1" {
		t.Fatalf("datagram = %q, want %q", got, "READY=1")
	}
}

func TestReadyAbstractSocket(t *testing.T) {
	t.Parallel()
	// The abstract name is the test's own temporary directory, whose parent MkdirTemp names at random, so concurrent
	// runs on the host never share a socket in the abstract namespace.
	name := t.TempDir()
	ln, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: "\x00" + name, Net: "unixgram"})
	if err != nil {
		t.Fatalf("ListenUnixgram: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	got := readOneDatagram(t, ln, func() error { return Ready("@" + name) })
	if got != "READY=1" {
		t.Fatalf("datagram = %q, want %q", got, "READY=1")
	}
}

func TestReadyErrors(t *testing.T) {
	t.Parallel()
	t.Run("no listener at path", func(t *testing.T) {
		t.Parallel()
		if err := Ready(filepath.Join(t.TempDir(), "missing.sock")); err == nil {
			t.Fatal("Ready with no listener returned nil, want error")
		}
	})
	t.Run("empty address", func(t *testing.T) {
		t.Parallel()
		if err := Ready(""); err == nil {
			t.Fatal("Ready with empty addr returned nil, want error")
		}
	})
}
