package fleethost_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// attachWaitHost is the host the attach-wait tests run their follows on.
const attachWaitHost = "b"

// attachWaitMoved is how far the attach clock of the host moves before a follow starts, so that the wait's start is not the
// clock's first moment.
const attachWaitMoved = time.Minute

// attachWaitStdout is the stdout that the holder of an attach-wait test spools once it has ended.
const attachWaitStdout = "ready\n"

// attachWaitKind is a kind of follow the attach-wait tests run: a session's, which pushes its holder's stdout, or a gate's, which
// pushes none.
type attachWaitKind struct {
	name string
	gate bool
}

// attachWaitKinds returns the kinds of follow the attach-wait tests run.
func attachWaitKinds() []attachWaitKind {
	return []attachWaitKind{{name: "session"}, {name: "gate", gate: true}}
}

// attachWaitFollow is a follow of an attach-wait test: the process of a session, or the held of a gate. It exposes the attach wait
// of its follow, and it settles with its Wait.
type attachWaitFollow interface {
	hostexec.AttachWaiter
	Wait() error
	Detach() error
}

// attachHolder is the holder of one session or gate in the attach-wait tests. It is a fake that holds the directory's lock, as a
// live holder does, names this wire version in its wire file, and serves its socket. It answers no hello until the test answers
// it, so an attach whose hello is withheld gives up on the agent's clock. Once it answers, it attaches each controller that
// attaches, and it holds the stream it attached open until the controller goes. It counts the attaches it answers.
type attachHolder struct {
	dir  string
	sock string
	// lock is the open file that holds the directory's lock. releaseOnce guards its close.
	lock        *os.File
	releaseOnce sync.Once
	// serving counts the accept loop and its connection handlers.
	serving sync.WaitGroup
	// mu guards the fields below.
	mu       sync.Mutex
	listener *net.UnixListener
	// answering applies only to new hellos. Each withheld hello must end in EOF on its own connection.
	answering bool
	withheld  int
	abandoned int
	attaches  int
	attached  net.Conn
	// changed closes, and is replaced, on each handshake event or failure.
	changed chan struct{}
	// errs holds what the holder's goroutines met, which the test reports when it stops the holder.
	errs []error
}

// newAttachHolder returns the holder of the session or gate named name on the host, with its lock taken, its wire file written and
// its socket served. Its hellos are withheld until the test answers them. The holder is stopped when the test ends.
func newAttachHolder(t *testing.T, fleet *fleettest.Fleet, name string) *attachHolder {
	t.Helper()
	dir, err := holder.SessionDir(filepath.Join(fleet.StateDirs[attachWaitHost], "holders"), name)
	if err != nil {
		t.Fatalf("holder directory of %s: %v", name, err)
	}
	if err = holder.PrepareDir(dir); err != nil {
		t.Fatalf("prepare the holder directory %s: %v", dir, err)
	}
	lock, err := holder.Lock(filepath.Join(dir, holder.LockName))
	if err != nil {
		t.Fatalf("take the lock of %s: %v", dir, err)
	}
	sock, err := holder.SocketPath(dir)
	if err != nil {
		t.Fatalf("socket of %s: %v", dir, err)
	}
	wire := []byte(strconv.Itoa(holder.WireVersion))
	if err = os.WriteFile(filepath.Join(dir, holder.WireName), wire, 0o600); err != nil {
		t.Fatalf("write the wire file of %s: %v", dir, err)
	}
	h := &attachHolder{dir: dir, sock: sock, lock: lock, changed: make(chan struct{})}
	h.listen(t)
	t.Cleanup(func() { h.stop(t, fleet) })
	return h
}

// listen serves the holder's socket from now on.
func (h *attachHolder) listen(t *testing.T) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen on %s: %v", h.sock, err)
	}
	h.mu.Lock()
	h.listener = listener
	h.mu.Unlock()
	h.serving.Go(func() { h.accept(listener) })
}

// accept handles each connection that listener takes, until listener closes.
func (h *attachHolder) accept(listener *net.UnixListener) {
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				h.fail(err)
			}
			return
		}
		h.serving.Go(func() { h.handle(conn) })
	}
}

// handle decides once per hello. A withheld connection only reads until the agent gives up; enabling replies for a retry
// can never wake an earlier handler to write to a closed socket.
func (h *attachHolder) handle(conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			h.fail(err)
		}
	}()
	frames := holder.NewFrameReader(conn)
	hello, err := frames.Read()
	if err != nil {
		h.fail(fmt.Errorf("read hello: %w", err))
		return
	}
	if hello.Type != holder.TypeHello {
		h.fail(fmt.Errorf("controller sent %q first, want %q", hello.Type, holder.TypeHello))
		return
	}
	h.mu.Lock()
	answer := h.answering
	h.mu.Unlock()
	if !answer {
		h.withhold(frames)
		return
	}
	reply := holder.Frame{Type: holder.TypeHello, Version: holder.WireVersion, Session: filepath.Base(h.dir)}
	if err = holder.WriteFrame(conn, reply); err != nil {
		h.fail(fmt.Errorf("answer hello: %w", err))
		return
	}
	attach, err := frames.Read()
	if err != nil {
		h.fail(fmt.Errorf("read attach: %w", err))
		return
	}
	if attach.Type != holder.TypeAttach {
		h.fail(fmt.Errorf("controller sent %q after its hello, want %q", attach.Type, holder.TypeAttach))
		return
	}
	attached := holder.Frame{
		Type:       holder.TypeAttached,
		Consumed:   attach.ReplayFrom,
		ReplayFrom: attach.ReplayFrom,
		End:        attach.ReplayFrom,
	}
	if err = holder.WriteFrame(conn, attached); err != nil {
		h.fail(fmt.Errorf("answer attach: %w", err))
		return
	}
	h.change(func() {
		h.attaches++
		h.attached = conn
	})
	// Drain the controller's acks until it goes.
	for {
		if _, err = frames.Read(); err != nil {
			if !errors.Is(err, io.EOF) {
				h.fail(fmt.Errorf("read attached stream: %w", err))
			}
			return
		}
	}
}

// withhold signals that the attempt reached hello, then checks that the agent closes it without sending an attach.
func (h *attachHolder) withhold(frames *holder.FrameReader) {
	h.change(func() { h.withheld++ })
	frame, err := frames.Read()
	switch {
	case errors.Is(err, io.EOF):
		h.change(func() { h.abandoned++ })
	case err != nil:
		h.fail(fmt.Errorf("read after withheld hello: %w", err))
	default:
		h.fail(fmt.Errorf("controller sent %q after withheld hello, want EOF", frame.Type))
	}
}

// answer lets the holder answer the hellos it reads, from now on.
func (h *attachHolder) answer() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answering = true
}

// finishAttached proves the node consumed the attach reply before cleanup cancels its stream. A prompt attach sends
// no report, so the holder's successful write alone does not tell us the node read it.
func (h *attachHolder) finishAttached(t *testing.T, follow attachWaitFollow) {
	t.Helper()
	h.mu.Lock()
	conn := h.attached
	h.mu.Unlock()
	exit := holder.Frame{Type: holder.TypeExit, Exit: &holder.Exit{Reason: holder.ReasonExited}}
	if err := holder.WriteFrame(conn, exit); err != nil {
		t.Fatalf("send exit to attached follow: %v", err)
	}
	if err := follow.Wait(); err != nil {
		t.Fatalf("attached follow ended with %v, want exit status 0", err)
	}
	if n := h.attachCount(); n != 1 {
		t.Fatalf("holder answered %d attaches, want exactly one", n)
	}
}

// end ends the holder as a holder does once its child has ended: its spool holds the child's stdout, its exit record is written, its
// socket stops being served and its lock is released, so the lock is free for the follow that waits on it.
func (h *attachHolder) end(t *testing.T) {
	t.Helper()
	spool, err := holder.NewSpool(h.dir, holder.SpoolConfig{})
	if err != nil {
		t.Fatalf("open the spool of %s: %v", h.dir, err)
	}
	if err = spool.Append([]byte(attachWaitStdout)); err != nil {
		t.Fatalf("spool the stdout of %s: %v", h.dir, err)
	}
	spool.Seal()
	if err = spool.Close(); err != nil {
		t.Fatalf("close the spool of %s: %v", h.dir, err)
	}
	exit := holder.Exit{Reason: holder.ReasonExited, StdoutEnd: int64(len(attachWaitStdout))}
	if err = holder.WriteExit(filepath.Join(h.dir, holder.ExitName), exit); err != nil {
		t.Fatalf("write the exit record of %s: %v", h.dir, err)
	}
	if err = h.closeListener(); err != nil {
		t.Fatalf("stop serving %s: %v", h.sock, err)
	}
	if err = h.releaseLock(); err != nil {
		t.Fatalf("release the lock of %s: %v", h.dir, err)
	}
}

// closeListener stops the holder serving its socket, once.
func (h *attachHolder) closeListener() error {
	h.mu.Lock()
	listener := h.listener
	h.listener = nil
	h.mu.Unlock()
	if listener == nil {
		return nil
	}
	if err := listener.Close(); err != nil {
		return fmt.Errorf("close the listener: %w", err)
	}
	return nil
}

// releaseLock releases the directory's lock, once.
func (h *attachHolder) releaseLock() error {
	var err error
	h.releaseOnce.Do(func() {
		if closeErr := h.lock.Close(); closeErr != nil {
			err = fmt.Errorf("close the lock: %w", closeErr)
		}
	})
	return err
}

// stop ends the holder when the test ends, and reports what its goroutines met.
func (h *attachHolder) stop(t *testing.T, fleet *fleettest.Fleet) {
	t.Helper()
	if err := h.closeListener(); err != nil {
		t.Errorf("stop the holder of %s: %v", h.dir, err)
	}
	if err := h.releaseLock(); err != nil {
		t.Errorf("release the lock of %s: %v", h.dir, err)
	}
	// Detach leaves the node following. Stop it so all stream readers finish before we collect their errors.
	fleet.StopAgent(t, attachWaitHost)
	h.serving.Wait()
	h.mu.Lock()
	errs := h.errs
	h.mu.Unlock()
	for _, err := range errs {
		t.Errorf("holder of %s: %v", h.dir, err)
	}
}

// change runs fn under mu, and then wakes each waiter that awaits a change.
func (h *attachHolder) change(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
	close(h.changed)
	h.changed = make(chan struct{})
}

// fail records err, which one of the holder's goroutines met.
func (h *attachHolder) fail(err error) {
	h.change(func() { h.errs = append(h.errs, err) })
}

// attachCount returns how many attaches the holder has answered.
func (h *attachHolder) attachCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.attaches
}

// await checks ready under mu after each change. A failed handshake wakes the test too.
func (h *attachHolder) await(t *testing.T, ready func() bool) {
	t.Helper()
	for {
		h.mu.Lock()
		if len(h.errs) != 0 {
			err := h.errs[0]
			h.mu.Unlock()
			t.Fatalf("holder handshake failed: %v", err)
		}
		if ready() {
			h.mu.Unlock()
			return
		}
		changed := h.changed
		h.mu.Unlock()
		<-changed
	}
}

// startAttachWait starts the follow of the session or gate named name on the attach-wait host, the way the host's holder is
// followed: a session's process by Reattach at offset 0, and a gate's held by the gate's follow. The follow is detached when the
// test ends.
func startAttachWait(t *testing.T, fleet *fleettest.Fleet, kind attachWaitKind, name string) attachWaitFollow {
	t.Helper()
	host := fleet.Holders[attachWaitHost]
	var started any
	if kind.gate {
		dir, err := holder.SessionDir(filepath.Join(fleet.StateDirs[attachWaitHost], "holders"), name)
		if err != nil {
			t.Fatalf("holder directory of gate %s: %v", name, err)
		}
		held, reattachErr := host.Exec().Reattach(t.Context(), dir, "")
		if reattachErr != nil {
			t.Fatalf("follow gate %s: %v", name, reattachErr)
		}
		started = held
	} else {
		process, _, reattachErr := host.Reattach(t.Context(), name, 0, holder.WireVersion)
		if reattachErr != nil {
			t.Fatalf("follow session %s: %v", name, reattachErr)
		}
		started = process
	}
	follow, ok := started.(attachWaitFollow)
	if !ok {
		t.Fatalf("the follow of %s is %T, which exposes no attach wait", name, started)
	}
	t.Cleanup(func() {
		if err := follow.Detach(); err != nil {
			t.Errorf("detach the follow of %s: %v", name, err)
		}
	})
	return follow
}

// awaitAttachWait returns the attach wait of follow once want holds for it. The test waits for each change in the wait, so it moves
// on as the node reports, and does not poll.
func awaitAttachWait(follow attachWaitFollow, want func(hostexec.AttachWait) bool) hostexec.AttachWait {
	for {
		wait, changed := follow.AttachWait()
		if want(wait) {
			return wait
		}
		<-changed
	}
}

// giveUpFirstAttempt expires the first attempt at hello, not during dial: the agent arms its timer before it connects.
// Wait for the holder to see EOF as well as the retry timer, which the node arms after reporting its wait.
func (h *attachHolder) giveUpFirstAttempt(
	t *testing.T,
	fleet *fleettest.Fleet,
	follow attachWaitFollow,
) hostexec.AttachWait {
	t.Helper()
	fleet.AwaitAttachTimer(t, attachWaitHost)
	h.await(t, func() bool { return h.withheld > 0 })
	fleet.AdvanceAttachClock(t, attachWaitHost, holder.AttachTimeout)
	h.await(t, func() bool { return h.abandoned > 0 })
	fleet.AwaitAttachTimer(t, attachWaitHost)
	wait, _ := follow.AttachWait()
	return wait
}

// TestFollowReportsAttachWait checks the attach wait that a follow reports to the controller. A follow whose holder holds its lock
// and withholds its answer reports that it waits, and since when, before any output, and the process or the gate exposes it. Once
// the holder answers, the follow reports that it attached, and the wait is no longer reported. A lock that frees while the follow
// waits settles it as an ended holder's, with no attached report. A follow whose holder answers at once reports no wait, so it reads
// as attached, as a follow of a node that sends no report does.
func TestFollowReportsAttachWait(t *testing.T) {
	t.Parallel()
	for _, kind := range attachWaitKinds() {
		t.Run(kind.name+" withheld then answered", func(t *testing.T) {
			t.Parallel()
			checkWaitThenAttached(t, kind)
		})
		t.Run(kind.name+" lock frees while waiting", func(t *testing.T) {
			t.Parallel()
			checkLockFreesWhileWaiting(t, kind)
		})
		t.Run(kind.name+" answered at once", func(t *testing.T) {
			t.Parallel()
			checkAnsweredAtOnce(t, kind)
		})
	}
}

// checkWaitThenAttached fails the test unless the follow of kind reports its wait since its first attempt, while its holder withholds
// the answer, and reports it attached once the holder answers.
func checkWaitThenAttached(t *testing.T, kind attachWaitKind) {
	t.Helper()
	fleet := fleettest.Start(t, attachWaitHost)
	name := "withheld-" + kind.name
	h := newAttachHolder(t, fleet, name)
	fleet.AdvanceAttachClock(t, attachWaitHost, attachWaitMoved)
	since := fleet.AttachClockNow(t, attachWaitHost)
	follow := startAttachWait(t, fleet, kind, name)

	// The first attempt gives up once its bound passes on the agent's clock, and the follow then reports its wait.
	wait := h.giveUpFirstAttempt(t, fleet, follow)
	if !wait.Waiting {
		t.Fatal("the follow does not report that it waits once its first attempt gave up")
	}
	if !wait.Since.Equal(since) {
		t.Fatalf("the follow waits since %v, want since the start of its first attempt, %v", wait.Since, since)
	}
	if n := h.attachCount(); n != 0 {
		t.Fatalf("the holder answered %d attaches while it withheld its answer, want none", n)
	}

	// The holder answers. The follow waits AttachTimeout before its next attempt, which attaches the holder.
	h.answer()
	fleet.AwaitAttachTimer(t, attachWaitHost)
	fleet.AdvanceAttachClock(t, attachWaitHost, holder.AttachTimeout)
	h.await(t, func() bool { return h.attaches > 0 })
	awaitAttachWait(follow, func(wait hostexec.AttachWait) bool { return !wait.Waiting })
	h.finishAttached(t, follow)
}

// checkLockFreesWhileWaiting fails the test unless the follow of kind, whose holder's lock frees while it waits, settles as an ended
// holder's: with the child's exit, and no attach of the holder.
func checkLockFreesWhileWaiting(t *testing.T, kind attachWaitKind) {
	t.Helper()
	fleet := fleettest.Start(t, attachWaitHost)
	name := "ended-" + kind.name
	h := newAttachHolder(t, fleet, name)
	follow := startAttachWait(t, fleet, kind, name)
	if wait := h.giveUpFirstAttempt(t, fleet, follow); !wait.Waiting {
		t.Fatal("the follow does not report that it waits once its first attempt gave up")
	}

	h.end(t)
	if err := follow.Wait(); err != nil {
		t.Fatalf("the follow settled with %v, want the ended child's exit status 0", err)
	}
	if wait, _ := follow.AttachWait(); wait.Waiting {
		t.Fatalf("the settled follow still waits since %v", wait.Since)
	}
	if n := h.attachCount(); n != 0 {
		t.Fatalf("the follow attached the holder %d times, want none: its lock freed before any attach", n)
	}
}

// checkAnsweredAtOnce fails the test unless the follow of kind, whose holder answers its first attempt, reports no wait: it reads as
// attached.
func checkAnsweredAtOnce(t *testing.T, kind attachWaitKind) {
	t.Helper()
	fleet := fleettest.Start(t, attachWaitHost)
	name := "prompt-" + kind.name
	h := newAttachHolder(t, fleet, name)
	h.answer()
	follow := startAttachWait(t, fleet, kind, name)
	h.await(t, func() bool { return h.attaches > 0 })
	if wait, _ := follow.AttachWait(); wait.Waiting {
		t.Fatalf("the follow reads waiting since %v, though its first attempt attached: a follow with no report "+
			"reads as attached", wait.Since)
	}
	h.finishAttached(t, follow)
}
