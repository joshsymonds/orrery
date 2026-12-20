package enginehost

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"google.golang.org/protobuf/proto"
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
	w.rows[s.ID] = store.StepRow{ID: s.ID, ReadOnly: s.ReadOnly, Unjudged: s.Unjudged, Role: s.Role, Agent: s.Agent,
		Epic: s.Epic, Workspace: s.Workspace, Revision: s.Revision, End: "done",
		Result: fmt.Sprintf(`{"status":"done","reason":"scope","assertion":"message","basis":"defect","tests":["TestCheck"],"literal":"","uncertainties":%s}`, w.doubts)}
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
		m := ProofModel{Steps: w, Reader: w, Access: proof.Access{Principal: proof.Principal{ID: "session", Kind: "session"}},
			Start: StepStart{ID: id, Agent: "verifier", Role: "evidence-judge", Workspace: "repo", Epic: "change", Revision: "solution",
				Caller: store.EpicCaller{Session: "session"}}}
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
