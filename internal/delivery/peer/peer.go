// Package peer authenticates the local process behind a delivery call on the controller's private socket. The kernel
// names the process, and the records of the session holders say whose it is. A session header is only a claim.
//
// It separates roles from the owner and from each other. It is no boundary against a process of the controller's user
// that sets out to deceive it: such a process can write the holders' records, or have another service start a command.
package peer

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/holder"
)

// Refusals name no path, process or session, since the caller reads them.
var (
	errNoPeer     = errors.New("delivery needs a connection from a local process to the controller's private socket")
	errUser       = errors.New("delivery serves only the controller's own user")
	errEnded      = errors.New("the calling process or a parent of it ended or changed; call again from a running one")
	errStateDir   = errors.New("delivery has no absolute state directory to find sessions in")
	errClaim      = errors.New("the claimed session does not run this process; call from the session itself")
	errHeld       = errors.New("this process runs in a session; name that session, or call from the owner's own shell")
	errController = errors.New("the controller started this process, so it cannot act as the owner")
	errRecords    = errors.New("cannot read the running sessions, so this process cannot be told from one of them")
)

type callerKey struct{}

// caller is the process that made a connection. start pins it, since its pid can be another process's later.
type caller struct {
	uid, pid int
	start    string
}

// ConnContext records conn's peer for Authorize. Use it as http.Server.ConnContext. A connection that is not a unix
// socket's, or whose peer has already ended, gets no record, and Authorize refuses its calls.
func ConnContext(ctx context.Context, conn net.Conn) context.Context {
	local, ok := conn.(*net.UnixConn)
	if !ok {
		return ctx
	}
	uid, pid, err := holder.PeerCredentials(local)
	if err != nil {
		return ctx
	}
	peer, err := inspect(pid)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, callerKey{}, caller{uid: uid, pid: pid, start: peer.start})
}

// Authorize reports whether the process that ConnContext recorded may act as claimedSession, or as the owner when that
// is empty. stateDir is the controller's absolute state directory, whose holders subdirectory its sessions run from. A
// role must descend from the child that the holder of its session recorded. The owner must descend from neither this
// controller nor a session.
func Authorize(ctx context.Context, stateDir, claimedSession string) error {
	from, ok := ctx.Value(callerKey{}).(caller)
	switch {
	case !ok:
		return errNoPeer
	case from.uid != os.Getuid():
		return errUser
	case !filepath.IsAbs(stateDir):
		return errStateDir
	}
	// The lineage is read after the scope: it checks that the pid was still the caller's when the scope was read.
	scope, err := foreignScope(from.pid)
	if err != nil {
		return err
	}
	line, err := lineage(from)
	if err != nil {
		return err
	}
	holders := filepath.Join(stateDir, "holders")
	if claimedSession != "" {
		return authorizeRole(holders, claimedSession, scope, line)
	}
	return authorizeOwner(ctx, holders, scope, line)
}

func authorizeRole(holders, session, scope string, line []process) error {
	dir, err := holder.SessionDir(holders, session)
	if err != nil {
		return errClaim
	}
	pids, err := holder.ReadPids(dir)
	if err != nil || !descends(line, pids.Child, pids.ChildStart) {
		return errClaim
	}
	if scope != "" && sessionOf(scope) != session {
		return errClaim
	}
	return nil
}

func authorizeOwner(ctx context.Context, holders, scope string, line []process) error {
	if scope != "" {
		return errHeld
	}
	for _, p := range line {
		if p.pid == os.Getpid() {
			return errController
		}
	}
	entries, err := os.ReadDir(holders)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errRecords
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return errRecords
		}
		if !entry.IsDir() {
			continue
		}
		if refusal := independent(filepath.Join(holders, entry.Name()), line); refusal != nil {
			return refusal
		}
	}
	return nil
}

// independent refuses a line that runs in the session whose holder directory is dir.
func independent(dir string, line []process) error {
	pids, err := holder.ReadPids(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		// Ended sessions can leave the records of an earlier format. Only a live one can hide a caller.
		if live, liveErr := holder.Live(dir); liveErr != nil || live {
			return errRecords
		}
		return nil
	}
	if descends(line, pids.Holder, pids.HolderStart) || descends(line, pids.Child, pids.ChildStart) {
		return errHeld
	}
	// A process whose parent ended has left the child's line, and stays in the group the child leads.
	for _, p := range line {
		if p.group != pids.Child {
			continue
		}
		if running, runErr := holder.Running(pids.Child, pids.ChildStart); runErr != nil || running {
			return errHeld
		}
	}
	return nil
}
