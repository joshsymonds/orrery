package main

import (
	"context"
	"errors"
	"slices"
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
	if rec == nil {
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

type interruptedGate struct{ partialGate }

func (g interruptedGate) Observe(
	ctx context.Context, a proof.RunAuthority, w proof.RunWork, retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if w.Generation == 2 {
		return nil, proof.ErrUnavailable
	}
	return g.partialGate.Observe(ctx, a, w, retain)
}

func (g interruptedGate) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	if j.Request.GetRequest().GetRecovery().GetGeneration() == 2 {
		return nil, proof.ErrUnavailable
	}
	return g.partialGate.Decide(ctx, j)
}

func TestGroupedReplacementDetach(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newGroupStage(t)
	s.placement.finish = true
	g := interruptedGate{partialGate{s.placement}}
	s.runs.Services.Executor, s.runs.Services.Model = g, g
	due := []string{"whole-lint", "whole-race", "whole-sockets", "whole-budget"}
	g.coverage = map[string][]string{"go-whole": due}
	if err := s.driver.RunBinding(
		ctx,
		s.a,
		s.spec,
		s.binding,
		*s.pin,
		"",
		due,
		nil,
	); !errors.Is(
		err,
		proof.ErrUnavailable,
	) {
		t.Fatalf("stop after replacement launch: %v", err)
	}
	reload := func(n int) proof.RunWork {
		t.Helper()
		works, err := s.runs.Services.Ownership.Recoverable(ctx, s.a)
		if err != nil || len(works) != 1 || len(works[0].Owners) != n {
			t.Fatalf("want %d attached receivers, got %d runs: %v", n, len(works), err)
		}
		return works[0]
	}
	w := reload(3)
	if w.Generation != 2 {
		t.Fatalf("generation %d", w.Generation)
	}
	canceled := w.Owners[0]
	if err := s.runs.Detach(ctx, s.a, w.Fence, canceled.Receiver); err != nil {
		t.Fatal(err)
	}
	remaining := reload(2)
	if !proto.Equal(w.Attempt, remaining.Attempt) || !proto.Equal(w.Source.Execution, remaining.Source.Execution) {
		t.Fatal("detach rewrote an existing launch")
	}
	s.runs.Services.Model = g.partialGate
	if err := s.runs.Resume(ctx, s.a); err != nil {
		t.Fatal(err)
	}
	last := reload(2)
	if last.Generation != 3 || len(last.Source.Execution.Members) != 2 ||
		slices.Contains(last.Source.Execution.Members, canceled.Members[0]) ||
		len(last.Attempt.Consumers) != 2 {
		t.Fatalf("replacement included canceled work %v", last.Source.Execution)
	}
}
