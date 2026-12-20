package main

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type partialGate struct{ *groupPlacement }

func (g partialGate) Observe(
	ctx context.Context, a proof.RunAuthority, w proof.RunWork, retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if w.Generation == 1 {
		w.Source.Execution = proto.CloneOf(w.Source.Execution)
		w.Source.Execution.Members = []string{"whole-lint"}
	}
	return g.groupPlacement.Observe(ctx, a, w, retain)
}

func (g partialGate) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	rec := j.Request.GetRequest().GetRecovery()
	if rec == nil || rec.Generation != 1 {
		return g.groupPlacement.Decide(ctx, j)
	}
	answer := proto.CloneOf(j.Request)
	answer.Reason = "Retain the lint result and measure the missing witness"
	answer.Payload = &v1.ProofRecord_Decision_{Decision: &v1.ProofRecord_Decision{
		RequestRecordId: j.Request.Id,
		Operation: &v1.ProofRecord_Decision_Recovery{Recovery: &v1.ProofRecord_RecoveryDecision{
			Action:             "replace",
			PriorAttemptId:     rec.AttemptId,
			ExpectedGeneration: rec.Generation,
			Consumers:          rec.Consumers,
		}},
	}}
	return answer, nil
}

// Use the production ownership, admission checks and stage progress. A
// successful lint report must survive a replacement of the socket witness.
func TestReviewedGroupReplacement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newGroupStage(t)
	s.placement.finish = true
	g := partialGate{s.placement}
	s.runs.Services.Executor, s.runs.Services.Model = g, g
	due := groupObligations()
	for range 2 {
		if err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
			t.Fatal(err)
		}
		rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for i, member := range due {
			row := groupRow(rows, member)
			if row == nil || !row.Resolved() {
				t.Fatalf("missing judgment for %s", member)
			}
			cited := row.Verdicts.Execution.ObservationIds
			want := []string{
				"controlled-observation-controlled-capture-1",
				"controlled-observation-controlled-capture-2",
			}
			if len(cited) != 1 || cited[0] != want[i] {
				t.Fatalf("%s cited %q, want %s", member, cited, want[i])
			}
		}
		if n := g.launches.Load(); n != 2 {
			t.Fatalf("launched %d attempts, want original and one replacement", n)
		}
	}
}
