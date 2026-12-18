package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/interpret"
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
	case fields["observation"] != nil:
		p.starts.selection++
		reply = `{"status":"done","action":"run","reason":"due","basis":"","observation":"","uncertainties":[],"separateSample":false}`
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
			due := integrationObligations()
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

// Exercise real release resolution, activation registration and proof execution.
// Only discovery, physical work and the verifier's replies are scripted.
func TestReleaseSourceWork(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"unchanged", "external", "fresh", "withdrawn"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			releaseSourceWork(t, mode)
		})
	}
}

func releaseSourceWork(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	const policy = `version=1
[[bindings]]
stage="release"
scope={required=true, phases=["check"]}
`
	const declaration = `version=1
[[recipes]]
id="go-whole"
directory="."
argv=["go","test"]
members=[{id="whole-lint",selector="lint"},{id="whole-sockets",selector="sockets"}]
[[obligations]]
id="whole-lint"
recipe="go-whole"
scope={required=true, phases=["check"]}
witnesses=[{id="whole-lint",member="whole-lint",assertion="lint"}]
[[obligations]]
id="whole-sockets"
recipe="go-whole"
scope={required=true, phases=["check"]}
witnesses=[{id="whole-sockets",member="whole-sockets",assertion="sockets"}]
`
	decl := declaration
	if mode == "fresh" {
		decl = strings.Replace(decl, "scope={required=true", "scope={required=true, fresh=true", 1)
	}
	p, pin, stages, _ := productionFixtureFiles(t, policy, decl)
	gate := store.EpicGate{Name: "check", Argv: []string{"true"}, Limit: 60}
	row := activationDelivery(t, p, pin, stages, []store.EpicGate{gate})
	node := store.NodeRun{Path: "publish", ID: "publish", Node: "publish", Kind: "release", Attempt: 1, Mark: 2}
	if err := p.st.StartNodes(ctx, row.ID, []store.NodeRun{node}, nil, routingNow()); err != nil {
		t.Fatal(err)
	}
	row, err := p.st.Epic(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	model, err := p.model(&v1.ProofRecord_Scope{
		Change: row.ID, Repository: row.Repository, Candidate: req.Candidate,
	}, "proof-writer")
	if err != nil {
		t.Fatal(err)
	}
	script := &proofStepScript{results: make(map[string]string)}
	model.Steps = script
	placement := &groupPlacement{productionStages: p, finish: true}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, model)
	runs.Services.Executor = placement
	p.driver = enginehost.ProofStageDriver{StageService: placement, Runs: runs}
	checkReleaseSteps(t, mode, p, row, script, placement)
}

type recordedRelease struct {
	*productionStages
	auth proof.RunAuthority
	key  proof.StageKey
}

func (r *recordedRelease) ProveRelease(
	ctx context.Context, auth proof.RunAuthority, key proof.StageKey, due []string,
) error {
	r.key, r.auth = key, auth
	return r.productionStages.ProveRelease(ctx, auth, key, due)
}

func (r *recordedRelease) withdrawQueued(t *testing.T, req interpret.ReleaseRequest, row store.ChangeRow) {
	t.Helper()
	ctx := t.Context()
	if err := r.InvalidateStage(ctx, r.auth, r.key.Activation, "withdrawn while queued"); err != nil {
		t.Fatal(err)
	}
	if err := interpret.CheckReleaseProof(ctx, r, req, row.ProofStages.Original, row, false); err == nil {
		t.Fatal("queued launch trusted a withdrawn source")
	}
	if err := interpret.CheckReleaseProof(ctx, r, req, row.ProofStages.Original, row, true); err != nil {
		t.Fatal(err)
	}
}

func checkReleaseSteps(t *testing.T, mode string, p *productionStages, row store.ChangeRow,
	script *proofStepScript, placement *groupPlacement) {
	t.Helper()
	ctx := t.Context()
	req := productionRequest(t, p, row)
	stages := &recordedRelease{productionStages: p}
	policy := row.ProofStages.Original
	var err error
	wantLaunches := int64(1)
	if mode == "fresh" {
		wantLaunches = 2
	}
	want := proofStepCounts{selection: 1, applicability: 2, review: 2}
	for step := int64(1); step <= 5; step++ {
		if mode == "external" && step == 3 {
			placement.changedMember = "whole-lint"
		}
		if mode == "fresh" && step > 1 || mode == "external" && step == 3 {
			wantLaunches++
			want.selection++
			want.applicability++
			want.review++
		}
		for _, drive := range []bool{true, false} {
			if !drive && step == 3 && mode == "withdrawn" {
				stages.withdrawQueued(t, req, row)
				wantLaunches++
				want.selection++
				want.applicability += 2
				want.review += 2
			}
			if !drive && step == 3 && mode == "unchanged" {
				placement.changedTree = true
				if err = interpret.CheckReleaseProof(ctx, stages, req, policy, row, false); err == nil {
					t.Fatal("queued launch trusted a changed manifest")
				}
				placement.changedTree = false
			}
			if err = interpret.CheckReleaseProof(ctx, stages, req, policy, row, drive); err != nil {
				t.Fatalf("step %d drive %t: %v", step, drive, err)
			}
		}
		script.mu.Lock()
		starts := script.starts
		script.mu.Unlock()
		if launches := placement.launches.Load(); launches != wantLaunches || starts != want {
			t.Fatalf("step %d: %d launches, starts %+v, want %d and %+v", step, launches, starts, wantLaunches, want)
		}
		effect := store.ReleaseRun{
			Part: store.ReleasePartStep, Attempt: 1, Position: step, Start: req.Candidate, Head: req.Candidate,
			Passed: true, At: routingNow(), Evidence: fmt.Sprintf("published step %d", step),
		}
		if step == 2 {
			effect.Tag = "v1.2.3"
		}
		if err = p.st.RecordRelease(ctx, row.ID, effect); err != nil {
			t.Fatal(err)
		}
		if _, err = p.ResolveRelease(ctx, req); err == nil {
			t.Fatal("accepted the previous publication cursor")
		}
		req = productionRequest(t, p, row)
	}
	t.Logf("five steps used %d launches and verifier starts %+v", wantLaunches, want)
}
