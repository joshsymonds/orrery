package holder

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// PeerUID returns the uid of the process at the other end of conn. The kernel records it when the
// connection is made, so a caller can refuse a peer that is not its own user.
func PeerUID(conn *net.UnixConn) (int, error) {
	uid, _, err := PeerCredentials(conn)
	return uid, err
}

// PeerCredentials returns the peer's uid and pid recorded by the kernel at connection time.
func PeerCredentials(conn *net.UnixConn) (int, int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, 0, fmt.Errorf("peer credentials: %w", err)
	}
	var cred *unix.Ucred
	var sockErr error
	ctlErr := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if ctlErr != nil {
		return 0, 0, fmt.Errorf("peer credentials: %w", ctlErr)
	}
	if sockErr != nil {
		return 0, 0, fmt.Errorf("peer credentials: %w", sockErr)
	}
	return int(cred.Uid), int(cred.Pid), nil
}
