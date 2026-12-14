package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// liveRunInterval is how often the watch of a registered gate reads its run-info file while the gate reports no
// machine.
const liveRunInterval = 30 * time.Second

// LiveRun is what the engine knows of a run that is live on its host now: Grant is the grant the run holds, Host is the
// host it runs on, and Dir is the directory it runs in. Machine is the machine it reported, empty until it reports one.
// Newest is the newest line it has printed, and KeyLines are the lines of its output that name what it is doing.
// AttachWait is the attach wait of the gate's holder as the gate's process reports it, zero when it reports none.
// Pulse is the pulse the run's live file holds, nil when the file holds none.
type LiveRun struct {
	Grant      string
	Host       string
	Dir        string
	Machine    string
	Newest     string
	KeyLines   []string
	AttachWait hostexec.AttachWait
	Pulse      *hostexec.Pulse
}

// liveRunEntry is a gate registered in a LiveRuns: its LiveRun, the hostexec.Host it runs on, and stop, which closes
// when the gate is unregistered and ends its watch. attach is the attach wait of the gate's process, nil until the
// gate has a process (see LiveRuns.attachTo). stallDone is closed when the stall watch of the gate's process ends, nil
// until the process is a hostexec.StallWatcher. logger is the logger the registration was made with, which logs the
// reads Live makes of the run's live file.
type liveRunEntry struct {
	LiveRun
	exec      hostexec.Host
	attach    hostexec.AttachWaiter
	stop      chan struct{}
	stallDone chan struct{}
	logger    *slog.Logger
}

// LiveRuns keeps the runs that are live on the engine's hosts, so that the exceptional-run watch can read each one's
// newest output as it runs. It passes the machine a run reports to the report function it was made with. Each gate is
// registered by its grant while it runs (see register), and its watch reports the machine its run-info file names. The
// stall reports of a gate's process go to reportStall, once set (see ReportStalls).
type LiveRuns struct {
	report      func(grant, machine string)
	reportStall func(grant string, stall grants.StallReport) error

	mu       sync.Mutex
	runs     map[string]*liveRunEntry
	handoffs map[string]int
}

// NewLiveRuns returns a LiveRuns that calls report with the grant and the machine of each run that reports its machine.
func NewLiveRuns(report func(grant, machine string)) *LiveRuns {
	return &LiveRuns{report: report, runs: map[string]*liveRunEntry{}}
}

// ReportStalls sets the function each gate's stall report is passed to, with the grant of the gate and the report it
// makes. A LiveRuns with no function passes nothing.
func (l *LiveRuns) ReportStalls(report func(grant string, stall grants.StallReport) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reportStall = report
}

// Live returns the live run that holds grant, and whether one does. It reads the run's newest output, its key lines and
// its pulse as they stand when the call is made, from the live file in the run's holder directory, and the attach wait
// its gate's process reports, once the gate has one. A grant no gate registered is not live. A live file that is missing,
// or that fails to read or parse, is logged unless it is missing, and the run is live with no output.
func (l *LiveRuns) Live(ctx context.Context, grant string) (LiveRun, bool) {
	if l == nil {
		return LiveRun{}, false
	}
	l.mu.Lock()
	entry, ok := l.runs[grant]
	var run LiveRun
	var exec hostexec.Host
	var attach hostexec.AttachWaiter
	var logger *slog.Logger
	if ok {
		run = entry.LiveRun
		exec = entry.exec
		attach = entry.attach
		logger = entry.logger
	}
	l.mu.Unlock()
	if !ok {
		return LiveRun{}, false
	}
	if exec == nil { // Managed entries publish checked destination data directly.
		return run, true
	}
	if attach != nil {
		run.AttachWait, _ = attach.AttachWait()
	}
	readCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	live, err := hostexec.ReadLive(readCtx, exec, run.Dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logger.WarnContext(ctx, "live run output not read", "dir", run.Dir, "err", err)
		}
		return run, true
	}
	run.Newest = liveNewest(live.Stdout, live.Stderr)
	run.KeyLines = live.KeyLines
	run.Pulse = live.Pulse
	return run, true
}

// liveNewest returns the newest output of a run: its stdout tail, then its stderr tail, each headed by a line that names
// its stream. A tail that is empty is left out with its header.
func liveNewest(stdout, stderr string) string {
	var sections []string
	if stdout != "" {
		sections = append(sections, "stdout:\n"+stdout)
	}
	if stderr != "" {
		sections = append(sections, "stderr:\n"+stderr)
	}
	return strings.Join(sections, "\n")
}

// watchLive registers the gate of grant, which runs on host, named hostName, in its holder directory dir, with run.Live
// (see LiveRuns.register), and returns the func that unregisters it. A gate with no Live registers nothing.
func (run gateRun) watchLive(ctx context.Context, grant, hostName string, host hostexec.Host, dir string) func() {
	entry := liveRunEntry{LiveRun: LiveRun{Grant: grant, Host: hostName, Dir: dir}, exec: host}
	return run.Live.register(ctx, entry, run.After, run.Ledger.log())
}

// watchAttach records held, the process the gate of grant runs under once it has one, as the registered gate's attach
// source, so that Live reads the attach wait held reports (see hostexec.AttachWaiter). A process that reports no attach
// wait records nothing, and so does a grant no gate registered under.
func (run gateRun) watchAttach(grant string, held hostexec.Held) {
	run.Live.attachTo(grant, held)
}

// attachTo records held as the attach source of the gate registered under grant, when held is a hostexec.AttachWaiter,
// and starts the stall watch of held when held is a hostexec.StallWatcher (see watchStall). A nil LiveRuns, a held
// process that reports neither, and a grant no gate is registered under record and start nothing.
func (l *LiveRuns) attachTo(grant string, held hostexec.Held) {
	if l == nil {
		return
	}
	waiter, waits := held.(hostexec.AttachWaiter)
	watcher, stalls := held.(hostexec.StallWatcher)
	if !waits && !stalls {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, registered := l.runs[grant]
	if !registered {
		return
	}
	if waits {
		entry.attach = waiter
	}
	if stalls {
		_, changed := watcher.Stall()
		done := make(chan struct{})
		entry.stallDone = done
		go l.watchStall(entry, watcher, changed, done)
	}
}

// watchStall passes the stall report of watcher, the process of the gate registered as entry, to the function set by
// ReportStalls each time the report changes, until the gate is unregistered, and closes done when it ends. changed is
// the change channel of the report as attachTo read it, so that a change made after that read is not missed. A report
// is passed once the gate's process has stalled: a stalled report as it stands, and the first report after a stall that
// is not stalled as Ended. Reports before any stall are not passed, and nothing is passed once the gate is unregistered.
func (l *LiveRuns) watchStall(
	entry *liveRunEntry,
	watcher hostexec.StallWatcher,
	changed <-chan struct{},
	done chan<- struct{},
) {
	defer close(done)
	stalled := false
	for {
		select {
		case <-entry.stop:
			return
		case <-changed:
		}
		select {
		case <-entry.stop:
			return
		default:
		}
		var stall hostexec.Stall
		stall, changed = watcher.Stall()
		if !stall.Stalled && !stalled {
			continue
		}
		report := grants.StallReport{
			Stall:     stall.Stall,
			Point:     stall.Point,
			PointRuns: stall.PointRuns,
			Ended:     !stall.Stalled,
		}
		stalled = stall.Stalled
		l.mu.Lock()
		passStall := l.reportStall
		l.mu.Unlock()
		if passStall == nil {
			continue
		}
		if err := passStall(entry.Grant, report); err != nil {
			entry.logger.Warn("stall report not passed", "grant", entry.Grant, "err", err)
		}
	}
}

// register registers run while its gate runs and starts its watch, and the returned func unregisters it and ends the
// watch. While the registered gate reports no machine, the watch reads the run-info file in its holder directory each
// liveRunInterval of after, and the first machine the file names is recorded on the registration and reported once,
// after which the watch ends. A failed read or parse other than a missing file is logged to logger. A nil LiveRuns
// registers nothing, and the returned func does nothing.
func (l *LiveRuns) register(
	ctx context.Context,
	run liveRunEntry,
	after func(time.Duration) <-chan time.Time,
	logger *slog.Logger,
) func() {
	if l == nil {
		return func() {}
	}
	if after == nil {
		after = time.After
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	entry := &run
	entry.stop = make(chan struct{})
	entry.logger = logger
	l.mu.Lock()
	l.runs[run.Grant] = entry
	l.mu.Unlock()
	go l.watch(ctx, entry, after, logger)
	return func() { l.unregister(entry) }
}

// unregister removes run from the registrations and ends its watch. A run that is no longer registered under its grant
// is left as it is, so each registration is unregistered once.
func (l *LiveRuns) unregister(run *liveRunEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs[run.Grant] == run {
		delete(l.runs, run.Grant)
		close(run.stop)
	}
}

// watch reads run's run-info file each tick of after until the file names a machine or run is unregistered. The machine
// found is recorded and reported once, and a machine found after run was unregistered is not reported.
func (l *LiveRuns) watch(
	ctx context.Context,
	run *liveRunEntry,
	after func(time.Duration) <-chan time.Time,
	logger *slog.Logger,
) {
	for {
		select {
		case <-run.stop:
			return
		case <-after(liveRunInterval):
		}
		machine := liveRunMachine(ctx, run, logger)
		if machine == "" {
			continue
		}
		if l.recordMachine(run, machine) {
			l.report(run.Grant, machine)
		}
		return
	}
}

// recordMachine records machine on run's registration, and reports whether run is still registered under its grant.
func (l *LiveRuns) recordMachine(run *liveRunEntry, machine string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs[run.Grant] != run {
		return false
	}
	run.Machine = machine
	return true
}

// liveRunMachine returns the machine the run-info file in run's holder directory names, or "" when the file is not
// there yet or names none. A read or parse that fails is logged, and reads as naming none: the next tick reads it
// again.
func liveRunMachine(ctx context.Context, run *liveRunEntry, logger *slog.Logger) string {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
	defer cancel()
	data, err := run.exec.ReadFile(readCtx, filepath.Join(run.Dir, gateRunInfoName))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logger.WarnContext(ctx, "live run info not read", "dir", run.Dir, "err", err)
		}
		return ""
	}
	info, err := runinfo.Parse(data)
	if err != nil {
		logger.WarnContext(ctx, "live run info not parsed", "dir", run.Dir, "err", err)
		return ""
	}
	return info.Machine
}

func (l *LiveRuns) handoff(grant string) func() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handoffs == nil {
		l.handoffs = map[string]int{}
	}
	l.handoffs[grant]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.handoffs[grant]--
		if l.handoffs[grant] == 0 {
			delete(l.handoffs, grant)
		}
	}
}
func (l *LiveRuns) handed(grant string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.handoffs[grant] > 0
}
