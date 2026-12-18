package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TestRetiredProofCaptureEnds checks that a running capture whose proof attempt retired can be ended through its open briefs,
// and that a capture whose attempt is still live is refused. The brief of a retired capture ends not captured, rather than
// going back to waiting, so no gatherer runs the retired gate again.
func TestRetiredProofCaptureEnds(t *testing.T) {
	ctx := t.Context()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "retired.db"))
	exec := func(stmt string) {
		t.Helper()
		if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
			_, err := db.ExecContext(ctx, stmt)
			return err
		}); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(
		`INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
VALUES ('one','repo','change','','','','','','','running',1,2)`,
	)
	exec(`INSERT INTO proof_writes VALUES(1,'one','original','hash',0,'snapshot')`)
	exec(`INSERT INTO proof_records VALUES
 ('source',1,1,'request','req','contract',1,1,'R1',decode('0102','hex')),
 ('manifest',1,1,'manifest','req','contract',1,1,'R1',decode('0103','hex'))`)
	exec(`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
VALUES('w',1,'repo','{}','source','manifest','running')`)

	created := time.Unix(1700000000, 0)
	capture := Capture{
		ID: "cap", Epic: "one", Repository: "repo", Step: "step", Role: "gatherer", Runner: "gate",
		Commit: "abc", Argv: []string{"true"}, Limit: 60, Created: created,
	}
	run := EvidenceRun{ID: "brief", Epic: "one", Item: "proof-stage/x/cap", Revision: "abc", Phase: "green"}
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return insertProofCapture(ctx, db, capture, run)
	}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO proof_placements VALUES('w',1,'cap',decode('01','hex'))`)

	const reason = "proof attempt retired before its capture ended"
	end := EvidenceCapture{NotCaptured: reason, At: created.Add(time.Minute)}

	t.Run("live attempt is refused and its capture keeps running", func(t *testing.T) {
		retired, err := s.ProofCaptureRetired(ctx, "cap")
		if err != nil || retired {
			t.Fatalf("live attempt: retired=%v err=%v, want false", retired, err)
		}
		if _, err := s.EndRetiredProofCapture(ctx, "cap", end); err == nil {
			t.Fatal("ending the capture of a live attempt succeeded")
		}
		got, err := s.Capture(ctx, "cap")
		if err != nil || !got.Ended.IsZero() || got.NotCaptured != "" {
			t.Fatalf("live capture ended: %+v, %v", got, err)
		}
	})

	exec(`UPDATE proof_runs SET state='retired' WHERE work_id='w'`)

	t.Run("retired attempt ends its capture and its brief ends, not released", func(t *testing.T) {
		retired, err := s.ProofCaptureRetired(ctx, "cap")
		if err != nil || !retired {
			t.Fatalf("retired attempt: retired=%v err=%v, want true", retired, err)
		}
		moved, err := s.EndRetiredProofCapture(ctx, "cap", end)
		if err != nil {
			t.Fatal(err)
		}
		if len(moved) != 1 || moved[0].ID != "brief" {
			t.Fatalf("moved briefs = %+v, want the brief", moved)
		}
		got, err := s.Capture(ctx, "cap")
		if err != nil || got.Ended.IsZero() || got.NotCaptured != reason {
			t.Fatalf("capture after end: %+v, %v", got, err)
		}
		brief, err := s.EvidenceRun(ctx, "brief")
		if err != nil {
			t.Fatal(err)
		}
		if brief.State != runEnded || brief.NotCaptured != reason {
			t.Fatalf(
				"brief after end = state %q not_captured %q, want ended with the reason",
				brief.State,
				brief.NotCaptured,
			)
		}
	})
	t.Run("ended capture is refused a second end", func(t *testing.T) {
		if _, err := s.EndRetiredProofCapture(ctx, "cap", end); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("second end: err = %v, want proof.ErrStale", err)
		}
	})
}

// TestRetiredProofCaptureAmbiguousWork checks that a capture of a retired generation is not ended while its work has a live
// generation. The live generation may hold the gate the retired one left, so that gate's holder is not stopped.
func TestRetiredProofCaptureAmbiguousWork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "ambiguous.db"))
	exec := func(stmt string) {
		t.Helper()
		if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
			_, err := db.ExecContext(ctx, stmt)
			return err
		}); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(
		`INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
VALUES ('one','repo','change','','','','','','','running',1,2)`,
	)
	exec(`INSERT INTO proof_writes VALUES(1,'one','original','hash',0,'snapshot')`)
	exec(`INSERT INTO proof_records VALUES
 ('source',1,1,'request','req','contract',1,1,'R1',decode('0102','hex')),
 ('manifest',1,1,'manifest','req','contract',1,1,'R1',decode('0103','hex'))`)
	exec(`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
VALUES('w',1,'repo','{}','source','manifest','retired')`)
	exec(`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
VALUES('w',2,'repo','{}','source','manifest','running')`)

	created := time.Unix(1700000000, 0)
	capture := Capture{
		ID: "cap", Epic: "one", Repository: "repo", Step: "step", Role: "gatherer", Runner: "gate",
		Commit: "abc", Argv: []string{"true"}, Limit: 60, Created: created,
	}
	run := EvidenceRun{ID: "brief", Epic: "one", Item: "proof-stage/x/cap", Revision: "abc", Phase: "green"}
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return insertProofCapture(ctx, db, capture, run)
	}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO proof_placements VALUES('w',1,'cap',decode('01','hex'))`)

	end := EvidenceCapture{NotCaptured: "proof attempt retired", At: created.Add(time.Minute)}
	retired, err := s.ProofCaptureRetired(ctx, "cap")
	if err != nil || retired {
		t.Fatalf("retired generation under a live generation: retired=%v err=%v, want false", retired, err)
	}
	if _, err := s.EndRetiredProofCapture(ctx, "cap", end); err == nil {
		t.Fatal("ending a capture whose work has a live generation succeeded")
	}
	got, err := s.Capture(ctx, "cap")
	if err != nil || !got.Ended.IsZero() {
		t.Fatalf("capture ended under a live generation: %+v, %v", got, err)
	}
}
