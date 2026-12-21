package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetChoice is the choice the fleet Warden returns for a class. FleetLaunch launches a machine of the class,
// FleetRetire retires one, FleetWait waits, FleetTell tells the owner what is the owner's call, and FleetReport records
// a fault of the engine in the failure ledger and tells the owner nothing.
type FleetChoice string

// The choices the fleet Warden can return.
const (
	FleetLaunch FleetChoice = "launch"
	FleetRetire FleetChoice = "retire"
	FleetWait   FleetChoice = "wait"
	FleetTell   FleetChoice = "tell"
	FleetReport FleetChoice = "report"
)

// FleetWardenReturn is what the fleet Warden returns: its Choice, the Class and Instance the choice acts on, its Reason,
// the Cause a FleetTell or a FleetReport is about, the Tell words the owner reads when the choice is FleetTell and the
// failure ledger keeps when it is FleetReport, and NextLook, how many seconds to wait before the fleet is looked at
// again. Cleared says that what the warden's standing notice told the owner no longer holds, with any choice but
// FleetTell, which replaces or changes that notice itself.
// Status is "done" on new steps. Older completed rows omit it; their step end records completion.
type FleetWardenReturn struct {
	Status   string      `json:"status"`
	Choice   FleetChoice `json:"choice"`
	Class    string      `json:"class"`
	Instance string      `json:"instance"`
	Reason   string      `json:"reason"`
	Cause    string      `json:"cause"`
	Tell     string      `json:"tell"`
	Cleared  bool        `json:"cleared"`
	NextLook int         `json:"nextLook"`
}

// MachineLister lists the machines of a class. List returns the names of the class's machines that its list reports.
type MachineLister interface {
	List(ctx context.Context, class hosts.Class) ([]string, error)
}

// fleetWardenTask labels the fleet warden's steps. It has no prefix the queue warden's steps carry, so the queue warden
// takes none of them up.
const fleetWardenTask = "fleet-warden"

// fleetWardenStepRole is the stable name of the builder of the fleet warden's prompt, which its steps store.
const fleetWardenStepRole = "fleet-warden"

// fleetLookReason is the reason of the wake a wait's next look makes. The grants broker does not send it.
const fleetLookReason grants.FleetWakeReason = "next look"

// fleetHoldersName names the directory under a launch's state directory that holds the launches' holders, as the holder
// package names its own.
const fleetHoldersName = "holders"

// fleetLastLineCount is how many lines of each stream of a launch's output the Warden is given when a launch ends.
const fleetLastLineCount = 10

// FleetBroker is the part of the grants broker the fleet warden reads and acts on: the fleet's board, the classes the
// classes file names, the record of the instances a class's list read, and the wake a launch's end makes.
// *grants.Broker satisfies it.
type FleetBroker interface {
	FleetBoard() grants.FleetBoard
	Status() grants.Status
	SetInstances(class string, instances []grants.FleetInstance, listErr string)
	LaunchEnded(class string, ok bool, lastLines string)
}

// FleetLoss is the lost-machine path a retired instance goes through, as MachineLoss.MachineGone does.
type FleetLoss interface {
	MachineGone(ctx context.Context, machine, why string) error
}

// FleetWardenConfig is what a FleetWarden runs with. Broker is the grants broker the fleet is read from and its launches
// are recorded on. Steps starts the warden's steps, and Store holds the fleet hosts a launch records. Hosts resolves the
// launchers of the classes, which list, launch and retire their machines, and Loss carries a retired instance through the
// lost-machine path. Owner is how the warden reaches the owner, under its name on Controller (FleetWardenName). Home returns the repository on Controller each step runs in, read-only at its
// HEAD (see WardenHome). LaunchDir is the state directory a launch's holder is kept in, on the launcher. Getenv reads the
// role file, Now stamps the wakes and the launches, After returns the channel a wait's next look waits on, and Logger
// receives the warden's messages. A nil Getenv is os.Getenv, a nil Now is time.Now, a nil After is time.After, and a nil
// Logger discards.
type FleetWardenConfig struct {
	Rulings *FleetRulingConfig // nil leaves the capacity driver alone
	// Capacity and CapacitySlot select reconciled control for one protected slot.
	// Only an entirely unconfigured Warden uses the legacy launcher path.
	Capacity     CapacityControl
	CapacitySlot fleet.CapacitySlot
	// ObserveOnly keeps the legacy holder and list readers without enabling
	// the legacy effect path when private authority is unavailable.
	ObserveOnly  bool
	ManagedClass string
	Broker       FleetBroker
	Steps        EvidenceSteps
	Store        *store.Store
	Hosts        hostexec.Hosts
	Loss         FleetLoss
	Owner        WardenOwner
	Home         func(ctx context.Context) (string, error)
	Controller   string
	LaunchDir    string
	Getenv       func(string) string
	Now          func() time.Time
	After        func(time.Duration) <-chan time.Time
	Logger       *slog.Logger
}

// FleetWarden is the warden of the fleet. It reads the fleet's board when the grants broker wakes it for the fleet, and
// carries out what its step decides: a launch, a retire, a wait, a tell or a report. Capacity steps run one at a time,
// each in a fresh session. Wakes during a capacity step merge into the next one. Member admission runs independently
// on disjoint pages. A launch runs on its class's launcher under a holder, so its end is judged when the holder ends, and
// Resume takes up the launches a previous orreryd left running.
type FleetWarden struct {
	memberWake       chan struct{}
	memberRejections map[string]memberRejection // owned by the single member drive
	memberCancel     context.CancelFunc
	cfg              FleetWardenConfig

	mu      sync.Mutex
	closed  bool
	running bool
	pending []grants.FleetWake
	resume  *store.StepRow
	last    FleetOutcome
	managed capacityWakes
	// cancel ends the drive that runs now, and look is the generation of the wait that asked the newest look.
	cancel context.CancelFunc
	look   uint64
	// done is closed by Close, which ends the looks and the launch watches that wait on it.
	done    chan struct{}
	drives  sync.WaitGroup
	watches sync.WaitGroup
}

// fleetLaunch is one launch the warden made or re-adopted: the class it launches a machine of, the session its holder runs
// under, the launcher host the holder runs on, the holder's directory, and when the placeholder that records it as
// launching was written.
type fleetLaunch struct {
	class   hosts.Class
	session string
	host    hostexec.Host
	dir     string
	listed  time.Time
}

// fleetWork is the next piece of the fleet's work: the merged wake a step starts for, with the outcome of the last step.
type fleetWork struct {
	wake   grants.FleetWake
	last   FleetOutcome
	resume *store.StepRow
	lookID string
	fault  string
}

// NewFleetWarden returns a FleetWarden for cfg, with no step running.
func NewFleetWarden(cfg FleetWardenConfig) *FleetWarden {
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &FleetWarden{cfg: cfg, done: make(chan struct{})}
}

// Wake makes wake one of the fleet warden's wakes. A step starts for it under ctx unless a step runs already, in which
// case the wake waits and is merged into the next step. Wakes after Close do nothing.
func (f *FleetWarden) Wake(ctx context.Context, wake grants.FleetWake) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.pending = append(f.pending, wake)
	f.driveLocked(ctx)
}

// driveLocked starts the drive of the fleet when none runs. The caller holds f.mu. The drive runs on a context that the
// caller's cancellation does not end, which Close does.
func (f *FleetWarden) driveLocked(ctx context.Context) {
	if f.managed.restoring {
		return
	}
	if f.cfg.Rulings == nil {
		f.splitMembersLocked(ctx)
	}
	if f.running || (len(f.pending) == 0 && f.resume == nil && f.managed.due == "" && f.managed.failed == nil) {
		return
	}
	f.running = true
	driveCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	f.cancel = cancel
	f.drives.Add(1)
	go f.drive(driveCtx)
}

// drive runs the fleet's steps in turn, one wake's step after another, until no wake waits or the warden is closed.
func (f *FleetWarden) drive(ctx context.Context) {
	defer f.drives.Done()
	for {
		work, ok := f.nextWork()
		if !ok {
			return
		}
		if f.cfg.Rulings != nil {
			f.driveRuling(ctx, work)
		} else {
			f.runWake(ctx, work)
		}
	}
}

// nextWork returns the next wake to start a step for, merged with the wakes that waited, and the outcome of the last step.
// It returns false, and ends the drive, when none waits or the warden is closed.
func (f *FleetWarden) nextWork() (fleetWork, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed && f.resume != nil {
		row := f.resume
		f.resume = nil
		return fleetWork{resume: row}, true
	}
	if !f.closed && (len(f.pending) > 0 || f.managed.due != "") {
		work := fleetWork{last: f.last, lookID: f.managed.due}
		f.managed.due = ""
		if failed := f.managed.failed; failed != nil {
			work.fault = failed.fault
			if work.lookID == "" {
				work.lookID = failed.lookID
			}
			f.pending = append(f.pending, failed.wake)
			f.managed.failed = nil
		}
		work.wake = mergeFleetWakes(f.pending, f.cfg.Now())
		f.pending = nil
		return work, true
	}
	f.running = false
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	return fleetWork{}, false
}

// mergeFleetWakes merges wakes, at least one, into the wake a step starts for: each reason once, every Why line, and the
// time now.
func mergeFleetWakes(wakes []grants.FleetWake, now time.Time) grants.FleetWake {
	merged := grants.FleetWake{At: now}
	seen := make(map[grants.FleetWakeReason]bool)
	var whys []string
	for _, wake := range wakes {
		for _, reason := range wake.Reasons {
			if !seen[reason] {
				seen[reason] = true
				merged.Reasons = append(merged.Reasons, reason)
			}
		}
		if wake.Why != "" {
			whys = append(whys, wake.Why)
		}
	}
	merged.Why = strings.Join(whys, "\n")
	return merged
}

// runWake keeps the observed capacity binding local to the step that saw it.
func (f *FleetWarden) runWake(ctx context.Context, work fleetWork) {
	var step string
	var decision *capacityStep
	var err error
	if f.controlsCapacity() {
		step, decision, err = f.startCapacity(ctx, &work)
	} else {
		step, err = f.start(ctx, work.wake, work.last)
	}
	if err != nil {
		f.cfg.Logger.ErrorContext(ctx, "start fleet warden step", "err", err)
		f.deliveryFailed(ctx, work, err.Error())
		return
	}
	if step == "" { // Superseded look, with no other work.
		return
	}
	row, err := f.await(ctx, step)
	if err != nil {
		if ctx.Err() == nil {
			f.cfg.Logger.ErrorContext(ctx, "wait for fleet warden step", "step", step, "err", err)
			f.deliveryFailed(ctx, work, "could not read step "+step)
		}
		return
	}
	if !f.finish(ctx, row, decision) {
		f.deliveryFailed(ctx, work, "no confirmed ruling for step "+step)
	}
}

// start starts the fleet warden's step for wake and returns the step's id. The step runs on the controller, read-only in
// the warden's home there, under the fleet_warden role, falling back to the host warden and
// then the planner (fleetWardenAgentRole). Its prompt holds the fleet's board as it is read now, the
// notice of the warden that stands with the owner and the faults it reported that the failure ledger still holds, and
// its return is checked against that board.
func (f *FleetWarden) start(ctx context.Context, wake grants.FleetWake, last FleetOutcome) (string, error) {
	return f.startOn(ctx, fleetWork{wake: wake, last: last}, nil)
}

func (f *FleetWarden) startOn(ctx context.Context, work fleetWork, view *fleetView) (string, error) {
	in := FleetWardenPromptInput{Wake: work.wake, Last: work.last}
	if f.cfg.Broker != nil {
		in.Board = f.cfg.Broker.FleetBoard()
	}
	return f.startBoundStep(ctx, in, nil, view)
}

func (f *FleetWarden) startStep(
	ctx context.Context,
	in FleetWardenPromptInput,
	decision *capacityStep,
) (string, error) {
	return f.startBoundStep(ctx, in, decision, nil)
}

func (f *FleetWarden) startBoundStep(
	ctx context.Context,
	in FleetWardenPromptInput,
	decision *capacityStep,
	view *fleetView,
) (string, error) {
	if f.cfg.Steps == nil {
		return "", errors.New("fleet warden steps unavailable")
	}
	if f.cfg.Home == nil {
		return "", errors.New("the fleet warden has no home to run its steps in")
	}
	home, err := f.cfg.Home(ctx)
	if err != nil {
		return "", fmt.Errorf("home of the fleet warden on %s: %w", f.cfg.Controller, err)
	}
	role, err := roles.GetOr(f.cfg.Getenv, fleetWardenAgentRole, wardenAgentRole, wardenAgentFallback)
	if err != nil {
		return "", fmt.Errorf("role of the fleet warden: %w", err)
	}
	in.Home, in.Name = home, f.name()
	if f.cfg.Owner != nil {
		in.Told, in.Standing = f.cfg.Owner.Told(ctx, in.Name)
	}
	if f.cfg.Store != nil {
		in.Reports = wardenReports(ctx, f.cfg.Store, home, in.Name)
	}
	start := StepStart{
		Agent: role.Name, Workspace: home, ReadOnly: true, Task: fleetWardenTask, Host: f.cfg.Controller,
		Unjudged: true, Role: fleetWardenStepRole, Guidance: fleetGuidance(in.Board),
	}
	if cut := snapshotOf(ctx, f.cfg.Broker); cut != nil {
		in.Preview = judgeCut(ctx, cut, "", "", f.cfg.Store, in.Members...)
		start.Guidance = boardGuidance(grants.Board{Waiting: cut.Waiting, Running: cut.Running})
	}
	if promptErr := f.prepareFleetStep(&start, in, decision, view); promptErr != nil {
		return "", promptErr
	}
	start.Guidance.Wake = in.Wake.Why
	step, err := f.cfg.Steps.Start(ctx, start)
	if err != nil {
		if step == "" {
			return "", fmt.Errorf("start fleet warden step: %w", err)
		}
		f.cfg.Logger.WarnContext(ctx, "fleet warden step started with an error", "step", step, "err", err)
	}
	return step, nil
}

// Check presence, including empty strings, after the harness restores omitted fields.
func fleetFields(value json.RawMessage, choice FleetChoice) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return fmt.Errorf("read fleet fields: %w", err)
	}
	if (fields["instance"] != nil && choice != FleetRetire) || (fields["class"] != nil && choice != FleetLaunch) {
		return errors.New("only launch takes class and only retire takes instance")
	}
	if choice != FleetTell && choice != FleetReport && (fields["cause"] != nil || fields["tell"] != nil) {
		return errors.New("only tell and report take cause and tell")
	}
	if fields["cleared"] != nil && (choice == FleetTell || !jsonTrue(fields["cleared"])) {
		return errors.New("use cleared:true only to clear a notice, never with tell")
	}
	return nil
}

// fleetReturnCheck returns the return check of a fleet warden step that read board: a return that is not a choice the
// engine can carry out on board fails the check, with its reason, and the step is sent back to return again.
func fleetReturnCheck(board grants.FleetBoard) func(context.Context, json.RawMessage) []string {
	return func(_ context.Context, value json.RawMessage) []string {
		var ret FleetWardenReturn
		if err := json.Unmarshal(value, &ret); err != nil {
			return []string{"return is not a fleet warden choice: " + err.Error()}
		}
		if err := fleetFields(value, ret.Choice); err != nil {
			return []string{err.Error()}
		}
		if err := CheckFleetWardenReturn(board, ret); err != nil {
			return []string{err.Error()}
		}
		return nil
	}
}

// await waits until step ends, and returns its row.
func (f *FleetWarden) await(ctx context.Context, step string) (store.StepRow, error) {
	sub, err := f.subscribe(ctx, step)
	if err != nil {
		return store.StepRow{}, err
	}
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return store.StepRow{}, fmt.Errorf("wait for fleet warden step %s: %w", step, ctx.Err())
		case <-sub.Ready():
			rows := sub.Take()
			if row, ok := judgeEndRow(rows); ok {
				return row, nil
			}
			if f.cfg.Rulings != nil && len(rows) != 0 {
				f.recoverRuling(ctx, errors.New("fleet judge unavailable: step limited"))
			}
		}
	}
}

// subscribe subscribes to the end of step. A Subscribe that fails is logged and tried again each evidenceSubscribeRetry,
// until ctx ends. A step with no row is returned as the error it is, since nothing will end it.
func (f *FleetWarden) subscribe(ctx context.Context, step string) (*StepSubscription, error) {
	for {
		sub, err := f.cfg.Steps.Subscribe(ctx, []string{step})
		if err == nil {
			return sub, nil
		}
		if errors.Is(err, store.ErrNoStep) {
			return nil, fmt.Errorf("subscribe to fleet warden step %s: %w", step, err)
		}
		f.cfg.Logger.WarnContext(ctx, "subscribe to fleet warden step", "step", step, "err", err)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("subscribe to fleet warden step %s: %w", step, ctx.Err())
		case <-f.cfg.After(evidenceSubscribeRetry):
		}
	}
}

// finish carries out the return of the step that ended as row says, and keeps its outcome for the next step, and sets
// the look its wait asked for. A step that gave no choice keeps no outcome, is logged and is recorded in the failure
// ledger under the cause wardenNoChoiceCause: its return is not a decision the owner makes. A return that says the
// standing notice cleared has the owner alerted of it once, unless its choice is a tell, which replaces or changes that
// notice itself. The step has ended, so its return is carried out even when the warden is closing.
func (f *FleetWarden) finish(ctx context.Context, row store.StepRow, decision *capacityStep) bool {
	ctx = context.WithoutCancel(ctx)
	ret, err := fleetReturnOf(row)
	if decision != nil && err == nil {
		err = decision.validate(json.RawMessage(row.Result))
	}
	if err != nil {
		f.cfg.Logger.ErrorContext(ctx, "fleet warden gave no choice", "err", err)
		words := "the fleet warden gave no choice: " + err.Error()
		if recordErr := f.record(ctx, row, wardenNoChoiceCause, words); recordErr != nil {
			f.cfg.Logger.ErrorContext(
				ctx,
				"record a fleet warden step with no choice",
				"step",
				row.ID,
				"err",
				recordErr,
			)
		}
		f.keep(FleetOutcome{})
		return false
	}
	var note, refused string
	if decision != nil {
		result := f.applyCapacity(ctx, decision, row.ID, ret)
		if !result.current {
			f.cfg.Logger.WarnContext(ctx, "fleet ruling not confirmed", "step", row.ID, "reason", result.refused)
			f.keep(FleetOutcome{Return: ret, Refused: result.refused})
			return result.superseded
		}
		note, refused = result.note, result.refused
	}
	if decision == nil || ret.Choice == FleetTell || ret.Choice == FleetReport {
		var refusal string
		note, refusal = f.carryOut(ctx, row, ret)
		refused += refusal
	}
	f.keepChoice(ctx, ret, note, refused)
	if decision == nil {
		f.lookAfter(ctx, ret.NextLook)
	}
	return true
}

func (f *FleetWarden) finishChoice(ctx context.Context, row store.StepRow, ret FleetWardenReturn) string {
	note, refused := f.carryOut(ctx, row, ret)
	f.keepChoice(ctx, ret, note, refused)
	return refused
}

func (f *FleetWarden) keepChoice(ctx context.Context, ret FleetWardenReturn, note, refused string) {
	if ret.Cleared && ret.Choice != FleetTell {
		text := wardenClearText(ret.Reason, f.noticeBoard())
		note = strings.TrimPrefix(note+"; "+wardenClearOutcome(f.cfg.Owner.Clear(ctx, f.name(), text)), "; ")
	}
	f.cfg.Logger.InfoContext(ctx, "fleet warden choice carried out",
		"choice", ret.Choice, "refused", refused, "note", note)
	f.keep(FleetOutcome{Return: ret, Refused: refused, Note: note})
}

func (f *FleetWarden) noticeBoard() string {
	board := f.cfg.Broker.FleetBoard()
	if f.controlsCapacity() || f.cfg.ObserveOnly {
		return capacityDemand(board)
	}
	return fleetBoardText(board)
}

// name returns the fleet warden's name, which keys its notice with the owner and heads the sign of each fault it
// reports.
func (f *FleetWarden) name() string {
	return FleetWardenName(f.cfg.Controller)
}

// record records a fault of cause, in words, in the failure ledger, for the step that ended as row says, with the
// fleet's board as its key lines, and returns the ledger's error.
func (f *FleetWarden) record(ctx context.Context, row store.StepRow, cause, words string) error {
	rec := wardenFault(f.name(), row, cause, words, f.noticeBoard())
	if err := f.cfg.Store.RecordFailure(ctx, rec, f.cfg.Now()); err != nil {
		return fmt.Errorf("record fault %q of the fleet warden: %w", cause, err)
	}
	return nil
}

// fleetReturnOf returns the choice a fleet warden step returned, from the row that ended it. A step that did not end done,
// or whose return does not read, gave no choice, and the error says why.
func fleetReturnOf(row store.StepRow) (FleetWardenReturn, error) {
	if row.End != stepLoopEndDone {
		ended := row.End
		if row.Reason != "" {
			ended += ": " + row.Reason
		}
		return FleetWardenReturn{}, fmt.Errorf("its step ended %s", ended)
	}
	var ret FleetWardenReturn
	if err := json.Unmarshal([]byte(row.Result), &ret); err != nil {
		return FleetWardenReturn{}, fmt.Errorf("its return did not read: %w", err)
	}
	return ret, nil
}

// keep keeps outcome as the outcome of the fleet's last step, which the next step's prompt holds.
func (f *FleetWarden) keep(outcome FleetOutcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = outcome
}

func (f *FleetWarden) legacyEffectsDisabled() bool {
	return f.cfg.ObserveOnly || f.controlsCapacity()
}

// carryOut carries out the choice ret, which the step that ended as row says returned. It returns the engine's note of
// a choice it carried out, which says whether a tell alerted the owner and whether a report was recorded, and why the
// engine refused the choice, or "" when it carried it out.
func (f *FleetWarden) carryOut(ctx context.Context, row store.StepRow, ret FleetWardenReturn) (note, refused string) {
	// Check even a returned row that bypassed the step schema.
	if f.legacyEffectsDisabled() && (ret.Choice == FleetLaunch || ret.Choice == FleetRetire) {
		return "", "legacy fleet effects disabled; private capacity ruling required"
	}
	switch ret.Choice {
	case FleetLaunch:
		return "", f.launch(ctx, ret.Class)
	case FleetRetire:
		return "", f.retire(ctx, ret.Instance)
	case FleetWait:
		return "", ""
	case FleetTell:
		text := wardenNoticeText(ret.Tell, f.noticeBoard())
		return wardenTellOutcome(f.cfg.Owner.Tell(ctx, f.name(), noticeCause(ret.Cause), text), ret.Cause), ""
	case FleetReport:
		err := f.record(ctx, row, ret.Cause, ret.Tell)
		if err != nil && f.cfg.Rulings != nil {
			return "", err.Error()
		}
		return wardenReportOutcome(ret.Cause, err), ""
	}
	return "", fmt.Sprintf("choice %q is not one of launch, retire, wait, tell, report", ret.Choice)
}

// launch carries out a launch of the class named name, and returns why it was refused, or "" when it was started. The
// class's list is read first. The launch is refused when the class's machines up or launching, those the list names and
// those launched and not yet ended, already reach its most. A started launch is recorded as launching under a placeholder
// named for its session, and runs its class's launch argv on the launcher under a holder with the class's limit. Its end
// is judged by watchLaunch.
func (f *FleetWarden) launch(ctx context.Context, name string) string {
	class, ok := classNamed(f.cfg.Broker.Status().Classes, name)
	if !ok {
		return fmt.Sprintf("launch refused: class %s is not a launched class", name)
	}
	host, err := f.cfg.Hosts.Host(class.Launcher)
	if err != nil {
		return fmt.Sprintf("launch refused: launcher %s: %v", class.Launcher, err)
	}
	if err = f.reconcile(ctx, class); err != nil {
		return fmt.Sprintf("launch refused: the list of class %s did not read: %v", class.Name, err)
	}
	if up := fleetClassUp(f.cfg.Broker.FleetBoard(), class.Name); up >= class.Most {
		return fmt.Sprintf("launch refused: class %s has %d machines up or launching, and its most is %d",
			class.Name, up, class.Most)
	}
	id, err := newSessionID()
	if err != nil {
		return fmt.Sprintf("launch refused: %v", err)
	}
	launch := fleetLaunch{class: class, session: class.Name + "-launch-" + id[:16], host: host, listed: f.cfg.Now()}
	if launch.dir, err = host.SessionDir(filepath.Join(f.cfg.LaunchDir, fleetHoldersName), launch.session); err != nil {
		return fmt.Sprintf("launch refused: the holder of a launch of class %s: %v", class.Name, err)
	}
	err = f.cfg.Store.PutFleetHost(ctx, store.FleetHost{
		Name: launch.session, Class: class.Name, State: store.FleetHostLaunching, Listed: launch.listed,
	})
	if err != nil {
		return fmt.Sprintf("launch refused: record the launch of class %s: %v", class.Name, err)
	}
	if err = f.recordStored(ctx, class); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "record the launch of class", "class", class.Name, "err", err)
	}
	// A launch the warden's shutdown reaches is left to start, so the holder it starts is judged or re-adopted, not lost.
	held, err := host.Launch(context.WithoutCancel(ctx), hostexec.Launch{
		StateDir: f.cfg.LaunchDir, Session: launch.session, Path: class.Launch[0], Args: class.Launch[1:],
		Limit: class.Limit, Tail: gateTailDefault,
	})
	if err != nil {
		f.launchFailed(ctx, launch, err)
		return ""
	}
	f.watchLaunch(ctx, launch, held)
	return ""
}

// launchFailed ends a launch that did not start: its placeholder is marked gone, the broker is given the instances
// without it, and the Warden is woken with why the launch failed as its last line.
func (f *FleetWarden) launchFailed(ctx context.Context, launch fleetLaunch, cause error) {
	f.markGone(ctx, launch)
	if err := f.recordStored(ctx, launch.class); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "record the failed launch of class", "class", launch.class.Name, "err", err)
	}
	f.cfg.Broker.LaunchEnded(launch.class.Name, false, redact.Text(cause.Error()))
}

// retire carries out a retire of the instance named instance: the class's retire argv runs on its launcher with the
// instance's name last, and the instance then goes through the lost-machine path, so its runs queue again. A retire whose
// argv fails is refused, and the instance is left as it was.
func (f *FleetWarden) retire(ctx context.Context, instance string) string {
	board := f.cfg.Broker.FleetBoard()
	i := slices.IndexFunc(board.Machines, func(m grants.FleetBoardMachine) bool { return m.Name == instance })
	if i < 0 || board.Machines[i].Class == "" {
		return fmt.Sprintf("retire refused: %s is not an instance of a launched class", instance)
	}
	class, ok := classNamed(f.cfg.Broker.Status().Classes, board.Machines[i].Class)
	if !ok {
		return fmt.Sprintf("retire refused: class %s is not a launched class", board.Machines[i].Class)
	}
	host, err := f.cfg.Hosts.Host(class.Launcher)
	if err != nil {
		return fmt.Sprintf("retire refused: launcher %s: %v", class.Launcher, err)
	}
	argv := append(slices.Clone(class.Retire), instance)
	if _, err = host.Command(ctx, hostexec.CommandCall{Argv: argv}); err != nil {
		return fmt.Sprintf("retire refused: %v", err)
	}
	if err = f.cfg.Loss.MachineGone(ctx, instance, "retired by the fleet warden"); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "retired machine through the lost-machine path", "machine", instance, "err", err)
	}
	return ""
}

// watchLaunch waits for the launch, whose holder is held, to end, and judges its end (see launchEnded). A launch the
// warden is closed before it ends is detached, so it runs on under its holder, and Resume takes it up again. A watch
// starts only while the warden is open, and Close waits for it.
func (f *FleetWarden) watchLaunch(ctx context.Context, launch fleetLaunch, held hostexec.Held) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		if err := held.Detach(); err != nil {
			f.cfg.Logger.ErrorContext(ctx, "detach launch", "session", launch.session, "err", err)
		}
		return
	}
	f.watches.Add(1)
	f.mu.Unlock()
	go f.watch(context.WithoutCancel(ctx), launch, held)
}

// watch is the goroutine of watchLaunch: it waits for the holder's child to end, or for Close, which detaches it.
func (f *FleetWarden) watch(ctx context.Context, launch fleetLaunch, held hostexec.Held) {
	defer f.watches.Done()
	waited := make(chan error, 1)
	go func() { waited <- held.Wait() }()
	select {
	case <-f.done:
		if err := held.Detach(); err != nil {
			f.cfg.Logger.ErrorContext(ctx, "detach launch", "session", launch.session, "err", err)
		}
	case err := <-waited:
		if err != nil {
			f.cfg.Logger.InfoContext(ctx, "launch's holder reported how its child ended", "session", launch.session,
				"err", err)
		}
		f.launchEnded(ctx, launch)
	}
}

// launchEnded judges the end of the launch. Its holder's exit record gives the new machine's name, the last stdout line,
// and the launch's last lines, and the holder's directory is cleared once the record is read. The launch's placeholder is
// marked gone. A launch that exits 0 is listed, and it is ok only when the list names the machine its last stdout line
// names, so that machine is recorded live. The Warden is woken with the launch's end and its last lines, after the fleet
// is recorded.
func (f *FleetWarden) launchEnded(ctx context.Context, launch fleetLaunch) {
	if launch.class.Name == f.cfg.ManagedClass {
		// An old name or exit record cannot establish causal coverage. Keep
		// both the reservation and its evidence for private reconciliation.
		f.cfg.Broker.LaunchEnded(launch.class.Name, false, "legacy launch requires provider confirmation")
		return
	}
	exit, recorded := launch.host.ExitRecord(launch.dir)
	if err := launch.host.Clear(ctx, launch.dir); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "clear launch holder", "session", launch.session, "err", err)
	}
	f.markGone(ctx, launch)
	name := lastNonEmptyLine(exit.Stdout)
	ok := false
	if recorded && exit.Code == 0 {
		if err := f.reconcile(ctx, launch.class); err != nil {
			f.cfg.Logger.ErrorContext(
				ctx,
				"list machines of class after its launch",
				"class",
				launch.class.Name,
				"err",
				err,
			)
		}
		ok = name != "" && f.isLive(ctx, launch.class, name)
	} else if err := f.recordStored(ctx, launch.class); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "record the ended launch of class", "class", launch.class.Name, "err", err)
	}
	lines := "its launch left no exit record"
	if recorded {
		lines = fleetLastLines(exit)
	}
	f.cfg.Broker.LaunchEnded(launch.class.Name, ok, lines)
}

// isLive reports whether the store holds the machine named name as live of class.
func (f *FleetWarden) isLive(ctx context.Context, class hosts.Class, name string) bool {
	rows, err := f.cfg.Store.FleetHosts(ctx)
	if err != nil {
		f.cfg.Logger.ErrorContext(ctx, "read fleet hosts of class", "class", class.Name, "err", err)
		return false
	}
	return slices.ContainsFunc(rows, func(row store.FleetHost) bool {
		return row.Name == name && row.Class == class.Name && row.State == store.FleetHostLive
	})
}

// markGone marks the placeholder of the launch gone in the store. A failure is logged, since the launch has ended either way.
func (f *FleetWarden) markGone(ctx context.Context, launch fleetLaunch) {
	if err := f.cfg.Store.SetFleetHostState(ctx, launch.session, store.FleetHostGone, launch.listed); err != nil {
		f.cfg.Logger.ErrorContext(ctx, "mark launch gone", "session", launch.session, "err", err)
	}
}

// Resume takes up the launches a previous orreryd left running: each launching fleet host of a launched class is attached
// to its holder, and its end is judged as launchEnded judges it. A launch whose holder is gone is judged at once, from the
// record its holder left, if any. Each launch that cannot be attached is reported, and the rest are taken up.
func (f *FleetWarden) Resume(ctx context.Context) error {
	if f.cfg.Rulings != nil {
		if err := f.resumeRuling(ctx); err != nil {
			return err
		}
		if f.cfg.Store == nil || f.cfg.Broker == nil || f.cfg.Hosts == nil {
			return nil
		}
	}
	if f.controlsCapacity() {
		var legacyErr error
		if f.cfg.ManagedClass != "" {
			legacyErr = f.resumeLaunches(ctx)
		}
		return errors.Join(legacyErr, f.resumeCapacity(ctx))
	}
	return f.resumeLaunches(ctx)
}

func (f *FleetWarden) resumeLaunches(ctx context.Context) error {
	rows, readErr := f.cfg.Store.FleetHosts(ctx)
	if readErr != nil {
		return fmt.Errorf("resume fleet launches: %w", readErr)
	}
	var errs []error
	for _, row := range rows {
		if row.State != store.FleetHostLaunching {
			continue
		}
		class, ok := classNamed(f.cfg.Broker.Status().Classes, row.Class)
		if !ok || !class.Launched() {
			continue
		}
		host, err := f.cfg.Hosts.Host(class.Launcher)
		if err != nil {
			errs = append(errs, fmt.Errorf("resume launch %s: launcher %s: %w", row.Name, class.Launcher, err))
			continue
		}
		dir, err := host.SessionDir(filepath.Join(f.cfg.LaunchDir, fleetHoldersName), row.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("resume launch %s: %w", row.Name, err))
			continue
		}
		launch := fleetLaunch{class: class, session: row.Name, host: host, dir: dir, listed: row.Listed}
		held, err := host.Reattach(ctx, dir, "")
		switch {
		case errors.Is(err, hostexec.ErrGone):
			f.launchEnded(ctx, launch)
		case err != nil:
			errs = append(errs, fmt.Errorf("resume launch %s: %w", row.Name, err))
		default:
			f.watchLaunch(ctx, launch, held)
		}
	}
	return errors.Join(errs...)
}

// lookAfter makes the next look of the fleet nextLook seconds from now: a look wakes the Warden with the next look. A
// later return's look replaces this one, so only the newest look fires.
func (f *FleetWarden) lookAfter(ctx context.Context, nextLook int) {
	f.mu.Lock()
	f.look++
	gen := f.look
	f.mu.Unlock()
	after := time.Duration(min(int64(nextLook), wardenMaxCheckSeconds)) * time.Second
	ch := f.cfg.After(after)
	go func() {
		select {
		case <-f.done:
			return
		case <-ch:
		}
		f.lookFired(ctx, gen)
	}()
}

// lookFired wakes the Warden for the look of generation gen, unless a later look replaced it or the warden is closed.
func (f *FleetWarden) lookFired(ctx context.Context, gen uint64) {
	f.mu.Lock()
	current := gen == f.look && !f.closed
	f.mu.Unlock()
	if !current {
		return
	}
	f.Wake(ctx, grants.FleetWake{
		Reasons: []grants.FleetWakeReason{fleetLookReason},
		Why:     "the look the last step asked for",
		At:      f.cfg.Now(),
	})
}

// Close stops the warden, so that no wake starts a step after it. A step still running is left under way, and a launch
// still running is detached so it runs on under its holder for Resume to take up. Close waits for the work that is past
// its end.
func (f *FleetWarden) Close() {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.done)
		if f.memberCancel != nil {
			f.memberCancel()
		}
		if f.cancel != nil {
			f.cancel()
		}
	}
	f.mu.Unlock()
	f.drives.Wait()
	f.watches.Wait()
}

// reconcile lists class and records what the list read, as Reconciler does.
func (f *FleetWarden) reconcile(ctx context.Context, class hosts.Class) error {
	return Reconciler{
		Lister: LauncherLister{Hosts: f.cfg.Hosts}, Store: f.cfg.Store, Broker: f.cfg.Broker, Now: f.cfg.Now,
	}.Reconcile(ctx, class)
}

// recordStored records the fleet hosts the store holds of class as the broker's instances of it, the live and the
// launching ones, without a list. It is how a launch's placeholder and its end reach the board.
func (f *FleetWarden) recordStored(ctx context.Context, class hosts.Class) error {
	rows, err := f.cfg.Store.FleetHosts(ctx)
	if err != nil {
		return fmt.Errorf("read fleet hosts of class %s: %w", class.Name, err)
	}
	var instances []grants.FleetInstance
	for _, row := range rows {
		if row.Class == class.Name && (row.State == store.FleetHostLive || row.State == store.FleetHostLaunching) {
			instances = append(instances, fleetInstanceOf(row, row.State))
		}
	}
	f.cfg.Broker.SetInstances(class.Name, instances, "")
	return nil
}

// fleetClassUp returns how many machines of the class named name the board counts up or launching.
func fleetClassUp(board grants.FleetBoard, name string) int {
	for _, class := range board.Classes {
		if class.Name == name {
			return class.Live + class.Launching
		}
	}
	return 0
}

// fleetLastLines returns the last lines of a launch's output, the last of its stdout then of its stderr, each of its
// streams redacted, so nothing a launcher printed that holds a credential reaches the Warden.
func fleetLastLines(exit hostexec.Exit) string {
	var lines []string
	for _, tail := range []string{
		gateRedactTail(exit.Stdout, gateTailDefault), gateRedactTail(exit.Stderr, gateTailDefault),
	} {
		all := nonEmptyLines(tail)
		lines = append(lines, all[max(0, len(all)-fleetLastLineCount):]...)
	}
	return strings.Join(lines, "\n")
}

// nonEmptyLines returns the lines of text that hold anything but space, trimmed.
func nonEmptyLines(text string) []string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

// lastNonEmptyLine returns the last line of text that holds anything but space, trimmed, and "" when none does.
func lastNonEmptyLine(text string) string {
	lines := nonEmptyLines(text)
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

func (f *FleetWarden) prepareFleetStep(
	start *StepStart,
	in FleetWardenPromptInput,
	decision *capacityStep,
	view *fleetView,
) error {
	if decision == nil && f.cfg.ObserveOnly {
		decision = &capacityStep{choices: []FleetChoice{FleetWait, FleetTell, FleetReport},
			facts: "Observation only: private capacity authority and serialized provider guard not confirmed.\n"}
	}
	switch {
	case len(in.Members) > 0:
		return memberStep(start, in)
	case view != nil:
		if promptErr := f.rulingPrompt(start, in, view); promptErr != nil {
			return promptErr
		}
	case decision != nil:
		start.Prompt = decision.prompt(in)
		start.Schema, start.ReturnCheck = decision.schema(), decision.check
	default:
		start.Prompt = FleetWardenPrompt(in)
		start.Schema, start.ReturnCheck = fleetWardenSchema, fleetReturnCheck(in.Board)
	}
	return nil
}

// A notice may only be explicitly cleared, never implicitly contradicted.
func jsonTrue(raw json.RawMessage) bool {
	var b bool
	return json.Unmarshal(raw, &b) == nil && b
}
