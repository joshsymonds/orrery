package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// Link runs the host-work item work of an attach, gate_attach or gone kind over the holder link that dial returns. It
// resolves the holder that work names, as attach, gate-attach and gone resolve it, and returns a failed Result without
// dialing when the link cannot start: the holder is unknown or gone, a live holder cannot be attached, or a gate's
// directory lies outside the agent's allowed directories. Otherwise it dials the link. An attach or gate_attach splices
// the link's connection onto the holder socket, byte for byte, on a goroutine of its own, and holds the keeper's splice
// mark for the splice's life, as beginSplice and endSplice do. A gone writes the spooled stdout from the Work's offset to
// the link on a goroutine of its own, and then closes the link. Link returns the ok Result once the splice has started.
// The ok Result of a gone carries the exit record that the holder wrote.
func (a *Agent) Link(
	ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	id := work.GetId()
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Attach:
		session := kind.Attach.GetSession()
		dir, err := a.holderOf(session)
		if err != nil {
			return linkFailure(id, err)
		}
		return a.linkSplice(ctx, id, session, dir, dial)
	case *fleetv1.Work_GateAttach:
		dir := kind.GateAttach.GetHolderDir()
		if err := a.checkPaths(dir); err != nil {
			return linkFailure(id, err)
		}
		return a.linkSplice(ctx, id, filepath.Base(dir), dir, dial)
	case *fleetv1.Work_Gone:
		return a.linkGone(ctx, id, kind.Gone, dial)
	default:
		return linkFailure(id, fmt.Errorf("node: work kind %T is not a holder link", work.GetKind()))
	}
}

// linkSplice takes the holder in dir for key, as spliceHolder does. It holds the splice mark on key, dials the holder
// socket, dials the link, and splices the link onto the socket on a goroutine of its own. The mark is released when the
// splice ends. A dial that fails releases the mark and returns a failed Result.
func (a *Agent) linkSplice(
	ctx context.Context, id, key, dir string, dial func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	a.beginSplice(key)
	holderConn, err := a.dialHolder(ctx, dir)
	if err != nil {
		a.endSplice(ctx, key)
		return linkFailure(id, err)
	}
	conn, err := dial(ctx)
	if err != nil {
		a.closeConn(ctx, holderConn)
		a.endSplice(ctx, key)
		return linkFailure(id, fmt.Errorf("node: dial the holder link: %w", err))
	}
	go func() {
		defer a.endSplice(ctx, key)
		stop := context.AfterFunc(ctx, func() { a.closeConn(ctx, conn) })
		defer stop()
		a.pump(ctx, conn, conn, holderConn)
	}()
	return &fleetv1.Result{Id: id, Ok: true}
}

// linkGone streams the spool of the gone holder that g names, from g's offset to its end, over the link that dial returns,
// as gone does, and closes the link after the last byte. The holder's exit record is read before the link is dialed, and
// the ok Result carries it.
func (a *Agent) linkGone(
	ctx context.Context, id string, spec *fleetv1.Gone, dial func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	session := spec.GetSession()
	if _, err := a.holderOf(session); err != nil {
		return linkFailure(id, err)
	}
	gone, err := a.cfg.Holders.OpenGone(ctx, session, spec.GetOffset())
	if err != nil {
		return linkFailure(id, err)
	}
	conn, err := dial(ctx)
	if err != nil {
		return linkFailure(id, fmt.Errorf("node: dial the holder link: %w", err))
	}
	exit, found := gone.Exit()
	go func() {
		defer a.closeConn(ctx, conn)
		stop := context.AfterFunc(ctx, func() { a.closeConn(ctx, conn) })
		defer stop()
		if _, copyErr := io.Copy(conn, gone.Stdout()); copyErr != nil {
			a.cfg.Logger.WarnContext(ctx, "node: stream a gone holder", "session", session, "err", copyErr)
		}
	}()
	return &fleetv1.Result{Id: id, Ok: true, Answer: &fleetv1.Result_Gone{Gone: exitAnswer(exit, found)}}
}

// exitAnswer returns the answer that carries the exit record of a gone holder. The record is set only when the holder
// wrote one, which found reports.
func exitAnswer(exit holder.Exit, found bool) *fleetv1.ExitAnswer {
	answer := &fleetv1.ExitAnswer{Written: found}
	if !found {
		return answer
	}
	answer.Exit = &fleetv1.Exit{
		Reason:      exit.Reason,
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		Stderr:      exit.Stderr,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		answer.Exit.Cost = &fleetv1.GateCost{CpuUsec: exit.Cost.CPUUsec, PeakBytes: exit.Cost.PeakBytes}
	}
	return answer
}

// linkFailure returns the failed Result that answers the link Work id with err. Its code is the Connect code name that
// classes err: a gone holder is not_found, a live holder that cannot be attached is unavailable, a holder that does not
// answer in time is deadline_exceeded, and a path outside the agent's allowed directories is invalid_argument. Any other
// error keeps the code that connect.CodeOf gives it.
func linkFailure(id string, err error) *fleetv1.Result {
	code := connect.CodeOf(err)
	switch {
	case errors.Is(err, holder.ErrGone):
		code = connect.CodeNotFound
	case errors.Is(err, holder.ErrUnattachable):
		code = connect.CodeUnavailable
	case errors.Is(err, holder.ErrNoAnswer):
		code = connect.CodeDeadlineExceeded
	case errors.Is(err, errOutside):
		code = connect.CodeInvalidArgument
	}
	return &fleetv1.Result{Id: id, Code: code.String(), Detail: err.Error()}
}
