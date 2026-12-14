package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"

	"github.com/joshsymonds/orrery/internal/proof"
)

// ProofPredecessor restores the original CAS fence for an idempotent replay.
func (s *Store) ProofPredecessor(ctx context.Context, change, write string) (int64, error) {
	var seq int64
	err := s.read.QueryRowContext(ctx, `SELECT COALESCE((SELECT previous FROM proof_writes WHERE change_id=?1 AND write_id=?2),
 (SELECT max(seq) FROM proof_writes WHERE change_id=?1),0)`, change, write).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("proof predecessor: %w", err)
	}
	return seq, nil
}

// ProofDelivery looks up only the receiving result of a particular write.
func (s *Store) ProofDelivery(ctx context.Context, auth proof.RunAuthority, change, write string) (*proof.Record, error) {
	var data []byte
	err := s.read.QueryRowContext(ctx, `SELECT record_pb FROM proof_records p JOIN proof_writes w ON w.seq=p.write_seq WHERE w.change_id=? AND w.write_id=? AND p.kind='result'`, change, write).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("proof delivery: %w", err)
	}
	record, err := proof.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("decode delivery: %w", err)
	}
	if err := checkProofAccess(ctx, auth.Access, record.Scope, nil); err != nil {
		return nil, err
	}
	return record, nil
}

// ProofPlacement reads the private checkpoint. An empty value means the
// reservation has never crossed the pre-launch checkpoint.
func (s *Store) ProofPlacement(ctx context.Context, f proof.Fence) ([]byte, error) {
	var data []byte
	err := s.read.QueryRowContext(ctx, "SELECT checkpoint FROM proof_placements WHERE work_id=? AND generation=?", f.WorkID, f.Generation).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("placement: %w", err)
	}
	return data, nil
}

func (s *Store) ProofOwnsCapture(ctx context.Context, id string) (bool, error) {
	var owned bool
	err := s.read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM proof_placements WHERE capture=?)", id).Scan(&owned)
	if err != nil {
		return false, fmt.Errorf("capture ownership: %w", err)
	}
	return owned, nil
}

func checkProofPlacement(ctx context.Context, db sqlcgen.DBTX, f proof.Fence, run string, prior []byte) error {
	var saved []byte
	err := db.QueryRowContext(ctx, `SELECT p.checkpoint FROM proof_runs r LEFT JOIN proof_placements p USING(work_id,generation)
 WHERE r.work_id=? AND r.generation=? AND r.state<>'retired' AND r.warden_request=?`, f.WorkID, f.Generation, run).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("check proof placement: %w", err)
	}
	if !bytes.Equal(prior, saved) {
		return proof.ErrStale
	}
	return nil
}

// BindProofPlacement installs the physical evidence rows with the checkpoint.
// No pending work or legacy judge is created for these captures.
func (s *Store) BindProofPlacement(ctx context.Context, f proof.Fence, prior, next []byte, c Capture, run EvidenceRun) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if err := checkProofPlacement(ctx, db, f, run.ID, prior); err != nil {
			return err
		}
		if len(prior) == 0 {
			if err := insertProofCapture(ctx, db, c, run); err != nil {
				return err
			}
		}
		_, err := db.ExecContext(ctx, `INSERT INTO proof_placements VALUES(?,?,?,?) ON CONFLICT(work_id,generation) DO UPDATE SET checkpoint=excluded.checkpoint`, f.WorkID, f.Generation, c.ID, next)
		if err != nil {
			return fmt.Errorf("save placement: %w", err)
		}
		_, err = db.ExecContext(ctx, `UPDATE evidence_captures SET grant_id=?, holder=?, started=?, host=? WHERE id=?`, c.Grant, c.Holder, c.Started.Unix(), c.Host, c.ID)
		if err != nil {
			return fmt.Errorf("save grant: %w", err)
		}
		return nil
	})
}

func insertProofCapture(ctx context.Context, db sqlcgen.DBTX, c Capture, run EvidenceRun) error {
	q := sqlcgen.New(db)
	spec, err := encodeItem(run.Spec)
	if err != nil {
		return err
	}
	argv, err := encodeStrings(c.Argv)
	if err != nil {
		return err
	}
	files, err := encodeStrings(c.Files)
	if err != nil {
		return err
	}
	if err := q.InsertEvidenceCapture(ctx, sqlcgen.InsertEvidenceCaptureParams{ID: c.ID, Epic: c.Epic, Repository: c.Repository, Step: c.Step, Role: c.Role, Runner: c.Runner, CommitSha: c.Commit, Argv: argv, Files: files, LimitSeconds: c.Limit, State: captureRunning, Created: c.Created.Unix()}); err != nil {
		return fmt.Errorf("proof capture: %w", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO evidence_runs(id,epic,item,revision,phase,source,state,spec,created,capture) VALUES(?,?,?,?,?,'captured','gathering',?,?,?)`, run.ID, c.Epic, run.Item, c.Commit, run.Phase, spec, c.Created.Unix(), c.ID)
	if err != nil {
		return fmt.Errorf("proof evidence: %w", err)
	}
	if err := q.InsertEvidenceCaptureBrief(ctx, sqlcgen.InsertEvidenceCaptureBriefParams{Capture: c.ID, Run: run.ID}); err != nil {
		return fmt.Errorf("proof brief: %w", err)
	}
	return nil
}

func (s *Store) KeepProofCapture(ctx context.Context, f proof.Fence, checkpoint []byte, id, run string, end EvidenceCapture) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if err := checkProofPlacement(ctx, db, f, run, checkpoint); err != nil {
			return err
		}
		q := sqlcgen.New(db)
		row, err := q.GetEvidenceCapture(ctx, id)
		if err != nil {
			return fmt.Errorf("proof capture: %w", err)
		}
		if row.State == captureEnded {
			if row.LogHash != end.LogHash || row.StderrHash != end.StderrHash || row.Exit != int64(end.Exit) {
				return proof.ErrConflict
			}
			return nil
		}
		if err := recordCaptureEnd(ctx, q, id, end); err != nil {
			return err
		}
		if err := q.RecordEvidenceRunCapture(ctx, sqlcgen.RecordEvidenceRunCaptureParams{ID: run, State: runEnded, Ended: end.At.Unix(), Exit: int64(end.Exit), TimedOut: boolInt(end.TimedOut), LogHash: end.LogHash, LogBytes: end.LogBytes, StderrHash: end.StderrHash, StderrBytes: end.StderrBytes, NotCaptured: end.NotCaptured}); err != nil {
			return fmt.Errorf("proof run end: %w", err)
		}
		for i, a := range end.Artifacts {
			if err := q.InsertEvidenceArtifact(ctx, sqlcgen.InsertEvidenceArtifactParams{Run: run, Position: int64(i), Path: a.Path, State: a.State, Hash: a.Hash, Blob: a.Blob, Size: a.Size}); err != nil {
				return fmt.Errorf("proof artifact: %w", err)
			}
		}
		return nil
	})
}
