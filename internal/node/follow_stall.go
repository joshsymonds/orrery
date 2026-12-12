package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"sync"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// stallEvery is how often, on the agent's clock, a follow that has attached its holder reads the holder's pulse.
const stallEvery = time.Second

// stallWatch is the stall a follow reports of its holder's run: the stall it has reported and not yet reported as ended, and
// the error a stall report failed with. mu guards both, and is held while a stall report is pushed, so that the reports reach
// the controller in the order the stall changed.
type stallWatch struct {
	mu sync.Mutex
	// reported holds the figures of the stall reported and not yet ended, and is nil when no stall is reported.
	reported *stallFigures
	// err is the error a stall report failed with, which settles the follow with it.
	err error
}

// stallFigures are the figures of a stall: its length in microseconds, and the stall point and the count of runs the point is
// read from.
type stallFigures struct {
	stallUsec int64
	pointUsec int64
	pointRuns int32
}

// figuresOf returns the figures of pulse's current stall. The count of runs is clamped to the int32 the report carries.
func figuresOf(pulse holder.Pulse) stallFigures {
	return stallFigures{
		stallUsec: pulse.StallUsec,
		pointUsec: pulse.StallPointUsec,
		pointRuns: int32(min(max(pulse.StallPointRuns, 0), math.MaxInt32)),
	}
}

// report returns the stall report of figures, which has ended when ended is set.
func (f stallFigures) report(ended bool) *fleetv1.StallReport {
	return &fleetv1.StallReport{StallUsec: f.stallUsec, PointUsec: f.pointUsec, PointRuns: f.pointRuns, Ended: ended}
}

// judged reports whether pulse says anything of a stall: its run has started, and its command has a stall point. A pulse of a
// run that waits for what it needs, or of a command with no stall point, says nothing.
func judged(pulse holder.Pulse) bool {
	return pulse.WaitingFor == "" && pulse.StallPointUsec > 0
}

// observe returns the stall report that pulse calls for, given the stall reported so far, and records it in w. A stall that is
// longer than both its point and the longest earlier stall of its run is reported once, and is not reported again while it
// stands. A reported stall that falls below its reported length has ended, and is then reported once more, as ended. Otherwise
// nothing is reported.
func (w *stallWatch) observe(pulse holder.Pulse) *fleetv1.StallReport {
	if !judged(pulse) {
		return nil
	}
	now := figuresOf(pulse)
	if w.reported == nil {
		if now.stallUsec <= now.pointUsec || now.stallUsec <= pulse.LongestEarlierStallUsec {
			return nil
		}
		w.reported = &now
		return now.report(false)
	}
	if now.stallUsec >= w.reported.stallUsec {
		return nil
	}
	ended := w.reported.report(true)
	w.reported = nil
	return ended
}

// standing returns the report of the reported stall for a follow that has attached its holder again, when pulse shows the stall
// still standing, and the report carries pulse's figures. It returns nil when no stall is reported, when pulse says nothing of a
// stall, and when pulse shows the stall has ended, which observe reports on the next tick.
func (w *stallWatch) standing(pulse holder.Pulse) *fleetv1.StallReport {
	if w.reported == nil || !judged(pulse) {
		return nil
	}
	now := figuresOf(pulse)
	if now.stallUsec < w.reported.stallUsec {
		return nil
	}
	w.reported = &now
	return now.report(false)
}

// reportAttach reports an attach of the follow's holder: the attach wait that ends, when the follow waited, then the reported stall
// again when it still stands (see reportStanding). The first attach starts the stall watch.
func (t *tender) reportAttach(ctx context.Context) error {
	if err := t.reportAttached(ctx); err != nil {
		return err
	}
	if err := t.reportStanding(ctx); err != nil {
		return err
	}
	if !t.watching {
		t.startWatch(ctx)
	}
	return nil
}

// startWatch starts the stall watch of the follow, once the follow has attached its holder. The watch runs until the follow's run
// ends, when endWatch ends it. Only the follow's run calls it.
func (t *tender) startWatch(ctx context.Context) {
	t.watching = true
	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go t.watchStall(watchCtx, done)
	t.stopWatch = func() {
		cancel()
		<-done
	}
}

// endWatch ends the stall watch, if one started, and waits until it has ended.
func (t *tender) endWatch() {
	if t.stopWatch != nil {
		t.stopWatch()
	}
}

// watchStall reads the holder's pulse on each tick of the agent's clock, until ctx ends. A stall report that fails to push ends the
// watch, and settles the follow with the error (see failStall).
func (t *tender) watchStall(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.a.cfg.Clock.After(stallEvery):
		}
		if err := t.stallTick(ctx); err != nil {
			t.failStall(err)
			return
		}
	}
}

// stallTick reads the holder's pulse, and pushes the stall report the pulse calls for, if any. It is the work of each tick.
func (t *tender) stallTick(ctx context.Context) error {
	t.stall.mu.Lock()
	defer t.stall.mu.Unlock()
	pulse, ok := t.readPulse()
	if !ok {
		return nil
	}
	report := t.stall.observe(pulse)
	if report == nil {
		return nil
	}
	return t.reportStall(ctx, report)
}

// reportStanding pushes the report of the stall the follow has reported, when its holder has attached again and the pulse still
// shows the stall standing (see stallWatch.standing).
func (t *tender) reportStanding(ctx context.Context) error {
	t.stall.mu.Lock()
	defer t.stall.mu.Unlock()
	if t.stall.reported == nil {
		return nil
	}
	pulse, ok := t.readPulse()
	if !ok {
		return nil
	}
	report := t.stall.standing(pulse)
	if report == nil {
		return nil
	}
	return t.reportStall(ctx, report)
}

// reportStall pushes report as an Output of the follow, which carries no data: it is a report, not a push of bytes, as the attach
// wait is. The push's answer is not read, since a report neither holds nor restarts the follow.
func (t *tender) reportStall(ctx context.Context, report *fleetv1.StallReport) error {
	if _, err := t.push(ctx, &fleetv1.Output{Follow: t.id, Stall: report}); err != nil {
		return fmt.Errorf("node: report the stall of follow %s: %w", t.id, err)
	}
	return nil
}

// failStall records err, which a stall report failed with, and cancels the follow's run, so that the run settles with it.
func (t *tender) failStall(err error) {
	t.stall.mu.Lock()
	t.stall.err = err
	t.stall.mu.Unlock()
	t.cancel(err)
}

// runErr returns the error a stall report failed with, when one did, and otherwise err.
func (t *tender) runErr(err error) error {
	t.stall.mu.Lock()
	defer t.stall.mu.Unlock()
	if t.stall.err != nil {
		return t.stall.err
	}
	return err
}

// readPulse returns the pulse of the holder's run, as the holder's live file holds it. ok is false when the file is missing, cannot
// be read or parsed, or holds no pulse: such a file says nothing of a stall.
func (t *tender) readPulse() (holder.Pulse, bool) {
	data, err := readFileUnder(t.dir, holder.LiveFileName)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			t.a.cfg.Logger.Warn("node: read the pulse of a follow", "follow", t.id, "err", err)
		}
		return holder.Pulse{}, false
	}
	live, err := holder.ParseLive(data)
	if err != nil {
		t.a.cfg.Logger.Warn("node: parse the pulse of a follow", "follow", t.id, "err", err)
		return holder.Pulse{}, false
	}
	if live.Pulse == nil {
		return holder.Pulse{}, false
	}
	return *live.Pulse, true
}
