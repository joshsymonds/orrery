package eval

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/history"
	"github.com/joshsymonds/vada/internal/eval/pool"
)

func (s study) rows(ctx context.Context, includeHistory bool) ([]pool.Row, error) {
	selected := map[string]bench.Case{}
	rows := make([]pool.Row, 0, len(s.run.Plans))
	for i, p := range s.run.Plans {
		rec, err := s.run.Read(i)
		if err != nil {
			return nil, fmt.Errorf("trial %d: %w", i+1, err)
		}
		item := s.data.Cases[p.Index]
		selected[item.ID] = item
		rec.Trial.ObservedTokens = observed(rec.Workers)
		if rec.Trial.Kind == engineering {
			rec.Trial.Pipeline = history.Pipeline(item)
		}
		row := pool.Row{Case: item, Trial: rec.Trial, Response: rec.Response}
		for _, w := range rec.Workers {
			row.Rounds = max(row.Rounds, w.Rounds)
			if rec.Trial.Kind == discovery && w.Response.Summary != "" {
				row.Summaries = append(row.Summaries, w.Response.Summary)
			}
		}
		rows = append(rows, row)
	}
	if includeHistory {
		for _, t := range s.data.History {
			if c, ok := selected[t.CaseID]; ok {
				rows = append(rows, s.restore(ctx, c, t))
			}
		}
	}
	if ctx.Err() != nil {
		return nil, errors.Join(ctx.Err())
	}
	grouped, err := pool.Group(rows, s.data.Cases)
	return grouped, errors.Join(err)
}

func (s study) restore(ctx context.Context, c bench.Case, t bench.Trial) pool.Row {
	trial, answer, ok := history.Restore(c, t)
	if trial.Kind == engineering && trial.Status == complete {
		patch, err := history.Patch(ctx, c, s.cfg.Repos[c.Input.Repo])
		answer.Patch = patch
		ok = err == nil
	}
	return pool.Row{Case: c, Trial: trial, Response: answer, MissingAnswer: !ok}
}
