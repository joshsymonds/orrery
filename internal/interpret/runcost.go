package interpret

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// recordSlowdowns lists the slowdowns of epic at revision, the revision its review freezes at (slowdownsAt), and stores the
// list for the review when it is not empty. A list that is empty stores nothing.
func (r *Runner) recordSlowdowns(ctx context.Context, epic store.ChangeRow, revision string) error {
	slowdowns, err := r.slowdownsAt(ctx, epic, revision)
	if err != nil {
		return fmt.Errorf("slowdowns of epic %s at %s: %w", epic.ID, revision, err)
	}
	if len(slowdowns) == 0 {
		return nil
	}
	encoded, err := runcost.Encode(slowdowns)
	if err != nil {
		return fmt.Errorf("slowdowns of epic %s: %w", epic.ID, err)
	}
	if err = r.store.SetReviewSlowdowns(ctx, epic.ID, revision, encoded); err != nil {
		return fmt.Errorf("set slowdowns of epic %s: %w", epic.ID, err)
	}
	return nil
}

// slowdownsAt returns the slowdowns of epic's gates and tests at revision: each Done gate check that passed there and
// has a recorded run is compared with its history and its base run (gateOf), and the gates are listed by runcost.List
// over the epic's tasks and the floors its project file declares at its base (floorsOf). It returns none when no Done
// gate check has a recorded run, and then reads no project file.
func (r *Runner) slowdownsAt(ctx context.Context, epic store.ChangeRow, revision string) ([]runcost.Slowdown, error) {
	doneGates, baseRun, err := r.doneGateChecks(ctx, epic.ID, revision)
	if err != nil {
		return nil, err
	}
	gates, err := r.gatesOf(ctx, epic, doneGates, baseRun)
	if err != nil {
		return nil, err
	}
	if len(gates) == 0 {
		return nil, nil
	}
	floors, err := r.floorsOf(ctx, epic)
	if err != nil {
		return nil, err
	}
	return runcost.List(gates, runCostTasks(epic.Tasks), floors), nil
}

// gatesOf returns the gates of the Done gate checks among doneGates that passed and have a recorded run, in their
// order. A check that failed or timed out is no candidate, so its run is never compared or listed.
func (r *Runner) gatesOf(
	ctx context.Context, epic store.ChangeRow, doneGates, baseRun []store.NodeCheck,
) ([]runcost.Gate, error) {
	gates := make([]runcost.Gate, 0, len(doneGates))
	for _, check := range doneGates {
		if !passedCheck(check) {
			continue
		}
		gate, found, err := r.gateOf(ctx, epic, check, baseRun)
		if err != nil {
			return nil, err
		}
		if found {
			gates = append(gates, gate)
		}
	}
	return gates, nil
}

// gateOf returns the gate of the Done gate check: its recorded run with the tests it ran, its history, which is the passing
// runs of its command in the epic's repository outside the epic on the run's machine, newest first, and its base run, the
// run of the base cost check with the same argv when there is one. It returns false when the check has no recorded run.
func (r *Runner) gateOf(
	ctx context.Context, epic store.ChangeRow, check store.NodeCheck, baseRun []store.NodeCheck,
) (runcost.Gate, bool, error) {
	run, found, err := r.store.CheckRun(ctx, check.ID)
	if err != nil {
		return runcost.Gate{}, false, fmt.Errorf("run of check %s: %w", check.ID, err)
	}
	if !found {
		return runcost.Gate{}, false, nil
	}
	history, err := r.store.GateHistory(ctx, store.GateHistoryQuery{
		Repository: epic.Repository, CommandKey: run.Run.CommandKey, Epic: epic.ID,
		Machine: runcost.MachineOf(run.Run), Limit: runcost.HistoryLimit,
	})
	if err != nil {
		return runcost.Gate{}, false, fmt.Errorf("history of check %s: %w", check.ID, err)
	}
	gate := runcost.Gate{Name: check.Gate, Run: run, History: history}
	base, hasBase, err := r.baseRunOf(ctx, check.Argv, baseRun)
	if err != nil {
		return runcost.Gate{}, false, err
	}
	if hasBase {
		gate.Base = &base
	}
	return gate, true, nil
}

// baseRunOf returns the run of the newest base cost check among baseRun with argv, and whether that check has a recorded
// run. baseRun is in creation order, so the last check with argv is the newest.
func (r *Runner) baseRunOf(
	ctx context.Context, argv []string, baseRun []store.NodeCheck,
) (store.RecordedRun, bool, error) {
	id := ""
	for _, check := range baseRun {
		if slices.Equal(check.Argv, argv) {
			id = check.ID
		}
	}
	if id == "" {
		return store.RecordedRun{}, false, nil
	}
	run, found, err := r.store.CheckRun(ctx, id)
	if err != nil {
		return store.RecordedRun{}, false, fmt.Errorf("base run of check %s: %w", id, err)
	}
	return run, found, nil
}

// floorsOf returns the floors the project file of epic declares at its base, read through the host the epic lives on.
func (r *Runner) floorsOf(ctx context.Context, epic store.ChangeRow) (runcost.Floors, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return runcost.Floors{}, err
	}
	floors, err := enginehost.ReadProjectRunCost(ctx, host, epic.Repository, epic.Base)
	if err != nil {
		return runcost.Floors{}, fmt.Errorf("floors of epic %s at base %s: %w", epic.ID, epic.Base, err)
	}
	return floors, nil
}

// runCostTasks returns the tasks of an epic that have not failed, each with the files it touches and the files its
// implementers declared beyond them, which runcost.List matches against each test's package.
func runCostTasks(tasks []store.ChangeTask) []runcost.Task {
	listed := make([]runcost.Task, 0, len(tasks))
	for _, task := range tasks {
		if task.Status == taskFailed {
			continue
		}
		files := slices.Clone(task.Files)
		for _, declared := range task.DeclaredFiles {
			files = append(files, declared.Path)
		}
		listed = append(listed, runcost.Task{Seq: task.Seq, Files: files})
	}
	return listed
}
