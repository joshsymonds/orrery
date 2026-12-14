package hostexec

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// PublicServePeer verifies the local controller's public server from the Unix peer credentials, the installed
// executable's file identity, its command and its service or launcher. This controller-only check is deliberately
// absent from Host: neither a remote machine nor a relay can attest to the controller's own Unix connection.
func PublicServePeer(conn net.Conn) bool {
	pid := LocalPeerPID(conn)
	if pid == 0 {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	expected, err := os.Stat(filepath.Join(filepath.Dir(self), "orrery"))
	return err == nil && publicProcess(pid, expected)
}

func isPublicCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	cmd, err := protocol.ParseCommand(args[1:])
	return err == nil && len(cmd.Args) > 0 && cmd.Args[0] == "serve"
}

// LocalPeerPID returns the controller user's kernel-authenticated Unix peer
// PID, or zero when unavailable. This alone does not confer operator authority.
func LocalPeerPID(conn net.Conn) int {
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		return 0
	}
	uid, pid, err := holder.PeerCredentials(peer)
	if err != nil || uid != os.Geteuid() || pid <= 0 {
		return 0
	}
	return pid
}

// LocalPeerProcess reads start ticks and parent PID from one stat record for
// the controller's Unix peer or an ancestor. Zero ticks mean unavailable.
// As with LocalPeerPID, a remote Host cannot attest to a local socket peer.
func LocalPeerProcess(pid int) (int64, int) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, 0
	}
	parent, err := holder.ParentOf(data)
	// Field 3 follows the final ')' of comm, which may contain parentheses.
	stat := string(data)
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	const start = 22 - 3
	if err != nil || len(fields) <= start || fields[0] == "Z" {
		return 0, 0
	}
	ticks, err := strconv.ParseInt(fields[start], 10, 64)
	if err != nil || ticks <= 0 {
		return 0, 0
	}
	return ticks, parent
}
