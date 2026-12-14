package grants

import (
	"fmt"
	"time"
)

// StallReport is a stall report a granted run's gate makes about its run. Stall is how long the run has stalled, Point the
// stall point its command is read to have, and PointRuns how many runs that point is read from. Ended reports that the
// run has moved on from its stall.
type StallReport struct {
	Stall     time.Duration
	Point     time.Duration
	PointRuns int
	Ended     bool
}

// ReportStall records a stall report for the granted run grant, at the time of the call. A report that is not Ended marks
// the run stalled. It wakes the warden once for the run, with WakeForStall, for each new stall in ruled fleet mode. Otherwise the stall
// must outlast every prior stall. A run that already bears the stall mark wakes nothing. Ended lifts only the stall mark
// and wakes nothing. A grant that is not a granted run gives ErrNotRunning, and a broker that is closed gives ErrClosed.
func (b *Broker) ReportStall(grant string, report StallReport) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	run := b.holderLocked(grant)
	if run == nil {
		return fmt.Errorf("grant %s: %w", grant, ErrNotRunning)
	}
	watch := &run.watch
	if report.Ended {
		watch.stalled = false
		return nil
	}
	fresh := !watch.stalled
	outlasts := !watch.stalledBefore || report.Stall > watch.longestStall
	watch.stalled, watch.stalledBefore = true, true
	watch.stall = report.Stall
	watch.longestStall = max(watch.longestStall, report.Stall)
	// A new stall must reach the process judge even during fleet recovery.
	if !fresh || (!b.Ruled() && !outlasts) {
		return nil
	}
	b.wakeExceptionalLocked(grantRun{id: grant, run: run}, b.now(), WokenRun{
		For: WakeForStall, Stall: report.Stall, StallPoint: report.Point, StallPointRuns: report.PointRuns,
	})
	return nil
}
