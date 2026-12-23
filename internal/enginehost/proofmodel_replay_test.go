package enginehost

import (
	"context"
	"errors"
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
	rows    map[string]store.StepRow
	starts  int
	answer  string
	doubts  string
	race    bool
	fail    bool
	refused error
	finish  string
}

func (w *witnessSteps) Start(_ context.Context, s StepStart) (string, error) {
	if w.refused != nil {
		return "", w.refused
	}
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
		Result:    strings.Replace(identifiedSetup, `"uncertainties":[]`, `"uncertainties":`+w.doubts, 1),
	}
	if w.answer != "" {
		row := w.rows[s.ID]
		row.Result = w.answer
		w.rows[s.ID] = row
	}
	if w.race {
		return "", ErrStepExists
	}
	if w.fail {
		row := w.rows[s.ID]
		row.End, row.Fault, row.Reason, row.Result = "failed", "start", "no process", ""
		w.rows[s.ID] = row
		return s.ID, errors.New("start failed")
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
	if row.End == "" && w.finish != "" {
		row.End, row.Reason = w.finish, "node unavailable"
		w.rows[row.ID] = row
	}
	sub.Offer(row)
	return sub, nil
}

func TestWitnessStepReplay(t *testing.T) {
	t.Parallel()
	w := &witnessSteps{rows: map[string]store.StepRow{}, doubts: `["unspecified test"]`}
	receiver := &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "change", Candidate: "base"},
		Task: "T1", TaskVersion: 1, Slot: proto.Uint32(0), Requirement: "R1"}
	_, _, item := claimFixture(&assessProbe{})
	identify := func(id string) error {
		m := ProofModel{
			Steps:  w,
			Reader: w,
			Access: proof.Access{
				Principal:  proof.Principal{ID: "session", Kind: "session"},
				Authorizer: &assessProbe{},
			},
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
		_, _, err := m.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, "whole")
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
	var m ProofModel
	receiver := &v1.ProofRecord_Consumer{Task: req.Task, Slot: req.Slot}
	key := func(r TaskProofRequest, s proof.ActivationSpec) string {
		t.Helper()
		inputs, err := r.WitnessInputs(s)
		if err != nil {
			t.Fatal(err)
		}
		id, err := m.WitnessStepID(inputs, receiver, r.IdentifyAfter, nil)
		if err != nil || checkID(id) != nil {
			t.Fatalf("identification id %q: %v", id, err)
		}
		return id
	}
	first := key(req, spec)
	retry := req
	retry.IdentifyAfter = first
	second := key(retry, spec)
	if second == first || key(retry, spec) != second {
		t.Fatal("identification retry must be distinct and replayable")
	}
	before, err := req.WitnessInputs(spec)
	if err != nil {
		t.Fatal(err)
	}
	after, err := retry.WitnessInputs(spec)
	if err != nil || before.InputDigest != after.InputDigest {
		t.Fatal("identification retry changed the receipt inputs")
	}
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
	for _, start := range []StepStart{{Agent: "other"}, {Role: "other"}, {Workspace: "other"}} {
		m.Start = start
		if key(req, spec) == first {
			t.Fatal("same identification with changed verifier or workspace")
		}
	}
	m.Start = StepStart{}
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
	_, _, err := m.witnessStep(t.Context())
	if _, ok := errors.AsType[*WitnessStepError](err); !ok {
		t.Fatalf("stale step: %v", err)
	}
}

func TestFailedWitnessStepNeedsPlanner(t *testing.T) {
	t.Parallel()
	const first = "12345678901234567890123456789012"
	for _, failure := range []struct{ end, fault string }{
		{"failed", "start"}, {"failed", ""}, {"checks_failed", ""}, {"escalated", ""}} {
		row := store.StepRow{
			ID:       first,
			ReadOnly: true,
			Unjudged: true,
			Revision: "tip",
			Epic:     "change",
			End:      failure.end,
			Fault:    failure.fault,
			Reason:   "process lost",
		}
		w := &witnessSteps{rows: map[string]store.StepRow{first: row}}
		m := ProofModel{Steps: w, Reader: w, Start: StepStart{ID: first, Revision: "tip", Epic: "change"}}
		_, existing, err := m.witnessStep(t.Context())
		_, process := errors.AsType[*WitnessStepError](err)
		if existing || err == nil || !process || w.starts != 0 || !strings.Contains(err.Error(), row.Reason) ||
			!strings.Contains(
				err.Error(),
				first,
			) || !strings.Contains(err.Error(), failure.end) || !strings.Contains(err.Error(), failure.fault) {
			t.Errorf("terminal verifier loss %s/%s: existing=%v, err=%v", failure.end, failure.fault, existing, err)
		}
	}
}

func TestWitnessStartRaceAndFailure(t *testing.T) {
	t.Parallel()
	const first = "12345678901234567890123456789012"
	for _, fail := range []bool{true, false} {
		w := &witnessSteps{rows: map[string]store.StepRow{}, doubts: "[]", fail: fail, race: !fail}
		m, receiver, item := claimFixture(&assessProbe{})
		m.Steps, m.Reader, m.Start.ID = w, w, first
		for range 2 {
			claim, _, err := m.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, "full claim")
			if fail {
				failure, ok := errors.AsType[*WitnessStepError](err)
				if !ok || failure.Step != first || failure.Reason != "no process" {
					t.Errorf("lost failed start: %v", err)
				}
			} else if err != nil || claim == nil {
				t.Errorf("lost concurrent step: %v", err)
			}
		}
		if w.starts != 1 {
			t.Errorf("starts=%d", w.starts)
		}
	}
}

func TestWitnessAbbreviatedCommit(t *testing.T) {
	t.Parallel()
	const first = "12345678901234567890123456789012"
	row := store.StepRow{
		ID:       first,
		ReadOnly: true,
		Unjudged: true,
		Revision: "19ffd0d9432796ed07fd2a963c04df3586f39a97",
		Epic:     "change",
		End:      "done",
	}
	w := &witnessSteps{rows: map[string]store.StepRow{first: row}}
	m := ProofModel{Steps: w, Reader: w, Start: StepStart{ID: first, Revision: "19ffd0d94", Epic: "change"}}
	if _, ok, err := m.witnessStep(t.Context()); !ok || err != nil {
		t.Fatalf("valid abbreviation: %v", err)
	}
}

func TestWitnessStartRefused(t *testing.T) {
	t.Parallel()
	for _, refused := range []error{ErrStepExists, errors.New("cannot start provider")} {
		w := &witnessSteps{rows: map[string]store.StepRow{}, refused: refused}
		m, receiver, item := claimFixture(&assessProbe{})
		m.Steps, m.Reader, m.Start.ID = w, w, identificationID("refused")
		_, _, err := m.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, "claim")
		failure, parked := errors.AsType[*WitnessStepError](err)
		if w.starts != 0 || len(w.rows) != 0 {
			t.Fatal("unexpected start")
		}
		if errors.Is(refused, ErrStepExists) {
			if parked || !errors.Is(err, ErrStepExists) {
				t.Errorf("in-flight start: %v", err)
			}
		} else if !parked || failure.Step != m.Start.ID || !strings.Contains(failure.Reason, refused.Error()) {
			t.Errorf("refusal without row: %v", err)
		}
	}
}

func TestWitnessStepEndsDuringSubscription(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"failed", stepStoppedEnd} {
		w := &witnessSteps{rows: map[string]store.StepRow{}, finish: end, doubts: "[]"}
		m, receiver, item := claimFixture(&assessProbe{})
		m.Steps, m.Reader, m.Start.ID = w, w, identificationID(end)
		s := m.Start
		w.rows[s.ID] = store.StepRow{ID: s.ID, ReadOnly: true, Unjudged: true, Revision: s.Revision,
			Epic: s.Epic, Role: s.Role, Agent: s.Agent, Workspace: s.Workspace}
		_, _, err := m.IdentifyClaim(t.Context(), receiver, []evidence.Item{item}, "claim")
		if w.starts != 0 {
			t.Fatal("started another verifier")
		}
		if end == "failed" {
			if failure, ok := errors.AsType[*WitnessStepError](err); !ok || failure.Reason != "node unavailable" {
				t.Errorf("lost terminal status: %v", err)
			}
			continue
		}
		if !errors.Is(err, proof.ErrUnavailable) {
			t.Fatalf("interruption: %v", err)
		}
		if _, _, err = m.IdentifyClaim(
			t.Context(),
			receiver,
			[]evidence.Item{item},
			"claim",
		); err != nil ||
			w.starts != 1 {
			t.Errorf("replacement starts=%d err=%v", w.starts, err)
		}
	}
}

func TestBlindIdentitiesReplay(t *testing.T) {
	t.Parallel()
	m, r, item := claimFixture(&assessProbe{})
	items := []evidence.Item{{Conclusion: "control"}, item}
	spec := proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "change", PolicyDigest: "policy"}
	req := TaskProofRequest{
		Stage:       TaskWitness,
		Task:        r.Task,
		Version:     3,
		Try:         2,
		Change:      "change",
		Base:        "base",
		Candidate:   "solution",
		Requirement: "R14",
	}
	key := func(slot uint32) string {
		t.Helper()
		req.Slot, r.Slot = &slot, &slot
		req.Run, req.Baseline, req.Item = []string{"a", "b"}[slot], []string{"x", "y"}[slot], items[slot]
		inputs, err := req.WitnessInputs(spec)
		if err != nil {
			t.Fatal(err)
		}
		id, err := m.WitnessStepID(inputs, r, "", items)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := key(0)
	if key(1) != first {
		t.Fatal("sibling needs another blind identification")
	}
	spec.PolicyDigest = "changed"
	if key(1) == first {
		t.Fatal("shared across policy changes")
	}
	spec.PolicyDigest = "policy"
	items[0].Conclusion = "different control"
	if key(1) == first {
		t.Fatal("shared despite changed sibling")
	}
}
