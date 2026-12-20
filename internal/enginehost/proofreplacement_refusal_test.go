package enginehost

import (
	"errors"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestReportedRefusalBeforeReplacement(t *testing.T) {
	t.Parallel()
	activation, err := proof.FreezeActivation(proof.ActivationSpec{
		Actor: "session", Authority: "pin", Change: "yes", Candidate: "tip", Node: "merge",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, reported := range []bool{true, false} {
		p := newProofReplay()
		p.auth.Access.Stage = proof.StageKey{Stage: "integrate", Activation: activation}
		r := &receiverReplay{proofReplay: p, progress: map[string]proof.StageProgress{}}
		p.host.Ledger, p.host.Services.Application = r, r
		w := &p.work
		w.Completed = nil
		w.Remaining = []string{"missing"}
		if !reported {
			w.Observations[0].GetObservation().Members[0].State = proofMissing
			w.Remaining = append(w.Remaining, "done")
		}
		w.Source.Execution.Consumers = nil
		for i, member := range []string{"missing", "done"} {
			owner := &w.Owners[i]
			owner.Receiver.Scope = w.Source.Inputs.Receiver.Scope
			owner.Receiver.Obligation = owner.Receiver.ConsumerId
			owner.Expectation.GetExpectation().Member = member
			owner.Members = []string{member}
			w.Source.Execution.Consumers = append(w.Source.Execution.Consumers, owner.Receiver)
		}
		w.Attempt.Consumers = w.Source.Execution.Consumers
		driver := runDriver{host: p.host, auth: p.auth, work: *w}
		for range 2 {
			// Replay the retained report if recovery stops before committing the successor.
			if err = driver.settle(t.Context(), driver.reports()); !errors.Is(err, proof.ErrUnavailable) {
				t.Fatalf("settle did not reach replacement: %v", err)
			}
			next := p.recovered.Records[3].GetRequest().GetExecution()
			if driver.work.Completed != nil || !slices.Equal(next.Members, w.Remaining) || len(r.requests) != 1 {
				t.Fatalf(
					"completion %v, replacement %v, applications %d",
					driver.work.Completed,
					next.Members,
					len(r.requests),
				)
			}
			if !reported {
				if len(r.progress) != 0 {
					t.Fatalf("replaceable gap was returned early: %+v", r.progress)
				}
				continue
			}
			row := r.progress["no"]
			if len(r.progress) != 1 || row.Key != p.auth.Access.Stage || row.Disposition != proof.Outstanding ||
				row.RequestID != r.requests[0].Id || row.ApplicationID != p.filed[r.requests[0].Id].Id ||
				slices.ContainsFunc(
					next.Consumers,
					func(c *v1.ProofRecord_Consumer) bool { return c.Obligation == "no" },
				) {
				t.Fatalf("reported refusal lost before replacement: %+v, successor %v", r.progress, next)
			}
		}
	}
}
