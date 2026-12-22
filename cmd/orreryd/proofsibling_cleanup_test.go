package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// siblingPlacement is the controlled executor. A run launched while failNew is set keeps that cleanup failure, so its
// retained attempt cannot be cleaned by a later resume either. Every other run cleans normally. The obligation hold
// fails its first inventory, as a selection the first pass could not measure.
type siblingPlacement struct {
	*activationPlacement
	launched map[proof.Fence]int
	failing  map[proof.Fence]error
	failNew  error
	hold     string
	held     bool
	key      proof.StageKey
	// discovered counts inventory discoveries per obligation, and offered counts launches per obligation.
	discovered map[string]int
	offered    map[string]int
	// drift, when set, changes the manifest discovered for that obligation, so a rediscovery would reserve anew.
	drift string
	// refuse leaves this attached receiver without a verdict, so a settled
	// progress row cannot be the reason discovery skips the obligation.
	refuse string
	// mu guards the fields above that concurrent runs read or write. It is never held across a call into the
	// embedded placement, so the runs keep their concurrency and no lock nests.
	mu sync.Mutex
}

func (f *siblingPlacement) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	req := j.Request.GetRequest()
	if req.GetApplicability() == nil || f.refuse == "" || req.GetReceiver().GetObligation() != f.refuse {
		return f.activationPlacement.Decide(ctx, j)
	}
	answer := activationJudgment(j.Request)
	answer.State = v1.ProofRecord_OUTCOME_MISSING
	answer.Reason = "The report does not cover the requested member"
	app := answer.GetDecision().GetApplicability()
	app.Applicable = answer.State
	app.Coverage.Gaps = []string{answer.Reason}
	return answer, nil
}

func (f *siblingPlacement) Launch(
	ctx context.Context,
	a proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	f.mu.Lock()
	f.key = a.Access.Stage
	f.launched[w.Fence]++
	for _, owner := range w.Owners {
		f.offered[owner.Receiver.GetObligation()]++
	}
	if f.failNew != nil {
		f.failing[w.Fence] = f.failNew
	}
	f.mu.Unlock()
	return f.activationPlacement.Launch(ctx, a, w)
}

func (f *siblingPlacement) Clean(ctx context.Context, a proof.RunAuthority, w proof.RunWork) error {
	f.mu.Lock()
	err := f.failing[w.Fence]
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.activationPlacement.Clean(ctx, a, w)
}

func (f *siblingPlacement) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	obligation := in.Receiver.GetObligation()
	f.mu.Lock()
	f.discovered[obligation]++
	held := f.hold != "" && !f.held && obligation == f.hold
	if held {
		f.held = true
	}
	f.mu.Unlock()
	if held {
		return proof.ResolvedInputs{}, proof.ErrUnavailable
	}
	return f.Resolve(ctx, a, in)
}

// Resolve is the run's resolver as well as the discovery's. A drifted obligation resolves to a manifest that differs
// from the one it reserved, so a rediscovery reserves and launches anew.
func (f *siblingPlacement) Resolve(
	ctx context.Context,
	a proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	resolved, err := f.activationPlacement.Resolve(ctx, a, in)
	f.mu.Lock()
	drift := f.drift
	f.mu.Unlock()
	if err != nil || in.Receiver.GetObligation() != drift {
		return resolved, err
	}
	m := resolved.Actual
	m.Sources = append(slices.Clone(m.Sources), &v1.ProofRecord_Input{
		Name:       "drifted source",
		Identity:   m.Coverage.Basis,
		Sha256:     "drifted",
		Provenance: "isolated checkout",
		State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
	})
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	m.Digest = digest
	return resolved, nil
}

// writerTaskGate registers a live task gate the way the writer does, with the reviewed obligations of two phases due.
// It returns the fixture, the gate request with its candidate, and the gate's plan.
func writerTaskGate(
	t *testing.T,
	failure error,
) (*baselineFixture, enginehost.TaskProofRequest, *enginehost.TaskProofPlan, *siblingPlacement) {
	t.Helper()
	ctx := t.Context()
	b := missingBaseline(t, baselineSetup{moveBase: true, writerPolicy: `version = 1
[[bindings]]
stage = "task-baseline"
scope = {required=true, phases=["red"]}
[[bindings]]
stage = "task-gate"
gate = "check"
scope = {required=true, phases=["shared-input", "claim"]}
[[bindings]]
stage = "release"
scope = {required=true, phases=["check", "coverage", "check-changed", "shared-input", "green"]}
`})
	gate := *b.build.gate
	plan, err := b.ResolveTaskProof(ctx, gate)
	if err != nil || plan.Unbound {
		t.Fatalf("writer plan %+v: %v", plan, err)
	}
	// Exercise a shared recipe with independent members and an unrelated claim,
	// without scheduling the repository-wide suite in every cleanup case.
	want := []string{"assembleDebug", "lintDebug", "android-jvm-test", "accepted-claim"}
	if !slices.Equal(plan.Obligations, want) {
		t.Fatalf("cleanup inventory %v, want %v", plan.Obligations, want)
	}
	// The Android members also require the shared selection inputs declared
	// by the project, in addition to the placement's base, candidate and toolchain.
	b.fixtureInputs = map[string][]string{
		"android": {"android/", "proto/", "flake.nix", "flake.lock", "shared test fixtures"},
	}
	repo := plan.Spec.Repository
	writeRoutingFile(t, filepath.Join(repo, "solution"), "changed")
	buildWiringGit(t, repo, "add", "solution")
	buildWiringGit(t, repo, "commit", "-qm", "writer")
	head := buildWiringGit(t, repo, "rev-parse", "HEAD")
	data, err := json.Marshal(gate)
	if err != nil {
		t.Fatal(err)
	}
	step := store.StepAdd{
		Role:       "implementer",
		ID:         gate.Step,
		Epic:       gate.Change,
		Task:       gate.Task,
		Revision:   gate.Base,
		Host:       plan.Spec.Host,
		Workspace:  repo,
		Unjudged:   true,
		Owned:      []string{"solution"},
		DoneValue:  "done",
		Schema:     `{"type":"object","properties":{"status":{"type":"string"},"commit":{"type":"string"}},"required":["status","commit"]}`,
		GateName:   gate.Gate,
		GateSource: "task-proof-v1:" + string(data),
	}
	loop := store.StepLoop{ID: gate.Step, Stage: store.StepStageChecks, StageFrom: routingNow()}
	if err = b.st.ApplyEngine(ctx, []store.EngineOp{step, loop}, routingNow()); err != nil {
		t.Fatal(err)
	}
	gate.Candidate, gate.Round = head, 1
	plan, err = b.build.stages.TaskPlan(ctx, gate)
	if err != nil || plan.Unbound {
		t.Fatalf("task gate plan %+v: %v", plan, err)
	}
	sibling := &siblingPlacement{
		activationPlacement: b.activationPlacement,
		launched:            map[proof.Fence]int{},
		failing:             map[proof.Fence]error{},
		failNew:             failure,
		hold:                plan.Obligations[1],
		discovered:          map[string]int{},
		offered:             map[string]int{},
	}
	b.driver.Runs.Services.Executor = sibling
	b.driver.Runs.Services.Resolver = sibling
	app, ok := b.driver.Runs.Services.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", b.driver.Runs.Services.Application)
	}
	app.Resolver, app.Model = sibling, sibling
	b.driver.Runs.Services.Application = app
	b.driver.StageService = sibling
	return b, gate, plan, sibling
}

// Require every injected failure and reject any additional cause in the
// joined result. A stale application must not pass as a stale cleanup.
func requireSiblingFailures(t *testing.T, err error, want ...error) {
	t.Helper()
	for _, failure := range want {
		if !errors.Is(err, failure) {
			t.Fatalf("missing sibling failure %v in %v", failure, err)
		}
	}
	pending := []error{err}
	for len(pending) > 0 {
		cause := pending[0]
		pending = pending[1:]
		if slices.Contains(want, cause) {
			continue
		}
		children := unwrapped(cause)
		if len(children) == 0 {
			t.Fatalf("unexpected sibling failure %v in %v", cause, err)
		}
		pending = append(pending, children...)
	}
}

// firstPass runs the gate with one held inventory and a cleanup failure on every launch.
func firstPass(
	t *testing.T,
	b *baselineFixture,
	gate enginehost.TaskProofRequest,
	plan *enginehost.TaskProofPlan,
	failure error,
) {
	t.Helper()
	_, err := b.build.stages.RequireTaskProof(t.Context(), gate, plan)
	requireSiblingFailures(t, err, proof.ErrUnavailable, failure)
}

func TestTaskGateSiblingCleanupKeepsIndependentObligations(t *testing.T) {
	t.Parallel()
	cleanup := enginehost.ProofCleanupError{Err: errors.New("clear holder timed out")}
	b, gate, plan, sibling := writerTaskGate(t, cleanup)
	firstPass(t, b, gate, plan, cleanup)
	before := maps.Clone(sibling.launched)
	if len(before) < 2 || !sibling.held || sibling.offered[sibling.hold] != 0 {
		t.Fatalf("first pass launched %v, held %v", before, sibling.held)
	}
	sibling.failNew = nil
	err := continueTaskGate(t, b, sibling, plan)
	requireSiblingFailures(t, err, cleanup)
	for fence, n := range before {
		if sibling.launched[fence] != n {
			t.Fatalf("sibling %v was resubmitted: launches %v", fence, sibling.launched)
		}
	}
	if len(sibling.launched) != len(before)+1 || sibling.offered[sibling.hold] != 1 {
		t.Fatalf(
			"held %s: offered %d, launches %d before %d: %v",
			sibling.hold,
			sibling.offered[sibling.hold],
			len(sibling.launched),
			len(before),
			err,
		)
	}

	// Once cleanup succeeds, the writer must be able to consume every verdict
	// on this exact gate without running any of the commands again.
	launched := maps.Clone(sibling.launched)
	clear(sibling.failing)
	key, err := b.build.stages.RequireTaskProof(t.Context(), gate, plan)
	if err != nil || key != sibling.key.Key() || !maps.Equal(launched, sibling.launched) {
		t.Fatalf("recovered gate %q, launches %v before %v: %v", key, sibling.launched, launched, err)
	}
}

// A sibling whose cleanup failed stays attached to its reservation. Its obligation must not be discovered or offered
// again, even when rediscovery would produce a different manifest and so a new reservation.
func TestTaskGateSiblingCleanupDoesNotRediscoverAttachedObligation(t *testing.T) {
	t.Parallel()
	cleanup := enginehost.ProofCleanupError{Err: errors.New("clear holder timed out")}
	b, gate, plan, sibling := writerTaskGate(t, cleanup)
	attached := plan.Obligations[0]
	sibling.refuse = attached
	firstPass(t, b, gate, plan, cleanup)
	if sibling.offered[attached] == 0 {
		t.Fatalf("first pass did not launch %s: %v", attached, sibling.offered)
	}
	sibling.failNew = nil
	sibling.drift = attached
	sibling.discovered = map[string]int{}
	sibling.offered = map[string]int{}
	before := maps.Clone(sibling.launched)
	err := continueTaskGate(t, b, sibling, plan)
	requireSiblingFailures(t, err, cleanup)
	if n, offers := sibling.discovered[attached], sibling.offered[attached]; n != 0 || offers != 0 {
		t.Fatalf("attached %s was rediscovered %d times and offered %d times", attached, n, offers)
	}
	if len(sibling.launched) != len(before)+1 || sibling.offered[sibling.hold] != 1 {
		t.Fatalf(
			"held %s: offered %d, launches %d before %d: %v",
			sibling.hold,
			sibling.offered[sibling.hold],
			len(sibling.launched),
			len(before),
			err,
		)
	}

	// Finish the retained attempts without offering more work. The original
	// refusal must survive alongside the independent member's verdict.
	clear(sibling.failing)
	auth := plan.Authority
	auth.Access.Stage = sibling.key
	if err = b.resumeBinding(t.Context(), auth); err != nil {
		t.Fatal(err)
	}
	rows, err := b.st.InspectDelivery(t.Context(), auth, sibling.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	refused, held := groupRow(rows, attached), groupRow(rows, sibling.hold)
	if refused == nil || refused.Disposition != proof.Outstanding || refused.ApplicationID == "" ||
		refused.VerdictID != "" || held == nil || held.Disposition != proof.Settled || !held.Resolved() {
		t.Fatalf("expected outstanding %s and settled %s, got %+v", attached, sibling.hold, rows)
	}
}

// When the only obligation due is one still attached to a failed sibling, nothing independent remains. The drive
// returns the cleanup failure without running the binding, so nothing is discovered or offered.
func TestTaskGateSiblingCleanupWithNothingIndependentSkipsBinding(t *testing.T) {
	t.Parallel()
	cleanup := enginehost.ProofCleanupError{Err: errors.New("clear holder timed out")}
	b, gate, plan, sibling := writerTaskGate(t, cleanup)
	sibling.refuse = plan.Obligations[0]
	firstPass(t, b, gate, plan, cleanup)
	sibling.failNew = nil
	sibling.discovered = map[string]int{}
	sibling.offered = map[string]int{}
	before := maps.Clone(sibling.launched)
	err := continueTaskGateDue(t, b, sibling, plan, plan.Obligations[:1])
	requireSiblingFailures(t, err, cleanup)
	if len(sibling.discovered) != 0 || len(sibling.offered) != 0 || !maps.Equal(sibling.launched, before) {
		t.Fatalf(
			"binding ran for an attached obligation: discovered %v, offered %v",
			sibling.discovered,
			sibling.offered,
		)
	}
}

func TestTaskGateSiblingFailuresThatMustStopStillStop(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		failure error
		want    error
	}{
		{
			name:    "stale cleanup",
			failure: enginehost.ProofCleanupError{Err: proof.ErrStale},
			want:    proof.ErrStale,
		},
		{
			name:    "unknown cleanup",
			failure: errors.New("unknown"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, gate, plan, sibling := writerTaskGate(t, tc.failure)
			firstPass(t, b, gate, plan, tc.failure)
			before := maps.Clone(sibling.launched)
			sibling.failNew = nil
			err := continueTaskGate(t, b, sibling, plan)
			requireSiblingFailures(t, err, tc.failure)
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("returned %v, want %v", err, tc.want)
			}
			if !maps.Equal(sibling.launched, before) {
				t.Fatalf("stage progressed past the failure: launches %v before %v", sibling.launched, before)
			}
		})
	}
}

// continueTaskGate is the production drive of the gate after the first pass, with the stage the first launch recorded.
func continueTaskGate(
	t *testing.T,
	b *baselineFixture,
	sibling *siblingPlacement,
	plan *enginehost.TaskProofPlan,
) error {
	t.Helper()
	return continueTaskGateDue(t, b, sibling, plan, plan.Obligations)
}

// continueTaskGateDue is continueTaskGate with the due obligations given.
func continueTaskGateDue(
	t *testing.T,
	b *baselineFixture,
	sibling *siblingPlacement,
	plan *enginehost.TaskProofPlan,
	due []string,
) error {
	t.Helper()
	if sibling.key.Key() == "" {
		t.Fatal("first pass launched nothing")
	}
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(sibling.key.Activation.Identity()), &spec); err != nil {
		t.Fatal(err)
	}
	auth := plan.Authority
	auth.Access.Stage = sibling.key
	return b.productionStages.drive(t.Context(), auth, sibling.key, spec, plan.Binding, due)
}

func TestPhysicalCleanupOnly(t *testing.T) {
	cleanup := enginehost.ProofCleanupError{Err: errors.New("clear holder timed out")}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "cleanup", err: cleanup, want: true},
		{name: "joined cleanups", err: errors.Join(cleanup, fmt.Errorf("x: %w", cleanup)), want: true},
		{name: "wrapped join of cleanups", err: fmt.Errorf("recover: %w", errors.Join(cleanup)), want: true},
		{name: "cleanup with unknown", err: errors.Join(cleanup, errors.New("unknown")), want: false},
		{name: "stale cleanup", err: enginehost.ProofCleanupError{Err: proof.ErrStale}, want: false},
		{name: "forbidden cleanup", err: enginehost.ProofCleanupError{Err: proof.ErrForbidden}, want: false},
		{name: "stale", err: proof.ErrStale, want: false},
		{name: "unknown", err: errors.New("unknown"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := physicalCleanupOnly(tc.err); got != tc.want {
				t.Fatalf("physicalCleanupOnly(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestContinuesPastCleanupIsTaskGateOnly(t *testing.T) {
	cleanup := enginehost.ProofCleanupError{Err: errors.New("clear holder timed out")}
	if !continuesPastCleanup(proof.StageKey{Stage: enginehost.TaskGate, Gate: "check"}, cleanup) {
		t.Fatal("task gate did not continue past its sibling's cleanup failure")
	}
	for _, stage := range []string{"release", enginehost.TaskBaseline, enginehost.TaskWitness} {
		if continuesPastCleanup(proof.StageKey{Stage: stage}, cleanup) {
			t.Fatalf("%s continued past a cleanup failure", stage)
		}
	}
}
