// Package peer authenticates the local process behind a delivery call on the controller's private socket. The kernel
// names the process, and the records of the session holders say whose it is. A session header is only a claim.
//
// It separates roles from the owner and from each other. A process that has outlived its parent has lost the line that
// says who started it. Its scope names its session where holders run in scopes. Elsewhere it is refused as the owner
// when it carries a session's marker, or when it could be an orphan of the controller or of a running session.
//
// It is no boundary against a process of the controller's user that sets out to deceive it. Such a process can write the
// holders' records, or have another service start a command. Without scopes, a daemon that drops the marker also passes
// once it has left its control group. So does one whose session has ended, if a node or an earlier controller started
// it, and one that an ancestor of the controller in its own control group adopted, if it kept the controller's kernel
// session.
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
	errNoPeer   = errors.New("delivery needs a connection from a local process to the controller's private socket")
	errUser     = errors.New("delivery serves only the controller's own user")
	errEnded    = errors.New("the calling process or a parent of it ended or changed; call again from a running one")
	errStateDir = errors.New("delivery has no absolute state directory to find sessions in")
	errClaim    = errors.New("the claimed session does not run this process; call from the session itself")
	errHeld     = errors.New("this process runs in a session; name that session, or call from the owner's own shell")
	errDetached = errors.New("this process could be one that a session left running, so it cannot act as the owner; " +
		"call from a login shell, or a terminal opened outside the controller's service and login")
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
// controller nor a session, and must not be a process that could have done so before its parent ended.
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
	line, err := lineage(from)
	if err != nil {
		return err
	}
	scope, err := foreignScope(line[0])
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
	self, err := inspect(os.Getpid())
	if err != nil {
		return err
	}
	if descends(line, self.pid, self.start) {
		return errController
	}
	own, err := lineage(caller{pid: self.pid, start: self.start})
	if err != nil {
		return err
	}
	if held, markErr := marked(line, own); markErr != nil {
		return markErr
	} else if held {
		return errHeld
	}
	if detached(line, own) {
		return errDetached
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
	return unadopted(pids, line)
}

// unadopted refuses a line that could be an orphan's of the session pids records. A node starts sessions too, so their
// lines and control groups need not be the controller's.
func unadopted(pids holder.Pids, line []process) error {
	for _, root := range []caller{
		{pid: pids.Holder, start: pids.HolderStart},
		{pid: pids.Child, start: pids.ChildStart}, // outlives a holder that was killed
	} {
		session, err := lineage(root)
		if err != nil {
			// A session can exit during the walk. Only ignore an unreadable
			// line once its recorded process is confirmed gone.
			running, checkErr := holder.Running(root.pid, root.start)
			if checkErr != nil {
				return errRecords
			}
			if running {
				return err
			}
			continue
		}
		if detached(line, session) {
			return errDetached
		}
	}
	return nil
}
