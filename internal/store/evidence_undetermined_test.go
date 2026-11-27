package store

import (
	"testing"
)

// evidenceRunsRebuildDownAndUp is the walk's check of 00142_evidence_runs_rebuild.sql: a run stored judged undetermined
// at the migration keeps its judge reason through the Down, with no verdict, since the version before holds none, and
// keeps both through the Up, which reads it as not retried.
func evidenceRunsRebuildDownAndUp() migrationCheck {
	const id = "run-undetermined"
	read := func(t *testing.T, s *Store, when string) (string, string) {
		t.Helper()
		var verdict, reason string
		if err := s.db.DB.QueryRow(`SELECT verdict, judge_reason FROM evidence_runs WHERE id = ?`, id).
			Scan(&verdict, &reason); err != nil {
			t.Fatalf("read run %s: %v", when, err)
		}
		return verdict, reason
	}
	return migrationCheck{
		// The seed and the checks read and write with SQL, since the store's reads and writes name the newest schema's
		// columns.
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO evidence_runs
				(id, epic, item, revision, phase, source, state, spec, verdict, judge_reason, created)
				VALUES (?, 'repo/epic', 'R1', 'rev', 'green', 'captured', 'ended', '{}', 'undetermined', 'missing: x', 1)`,
				id); err != nil {
				t.Fatalf("insert run: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if verdict, reason := read(t, s, "after Down"); verdict != "" || reason != "missing: x" {
				t.Errorf("run after Down = verdict %q reason %q, want no verdict and its reason", verdict, reason)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if verdict, reason := read(t, s, "after Up"); verdict != "" || reason != "missing: x" {
				t.Errorf("run after Up = verdict %q reason %q, want no verdict and its reason", verdict, reason)
			}
			var retried int
			if err := s.db.DB.QueryRow(`SELECT retried FROM evidence_runs WHERE id = ?`, id).
				Scan(&retried); err != nil ||
				retried != 0 {
				t.Errorf("run after Up = retried %d (err %v), want not retried", retried, err)
			}
		},
	}
}

// reproRulingEndsDownAndUp is the walk's check of 00143_repro_ruling_ends.sql: a ruling stored undetermined at the
// migration, with its step's end, keeps its reason through the Down, with no verdict and no step end, which the version
// before holds none of, and reads with no step end after the Up.
func reproRulingEndsDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO repro_rulings
				(epic, repro_check, judge, step, verdict, reason, created, step_end)
				VALUES ('repo/epic', 'check-1', 0, 'step-1', 'undetermined', 'missing: x', 1, 'gate_failed')`); err != nil {
				t.Fatalf("insert ruling: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			var verdict, reason string
			if err := s.db.DB.QueryRow(`SELECT verdict, reason FROM repro_rulings WHERE repro_check = 'check-1'`).
				Scan(&verdict, &reason); err != nil || verdict != "" || reason != "missing: x" {
				t.Errorf("ruling after Down = verdict %q reason %q (err %v), want no verdict and its reason",
					verdict, reason, err)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			var verdict, end string
			if err := s.db.DB.QueryRow(`SELECT verdict, step_end FROM repro_rulings WHERE repro_check = 'check-1'`).
				Scan(&verdict, &end); err != nil || verdict != "" || end != "" {
				t.Errorf("ruling after Up = verdict %q step end %q (err %v), want neither", verdict, end, err)
			}
		},
	}
}

// TestAmendmentOutcomesNameAnUndeterminedJudge: an amendment's red its judge found undetermined refuses the amendment,
// since it does not show that the new item fails at the base, and names the judge's reason; a green its judge found
// undetermined did not pass, and its outcome names the judge's reason, which says what was missing.
func TestAmendmentOutcomesNameAnUndeterminedJudge(t *testing.T) {
	t.Parallel()
	amendment := EvidenceAmendment{Base: "base-1", StoredBase: "stored-2"}
	undetermined := EvidenceRun{
		ID:          "run-1",
		Verdict:     "undetermined",
		JudgeReason: "the log names no test; missing evidence: the output of TestX",
	}
	wantRefusal := "the red run run-1 of the new item at the epic's base base-1 was judged undetermined, so it does " +
		"not show that the new item fails at the base: the log names no test; missing evidence: the output of TestX"
	if got := redRefusal(amendment, undetermined); got != wantRefusal {
		t.Errorf("redRefusal = %q, want %q", got, wantRefusal)
	}
	wantOutcome := "the green run run-1 at the stored base stored-2 did not pass: verdict undetermined, exit 0: " +
		"the log names no test; missing evidence: the output of TestX"
	if got := greenOutcome(amendment, undetermined, NodeCheck{}, ""); got != wantOutcome {
		t.Errorf("greenOutcome = %q, want %q", got, wantOutcome)
	}
}
