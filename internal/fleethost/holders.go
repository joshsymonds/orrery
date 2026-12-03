package fleethost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
)

// codeUnavailable is the code of the Result that a withdrawn Work settles with: its caller stopped waiting, or its host's
// Take ended, before the host answered. The Result's detail names why.
const codeUnavailable = "unavailable"

// endRetry is how long a holder's end watch waits before it asks again, after the host failed to answer its end Work. It
// is the pause of node.Client's end watch, which is its Bound over the five retries a Bound holds.
const endRetry = node.DefaultBound / 5

// Launch starts the session that spec describes under a holder on the host, and returns it as a session. The host's launch
// Work starts the holder, and the session reads the holder over a link that attaches it at offset 0. A host whose holder of
// the session is live already answers RESULT_CODE_HOLDER_LIVE, which is not a failure: Launch adopts that holder and
// attaches it the same way.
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
	process, _, err := holder.ReattachLink(ctx, newLink(h, spec.Session), 0, holder.WireVersion)
	if err != nil {
		return nil, fmt.Errorf("fleethost: attach %s on %s: %w", spec.Session, h.cfg.Name, err)
	}
	sess, err := session.New(process)
	if err != nil {
		return nil, fmt.Errorf("fleethost: start %s on %s: %w", spec.Session, h.cfg.Name, err)
	}
	return sess, nil
}

// Reattach takes over the holder of session id at replayFrom, speaking version, through a link to the host.
func (h *Host) Reattach(
	ctx context.Context, id string, replayFrom int64, version int,
) (*holder.Process, []string, error) {
	process, written, err := holder.ReattachLink(ctx, newLink(h, id), replayFrom, version)
	if err != nil {
		return nil, nil, fmt.Errorf("fleethost: reattach %s on %s: %w", id, h.cfg.Name, err)
	}
	return process, written, nil
}

// Stop ends the holder of session id on the host, and leaves its directory in place.
func (h *Host) Stop(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: id}}}
	return act(ctx, h, fmt.Sprintf("stop %q", id), work)
}

// Kill ends the holder of session id on the host without asking it.
func (h *Host) Kill(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Kill{Kill: &fleetv1.Kill{Session: id}}}
	return act(ctx, h, fmt.Sprintf("kill %q", id), work)
}

// Clear empties the holder directory of session id on the host.
func (h *Host) Clear(ctx context.Context, id string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_Clear{Clear: &fleetv1.Clear{Session: id}}}
	return act(ctx, h, fmt.Sprintf("clear %q", id), work)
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
// closes at the next change in that. The Keeper answers it.
func (h *Host) Ready() (bool, <-chan struct{}) {
	return h.cfg.Keeper.Ready(h.cfg.Name)
}

// untilNotReady returns a context that ends when parent ends or when the host's readiness falls, which is when its open Take
// ends or the host turns behind, and the func that releases it. The func must be called once the context is no longer used. A
// host that is not ready when the context starts is not treated as falling: its readiness has not fallen, and a Work for it
// waits as any other Work does.
func (h *Host) untilNotReady(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	ready, changed := h.Ready()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			var now bool
			now, changed = h.Ready()
			if ready && !now {
				cancel()
				return
			}
			ready = now
		}
	}()
	return ctx, cancel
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
// Response's code. Each holder code wraps the holder package's error for it, and a withdrawn Work matches
// holderhost.ErrUnreachable. A Result with no code is a failure that its detail names. A Result that succeeded has no error.
func holderErr(host *Host, op string, res *fleetv1.Result) error {
	if res.GetOk() {
		return nil
	}
	detail, code := res.GetDetail(), res.GetCode()
	if code == codeUnavailable {
		return withdrawnErr(host, op, detail)
	}
	switch node.Code(code) {
	case node.CodeGone:
		return opErr(host, op, fmt.Errorf("%s: %w", detail, holder.ErrGone))
	case node.CodeUnattachable:
		return opErr(host, op, fmt.Errorf("%s: %w", detail, holder.ErrUnattachable))
	case node.CodeNoAnswer:
		return opErr(host, op, fmt.Errorf("%s: %w: %w", detail, holder.ErrUnattachable, holder.ErrNoAnswer))
	case node.CodeFailed, "":
		return opErr(host, op, errors.New(detail))
	default:
		return opErr(host, op, fmt.Errorf("unknown code %q: %s", code, detail))
	}
}

// withdrawnErr returns the error of a withdrawn Work, which matches holderhost.ErrUnreachable: the host did not answer.
func withdrawnErr(h *Host, op, detail string) error {
	return opErr(h, op, fmt.Errorf("%s: %w", detail, holderhost.ErrUnreachable))
}

// withdrawn reports whether res settles a Work that was withdrawn, so that no host answered it.
func withdrawn(res *fleetv1.Result) bool {
	return !res.GetOk() && res.GetCode() == codeUnavailable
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

// attachWork returns the attach Work that splices a connection onto the holder of session id. The stdout offset is not sent:
// the holder's wire carries it, as the link's attach sends it.
func attachWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{Session: id}}}
}

// goneWork returns the gone Work that reads the gone holder of session id, with its stdout from offset from.
func goneWork(id string, from int64) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Gone{Gone: &fleetv1.Gone{Session: id, Offset: from}}}
}

// endWork returns the end Work that waits for the holder of session id to end.
func endWork(id string) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_End{End: &fleetv1.End{Session: id}}}
}

// link is the holder.Link of one session on the host. Dial attaches the session's holder over a connection that the host
// dialed for an attach Work, and the end of the holder is the host's answer to an end Work.
type link struct {
	host *Host
	id   string
	// watch starts the end watch, on the first call of Done.
	watch sync.Once
	// done closes once the holder has ended, or the host has left. exit and found are set before it closes.
	done  chan struct{}
	exit  holder.Exit
	found bool
	// left reports that the host did not answer the end Work, so the holder's end is not known. It is set before done
	// closes, or before a retry of the end Work after the host failed to answer it.
	left bool
}

// newLink returns the link of session id on h, whose end watch has not started.
func newLink(h *Host, id string) *link {
	return &link{host: h, id: id, done: make(chan struct{})}
}

var (
	_ holder.Link       = (*link)(nil)
	_ holder.HostLeaver = (*link)(nil)
)

// Dial returns a connection to the session's holder, which the host dialed for an attach Work and spliced onto the holder's
// socket. The connection outlives ctx.
func (l *link) Dial(parent context.Context) (net.Conn, error) {
	conn, _, err := linked(parent, l.host, fmt.Sprintf("attach %q", l.id), attachWork(l.id))
	return conn, err
}

// Done returns the channel that closes once the holder has ended, or the host has left. The first call starts the end watch.
func (l *link) Done() <-chan struct{} {
	l.watch.Do(func() { go l.watchEnd() })
	return l.done
}

// endAnswer asks the host for the holder's end with an end Work, and returns the Result the host gives it. The Keeper's error
// is returned when the host's readiness falls before it answers, since the Work is then cancelled.
func (l *link) endAnswer() (*fleetv1.Result, error) {
	ctx, stop := l.host.untilNotReady(context.Background())
	defer stop()
	res, err := l.host.cfg.Keeper.CallHost(ctx, l.host.cfg.Name, endWork(l.id))
	if err != nil {
		return nil, fmt.Errorf("end watch of %s: %w", l.id, err)
	}
	return res, nil
}

// Exit returns the holder's exit record, and whether the holder wrote one. It is meaningful once Done has closed.
func (l *link) Exit() (holder.Exit, bool) {
	return l.exit, l.found
}

// HostLeft returns the host's name, and whether the host left before the holder's end was known. It is meaningful once Done
// has closed.
func (l *link) HostLeft() (string, bool) {
	return l.host.cfg.Name, l.left
}

// watchEnd asks the host for the holder's end with an end Work, until the end is known. The Work waits as long as the holder
// runs, and as long as the host stays ready to take work: when the host's open Take ends, the Work is cancelled, and the end
// watch takes it as the host having left. The host having left is an error from endAnswer, or a Result that settles the Work
// as withdrawn: no host answered the Work, so done closes with no exit record and HostLeft reports the host left. An answer
// that the holder is gone closes done with no exit record. Any other failed answer is asked again after endRetry on the clock,
// with left set, as node.Client's end watch does.
func (l *link) watchEnd() {
	for {
		res, err := l.endAnswer()
		switch {
		case err != nil || res == nil || withdrawn(res):
			l.host.cfg.Logger.Debug("fleethost: end watch: the host left", "host", l.host.cfg.Name,
				"session", l.id, "err", err)
			l.left = true
			close(l.done)
			return
		case res.GetOk():
			l.exit, l.found = answerExit(res.GetEnd())
			close(l.done)
			return
		case res.GetCode() == string(node.CodeGone):
			close(l.done)
			return
		}
		l.left = true
		l.host.cfg.Logger.Debug("fleethost: end watch: retry", "host", l.host.cfg.Name, "session", l.id,
			"detail", res.GetDetail())
		<-l.host.cfg.Clock.After(endRetry)
	}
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
