package store

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// recoveryJudgment builds one judgment on the interrupted attempt as the driver files it: a request and the decision
// that answers it. The caller chooses the identity and the action.
func recoveryJudgment(
	a runFixture,
	id, action string,
	attempt *v1.ProofRecord_Attempt,
	observed string,
) (req, d *proof.Record) {
	req, d = a.node(id), a.node(id+"/decision")
	req.RequestId, d.RequestId = req.Id, req.Id
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver: a.primary,
			Operation: &v1.ProofRecord_Request_Recovery{
				Recovery: &v1.ProofRecord_Recovery{
					AttemptId:      attempt.AttemptId,
					Generation:     1,
					Consumers:      attempt.Consumers,
					ObservationIds: []string{observed},
					Interruption:   "unresolved members",
				},
			},
		},
	}
	d.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation: &v1.ProofRecord_Decision_Recovery{
				Recovery: &v1.ProofRecord_RecoveryDecision{
					Action:             action,
					PriorAttemptId:     attempt.AttemptId,
					ExpectedGeneration: 1,
					Consumers:          attempt.Consumers,
					Instructions:       "resolve the blocker before offering work again",
				},
			},
		},
	}
	return req, d
}

// filedRecord returns the bytes the ledger holds for one record. Earlier judgments must stay byte-identical.
func filedRecord(t *testing.T, a runFixture, id string) []byte {
	t.Helper()
	var data []byte
	if err := a.runs.Ledger.read.QueryRowContext(t.Context(), "SELECT record_pb FROM proof_records WHERE id=$1", id).
		Scan(&data); err != nil {
		t.Fatal(err)
	}
	return data
}

// A judgment after a committed resume is a new judgment on the same attempt, so the store must accept it under its own
// identity. The committed resume stays the durable predecessor across a restart. Its duplicate stays refused, and a
// replayed commit changes nothing.
func TestRecoveryJudgmentAfterCommittedResume(t *testing.T) {
	for _, second := range []string{"replace", "cancel"} {
		t.Run(second, func(t *testing.T) {
			a, records, _, _ := interruptedRun(t)
			attempt, observed := records[0].GetAttempt(), records[1].Id
			req1, d1 := recoveryJudgment(a, "judge-1", "resume", attempt, observed)
			ev1 := a.next(t, "judge-1", req1, d1)
			if _, err := a.runs.Recover(t.Context(), ev1, d1.GetDecision().GetRecovery()); err != nil {
				t.Fatalf("commit resume: %v", err)
			}
			work, err := a.runs.RecoverableRun(t.Context(), a.event.Authority, a.event.Fence)
			if err != nil || work.Judgment == nil || work.Judgment.Id != d1.Id {
				t.Fatalf("committed resume is not the predecessor: %v %v", work.Judgment, err)
			}

			// The same identity with another decision is a duplicate, and the store still refuses it.
			dup, dupDecision := recoveryJudgment(a, "judge-1", second, attempt, observed)
			_, err = a.runs.Recover(
				t.Context(),
				a.next(t, "judge-1-duplicate", dup, dupDecision),
				dupDecision.GetDecision().GetRecovery(),
			)
			if !errors.Is(err, proof.ErrConflict) {
				t.Fatalf("duplicate judgment: got %v, want conflict", err)
			}

			// Restart. The predecessor survives, and replaying the committed resume returns it unchanged.
			a.reopen(t)
			work, err = a.runs.RecoverableRun(t.Context(), a.event.Authority, a.event.Fence)
			if err != nil || work.Judgment == nil || work.Judgment.Id != d1.Id {
				t.Fatalf("predecessor after restart: %v %v", work.Judgment, err)
			}
			if _, err = a.runs.Recover(t.Context(), ev1, d1.GetDecision().GetRecovery()); err != nil {
				t.Fatalf("replay of committed resume: %v", err)
			}

			// The successor files under its own identity. The committed resume is not rewritten.
			req2, d2 := recoveryJudgment(a, "judge-2", second, attempt, observed)
			records2 := []*proof.Record{req2, d2}
			if second == "replace" {
				next := proto.CloneOf(a.event.Write.Records[len(a.event.Write.Records)-1])
				next.Id, next.RequestId = "replacement", "replacement"
				next.GetRequest().GetExecution().Generation = 2
				next.GetRequest().GetExecution().Members = []string{"close"}
				records2 = append(records2, next)
			}
			before := filedRecord(t, a, d1.Id)
			w, err := a.runs.Recover(t.Context(), a.next(t, "judge-2", records2...), d2.GetDecision().GetRecovery())
			if err != nil {
				t.Fatalf("successor judgment %s refused: %v", second, err)
			}
			if second == "replace" && (w.Generation != 2 || len(w.Remaining) != 1) {
				t.Fatalf("replacement: generation %d remaining %v", w.Generation, w.Remaining)
			}
			if string(before) != string(filedRecord(t, a, d1.Id)) {
				t.Fatal("committed resume was rewritten")
			}
		})
	}
}
