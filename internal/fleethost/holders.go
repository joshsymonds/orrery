package fleethost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// Launch starts the session that spec describes under a holder on the host, and returns it as a session. The host's launch
// Work starts the holder, and the session's output is the follow of the holder that the host's node pushes, queued at offset
// 0 after the launch. A host whose holder of the session is live already answers RESULT_CODE_HOLDER_LIVE, which is not a
// failure: Launch follows that holder the same way.
func (h *Host) Launch(ctx context.Context, spec holderhost.Spec) (*session.Session, error) {
	op := fmt.Sprintf("launch %q", spec.Session)
	res, err := call(ctx, h, op, launchWork(spec))
	if err != nil {
		return nil, err
	}
	if res.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE {
		if failure := holderErr(h, op, res); failure != nil {
			return nil, failure
		}
	}
	process, err := h.startFollow(ctx, spec.Session, 0, holder.WireVersion)
	if err != nil {
		return nil, err
	}
	sess, err := session.New(process)
	if err != nil {
		return nil, fmt.Errorf("fleethost: start %s on %s: %w", spec.Session, h.cfg.Name, err)
	}
	return sess, nil
}

// Reattach takes over the holder of session id at replayFrom, speaking version: it queues the follow of the session at
// replayFrom, or finds the unsettled one, and returns the process that reads its pushes. The write ids it returns are the ones
// the controller holds as applied by the holder, from the session's settled write Works (see WrittenKeeper), so the
// session does not write them again. The host's word on a holder that is gone or cannot be attached is the Wait of the process,
// which settles with it.
//
//nolint:ireturn // Process is the view of a session the Host contract returns, which a follow satisfies.
func (h *Host) Reattach(
	ctx context.Context, id string, replayFrom int64, version int,
) (holderhost.Process, []string, error) {
	process, err := h.startFollow(ctx, id, replayFrom, version)
	if err != nil {
		return nil, nil, err
	}
	written, err := h.writtenOf(ctx, process)
	if err != nil {
		return nil, nil, errors.Join(err, process.Detach())
	}
	return process, written, nil
}

// writtenOf returns the write ids the holder of the session of process has applied, as the Keeper holds them (see
// WrittenKeeper). A Keeper that is not a WrittenKeeper holds none, so none are returned. An error names the session and the host.
func (h *Host) writtenOf(ctx context.Context, process *followProcess) ([]string, error) {
	keeper, ok := h.cfg.Keeper.(WrittenKeeper)
	if !ok {
		return nil, nil
	}
	process.mu.Lock()
	follow := process.followID
	process.mu.Unlock()
	written, err := keeper.Written(ctx, h.cfg.Name, follow)
	if err != nil {
		return nil, fmt.Errorf("fleethost: written writes of session %s on %s: %w", process.session, h.cfg.Name, err)
	}
	return written, nil
}

// Stop ends the holder of session id on the host, and leaves its directory in place.
func (h *Host) Stop(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: id}}}
	return act(ctx, h, fmt.Sprintf("stop %q", id), work)
}

// queueStop stores the stop of session id in the host's inbox, as an item of the follow named follow, and returns once the item is
// stored. It waits for nothing, so a host that is away does not hold its caller: the item stays unsettled, and each Take of the host
// sends it until a Result or a cancel settles it. A stop the Keeper cannot store this way is an error. Stop is the call that waits.
func (h *Host) queueStop(ctx context.Context, follow, id string) error {
	op := fmt.Sprintf("stop %q", id)
	keeper, ok := h.cfg.Keeper.(StoringKeeper)
	if !ok {
		return opErr(h, op, errors.New("the keeper cannot store a stop without waiting for the host's Result"))
	}
	work := &fleetv1.Work{Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: id}}}
	if err := keeper.StoreFollowWork(ctx, h.cfg.Name, follow, work); err != nil {
		return opErr(h, op, err)
	}
	return nil
}

// Kill ends the holder of session id on the host without asking it.
func (h *Host) Kill(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Kill{Kill: &fleetv1.Kill{Session: id}}}
	return act(ctx, h, fmt.Sprintf("kill %q", id), work)
}

// Clear empties the holder directory of session id on the host. On a Keeper that stores work, it first waits for the stops of the
// session that are still stored for the host, so the stop and the clear never run on the host together. The wait is bounded by
// ctx: when ctx ends first, the clear is not sent, and the directory is left for a later clear.
func (h *Host) Clear(ctx context.Context, id string) error {
	op := fmt.Sprintf("clear %q", id)
	if keeper, ok := h.cfg.Keeper.(StoringKeeper); ok {
		if err := keeper.AwaitStops(ctx, h.cfg.Name, id); err != nil {
			return opErr(h, op, err)
		}
	}
	work := &fleetv1.Work{Kind: &fleetv1.Work_Clear{Clear: &fleetv1.Clear{Session: id}}}
	return act(ctx, h, op, work)
}

// StopOrphan stops the child that the gone holder of session id recorded on the host.
func (h *Host) StopOrphan(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_StopOrphan{StopOrphan: &fleetv1.StopOrphan{Session: id}}}
	return act(ctx, h, fmt.Sprintf("stop orphan %q", id), work)
}

// OpenGone reads the child of session id as its gone holder left it, from offset from. The host's gone Work answers with the
// exit record, and streams the spooled stdout over the link the Work names. The spool is read whole, so the returned Gone
// holds it in memory.
func (h *Host) OpenGone(parent context.Context, id string, from int64) (holderhost.Gone, error) {
	op := fmt.Sprintf("gone %q", id)
	conn, res, err := linked(parent, h, op, goneWork(id, from))
	if err != nil {
		return nil, err
	}
	defer closeConn(h, conn)
	spool, err := readSpool(parent, h, conn)
	if err != nil {
		return nil, unreachable(parent, h, op, err)
	}
	gone := &goneSpool{host: h.cfg.Name, spool: bytes.NewReader(spool)}
	if exit, found := answerExit(res.GetGone()); found {
		gone.exit = &exit
	}
	return gone, nil
}

// Sessions returns the ids that have a holder directory on the host.
func (h *Host) Sessions(ctx context.Context) ([]string, error) {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
	res, err := holderCall(ctx, h, "sessions", work)
	if err != nil {
		return nil, err
	}
	return res.GetSessions().GetSessions(), nil
}

// Reach reports whether the host is reachable now, and returns a channel that closes at the next change in that. The
// Keeper answers it.
func (h *Host) Reach() (bool, <-chan struct{}) {
	return h.cfg.Keeper.Reach(h.cfg.Name)
}

// Ready reports whether the host is ready to take work: it holds an open Take and is not behind. It also returns a channel that
// closes at the next change in that. The Keeper answers it. Host work does not wait on it: a caller of the host asks the host
// whether or not it is ready (see call).
func (h *Host) Ready() (bool, <-chan struct{}) {
	return h.cfg.Keeper.Ready(h.cfg.Name)
}

// Heard returns the time the host was last heard from, or the zero time when it has never been heard. The Keeper answers it.
func (h *Host) Heard() time.Time {
	return h.cfg.Keeper.Heard(h.cfg.Name)
}

// act queues work in the host's inbox, and returns the error that the Result of the Work carries, or nil when the host
// carried the op out.
func act(ctx context.Context, h *Host, op string, work *fleetv1.Work) error {
	_, err := holderCall(ctx, h, op, work)
	return err
}

// holderCall queues work in the host's inbox, and returns the Result the host gives it with the error that a failed holder op
// carries, as holderErr gives it. The error is nil when the host carried the op out.
func holderCall(ctx context.Context, host *Host, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := call(ctx, host, op, work)
	if err != nil {
		return nil, err
	}
	return res, holderErr(host, op, res)
}

// call queues work in the host's inbox, waits for the host to answer it, and returns the Result the host gives it. A Keeper
// that gives an error did not get an answer, which matches holderhost.ErrUnreachable unless ctx was cancelled.
func call(ctx context.Context, host *Host, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := host.cfg.Keeper.CallHost(ctx, host.cfg.Name, work)
	switch {
	case err != nil:
		return nil, unreachable(ctx, host, op, err)
	case res == nil:
		return nil, opErr(host, op, errors.New("the host gave no Result"))
	}
	return res, nil
}

// linked queues work in the host's inbox for a Keeper.Link, and returns the connection that the host dialed for it and the
// Result the host gave it. An error that the Keeper gives, or a failed Result, is returned in place of the connection.
func linked(parent context.Context, host *Host, op string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	conn, res, err := host.cfg.Keeper.Link(parent, host.cfg.Name, work)
	switch {
	case err != nil:
		closeConn(host, conn)
		return nil, nil, unreachable(parent, host, op, err)
	case res == nil:
		closeConn(host, conn)
		return nil, nil, opErr(host, op, errors.New("the host gave no Result"))
	}
	if err = holderErr(host, op, res); err != nil {
		closeConn(host, conn)
		return nil, nil, err
	}
	if conn == nil {
		return nil, nil, opErr(host, op, errors.New("the host dialed no connection"))
	}
	return conn, res, nil
}

// holderErr returns the error that a failed Result of a holder op carries, as node.Client's respErr returns the error of a
// Response's code. Each holder result_code wraps the holder package's error for it. A Result with no code, or a failure that
// its detail names, such as failed, interrupted or canceled, is an error that its detail names. A Result that succeeded has
// no error.
func holderErr(host *Host, op string, res *fleetv1.Result) error {
	if res.GetOk() {
		return nil
	}
	detail, code := res.GetDetail(), res.GetResultCode()
	switch code {
	case fleetv1.ResultCode_RESULT_CODE_GONE:
		return opErr(host, op, fmt.Errorf("%s: %w", detail, holder.ErrGone))
	case fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE:
		return opErr(host, op, fmt.Errorf("%s: %w", detail, holder.ErrUnattachable))
	case fleetv1.ResultCode_RESULT_CODE_NO_ANSWER:
		return opErr(host, op, fmt.Errorf("%s: %w: %w", detail, holder.ErrUnattachable, holder.ErrNoAnswer))
	case fleetv1.ResultCode_RESULT_CODE_UNSPECIFIED, fleetv1.ResultCode_RESULT_CODE_FAILED,
		fleetv1.ResultCode_RESULT_CODE_INTERRUPTED, fleetv1.ResultCode_RESULT_CODE_CANCELED:
		return opErr(host, op, errors.New(detail))
	default:
		return opErr(host, op, fmt.Errorf("unknown code %s: %s", code, detail))
	}
}

// withdrawnErr returns the error of a withdrawn Work, which matches holderhost.ErrUnreachable: the host did not answer.
func withdrawnErr(h *Host, op, detail string) error {
	return opErr(h, op, fmt.Errorf("%s: %w", detail, holderhost.ErrUnreachable))
}

// unreachable returns the error of an op that the host did not answer, because the Keeper gave cause. It matches
// holderhost.ErrUnreachable, unless parent was cancelled, in which case it is the cancellation, as node.Client's fail returns it.
func unreachable(parent context.Context, h *Host, op string, cause error) error {
	if errors.Is(parent.Err(), context.Canceled) {
		return opErr(h, op, parent.Err())
	}
	return opErr(h, op, fmt.Errorf("%w: %w", holderhost.ErrUnreachable, cause))
}

// opErr names the op and the host in err.
func opErr(h *Host, op string, err error) error {
	return fmt.Errorf("fleethost: %s on %s: %w", op, h.cfg.Name, err)
}

// closeConn closes conn when it is not nil. A connection that is already closed is not an error, and any other failure is
// logged, since the exchange on conn is over.
func closeConn(h *Host, conn net.Conn) {
	if conn == nil {
		return
	}
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		h.cfg.Logger.Debug("fleethost: close a connection", "host", h.cfg.Name, "err", err)
	}
}

// readSpool reads conn, the stdout that a gone Work streams, to its end. It closes conn once parent ends, which ends the read.
func readSpool(parent context.Context, h *Host, conn net.Conn) ([]byte, error) {
	stop := context.AfterFunc(parent, func() { closeConn(h, conn) })
	spool, err := io.ReadAll(conn)
	stopped := stop()
	if err == nil && !stopped {
		err = fmt.Errorf("the context ended while the spool streamed: %w", parent.Err())
	}
	return spool, err
}

// answerExit returns the exit record that an exit answer carries, and whether the holder wrote one.
func answerExit(answer *fleetv1.ExitAnswer) (holder.Exit, bool) {
	if !answer.GetWritten() {
		return holder.Exit{}, false
	}
	return exitOf(answer.GetExit()), true
}

// launchWork returns the launch Work that starts the session spec describes.
func launchWork(spec holderhost.Spec) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: spec.Session,
		Launch: &fleetv1.LaunchSpec{
			Dir:    spec.Dir,
			Resume: spec.Resume,
			Model:  spec.Model,
			Agent:  spec.Agent,
			Agents: spec.Agents,
			Schema: spec.Schema,
			Step:   spec.Step,
		},
	}}}
}

// goneWork returns the gone Work that reads the gone holder of session id, with its stdout from offset from.
func goneWork(id string, from int64) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Gone{Gone: &fleetv1.Gone{Session: id, Offset: from}}}
}

// goneSpool is the holderhost.Gone of a session whose holder has ended on the host. Its stdout is the spool the host streamed
// over the link, and its exit record is the one the host answered with, when it wrote one.
type goneSpool struct {
	host  string
	spool *bytes.Reader
	exit  *holder.Exit
}

var _ holderhost.Gone = (*goneSpool)(nil)

// Stdin returns a stdin that takes no writes, since the child has ended.
func (g *goneSpool) Stdin() io.WriteCloser {
	return goneStdin{}
}

// Stdout returns the spool. Every Stdout of one goneSpool shares its read position.
func (g *goneSpool) Stdout() io.ReadCloser {
	return io.NopCloser(g.spool)
}

// Stderr returns the exit record's stderr tail, or "" when the holder wrote no exit record.
func (g *goneSpool) Stderr() string {
	if g.exit == nil {
		return ""
	}
	return g.exit.Stderr
}

// Stop does nothing, since the child has already ended.
func (g *goneSpool) Stop() error {
	return nil
}

// Wait returns nil when the child exited with status 0, "exit status N" when it exited with status N, and "signal: NAME" when
// a signal ended it, as holder.Gone.Wait reports them. Without an exit record it returns a *holder.NoExitRecordError that
// names the host.
func (g *goneSpool) Wait() error {
	switch {
	case g.exit == nil:
		return &holder.NoExitRecordError{Host: g.host}
	case g.exit.Signal != "":
		return errors.New("signal: " + g.exit.Signal)
	case g.exit.Code != 0:
		return fmt.Errorf("exit status %d", g.exit.Code)
	}
	return nil
}

// Exit returns the exit record, and whether the holder wrote one.
func (g *goneSpool) Exit() (holder.Exit, bool) {
	if g.exit == nil {
		return holder.Exit{}, false
	}
	return *g.exit, true
}

// goneStdin is the stdin of a goneSpool: it takes no writes, since no child reads them.
type goneStdin struct{}

// Write fails, since the session's holder has ended, so no child reads the write.
func (goneStdin) Write([]byte) (int, error) {
	return 0, fmt.Errorf("fleethost: session has ended: %w", holder.ErrGone)
}

// Close does nothing.
func (goneStdin) Close() error {
	return nil
}
