package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// judgmentLedger files recovery writes as the store does. A record identity already filed is a conflict. A committed
// resume becomes the run's predecessor, as the store reads it back.
type judgmentLedger struct {
	*proofReplay
	filed    map[string]bool
	requests []string
}

func (l *judgmentLedger) Recover(
	_ context.Context,
	e proof.RunEvent,
	decision *v1.ProofRecord_RecoveryDecision,
) (proof.RunWork, error) {
	for _, rec := range e.Write.Records {
		if l.filed[rec.Id] {
			return proof.RunWork{}, proof.ErrConflict
		}
	}
	for _, rec := range e.Write.Records {
		l.filed[rec.Id] = true
	}
	l.requests = append(l.requests, e.Write.Records[0].Id)
	if decision.Action == recoveryResume {
		l.work.Judgment = e.Write.Records[1]
	}
	return l.work, nil
}

// A committed resume is followed by the settle pass, which finds the same unresolved members and asks again with the
// same cause. The second judgment must have its own identity and explain the first one. Its cancel is the planner's.
func TestRecoveryJudgmentAfterCommittedResume(t *testing.T) {
	p := newProofReplay()
	p.work.Completed = nil
	p.work.Remaining = []string{"missing"}
	ledger := &judgmentLedger{proofReplay: p, filed: map[string]bool{}}
	p.host.Services.Ownership = ledger
	actions := []string{recoveryResume, "cancel"}
	var reasons []string
	p.host.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		rec := j.Request.GetRequest().GetRecovery()
		if rec == nil {
			return p.answer(ctx, j)
		}
		reasons = append(reasons, j.Request.Reason)
		action := actions[len(reasons)-1]
		r := proto.CloneOf(j.Request)
		r.Payload = &v1.ProofRecord_Decision_{
			Decision: &v1.ProofRecord_Decision{
				RequestRecordId: r.Id,
				Operation: &v1.ProofRecord_Decision_Recovery{
					Recovery: &v1.ProofRecord_RecoveryDecision{
						Action:             action,
						PriorAttemptId:     rec.AttemptId,
						ExpectedGeneration: rec.Generation,
						Instructions:       "retry cleanup",
					},
				},
			},
		}
		return r, nil
	})

	d := runDriver{host: p.host, auth: p.auth, work: p.work}
	err := d.recover(t.Context(), "unresolved members")
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("second judgment: got %v, want the planner's cancel", err)
	}
	if len(ledger.requests) != 2 || len(reasons) != 2 {
		t.Fatalf("judgments: filed %v, asked %d", ledger.requests, len(reasons))
	}
	first := "recover-" + signalIdentity("yes", "", "unresolved members", fmt.Sprint([]string{"obs"}))
	if ledger.requests[0] != first {
		t.Fatalf("first judgment identity changed: got %s, want %s", ledger.requests[0], first)
	}
	if ledger.requests[1] == first {
		t.Fatalf("successive judgment reused identity %s", first)
	}
	if !strings.Contains(reasons[1], first+decisionSuffix) || !strings.Contains(reasons[1], recoveryResume) {
		t.Fatalf("successive judgment does not explain the committed resume: %q", reasons[1])
	}
}
