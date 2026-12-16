package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ProofPredecessor restores the original CAS fence for an idempotent replay.
func (s *Store) ProofPredecessor(ctx context.Context, change, write string) (int64, error) {
	var seq int64
	err := s.read.QueryRowContext(ctx, `SELECT COALESCE((SELECT previous FROM proof_writes WHERE change_id=?1 AND write_id=?2),
 (SELECT max(seq) FROM proof_writes WHERE change_id=?1),0)`, change, write).
		Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("proof predecessor: %w", err)
	}
	return seq, nil
}

// ProofDelivery looks up only the receiving result of artifact particular write.
func (s *Store) ProofDelivery(
	ctx context.Context,
	auth proof.RunAuthority,
	change, write string,
) (*proof.Record, error) {
	if key := auth.Access.Stage.Key(); key != "" {
		write = stageWritePrefix + key + "/" + write
	}
	var data []byte
	err := s.read.QueryRowContext(ctx, `SELECT record_pb FROM proof_records p JOIN proof_writes w ON w.seq=p.write_seq WHERE w.change_id=? AND w.write_id=? AND p.kind='result'`, change, write).
		Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, fmt.Errorf("proof delivery: %w", err)
	}
	record, err := proof.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("decode delivery: %w", err)
	}
	if accessErr := checkProofAccess(ctx, auth.Access, record.Scope, nil); accessErr != nil {
		return nil, accessErr
	}
	return record, nil
}

// ProofPlacement reads the private checkpoint. An empty value means the
// reservation has never crossed the pre-launch checkpoint.
func (s *Store) ProofPlacement(ctx context.Context, fence proof.Fence) ([]byte, error) {
	var data []byte
	err := s.read.QueryRowContext(ctx, "SELECT checkpoint FROM proof_placements WHERE work_id=? AND generation=?", fence.WorkID, fence.Generation).
		Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("placement: %w", err)
	}
	return data, nil
}

// ProofOwnsCapture identifies rows excluded from legacy resume.
func (s *Store) ProofOwnsCapture(ctx context.Context, id string) (bool, error) {
	var owned bool
	err := s.read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM proof_placements WHERE capture=?)", id).Scan(&owned)
	if err != nil {
		return false, fmt.Errorf("capture ownership: %w", err)
	}
	return owned, nil
}

// ProofCaptureRetired reports whether id is the capture of a proof attempt that retired. Retirement is final: no driver resumes a
// retired attempt, so the capture it still holds has no owner left to end it.
func (s *Store) ProofCaptureRetired(ctx context.Context, id string) (bool, error) {
	var retired bool
	err := s.read.QueryRowContext(ctx, retiredCaptureQuery, id).Scan(&retired)
	if err != nil {
		return false, fmt.Errorf("capture retirement: %w", err)
	}
	return retired, nil
}

const retiredCaptureQuery = `SELECT EXISTS(SELECT 1 FROM proof_placements p JOIN proof_runs r USING(work_id,generation)
 WHERE p.capture=? AND r.state='retired')`

// EndRetiredProofCapture records end as the end of the running capture id, whose proof attempt retired, and ends each of its open
// briefs as not captured with that reason. Unlike SettleCaptureBriefs it does not release a brief to waiting, so no gatherer runs
// the retired gate again. The attempt is checked in the same write, so a live attempt's capture is refused.
func (s *Store) EndRetiredProofCapture(ctx context.Context, id string, end EvidenceCapture) ([]EvidenceRun, error) {
	if end.NotCaptured == "" {
		return nil, proof.ErrInvalid
	}
	var moved []EvidenceRun
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		var retired bool
		if err := db.QueryRowContext(ctx, retiredCaptureQuery, id).Scan(&retired); err != nil {
			return fmt.Errorf("capture retirement: %w", err)
		}
		if !retired {
			return proof.ErrStale
		}
		queries := sqlcgen.New(db)
		if err := recordCaptureEnd(ctx, queries, id, end); err != nil {
			return err
		}
		ended, err := endedCapture(ctx, queries, id)
		if err != nil {
			return err
		}
		if err = queries.MarkEvidenceCaptureSettled(ctx, id); err != nil {
			return fmt.Errorf("mark capture %s settled: %w", id, err)
		}
		open, err := queries.ListOpenBriefsOfCapture(ctx, id)
		if err != nil {
			return fmt.Errorf("list open briefs of capture %s: %w", id, err)
		}
		for _, brief := range open {
			run, attachErr := attachRun(ctx, queries, ended, brief.ID, attachNotCaptured(ended), end.At)
			if attachErr != nil {
				return attachErr
			}
			moved = append(moved, run)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return moved, nil
}

func checkProofPlacement(
	ctx context.Context,
	db sqlcgen.DBTX,
	fence proof.Fence,
	run, capture string,
	prior []byte,
) error {
	var saved []byte
	err := db.QueryRowContext(ctx, `SELECT p.checkpoint FROM proof_runs r LEFT JOIN proof_placements p USING(work_id,generation)
 WHERE r.work_id=? AND r.generation=? AND r.state<>'retired' AND r.warden_request=? AND (p.capture IS NULL OR p.capture=?)`, fence.WorkID, fence.Generation, run, capture).
		Scan(&saved)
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
func (s *Store) BindProofPlacement(
	ctx context.Context,
	fence proof.Fence,
	prior, next []byte,
	capture Capture,
	run EvidenceRun,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if err := checkProofPlacement(ctx, db, fence, run.ID, capture.ID, prior); err != nil {
			return err
		}
		if len(prior) == 0 {
			if err := insertReservedCapture(ctx, db, fence, capture, run); err != nil {
				return err
			}
		}
		_, err := db.ExecContext(
			ctx,
			`INSERT INTO proof_placements VALUES(?,?,?,?) ON CONFLICT(work_id,generation) DO UPDATE SET checkpoint=excluded.checkpoint`,
			fence.WorkID,
			fence.Generation,
			capture.ID,
			next,
		)
		if err != nil {
			return fmt.Errorf("save placement: %w", err)
		}
		_, err = db.ExecContext(
			ctx,
			`UPDATE evidence_captures SET grant_id=?, holder=?, started=?, host=? WHERE id=?`,
			capture.Grant,
			capture.Holder,
			capture.Started.Unix(),
			capture.Host,
			capture.ID,
		)
		if err != nil {
			return fmt.Errorf("save grant: %w", err)
		}
		return nil
	})
}

func insertProofCapture(ctx context.Context, db sqlcgen.DBTX, capture Capture, run EvidenceRun) error {
	queries := sqlcgen.New(db)
	spec, err := encodeItem(run.Spec)
	if err != nil {
		return err
	}
	argv, err := encodeStrings(capture.Argv)
	if err != nil {
		return err
	}
	files, err := encodeStrings(capture.Files)
	if err != nil {
		return err
	}
	if err = queries.InsertEvidenceCapture(
		ctx,
		sqlcgen.InsertEvidenceCaptureParams{
			ID:           capture.ID,
			Epic:         capture.Epic,
			Repository:   capture.Repository,
			Step:         capture.Step,
			Role:         capture.Role,
			Runner:       capture.Runner,
			CommitSha:    capture.Commit,
			Argv:         argv,
			Files:        files,
			LimitSeconds: capture.Limit,
			State:        captureRunning,
			Created:      capture.Created.Unix(),
		},
	); err != nil {
		return fmt.Errorf("proof capture: %w", err)
	}
	_, err = db.ExecContext(
		ctx,
		`INSERT INTO evidence_runs(id,epic,item,revision,phase,source,state,spec,created,capture) VALUES(?,?,?,?,?,'captured','gathering',?,?,?)`,
		run.ID,
		capture.Epic,
		run.Item,
		capture.Commit,
		run.Phase,
		spec,
		capture.Created.Unix(),
		capture.ID,
	)
	if err != nil {
		return fmt.Errorf("proof evidence: %w", err)
	}
	if err = queries.InsertEvidenceCaptureBrief(
		ctx,
		sqlcgen.InsertEvidenceCaptureBriefParams{Capture: capture.ID, Run: run.ID},
	); err != nil {
		return fmt.Errorf("proof brief: %w", err)
	}
	return nil
}

// KeepProofCapture commits the exact placement’s measurements and artifact references.
func (s *Store) KeepProofCapture(
	ctx context.Context,
	fence proof.Fence,
	checkpoint []byte,
	id, run string,
	end EvidenceCapture,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if err := checkProofPlacement(ctx, db, fence, run, id, checkpoint); err != nil {
			return err
		}
		queries := sqlcgen.New(db)
		row, err := queries.GetEvidenceCapture(ctx, id)
		if err != nil {
			return fmt.Errorf("proof capture: %w", err)
		}
		if row.State == captureEnded {
			if row.LogHash != end.LogHash || row.StderrHash != end.StderrHash || row.Exit != int64(end.Exit) {
				return proof.ErrConflict
			}
			return nil
		}
		if writeErr := recordCaptureEnd(ctx, queries, id, end); writeErr != nil {
			return writeErr
		}
		if err = queries.RecordEvidenceRunCapture(
			ctx,
			sqlcgen.RecordEvidenceRunCaptureParams{
				ID:          run,
				State:       runEnded,
				Ended:       end.At.Unix(),
				Exit:        int64(end.Exit),
				TimedOut:    boolInt(end.TimedOut),
				LogHash:     end.LogHash,
				LogBytes:    end.LogBytes,
				StderrHash:  end.StderrHash,
				StderrBytes: end.StderrBytes,
				NotCaptured: end.NotCaptured,
			},
		); err != nil {
			return fmt.Errorf("proof run end: %w", err)
		}
		for i, artifact := range end.Artifacts {
			if err = queries.InsertEvidenceArtifact(
				ctx,
				sqlcgen.InsertEvidenceArtifactParams{
					Run:      run,
					Position: int64(i),
					Path:     artifact.Path,
					State:    artifact.State,
					Hash:     artifact.Hash,
					Blob:     artifact.Blob,
					Size:     artifact.Size,
				},
			); err != nil {
				return fmt.Errorf("proof artifact: %w", err)
			}
		}
		return nil
	})
}

func insertReservedCapture(
	ctx context.Context,
	db sqlcgen.DBTX,
	fence proof.Fence,
	capture Capture,
	run EvidenceRun,
) error {
	var reservation string
	if err := db.QueryRowContext(ctx, "SELECT reservation FROM proof_runs WHERE work_id=? AND generation=?", fence.WorkID, fence.Generation).
		Scan(&reservation); err != nil {
		return proofLookupError(err)
	}
	var id reservationIdentity
	if json.Unmarshal([]byte(reservation), &id) != nil {
		return proof.ErrIntegrity
	}
	if id.Stage != "" {
		// Project controls run against the candidate. Their semantic phase and
		// ownership live in the proof ledger, outside the gatherer namespace.
		run.Item = stageWritePrefix + id.Stage + "/" + capture.ID
		if run.Phase != "red" {
			run.Phase = "green"
		}
	}
	return insertProofCapture(ctx, db, capture, run)
}
