package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// Resume takes up every evidence run the store holds open, as a restarted orreryd does. A judging run gets its verdict, and a
// supplied run still capturing is read again. A captured brief is left to its gatherer, which the gatherers' Resume wakes.
// Each run is driven in the background under a context that Close cancels and waits for, as Run's drives are, and a run this
// Evidence already drives is left alone. It returns the errors of the runs it could not take up, joined.
func (e *Evidence) Resume(ctx context.Context) error {
	defer e.calls.enter()()
	open, err := e.store.OpenEvidenceRuns(ctx)
	if err != nil {
		return fmt.Errorf("resume evidence runs: %w", err)
	}
	var errs []error
	for _, run := range open {
		if err = e.readoptStart(ctx, run); err != nil {
			errs = append(errs, fmt.Errorf("resume evidence run %s: %w", run.ID, err))
		}
	}
	return errors.Join(errs...)
}

// readoptStart drives open run in the background at its epic's repository, as start drives a new run, under the same
// cancel: a Close under a gate scope detaches the readopted gate, as it does a new one. It returns an error when the epic
// cannot be read or the runner is closed.
func (e *Evidence) readoptStart(ctx context.Context, run store.EvidenceRun) error {
	row, err := e.store.Epic(ctx, run.Epic)
	if err != nil {
		return fmt.Errorf("epic %s: %w", run.Epic, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEvidenceClosed
	}
	if _, driven := e.cancels[run.ID]; driven {
		return nil
	}
	driveCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	e.cancels[run.ID] = cancel
	e.drives.Go(func() {
		e.readoptDrive(driveCtx, row.Repository, run)
		e.finish(run.ID)
	})
	return nil
}

// readoptDrive takes up open run at repo. A judging run gets its verdict, and a supplied run still capturing is read again. A
// captured run that is not judging is a brief, which waits for its gatherer, so it is left as it is.
func (e *Evidence) readoptDrive(ctx context.Context, repo string, run store.EvidenceRun) {
	switch {
	case run.State == "judging":
		e.readoptJudge(ctx, repo, run)
	case run.Source == evidence.SourceSupplied:
		e.drive(ctx, repo, run)
	}
}

// readoptJudge gives judging run its verdict as judgeRun does. It waits for the judge step the run holds, or for the
// judge a restart finds under the next derived id, and decides what follows its end as judgeNext does, comparing it
// with the ends of every judge before it (see judgeEndsBefore); a judge that follows runs as judgeOn runs it. A run
// that holds no judge step and has a verdict without a judge (see unjudgedVerdict) is recorded with it, and no judge
// starts. The verdict is recorded once.
func (e *Evidence) readoptJudge(ctx context.Context, repo string, run store.EvidenceRun) {
	step, judges, err := e.readoptJudgeStep(ctx, run)
	if err != nil {
		e.logger.WarnContext(ctx, "evidence judge stopped", "run", run.ID, "err", err)
		return
	}
	if step == "" {
		if unjudged, why, ok := e.unjudgedVerdict(ctx, repo, run); ok {
			e.recordVerdict(ctx, run, unjudged, why)
			return
		}
		seen, endsErr := e.judgeEndsBefore(ctx, run, judges+1)
		if endsErr != nil {
			e.logger.WarnContext(ctx, "evidence judge stopped", "run", run.ID, "err", endsErr)
			return
		}
		e.judgeOn(ctx, repo, run, judges, seen)
		return
	}
	next, err := e.readoptNext(ctx, run, step, judges)
	if err != nil {
		e.logger.WarnContext(ctx, "evidence judge stopped", "run", run.ID, "err", err)
		return
	}
	if !next.again {
		e.recordVerdict(ctx, run, next.verdict, next.reason)
		return
	}
	e.judgeOn(ctx, repo, run, judges, next.seen)
}

// readoptNext waits for step, judge number judges of run, to end, and returns what follows it, as judgeNext decides
// with the ends of every judge before it (see judgeEndsBefore). An error is returned when the step cannot be waited for
// or read.
func (e *Evidence) readoptNext(ctx context.Context, run store.EvidenceRun, step string, judges int) (judgeStep, error) {
	row, err := e.awaitJudge(ctx, step)
	if err != nil {
		return judgeStep{}, err
	}
	seen, err := e.judgeEndsBefore(ctx, run, judges)
	if err != nil {
		return judgeStep{}, err
	}
	return judgeNext(row, seen), nil
}

// judgeEndsBefore returns the ends of the judges before judge number judge of run, as judgeNext compares them: the end
// of each judge from number 1 to judge-1 that has one, read from the store under its derived id. A judge the store does
// not hold, one that has not ended, and one that was stopped or that a restart ended, which judgeNext does not compare
// (judgeEndCompared), add none, so a first judge has none. An error is returned when a step cannot be read.
func (e *Evidence) judgeEndsBefore(ctx context.Context, run store.EvidenceRun, judge int) ([]string, error) {
	var ends []string
	for n := 1; n < judge; n++ {
		row, err := e.store.Step(ctx, evidenceJudgeID(run.ID, n))
		if errors.Is(err, store.ErrNoStep) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("judge %d of evidence run %s: %w", n, run.ID, err)
		}
		if row.End != "" && judgeEndCompared(row.End) {
			ends = append(ends, row.End)
		}
	}
	return ends, nil
}

// readoptJudgeStep returns the judge step run holds and the judges the store counts for it. A run's next judge starts under the
// derived id of its next number, so a step the store has under that id is a judge a restart found started and not recorded. It
// is adopted and counted, so a judge that still runs is waited for and never doubled. Otherwise the stored step, or none, stands.
func (e *Evidence) readoptJudgeStep(ctx context.Context, run store.EvidenceRun) (string, int, error) {
	next := evidenceJudgeID(run.ID, run.Judges+1)
	_, err := e.store.Step(ctx, next)
	if errors.Is(err, store.ErrNoStep) {
		return run.JudgeStep, run.Judges, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("judge step of evidence run %s: %w", run.ID, err)
	}
	if recordErr := e.recordJudge(ctx, run.ID, next); recordErr != nil {
		return "", 0, recordErr
	}
	return next, run.Judges + 1, nil
}

// EvidenceReadoptGate returns the ReadoptGate of a Steps. A judge step of an evidence run has its agent gate rebuilt from the
// run's stored item, as judgeGate gives it. Any other step row has no gate, and a judge row whose run is not stored is an error.
func EvidenceReadoptGate(
	st interface {
		EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	},
) func(ctx context.Context, row store.StepRow) (*gates.Gate, error) {
	return func(ctx context.Context, row store.StepRow) (*gates.Gate, error) {
		id, isRun := strings.CutPrefix(row.Task, "evidence-")
		if row.GateName != evidenceJudgeGate || !isRun {
			return nil, nil
		}
		run, err := st.EvidenceRun(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("rebuild judge gate of step %s: %w", row.ID, err)
		}
		gate := judgeGate(run.Spec)
		return &gate, nil
	}
}
