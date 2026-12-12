package grants

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// normalHistory is how many past runs a run's normal run time is read from. A run whose history has fewer runs than this
// has its normal run time from its limit instead: half of it.
const normalHistory = 5

// RunMark is the mark the exceptional-run watch puts on a granted run that has passed one of its points: MarkFailure
// once it passes the failure point, and MarkDisaster once it passes the disaster point. A BoardRun carries its mark.
type RunMark string

// The marks a run takes. MarkFailure is a run past its failure point, and MarkDisaster a run past its disaster point.
const (
	MarkFailure  RunMark = "failure"
	MarkDisaster RunMark = "disaster"
)

// ErrNotRunning reports that the grant a RunStop or a LookAgain names is not a granted run, so there is nothing to stop
// or to look at again.
var ErrNotRunning = errors.New("run not running")

// ExceptionalPoints returns the two points of a run whose normal time is normal, as offsets from the time the run
// began. failure is the longer of 2×normal and normal+4m. disaster is the earlier of 6×normal and normal+25m, and it is
// never before failure.
func ExceptionalPoints(normal time.Duration) (failure, disaster time.Duration) {
	failure = max(failureMultiple*normal, normal+failureSpan)
	disaster = max(failure, min(disasterMultiple*normal, normal+disasterSpan))
	return failure, disaster
}

// The points of a run are multiples of its normal run time, each at least a fixed span after it. normalLimitDivisor is
// what a run's limit is divided by for its normal run time when its history is too short.
const (
	failureMultiple    = 2
	failureSpan        = 4 * time.Minute
	disasterMultiple   = 6
	disasterSpan       = 25 * time.Minute
	normalLimitDivisor = 2
)

// NormalQuery is what Config.Normal is asked for: the normal run time of a run of Kind for Project, running Argv in
// Workspace on Machine. Machine is the machine the run reported it runs on, or else the host its request names.
type NormalQuery struct {
	Project   string
	Kind      Kind
	Argv      []string
	Workspace string
	Machine   string
}

// RunStop is the ruling that stops the granted run Grant. Host says where the run goes next: an empty Host reruns it on
// its own host, and a host name moves the rerun there. End ends the run with no rerun. Reason says why the run is
// stopped. The Acquire call that holds the grant receives the ruling as Event.Ruled.
type RunStop struct {
	Grant  string
	Host   string
	Reason string
	End    bool
}

// watchedRun is the exceptional-run watch of a granted run. Machine is the machine the run reported it runs on, empty
// until it reports one. Normal is the normal run time its points are read from, runs how many past runs that normal is
// read from, and halfLimit whether it is half the run's limit instead. Failure and disaster are its points as offsets
// from its grant, zero when it has none. Mark is the mark the watch has put on it, and lookAt is when the look LookAgain
// asked for falls due, zero when none is asked. stalled is whether the run bears the stall mark, stall the stall last
// reported for it, stalledBefore whether any stall has been reported for it, and longestStall the longest of those. A
// granted run starts with the zero watchedRun.
type watchedRun struct {
	machine       string
	normal        time.Duration
	runs          int
	halfLimit     bool
	failure       time.Duration
	disaster      time.Duration
	mark          RunMark
	lookAt        time.Time
	stalled       bool
	stall         time.Duration
	stalledBefore bool
	longestStall  time.Duration
}

// setNormal sets the normal run time the run is judged by, and the points that normal gives. A history of normalHistory
// runs or more gives its median, and a shorter one gives half the run's limit. A run with no normal run time has no
// points.
func (w *watchedRun) setNormal(median time.Duration, runs int, limit time.Duration) {
	w.runs = runs
	w.halfLimit = runs < normalHistory
	w.normal = median
	if w.halfLimit {
		w.normal = limit / normalLimitDivisor
	}
	w.failure, w.disaster = 0, 0
	if w.normal > 0 {
		w.failure, w.disaster = ExceptionalPoints(w.normal)
	}
}

// machineOfLocked returns the machine run is judged on: the machine it reported, or else the host its request names,
// which is this broker's own host when the request names none.
func (b *Broker) machineOfLocked(run *waiter) string {
	if run.watch.machine != "" {
		return run.watch.machine
	}
	return b.hostOr(run.req.Host)
}

// readNormalLocked starts the read of the normal run time of run, which is granted, for the machine it is on now. The
// read runs outside the broker's lock, and ends in finishNormal.
func (b *Broker) readNormalLocked(ctx context.Context, run *waiter) {
	grant := run.grant
	query := NormalQuery{
		Project: run.req.Project, Kind: run.req.Kind, Argv: run.req.Command, Workspace: run.req.Workspace,
		Machine: b.machineOfLocked(run),
	}
	b.commands.Go(func() {
		median, runs, err := b.normal(ctx, query)
		b.finishNormal(ctx, run, grant, query.Machine, median, runs, err)
	})
}

// finishNormal applies the read of run's normal run time, which started for grant on machine, and judges the granted runs
// afresh. A read that ends once the run has left grant, or after the run reported another machine, is dropped, since a
// later read of the run is on its way.
func (b *Broker) finishNormal(
	ctx context.Context, run *waiter, grant *Grant, machine string, median time.Duration, runs int, err error,
) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || run.grant != grant || b.holderLocked(grant.ID) != run || b.machineOfLocked(run) != machine {
		return
	}
	if err != nil {
		b.logger.WarnContext(ctx, "normal run time unread; run has no exceptional points", "grant", grant.ID,
			"project", run.req.Project, "kind", run.req.Kind, "machine", machine, "err", err)
		run.watch.setNormal(0, 0, 0)
	} else {
		run.watch.setNormal(median, runs, run.req.Limit)
	}
	b.judgeExceptionalLocked(b.now())
}

// exceptionalWhy is the Why line of a wake for run, granted as grant, at now, for the run woken: the labels of the run, how
// long it has run, its stall when the wake is for a stall, its normal run time on machine, and its mark.
func exceptionalWhy(grant string, run *waiter, machine string, now time.Time, woken WokenRun) string {
	labels := []string{"grant " + grant}
	for _, label := range []struct{ name, value string }{
		{"ref", run.req.Ref}, {"kind", string(run.req.Kind)}, {"epic", run.req.Epic}, {"task", run.req.Task},
	} {
		if label.value != "" {
			labels = append(labels, label.name+" "+label.value)
		}
	}
	parts := []string{
		fmt.Sprintf("exceptional run: %s, running %v", strings.Join(labels, ", "), now.Sub(run.grantedAt)),
	}
	if woken.For == WakeForStall {
		parts = append(parts, fmt.Sprintf(
			"stalled %v, past its stall point %v, the longest stall of its newest %d passing runs",
			woken.Stall, woken.StallPoint, woken.StallPointRuns))
	}
	return strings.Join(append(parts, normalWhy(&run.watch, machine), markWhy(&run.watch)), "; ")
}

// normalWhy names the normal run time of watch on machine, with the runs it is read from, or that it is half the run's
// limit.
func normalWhy(watch *watchedRun, machine string) string {
	switch {
	case watch.normal == 0:
		return "no normal run time, so no point"
	case watch.halfLimit:
		return fmt.Sprintf("normal %v, half its limit, on %s", watch.normal, machine)
	default:
		return fmt.Sprintf("normal %v from %d runs on %s", watch.normal, watch.runs, machine)
	}
}

// markWhy names the mark of watch, with the point it passed.
func markWhy(watch *watchedRun) string {
	switch watch.mark {
	case MarkFailure:
		return fmt.Sprintf("marked failure, past its failure point at %v", watch.failure)
	case MarkDisaster:
		return fmt.Sprintf("marked disaster, past its disaster point at %v", watch.disaster)
	default:
		return "not marked"
	}
}
