package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/runinfo"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

// GateHolderIDEnv carries the validated attempt identity to orrery holder for its hello only.
// The launch session still owns the directory and scope, even across a rerun.
const GateHolderIDEnv = "ORRERY_GATE_HOLDER_ID"

// gateHoldersName is the subdirectory of a gate's state directory that holds the holder directories, as the gate's Host
// lays them out.
const gateHoldersName = "holders"

// gateRunInfoName is the file in a gate's holder directory that the gate's run writes its machine information to, which
// the gate's environment names in runinfo.Env.
const gateRunInfoName = runinfo.FileName

// gateStateDirName is the directory under os.TempDir that holds a gate's holders when its run names no state directory.
const gateStateDirName = "orrery-gates"

// gateTailDefault is the number of newest bytes a gate keeps of each of its stdout and stderr when its run names no tail.
const gateTailDefault = 8 << 10

// errGateNoCommand reports a gate that names no command to run.
var errGateNoCommand = errors.New("enginehost: gate names no command")

// gateRun describes one gate: the command, where it runs, how long it may run, and the complete environment it runs in.
// Host is the Host the gate runs on: its holder is launched, reattached and cleared there, and its holder directory is
// named there. Name is the session the gate's holder serves, and a fresh session when empty. StateDir is the state
// directory the holder directory lives under, and a directory under os.TempDir when empty. Scope, when set, is the
// systemd-run scope the holder runs in. Started, when set, is called once the grant holds, with the grant's id and the
// holder directory, before the gate launches; its error releases the grant and launches nothing. Tail is the number of
// newest bytes the gate keeps of each of its stdout and stderr, and zero keeps gateTailDefault. Ledger is where the
// gate's end is entered when it ends on its own, as the process run Run completes, and each attempt a ruling stops is
// entered too (see gateCourse.rule). The zero gateLedger enters nothing. Run is the identity the caller knows of the
// gate's process run: its epic, task, step, gate, round, revision and output. Base is the commit a step gate's checks diff from, which becomes ORRERY_GATE_BASE in the gate's
// environment; empty adds none. Gate is the name of the gate the run is, which the project file of Dir may declare a
// test report for (see gateDeclared); empty for a run with no name, which declares none. Move is what a ruling that moves
// the gate to another host calls, with the host's name: it readies the gate's place there and returns it (see gateMoved).
// A nil Move ends a gate that a ruling moves as not run.
type gateRun struct {
	releaseFence func(context.Context) (string, error)

	placement placementReader
	signals   *gateSignals
	work      managedWork
	Argv      []string
	Dir       string
	Limit     time.Duration
	Environ   []string
	Base      string
	Host      hostexec.Host
	Name      string
	StateDir  string
	Scope     string
	Started   func(ctx context.Context, grantID, dir string) error
	Tail      int
	Ledger    gateLedger
	Run       store.ProcessRun
	Gate      string
	Move      func(ctx context.Context, host string) (gateMoved, error)
	// Live, when set, is the LiveRuns the gate is registered in while it runs, and After is the timer its watch waits its
	// ticks on, time.After when nil (see LiveRuns.register). Production's nil Live registers nothing.
	Live  *LiveRuns
	After func(d time.Duration) <-chan time.Time
	// Lost, when set, judges a gate that ends with store.EnvironmentExit on a machine it was sent to: a gone machine's gate is
	// queued again as a first run, and is not judged (see gateCourse.requeueLost). A nil Lost judges every end as it is.
	Lost *MachineLoss
	// launched is a test seam: when set, it runs once Launch has attached the gate's holder, just before the gate is
	// watched, so a test acts on the watched gate. Production leaves it nil.
	launched func()
	// limitSignal is a test seam: when set, it is the FIFO whose opening for writing reaches the gate's limit, in place
	// of Limit passing on the clock, and the gate's holder watches it. Production leaves it empty.
	limitSignal string
	// reviewed, when set, is the reviewed proof selector this gate's managed attempt checkpoints before it starts. Reviewed
	// work runs only on the managed transport, and is refused on any other path (see runGrantedGate). Production sets it at
	// composition, where origin's proof store reopens the selector; nil is ordinary work.
	reviewed *ReviewedSelector
}

// gateResult is how a gate ended: its exit status, whether Limit killed it, how many of its processes its scope's memory
// cap killed, what the gate cost its scope, the last bytes it printed on stdout and on stderr, the key lines of its whole
// output, the members of the grant the attempt that produced it held, and the gate's holder directory. The holder
// directory keeps the gate's exit record until its caller clears it. A cap's kills are also the last line of Stderr, as
// the holder records them. A gate whose holder an older orrery ran has no key lines. Cost is nil unless the gate ended on
// its own and its exit record measured it, so a gate that did not end on its own reads as not measured. A stopped
// attempt's result carries the cost its record measured, whatever way the child ended (see gateStoppedResult). gpu is the
// GPU use the holder sampled, nil when it sampled none, and it is set with Cost. started is when
// the gate started running under its grant, and zero when that is not known, which reads as unmeasured run time. Run is
// the id of the process run the gate's end entered, and zero when none was: the gate did not end on its own, or its write
// failed. hostLoadStart is the engine host's load read just before the gate launched, nil when it was not read. report
// is the test report the gate's declaration names, and the zero Declaration when the gate declares none. Reason says why a
// ruling ended the gate, as "stopped by a ruling: <the ruling's reason>", and is empty for any other end. queued and granted
// are when the grant the gate ran under was queued and when it was granted, as the grant gives them, zero when not known. A
// re-adopted gate has no queued time, and its granted time is the start its grant was stored with (see readoptStarted).
// placed is the place the gate's grant held, which the gate ran on (see placedGateRun), and zero when the grant had none.
// StdoutBytes and StderrBytes are the total bytes the gate wrote to each stream, of which Stdout and Stderr are the newest,
// and zero when the holder reported none.
// grant is the id of the grant the gate ran under, empty when none. longestStallUsec and heldUsec are the longest stall
// and the time held that the exit record measured, nil when it measured none or the gate did not end on its own.
// stopChoice, stopReason and outputKept are what the ledger enters a stopped attempt with: the choice of the ruling that
// stopped it, the reason the ruling gave, and whether its holder left an exit record, so its output was kept. outputKept
// is also what a gate a ruling ended reads (see gateStoppedResult and gateRuledEndResult).
type gateResult struct {
	committedResult string
	fleetFiles      map[string][]byte // non-nil: only the matching committed return may supply files
	fleetOutcome    fleetv1.FleetOutcome
	execution       *fleetv1.FleetReadings
	// Only a ruled step round can continue after model triage.
	course *gateCourse
	// The process ledger and command client keep the actual exit. A check or
	// capture must not publish the legacy automatic-rerun signal for it.
	capacityHandoff  string
	Exit             int
	TimedOut         bool
	MemoryKills      int
	Cost             *store.GateCost
	gpu              *gateGPU
	Stdout           string
	StdoutBytes      int64
	Stderr           string
	StderrBytes      int64
	KeyLines         []string
	Members          []grants.Member
	Holder           string
	Run              int64
	Reason           string
	started          time.Time
	queued           time.Time
	granted          time.Time
	hostLoadStart    *float64
	report           testreport.Declaration
	placed           grants.Candidate
	grant            string
	longestStallUsec *int64
	heldUsec         *int64
	stopChoice       string
	stopReason       string
	outputKept       bool
}

// gateMoved is the place a gate's Move readies on another host: Name is that host's name, Host its hostexec.Host, Dir the
// readied worktree on it, and Remove removes that worktree once the gate ends.
type gateMoved struct {
	Name   string
	Host   hostexec.Host
	Dir    string
	Remove func(context.Context) error
}

// GateCostLedger is the ledger of process runs that orreryd enters each gate's end in, with the tests a gate's declared
// report names, and the store of the grants the gates hold, which a re-adopted gate's run time is measured from. The
// stores the engine's gates run under satisfy it.
type GateCostLedger interface {
	RecordProcessRun(ctx context.Context, run store.ProcessRun) (int64, error)
	RecordProcessRunTests(ctx context.Context, run int64, tests []store.ProcessRunTest) error
	GrantGranted(ctx context.Context, id string) (time.Time, error)
}

// gateLedger is where a gate's end is entered: ledger, which takes the process run of a gate that ends on its own, load,
// which reads a host's one-minute load as a percent of its CPUs, and logger, which a failed write or read is logged to.
// now is the clock a run's start and end are read from, and time.Now when nil. The zero gateLedger enters nothing, and a
// nil logger discards. A nil load records no host load.
type gateLedger struct {
	ledger GateCostLedger
	load   func(ctx context.Context, host string) (node.Load, error)
	logger *slog.Logger
	now    func() time.Time
}

// clock returns the time now, read from the ledger's clock when it has one.
func (l gateLedger) clock() time.Time {
	if l.now == nil {
		return time.Now()
	}
	return l.now()
}

// log returns the logger a failed write or read is logged to, which discards when the ledger has none.
func (l gateLedger) log() *slog.Logger {
	if l.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return l.logger
}

// gateRunUsec returns the wall-clock run time from started to ended in microseconds, or zero when started is not known.
func gateRunUsec(started, ended time.Time) int64 {
	if started.IsZero() {
		return 0
	}
	return ended.Sub(started).Microseconds()
}

// record enters the gate that ran as run under req, and ended with result, in the ledger, when the gate ended on its own.
// The entry is run.Run completed with what the gate knows: its kind, which is a release step when its argv is one, and
// otherwise req's kind; req's project, its epic when run.Run names none, its host and its argv; the gate's directory as
// its workspace; the start under its grant and the end, which the ledger's clock gives, with the run time between them;
// the exit; the queued and granted times of the grant; whether the gate was killed at its limit or its scope's memory cap
// killed any of its processes; the cost, nil when the record measured none; the GPU fields, which come from the GPU use
// the record measured (see gpuOfRun); and the engine host's load at the start and at the end. The machine is the one
// the run reported in its run-info file, and the engine host when it reported none, and the run-info file may also
// replace the cost and the GPU use and set the work the run did (see reportedMachine). The entry also keeps the grant
// the gate ran under and the longest stall its exit record measured, and the held time it measured, which the run-info
// file's held time replaces when the file replaces the cost (see reportedMachine). A stopped attempt (a result with a
// stopChoice) is also entered with its choice and its reason, its key lines and its newest output, and it is NoOutput
// when its holder kept none. A failed write is logged and changes nothing about the gate's outcome. It returns the id of
// the run entered, or zero when none was.
func (l gateLedger) record(ctx context.Context, run gateRun, req grants.Request, result gateResult) int64 {
	if l.ledger == nil {
		return 0
	}
	ctx = context.WithoutCancel(ctx)
	ended := l.clock()
	entry := run.Run
	entry.Kind = string(req.Kind)
	if run.work.release != nil || (req.Fleet == nil && releaseStepArgv(req.Command)) {
		entry.Kind = store.ProcessRunReleaseStep
	}
	entry.Repository = req.Project
	if result.committedResult != "" {
		entry.CommittedResult = result.committedResult
		entry.Repository = req.Repository
	}
	if entry.Epic == "" {
		entry.Epic = req.Epic
	}
	entry.Host = req.Host
	entry.Argv = req.Command
	entry.Workspace = run.Dir
	entry.Started = result.started
	entry.Ended = ended
	entry.RunUsec = gateRunUsec(result.started, ended)
	entry.QueuedAt = result.queued
	entry.GrantedAt = result.granted
	exit := result.Exit
	entry.Exit = &exit
	killed := result.TimedOut || result.MemoryKills > 0
	entry.Killed = &killed
	l.destination(ctx, &entry, run, req, result)
	if err := run.signals.finish(ctx, entry.Execution, attemptOutcome(result), entry.Ended); err != nil {
		l.log().ErrorContext(ctx, "record execution feedback", "err", err)
	}
	if result.stopChoice != "" {
		entry.StopChoice = result.stopChoice
		entry.StopReason = result.stopReason
		entry.NoOutput = !result.outputKept
		entry.KeyLines = result.KeyLines
		entry.Stdout = result.Stdout
		entry.Stderr = result.Stderr
	}
	id, err := l.ledger.RecordProcessRun(ctx, entry)
	if err != nil {
		l.log().WarnContext(ctx, "gate run not recorded", "project", req.Project, "kind", entry.Kind, "err", err)
		return 0
	}
	return id
}

// reportedMachine sets entry's machine from the run-info file the gate's run wrote in its holder directory dir on host.
// The file names the machine, its instance, the machine's loads at the start and at the end, and the machine's CPUs and
// memory. A missing file, or one that names no machine, leaves entry's machine as it is: the engine host the run ran on,
// with no instance and no loads. A file that does not parse is logged and read the same way, and a failed read of it is
// logged too, unless the file is missing. An empty dir names no holder directory, as a gate a ruling ended has once its
// holder directory is cleared, and it leaves entry as it is too.
//
// The file's cost and work are the run's own, and they replace the holder scope's cost: a file that gives both cpu_usec
// and peak_bytes records that cost, and its run_usec as the work the run did (WorkUsec). Its GPU use replaces the
// holder's in the same way, when it gives both gpu_usec and peak_vram_bytes, and records none otherwise. The held time
// goes with the cost: a file that replaces the cost stores its held_usec as the run's held time, and none when it gives
// none, even where the holder's exit record measured one. A file that names a machine other than engineHost, the host
// the run was requested on, and gives no cost leaves the run with no held time, as it leaves the holder scope's cost
// out. A legacy runner stall is independent of that cost; a local tree stall belongs only to that tree.
// The machine's name is the part before its first slash, and the file's GPUs and video memory are the machine's.
func (l gateLedger) reportedMachine(
	ctx context.Context,
	host hostexec.Host,
	dir, engineHost string,
	unplaced bool,
	entry *store.ProcessRun,
) {
	if dir == "" {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	data, err := host.ReadFile(readCtx, filepath.Join(dir, gateRunInfoName))
	// An unplaced command can forward on its own. Its report supersedes the
	// provisional local tree as a whole, even if interrupted mid-write. Never
	// replace the holder's reduction of actual destination pulses this way.
	if unplaced && entry.Execution.GetScope().GetSource() == runinfo.Direct && !errors.Is(err, fs.ErrNotExist) {
		entry.Execution = nil
		clearExecutionCost(entry)
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			l.log().WarnContext(ctx, "gate run info not read", "dir", dir, "err", err)
		}
		return
	}
	info, err := runinfo.Parse(data)
	if err != nil {
		l.log().WarnContext(ctx, "gate run info not parsed", "dir", dir, "err", err)
		return
	}
	if info.Machine != "" {
		entry.Machine = info.Machine
		entry.MachineInstance = info.Instance
		entry.MachineLoadStart = info.LoadStart
		entry.MachineLoadEnd = info.LoadEnd
		entry.MachineCPUs = int(info.CPUs)
		entry.MachineMemBytes = info.MemBytes
		entry.MachineGPUs = int(info.GPUs)
		entry.MachineVRAMBytes = info.VRAMBytes
	}
	switch {
	case entry.Execution != nil:
		// A partial execution never borrows legacy fields from a wrapper.
		return
	case info.Execution != nil:
		applyExecution(entry, info.Execution)
	case info.HasCost:
		entry.Cost = &store.GateCost{CPUUsec: info.CPUUsec, PeakBytes: info.PeakBytes}
		entry.HeldUsec = info.HeldUsec
		entry.WorkUsec = info.RunUsec
		entry.GPU, entry.PeakVRAMBytes = gpuOfRun(infoGPU(info), entry.RunUsec)
	case info.Machine != "" && machineHost(info.Machine) != engineHost:
		entry.Cost = nil
		entry.HeldUsec = nil
		entry.GPU, entry.PeakVRAMBytes = nil, nil
	}
}

func attemptOutcome(result gateResult) fleetv1.FleetOutcome {
	if result.fleetFiles != nil {
		return result.fleetOutcome
	}
	switch {
	case result.stopChoice != "":
		return fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
	case result.TimedOut || result.MemoryKills > 0 || result.Exit != 0:
		return fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
	default:
		return fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	}
}

// gateGPU is the GPU use a gate's run measured: the GPU time its scope's processes used, in microseconds, and the most
// video memory they held at once, in bytes.
type gateGPU struct {
	usec     int64
	peakVRAM int64
}

// infoGPU returns the GPU use the run info reports, or nil when it reports none.
func infoGPU(info runinfo.Info) *gateGPU {
	if !info.HasGPU {
		return nil
	}
	return &gateGPU{usec: info.GPUUsec, peakVRAM: info.PeakVRAMBytes}
}

// gpuOfRun returns the GPU fields of a process run whose wall time is runUsec and whose GPU use is use: GPU, the GPUs
// the run kept busy, which is its GPU time over its wall time, and PeakVRAMBytes, its video memory peak. Both are nil
// when the GPU was not measured, and GPU is nil too when the wall time is not known, as a run's wall time is not when
// its start is not.
func gpuOfRun(use *gateGPU, runUsec int64) (*float64, *int64) {
	if use == nil {
		return nil, nil
	}
	peak := use.peakVRAM
	if runUsec <= 0 {
		return nil, &peak
	}
	busy := float64(use.usec) / float64(runUsec)
	return &busy, &peak
}

// machineHost returns the host part of a machine's name: the name before its first slash, as a box's machine is
// orrery-gate/<cpus>.
func machineHost(machine string) string {
	host, _, _ := strings.Cut(machine, "/")
	return host
}

// hostLoad reads the one-minute load of host through the ledger's load func, as a percent of its CPUs. It returns nil when
// the ledger enters no run or has no load func, and when the read fails: the failed read is logged and changes nothing
// about the gate's outcome.
func (l gateLedger) hostLoad(ctx context.Context, host string) *float64 {
	if l.ledger == nil || l.load == nil {
		return nil
	}
	got, err := l.load(ctx, host)
	if err != nil {
		l.log().WarnContext(ctx, "gate host load not read", "host", host, "err", err)
		return nil
	}
	percent := got.LoadPercent
	return &percent
}

// readoptStarted returns when the grant grantID was granted, which is where a re-adopted gate's run time starts. It
// returns zero when the start cannot be read, which reads as unmeasured run time: the failed read is logged and changes
// nothing about the gate's outcome. It reads nothing when the ledger enters nothing.
func readoptStarted(ctx context.Context, ledger gateLedger, grantID string) time.Time {
	if ledger.ledger == nil {
		return time.Time{}
	}
	granted, err := ledger.ledger.GrantGranted(ctx, grantID)
	if err != nil {
		ledger.log().WarnContext(ctx, "gate grant start not read", "grant", grantID, "err", err)
		return time.Time{}
	}
	return granted
}

// errGateNoPools reports a granted gate with no pool commands to queue it with.
var errGateNoPools = errors.New("enginehost: gate has no pools")

// errGateUngranted reports a granted gate whose grant ended before the gate ran or while it ran.
var errGateUngranted = errors.New("enginehost: gate ended without its grant")

// errGateNoRecord reports a gate whose holder ended without leaving an exit record.
var errGateNoRecord = errors.New("enginehost: gate holder ended without an exit record")

// errGateDetach is the cause a caller cancels a gate's context with to leave the gate running under its holder.
var errGateDetach = errors.New("enginehost: detach from gate")

// errGateLost reports a gate whose outcome cannot be read: its holder left no record that names how the gate ended, its
// holder cannot be attached, or its grant cannot be reclaimed. The gate is ended and it does not run again.
var errGateLost = errors.New("enginehost: gate outcome lost")

// errGateNoMove reports a gate that a ruling moves but whose run names no Move to move it with.
var errGateNoMove = errors.New("enginehost: gate has no move")

// errGateMovedNoHost reports a Move that returns no host for the place it readied.
var errGateMovedNoHost = errors.New("enginehost: move names no host")

// gateOutcome is how a gate's watch ended.
type gateOutcome int

const (
	// gateExited means the gate's holder ended on its own, and its exit record is kept in its directory.
	gateExited gateOutcome = iota
	// gateStopped means a stop ended the gate.
	gateStopped
	// gateUngranted means the grant's Acquire call ended while the gate ran.
	gateUngranted
	// gateCancelled means ctx ended the gate.
	gateCancelled
	// gateDetached means the gate runs on under its holder, which keeps the gate's directory. ctx ended with
	// errGateDetach, or a gate with a Scope had its grant's Acquire end with grants.ErrClosed.
	gateDetached
)

// runGrantedGate runs run.Argv as a gate that holds the members pools grants for req. Each attempt queues req, naming the
// gate's holder directory, and runs the gate once the grant holds its members. The gate runs under a holder in run.Dir on
// run.Host, with the environment gateEnviron(run.Environ) gives. The Limit of an attempt counts from its grant, not from the
// queue. A stop from an owner hold ends the gate's holder, yields no result, and reclaims the stopped grant by its id, then
// the gate runs again. A ruling on the grant (grants.RunStop) is carried out the same way when it reruns the gate here;
// a ruling that names a host moves the gate there (see gateRun.Move), and one that ends the gate ends it as stopped by a
// ruling, with no rerun. The grant ends only after the gate's processes have ended, except when the attempt detaches: ctx
// ends with errGateDetach, or a gate with a Scope has its grant's Acquire end with grants.ErrClosed. The holder then keeps
// running, and the gate's outcome is left to its exit record. It returns an error when pools is nil, when the grant ends
// without the gate ending, when the gate cannot start, or when ctx ends first, and an error matching errGateDetach when the
// attempt detaches. Argv[0] is a path, absolute or relative to run.Dir, or hostexec.Orrery, the orrery binary of the
// host the gate runs on; it is not looked up on PATH. A gate that ends
// on its own is entered in run.Ledger (see gateLedger.record).
func runGrantedGate(ctx context.Context, pools PoolCommands, req grants.Request, run gateRun) (gateResult, error) {
	if err := run.restrictPlacement(ctx, pools, &req); err != nil {
		return gateResult{}, err
	}
	course := newGateCourse(ctx, pools, req, run, "")
	if err := course.prepareSignals(ctx, ""); err != nil {
		return gateResult{}, err
	}
	result, err := runGrantedGateAttempts(ctx, course.pools, course)
	return course.end(ctx, result, err)
}

// gateCourse is where a gate's attempts stand: the request the next attempt queues, the gate run the next attempt runs,
// and the places the gate was moved to, which the gate's end removes. run.Host and run.Dir are the place the gate last
// ran or runs.
type gateCourse struct {
	invocationPin FleetInvocation
	material      FleetMaterial
	declaration   testreport.Declaration
	pools         PoolCommands
	ingress       *FleetIngress
	reservation   *grants.Reservation
	historical    bool
	background    bool
	originOnly    bool
	req           grants.Request
	run           gateRun
	moved         []gateMovedPlace

	// ruledEnd is set once a ruling ended the gate: the run it ended is entered already, as its stopped attempt (see rule).
	ruledEnd bool
}

// gateMovedPlace is a place a gate was moved to, named by its host, with the remove its Move returned for it.
type gateMovedPlace struct {
	host   string
	remove func(context.Context) error
}

// runGrantedGateAttempts is runGrantedGate without the ledger: it runs the attempts, each stop's rerun or move among them,
// until the gate ends. Each attempt takes its host and directory from the course's run as it stands then. Its caller
// enters the gate in the ledger, once, when the gate ends.
func runGrantedGateAttempts(ctx context.Context, pools PoolCommands, course *gateCourse) (gateResult, error) {
	if pools == nil {
		return gateResult{}, errGateNoPools
	}
	if len(course.run.Argv) == 0 {
		return gateResult{}, errGateNoCommand
	}
	for {
		result, stop, err := course.gateAttempt(ctx, pools)
		if stop == nil {
			requeued, endErr := course.afterAttempt(ctx, &result, err)
			if !requeued || endErr != nil {
				return result, endErr
			}
			continue
		}
		if ruled, ended, ruleErr := course.rule(ctx, *stop); ended || ruleErr != nil {
			return ruled, ruleErr
		}
	}
}

func (c *gateCourse) afterAttempt(ctx context.Context, result *gateResult, err error) (bool, error) {
	if err == nil {
		return c.requeueLost(ctx, result)
	}
	if c.reservation == nil || !errors.Is(err, errFleetStart) {
		return false, err
	}
	if retryErr := c.reoffer(ctx, c.reservation.Use.Attempt.GrantID, "failed start", ""); retryErr != nil {
		return false, errors.Join(err, retryErr)
	}
	return true, nil
}

// end takes the gate's end once its attempts have run. A gate that ended on its own is entered in its ledger and its
// report is recorded (see gateLedger.record), as runGrantedGate always did. A gate a ruling ended is not entered again,
// since its stopped attempt was entered when the ruling was carried out (see rule). Then the places the gate was moved to
// are removed, unless a caller left the gate running under its holder (errGateDetach), since the holder still runs in them.
func (c *gateCourse) end(ctx context.Context, result gateResult, err error) (gateResult, error) {
	if err == nil && !c.ruledEnd {
		if c.req.Fleet != nil && c.req.Kind == grants.KindStepGate {
			result.course = c
		}
		result.Run = c.run.Ledger.record(ctx, c.run, c.req, result)
		recordGateReport(ctx, c.run, result)
	}
	if !errors.Is(err, errGateDetach) {
		if err != nil && c.run.signals != nil && !c.managedTransport() {
			outcome := fleetv1.FleetOutcome_FLEET_OUTCOME_LOST
			if ctx.Err() != nil {
				outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED
			}
			err = errors.Join(err, c.run.signals.finish(ctx, result.execution, outcome, c.run.Ledger.clock()))
		}
		c.removeMoved(ctx)
	}
	return result, err
}

// removeMoved removes each place the gate was moved to, with the remove its Move returned for it. A removal that fails is
// logged and changes nothing about the gate's outcome.
func (c *gateCourse) removeMoved(ctx context.Context) {
	removeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
	defer cancel()
	for _, place := range c.moved {
		if err := place.remove(removeCtx); err != nil {
			c.run.Ledger.log().WarnContext(ctx, "gate moved place not removed", "host", place.host, "err", err)
		}
	}
}

const capacityExitHandoff = "runner exit 75; returned to Warden for capacity reconciliation without replay"

// requeueLost queues again the run whose end result is an environment exit on a machine that is gone (see MachineLoss). The
// result is not judged: its holder's directory is cleared, and the course's next attempt is a first run, which the broker
// places afresh. It reports whether the run was queued again, which happens only for such an end.
func (c *gateCourse) requeueLost(ctx context.Context, result *gateResult) (bool, error) {
	if c.managedTransport() || c.historical || c.background || c.run.Lost == nil ||
		!store.EnvironmentExited(result.Exit, result.TimedOut) {
		return false, nil
	}
	if c.run.Lost.incident(ctx, result.placed, result.grant, "capacity exit 75") {
		result.capacityHandoff = capacityExitHandoff
		return false, nil
	}
	if !c.run.Lost.endedGone(ctx, result.placed) {
		return false, nil
	}
	if err := c.run.signals.finish(
		ctx,
		result.execution,
		fleetv1.FleetOutcome_FLEET_OUTCOME_LOST,
		c.run.Ledger.clock(),
	); err != nil {
		return true, err
	}
	if c.req.Fleet != nil {
		if err := c.reoffer(ctx, result.grant, "machine loss", ""); err != nil {
			return false, err
		}
	}
	if err := gateClear(ctx, c.run.Host, result.Holder); err != nil {
		return true, err
	}
	c.req.GrantID = ""
	return true, nil
}

func (c *gateCourse) finishUnruled(ctx context.Context, stop gateStop, lost bool) error {
	if lost || stop.ruling == nil {
		outcome := fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
		if lost {
			outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_LOST
		}
		result := gateResult{placed: stop.grant.Placed}
		if stop.record != nil {
			result = withRecordCost(result, *stop.record)
		}
		if err := c.run.signals.finish(ctx, result.execution, outcome, c.run.Ledger.clock()); err != nil {
			return err
		}
	}
	return nil
}

// rule carries out the ruling a stopped attempt was stopped with. A stop that a gone machine made queues the run again as a
// first run, with no ruling's end, no failure and no entry. Each other stop a ruling made is entered in the ledger first, as
// the attempt that ended on its own is, with the ruling's choice and reason (see enterStopped). A ruling that ends the gate
// makes the gate's result, and ended is true. A ruling that names a host moves the gate there, and a gate that cannot move
// ends as not run. A fleet ruling requests fresh admission; other reruns reclaim the grant. An owner hold's stop is
// not a ruling, so it is not entered, and it reruns the gate.
func (c *gateCourse) rule(ctx context.Context, stop gateStop) (gateResult, bool, error) {
	if c.background {
		return gateResult{}, true, errGateLost
	}
	lost := c.run.Lost != nil && c.run.Lost.takeQueued(stop.grant.ID)
	if err := c.finishUnruled(ctx, stop, lost); err != nil {
		return gateResult{}, true, err
	}
	if lost {
		if c.req.Fleet != nil {
			return gateResult{}, false, c.reoffer(ctx, stop.grant.ID, "machine loss", "")
		}
		c.req.GrantID = ""
		return gateResult{}, false, nil
	}
	ruling := stop.ruling
	switch {
	case ruling != nil && ruling.End:
		id := c.enterStopped(ctx, stop, ExceptionalStop)
		c.ruledEnd = true
		return gateRuledEndResult(stop, id), true, nil
	case ruling != nil && ruling.Host != "":
		c.enterStopped(ctx, stop, ExceptionalMove)
		if c.req.Fleet != nil {
			return gateResult{}, false, c.reoffer(ctx, stop.grant.ID, "move", ruling.Host)
		}
		if err := c.move(ctx, ruling.Host); err != nil {
			return gateResult{}, true, err
		}
		return gateResult{}, false, nil
	case ruling != nil:
		c.enterStopped(ctx, stop, ExceptionalRerun)
	}
	if c.req.Fleet != nil {
		cause := "operator requeue"
		if ruling != nil {
			cause = "rerun"
		}
		return gateResult{}, false, c.reoffer(ctx, stop.grant.ID, cause, "")
	}
	c.req.GrantID = stop.grant.ID
	return gateResult{}, false, nil
}

// enterStopped enters the attempt stop stopped in the ledger, as an attempt that ended on its own is entered (see
// gateLedger.record), with choice as how it ended and the ruling's reason. It is entered from the place the attempt ran, so
// it is entered before a move changes that place. It returns the id of the run entered, or zero when none was.
func (c *gateCourse) enterStopped(ctx context.Context, stop gateStop, choice ExceptionalChoice) int64 {
	return c.run.Ledger.record(ctx, c.run, c.req, gateStoppedResult(stop, choice))
}

// move moves the gate to host, as a ruling names it. Move readies the gate's place on host, and the next attempt queues on
// that host's pools with the request gateGrant builds there for the request's own command, so its pools and needs are
// that host's and it is priced and recorded as the same command. The place's remove
// runs once the gate ends. A gate with no Move, a Move that fails, or a request that cannot be built there, ends as not
// run: the error names host and the cause.
func (c *gateCourse) move(ctx context.Context, host string) error {
	if c.req.RemoteOnly {
		return fmt.Errorf("remote-only Change %s cannot move to an unplaced host", c.req.Epic)
	}
	if c.run.Move == nil {
		return fmt.Errorf("enginehost: gate not run: no move to host %s: %w", host, errGateNoMove)
	}
	moved, err := c.run.Move(ctx, host)
	if err == nil && moved.Host == nil {
		err = errGateMovedNoHost
	}
	if err != nil {
		return fmt.Errorf("enginehost: gate not run: move to host %s: %w", host, err)
	}
	if moved.Remove != nil {
		c.moved = append(c.moved, gateMovedPlace{host: moved.Name, remove: moved.Remove})
	}
	req, err := gateGrant(
		ctx, c.req.Kind, moved.Name, moved.Host, moved.Dir, c.run.Gate, c.req.Command,
		c.req.Needs, stepGetenv(c.run.Environ),
	)
	if err != nil {
		return fmt.Errorf("enginehost: gate not run: move to host %s: %w", host, err)
	}
	// The host-dependent fields come from gateGrant on the named host. The identity the caller set after gateGrant (its
	// epic, ref, task, repository, limit and starting requirement) is kept, and the workspace is the readied place on the
	// host.
	req.Epic, req.Ref = c.req.Epic, c.req.Ref
	req.Task, req.Repository, req.Limit = c.req.Task, c.req.Repository, c.req.Limit
	req.Starting = c.req.Starting
	req.SignalID = c.req.SignalID
	req.Submitted, req.Provenance, req.Prior = c.req.Submitted, c.req.Provenance, c.req.Prior
	req.Workspace = moved.Dir
	c.req = req
	c.run.Host = moved.Host
	c.run.Dir = moved.Dir
	return nil
}

// gateStop is how an attempt's gate was stopped: the grant the stop reclaims, the ruling that stopped it (nil for an owner
// hold's stop), the plan the attempt ran under, and the exit record its holder left when the stop ended it, nil when it left
// none (see gateEndRecorded).
type gateStop struct {
	grant  grants.Grant
	ruling *grants.RunStop
	plan   gatePlan
	record *hostexec.Exit
}

// gateRuledEndResult returns the result of a gate that a ruling ended, whose stopped attempt was entered as run. It was killed
// with no exit status, so it reads as a kill, not as a failing check: Exit is -1 and TimedOut is set. Its Reason is
// "stopped by a ruling: <the ruling's reason>". Its Stdout, Stderr and KeyLines are the output its stopped attempt's exit
// record kept, and outputKept says whether there was a record (see gateStoppedResult). Its holder directory was cleared when
// the stop ended it, so Holder is empty.
func gateRuledEndResult(stop gateStop, run int64) gateResult {
	result := gateResult{
		Exit:          -1,
		TimedOut:      true,
		Reason:        "stopped by a ruling: " + stop.ruling.Reason,
		stopReason:    stop.ruling.Reason,
		outputKept:    stop.record != nil,
		Members:       stop.grant.Members,
		Run:           run,
		grant:         stop.grant.ID,
		started:       stop.plan.started,
		queued:        stop.plan.queued,
		granted:       stop.plan.granted,
		hostLoadStart: stop.plan.hostLoadStart,
		report:        stop.plan.report,
		placed:        stop.grant.Placed,
	}
	if stop.record != nil {
		result = withRecordOutput(result, *stop.record, stop.plan.tail)
	}
	return result
}

// gateStoppedResult returns the result of an attempt a ruling stopped with choice, as the ledger enters it. The attempt is
// entered as an attempt that ended on its own is (see gateExitResult): with its exit record's exit status, its cost, its key
// lines and the newest of its output, what its child wrote after QUIT included. Its choice and the ruling's reason are how
// it ended. A ruling's stop kills its attempt, so it is TimedOut and entered killed, and no pass counts it. When its holder
// left no record, its exit status is -1 and no output is kept, so outputKept is false and the ledger says none was kept.
func gateStoppedResult(stop gateStop, choice ExceptionalChoice) gateResult {
	result := gateResult{
		Exit:          -1,
		TimedOut:      true,
		Members:       stop.grant.Members,
		grant:         stop.grant.ID,
		started:       stop.plan.started,
		queued:        stop.plan.queued,
		granted:       stop.plan.granted,
		hostLoadStart: stop.plan.hostLoadStart,
		report:        stop.plan.report,
		placed:        stop.grant.Placed,
		stopChoice:    string(choice),
		stopReason:    stop.ruling.Reason,
	}
	if stop.record == nil {
		return result
	}
	exit := *stop.record
	result.Exit = exit.Code
	result.MemoryKills = exit.MemoryKills
	result.outputKept = true
	return withRecordCost(withRecordOutput(result, exit, stop.plan.tail), exit)
}

// gatePlan is where an attempt's gate runs: the Host it runs on, its session, the holder directory that serves the
// session, the state directory that holds the holder directory, the absolute path of the program, the directory the
// child runs in, and the number of newest bytes the gate keeps of each of its stdout and stderr. started is when the gate
// launched under its grant, and it is zero until gateHeld launches the gate. queued and granted are the queued and granted
// times of the grant the gate runs under, as the grant gives them (see gateResult). hostLoadStart is the engine host's
// load read just before the launch, and nil when it was not read. report is the test report the gate declares, read
// before the launch (see prepareGateReport).
type gatePlan struct {
	after         func(time.Duration) <-chan time.Time
	logger        *slog.Logger
	host          hostexec.Host
	stateDir      string
	session       string
	dir           string
	program       string
	workdir       string
	tail          int
	started       time.Time
	queued        time.Time
	granted       time.Time
	hostLoadStart *float64
	report        testreport.Declaration
}

// planGate returns where the attempt for run runs. A run that names no session gets a fresh one.
func planGate(run gateRun) (gatePlan, error) {
	stateDir, err := gateStateDir(run.StateDir)
	if err != nil {
		return gatePlan{}, err
	}
	session := run.Name
	if session == "" {
		if session, err = newSessionID(); err != nil {
			return gatePlan{}, err
		}
	}
	dir, err := run.Host.SessionDir(filepath.Join(stateDir, gateHoldersName), session)
	if err != nil {
		return gatePlan{}, fmt.Errorf("enginehost: gate holder: %w", err)
	}
	program, err := gateProgram(run)
	if err != nil {
		return gatePlan{}, err
	}
	tail := run.Tail
	if tail <= 0 {
		tail = gateTailDefault
	}
	return gatePlan{
		host: run.Host, stateDir: stateDir, session: session, dir: dir, program: program, workdir: run.Dir, tail: tail,
		after: run.After, logger: run.Ledger.log(),
	}, nil
}

// gateCall is the Acquire call an attempt queues with. The call runs on its own goroutine, and ended closes once it
// returns. granted receives the grant and stop receives a stop: the ruling the stop was made with, or nil for an owner
// hold's stop. err is read only after ended closes. scoped is set when the gate has a Scope, which makes the broker's
// close of the call a detach rather than an end.
type gateCall struct {
	cancel  context.CancelFunc
	granted chan grants.Grant
	stop    chan *grants.RunStop
	ended   chan struct{}
	scoped  bool
	err     error
}

// startGateCall queues req and returns its call, which is scoped when the gate has a Scope. The call's context is not
// ctx: while the request queues, await ends the call when ctx ends, and once a grant holds, only release ends it. So a
// detach leaves a held grant in place.
func startGateCall(ctx context.Context, pools PoolCommands, req grants.Request, scoped bool) *gateCall {
	// Diagnostic intake has no executable envelope, even for a reclaim.
	if req.Fleet != nil && req.Fleet.Diagnostic != nil {
		req = grants.Request{Kind: req.Kind, Ref: req.Ref, Fleet: req.Fleet}
	}
	acquireCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	call := &gateCall{
		cancel:  cancel,
		granted: make(chan grants.Grant, 1),
		stop:    make(chan *grants.RunStop, 1),
		ended:   make(chan struct{}),
		scoped:  scoped,
	}
	go func() {
		defer close(call.ended)
		call.err = pools.Acquire(acquireCtx, req, gateEvents(call.granted, call.stop))
	}()
	return call
}

// await waits until the call's grant holds, and returns it. The attempt fails when the call ends first, or when ctx ends
// while the request queues; the call is then ended. A scoped call the broker closes while the request queues fails the
// attempt with errGateDetach, since nothing has launched. A call the broker refuses because no machine fits the request
// fails the attempt with the refusal, which names what the request requires; that is no fault of the grant, so it is not
// errGateUngranted, and the gate ends with it rather than rerunning.
func (c *gateCall) await(ctx context.Context) (grants.Grant, error) {
	select {
	case held := <-c.granted:
		return held, nil
	case <-c.ended:
		c.cancel()
		if c.closedDetach() {
			return grants.Grant{}, fmt.Errorf("enginehost: gate left queued by the broker's close: %w", errGateDetach)
		}
		if errors.Is(c.err, grants.ErrNoFit) {
			return grants.Grant{}, fmt.Errorf("enginehost: gate refused its grant: %w", c.err)
		}
		return grants.Grant{}, errors.Join(errGateUngranted, c.err)
	case <-ctx.Done():
		return grants.Grant{}, errors.Join(
			fmt.Errorf("enginehost: gate ended by its context: %w", ctx.Err()),
			c.release(),
		)
	}
}

// release ends the call and waits for it to return. Acquire returns the call's own cancellation once it is ended, which
// is not reported, and a scoped call's close by the broker, which detaches its gate rather than failing it. Any other
// error it returns is.
func (c *gateCall) release() error {
	c.cancel()
	<-c.ended
	if c.err != nil && !errors.Is(c.err, context.Canceled) && !c.closedDetach() {
		return fmt.Errorf("enginehost: end grant: %w", c.err)
	}
	return nil
}

// closedDetach reports whether the call ended because the broker closed, under a gate with a Scope. Such a gate is
// detached, not ended: its holder runs on in its scope, and its directory keeps its record for re-adoption. It reads
// err, so it is called only once ended has closed.
func (c *gateCall) closedDetach() bool {
	return c.scoped && errors.Is(c.err, grants.ErrClosed)
}

// gateAttempt queues req and runs the gate once its grant holds the members. It returns the gate's result, or, when a
// stop ends the grant first, the stop and no result. Unless the attempt detaches, the gate's processes have ended, and
// the grant's Acquire call has returned, before gateAttempt does.
func (c *gateCourse) gateAttempt(ctx context.Context, pools PoolCommands) (gateResult, *gateStop, error) {
	if c.historical {
		return gateResult{}, nil, errGateLost
	}
	req, run := c.req, c.run
	plan, err := planGate(run)
	if err != nil {
		return gateResult{}, nil, err
	}
	req.Holder = plan.dir
	req.Limit = run.Limit
	req.Workspace = run.Dir
	call := startGateCall(ctx, pools, req, run.Scope != "")
	held, err := call.await(ctx)
	if err != nil {
		return gateResult{}, nil, err
	}
	plan.queued, plan.granted = held.QueuedAt, held.GrantedAt
	if err = gateGrantGone(ctx, call); err != nil {
		return gateResult{}, nil, errors.Join(err, call.release())
	}
	// The gate runs on the place its grant holds, which is set on each grant, so a rerun is placed afresh with its grant.
	run, err = c.place(held)
	if err != nil {
		return gateResult{}, nil, errors.Join(err, call.release())
	}
	plan.program, err = gateProgram(run)
	if err != nil {
		return gateResult{}, nil, errors.Join(err, call.release())
	}
	// Reviewed work is refused before it starts anything, on an ordinary launch as on a non-managed course: no start, no
	// launch and no holder is made for it.
	if run.reviewed != nil && !c.managedTransport() {
		return gateResult{}, nil, errors.Join(ErrReviewedAuthority, call.release())
	}
	// A physical proof on the managed transport is refused before it starts or dispatches, unless bind checkpointed the
	// attempt this grant holds. Dispatch below is the only launch there, and it skips gateHeld's fenceGateLaunch.
	if c.managedTransport() {
		if err = c.managedLaunchCheck(ctx, held, plan, run); err != nil {
			return gateResult{}, nil, errors.Join(err, call.release())
		}
	}
	if err = announceGate(ctx, run, held, plan); err != nil {
		return gateResult{}, nil, errors.Join(err, call.release())
	}
	if c.managedTransport() {
		plan.started, plan.report = run.Ledger.clock(), c.declaration
		result, runErr := c.dispatch(ctx, held, plan, call)
		return result, nil, errors.Join(runErr, call.release())
	}
	defer run.watchLive(ctx, held.ID, req.Host, plan.host, plan.dir)()
	plan.report = prepareGateReport(ctx, run)
	plan.hostLoadStart = run.Ledger.hostLoad(ctx, req.Host)
	result, stop, err := gateHeld(ctx, call, held, plan, run, c.reservation)
	if err != nil && !errors.Is(err, errGateDetach) {
		run.Lost.incident(ctx, held.Placed, held.ID, "capacity link or holder failure")
	}
	return result, stop, err
}

// managedLaunchCheck runs the checks a physical proof on the managed transport passes before it starts or dispatches: its
// exchange is authenticated, the checkpoint of the attempt holds, and the proof is bound to the grant's reservation.
func (c *gateCourse) managedLaunchCheck(ctx context.Context, held grants.Grant, plan gatePlan, run gateRun) error {
	if err := unauthenticatedExchange(run); err != nil {
		return err
	}
	if err := c.checkpointManaged(ctx, held, plan, run); err != nil {
		return err
	}
	return proofUnbound(run, held.Fleet)
}

// announceGate tells the run's observers that the gate has started on its held grant: the Started hook, then the signal
// stream, each of which may refuse the start.
func announceGate(ctx context.Context, run gateRun, held grants.Grant, plan gatePlan) error {
	if run.Started != nil {
		if err := run.Started(ctx, held.ID, plan.dir); err != nil {
			return fmt.Errorf("enginehost: start gate: %w", err)
		}
	}
	if run.signals != nil {
		return run.signals.begin(ctx, held, run.Ledger.clock())
	}
	return nil
}

// placedGateRun returns run as it runs on the place its grant held, placed. A place with a runner runs run's argv behind
// the argv of that runner's route, which the request carries as routes, and its environment sets the route's machine
// variable to the place's address when the route names one. A place with no runner is the requesting host, and a grant with
// no place is not placed: run runs as it is. A place whose runner no route names is an error, since the grant and the
// request disagree. The run's Argv is the gate's own argv in run, so the process run keeps it unprefixed.
func placedGateRun(run gateRun, routes []grants.Route, placed grants.Candidate) (gateRun, error) {
	if placed.Runner == "" {
		return run, nil
	}
	i := slices.IndexFunc(routes, func(route grants.Route) bool { return route.Runner == placed.Runner })
	if i < 0 {
		return gateRun{}, fmt.Errorf(
			"enginehost: gate placed on runner %s, which no route of its request names",
			placed.Runner,
		)
	}
	route := routes[i]
	run.Argv = slices.Concat(route.Argv, run.Argv)
	if route.MachineEnv != "" {
		run.Environ = withEnv(run.Environ, route.MachineEnv, placed.Address)
	}
	return run, nil
}

// withEnv returns environ with name set to value: every entry for name is dropped, and name=value comes last, so the value
// is the one a process reads.
func withEnv(environ []string, name, value string) []string {
	kept := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if key, _, _ := strings.Cut(entry, "="); key != name {
			kept = append(kept, entry)
		}
	}
	return append(kept, name+"="+value)
}

// runnerRoute returns the route a runner that names machines gives a request: the argv it runs, the variable it reads its
// machine from, and the classes it reaches.
func runnerRoute(runner ProjectRunner) grants.Route {
	return grants.Route{Runner: runner.Name, Argv: runner.Argv, MachineEnv: runner.MachineEnv, Classes: runner.Machines}
}

// baseRoutes returns the routes a gate of the epic row runs under, from the runners its project names at the epic's base,
// read on host: one for each runner that names machines, in the order the project lists them. An epic with no base has no
// project file at base, and a release step's argv runs where it runs today, so both have none.
func baseRoutes(ctx context.Context, host hostexec.Host, row store.ChangeRow, argv []string) ([]grants.Route, error) {
	if row.Base == "" || releaseStepArgv(argv) {
		return nil, nil
	}
	runners, err := ReadProjectRunners(ctx, host, row.Repository, row.Base)
	if err != nil {
		return nil, fmt.Errorf("runners of epic %s: %w", row.ID, err)
	}
	var routes []grants.Route
	for _, runner := range runners {
		if len(runner.Machines) > 0 {
			routes = append(routes, runnerRoute(runner))
		}
	}
	return routes, nil
}

// fenceGateLaunch checks proof execution and publication after placement
// and grant waits, including any relaunch.
func fenceGateLaunch(
	ctx context.Context,
	held grants.Grant,
	reservation *grants.Reservation,
	plan gatePlan,
	run *gateRun,
	env []string,
) ([]string, error) {
	if check := run.work.proof; check != nil {
		env = gateReportEnviron(env, check.spec.Report)
		if err := check.bind(ctx, held, reservation, plan, *run, env); err != nil {
			return nil, err
		}
	}
	if run.releaseFence != nil {
		expected, err := run.releaseFence(ctx)
		if err != nil {
			return nil, fmt.Errorf("release fence: %w", err)
		}
		if expected != "" {
			run.Argv = append(slices.Clone(run.Argv), "-expected-origin", expected)
		}
	}
	return env, nil
}

// gateLaunchEnviron is the environment the gate launches under on held's place, for reservation: its run environment and
// report, its execution scope, and the holder the reservation names. It starts nothing, so a checkpoint can read the same
// environment a launch would take.
func gateLaunchEnviron(run gateRun, held grants.Grant, plan gatePlan, reservation *grants.Reservation) []string {
	runInfo := filepath.Join(plan.dir, gateRunInfoName)
	pulse := hostexec.PulseFilePath(plan.dir)
	env := gateReportEnviron(gateEnviron(run.Environ, run.Base, runInfo, pulse), plan.report)
	env = executionEnviron(env, run.Scope, held.Placed)
	if reservation != nil {
		env = append(env, GateHolderIDEnv+"="+reservation.Use.Attempt.HolderID)
	}
	return env
}

// gateHeld launches the gate under its holder on plan's Host, in plan's directory, for the grant held, and waits for the
// gate to end. It ends the grant as the gate's outcome requires. A detach returns with the gate left running under its
// holder.
func gateHeld(
	ctx context.Context,
	call *gateCall,
	held grants.Grant,
	plan gatePlan,
	run gateRun,
	reservation *grants.Reservation,
) (gateResult, *gateStop, error) {
	// A detach leaves the launch running, so the holder it starts is left running. Any other end of ctx ends the launch.
	launchCtx, cancelLaunch := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelLaunch(nil)
	stopLaunch := context.AfterFunc(ctx, func() {
		if cause := context.Cause(ctx); !errors.Is(cause, errGateDetach) {
			cancelLaunch(cause)
		}
	})
	defer stopLaunch()
	plan.started = run.Ledger.clock()
	env := gateLaunchEnviron(run, held, plan, reservation)
	if reservation != nil {
		if err := reservation.BeforeStart(ctx); err != nil {
			return gateResult{}, nil, failedFleetStart(call, err)
		}
		if err := gateGrantGone(ctx, call); err != nil {
			return gateResult{}, nil, errors.Join(err, call.release())
		}
	}
	env, err := fenceGateLaunch(ctx, held, reservation, plan, &run, env)
	if err != nil {
		return gateResult{}, nil, errors.Join(err, call.release())
	}
	process, err := plan.host.Launch(launchCtx, hostexec.Launch{
		Scope:          run.Scope,
		StateDir:       plan.stateDir,
		Session:        plan.session,
		Path:           plan.program,
		Args:           run.Argv[1:],
		Dir:            plan.workdir,
		Env:            env,
		Limit:          run.Limit,
		LimitSignal:    run.limitSignal,
		Tail:           plan.tail,
		StallPoint:     time.Duration(held.Expected.StallPointUsec) * time.Microsecond,
		StallPointRuns: held.Expected.StallPointRuns,
	})
	if err != nil {
		exit, ended := gateLaunchExit(plan.host, plan.dir)
		if !ended {
			clearErr := gateClear(ctx, plan.host, plan.dir)
			if reservation != nil && clearErr == nil {
				return gateResult{}, nil, failedFleetStart(call, err)
			}
			return gateResult{}, nil, errors.Join(err, clearErr, call.release())
		}
		// The gate ended before Launch attached, so the holder ended and Launch failed with it. Its exit record is the
		// gate's outcome, and the holder directory keeps it for the caller.
		if endErr := finishExitedGate(ctx, plan, call); endErr != nil {
			return gateResult{}, nil, endErr
		}
		return gateExitResult(held, plan, exit), nil, nil
	}
	run.watchAttach(held.ID, process)
	if run.launched != nil {
		run.launched()
	}
	return gateWaitEnd(ctx, process, call, held, plan)
}

// gateWaitEnd waits for the gate that process serves, run under held, to end, and ends the grant as the gate's outcome
// requires. A detach returns with the gate left running under its holder. A stop returns the stop it was made with and
// no result.
func gateWaitEnd(
	ctx context.Context,
	process hostexec.Held,
	call *gateCall,
	held grants.Grant,
	plan gatePlan,
) (gateResult, *gateStop, error) {
	waited := make(chan error, 1)
	go func() {
		waited <- process.Wait()
	}()
	outcome, exit, ruling, err := gateWatch(ctx, plan.host, process, plan.dir, waited, call)
	if outcome == gateExited && exit != nil {
		if finishErr := finishExitedGate(ctx, plan, call); finishErr != nil {
			return gateResult{}, nil, finishErr
		}
		return gateExitResult(held, plan, *exit), nil, nil
	}
	if outcome == gateDetached {
		return gateResult{}, nil, err
	}
	if err != nil {
		// A failed end clears the holder directory before the grant ends, whatever the failure.
		err = errors.Join(err, gateClear(ctx, plan.host, plan.dir))
	}
	err = errors.Join(err, call.release())
	if outcome == gateUngranted {
		err = errors.Join(errGateUngranted, err)
	}
	switch {
	case err != nil:
		return gateResult{}, nil, err
	case outcome == gateStopped:
		if held.Fleet != nil && exit != nil && gateEndedOnItsOwn(*exit) {
			return gateExitResult(held, plan, *exit), nil, nil
		}
		return gateResult{}, &gateStop{grant: held, ruling: ruling, plan: plan, record: exit}, nil
	}
	return gateExitResult(held, plan, *exit), nil, nil
}

// readoptGrantedGate resumes the granted gate that run names after the controller that started it ended. grantID is
// the grant the gate holds. When a holder still serves the gate, grantID is reclaimed for req, naming that holder, and
// the gate's end is waited for as an attempt waits for it. When the holder has ended, its exit record gives the outcome:
// an exit or a limit is the result, and runs nothing, once the grant the pools may still keep for the ended holder is
// ended, and a stop, which an owner hold makes, reruns the gate once on grantID. A holder that cannot be attached but
// has written its record is read the same way. A holder live at another wire version is stopped by signal, and its
// records are not read: a release step's gate runs again from its start on grantID (see readoptOlderWire). Any other
// outcome, and a reclaim the pools refuse, is errGateLost. The gate's holder is then ended and cleared, so no later
// call reads a record that could rerun it. It returns errGateNoPools when pools is nil. A gate that ends on its own is
// entered in run.Ledger (see gateLedger.record), with its run time measured from grantID's stored start (see
// readoptStarted).
func readoptGrantedGate(
	ctx context.Context,
	pools PoolCommands,
	req grants.Request,
	run gateRun,
	grantID string,
) (gateResult, error) {
	if err := run.restrictPlacement(ctx, pools, &req); err != nil {
		return gateResult{}, err
	}
	course := newGateCourse(ctx, pools, req, run, grantID)
	if err := course.prepareSignals(ctx, grantID); err != nil {
		return gateResult{}, err
	}
	pools = course.pools
	result, err := readoptGrantedGateEnd(ctx, pools, course, grantID)
	if err != nil && !errors.Is(err, errGateDetach) &&
		(course.managedTransport() || course.restoredIncident(ctx, result.placed, grantID, "capacity link or holder failure")) &&
		(req.Kind == grants.KindCapture || req.Kind == grants.KindNodeCheck) {
		// Do not invent a process run. Deliver the interruption instead of
		// LostAtRestart, which tells the check and evidence chains to replay.
		course.removeMoved(ctx)
		run.Ledger.log().WarnContext(ctx, "managed gate outcome unavailable", "grant", grantID, "err", err)
		return gateResult{Exit: -1, capacityHandoff: "holder unresolved; returned to Warden without replay"}, nil
	}
	if err == nil && store.EnvironmentExited(result.Exit, result.TimedOut) &&
		course.restoredIncident(ctx, result.placed, grantID, "capacity exit 75") {
		result.capacityHandoff = capacityExitHandoff
		return course.end(ctx, result, nil)
	}
	if err == nil {
		requeued, requeueErr := course.requeueLost(ctx, &result)
		switch {
		case requeueErr != nil:
			err = requeueErr
		case requeued:
			result, err = runGrantedGateAttempts(ctx, pools, course)
		}
	}
	return course.end(ctx, result, err)
}

// Restored legacy grants have no placement. If their routes include managed
// capacity, ask for reconciliation without guessing which boot they used.
func (c *gateCourse) restoredIncident(ctx context.Context, placed grants.Candidate, grant, reason string) bool {
	loss := c.run.Lost
	if loss == nil || loss.Managed == nil {
		return false
	}
	if placed == (grants.Candidate{}) && slices.ContainsFunc(c.req.Routes, func(route grants.Route) bool {
		return slices.Contains(route.Classes, loss.Managed.Class)
	}) {
		placed.Class = loss.Managed.Class
	}
	return loss.incident(ctx, placed, grant, reason)
}

// readoptGrantedGateEnd is readoptGrantedGate without the ledger: it takes the gate's outcome as readoptGrantedGate
// does, and its caller's course enters the gate in the ledger, once, when the gate ends.
func readoptGrantedGateEnd(
	ctx context.Context,
	pools PoolCommands,
	course *gateCourse,
	grantID string,
) (gateResult, error) {
	if pools == nil {
		return gateResult{}, errGateNoPools
	}
	plan, err := planGate(course.run)
	if err != nil {
		return gateResult{}, err
	}
	if (course.req.Fleet != nil || course.background || course.run.work.proof != nil) &&
		!course.run.work.matchesHolder(plan.dir) {
		return gateResult{}, errGateLost
	}
	// The start is read before readoptEnded's gateEndKept ends grantID, and it is the start of every path below. It is
	// also the granted time: a re-adopted gate has no queued time.
	granted := readoptStarted(ctx, course.run.Ledger, grantID)
	plan.started, plan.granted = granted, granted
	if course.managedTransport() {
		transport := course.ingress.Transport
		active, lookupErr := transport.Current(ctx, grantID)
		if lookupErr == nil {
			return course.readoptManaged(ctx, grantID, active.Use, plan)
		}
		if !errors.Is(lookupErr, grants.ErrNoGrant) {
			return gateResult{}, fmt.Errorf("recover managed reservation: %w", lookupErr)
		}
		// A reviewed checkpoint with no attempt is recovery's to judge, never a historical holder's drain.
		if course.run.reviewed != nil {
			return gateResult{}, ErrReviewedAuthority
		}
		// No fleet attempt. An already pinned historical holder may drain
		// under its original grant; never turn its stop into a new launch.
		course.req.Fleet = nil
		course.historical = true
	}
	if course.run.reviewed != nil {
		return gateResult{}, ErrReviewedAuthority
	}
	return readoptHolder(ctx, pools, course, plan, grantID)
}

// readoptHolder follows the original host protocol only for holder-backed work.
func readoptHolder(
	ctx context.Context, pools PoolCommands, course *gateCourse, plan gatePlan, grantID string,
) (gateResult, error) {
	defer course.run.watchLive(ctx, grantID, course.req.Host, plan.host, plan.dir)()
	plan.report = gateDeclared(ctx, course.run)
	if !course.matchesProofLaunch(plan, grantID) {
		return gateResult{}, errGateLost
	}
	process, err := plan.host.Reattach(ctx, plan.dir, course.run.Scope)
	switch {
	case err == nil:
		return readoptServed(ctx, pools, course, plan, process, grantID)
	case errors.Is(err, hostexec.ErrGone):
		return readoptEnded(ctx, pools, course, plan, grantID)
	}
	// A holder of another wire writes records this build cannot read, so it is judged before any record is read.
	var versionErr *hostexec.VersionError
	if course.req.Fleet == nil && !course.background && !course.historical && errors.As(err, &versionErr) &&
		releaseStepArgv(course.run.Argv) {
		return readoptOlderWire(ctx, pools, course, plan, grantID)
	}
	// A holder writes its exit record before it removes its socket, and frees its lock last, so a holder that is ending
	// can be unattachable with its record already written. That record is the gate's outcome.
	if _, recorded := gateExitRecord(plan.host, plan.dir); recorded {
		return readoptEnded(ctx, pools, course, plan, grantID)
	}
	return gateResult{}, errors.Join(errGateLost, err, gateEnd(ctx, plan.host, plan.dir))
}

// readoptManaged observes the original reservation without consuming a new start.
func (c *gateCourse) readoptManaged(
	ctx context.Context, grantID string, use fleet.Use, plan gatePlan,
) (gateResult, error) {
	if c.req.Fleet.Binding == nil || !matchesUse(use, c.req.Fleet.Binding.RequestID, grantID) {
		return gateResult{}, fleet.ErrStaleRuling
	}
	plan.report = c.declaration
	held := grants.Grant{ID: grantID, Fleet: &grants.Reservation{Use: use, Reattached: true}}
	for _, member := range use.Placement.Members {
		held.Members = append(held.Members, grants.Member(member))
	}
	if err := unauthenticatedExchange(c.run); err != nil {
		return gateResult{}, err
	}
	// A reattached physical proof must be bound to this reservation's attempt, as a fresh one must be (see gateAttempt).
	if err := proofUnbound(c.run, held.Fleet); err != nil {
		return gateResult{}, err
	}
	c.reservation = held.Fleet
	if err := c.resumeReviewed(ctx, use); err != nil {
		return gateResult{}, err
	}
	return c.dispatch(ctx, held, plan, nil)
}

// readoptOlderWire takes over a release step's gate whose holder is live at another wire version. That holder cannot be
// attached, and its records are not read: gateClear stops it by signal and clears its directory, as holder.Clear does
// for a holder of another wire. The gate then runs again from its start on grantID, the grant it held. The step's check
// runs first, and a check that already holds records the step as met without running the step's command. A holder that
// cannot be cleared is errGateLost, as any gate whose holder cannot be ended is.
func readoptOlderWire(
	ctx context.Context,
	pools PoolCommands,
	course *gateCourse,
	plan gatePlan,
	grantID string,
) (gateResult, error) {
	if err := gateClear(ctx, plan.host, plan.dir); err != nil {
		return gateResult{}, errors.Join(errGateLost, err)
	}
	if err := course.run.signals.finish(
		ctx,
		nil,
		fleetv1.FleetOutcome_FLEET_OUTCOME_LOST,
		course.run.Ledger.clock(),
	); err != nil {
		return gateResult{}, err
	}
	course.req.GrantID = grantID
	return gateRerun(ctx, pools, course)
}

func (c *gateCourse) acceptReclaimed(held grants.Grant, id string) error {
	if check := c.run.work.proof; check != nil && check.saved.Broker != nil {
		broker := check.saved.Broker
		if FleetRuled(c.pools) || held.ID != id || id != broker.Grant || held.Fleet != nil ||
			!slices.EqualFunc(
				held.Members,
				broker.Members,
				func(member grants.Member, saved brokerMember) bool { return brokerMember(member) == saved },
			) || held.Placed != broker.candidate() {
			return errGateLost
		}
	}
	return c.accept(held, id)
}

// readoptServed reclaims grantID for the course's request, naming the holder that process is attached to, and waits for
// the gate's end as an attempt does. A reclaim that is refused or ends leaves the gate running with no grant, so the
// holder is ended, except when the broker closes under a scoped gate's reclaim: that detaches from the holder, which runs
// on. A reclaim refused because the broker no longer holds grantID is read as readoptEnded reads a holder that has
// ended: a grant the broker kept across a restart ends once neither its client nor its holder lives, so a gate whose
// child ended between the attach and the reclaim leaves its outcome in its exit record, and only a holder with no record
// is lost.
func readoptServed(
	ctx context.Context,
	pools PoolCommands,
	course *gateCourse,
	plan gatePlan,
	process hostexec.Held,
	grantID string,
) (gateResult, error) {
	course.run.watchAttach(grantID, process)
	req := course.req
	req.GrantID = grantID
	req.Holder = plan.dir
	call := startGateCall(ctx, pools, req, course.run.Scope != "")
	held, err := call.await(ctx)
	switch {
	case errors.Is(err, errGateDetach):
		return gateResult{}, errors.Join(err, process.Detach())
	case errors.Is(err, grants.ErrNoGrant):
		return readoptEnded(ctx, pools, course, plan, grantID)
	case err != nil:
		return gateResult{}, errors.Join(errGateLost, err, gateEnd(ctx, plan.host, plan.dir))
	}
	if err = course.acceptReclaimed(held, grantID); err != nil {
		return gateResult{}, errors.Join(errGateLost, err, process.Detach(), call.release())
	}
	result, stopped, err := gateWaitEnd(ctx, process, call, held, plan)
	if err != nil {
		result.placed = held.Placed
	}
	switch {
	case errors.Is(err, errGateNoRecord):
		return result, errors.Join(errGateLost, err)
	case err != nil || stopped == nil:
		return result, err
	}
	ruled, ended, err := course.rule(ctx, *stopped)
	if err != nil || ended {
		return ruled, err
	}
	return gateRerun(ctx, pools, course)
}

func (c *gateCourse) resumeStopped(ctx context.Context, grant string) error {
	if c.background || c.historical {
		return errGateLost
	}
	if c.req.Fleet != nil {
		return c.reoffer(ctx, grant, "recorded stop", "")
	}
	c.req.GrantID = grant
	return nil
}

// readoptEnded takes the outcome of a gate whose holder has ended, from the exit record the holder left in plan's
// directory. An exit or a limit is the result, and runs nothing: the grant the gate held, which the broker may still keep
// for its holder, is reclaimed and ended at once, so its members are free when the result lands. A stopped gate reruns.
func readoptEnded(
	ctx context.Context,
	pools PoolCommands,
	course *gateCourse,
	plan gatePlan,
	grantID string,
) (gateResult, error) {
	exit, ok := gateExitRecord(plan.host, plan.dir)
	switch {
	case ok && exit.Reason == hostexec.ReasonStopped:
		if err := course.run.signals.finish(
			ctx,
			withRecordCost(gateResult{}, exit).execution,
			fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
			course.run.Ledger.clock(),
		); err != nil {
			return gateResult{}, err
		}
		if err := course.resumeStopped(ctx, grantID); err != nil {
			return gateResult{}, errors.Join(errGateLost, err)
		}
		// The stop left the holder's directory and its record for clearing. Clear them here, as a live stop does: the
		// rerun then launches a new holder, and no later call reads this record and reruns the gate again.
		if err := gateEnd(ctx, plan.host, plan.dir); err != nil {
			return gateResult{}, errors.Join(errGateLost, err)
		}
		return gateRerun(ctx, pools, course)
	case ok && gateEndedOnItsOwn(exit):
		held, err := gateEndKept(ctx, pools, course.req, course.run, plan, grantID)
		if err != nil {
			return gateResult{}, err
		}
		if held.ID != "" {
			if acceptErr := course.acceptReclaimed(held, grantID); acceptErr != nil {
				return gateResult{}, acceptErr
			}
		}
		return gateExitResult(held, plan, exit), nil
	}
	return gateResult{}, errors.Join(errGateLost, gateEnd(ctx, plan.host, plan.dir))
}

// finishExitedGate runs only after the holder has persisted the exit.
// Never clear the evidence or give the members back while the child group
// can still be live. A restart reads that same exit and resumes cleanup.
func finishExitedGate(ctx context.Context, plan gatePlan, call *gateCall) error {
	after := plan.after
	if after == nil {
		after = time.After
	}
	for failures := 1; ; failures++ {
		err := hostexec.FinishGroup(ctx, plan.host, plan.dir)
		if err == nil {
			break
		}
		// Reconcile only this idempotent operation. A lost reply can mean
		// the node already reaped the group. Never queue the command again.
		if ctx.Err() == nil {
			plan.logger.WarnContext(ctx, "gate exit recorded, group cleanup pending", "holder", plan.dir, "err", err)
			select {
			case <-after(callRetryWait(failures)):
				continue
			case <-ctx.Done():
			}
		}
		return fmt.Errorf(
			"enginehost: exit recorded, group cleanup pending for %s: %w: %w",
			plan.dir,
			err,
			errGateDetach,
		)
	}
	if call != nil {
		return call.release()
	}
	return nil
}

// gateEndKept ends grantID, the grant a gate that has ended held, if the pools still keep it: it reclaims the grant for
// req, naming the gate's holder directory, and releases it at once. It returns the grant it ended, or no grant when the
// pools no longer hold it. A scoped gate whose reclaim the broker's close cuts returns an error matching errGateDetach.
func gateEndKept(
	ctx context.Context,
	pools PoolCommands,
	req grants.Request,
	run gateRun,
	plan gatePlan,
	grantID string,
) (grants.Grant, error) {
	req.GrantID = grantID
	req.Holder = plan.dir
	call := startGateCall(ctx, pools, req, run.Scope != "")
	held, err := call.await(ctx)
	switch {
	case errors.Is(err, grants.ErrNoGrant):
		return grants.Grant{}, finishExitedGate(ctx, plan, nil)
	case err != nil:
		return grants.Grant{}, err
	}
	if releaseErr := finishExitedGate(ctx, plan, call); releaseErr != nil {
		return grants.Grant{}, releaseErr
	}
	return held, nil
}

// gateRerun runs the gate again from the course c, whose request names the grant to reclaim, as runGrantedGate does after
// a stop. A grant the pools no longer hold cannot be reclaimed, so the gate is lost. Its caller's course enters the gate in
// the ledger.
func gateRerun(ctx context.Context, pools PoolCommands, course *gateCourse) (gateResult, error) {
	result, err := runGrantedGateAttempts(ctx, pools, course)
	if errors.Is(err, grants.ErrNoGrant) {
		return gateResult{}, errors.Join(errGateLost, err)
	}
	return result, err
}

// gateLaunchExit returns the exit record the holder of dir left on host once the gate ended on its own, and whether there
// is one. Launch fails when the holder ends before it serves its socket, so a gate that ends at once is read here.
func gateLaunchExit(host hostexec.Host, dir string) (hostexec.Exit, bool) {
	exit, ok := gateExitRecord(host, dir)
	return exit, ok && gateEndedOnItsOwn(exit)
}

// gateExitRecord returns the exit record the holder of dir left on host, and whether it left one. A directory that holds
// no readable record has none.
func gateExitRecord(host hostexec.Host, dir string) (hostexec.Exit, bool) {
	return host.ExitRecord(dir)
}

// gateEndedOnItsOwn reports whether an exit record is the gate's own end: its child reached an exit status, or was
// killed at its limit. A holder that a stop ended is not an outcome, and neither is a child that reached no exit
// status, as a child that never started does: the holder records it with code -1 and no signal.
func gateEndedOnItsOwn(exit hostexec.Exit) bool {
	reached := exit.Code >= 0 || exit.Signal != ""
	return reached && (exit.Reason == hostexec.ReasonExited || exit.Reason == hostexec.ReasonLimit)
}

// gateExitResult returns the result of a gate that ended on its own with exit, under the grant held in plan's holder
// directory. Its Stdout and Stderr are the tails of the two streams, kept apart and each redacted, and its KeyLines are
// the key lines of the record, each redacted, so nothing stored, shown, judged or sent back from the gate holds a
// listed credential. Its Cost is the cost the record gave, when the gate ended on its own and the record measured one, and
// the longest stall and held time the record measured come with it. Its grant is the grant held.
func gateExitResult(held grants.Grant, plan gatePlan, exit hostexec.Exit) gateResult {
	result := gateResult{
		Exit:          exit.Code,
		TimedOut:      exit.Reason == hostexec.ReasonLimit,
		MemoryKills:   exit.MemoryKills,
		Members:       held.Members,
		Holder:        plan.dir,
		started:       plan.started,
		queued:        plan.queued,
		granted:       plan.granted,
		hostLoadStart: plan.hostLoadStart,
		report:        plan.report,
		placed:        held.Placed,
		grant:         held.ID,
	}
	result = withRecordOutput(result, exit, plan.tail)
	if gateEndedOnItsOwn(exit) {
		result = withRecordCost(result, exit)
	}
	return result
}

// withRecordOutput returns result with the output exit's record kept: the newest tails of its stdout and stderr, each
// redacted as gateRedactTail redacts it, with their total bytes, and its key lines, each redacted as gateRedactLines redacts
// them. tail is the size the gate keeps of each stream.
func withRecordOutput(result gateResult, exit hostexec.Exit, tail int) gateResult {
	result.Stdout = gateRedactTail(exit.Stdout, tail)
	result.StdoutBytes = exit.StdoutBytes
	result.Stderr = gateRedactTail(exit.Stderr, tail)
	result.StderrBytes = exit.StderrBytes
	result.KeyLines = gateRedactLines(exit.KeyLines)
	return result
}

// withRecordCost returns result with the cost exit's record measured: its Cost, the longest stall and held time it measured,
// and its GPU use. A record that measured no cost leaves result as it is.
func withRecordCost(result gateResult, exit hostexec.Exit) gateResult {
	if exit.Cost == nil {
		return result
	}
	result.execution = exit.Cost.Execution
	if result.execution == nil {
		// Legacy holders tracked the runner's pulse independently of the
		// local resource counters, which a forwarded gate must discard.
		result.longestStallUsec = exit.Cost.LongestStallUsec
	}
	if result.placed.Runner != "" && result.execution.GetScope().GetSource() != runinfo.Forwarded {
		result.execution = nil
		return result
	}
	if result.execution != nil {
		var entry store.ProcessRun
		applyExecution(&entry, result.execution)
		result.Cost = entry.Cost
		result.longestStallUsec, result.heldUsec = entry.LongestStallUsec, entry.HeldUsec
		return result
	}
	result.Cost = &store.GateCost{CPUUsec: exit.Cost.CPUUsec, PeakBytes: exit.Cost.PeakBytes}
	result.heldUsec = exit.Cost.HeldUsec
	if use := exit.Cost.GPU; use != nil {
		result.gpu = &gateGPU{usec: use.GPUUsec, peakVRAM: use.PeakVRAMBytes}
	}
	return result
}

// gateRedactTail redacts a stream's tail with redact.CutTail when the tail is at least size bytes. The holder keeps at
// most size bytes of stdout, so a full tail was cut at its start and its first line may hold a credential cut in half.
// Stderr can grow past size when the holder appends a fault, which still counts as cut. A shorter tail was not cut, and
// redact.Text redacts it.
func gateRedactTail(tail string, size int) string {
	if len(tail) >= size {
		return redact.CutTail(tail)
	}
	return redact.Text(tail)
}

// gateRedactLines returns lines, the key lines of a gate's output, each redacted with redact.Text. Each key line is a
// whole line, or a long line cut at whole words around its middle (see keylines.LineMax), so none holds a credential
// cut in half. It returns nil for no lines.
func gateRedactLines(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	redacted := make([]string, len(lines))
	for i, line := range lines {
		redacted[i] = redact.Text(line)
	}
	return redacted
}

// gateWatch waits until the gate's holder ends, or until a stop, the end of the grant or ctx ends the gate. A gate that a
// stop, the grant's end or any other end of ctx ends is stopped, its leftovers are killed and its holder directory is
// cleared. A holder that ends on its own keeps its directory and exit record for the caller. A ctx that ends with
// errGateDetach leaves the holder running, with its directory, and so does the broker's close of a scoped gate's grant.
// A stop of a gate whose holder withholds its re-attach ends the holder by killing it (see gateEndRuled). waited receives
// the holder's Wait error once the holder has ended. The gate's holder is on host. A stop returns the ruling it was made
// with, nil for an owner hold's stop, and the exit record gateEndRuled read, nil when its holder left none. A gate that
// ended on its own returns the exit record it ended with, and every other outcome returns none.
func gateWatch(
	ctx context.Context,
	host hostexec.Host,
	process hostexec.Held,
	dir string,
	waited <-chan error,
	call *gateCall,
) (gateOutcome, *hostexec.Exit, *grants.RunStop, error) {
	select {
	case waitErr := <-waited:
		exit, ok := process.Exit()
		if !ok {
			return gateExited, nil, nil, errors.Join(errGateNoRecord, waitErr, gateEnd(ctx, host, dir))
		}
		return gateExited, &exit, nil, nil
	case ruling := <-call.stop:
		record, err := gateEndRuled(ctx, host, process, dir)
		return gateStopped, record, ruling, err
	case <-call.ended:
		if call.closedDetach() {
			return gateDetached, nil, nil, gateLeftRunning(process)
		}
		return gateUngranted, nil, nil, gateEnd(ctx, host, dir)
	case <-ctx.Done():
		if errors.Is(context.Cause(ctx), errGateDetach) {
			return gateDetached, nil, nil, gateLeftRunning(process)
		}
		return gateCancelled, nil, nil, errors.Join(
			fmt.Errorf("enginehost: gate ended by its context: %w", ctx.Err()),
			gateEnd(ctx, host, dir),
		)
	}
}

// gateLeftRunning detaches process from its holder, which keeps the gate running in its directory. It returns the
// error of the attempt that leaves the gate running: errGateDetach.
func gateLeftRunning(process hostexec.Held) error {
	return errors.Join(fmt.Errorf("enginehost: gate left running: %w", errGateDetach), process.Detach())
}

// gateEnd ends a gate whose holder may still run on host: it stops the holder, kills what the gate's child left in its
// process group, and clears the holder directory. The grant ends only after it, so no process of the gate can use the
// members then.
func gateEnd(ctx context.Context, host hostexec.Host, dir string) error {
	stopErr := gateStopHolder(ctx, host, dir)
	killErr := gateKillLeftovers(host, dir)
	return errors.Join(stopErr, killErr, gateClear(ctx, host, dir))
}

// gateEndRuled ends a gate that a ruling stopped, and returns the exit record its holder left, or nil when it left none (see
// gateEndRecorded). A stop waits on the gate's holder for its answer with no deadline, so a holder that withholds its answer
// to its re-attach would never end by one. When host is a hostexec.Killer and process reports that its holder holds its lock
// and has not answered its re-attach, the holder is killed instead, bounded as gateStopHolder bounds a stop, and then its
// leftovers are killed and its directory cleared as gateEnd does. A killed holder leaves no record, so none is returned.
// Every other gate ends as gateEndRecorded ends it.
func gateEndRuled(ctx context.Context, host hostexec.Host, process hostexec.Held, dir string) (*hostexec.Exit, error) {
	killer, ok := host.(hostexec.Killer)
	if !ok || !gateAttachWaiting(process) {
		return gateEndRecorded(ctx, host, dir)
	}
	killErr := gateKillHolder(ctx, killer, dir)
	return nil, errors.Join(killErr, gateKillLeftovers(host, dir), gateClear(ctx, host, dir))
}

// gateEndRecorded ends a gate as gateEnd does, and returns the exit record its holder left in dir, or nil when it left none.
// The record is read once the holder is stopped, which writes its record before it answers the stop, and before dir is
// cleared, which removes it.
func gateEndRecorded(ctx context.Context, host hostexec.Host, dir string) (*hostexec.Exit, error) {
	stopErr := gateStopHolder(ctx, host, dir)
	var record *hostexec.Exit
	if exit, ok := gateExitRecord(host, dir); ok {
		record = &exit
	}
	killErr := gateKillLeftovers(host, dir)
	return record, errors.Join(stopErr, killErr, gateClear(ctx, host, dir))
}

// gateAttachWaiting reports whether process is a hostexec.AttachWaiter whose attach wait reads Waiting: its holder holds
// its lock and has not answered its re-attach. A process that reports no attach wait is not waiting.
func gateAttachWaiting(process hostexec.Held) bool {
	waiter, ok := process.(hostexec.AttachWaiter)
	if !ok {
		return false
	}
	wait, _ := waiter.AttachWait()
	return wait.Waiting
}

// gateKillHolder ends the holder serving dir without asking it, through killer, and waits no longer than clearTimeout. It
// runs whatever state ctx is in, as gateStopHolder does.
func gateKillHolder(ctx context.Context, killer hostexec.Killer, dir string) error {
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
	defer cancel()
	if err := killer.Kill(killCtx, dir); err != nil {
		return fmt.Errorf("enginehost: kill gate holder: %w", err)
	}
	return nil
}

// gateStopHolder stops the holder serving dir on host, if one does. It runs whatever state ctx is in, and waits no longer
// than holderStopWait.
func gateStopHolder(ctx context.Context, host hostexec.Host, dir string) error {
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), holderStopWait)
	defer cancel()
	if err := host.Stop(stopCtx, dir); err != nil {
		return fmt.Errorf("enginehost: stop gate holder: %w", err)
	}
	return nil
}

// gateClear clears the holder directory dir on host, stopping its holder first if one still serves it. An empty dir names
// no holder directory and is left alone. It runs whatever state ctx is in, since the gate it holds has ended or never
// launched, and waits no longer than clearTimeout.
func gateClear(ctx context.Context, host hostexec.Host, dir string) error {
	if dir == "" {
		return nil
	}
	clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
	defer cancel()
	if err := host.Clear(clearCtx, dir); err != nil {
		return fmt.Errorf("enginehost: clear gate holder: %w", err)
	}
	return nil
}

// gateKillLeftovers kills the processes the gate's child left running in its process group, on host. A holder does not
// signal its child's group once the child has ended on its own, so the leftovers are killed by host (see
// hostexec.Processes.KillLeftovers).
func gateKillLeftovers(host hostexec.Host, dir string) error {
	if err := host.KillLeftovers(dir); err != nil {
		return fmt.Errorf("enginehost: kill gate leftovers: %w", err)
	}
	return nil
}

// gateStateDir returns the absolute state directory a gate's holder directory lives under: stateDir, or a directory under
// os.TempDir when stateDir is empty.
func gateStateDir(stateDir string) (string, error) {
	if stateDir == "" {
		stateDir = filepath.Join(os.TempDir(), gateStateDirName)
	}
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return "", fmt.Errorf("enginehost: gate state dir: %w", err)
	}
	return abs, nil
}

// gateProgram returns the absolute path run.Argv[0] names: a path absolute, or relative to run.Dir. It is not looked up on
// PATH. hostexec.Orrery is returned as it is, for the host the gate runs on to resolve to its own orrery binary.
func gateProgram(run gateRun) (string, error) {
	program := run.Argv[0]
	if program == hostexec.Orrery {
		return program, nil
	}
	if !filepath.IsAbs(program) {
		program = filepath.Join(run.Dir, program)
	}
	abs, err := filepath.Abs(program)
	if err != nil {
		return "", fmt.Errorf("enginehost: gate program %s: %w", run.Argv[0], err)
	}
	return abs, nil
}

// gateEvents returns the send an attempt's Acquire call reports to: a grant goes to granted, and a stop goes to stop, with
// the ruling a Ruled event carries, or nil for a stop an owner hold made. A grant event carries a grant. A queue position is
// counted from 1 and carries no grant. A stop carries neither. The broker sends each at most once per call, so a send to a
// full buffer is a repeat and is dropped.
func gateEvents(granted chan<- grants.Grant, stop chan<- *grants.RunStop) func(grants.Event) error {
	return func(event grants.Event) error {
		switch {
		case event.Grant != nil:
			select {
			case granted <- *event.Grant:
			default:
			}
		case event.Ruled != nil:
			select {
			case stop <- event.Ruled:
			default:
			}
		case event.Position == 0:
			select {
			case stop <- nil:
			default:
			}
		}
		return nil
	}
}

// gateGrantGone reports why a gate must not start on the grant it has just received: the grant's Acquire call, whose
// end closes call.ended, has already returned, or ctx has ended. A grant can end in the same instant it arrives, and a
// select on both picks either ready case, so a gate never starts on members its grant has already released. A scoped
// call the broker closed gives errGateDetach, since the gate does not start. It returns nil when the gate may start.
func gateGrantGone(ctx context.Context, call *gateCall) error {
	select {
	case <-call.ended:
		if call.closedDetach() {
			return fmt.Errorf("enginehost: gate left unstarted by the broker's close: %w", errGateDetach)
		}
		return errGateUngranted
	default:
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("enginehost: gate ended by its context: %w", err)
	}
	return nil
}

// gateEnviron strips GateHolderIDEnv from both inherited and route input before gateHeld supplies a reservation.
// It returns environ without the TMUX, TMUX_PANE, ORRERY_GATE_BASE, ORRERY_RUN_INFO and ORRERY_RUN_PULSE
// entries, then with ORRERY_GATE_BASE=base when base is not empty, with ORRERY_RUN_INFO=runInfo, the file the gate's
// run writes its machine information to, and with ORRERY_RUN_PULSE=pulse, the file the gate's run writes its pulse
// samples to. Those variables come only from base, runInfo and pulse, so a gate never runs with a value orreryd's own
// environment carries. An empty base leaves the gate with no ORRERY_GATE_BASE.
func gateEnviron(environ []string, base, runInfo, pulse string) []string {
	kept := make([]string, 0, len(environ)+3)
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if name == "TMUX" || name == "TMUX_PANE" || name == "ORRERY_GATE_BASE" || name == runinfo.Env ||
			name == runinfo.PulseEnv || name == GateHolderIDEnv {
			continue
		}
		kept = append(kept, entry)
	}
	if base != "" {
		kept = append(kept, "ORRERY_GATE_BASE="+base)
	}
	return append(kept, runinfo.Env+"="+runInfo, runinfo.PulseEnv+"="+pulse)
}

// A routed child is the forwarding process, even if its first report never
// arrives. Unplaced, unscoped launches retain their old no-scope semantics.
func executionEnviron(env []string, scope string, placed grants.Candidate) []string {
	source := ""
	switch {
	case placed.Runner != "":
		source = runinfo.Forwarded
	case placed.Machine != "":
		source = runinfo.Direct
	case scope != "":
		source = runinfo.Unplaced
	}
	return withEnv(env, runinfo.SourceEnv, source)
}

func clearExecutionCost(entry *store.ProcessRun) {
	entry.Cost, entry.GPU, entry.PeakVRAMBytes = nil, nil, nil
	entry.HeldUsec, entry.LongestStallUsec = nil, nil
	entry.WorkUsec = 0
}

// RunUsec is still the lifecycle duration. Only execution wall time is a
// denominator for the new dimensions (and the work column used for sizing).
func applyExecution(entry *store.ProcessRun, reported *fleetv1.FleetReadings) {
	readings := proto.CloneOf(reported)
	runinfo.Derive(readings)
	clearExecutionCost(entry)
	entry.Execution = readings
	entry.WorkUsec = readings.GetWallUsec()
	if readings.CpuUsec != nil && readings.Actual.RamBytes != nil {
		entry.Cost = &store.GateCost{CPUUsec: *readings.CpuUsec, PeakBytes: *readings.Actual.RamBytes}
	}
	entry.GPU, entry.PeakVRAMBytes = readings.GpuUtilization, readings.Actual.VramBytes
	if readings.Progress != nil {
		entry.HeldUsec, entry.LongestStallUsec = readings.Progress.HeldUsec, readings.Progress.LongestStallUsec
	}
}

// destinationWindow is the existing lifecycle sample ledger. Only an authenticated
// binding can select a destination window, never the machine named by a report.
type destinationWindow interface {
	DestinationMax(context.Context, fleet.AttemptKey, *fleetv1.FleetReadings) error
}

func (l gateLedger) destination(
	ctx context.Context,
	entry *store.ProcessRun,
	run gateRun,
	req grants.Request,
	result gateResult,
) {
	// The request may carry an existing R1 binding. Never adopt a journal
	// identity from a subprocess, including a destination report.
	binding := entry.Execution
	entry.Execution = nil
	entry.Cost = result.Cost
	entry.Grant = result.grant
	entry.HeldUsec = result.heldUsec
	entry.GPU, entry.PeakVRAMBytes = gpuOfRun(result.gpu, entry.RunUsec)
	entry.HostLoadStart = result.hostLoadStart
	entry.Machine = req.Host
	if result.fleetFiles != nil {
		applyExecution(entry, result.execution)
		entry.Machine, entry.MachineInstance = result.placed.Machine, result.placed.Instance
		entry.Runner = result.placed.Runner
		entry.HostLoadStart, entry.HostLoadEnd = nil, nil
		l.bindDestination(ctx, entry, result.execution)
		return
	}
	entry.HostLoadEnd = l.hostLoad(ctx, req.Host)
	forwarded := result.placed.Runner != ""
	if forwarded {
		clearExecutionCost(entry)
	}
	if r := result.execution; r != nil && (!forwarded || r.GetScope().GetSource() == runinfo.Forwarded) {
		applyExecution(entry, r)
	}
	unplaced := !forwarded && result.placed.Machine == ""
	l.reportedMachine(ctx, run.Host, result.Holder, req.Host, unplaced, entry)
	if result.execution == nil && entry.LongestStallUsec == nil {
		entry.LongestStallUsec = result.longestStallUsec
	}
	l.bindDestination(ctx, entry, binding)
	if result.placed.Machine != "" {
		// A run the grant placed counts on the machine it was placed on, whatever the run reported of its own.
		entry.Runner = result.placed.Runner
		entry.Machine = result.placed.Machine
		entry.MachineInstance = result.placed.Instance
	}
}

func (l gateLedger) bindDestination(ctx context.Context, entry *store.ProcessRun, binding *fleetv1.FleetReadings) {
	readings := entry.Execution
	if readings == nil {
		return
	}
	readings.AttemptId = binding.GetAttemptId()
	if binding.GetMachine() == nil {
		return
	}
	if readings.Machine != nil && !proto.Equal(binding.Machine, readings.Machine) {
		clearExecutionCost(entry)
		entry.Execution = nil
		return
	}
	readings.Machine = binding.Machine
	if readings.AttemptId == "" {
		return
	}
	readings.DestinationMax = nil
	ledger, ok := l.ledger.(destinationWindow)
	if !ok || readings.ExecutionStart == nil || readings.ExecutionEnd == nil {
		return
	}
	key := fleet.AttemptKey{AttemptID: binding.AttemptId, GrantID: entry.Grant}
	if err := ledger.DestinationMax(ctx, key, readings); err != nil {
		readings.DestinationMax = nil
		l.log().WarnContext(ctx, "destination window unavailable", "grant", entry.Grant, "err", err)
	}
}

func (c *gateCourse) matchesProofLaunch(plan gatePlan, grantID string) bool {
	if check := c.run.work.proof; check != nil && check.saved.Broker != nil {
		run := c.run
		env := gateEnviron(
			run.Environ,
			run.Base,
			filepath.Join(plan.dir, gateRunInfoName),
			hostexec.PulseFilePath(plan.dir),
		)
		env = executionEnviron(gateReportEnviron(env, plan.report), run.Scope, check.saved.Broker.candidate())
		if check.saved.grantID() != grantID ||
			check.saved.Environment != signalIdentity(gateReportEnviron(env, check.spec.Report)...) ||
			check.saved.Launch != signalIdentity(plan.program, signalIdentity(run.Argv[1:]...)) {
			return false
		}
	}
	return true
}
