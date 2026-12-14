package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// RunControl is the part of the grant broker that carries out the rulings on exceptional runs: StopRun ends or moves a
// granted run, and LookAgain asks the watch to look at a run again later. *grants.Broker satisfies it.
type RunControl interface {
	StopRun(grants.RunStop) error
	LookAgain(grant string, after time.Duration) error
}

// ExceptionalChoice is what the owner or the planner decides to do with a run that has passed an exceptional point.
// ExceptionalLetRun lets the run go on. ExceptionalRerun reruns it on its own host, ExceptionalMove reruns it on
// another host, and ExceptionalStop ends it as stopped, with no rerun.
type ExceptionalChoice string

// The choices made on an exceptional run.
const (
	ExceptionalLetRun   ExceptionalChoice = "let_run"
	ExceptionalRerun    ExceptionalChoice = "rerun"
	ExceptionalMove     ExceptionalChoice = "move"
	ExceptionalStop     ExceptionalChoice = "stop"
	ExceptionalHandoff  ExceptionalChoice = "handoff"
	ExceptionalRecovery ExceptionalChoice = "fleet_recovery"
)

// ExceptionalRun is a run that has passed one of its exceptional points, as the planner is asked about it. Host is the
// host it runs on, and Run is its entry on that host's board. Purpose says what the run is for. History holds the past
// runs of its command, newest first, and HistoryErr says why the history was not read. Newest is the newest line the run
// has printed. KeyLines are the lines of its output that name what it is doing. Load is the load of its host, and LoadErr
// says why the load could not be read. AttachWait is the wait of a re-adopted gate whose holder holds its lock and has not
// answered, as its follow reports it. Pulse is the pulse of the run's live file, nil when it holds none. Choices are the
// choices the ruling may make, and only those are carried out. Woken is what the run was woken for in the wake that hands
// it to its ruling, as a WokenRun holds it. Rulings are the earlier rulings made on the run's grant, newest first, as many
// as the prompt shows, RulingsMore how many more rulings the grant has, and RulingsErr says why they were not read. Hangs
// are the open hang items of the run's repository, and HangsErr says why they were not read.
type ExceptionalRun struct {
	Preview     *JudgePreview `json:"preview,omitempty"`
	Process     *fleet.ProcessEvidence
	Host        string
	Run         grants.BoardRun
	Purpose     string
	History     []store.ProcessRun
	HistoryErr  string
	Newest      string
	KeyLines    []string
	Load        node.Load
	LoadErr     string
	AttachWait  hostexec.AttachWait
	Pulse       *hostexec.Pulse
	Choices     []ExceptionalChoice
	Woken       []grants.WokenRun
	Rulings     []store.RunRuling
	RulingsMore int
	RulingsErr  string
	Hangs       store.HangSlice
	HangsErr    string
}

// ExceptionalTasks carries out the ruling on an exceptional run. Exceptional asks the planner what to do with run and
// carries out the ruling it returns, and it returns an error when the ruling cannot be carried out. *build.Runner
// satisfies it.
type ExceptionalTasks interface {
	Exceptional(ctx context.Context, run ExceptionalRun) error
}

// exceptionalHistoryRuns is how many past runs of its command a run's history holds: the newest that many.
const exceptionalHistoryRuns = 10

// exceptionalRulingsShown is how many earlier rulings on a run its ruling reads: the newest that many.
const exceptionalRulingsShown = 5

// exceptionalHangsShown is how many open hang items of a run's repository its ruling reads: the newest occurrences that
// many.
const exceptionalHangsShown = 10

// errNoExceptionalTasks is what the warden logs for a run with a task when it has no Tasks to hand the run to.
var errNoExceptionalTasks = errors.New("no tasks carry out the ruling on an exceptional run with a task")

// runOnBoard returns the run of board with grant, and whether board holds one.
func runOnBoard(board grants.Board, grant string) (grants.BoardRun, bool) {
	i := slices.IndexFunc(board.Running, func(run grants.BoardRun) bool { return run.Grant == grant })
	if i < 0 {
		return grants.BoardRun{}, false
	}
	return board.Running[i], true
}

// namedRuns returns the runs of board that wake rules on, each once and in the order wake names them. A run the wake
// names is ruled while it is on board, whether or not a mark stands on it, except that a run named for a stall is ruled
// only while it is still stalled, since its stall may have ended before its ruling began. A run that is gone from board
// is skipped. A run no wake names is not ruled.
func namedRuns(board grants.Board, wake grants.WardenWake) []grants.BoardRun {
	var runs []grants.BoardRun
	seen := make(map[string]bool, len(wake.Runs))
	for _, woken := range wake.Runs {
		if seen[woken.Grant] {
			continue
		}
		run, ok := runOnBoard(board, woken.Grant)
		if !ok || (woken.For == grants.WakeForStall && !run.Stalled) {
			continue
		}
		seen[woken.Grant] = true
		runs = append(runs, run)
	}
	return runs
}

// ruledRuns returns the runs the warden rules itself for wake: the runs namedRuns gives that have no task.
func ruledRuns(board grants.Board, wake grants.WardenWake) []grants.BoardRun {
	return slices.DeleteFunc(namedRuns(board, wake), func(run grants.BoardRun) bool { return run.Task != "" })
}

// taskRuns returns the runs wake hands to their tasks' orchestrators: the runs namedRuns gives that have a task.
func taskRuns(board grants.Board, wake grants.WardenWake) []grants.BoardRun {
	return slices.DeleteFunc(namedRuns(board, wake), func(run grants.BoardRun) bool { return run.Task == "" })
}

// wokenBy returns the WokenRuns wake names for grant, in the order wake names them.
func wokenBy(wake grants.WardenWake, grant string) []grants.WokenRun {
	var woken []grants.WokenRun
	for _, run := range wake.Runs {
		if run.Grant == grant {
			woken = append(woken, run)
		}
	}
	return woken
}

// exceptionalChoices returns the choices a ruling on run may make. A release step may only let_run or rerun. A command
// run may only let_run or stop. A run with a task, and a node check with no task, may let_run, rerun, move or stop. A
// capture or a step gate with no task may let_run, rerun or move, since neither a task's try nor a node check can end
// with a stop of it.
func exceptionalChoices(run grants.BoardRun) []ExceptionalChoice {
	if run.Kind == grants.KindCommand {
		return []ExceptionalChoice{ExceptionalLetRun, ExceptionalStop}
	}
	if releaseStepArgv(run.Command) {
		return []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun}
	}
	choices := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove}
	if run.Task != "" || run.Kind == grants.KindNodeCheck {
		choices = append(choices, ExceptionalStop)
	}
	return choices
}

// exceptionalPurpose returns what run is for, naming its kind, its epic, its task and its ref, and saying it is a release
// step when its command is one.
func exceptionalPurpose(run grants.BoardRun) string {
	purpose := fmt.Sprintf("kind %s, epic %s, task %s, ref %s",
		orNone(string(run.Kind)), orNone(run.Epic), orNone(run.Task), orNone(run.Ref))
	if releaseStepArgv(run.Command) {
		purpose = "a release step: " + purpose
	}
	return purpose
}

// orNone returns s, or "none" when s is empty.
func orNone(s string) string {
	if s == "" {
		return epicReasonNone
	}
	return s
}

// exceptionalRun builds the ExceptionalRun of run on host, read from in, for wake: its purpose, its command's history,
// the newest line and key lines it has printed, the attach wait of its gate's holder, the load of host, and the wakes
// wake names for run.
func (w *Warden) exceptionalRun(
	ctx context.Context, host string, in WardenPromptInput, run grants.BoardRun, wake grants.WardenWake,
) ExceptionalRun {
	ex := ExceptionalRun{
		Host: host, Run: run, Purpose: exceptionalPurpose(run), Load: in.Load, LoadErr: in.LoadErr,
		Choices: exceptionalChoices(run), Woken: wokenBy(wake, run.Grant),
	}
	ex.History, ex.HistoryErr = w.history(ctx, run)
	ex.Rulings, ex.RulingsMore, ex.RulingsErr = w.rulings(ctx, run.Grant)
	ex.Hangs, ex.HangsErr = w.hangs(ctx, run.Project)
	live := w.liveRun(ctx, run.Grant)
	ex.Newest, ex.KeyLines = live.Newest, live.KeyLines
	ex.AttachWait = live.AttachWait
	ex.Pulse = live.Pulse
	return ex
}

// history reads the newest exceptionalHistoryRuns runs of run's command in its project, the repository process runs are
// recorded under (a task's run has its worktree as its Repository, which no process run names). When the store cannot
// read them, it returns no runs and says why.
func (w *Warden) history(ctx context.Context, run grants.BoardRun) ([]store.ProcessRun, string) {
	key := store.CommandKey(run.Command, run.Workspace)
	runs, err := w.cfg.Store.CommandRuns(ctx, run.Project, key, exceptionalHistoryRuns)
	if err != nil {
		return nil, err.Error()
	}
	return runs, ""
}

// rulings reads the rulings made on grant, newest first, and returns the newest exceptionalRulingsShown of them and how
// many more the grant has. When the store cannot read them, it returns no rulings and says why.
func (w *Warden) rulings(ctx context.Context, grant string) ([]store.RunRuling, int, string) {
	rulings, err := w.cfg.Store.RunRulings(ctx, grant)
	if err != nil {
		return nil, 0, err.Error()
	}
	if len(rulings) <= exceptionalRulingsShown {
		return rulings, 0, ""
	}
	return rulings[:exceptionalRulingsShown], len(rulings) - exceptionalRulingsShown, ""
}

// hangs reads the open hang items of repository, the newest exceptionalHangsShown of them with the counts the ruling's
// text needs. When the store cannot read them, it returns no items and says why.
func (w *Warden) hangs(ctx context.Context, repository string) (store.HangSlice, string) {
	hangs, err := w.cfg.Store.KnownHangs(ctx, repository, exceptionalHangsShown)
	if err != nil {
		return store.HangSlice{}, err.Error()
	}
	return hangs, ""
}

// liveRun returns the live run that holds grant. A run that is not live, and a warden with no live runs to read, give the
// zero LiveRun.
func (w *Warden) liveRun(ctx context.Context, grant string) LiveRun {
	if w.cfg.Live == nil {
		return LiveRun{}
	}
	live, ok := w.cfg.Live.Live(ctx, grant)
	if !ok {
		return LiveRun{}
	}
	return live
}

// handExceptional hands each run of wake that names a task to the task's orchestrator, which rules on it before the
// drive goes on (see taskRuns). A run with a task and no Tasks to hand it to is logged, and is ruled by no one.
func (w *Warden) handExceptional(ctx context.Context, host string, in WardenPromptInput, wake grants.WardenWake) {
	cut := snapshotOf(ctx, w.cfg.Broker)
	for _, run := range taskRuns(in.Board, wake) {
		if w.cfg.Tasks == nil {
			w.logFailure(ctx, errNoExceptionalTasks, "hand exceptional run to its task",
				"host", host, "grant", run.Grant, "task", run.Task)
			continue
		}
		ex := w.exceptionalRun(ctx, host, in, run, wake)
		machine := run.Machine
		if machine == "" {
			machine = host
		}
		ex.Preview = WatchdogPreview(ctx, cut, machine, run.Grant)
		if err := w.taskRuling(ctx, ex); err != nil {
			w.logFailure(ctx, err, "hand exceptional run to its task",
				"host", host, "grant", run.Grant, "task", run.Task)
		}
	}
}

// ruledExceptional returns the runs wake leaves to the warden, each built as its ruling reads it (see ruledRuns).
func (w *Warden) ruledExceptional(
	ctx context.Context, host string, in WardenPromptInput, wake grants.WardenWake,
) []ExceptionalRun {
	ruled := ruledRuns(in.Board, wake)
	runs := make([]ExceptionalRun, 0, len(ruled))
	for _, run := range ruled {
		ex := w.exceptionalRun(ctx, host, in, run, wake)
		ex.OfferFleet(ctx, w.cfg.Fleet, in.Board.At)
		runs = append(runs, ex)
	}
	return runs
}

func (w *Warden) taskRuling(ctx context.Context, run ExceptionalRun) error {
	if live, ok := w.cfg.Live.(*LiveRuns); ok && live != nil {
		defer live.handoff(run.Run.Grant)()
	}
	if err := w.cfg.Tasks.Exceptional(ctx, run); err != nil {
		return fmt.Errorf("task ruling: %w", err)
	}
	return nil
}
