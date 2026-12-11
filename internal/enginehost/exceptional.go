package enginehost

import (
	"context"
	"errors"
	"fmt"
	"time"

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
// another host, ExceptionalSendBack sends its task back, and ExceptionalStop ends a command run as stopped.
type ExceptionalChoice string

// The choices made on an exceptional run.
const (
	ExceptionalLetRun   ExceptionalChoice = "let_run"
	ExceptionalRerun    ExceptionalChoice = "rerun"
	ExceptionalMove     ExceptionalChoice = "move"
	ExceptionalSendBack ExceptionalChoice = "send_back"
	ExceptionalStop     ExceptionalChoice = "stop"
)

// ExceptionalRun is a run that has passed one of its exceptional points, as the planner is asked about it. Host is the
// host it runs on, and Run is its entry on that host's board. Purpose says what the run is for. History holds the past
// runs of its command, newest first, and HistoryErr says why the history was not read. Newest is the newest line the run
// has printed. KeyLines are the lines of its output that name what it is doing. Load is the load of its host, and LoadErr
// says why the load could not be read. AttachWait is the wait of a re-adopted gate whose holder holds its lock and has not
// answered, as its follow reports it. Choices are the choices the ruling may make, and only those are carried out.
type ExceptionalRun struct {
	Host       string
	Run        grants.BoardRun
	Purpose    string
	History    []store.ProcessRun
	HistoryErr string
	Newest     string
	KeyLines   []string
	Load       node.Load
	LoadErr    string
	AttachWait hostexec.AttachWait
	Choices    []ExceptionalChoice
}

// ExceptionalTasks carries out the ruling on an exceptional run. Exceptional asks the planner what to do with run and
// carries out the ruling it returns, and it returns an error when the ruling cannot be carried out. *build.Runner
// satisfies it.
type ExceptionalTasks interface {
	Exceptional(ctx context.Context, run ExceptionalRun) error
}

// exceptionalHistoryRuns is how many past runs of its command a run's history holds: the newest that many.
const exceptionalHistoryRuns = 10

// errNoExceptionalTasks is what the warden logs for a run with a task when it has no Tasks to hand the run to.
var errNoExceptionalTasks = errors.New("no tasks carry out the ruling on an exceptional run with a task")

// exceptionalMarked reports whether the exceptional-run watch has marked run: it passed its failure or its disaster point.
func exceptionalMarked(run grants.BoardRun) bool {
	return run.Mark == grants.MarkFailure || run.Mark == grants.MarkDisaster
}

// ruledRuns returns the runs of board the warden rules itself: each marked run with no task, in board order.
func ruledRuns(board grants.Board) []grants.BoardRun {
	var runs []grants.BoardRun
	for _, run := range board.Running {
		if exceptionalMarked(run) && run.Task == "" {
			runs = append(runs, run)
		}
	}
	return runs
}

// exceptionalChoices returns the choices a ruling on run may make: let_run, rerun and move, with send_back for a run with
// a task. A release step may only let_run or rerun. A command run may only let_run or stop.
func exceptionalChoices(run grants.BoardRun) []ExceptionalChoice {
	if run.Kind == grants.KindCommand {
		return []ExceptionalChoice{ExceptionalLetRun, ExceptionalStop}
	}
	if releaseStepArgv(run.Command) {
		return []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun}
	}
	choices := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove}
	if run.Task != "" {
		choices = append(choices, ExceptionalSendBack)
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

// exceptionalRun builds the ExceptionalRun of run on host, read from in: its purpose, its command's history, the newest
// line and key lines it has printed, the attach wait of its gate's holder, and the load of host.
func (w *Warden) exceptionalRun(
	ctx context.Context, host string, in WardenPromptInput, run grants.BoardRun,
) ExceptionalRun {
	ex := ExceptionalRun{
		Host: host, Run: run, Purpose: exceptionalPurpose(run), Load: in.Load, LoadErr: in.LoadErr,
		Choices: exceptionalChoices(run),
	}
	ex.History, ex.HistoryErr = w.history(ctx, run)
	live := w.liveRun(ctx, run.Grant)
	ex.Newest, ex.KeyLines = live.Newest, live.KeyLines
	ex.AttachWait = live.AttachWait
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

// handExceptional hands each marked run of in's board that names a task to the task's orchestrator, which rules on it
// before the drive goes on. A run with a task and no Tasks to hand it to is logged, and is ruled by no one.
func (w *Warden) handExceptional(ctx context.Context, host string, in WardenPromptInput) {
	for _, run := range in.Board.Running {
		if !exceptionalMarked(run) || run.Task == "" {
			continue
		}
		if w.cfg.Tasks == nil {
			w.logFailure(ctx, errNoExceptionalTasks, "hand exceptional run to its task",
				"host", host, "grant", run.Grant, "task", run.Task)
			continue
		}
		ex := w.exceptionalRun(ctx, host, in, run)
		if err := w.cfg.Tasks.Exceptional(ctx, ex); err != nil {
			w.logFailure(ctx, err, "hand exceptional run to its task",
				"host", host, "grant", run.Grant, "task", run.Task)
		}
	}
}

// ruledExceptional returns the runs of in's board the warden rules, each built as its ruling reads it.
func (w *Warden) ruledExceptional(ctx context.Context, host string, in WardenPromptInput) []ExceptionalRun {
	ruled := ruledRuns(in.Board)
	runs := make([]ExceptionalRun, 0, len(ruled))
	for _, run := range ruled {
		runs = append(runs, w.exceptionalRun(ctx, host, in, run))
	}
	return runs
}
