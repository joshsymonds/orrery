package node

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

const (
	// awaitFirst is the stdout a holder of the await tests writes before awaitFrom, and awaitRest is the stdout after it.
	awaitFirst = "ready\n"
	awaitRest  = "tail\n"
	// awaitFrom is the replay_from of a session's follow in the await tests: the offset just past awaitFirst.
	awaitFrom = int64(len(awaitFirst))
	// awaitEnd is the offset just past the last byte of the holder's stdout.
	awaitEnd = int64(len(awaitFirst) + len(awaitRest))
	// awaitSession is the session of the await tests.
	awaitSession = "awaited"
	// awaitWithheld is how many attempts TestFollowAwaitsLateHolder lets give up before its holder answers.
	awaitWithheld = 3
	// awaitAttemptTimers is how many timers a failed attempt leaves on the agent's clock: the attempt's bound, and the wait before
	// the next attempt.
	awaitAttemptTimers = 2
)

// awaitFollow is a kind of follow that the await tests run, each as a subtest. A session's follow pushes its holder's stdout from
// awaitFrom. A gate's follow pushes nothing, and starts at offset 0.
type awaitFollow struct {
	name string
	gate bool
}

// awaitFollows returns the kinds of follow the await tests run.
func awaitFollows() []awaitFollow {
	return []awaitFollow{{name: "session"}, {name: "gate", gate: true}}
}

// work returns the follow Work that follows the await tests' holder in stateDir.
func (k awaitFollow) work(stateDir string) *fleetv1.Work {
	if k.gate {
		return gateFollowWork(v2HolderDir(stateDir, awaitSession))
	}
	return followWork(awaitSession, awaitFrom)
}

// from returns the offset the follow attaches its holder at.
func (k awaitFollow) from() int64 {
	if k.gate {
		return 0
	}
	return awaitFrom
}

// awaitAgent returns an Agent that serves the holders in stateDir through local, and that times its waits on a clock of its own,
// which the test moves.
func awaitAgent(t *testing.T, local holderhost.Host, stateDir string) (*Agent, *followClock) {
	t.Helper()
	clock := newFollowClock()
	agent, err := NewAgent(AgentConfig{Holders: local, StateDir: stateDir, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	return agent, clock
}

// followRun is a follow that a test runs in the background. Its Result is read once, with await, and settled closes once the
// follow has settled, so that a test waiting on the follow stops when the follow ends first.
type followRun struct {
	result  chan *fleetv1.Result
	settled chan struct{}
}

// startFollow runs agent.Follow on work in the background, pushing through pushes.
func startFollow(t *testing.T, agent *Agent, work *fleetv1.Work, pushes *followPushes) *followRun {
	t.Helper()
	run := &followRun{result: make(chan *fleetv1.Result, 1), settled: make(chan struct{})}
	go func() {
		run.result <- agent.Follow(t.Context(), work, pushes.push)
		close(run.settled)
	}()
	return run
}

// await returns the Result of the follow, once it has settled.
func (r *followRun) await() *fleetv1.Result {
	return <-r.result
}

// awaitTimers blocks until the agent has armed n timers. It fails the test with the follow's Result if the follow settles first.
func (r *followRun) awaitTimers(t *testing.T, clock *followClock, n int) {
	t.Helper()
	if !clock.awaitArmed(n, r.settled) {
		t.Fatalf("the follow settled before arming timer %d: %v", n, r.await())
	}
}

// awaitHellos blocks until the holder has read n hellos. It fails the test with the follow's Result if the follow settles first.
func (r *followRun) awaitHellos(t *testing.T, h *awaitHolder, n int) {
	t.Helper()
	if !h.awaitHellos(n, r.settled) {
		t.Fatalf("the follow settled before its holder read hello %d: %v", n, r.await())
	}
}

// followClock is the Clock of the await tests. Its time moves only when a test advances it. It counts the timers the agent arms, so
// a test can wait until the agent is waiting on the timer that the test expects.
type followClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []followTimer
	// armed counts the timers armed so far, and advanced the Advance calls.
	armed    int
	advanced int
	// changed closes, and is replaced, whenever a timer is armed.
	changed chan struct{}
}

// followTimer is a timer armed on a followClock. It fires once the clock reaches due.
type followTimer struct {
	due  time.Time
	fire chan time.Time
}

// newFollowClock returns a followClock at the Unix epoch, with no timer armed.
func newFollowClock() *followClock {
	return &followClock{now: time.Unix(0, 0).UTC(), changed: make(chan struct{})}
}

// Now returns the clock's time.
func (c *followClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After arms a timer that fires once d has passed on the clock. A timer whose due time has come fires at once.
func (c *followClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	fire := make(chan time.Time, 1)
	c.timers = append(c.timers, followTimer{due: c.now.Add(d), fire: fire})
	c.armed++
	close(c.changed)
	c.changed = make(chan struct{})
	c.fireDueLocked()
	return fire
}

// Advance moves the clock forward by d, and fires each timer that has come due.
func (c *followClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.advanced++
	c.fireDueLocked()
}

// fireDueLocked fires and removes each timer whose due time has come. The caller holds mu.
func (c *followClock) fireDueLocked() {
	pending := c.timers[:0]
	for _, timer := range c.timers {
		if c.now.Before(timer.due) {
			pending = append(pending, timer)
			continue
		}
		timer.fire <- c.now
	}
	c.timers = pending
}

// awaitArmed blocks until the agent has armed at least n timers, and reports true. It reports false when stop closes first.
func (c *followClock) awaitArmed(n int, stop <-chan struct{}) bool {
	for {
		c.mu.Lock()
		if c.armed >= n {
			c.mu.Unlock()
			return true
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-changed:
		case <-stop:
			return false
		}
	}
}

// armedCount returns how many timers the agent has armed.
func (c *followClock) armedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.armed
}

// advances returns how many times the test has moved the clock.
func (c *followClock) advances() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.advanced
}

// awaitHolder is the holder of an await test. It is a fake that holds its session's lock as a live holder does, with a wire file
// that names its version, and that serves its socket only when the test says. It records the hellos it reads, the attaches it
// answers and the frames the controller sends after an answer. Its goroutines record what they fail on, and the test reports it.
type awaitHolder struct {
	dir  string
	sock string
	lock *os.File
	// hold, when set before the holder listens, withholds the hello of the latest connection until it is closed. An earlier
	// connection's attempt has ended, so its hello is never answered.
	hold        chan struct{}
	releaseOnce sync.Once
	// mu guards the fields below.
	mu       sync.Mutex
	listener *net.UnixListener
	latest   net.Conn
	// cuts is how many attaches the holder reads and then cuts off without answering, before it answers.
	cuts int
	// floor, when above 0, is the start of the output the holder retains: an attach below it is refused with an error frame, as a
	// holder whose spool was trimmed refuses it.
	floor    int64
	refusals int
	hellos   int
	answered []int64
	types    []string
	errs     []error
	// changed closes, and is replaced, on each change that a test may wait for.
	changed chan struct{}
}

// newAwaitHolder returns the holder of awaitSession in stateDir. It takes the session's lock, as a live holder does, and writes a
// wire file that names wire. It serves no socket until the test has it listen. The lock is released when the test ends.
func newAwaitHolder(t *testing.T, stateDir, wire string) *awaitHolder {
	t.Helper()
	dir := v2HolderDir(stateDir, awaitSession)
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	lock, err := holder.Lock(filepath.Join(dir, holder.LockName))
	if err != nil {
		t.Fatalf("take the session lock: %v", err)
	}
	sock, err := holder.SocketPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &awaitHolder{dir: dir, sock: sock, lock: lock, changed: make(chan struct{})}
	t.Cleanup(func() {
		if closeErr := h.closeListener(); closeErr != nil {
			t.Errorf("stop the holder's listener: %v", closeErr)
		}
		if releaseErr := h.release(); releaseErr != nil {
			t.Errorf("release the session lock: %v", releaseErr)
		}
	})
	if err = os.WriteFile(filepath.Join(dir, holder.WireName), []byte(wire), 0o600); err != nil {
		t.Fatalf("write the wire file: %v", err)
	}
	return h
}

// listen serves the holder's socket from now on. A socket file that an earlier listener left is removed first, as a holder removes
// one.
func (h *awaitHolder) listen(t *testing.T) {
	t.Helper()
	if err := os.Remove(h.sock); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remove the stale socket %s: %v", h.sock, err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen on %s: %v", h.sock, err)
	}
	h.mu.Lock()
	h.listener = listener
	h.mu.Unlock()
	go h.accept(listener)
}

// refuse leaves a socket file that no listener serves, as a holder that has stopped listening leaves, so that a dial of it is
// refused.
func (h *awaitHolder) refuse(t *testing.T) {
	t.Helper()
	exectest.StaleSocket(t, h.sock)
}

// writeSpool spools awaitFirst and awaitRest as the holder's stdout, so that a follow of an ended holder reads them.
func (h *awaitHolder) writeSpool(t *testing.T) {
	t.Helper()
	spool, err := holder.NewSpool(h.dir, holder.SpoolConfig{})
	if err != nil {
		t.Fatalf("open the spool: %v", err)
	}
	if err = spool.Append([]byte(awaitFirst + awaitRest)); err != nil {
		t.Fatalf("spool the stdout: %v", err)
	}
	spool.Seal()
	if err = spool.Close(); err != nil {
		t.Fatalf("close the spool: %v", err)
	}
}

// writeExit writes the exit record of a child that exited, as the holder writes it once the child ends.
func (h *awaitHolder) writeExit(t *testing.T) {
	t.Helper()
	exit := holder.Exit{Reason: holder.ReasonExited, StdoutEnd: awaitEnd}
	if err := holder.WriteExit(filepath.Join(h.dir, holder.ExitName), exit); err != nil {
		t.Fatalf("write the exit record: %v", err)
	}
}

// accept answers each connection that listener takes, until listener closes.
func (h *awaitHolder) accept(listener *net.UnixListener) {
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				h.fail(err)
			}
			return
		}
		h.mu.Lock()
		h.latest = conn
		h.mu.Unlock()
		go h.handle(conn)
	}
}

// handle answers one connection as a holder does: its hello, and then the attach, which it answers with the attached frame, the
// stdout from the attach's offset and the exit record of a child that has ended.
func (h *awaitHolder) handle(conn net.Conn) {
	done := make(chan struct{})
	frames := framesOf(conn, done)
	defer func() {
		close(done)
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			h.fail(closeErr)
		}
	}()
	hello, ok := <-frames
	if !ok || hello.Type != holder.TypeHello {
		return
	}
	h.change(func() { h.hellos++ })
	if h.hold != nil && !h.waitRelease(conn, frames) {
		return
	}
	reply := holder.Frame{Type: holder.TypeHello, Version: holder.WireVersion, Session: awaitSession}
	if err := holder.WriteFrame(conn, reply); err != nil {
		h.fail(err)
		return
	}
	attach, ok := <-frames
	if !ok {
		return
	}
	h.change(func() { h.types = append(h.types, attach.Type) })
	if attach.Type != holder.TypeAttach {
		h.fail(fmt.Errorf("controller sent %q after its hello, want %q", attach.Type, holder.TypeAttach))
		return
	}
	if h.takeCut() {
		return
	}
	if attach.ReplayFrom < h.floor {
		h.change(func() { h.refusals++ })
		refusal := fmt.Sprintf(
			"holder: attach at offset %d: retained output is [%d, %d)",
			attach.ReplayFrom,
			h.floor,
			awaitEnd,
		)
		if err := holder.WriteFrame(conn, holder.Frame{Type: holder.TypeError, Message: refusal}); err != nil {
			h.fail(err)
		}
		return
	}
	h.change(func() { h.answered = append(h.answered, attach.ReplayFrom) })
	h.answer(conn, frames, attach.ReplayFrom)
}

// framesOf reads the frames that conn sends in a goroutine, and passes each one on the returned channel, which closes when the
// connection ends. The reader stops once done closes, so a holder that stops reading leaves no goroutine behind.
func framesOf(conn net.Conn, done <-chan struct{}) <-chan holder.Frame {
	frames := make(chan holder.Frame)
	go func() {
		defer close(frames)
		reader := holder.NewFrameReader(conn)
		for {
			frame, err := reader.Read()
			if err != nil {
				return
			}
			select {
			case frames <- frame:
			case <-done:
				return
			}
		}
	}()
	return frames
}

// waitRelease waits until the hold is released, and reports whether conn is the connection to answer, which only the latest one
// is. It reports false as well when the controller closes conn first.
func (h *awaitHolder) waitRelease(conn net.Conn, frames <-chan holder.Frame) bool {
	select {
	case <-h.hold:
	case <-frames:
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.latest == conn
}

// takeCut reports whether the attach just read is one the holder cuts off, which it does while cuts remain.
func (h *awaitHolder) takeCut() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cuts == 0 {
		return false
	}
	h.cuts--
	return true
}

// answer sends the attached frame, the stdout from offset from and the exit record of a child that ended. Then the holder releases
// its lock and stops listening, and the frames the controller sends after that are recorded until it closes the connection.
func (h *awaitHolder) answer(conn net.Conn, frames <-chan holder.Frame, from int64) {
	sends := []holder.Frame{
		{Type: holder.TypeAttached, Consumed: from, ReplayFrom: from, End: awaitEnd},
		{Type: holder.TypeOut, Offset: from, Data: []byte(awaitRest)},
		{Type: holder.TypeExit, Exit: &holder.Exit{Reason: holder.ReasonExited, StdoutEnd: awaitEnd}},
	}
	for _, frame := range sends {
		if err := holder.WriteFrame(conn, frame); err != nil {
			h.fail(err)
			return
		}
	}
	if err := h.closeListener(); err != nil {
		h.fail(err)
	}
	if err := h.release(); err != nil {
		h.fail(err)
	}
	for frame := range frames {
		h.change(func() { h.types = append(h.types, frame.Type) })
	}
}

// closeListener stops the holder serving its socket, as a holder does once it has ended: its listener closes, and the socket goes
// with it.
func (h *awaitHolder) closeListener() error {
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

// release releases the session lock, once, as a holder's process does when it ends.
func (h *awaitHolder) release() error {
	var err error
	h.releaseOnce.Do(func() {
		if closeErr := h.lock.Close(); closeErr != nil {
			err = fmt.Errorf("close the lock: %w", closeErr)
		}
	})
	return err
}

// change runs fn under mu, and then wakes each waiter that awaits a change.
func (h *awaitHolder) change(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
	close(h.changed)
	h.changed = make(chan struct{})
}

// fail records err, which one of the holder's goroutines met, for the test to report.
func (h *awaitHolder) fail(err error) {
	h.change(func() { h.errs = append(h.errs, err) })
}

// check fails the test for each error the holder met, so that a test reports what its fake holder got wrong.
func (h *awaitHolder) check(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, err := range h.errs {
		t.Errorf("holder: %v", err)
	}
}

// awaitHellos blocks until the holder has read n hellos, and reports true. It reports false when stop closes first.
func (h *awaitHolder) awaitHellos(n int, stop <-chan struct{}) bool {
	for {
		h.mu.Lock()
		if h.hellos >= n {
			h.mu.Unlock()
			return true
		}
		changed := h.changed
		h.mu.Unlock()
		select {
		case <-changed:
		case <-stop:
			return false
		}
	}
}

// refusalCount returns how many attaches the holder has refused.
func (h *awaitHolder) refusalCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refusals
}

// helloCount returns how many hellos the holder has read.
func (h *awaitHolder) helloCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hellos
}

// answeredAt returns the offsets of the attaches the holder answered, in order.
func (h *awaitHolder) answeredAt() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.answered)
}

// sawType reports whether the controller sent the holder a frame of type typ after its attach.
func (h *awaitHolder) sawType(typ string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.types, typ)
}

// checkAwaited fails the test unless the follow of kind settled ok with the holder's exit record, after it attached the holder once,
// at its offset, and pushed the holder's stdout from there. The holder must not have been sent a stop.
func checkAwaited(t *testing.T, h *awaitHolder, res *fleetv1.Result, pushes *followPushes, kind awaitFollow) {
	t.Helper()
	if got := h.answeredAt(); !slices.Equal(got, []int64{kind.from()}) {
		t.Fatalf("holder answered attaches at %v, want one at %d", got, kind.from())
	}
	if h.sawType(holder.TypeStop) {
		t.Fatal("the follow sent its holder a stop")
	}
	h.check(t)
	checkStreamed(t, res, pushes, kind, true)
}

// checkStreamed fails the test unless res is ok, with its exit record written when exited is set, and unless the follow of kind
// pushed the await tests' stdout from awaitFrom. A gate's follow pushes none.
func checkStreamed(t *testing.T, res *fleetv1.Result, pushes *followPushes, kind awaitFollow, exited bool) {
	t.Helper()
	answer := res.GetFollow()
	if !res.GetOk() || answer.GetWritten() != exited {
		t.Fatalf("follow = %v, want ok with an exit record written = %t", res, exited)
	}
	if exited && answer.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_EXITED {
		t.Fatalf("exit reason = %v, want the child exited", answer.GetExit().GetExitReason())
	}
	if kind.gate {
		if n := pushes.count(); n != 0 {
			t.Fatalf("gate follow pushed %d times, want none", n)
		}
		return
	}
	wantStream(t, pushes.all(), awaitFrom, awaitRest)
}

// TestFollowAwaitsLateHolder follows a holder whose hello is withheld past several attempts. Each attempt gives up when its bound
// passes on the agent's clock, and the next attempt waits AttachTimeout on that clock. Once the hello is released, the follow attaches
// at its offset and pushes the holder's stdout from there. It settles ok, with no UNATTACHABLE and no stop sent.
func TestFollowAwaitsLateHolder(t *testing.T) {
	for _, kind := range awaitFollows() {
		t.Run(kind.name, func(t *testing.T) {
			local, stateDir := nodeLocal(t)
			agent, clock := awaitAgent(t, local, stateDir)
			h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
			h.hold = make(chan struct{})
			h.listen(t)
			pushes := &followPushes{}
			run := startFollow(t, agent, kind.work(stateDir), pushes)
			for attempt := 1; attempt <= awaitWithheld; attempt++ {
				run.awaitHellos(t, h, attempt)
				run.awaitTimers(t, clock, awaitAttemptTimers*(attempt-1)+1)
				clock.Advance(holder.AttachTimeout)
				run.awaitTimers(t, clock, awaitAttemptTimers*attempt)
				clock.Advance(holder.AttachTimeout)
			}
			run.awaitHellos(t, h, awaitWithheld+1)
			close(h.hold)
			checkAwaited(t, h, run.await(), pushes, kind)
		})
	}
}

// TestFollowAwaitsStartingHolder follows a holder that holds its lock before its socket serves. The dial finds no socket, and the
// follow waits AttachTimeout on the agent's clock. Once the socket serves, the next attempt attaches the holder.
func TestFollowAwaitsStartingHolder(t *testing.T) {
	for _, kind := range awaitFollows() {
		t.Run(kind.name, func(t *testing.T) {
			local, stateDir := nodeLocal(t)
			agent, clock := awaitAgent(t, local, stateDir)
			h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
			pushes := &followPushes{}
			run := startFollow(t, agent, kind.work(stateDir), pushes)
			run.awaitTimers(t, clock, awaitAttemptTimers)
			h.listen(t)
			clock.Advance(holder.AttachTimeout)
			checkAwaited(t, h, run.await(), pushes, kind)
		})
	}
}

// TestFollowRetriesFailedAttach follows a holder whose attach fails while it holds its lock. A refused dial and a connection cut
// mid-attach are each retried after the wait on the agent's clock, and the follow attaches once the holder answers. A holder of another
// wire version settles UNATTACHABLE without being dialed, and arms no timer.
func TestFollowRetriesFailedAttach(t *testing.T) {
	for _, kind := range awaitFollows() {
		t.Run(kind.name, func(t *testing.T) {
			t.Run("refused", func(t *testing.T) { awaitRefused(t, kind) })
			t.Run("cut", func(t *testing.T) { awaitCut(t, kind) })
			t.Run("other wire", func(t *testing.T) { awaitOtherWire(t, kind) })
		})
	}
}

// awaitRefused is the refused-dial case of TestFollowRetriesFailedAttach: the socket refuses the first attempt, and serves the next.
func awaitRefused(t *testing.T, kind awaitFollow) {
	t.Helper()
	local, stateDir := nodeLocal(t)
	agent, clock := awaitAgent(t, local, stateDir)
	h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
	h.refuse(t)
	pushes := &followPushes{}
	run := startFollow(t, agent, kind.work(stateDir), pushes)
	run.awaitTimers(t, clock, awaitAttemptTimers)
	h.listen(t)
	clock.Advance(holder.AttachTimeout)
	checkAwaited(t, h, run.await(), pushes, kind)
}

// awaitCut is the cut case of TestFollowRetriesFailedAttach: the holder cuts off the first attach after it reads it, and answers the
// next.
func awaitCut(t *testing.T, kind awaitFollow) {
	t.Helper()
	local, stateDir := nodeLocal(t)
	agent, clock := awaitAgent(t, local, stateDir)
	h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
	h.cuts = 1
	h.listen(t)
	pushes := &followPushes{}
	run := startFollow(t, agent, kind.work(stateDir), pushes)
	run.awaitTimers(t, clock, awaitAttemptTimers)
	clock.Advance(holder.AttachTimeout)
	checkAwaited(t, h, run.await(), pushes, kind)
}

// awaitOtherWire is the other-wire case of TestFollowRetriesFailedAttach: the holder's wire file names version 1, so the follow settles
// UNATTACHABLE without dialing it.
func awaitOtherWire(t *testing.T, kind awaitFollow) {
	t.Helper()
	local, stateDir := nodeLocal(t)
	agent, clock := awaitAgent(t, local, stateDir)
	h := newAwaitHolder(t, stateDir, "1")
	h.listen(t)
	pushes := &followPushes{}
	res := startFollow(t, agent, kind.work(stateDir), pushes).await()
	wantCode(t, res, fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE)
	if !strings.Contains(res.GetDetail(), "speaks wire version 1") {
		t.Fatalf("detail = %q, want the holder's wire version named", res.GetDetail())
	}
	if n := h.helloCount(); n != 0 {
		t.Fatalf("the follow dialed a holder of another wire %d times, want none", n)
	}
	if n := clock.armedCount(); n != 0 {
		t.Fatalf("the follow armed %d timers for a holder of another wire, want none", n)
	}
	if n := pushes.count(); n != 0 {
		t.Fatalf("follow of a holder of another wire pushed %d times, want none", n)
	}
	h.check(t)
}

// TestFollowEndsWhenLockFrees follows a holder that cannot be attached and holds its lock. The lock's process ends mid-wait, and the
// follow settles as an ended holder's, reading its spool, with no clock moved. A holder whose exit record is written and whose socket
// is gone settles as ended, even while another observer holds its lock.
func TestFollowEndsWhenLockFrees(t *testing.T) {
	for _, kind := range awaitFollows() {
		t.Run(kind.name, func(t *testing.T) {
			t.Run("holder ends", func(t *testing.T) {
				local, stateDir := nodeLocal(t)
				agent, clock := awaitAgent(t, local, stateDir)
				h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
				h.writeSpool(t)
				pushes := &followPushes{}
				run := startFollow(t, agent, kind.work(stateDir), pushes)
				run.awaitTimers(t, clock, awaitAttemptTimers)
				if err := h.release(); err != nil {
					t.Fatalf("end the lock-holding process: %v", err)
				}
				checkStreamed(t, run.await(), pushes, kind, false)
				if n := clock.advances(); n != 0 {
					t.Fatalf("the clock moved %d times, want none: the wait ends on the lock", n)
				}
				h.check(t)
			})
			t.Run("exit without socket", func(t *testing.T) {
				local, stateDir := nodeLocal(t)
				agent, _ := awaitAgent(t, local, stateDir)
				h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
				h.writeSpool(t)
				h.writeExit(t)
				pushes := &followPushes{}
				checkStreamed(t, startFollow(t, agent, kind.work(stateDir), pushes).await(), pushes, kind, true)
				// The other observer lets go once the follow has settled, so the follow's background stop of the scope does not wait on it.
				if err := h.release(); err != nil {
					t.Fatalf("release the other observer's lock: %v", err)
				}
				h.check(t)
			})
		})
	}
}

// TestFollowSettlesRefusedAttach follows a holder that refuses the follow's offset, since its spool was trimmed past it, as a holder
// does for a follow its inbox stored before the trim. The refusal is the holder's answer, so the follow is not attached again and
// reports no attach wait: it settles OUT_OF_RANGE after its one attempt, carrying the holder's message, and arms no wait for a retry.
// The controller, which knows the offset it needs, queues the follow again there.
func TestFollowSettlesRefusedAttach(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, clock := awaitAgent(t, local, stateDir)
	h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
	h.floor = awaitFrom
	h.listen(t)
	pushes := &followPushes{}
	res := startFollow(t, agent, followWork(awaitSession, 0), pushes).await()
	wantCode(t, res, fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE)
	want := fmt.Sprintf("retained output is [%d, %d)", awaitFrom, awaitEnd)
	if !strings.Contains(res.GetDetail(), want) {
		t.Fatalf("detail = %q, want the holder's refusal naming %q", res.GetDetail(), want)
	}
	if n := h.refusalCount(); n != 1 {
		t.Fatalf("the holder refused %d attaches, want one: a refusal is not attached again", n)
	}
	if n := clock.armedCount(); n != 1 {
		t.Fatalf("the follow armed %d timers, want one, its attempt's bound, and no wait for a retry", n)
	}
	if n := pushes.waitCount(); n != 0 {
		t.Fatalf("the follow reported %d attach waits, want none: the holder answered", n)
	}
	if n := pushes.count(); n != 0 {
		t.Fatalf("the refused follow pushed %d times, want none", n)
	}
	h.check(t)
}

func TestEndedFollowTrimmedOffset(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent, _ := awaitAgent(t, local, stateDir)
	h := newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))
	spool, err := holder.NewSpool(h.dir, holder.SpoolConfig{SegmentBytes: awaitFrom})
	if err != nil {
		t.Fatal(err)
	}
	if err = spool.Append([]byte(awaitFirst + awaitRest)); err != nil {
		t.Fatal(err)
	}
	if err = spool.Ack(awaitEnd, awaitFrom); err != nil {
		t.Fatal(err)
	}
	spool.Seal()
	if err = spool.Close(); err != nil {
		t.Fatal(err)
	}
	h.writeExit(t)
	if err = h.release(); err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int64{0, awaitEnd + 1} {
		t.Run(strconv.FormatInt(offset, 10), func(t *testing.T) {
			res := startFollow(t, agent, followWork(awaitSession, offset), &followPushes{}).await()
			wantCode(t, res, fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE)
			if offset == 0 && !strings.Contains(res.GetDetail(), holder.ErrTrimmed.Error()) {
				t.Errorf("missing trim reason: %v", res)
			}
		})
	}
}
