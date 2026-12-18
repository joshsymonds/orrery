package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Stop at the verifier's step boundary. Count starts, not records returned
// by a batched selection, subscriptions, model turns or billable requests.
type proofStepScript struct {
	mu      sync.Mutex
	results map[string]string
	starts  proofStepCounts
}

type proofStepCounts struct {
	selection, applicability, review, recovery int
}

func (p *proofStepScript) Start(_ context.Context, step enginehost.StepStart) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !step.ReadOnly || step.Role != "evidence-judge" || step.ID == "" || p.results[step.ID] != "" {
		return "", fmt.Errorf("unexpected or duplicate step %q (%s)", step.ID, step.Role)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(step.Schema), &schema); err != nil {
		return "", fmt.Errorf("read proof step schema: %w", err)
	}
	var reply string
	switch fields := schema.Properties; {
	case fields["choices"] != nil:
		p.starts.selection++
		reply = `{"status":"done","reason":"both due","choices":[
			{"index":1,"action":"run","reason":"lint due","basis":"","observation":"","uncertainties":[],"separateSample":false},
			{"index":2,"action":"run","reason":"sockets due","basis":"","observation":"","uncertainties":[],"separateSample":false}
		]}`
	case fields["assertion"] != nil:
		p.starts.review++
		reply = `{"status":"done","reason":"observed","execution":"SUCCEEDED","assertion":"SUCCEEDED",
			"executionReason":"completed","assertionReason":"member passed","uncertainties":[]}`
	case fields["basis"] != nil && fields["observation"] == nil:
		p.starts.applicability++
		reply = `{"status":"done","reason":"matched","action":"SUCCEEDED","basis":"identical inputs"}`
	case fields["action"] != nil && fields["uncertainties"] != nil && fields["basis"] == nil:
		p.starts.recovery++
		reply = `{"status":"done","reason":"observe existing attempt","action":"resume","uncertainties":[]}`
	default:
		return "", fmt.Errorf("unscripted verifier call: %s", step.Schema)
	}
	p.results[step.ID] = reply
	return step.ID, nil
}

func (p *proofStepScript) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(ids) != 1 || p.results[ids[0]] == "" {
		return nil, fmt.Errorf("unexpected subscription %q", ids)
	}
	sub := enginehost.NewStepSubscription(ids)
	sub.Offer(store.StepRow{ID: ids[0], End: "done", Result: p.results[ids[0]]})
	return sub, nil
}

// The first observation may be interrupted. A resume must use the existing
// attempt. The script never gets to alter the expected amount of work.
type proofObservation struct {
	*groupPlacement
	observations atomic.Int64
	interrupt    bool
}

func (o *proofObservation) Observe(
	ctx context.Context, a proof.RunAuthority, w proof.RunWork, retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if o.observations.Add(1) == 1 && o.interrupt {
		return nil, proof.ErrUnavailable
	}
	return o.groupPlacement.Observe(ctx, a, w, retain)
}

func TestProofWorkCounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		interrupt    bool
		want         proofStepCounts
		observations int64
	}{
		{"clean", false, proofStepCounts{selection: 1, applicability: 2, review: 2}, 1},
		{"resume", true, proofStepCounts{selection: 1, applicability: 2, review: 2, recovery: 1}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newIntegrationGroupStage(t)
			model, err := s.p.model(&v1.ProofRecord_Scope{
				Change: s.spec.Change, Repository: s.spec.Repository, Candidate: s.spec.Candidate,
			}, s.spec.Actor)
			if err != nil {
				t.Fatal(err)
			}
			script := &proofStepScript{results: make(map[string]string)}
			model.Steps = script
			s.placement.finish = true
			executor := &proofObservation{groupPlacement: s.placement, interrupt: tc.interrupt}
			s.runs = enginehost.NewProofCoordinator(s.p.st, s.p.host.captures, s.p.check, s.placement, model)
			s.runs.Services.Executor = executor
			s.driver.Runs = s.runs
			due := groupObligations()
			if err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
				t.Fatal(err)
			}
			checkCounts := func() {
				t.Helper()
				script.mu.Lock()
				defer script.mu.Unlock()
				observations, launches := executor.observations.Load(), executor.launches.Load()
				if script.starts != tc.want || observations != tc.observations || launches != 1 {
					t.Fatalf("verifier starts %+v, observations %d, launches %d, want %+v, %d and 1",
						script.starts, observations, launches, tc.want, tc.observations)
				}
			}
			checkCounts()
			assertGroupVerdicts(t, s, due)
			checkCounts()
			t.Logf("verifier starts %+v, launches %d, observations %d, distinct verdicts 2",
				tc.want, executor.launches.Load(), executor.observations.Load())
		})
	}
}
