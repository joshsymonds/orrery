package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ReleaseAuthority is one snapshot of the publishing node. Epic contains only
// its head, proof pin and release steps. Launch also needs reviewers and the
// IDs of this node's checks to reconstruct retries.
type ReleaseAuthority struct {
	Epic     ChangeRow
	Run      NodeRun
	Releases []ReleaseRun
	CheckIDs []string
}

// ReleaseAuthority avoids materializing the rest of the workflow, evidence,
// planner history and step results at each proof and launch boundary.
func (s *Store) ReleaseAuthority(ctx context.Context, id, path string, launch bool) (ReleaseAuthority, error) {
	var a ReleaseAuthority
	err := readEngineDBTx(ctx, s.read, func(db sqlcgen.DBTX) error {
		q := sqlcgen.New(db)
		if err := a.readNode(ctx, q, id, path); err != nil {
			return err
		}
		if launch {
			if err := loadEpicReviewers(ctx, q, &a.Epic); err != nil {
				return err
			}
			ids, err := q.ReleaseCheckIDs(ctx, sqlcgen.ReleaseCheckIDsParams{Epic: id, Path: path})
			if err != nil {
				return fmt.Errorf("read release check IDs: %w", err)
			}
			a.CheckIDs = ids
		}
		return nil
	})
	if err != nil {
		return ReleaseAuthority{}, fmt.Errorf("release authority for %s: %w", id, err)
	}
	return a, nil
}

func (a *ReleaseAuthority) readNode(ctx context.Context, q *sqlcgen.Queries, id, path string) error {
	head, err := q.GetEpic(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoEpic
	}
	if err != nil {
		return fmt.Errorf("read release owner: %w", err)
	}
	a.Epic = epicHeadOf(head)
	node, err := q.GetEpicNodeRun(ctx, sqlcgen.GetEpicNodeRunParams{Epic: id, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("read release node: %w", err)
	}
	a.Run = nodeRunOf(node)
	if a.Run.Kind != releaseKind || a.Run.State != NodeRunning {
		return proof.ErrStale
	}
	if pinErr := loadProofPin(ctx, q, &a.Epic); pinErr != nil {
		return pinErr
	}
	if a.Epic.ReleaseSteps, err = releaseStepsOf(ctx, q, id); err != nil {
		return err
	}
	if a.Releases, err = readReleaseRuns(ctx, q, id); err != nil {
		return err
	}
	return nil
}

// ReleaseSelection checks the caller still owns this exact node attempt.
func (a *ReleaseAuthority) ReleaseSelection(path string, attempt, round, mark int64) (ReleaseSelection, error) {
	run := a.Run
	if run.Path != path || run.Kind != releaseKind || run.State != NodeRunning ||
		run.Attempt != attempt || run.Round != round || run.Mark != mark {
		return ReleaseSelection{}, proof.ErrStale
	}
	return ReleaseProofSelection(a.Releases, attempt, run.Revision)
}
