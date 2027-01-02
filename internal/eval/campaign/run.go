package campaign

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Run binds a private directory to one immutable experiment.
type Run struct {
	Dir, Fingerprint, Policy string
	Config                   Config
	Plans                    []TrialPlan
}

// Request identifies one worker within a planned trial.
type Request struct {
	Job
	TrialIndex, WorkerIndex int
}

// Worker records a single native step, including unsuccessful attempts.
type Worker struct {
	End, Reason, ResolvedModel string
	Rounds                     int
	Checks                     json.RawMessage
	Uncertain, TokensMissing   bool

	StepID, Workspace, Revision, Status, Error                             string
	Axes                                                                   []string
	StartMS, EndMS                                                         int64
	Response                                                               bench.Response
	RoutedUSD, ListUSD                                                     *float64
	Requests, InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens int64
}

// Record is private. Only Trial is exported into comparison tables.
type Record struct {
	Trial    bench.Trial
	Response bench.Response
	Workers  []Worker
}

// Execute runs variants serially and siblings concurrently. A directory reservation precedes any dispatch.
func (r Run) Execute(ctx context.Context, resume bool, work func(context.Context, Request) Worker) error {
	if err := r.open(resume); err != nil {
		return err
	}
	for i, p := range r.Plans {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("campaign interrupted: %w", err)
		}
		dir := r.path(i)
		mkdirErr := os.Mkdir(dir, 0700)
		if errors.Is(mkdirErr, os.ErrExist) && resume {
			record, readErr := r.Read(i)
			if readErr != nil {
				return fmt.Errorf("trial %d incomplete or changed, inspect before any retry: %w", i+1, readErr)
			}
			if err := record.settled(); err != nil {
				return err
			}
			continue
		}
		if mkdirErr != nil {
			return fmt.Errorf("reserve trial: %w", mkdirErr)
		}
		if err := syncDir(r.Dir); err != nil {
			return err
		}
		if err := r.executeTrial(ctx, i, p, work); err != nil {
			return err
		}
	}
	return nil
}

func (r Run) executeTrial(
	parent context.Context,
	index int,
	p TrialPlan,
	work func(context.Context, Request) Worker,
) error {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, time.Duration(r.Config.TimeoutSeconds)*time.Second)
	defer cancel()
	workers := make([]Worker, len(p.Jobs))
	errs := make([]error, len(workers))
	slots := make(chan struct{}, min(len(workers), r.Config.Parallel))
	var wg sync.WaitGroup
	for j, job := range p.Jobs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			began := time.Now()
			w := Worker{}
			if ctx.Err() == nil {
				w = work(ctx, Request{Job: job, TrialIndex: index, WorkerIndex: j})
				if w.Uncertain {
					cancel()
				}
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && w.Status != "complete" {
				w.Status = "timeout"
			}
			w.Axes, w.StartMS, w.EndMS = job.Axes, began.UnixMilli(), time.Now().UnixMilli()
			workers[j] = w
			errs[j] = write(filepath.Join(r.path(index), fmt.Sprintf("worker-%d.json", j+1)), w)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	rec := combine(p.Trial, workers)
	rec.Trial.WallMS = time.Since(start).Milliseconds()
	if err := r.save(index, rec); err != nil {
		return err
	}
	if parent.Err() != nil {
		return fmt.Errorf("campaign interrupted: %w", parent.Err())
	}
	return rec.settled()
}

func (r Record) settled() error {
	for _, w := range r.Workers {
		if w.Uncertain {
			return errors.New("step outcome uncertain, reconcile controller state before further dispatch")
		}
	}
	return nil
}

func combine(trial bench.Trial, workers []Worker) Record {
	priority := []string{"complete", "blocked", "timeout", "harness_failure", "infrastructure"}
	worst := 0
	trial.RoutedUSD, trial.ListUSD = new(float64), new(float64)
	var answer bench.Response
	for _, w := range workers {
		level := slices.Index(priority, w.Status)
		if level < 0 {
			level = len(priority) - 1
		}
		worst = max(worst, level)
		trial.RoutedUSD = add(trial.RoutedUSD, w.RoutedUSD)
		trial.ListUSD = add(trial.ListUSD, w.ListUSD)
		if trial.Kind == engineering {
			answer = w.Response
		} else {
			for _, f := range w.Response.Findings {
				f.ID = fmt.Sprintf("r%d", len(answer.Findings)+1)
				answer.Findings = append(answer.Findings, f)
			}
		}
	}
	trial.Status = priority[worst]
	return Record{Trial: trial, Response: answer, Workers: workers}
}

func add(sum, price *float64) *float64 {
	if sum == nil || price == nil {
		return nil
	}
	*sum += *price
	return sum
}
