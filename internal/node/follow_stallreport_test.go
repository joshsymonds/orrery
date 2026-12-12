package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

const (
	// stallPoint is the stall point of the stall tests' run, and stallRuns is the count of runs the point is read from.
	stallPoint = 10 * time.Second
	stallRuns  = 3
	// stallReportBuffer is how many stall reports a test's follow may push before the test takes the next one.
	stallReportBuffer = 16
)

// usec returns d in microseconds, as a pulse counts it.
func usec(d time.Duration) int64 {
	return int64(d / time.Microsecond)
}

// testPulse returns the pulse of a run that has stalled for stall, after an earlier stall of longest, with the stall point and
// the runs of the stall tests.
func testPulse(stall, longest time.Duration) holder.Pulse {
	return holder.Pulse{
		StallUsec:               usec(stall),
		LongestEarlierStallUsec: usec(longest),
		StallPointUsec:          usec(stallPoint),
		StallPointRuns:          stallRuns,
	}
}

// wantStall returns the stall report of the stall tests' run for a stall of stall, which has ended when ended is set.
func wantStall(stall time.Duration, ended bool) *fleetv1.StallReport {
	return &fleetv1.StallReport{StallUsec: usec(stall), PointUsec: usec(stallPoint), PointRuns: stallRuns, Ended: ended}
}

// stallClock is the clock of the stall tests: a followClock that counts the timers of stallEvery apart from the attach's bounds.
// A watch arms one timer of stallEvery for each tick, so the count of those timers is how far the watch has got.
type stallClock struct {
	*followClock
	// mu guards watches and changed. changed closes, and is replaced, whenever a watch timer is armed.
	mu      sync.Mutex
	watches int
	changed chan struct{}
}

// newStallClock returns a stallClock at the Unix epoch, with no timer armed.
func newStallClock() *stallClock {
	return &stallClock{followClock: newFollowClock(), changed: make(chan struct{})}
}

// After arms a timer on the embedded clock, and counts it when it is a watch's timer of stallEvery.
func (c *stallClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	fire := c.followClock.After(d)
	if d == stallEvery {
		c.watches++
		close(c.changed)
		c.changed = make(chan struct{})
	}
	return fire
}

// awaitWatches blocks until the watch of the follow has armed n timers of stallEvery. It fails the test if the follow settles first.
func (c *stallClock) awaitWatches(t *testing.T, run *followRun, n int) {
	t.Helper()
	for {
		c.mu.Lock()
		if c.watches >= n {
			c.mu.Unlock()
			return
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-changed:
		case <-run.settled:
			t.Fatalf("the follow settled before its watch armed timer %d: %v", n, run.await())
		}
	}
}

// stallHolder is the holder of the stall tests. It is an awaitHolder, which holds its session's lock, but it serves its socket its
// own way: each attach is answered with an attached frame at the attach's offset, and the connection stays open, so the follow stays
// attached until the test ends the holder with end.
type stallHolder struct {
	*awaitHolder
}

// newStallHolder returns the holder of awaitSession in stateDir. It holds the session's lock and names this wire version, and it
// serves its socket from now on.
func newStallHolder(t *testing.T, stateDir string) *stallHolder {
	t.Helper()
	h := &stallHolder{newAwaitHolder(t, stateDir, strconv.Itoa(holder.WireVersion))}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen on %s: %v", h.sock, err)
	}
	h.mu.Lock()
	h.listener = listener
	h.mu.Unlock()
	go h.serve(listener)
	return h
}

// serve answers each connection that listener takes, until listener closes.
func (h *stallHolder) serve(listener *net.UnixListener) {
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				h.fail(err)
			}
			return
		}
		go h.serveConn(conn)
	}
}

// serveConn answers one connection: its hello, and then its attach, which it answers with an attached frame at the attach's offset.
// The connection is then read until the follow closes it, and each frame the follow sends after the attach is recorded.
func (h *stallHolder) serveConn(conn net.Conn) {
	done := make(chan struct{})
	defer func() {
		close(done)
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			h.fail(err)
		}
	}()
	frames := framesOf(conn, done)
	hello, ok := <-frames
	if !ok || hello.Type != holder.TypeHello {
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
	if attach.Type != holder.TypeAttach {
		h.fail(fmt.Errorf("controller sent %q after its hello, want %q", attach.Type, holder.TypeAttach))
		return
	}
	h.change(func() {
		h.answered = append(h.answered, attach.ReplayFrom)
		h.latest = conn
	})
	attached := holder.Frame{
		Type:       holder.TypeAttached,
		Consumed:   attach.ReplayFrom,
		ReplayFrom: attach.ReplayFrom,
		End:        attach.ReplayFrom,
	}
	if err := holder.WriteFrame(conn, attached); err != nil {
		h.fail(err)
		return
	}
	for frame := range frames {
		h.change(func() { h.types = append(h.types, frame.Type) })
	}
}

// sendOut sends an out frame of data at offset on the latest connection, as the holder sends its child's stdout.
func (h *stallHolder) sendOut(t *testing.T, offset int64, data string) {
	t.Helper()
	h.mu.Lock()
	conn := h.latest
	h.mu.Unlock()
	out := holder.Frame{Type: holder.TypeOut, Offset: offset, Data: []byte(data)}
	if err := holder.WriteFrame(conn, out); err != nil {
		t.Fatalf("send stdout to the follow: %v", err)
	}
}

// end ends the holder as its child's exit does: the exit record goes to the follow on the latest connection, the holder stops
// serving its socket, and it releases its lock, so that the follow settles.
func (h *stallHolder) end(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	conn := h.latest
	h.mu.Unlock()
	exit := holder.Frame{Type: holder.TypeExit, Exit: &holder.Exit{Reason: holder.ReasonExited, StdoutEnd: awaitEnd}}
	if err := holder.WriteFrame(conn, exit); err != nil {
		t.Fatalf("write the exit record: %v", err)
	}
	if err := h.closeListener(); err != nil {
		t.Fatalf("stop the holder's listener: %v", err)
	}
	if err := h.release(); err != nil {
		t.Fatalf("release the session lock: %v", err)
	}
}

// stallFollow is a session's follow of a holder the test serves, on the clock the test ticks.
type stallFollow struct {
	clock  *stallClock
	holder *stallHolder
	pushes *followPushes
	run    *followRun
	// ticks is how many ticks the test has moved the clock by.
	ticks  int
	stalls chan *fleetv1.StallReport
}

// startStallFollow starts a session's follow of a holder the test serves, from offset 0, and waits until its stall watch has started,
// which is once the follow has attached the holder.
func startStallFollow(t *testing.T) *stallFollow {
	t.Helper()
	local, stateDir := nodeLocal(t)
	clock := newStallClock()
	agent, err := NewAgent(AgentConfig{Holders: local, StateDir: stateDir, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	f := &stallFollow{
		clock:  clock,
		holder: newStallHolder(t, stateDir),
		stalls: make(chan *fleetv1.StallReport, stallReportBuffer),
	}
	f.pushes = &followPushes{reply: f.reply}
	f.run = startFollow(t, agent, followWork(awaitSession, 0), f.pushes)
	clock.awaitWatches(t, f.run, 1)
	return f
}

// reply answers the follow's pushes. A stall report is passed on to the test, and each stdout push is answered with need at
// awaitFrom, which re-attaches the follow at that offset.
func (f *stallFollow) reply(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
	if report := out.GetStall(); report != nil {
		f.stalls <- report
		return &fleetv1.ReportResponse{}
	}
	return &fleetv1.ReportResponse{Need: awaitFrom}
}

// setLive writes data as the holder's live file, which the next tick reads.
func (f *stallFollow) setLive(t *testing.T, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.holder.dir, holder.LiveFileName), data, 0o600); err != nil {
		t.Fatalf("write the live file: %v", err)
	}
}

// setPulse writes pulse as the holder's pulse in its live file, which the next tick reads.
func (f *stallFollow) setPulse(t *testing.T, pulse holder.Pulse) {
	t.Helper()
	data, err := json.Marshal(holder.LiveOutput{Pulse: &pulse})
	if err != nil {
		t.Fatalf("encode the pulse: %v", err)
	}
	f.setLive(t, data)
}

// tick moves the clock by d, which fires the watch's timer, and returns once the watch has read the holder's pulse, pushed the
// stall report it calls for, and armed its next timer.
func (f *stallFollow) tick(t *testing.T, d time.Duration) {
	t.Helper()
	f.ticks++
	f.clock.Advance(d)
	f.clock.awaitWatches(t, f.run, f.ticks+1)
}

// stallsPushed returns the stall reports the follow has pushed, in order.
func (f *stallFollow) stallsPushed() []*fleetv1.StallReport {
	outs := f.pushes.all()
	reports := make([]*fleetv1.StallReport, 0, len(outs))
	for _, out := range outs {
		if out.GetStall() != nil {
			reports = append(reports, out.GetStall())
		}
	}
	return reports
}

// wantStalls fails the test unless the follow has pushed exactly the stall reports want, in order.
func (f *stallFollow) wantStalls(t *testing.T, want ...*fleetv1.StallReport) {
	t.Helper()
	got := f.stallsPushed()
	if len(got) != len(want) {
		t.Fatalf("the follow pushed %d stall reports, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("stall report %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// nextStall returns the next stall report the follow pushes. It fails the test if the follow settles first.
func (f *stallFollow) nextStall(t *testing.T) *fleetv1.StallReport {
	t.Helper()
	select {
	case report := <-f.stalls:
		return report
	case <-f.run.settled:
		t.Fatalf("the follow settled before it pushed a stall report: %v", f.run.await())
	}
	return nil
}

// finish ends the holder, which ends the follow, and fails the test unless the follow settled ok and the holder met no error.
func (f *stallFollow) finish(t *testing.T) {
	t.Helper()
	f.holder.end(t)
	if res := f.run.await(); !res.GetOk() {
		t.Fatalf("follow = %v, want ok", res)
	}
	f.holder.check(t)
}

// TestStallReportFollowCrossingPointReportsOnce follows a run whose stall crosses its point. The stall is reported once, and not
// again while it stands. Progress that ends it is reported once, as ended, and the stall that ended is the one reported.
func TestStallReportFollowCrossingPointReportsOnce(t *testing.T) {
	f := startStallFollow(t)
	f.setPulse(t, testPulse(time.Second, 0))
	f.tick(t, stallEvery)
	f.wantStalls(t)
	f.setPulse(t, testPulse(11*time.Second, 0))
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(11*time.Second, false))
	f.setPulse(t, testPulse(12*time.Second, 0))
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(11*time.Second, false))
	f.setPulse(t, testPulse(0, 12*time.Second))
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(11*time.Second, false), wantStall(11*time.Second, true))
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(11*time.Second, false), wantStall(11*time.Second, true))
	f.finish(t)
}

// TestStallReportFollowShorterThanEarlierStallReportsNothing follows a run whose current stall is past its point, but shorter than
// the run's longest earlier stall. Nothing is reported until the current stall is longer than that earlier stall.
func TestStallReportFollowShorterThanEarlierStallReportsNothing(t *testing.T) {
	f := startStallFollow(t)
	f.setPulse(t, testPulse(15*time.Second, 20*time.Second))
	f.tick(t, stallEvery)
	f.setPulse(t, testPulse(19*time.Second, 20*time.Second))
	f.tick(t, stallEvery)
	f.wantStalls(t)
	f.setPulse(t, testPulse(25*time.Second, 20*time.Second))
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(25*time.Second, false))
	f.finish(t)
}

// TestStallReportFollowStandingShortOfPointReportsNothing follows a run whose stall stands short of its point, with no newer sample
// of its pulse. The clock moves an hour on each tick, but the stall is counted to the newest sample, so it never grows and nothing is
// reported over the ticks.
func TestStallReportFollowStandingShortOfPointReportsNothing(t *testing.T) {
	f := startStallFollow(t)
	pulse := testPulse(4*time.Second, 0)
	pulse.SampledAt = time.Unix(0, 0).UTC()
	f.setPulse(t, pulse)
	for range 20 {
		f.tick(t, time.Hour)
	}
	f.wantStalls(t)
	f.finish(t)
}

// TestStallReportFollowWaitingOrNoPointReportsNothing follows runs whose pulse says nothing of a stall: no live file yet, a file that
// does not parse, a pulse of a run that still waits for its command to start, and a pulse of a command with no stall point. Each stands
// long past any point, and none is reported.
func TestStallReportFollowWaitingOrNoPointReportsNothing(t *testing.T) {
	f := startStallFollow(t)
	f.tick(t, stallEvery)
	f.setLive(t, []byte("{"))
	f.tick(t, stallEvery)
	waiting := testPulse(30*time.Second, 0)
	waiting.WaitingFor = "its command to start"
	f.setPulse(t, waiting)
	f.tick(t, stallEvery)
	noPoint := testPulse(30*time.Second, 0)
	noPoint.StallPointUsec = 0
	noPoint.StallPointRuns = 0
	f.setPulse(t, noPoint)
	f.tick(t, stallEvery)
	f.wantStalls(t)
	f.finish(t)
}

// TestStallReportFollowReattachReportsStanding follows a run whose stall is reported. The follow is then attached again, at the
// offset its stdout needs, while the stall still stands. The stall is reported again once, with the pulse's figures, and not again
// on the next tick.
func TestStallReportFollowReattachReportsStanding(t *testing.T) {
	f := startStallFollow(t)
	f.setPulse(t, testPulse(11*time.Second, 0))
	f.tick(t, stallEvery)
	if got := f.nextStall(t); !proto.Equal(got, wantStall(11*time.Second, false)) {
		t.Fatalf("stall report = %v, want the stall reported", got)
	}
	f.setPulse(t, testPulse(12*time.Second, 0))
	f.holder.sendOut(t, awaitFrom, awaitRest)
	if got := f.nextStall(t); !proto.Equal(got, wantStall(12*time.Second, false)) {
		t.Fatalf("stall report after the re-attach = %v, want the standing stall reported again", got)
	}
	if got := f.holder.answeredAt(); !slices.Equal(got, []int64{0, awaitFrom}) {
		t.Fatalf("holder answered attaches at %v, want at 0 and then at %d", got, awaitFrom)
	}
	f.tick(t, stallEvery)
	f.wantStalls(t, wantStall(11*time.Second, false), wantStall(12*time.Second, false))
	f.finish(t)
}
