package fleethost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// followProcess is the holderhost.Process of a session whose holder runs on a host, whose output the host's node pushes to
// the controller as the follow of the session (see Keeper.Follow). Its stdout is the follow's feed: each byte is read once, in
// offset order. The offset the store holds as consumed is stored, with the replay-from, as the follow's cursor once each Writer
// flush has stored it (see StoreConsumed), and the node acks the cursor to the holder. Each stdin write is a write Work of the
// follow. A follow that settles with a Result the host does not give the word of, a cancel or any other failure, is queued again
// at the offset the reader has taken, so the session ends only with the host's word: the child's exit, GONE or UNATTACHABLE, or
// with a stop of its own that Stop stores. A follow whose holder refused its attach is queued again at the offset the process
// needs, until the holder refuses that offset itself (see queueRefused).
type followProcess struct {
	host    *Host
	session string
	version int
	// settled closes once the follow has settled with the host's word. err, exit and found are set before it closes.
	settled chan struct{}
	// detached closes once Detach has begun, which ends the watch of the feed.
	detached chan struct{}
	// readMu serializes the reads of a feed, and the draining of a settled feed (see drain).
	readMu sync.Mutex
	// writeMu serializes the writes of a process, so each one waits for the Result of the write before it (see write).
	writeMu sync.Mutex
	// end closes once Detach has begun, which ends each write still waiting for its host (see call). endOnce guards its close.
	end     chan struct{}
	endOnce sync.Once

	// mu guards every field below.
	mu sync.Mutex
	// followID is the current follow's id, and feed the registered reader of its pushes. changed closes, and is replaced,
	// whenever feed changes or the reads end, so that a Read which found its feed ended waits for the next one.
	followID string
	feed     FollowFeed
	changed  chan struct{}
	// buf holds the bytes drained from a settled feed that Read has not returned yet.
	buf []byte
	// taken is the stdout offset just past every byte taken from a feed, the bytes of buf included. consumed is the offset
	// just past the bytes Read has returned, and replayFrom the offset that SetReplayFrom last allowed.
	taken      int64
	consumed   int64
	replayFrom int64
	// refusedAt is the offset this process last queued its follow again at after its holder refused an attach, and refused is
	// set once it has (see queueRefused).
	refusedAt int64
	refused   bool
	// ended is set once the reads end: the follow settled with the host's word, or Detach ended the process.
	ended bool
	// exit is the exit record of the settled follow, and found whether it has one. err is the error Wait returns.
	err          error
	exit         holder.Exit
	found        bool
	stdinClosed  bool
	stdoutClosed bool
}

// Compile-time checks that a followProcess is a holderhost.Process, and that it reports the attach wait and the stall of its follow.
var (
	_ holderhost.Process    = (*followProcess)(nil)
	_ hostexec.AttachWaiter = (*followProcess)(nil)
	_ hostexec.StallWatcher = (*followProcess)(nil)
)

// startFollow starts the follow of the session on h at replayFrom, speaking version. It queues the follow in the host's inbox,
// or finds the unsettled follow of the session, then registers the follow's feed from replayFrom and stores its cursor, which
// wakes a follow that its node holds (see Keeper.Feed). An error names the session and the host.
func (h *Host) startFollow(ctx context.Context, session string, replayFrom int64, version int) (*followProcess, error) {
	name := h.cfg.Name
	follow, err := h.cfg.Keeper.Follow(ctx, name, followWork(session, replayFrom))
	if err != nil {
		return nil, fmt.Errorf("fleethost: follow %s on %s: %w", session, name, err)
	}
	process := &followProcess{
		host:       h,
		session:    session,
		version:    version,
		settled:    make(chan struct{}),
		detached:   make(chan struct{}),
		end:        make(chan struct{}),
		changed:    make(chan struct{}),
		taken:      replayFrom,
		consumed:   replayFrom,
		replayFrom: replayFrom,
	}
	feed, err := process.register(ctx, follow, replayFrom, replayFrom, replayFrom)
	if err != nil {
		return nil, err
	}
	process.followID, process.feed = follow, feed
	// The watch outlives ctx, which is the launch's or the re-attach's, so it carries ctx's values but not its cancel.
	go process.watch(context.WithoutCancel(ctx), feed)
	return process, nil
}

// register registers the feed of the follow named follow, from the stdout offset from, and stores its cursor: the offset
// consumed and the replay-from, which is replayFrom no higher than consumed. Feed comes first, so that the pushes the cursor
// resumes are taken. An error names the follow and the host.
func (p *followProcess) register(
	ctx context.Context, follow string, from, consumed, replayFrom int64,
) (FollowFeed, error) {
	keeper, name := p.host.cfg.Keeper, p.host.cfg.Name
	feed := keeper.Feed(name, follow, from)
	cursor := &fleetv1.Cursor{Follow: follow, Consumed: consumed, ReplayFrom: min(replayFrom, consumed), Register: true}
	if err := keeper.Cursor(ctx, name, cursor); err != nil {
		return nil, errors.Join(fmt.Errorf("fleethost: cursor of follow %s on %s: %w", follow, name, err), feed.Close())
	}
	return feed, nil
}

// watch waits for feed to settle. A Result the host has the word of settles the process, and any other is queued again. It
// ends once the process has settled, or once Detach has begun.
func (p *followProcess) watch(ctx context.Context, feed FollowFeed) {
	select {
	case <-feed.Done():
	case <-p.detached:
		return
	}
	res := feed.Result()
	switch {
	case res == nil:
		p.finish(fmt.Errorf("fleethost: follow %s on %s settled with no Result", p.session, p.host.cfg.Name),
			holder.Exit{}, false)
	case res.GetResultCode() == fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE:
		p.queueRefused(ctx, feed, res)
	case !hostHasWord(res):
		p.queueAgain(ctx, feed)
	case !res.GetOk():
		p.finish(holderErr(p.host, p.op(), res), holder.Exit{}, false)
	default:
		exit, found := answerExit(res.GetFollow())
		if found && p.untaken(exit.StdoutEnd) {
			// The holder spooled bytes past the ones this process took, and the follow settled without pushing them to this
			// feed: a feed that was replaced or closed drops what it held. The follow is queued again for those bytes.
			p.queueAgain(ctx, feed)
			return
		}
		p.finish(waitErr(p.host.cfg.Name, exit, found), exit, found)
	}
}

// untaken reports whether the holder's spool, which ends at end, holds bytes past the ones this process has taken from its feeds.
func (p *followProcess) untaken(end int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.taken < end
}

// hostHasWord reports whether res is a Result the host has the word of: a success, or a failure the host gives for the holder
// itself, GONE or UNATTACHABLE. Any other failure is a follow cancelled or failed on the way, which the follow is queued again
// for.
func hostHasWord(res *fleetv1.Result) bool {
	switch res.GetResultCode() {
	case fleetv1.ResultCode_RESULT_CODE_GONE, fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE:
		return true
	default:
		return res.GetOk()
	}
}

// waitErr returns the error that Wait reports for a child that ended with the exit record exit, found or not, as holder.Process
// and holder.Gone report it: nil for status 0, "exit status N", "signal: NAME", and a NoExitRecordError naming host when the
// holder wrote no exit record.
func waitErr(host string, exit holder.Exit, found bool) error {
	switch {
	case !found:
		return &holder.NoExitRecordError{Host: host}
	case exit.Signal != "":
		return errors.New("signal: " + exit.Signal)
	case exit.Code != 0:
		return fmt.Errorf("exit status %d", exit.Code)
	}
	return nil
}

// queueRefused answers res, the Result of a follow whose holder refused its attach (RESULT_CODE_OUT_OF_RANGE): the holder will
// not serve the offset that follow asked for, which may be one the host's inbox stored before the holder trimmed its spool. So
// the follow is queued again at the offset this process needs, as queueAgain queues it. When the follow this process queued
// at that same offset after a refusal is refused too, the holder will not serve the offset the session needs, and queueing it
// again would make no progress: the process settles with the refusal, as a live holder that cannot be attached.
func (p *followProcess) queueRefused(ctx context.Context, old FollowFeed, res *fleetv1.Result) {
	p.mu.Lock()
	need := min(p.replayFrom, p.consumed)
	stuck := p.refused && p.refusedAt == need
	p.refusedAt, p.refused = need, true
	p.mu.Unlock()
	if stuck {
		p.finish(holderErr(p.host, p.op(), res), holder.Exit{}, false)
		return
	}
	p.queueAgain(ctx, old)
}

// queueAgain queues the follow of the session again at its replay-from, once old, its feed, has settled with a Result the host
// does not give the word of. The bytes old still holds are taken first, so that the new feed starts at the first offset no byte
// was taken for. A failure settles the process with its error.
func (p *followProcess) queueAgain(ctx context.Context, old FollowFeed) {
	p.readMu.Lock()
	err := p.drain(old)
	p.readMu.Unlock()
	if err != nil {
		p.finish(err, holder.Exit{}, false)
		return
	}
	p.mu.Lock()
	taken, consumed, replayFrom := p.taken, p.consumed, min(p.replayFrom, p.consumed)
	p.mu.Unlock()
	keeper, name := p.host.cfg.Keeper, p.host.cfg.Name
	follow, err := keeper.Follow(ctx, name, followWork(p.session, replayFrom))
	if err != nil {
		p.finish(fmt.Errorf("fleethost: follow %s on %s: %w", p.session, name, err), holder.Exit{}, false)
		return
	}
	feed, err := p.register(ctx, follow, taken, consumed, replayFrom)
	if err != nil {
		p.finish(err, holder.Exit{}, false)
		return
	}
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		if closeErr := feed.Close(); closeErr != nil {
			p.host.cfg.Logger.DebugContext(ctx, "fleethost: close the feed of a detached follow", "host", name,
				"err", closeErr)
		}
		return
	}
	p.followID, p.feed = follow, feed
	p.wakeLocked()
	p.mu.Unlock()
	go p.watch(ctx, feed)
}

// drain takes into buf the bytes that the settled feed old still holds, so that Read gives them before any byte of the next
// feed. The caller holds readMu.
func (p *followProcess) drain(old FollowFeed) error {
	chunk := make([]byte, holder.ChunkBytes)
	for {
		n, err := old.Read(chunk)
		if n > 0 {
			p.mu.Lock()
			p.buf = append(p.buf, chunk[:n]...)
			p.taken += int64(n)
			p.mu.Unlock()
		}
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("fleethost: drain the feed of %s: %w", p.session, err)
		}
	}
}

// finish ends the reads and settles the process with err, exit and found, which Wait and Exit then report. settled closes
// before the reads end, so that a Read that returns io.EOF, which closes the stdin of the session's transport, finds the process
// settled. A process that is settled already, by its stop, keeps the end it has.
func (p *followProcess) finish(err error, exit holder.Exit, found bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.isSettled() {
		return
	}
	p.err, p.exit, p.found = err, exit, found
	close(p.settled)
	p.ended = true
	p.wakeLocked()
}

// wakeLocked wakes each Read that waits for its feed to change or the reads to end. The caller holds mu.
func (p *followProcess) wakeLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// isSettled reports whether the follow has settled with the host's word.
func (p *followProcess) isSettled() bool {
	select {
	case <-p.settled:
		return true
	default:
		return false
	}
}

// op names the follow of the session in the errors of its Results.
func (p *followProcess) op() string {
	return fmt.Sprintf("follow %q", p.session)
}

// Read gives the child's stdout once each, in offset order. It waits while the follow has no bytes and has not ended, and it
// returns io.EOF once the reads have ended. A read stores no cursor: StoreConsumed stores the cursor of the bytes read, once
// the Writer has stored the output they lead to.
func (p *followProcess) Read(b []byte) (int, error) {
	for {
		n, changed, err := p.readOnce(b)
		if changed == nil {
			return n, err
		}
		<-changed
	}
}

// readOnce reads the stdout once, as Read does. It returns the bytes it reads and the error, or else the channel that closes
// when the feed changes or the reads end, which Read waits on before it reads again.
func (p *followProcess) readOnce(buf []byte) (int, <-chan struct{}, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	p.mu.Lock()
	if p.stdoutClosed {
		p.mu.Unlock()
		return 0, nil, os.ErrClosed
	}
	if len(p.buf) > 0 {
		n := copy(buf, p.buf)
		p.buf = p.buf[n:]
		p.consumed += int64(n)
		p.mu.Unlock()
		return n, nil, nil
	}
	feed, changed := p.feed, p.changed
	p.mu.Unlock()
	n, err := feed.Read(buf)
	switch {
	case n > 0:
		p.mu.Lock()
		p.taken += int64(n)
		p.consumed += int64(n)
		p.mu.Unlock()
		return n, nil, nil
	case err != nil && !errors.Is(err, io.EOF):
		return 0, nil, fmt.Errorf("fleethost: read the stdout of session %s: %w", p.session, err)
	case err == nil:
		return 0, nil, nil
	}
	p.mu.Lock()
	ended := p.ended
	p.mu.Unlock()
	if ended {
		return 0, nil, io.EOF
	}
	select {
	case <-feed.Done():
		// The follow settled, and watch ends the reads or queues the follow again before the feed changes.
		return 0, changed, nil
	default:
		// The feed was closed by another registration of the follow, which takes the pushes from here on.
		return 0, nil, io.EOF
	}
}

// StoreConsumed stores the cursor of the follow once a Writer flush has stored the output it covers. consumed is the stdout
// offset the store holds as consumed, and replayFrom the replay-from that flush stored, which raises the one SetReplayFrom
// allowed and never lowers it. The cursor's replay-from is no higher than consumed. It stores nothing when consumed equals the
// replay-from while the reads have taken bytes past consumed: a stale flush must not replace a pending registration
// at that offset while the controller is reading ahead. The next flush that stores
// past them stores the cursor. A cursor that cannot be stored is logged, and the next flush's cursor covers it.
func (p *followProcess) StoreConsumed(consumed, replayFrom int64) {
	p.mu.Lock()
	p.replayFrom = max(p.replayFrom, replayFrom)
	followID, read, stored := p.followID, p.consumed, min(p.replayFrom, consumed)
	p.mu.Unlock()
	if stored == consumed && read > consumed {
		return
	}
	cursor := &fleetv1.Cursor{Follow: followID, Consumed: consumed, ReplayFrom: stored}
	if err := p.host.cfg.Keeper.Cursor(context.Background(), p.host.cfg.Name, cursor); err != nil {
		p.host.cfg.Logger.Warn("fleethost: store the cursor of a session", "session", p.session, "err", err)
	}
}

// SetReplayFrom allows the holder to trim its spool below off. It never lowers the offset, so a call with a smaller off changes
// nothing. The cursor that carries the offset is stored by StoreConsumed, once the output it covers is stored.
func (p *followProcess) SetReplayFrom(off int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replayFrom = max(p.replayFrom, off)
}

// Stdin returns the write end of the child's stdin.
func (p *followProcess) Stdin() io.WriteCloser {
	return followStdin{p: p}
}

// Stdout returns the read end of the child's stdout.
func (p *followProcess) Stdout() io.ReadCloser {
	return followStdout{p: p}
}

// Stderr returns the child's stderr tail from the exit record, once the follow has settled with one, and "" before.
func (p *followProcess) Stderr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.found {
		return p.exit.Stderr
	}
	return ""
}

// Stop stops the child: the stop is stored in the host's inbox as an item of the follow, and the process settles at once with the
// stop as its end, so Wait returns nil and the reads end. It does not wait for the host's Result, so a host that is away does not
// hold the session's end; the host's node stops the holder when it next takes its inbox. A stop that cannot be stored is returned,
// and the process runs on. A follow that has settled stops nothing.
func (p *followProcess) Stop() error {
	if p.isSettled() {
		return nil
	}
	p.mu.Lock()
	followID := p.followID
	p.mu.Unlock()
	if err := p.host.queueStop(context.Background(), followID, p.session); err != nil {
		return err
	}
	return p.stopped()
}

// stopped settles the process with the stop as its end, once the stop is stored. Wait returns nil, and the reads end, as they do
// when the host has the word of the child's end. The watch of the follow and its feed end as Detach ends them, so a Result that
// settles the follow later settles nothing. A process that has ended already is left as it is.
func (p *followProcess) stopped() error {
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		return nil
	}
	p.ended = true
	feed := p.feed
	close(p.detached)
	p.endOnce.Do(func() { close(p.end) })
	p.err, p.exit, p.found = nil, holder.Exit{}, false
	close(p.settled)
	p.wakeLocked()
	p.mu.Unlock()
	if err := feed.Close(); err != nil {
		return fmt.Errorf("fleethost: close the feed of session %s: %w", p.session, err)
	}
	return nil
}

// Wait returns once the follow has settled: nil for a child that exited with status 0, "exit status N" for one that exited with
// status N, "signal: NAME" for one a signal ended, and a NoExitRecordError when the holder wrote no exit record. A GONE Result
// wraps holder.ErrGone, and an UNATTACHABLE one wraps holder.ErrUnattachable.
func (p *followProcess) Wait() error {
	<-p.settled
	return p.err
}

// Settled returns a channel that closes once the follow has settled with the host's word, so that Wait returns at once. It
// closes before the reads end (see finish), so a reader whose stdout ended without Detach finds it closed.
func (p *followProcess) Settled() <-chan struct{} {
	return p.settled
}

// Detach ends the feed and leaves the follow queued: its node keeps the child running and holds the follow's pushes until a
// process takes the follow again. Detach is idempotent.
func (p *followProcess) Detach() error {
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		return nil
	}
	p.ended = true
	feed := p.feed
	close(p.detached)
	p.endOnce.Do(func() { close(p.end) })
	p.wakeLocked()
	p.mu.Unlock()
	if err := feed.Close(); err != nil {
		return fmt.Errorf("fleethost: close the feed of session %s: %w", p.session, err)
	}
	return nil
}

// AttachWait returns the attach wait that the follow's node reports, read from the feed the process takes its pushes from, and the
// channel that closes at its next change. Once queueAgain replaces the feed, it reads the wait of the follow queued again. A follow
// with no report reads as attached.
func (p *followProcess) AttachWait() (hostexec.AttachWait, <-chan struct{}) {
	p.mu.Lock()
	feed := p.feed
	p.mu.Unlock()
	return feedAttachWait(feed)
}

// feedAttachWait returns the attach wait of feed, when feed reports one as an AttachWaitFeed does, and reads as attached otherwise,
// with no channel, since such a feed does not change.
func feedAttachWait(feed FollowFeed) (hostexec.AttachWait, <-chan struct{}) {
	waiting, ok := feed.(AttachWaitFeed)
	if !ok {
		return hostexec.AttachWait{}, nil
	}
	return waiting.AttachWait()
}

// Stall returns the stall of the follow's gate that the node reports, read from the feed the process takes its pushes from, and the
// channel that closes at its next change. A feed that has settled reads as no stall with no channel, so the channel is then the
// process's own, which closes once queueAgain replaces the feed with the follow queued again, and that follow's stall is read. A
// follow with no report reads as no stall.
func (p *followProcess) Stall() (hostexec.Stall, <-chan struct{}) {
	p.mu.Lock()
	feed, changed := p.feed, p.changed
	p.mu.Unlock()
	stall, feedChanged := feedStall(feed)
	if feedChanged == nil {
		return stall, changed
	}
	return stall, feedChanged
}

// feedStall returns the stall of feed, when feed reports one as a StallFeed does, and reads as no stall otherwise, with no channel,
// since such a feed does not change.
func feedStall(feed FollowFeed) (hostexec.Stall, <-chan struct{}) {
	stalling, ok := feed.(StallFeed)
	if !ok {
		return hostexec.Stall{}, nil
	}
	return stalling.Stall()
}

// Exit returns the exit record of the settled follow, and whether the holder wrote one. Before the follow settles it returns
// no record.
func (p *followProcess) Exit() (holder.Exit, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exit, p.found
}

// Version returns the wire version the process was started to speak.
func (p *followProcess) Version() int {
	return p.version
}

// write writes data to the child's stdin as a write Work of the follow under writeID, and returns once the holder has written it,
// or answered writeID as a duplicate. Writes are made one at a time, in the order they are made, so each waits for the Result of
// the one before it. A write answered NOT_FOUND found no live follow of the session, which the node has only once its follow Work
// is taken, so it is made again under the follow that is current. A write fails once the follow has settled.
func (p *followProcess) write(writeID string, data []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	op := fmt.Sprintf("write to follow %q", p.session)
	for {
		// A settled follow has ended its holder's child, so the write fails as ErrGone even when the stdin is closed, since the
		// session's transport closes its stdin once the stdout ends, which a settled follow ends.
		if p.isSettled() {
			return 0, fmt.Errorf("fleethost: session %s has ended: %w", p.session, holder.ErrGone)
		}
		p.mu.Lock()
		closed, followID := p.stdinClosed, p.followID
		p.mu.Unlock()
		if closed {
			return 0, os.ErrClosed
		}
		res, err := p.call(op, writeWork(followID, writeID, data))
		if err != nil {
			return 0, err
		}
		switch {
		case res.GetOk():
			return len(data), nil
		case res.GetResultCode() == fleetv1.ResultCode_RESULT_CODE_NOT_FOUND:
			continue
		}
		return 0, holderErr(p.host, op, res)
	}
}

// call queues the write Work work of the process, and waits for the host to answer it. The wait ends once Detach begins, so a
// write to a host that takes no Work does not hold its caller past the process: a settled follow's host has spoken, so its
// write is answered.
func (p *followProcess) call(op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-p.end:
			cancel()
		case <-ctx.Done():
		}
	}()
	return call(ctx, p.host, op, work)
}

// followStdin is the write end of a followProcess's stdin.
type followStdin struct {
	p *followProcess
}

// Write writes b to the child's stdin under a fresh write id, and returns once the holder has written it.
func (s followStdin) Write(b []byte) (int, error) {
	id, err := newWriteID()
	if err != nil {
		return 0, err
	}
	return s.p.write(id, b)
}

// WriteWithID writes b to the child's stdin under id, and returns once the holder has written it. The holder answers a repeat of
// a recorded id as a duplicate, which counts as written, so the child receives b once.
func (s followStdin) WriteWithID(id string, b []byte) (int, error) {
	return s.p.write(id, b)
}

// Close makes later writes fail with os.ErrClosed. It does not affect a write in flight.
func (s followStdin) Close() error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.p.stdinClosed = true
	return nil
}

// followStdout is the read end of a followProcess's stdout.
type followStdout struct {
	p *followProcess
}

// Read copies the child's stdout into b, waiting for output or the end of the follow.
func (s followStdout) Read(b []byte) (int, error) {
	return s.p.Read(b)
}

// Close wakes a Read that waits on the feed, and later Reads fail with os.ErrClosed. The follow keeps running, so its pushes
// still reach the host's node, and nothing reads them.
func (s followStdout) Close() error {
	s.p.mu.Lock()
	s.p.stdoutClosed = true
	feed := s.p.feed
	s.p.wakeLocked()
	s.p.mu.Unlock()
	if err := feed.Close(); err != nil {
		return fmt.Errorf("fleethost: close the feed of session %s: %w", s.p.session, err)
	}
	return nil
}

// newWriteID returns a fresh write id: 16 random bytes in hex.
func newWriteID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("fleethost: write id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// followWork returns the follow Work of the session, from replayFrom.
func followWork(session string, replayFrom int64) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{Session: session, ReplayFrom: replayFrom}}}
}

// gateFollowWork returns the follow Work of the gate whose holder directory is dir. A gate's follow pushes no output.
func gateFollowWork(dir string) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{HolderDir: dir, Gate: true}}}
}

// gateHold is the hostexec.Held of a gate's child on a host. The child's end is the gate's follow, which names the gate's holder
// directory: it pushes no output and settles with the gate's exit record. Wait returns once the follow has settled with the
// host's word, and Detach leaves the follow queued, so the host's node keeps the child running and holds the record for the
// next follow of the gate. A follow that settles with a Result the host does not give the word of is queued again, as a
// session's follow is.
type gateHold struct {
	host *Host
	dir  string
	// settled closes once the follow has settled with the host's word. err, exit and found are set before it closes.
	settled chan struct{}
	// detached closes once Detach has begun, which ends the watch of the follow.
	detached chan struct{}

	// mu guards every field below.
	mu sync.Mutex
	// feed is the feed of the follow queued now, which Detach closes. ended is set once the follow has settled or Detach has begun.
	// changed closes, and is replaced, whenever feed is replaced or the hold settles (see wakeLocked).
	feed    FollowFeed
	changed chan struct{}
	ended   bool
	err     error
	exit    holder.Exit
	found   bool
}

// Compile-time checks that a gateHold is a hostexec.Held, and that it reports the attach wait and the stall of its follow.
var (
	_ hostexec.Held         = (*gateHold)(nil)
	_ hostexec.AttachWaiter = (*gateHold)(nil)
	_ hostexec.StallWatcher = (*gateHold)(nil)
)

// startGateFollow queues the follow of the gate whose holder directory is dir on h, or finds its unsettled follow, registers the
// follow's feed, and returns the gateHold that waits for the follow to settle. An error names the gate and the host.
func (h *Host) startGateFollow(ctx context.Context, dir string) (*gateHold, error) {
	name := h.cfg.Name
	follow, err := h.cfg.Keeper.Follow(ctx, name, gateFollowWork(dir))
	if err != nil {
		return nil, fmt.Errorf("fleethost: follow gate %s on %s: %w", dir, name, err)
	}
	feed := h.cfg.Keeper.Feed(name, follow, 0)
	hold := &gateHold{
		host:     h,
		dir:      dir,
		settled:  make(chan struct{}),
		detached: make(chan struct{}),
		feed:     feed,
		changed:  make(chan struct{}),
	}
	// The watch outlives ctx, which is the launch's or the re-attach's, so it carries ctx's values but not its cancel.
	go hold.watch(context.WithoutCancel(ctx), feed)
	return hold, nil
}

// Wait returns once the follow has settled: nil for a child that exited with status 0, "exit status N" for one that exited with
// status N, "signal: NAME" for one a signal ended, and a NoExitRecordError when the holder wrote no exit record. A GONE Result
// wraps holder.ErrGone, and an UNATTACHABLE one wraps holder.ErrUnattachable.
func (g *gateHold) Wait() error {
	<-g.settled
	return g.err
}

// Detach ends this caller's hold on the child and leaves the follow queued: the host's node keeps the child running and holds the
// record for the next follow of the gate. Detach is idempotent.
func (g *gateHold) Detach() error {
	g.mu.Lock()
	if g.ended {
		g.mu.Unlock()
		return nil
	}
	g.ended = true
	feed := g.feed
	close(g.detached)
	g.mu.Unlock()
	if err := feed.Close(); err != nil {
		return fmt.Errorf("fleethost: close the feed of gate %s: %w", g.dir, err)
	}
	return nil
}

// AttachWait returns the attach wait that the follow's node reports, read from the feed of the follow queued now, and the channel that
// closes at its next change. A follow with no report reads as attached.
func (g *gateHold) AttachWait() (hostexec.AttachWait, <-chan struct{}) {
	g.mu.Lock()
	feed := g.feed
	g.mu.Unlock()
	return feedAttachWait(feed)
}

// Stall returns the stall of the gate that the follow's node reports, read from the feed of the follow queued now, and the channel
// that closes at its next change. A feed that has settled reads as no stall with no channel, so the channel is then the hold's own,
// which closes once the follow queued again replaces the feed. A follow with no report reads as no stall.
func (g *gateHold) Stall() (hostexec.Stall, <-chan struct{}) {
	g.mu.Lock()
	feed, changed := g.feed, g.changed
	g.mu.Unlock()
	stall, feedChanged := feedStall(feed)
	if feedChanged == nil {
		return stall, changed
	}
	return stall, feedChanged
}

// Exit returns the exit record of the settled follow, and whether the holder wrote one. Before the follow settles it returns no
// record.
func (g *gateHold) Exit() (holder.Exit, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exit, g.found
}

// watch waits for feed to settle, then settles the hold with the follow's Result, or queues the follow again when the Result is
// not the host's word. It ends once the hold has settled, or once Detach has begun.
func (g *gateHold) watch(ctx context.Context, feed FollowFeed) {
	select {
	case <-feed.Done():
	case <-g.detached:
		return
	}
	name := g.host.cfg.Name
	res := feed.Result()
	switch {
	case res == nil:
		g.finish(fmt.Errorf("fleethost: gate %s on %s settled with no Result", g.dir, name), holder.Exit{}, false)
	case !hostHasWord(res):
		g.queueAgain(ctx)
	case !res.GetOk():
		g.finish(holderErr(g.host, fmt.Sprintf("follow of gate %q", g.dir), res), holder.Exit{}, false)
	default:
		exit, found := answerExit(res.GetFollow())
		g.finish(waitErr(name, exit, found), exit, found)
	}
}

// queueAgain queues the follow of the gate again, and watches the new follow in place of the one that settled without the host's
// word. A follow queued once Detach has begun is closed at once.
func (g *gateHold) queueAgain(ctx context.Context) {
	keeper, name := g.host.cfg.Keeper, g.host.cfg.Name
	follow, err := keeper.Follow(ctx, name, gateFollowWork(g.dir))
	if err != nil {
		g.finish(fmt.Errorf("fleethost: follow gate %s on %s: %w", g.dir, name, err), holder.Exit{}, false)
		return
	}
	feed := keeper.Feed(name, follow, 0)
	g.mu.Lock()
	if g.ended {
		g.mu.Unlock()
		if closeErr := feed.Close(); closeErr != nil {
			g.host.cfg.Logger.DebugContext(ctx, "fleethost: close the feed of a detached gate", "host", name,
				"err", closeErr)
		}
		return
	}
	g.feed = feed
	g.wakeLocked()
	g.mu.Unlock()
	go g.watch(ctx, feed)
}

// finish settles the hold with err, exit and found, which Wait and Exit then report.
func (g *gateHold) finish(err error, exit holder.Exit, found bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ended = true
	g.err, g.exit, g.found = err, exit, found
	close(g.settled)
	g.wakeLocked()
}

// wakeLocked wakes each reader that waits on a change in the hold's feed or on its settling. The caller holds mu.
func (g *gateHold) wakeLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// writeWork returns the write Work that writes data to the stdin of the follow named follow, under writeID.
func writeWork(follow, writeID string, data []byte) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{Follow: follow, WriteId: writeID, Data: data}}}
}
