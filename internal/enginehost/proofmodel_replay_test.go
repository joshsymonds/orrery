package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type witnessSteps struct {
	stageProbe
	rows   map[string]store.StepRow
	starts int
	doubts string
}

func (w *witnessSteps) Start(_ context.Context, s StepStart) (string, error) {
	if _, ok := w.rows[s.ID]; ok {
		return "", ErrStepExists
	}
	w.starts++
	w.rows[s.ID] = store.StepRow{
		ID:        s.ID,
		ReadOnly:  s.ReadOnly,
		Unjudged:  s.Unjudged,
		Role:      s.Role,
		Agent:     s.Agent,
		Epic:      s.Epic,
		Workspace: s.Workspace,
		Revision:  s.Revision,
		End:       "done",
		Result: fmt.Sprintf(
			`{"status":"done","reason":"scope","assertion":"message","basis":"defect","tests":["TestCheck"],"literal":"","uncertainties":%s}`,
			w.doubts,
		),
	}
	return s.ID, nil
}

func (w *witnessSteps) Step(_ context.Context, id string) (store.StepRow, error) {
	row, ok := w.rows[id]
	if !ok {
		return row, store.ErrNoStep
	}
	return row, nil
}

func (w *witnessSteps) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	row, err := w.Step(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	sub.Offer(row)
	return sub, nil
}

func TestWitnessStepReplay(t *testing.T) {
	t.Parallel()
	w := &witnessSteps{rows: map[string]store.StepRow{}, doubts: `["unspecified test"]`}
	receiver := &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "change", Candidate: "base"},
		Task: "T1", TaskVersion: 1, Slot: proto.Uint32(0), Requirement: "R1"}
	item := evidence.Item{Conclusion: "message", Tests: []string{"check_test.go"}}
	identify := func(id string) error {
		m := ProofModel{
			Steps:  w,
			Reader: w,
			Access: proof.Access{Principal: proof.Principal{ID: "session", Kind: "session"}},
			Start: StepStart{
				ID:        id,
				Agent:     "verifier",
				Role:      "evidence-judge",
				Workspace: "repo",
				Epic:      "change",
				Revision:  "solution",
				Caller:    store.EpicCaller{Session: "session"},
			},
		}
		_, _, err := m.IdentifyClaim(t.Context(), receiver, item, "whole")
		return err
	}
	const first = "12345678901234567890123456789012"
	for range 2 {
		if err := identify(first); !errors.Is(err, proof.ErrUnavailable) {
			t.Fatalf("ambiguity: %v", err)
		}
	}
	if w.starts != 1 {
		t.Fatalf("same unresolved input made %d starts", w.starts)
	}
	w.doubts = "[]"
	const retry = "12345678901234567890123456789013"
	for range 2 {
		if err := identify(retry); err != nil {
			t.Fatal(err)
		}
	}
	if w.starts != 2 {
		t.Fatalf("retry and replay made %d total starts", w.starts)
	}
}

func TestWitnessIdentity(t *testing.T) {
	t.Parallel()
	spec := proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "change", PolicyDigest: "policy"}
	req := TaskProofRequest{Stage: TaskWitness, Task: "T1", Version: 1, Try: 1, Slot: proto.Uint32(0), Change: "change",
		Base: "base", Candidate: "solution", Run: "green", Baseline: "red", Requirement: "R1",
		Item: evidence.Item{Conclusion: "wire round trip"}}
	key := func(r TaskProofRequest, s proof.ActivationSpec) string {
		t.Helper()
		inputs, err := r.WitnessInputs(s)
		if err != nil {
			t.Fatal(err)
		}
		id, err := WitnessStepID(inputs)
		if err != nil || checkID(id) != nil {
			t.Fatalf("identification id %q: %v", id, err)
		}
		return id
	}
	first := key(req, spec)
	if key(req, spec) != first {
		t.Fatal("identical input changed")
	}
	for _, change := range []func(*TaskProofRequest){
		func(r *TaskProofRequest) { r.Rerun++ },
		func(r *TaskProofRequest) { r.Baseline = "other" },
		func(r *TaskProofRequest) { r.Candidate = "other" },
		func(r *TaskProofRequest) { r.Version++ },
		func(r *TaskProofRequest) { r.Slot = proto.Uint32(1) },
		func(r *TaskProofRequest) { r.Requirement = "R2" },
		func(r *TaskProofRequest) { r.Item.Conclusion = "other" },
	} {
		edited := req
		change(&edited)
		if key(edited, spec) == first {
			t.Fatalf("shared across distinct requests: %+v", edited)
		}
	}
	spec.Actor = "replacement"
	if key(req, spec) == first {
		t.Fatal("shared across directors")
	}
}

func TestInterruptedWitnessIdentity(t *testing.T) {
	t.Parallel()
	const first = "12345678901234567890123456789012"
	w := &witnessSteps{rows: map[string]store.StepRow{}}
	m := ProofModel{Reader: w, Start: StepStart{ID: first, Revision: "solution", Epic: "change"}}
	next := first
	for _, end := range []string{stepStoppedEnd, stepRestartedEnd} {
		w.rows[next] = store.StepRow{
			ID:       next,
			ReadOnly: true,
			Unjudged: true,
			Revision: "solution",
			Epic:     "change",
			End:      end,
		}
		id, existing, err := m.witnessStep(t.Context())
		if err != nil || existing || id == next || id == first {
			t.Fatalf("%s: %s %t %v", end, id, existing, err)
		}
		next = id
	}
	w.rows[next] = store.StepRow{ID: next, ReadOnly: true, Unjudged: true, Revision: "solution", Epic: "change"}
	if id, existing, err := m.witnessStep(t.Context()); id != next || !existing || err != nil {
		t.Fatalf("observe live: %s %t %v", id, existing, err)
	}
	m.Start.Revision = "another"
	if _, _, err := m.witnessStep(t.Context()); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("stale step: %v", err)
	}
}

func TestFailedWitnessStepNeedsPlanner(t *testing.T) {
	t.Parallel()
	const first = "12345678901234567890123456789012"
	row := store.StepRow{
		ID:       first,
		ReadOnly: true,
		Unjudged: true,
		Revision: "tip",
		Epic:     "change",
		End:      "failed",
		Reason:   "process lost",
	}
	w := &witnessSteps{rows: map[string]store.StepRow{first: row}}
	m := ProofModel{Steps: w, Reader: w, Start: StepStart{ID: first, Revision: "tip", Epic: "change"}}
	_, existing, err := m.witnessStep(t.Context())
	if existing || err == nil || !strings.Contains(err.Error(), row.Reason) || !strings.Contains(err.Error(), first) {
		t.Fatalf(
			"terminal step loss must be actionable instead of silently observing the failed step forever: existing=%v, err=%v",
			existing,
			err,
		)
	}
}
