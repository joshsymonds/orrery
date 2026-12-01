package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ReplaceReleaseSteps replaces the release steps of epic and its release then in one write. The steps are stored in
// order, each with its kind, its params and its source. The release runs of epic are untouched, so a run recorded at a
// position is still the run of that position after the steps change.
func (s *Store) ReplaceReleaseSteps(ctx context.Context, epic string, steps []EpicReleaseStep, then string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteEpicReleaseSteps(ctx, epic); err != nil {
			return fmt.Errorf("delete release steps of epic %s: %w", epic, err)
		}
		if err := insertReleaseSteps(ctx, queries, epic, steps); err != nil {
			return err
		}
		set := sqlcgen.SetEpicReleaseThenParams{ReleaseThen: then, ID: epic}
		if err := queries.SetEpicReleaseThen(ctx, set); err != nil {
			return fmt.Errorf("set release then of epic %s: %w", epic, err)
		}
		return nil
	})
}

// insertReleaseSteps stores steps as the release steps of epic in the caller's write, at positions 1 onward in order.
func insertReleaseSteps(ctx context.Context, queries *sqlcgen.Queries, epic string, steps []EpicReleaseStep) error {
	if err := insertInOrder(steps, func(position int64, step EpicReleaseStep) error {
		params, err := json.Marshal(step.Params)
		if err != nil {
			return fmt.Errorf("encode params of release step %d: %w", position, err)
		}
		return queries.InsertEpicReleaseStep(ctx, sqlcgen.InsertEpicReleaseStepParams{
			Epic: epic, Position: position, Step: step.Step, Target: step.Target, Undo: step.Undo, Kind: step.Kind,
			Params: string(params), Source: step.Source,
		})
	}); err != nil {
		return fmt.Errorf("release steps: %w", err)
	}
	return nil
}
