package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Stop at the verifier's step boundary. Count starts, not records returned
// by a batched selection, subscriptions, model turns or billable requests.
type proofStepScript struct {
	mu            sync.Mutex
	results       map[string]string
	starts        proofStepCounts
	offerReuse    bool
	reuseGroup    bool
	refuseSockets bool
	promptBytes   int
	commonPrefix  string
}

type proofStepCounts struct {
	selection, applicability, review, assessment, recovery int
}

func (p *proofStepScript) measure(prompt string) {
	p.promptBytes += len(prompt)
	if len(p.results) == 0 {
		p.commonPrefix = prompt
	} else {
		n := 0
		for n < len(p.commonPrefix) && n < len(prompt) && p.commonPrefix[n] == prompt[n] {
			n++
		}
		p.commonPrefix = p.commonPrefix[:n]
	}
}

func (p *proofStepScript) Start(_ context.Context, step enginehost.StepStart) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !step.ReadOnly || step.Role != "evidence-judge" || step.ID == "" || p.results[step.ID] != "" {
		return "", fmt.Errorf("unexpected or duplicate step %q (%s)", step.ID, step.Role)
	}
	p.measure(step.Prompt)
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
		if p.reuseGroup {
			_, rows, _ := strings.Cut(step.Prompt, "\nEvidence ")
			var choices []struct{ Prior []string }
			if err := json.Unmarshal([]byte(rows), &choices); err != nil {
				return "", err
			}
			if len(choices) == 2 && len(choices[0].Prior) == 1 && len(choices[1].Prior) == 1 {
				reply = fmt.Sprintf(`{"status":"done","reason":"same evidence","choices":[
					{"index":1,"action":"reuse","reason":"lint measured","basis":"same lint","observation":%q,"uncertainties":[],"separateSample":false},
					{"index":2,"action":"reuse","reason":"sockets measured","basis":"same sockets","observation":%q,"uncertainties":[],"separateSample":false}
				]}`, choices[0].Prior[0], choices[1].Prior[0])
			}
		}
	case fields["observation"] != nil:
		p.starts.selection++
		reply = `{"status":"done","action":"run","reason":"due","basis":"","observation":"","uncertainties":[],"separateSample":false}`
		if p.offerReuse {
			reply = selectCitedObservation(step.Prompt, reply)
		}
	case fields["claims"] != nil:
		p.starts.assessment++
		reply = `{"status":"done","reason":"compared both members","claims":[
			{"index":2,"reason":"checked sockets","action":"SUCCEEDED","basis":"same sockets inputs",
			 "execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"completed",
			 "assertionReason":"no sockets left","reviewUncertainties":[]},
			{"index":1,"reason":"checked lint","action":"SUCCEEDED","basis":"same lint inputs",
			 "execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"completed",
			 "assertionReason":"lint passed","reviewUncertainties":[]}
		]}`
		if p.refuseSockets {
			reply = strings.Replace(
				reply,
				`"checked sockets","action":"SUCCEEDED"`,
				`"unmeasured sockets","action":"MISSING"`,
				1,
			)
			reply = strings.Replace(
				reply,
				`"execution":"SUCCEEDED","assertion":"SUCCEEDED"`,
				`"execution":"MISSING","assertion":"MISSING"`,
				1,
			)
		}
	case fields["reviewUncertainties"] != nil && fields["action"] != nil:
		p.starts.assessment++
		reply = `{"status":"done","reason":"matched","action":"SUCCEEDED","basis":"identical inputs",
            "execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"completed",
            "assertionReason":"member passed","reviewUncertainties":[]}`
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
		{"writer", false, proofStepCounts{assessment: 1}, 1},
		{"clean", false, proofStepCounts{assessment: 1}, 1},
		{"resume", true, proofStepCounts{assessment: 1, recovery: 1}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var s *groupStage
			due := integrationObligations()
			if tc.name == "writer" {
				s = newGroupStage(t)
				due = groupObligations()
			} else {
				s = newIntegrationGroupStage(t)
			}
			script := &proofStepScript{results: make(map[string]string)}
			executor := runScriptedGroup(t, s, script, due, tc.interrupt)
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
	for _, mode := range []string{
		"unchanged", "external", "fresh", "withdrawn", "discovery", "queued-probe", "prior", "prior-withdrawn", "inventory",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			releaseSourceWork(t, mode)
		})
	}
}

func TestReleaseEvidenceProtocolSkew(t *testing.T) {
	t.Parallel()
	releaseSourceWork(t, "skew")
}

func releaseSourceWork(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	policy := `version=1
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
	if strings.HasPrefix(mode, "prior") {
		policy += `[[bindings]]
stage="release"
gate="second"
scope={required=true, phases=["check"]}
`
		decl, _, _ = strings.Cut(decl, "[[obligations]]\nid=\"whole-sockets\"")
	}
	if mode == "fresh" {
		decl = strings.Replace(decl, "scope={required=true", "scope={required=true, fresh=true", 1)
	}
	var peers []string
	var report string
	if mode == "inventory" || mode == "skew" {
		peers = []string{releasePeer}
		report = filepath.Join(t.TempDir(), "measurement")
		probe := fmt.Sprintf(`discovery=[{kind="go",argv=["cat",%q],format="proofproject/v1",required=true}]
`, report)
		decl = strings.Replace(decl, "members=", probe+"members=", 1)
	}
	p, pin, stages, _ := productionFixtureFiles(t, policy, decl)
	if mode == "skew" {
		p.host.stopFlow()
		<-p.host.flowDone
		pin.Host, stages.Host = skewMember, skewMember
	}
	gate := store.EpicGate{Name: "check", Argv: []string{"true"}, Limit: 60}
	row := activationDelivery(t, p, pin, stages, []store.EpicGate{gate}, peers...)
	if mode == "skew" {
		skewReleaseSteps(t, p.st, row.ID)
	}
	if mode == "queued-probe" || mode == "skew" {
		if err := p.st.EndEpic(ctx, row.ID, store.PhaseClean, "", nil, routingNow()); err != nil {
			t.Fatal(err)
		}
		if err := p.st.StartRelease(ctx, row.ID, routingNow()); err != nil {
			t.Fatal(err)
		}
	}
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
	script := &proofStepScript{results: make(map[string]string), offerReuse: strings.HasPrefix(mode, "prior")}
	model.Steps = script
	placement := &groupPlacement{productionStages: p, finish: true}
	var resolver proof.InputResolver = placement
	if mode == "inventory" || mode == "skew" {
		p.hosts = hostexec.Map{row.Host: hostexec.NewLocal()}
		releaseInventoryReport(t, placement, pin, report)
		resolver = p
	}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, resolver, &model)
	runs.Services.Executor = placement
	p.driver.Runs = runs
	if mode != "inventory" && mode != "skew" {
		p.driver.Inventory = nil
		p.driver.StageService = placement
	}
	if mode == "discovery" {
		p.driver.Inventory = func() proof.StageDiscovery { return releaseProbe{groupPlacement: placement} }
	}
	if mode == "skew" {
		checkSkewEvidence(t, p, row, script, placement, report)
		return
	}
	checkReleaseSteps(t, mode, p, row, script, placement, report)
}

const releasePeer = "test-1234567/peer"

// Supply only the reviewed reporter's wire response. Both the first inventory
// and later remeasurement use the installed RecipeInventory and Git worktrees.
func releaseInventoryReport(t *testing.T, placement *groupPlacement, pin *proof.Pin, report string) {
	t.Helper()
	recipe := pin.Effective.Recipes[0]
	in, err := placement.Resolve(t.Context(), proof.RunAuthority{}, proof.InputRequest{
		Requested: &v1.ProofRecord_Manifest{
			DeclarationSha256: pin.SHA256, Recipe: recipe.ID, Directory: recipe.Directory, Argv: recipe.Argv,
			Coverage: &v1.ProofRecord_Coverage{Basis: pin.Base, Kind: "check"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := in.Actual
	m.Tree = buildWiringGit(t, pin.Repository, "rev-parse", pin.Base+"^{tree}")
	m.Digest, err = proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	result := proof.RecipeResult{Version: proof.Version, Phase: "check", DeclarationSHA256: pin.SHA256, Manifest: m}
	for _, id := range groupObligations() {
		result.Expected = append(result.Expected, proof.RecipeExpected{Member: id, Obligation: id, Witness: id})
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(t, report, string(data))
}

// A project can fail to remeasure a stored manifest but still answer a new
// inventory request. The other obligation remains reusable throughout.
type releaseProbe struct {
	*groupPlacement
	gap string
}

func (p releaseProbe) DiscoverStage(ctx context.Context, a proof.RunAuthority, key proof.StageKey,
	in proof.InputRequest) (proof.ResolvedInputs, error) {
	if in.Requested.Tree != "" && in.Receiver.Obligation == "whole-lint" {
		if p.gap != "" {
			return proof.ResolvedInputs{InputRequest: in, Actual: in.Requested, Unknowns: []string{p.gap}}, nil
		}
		return proof.ResolvedInputs{}, proof.ErrUnavailable
	}
	return p.groupPlacement.DiscoverStage(ctx, a, key, in)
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

// A missing project response must block a queued launch and a new decision
// while the reporter remains unavailable, even with a successful prior run.
func (r *recordedRelease) missingReport(t *testing.T, req interpret.ReleaseRequest, row store.ChangeRow, path string) {
	t.Helper()
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	for _, drive := range []bool{false, true} {
		err := interpret.CheckReleaseProof(t.Context(), r, req, row.ProofStages.Original, row, drive)
		if err == nil || !strings.Contains(err.Error(), "discovery command") ||
			!drive &&
				(!errors.Is(err, proof.ErrStale) || !strings.Contains(err.Error(), "could not measure release inputs")) {
			t.Fatalf("missing project response, drive %t: %v", drive, err)
		}
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
}

// A queued probe fails once. Record the refused step, then script a planner
// resume. The new attempt must prove both obligations before step three runs.
func (r *recordedRelease) resumeAfterProbe(t *testing.T, req interpret.ReleaseRequest, row store.ChangeRow,
	placement *groupPlacement, script *proofStepScript) interpret.ReleaseRequest {
	t.Helper()
	ctx := t.Context()
	r.driver.Inventory = func() proof.StageDiscovery { return releaseProbe{groupPlacement: placement} }
	failure := interpret.CheckReleaseProof(ctx, r, req, row.ProofStages.Original, row, false)
	r.driver.Inventory = nil
	if !errors.Is(failure, proof.ErrStale) || !errors.Is(failure, proof.ErrUnavailable) {
		t.Fatalf("queued release did not retain the probe failure: %v", failure)
	}
	checkReleaseCounts(t, 3, placement, script, 1, proofStepCounts{assessment: 2})
	refused := store.ReleaseRun{
		Part: store.ReleasePartStep, Attempt: req.Attempt, Position: 3, Start: req.Candidate, Head: req.Candidate,
		At: routingNow(), End: "failed", Reason: failure.Error(),
	}
	if err := r.st.RecordRelease(ctx, row.ID, refused); err != nil {
		t.Fatal(err)
	}
	if err := r.st.StopRelease(ctx, row.ID, req.Node, req.Attempt, refused.Reason, routingNow()); err != nil {
		t.Fatal(err)
	}
	stopped, err := r.st.Epic(ctx, row.ID)
	if err != nil || stopped.Phase != store.PhaseStopped {
		t.Fatalf("queued failure phase %s: %v", stopped.Phase, err)
	}
	if !strings.Contains(stopped.Parked, "could not measure release inputs for whole-lint") {
		t.Errorf("stop does not identify an unavailable measurement: %s", stopped.Parked)
	}
	if err = r.st.ReleaseEpic(ctx, row.ID, store.Maker{}, routingNow()); err != nil {
		t.Fatal(err)
	}
	req.Attempt++
	req = r.refreshSelection(t, req)
	if err = interpret.CheckReleaseProof(ctx, r, req, row.ProofStages.Original, row, true); err != nil {
		t.Fatal(err)
	}
	return req
}

func (r *recordedRelease) refreshSelection(t *testing.T, req interpret.ReleaseRequest) interpret.ReleaseRequest {
	t.Helper()
	flow, err := r.st.ReleaseAuthority(t.Context(), req.Change, req.Node, false)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := flow.ReleaseSelection(req.Node, req.Attempt, req.Round, req.NodeMark)
	if err != nil {
		t.Fatal(err)
	}
	req.SelectionDigest = selection.Digest
	req.Generation = store.ReleaseGeneration(flow.Releases, req.Attempt)
	return req
}

func checkReleaseCounts(t *testing.T, step int64, placement *groupPlacement, script *proofStepScript,
	wantLaunches int64, want proofStepCounts) {
	t.Helper()
	script.mu.Lock()
	starts := script.starts
	script.mu.Unlock()
	if launches := placement.launches.Load(); launches != wantLaunches || starts != want {
		t.Fatalf("step %d: %d launches, starts %+v, want %d and %+v", step, launches, starts, wantLaunches, want)
	}
}

func checkReleaseSteps(t *testing.T, mode string, p *productionStages, row store.ChangeRow,
	script *proofStepScript, placement *groupPlacement, report string) {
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
	want := proofStepCounts{assessment: 2}
	if strings.HasPrefix(mode, "prior") {
		// Only the second binding has a prior to choose from.
		want.selection++
	}
	for step := int64(1); step <= 5; step++ {
		if mode == "inventory" && step == 2 {
			if err = p.st.EndEpic(ctx, releasePeer, "done", "shipped", nil, routingNow()); err != nil {
				t.Fatal(err)
			}
			plan, resolveErr := p.ResolveRelease(ctx, req)
			if resolveErr != nil || plan.Spec.Snapshot != "" {
				t.Fatalf("sibling changed unshipped snapshot %q: %v", plan.Spec.Snapshot, resolveErr)
			}
		}
		if mode == "external" && step == 3 {
			placement.changedMember = "whole-lint"
		}
		// The second binding in the prior case must retain the original
		// producer and its own approval throughout unchanged publication.
		if (mode == "fresh" || mode == "discovery") && step > 1 ||
			mode == "external" && step == 3 {
			// A single mandatory replacement has no reuse or grouping choice.
			wantLaunches++
			want.assessment++
		}
		for _, drive := range []bool{true, false} {
			if !drive && step == 3 && mode == "queued-probe" {
				req = stages.resumeAfterProbe(t, req, row, placement, script)
				wantLaunches = 2
				want = proofStepCounts{assessment: 4}
			}
			if !drive && step == 3 && mode == "inventory" {
				stages.missingReport(t, req, row, report)
			}
			if !drive && step == 3 && (mode == "withdrawn" || mode == "prior-withdrawn") {
				stages.withdrawQueued(t, req, row)
				if mode == "prior-withdrawn" {
					want.selection++
				}
				wantLaunches++
				want.assessment += 2
			}
			if !drive && step == 3 && mode == "unchanged" {
				p.driver.Inventory = func() proof.StageDiscovery {
					return releaseProbe{groupPlacement: placement, gap: "unmeasured toolchain"}
				}
				err = interpret.CheckReleaseProof(ctx, stages, req, policy, row, false)
				p.driver.Inventory = nil
				if !errors.Is(err, proof.ErrStale) ||
					!strings.Contains(err.Error(), "could not measure release inputs") ||
					!strings.Contains(err.Error(), "unmeasured toolchain") {
					t.Errorf("queued launch did not explain the incomplete measurement: %v", err)
				}
			}
			if !drive && step == 3 && (mode == "unchanged" || mode == "prior") {
				placement.changedTree = true
				err = interpret.CheckReleaseProof(ctx, stages, req, policy, row, false)
				if !errors.Is(err, proof.ErrStale) ||
					!strings.Contains(err.Error(), "measured release inputs differ for") {
					t.Fatalf("queued launch did not identify a changed manifest: %v", err)
				}
				placement.changedTree = false
			}
			if err = interpret.CheckReleaseProof(ctx, stages, req, policy, row, drive); err != nil {
				t.Fatalf("step %d drive %t: %v", step, drive, err)
			}
		}
		checkReleaseCounts(t, step, placement, script, wantLaunches, want)
		effect := store.ReleaseRun{
			Part: store.ReleasePartStep, Attempt: req.Attempt, Position: step,
			Start: req.Candidate, Head: req.Candidate, Passed: true, At: routingNow(),
			Evidence: fmt.Sprintf("published step %d", step),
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
		req = stages.refreshSelection(t, req)
	}
	t.Logf("five steps used %d launches and verifier starts %+v", wantLaunches, want)
}

// Read the offered observation from the same prompt as the verifier.
// Fixtures offer a single observation after the obligation and expectation.
func selectCitedObservation(prompt, otherwise string) string {
	_, citations, found := strings.Cut(prompt, "\nCitations [")
	if !found {
		return otherwise
	}
	var obligation, expectation, observation string
	if n, err := fmt.Sscanf(citations, "%q %q %q", &obligation, &expectation, &observation); err != nil || n != 3 {
		return otherwise
	}
	return fmt.Sprintf(
		`{"status":"done","action":"reuse","reason":"same check","basis":"same measured inputs","observation":%q,"uncertainties":[],"separateSample":false}`,
		observation,
	)
}

// Exercise prompts, host-selected proof access, reply decoding and the
// coordinator together. Record only sizes, never prompt bodies.
func TestFulfillmentVerifierWork(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reuse=%t", reuse), func(t *testing.T) {
			fixture := newDeliveryCase(t, false, true)
			f := fixture.placement
			f.failAssertion = false
			f.sources = fixture.inputs("producer")
			fixture.ship(fixture.owner.ID, 1, "consumer")
			fixture.ship(fixture.peer, 1, "producer")
			script := &proofStepScript{results: make(map[string]string), offerReuse: reuse}
			judge := fixture.useDirector(t, script)
			want := 4
			if reuse {
				want = 2
			}
			for _, pass := range []string{"initial", "settled"} {
				start := time.Now()
				if pass == "initial" {
					if err := fixture.collectAnswers(t, judge, 4); err != nil {
						t.Fatal(err)
					}
				} else {
					fixture.collectWithoutQuestions(t, judge)
				}
				t.Logf(
					"%s elapsed %s, cumulative launches %d, verifier starts %+v, prompt bytes %d, shared prefix %d bytes",
					pass,
					time.Since(start),
					f.launches,
					script.starts,
					script.promptBytes,
					len(script.commonPrefix),
				)
				if script.starts != (proofStepCounts{selection: 2}) || f.launches != want {
					t.Fatalf("want two reuse choices, no verifier assessments and %d launches", want)
				}
			}
		})
	}
}

type fixtureJudge struct {
	fixture *deliveryCase
	steps   enginehost.EvidenceSteps
}

func (m *fixtureJudge) judge(j proof.Judgment) enginehost.ProofModel {
	req := j.Request
	return enginehost.ProofModel{
		Steps:  m.steps,
		Reader: m.fixture.st,
		Access: enginehost.ProofRunAccess(m.fixture.st, req.Actor),
		Start: enginehost.StepStart{
			Role:   "evidence-judge",
			Epic:   req.Scope.Change,
			Caller: store.EpicCaller{Session: req.Actor},
		},
	}
}

func (m *fixtureJudge) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	return m.judge(j).Decide(ctx, j)
}

func TestBatchAssessmentAcrossPeerStages(t *testing.T) {
	t.Parallel()
	peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate"})
	due := integrationObligations()
	p := peers[0].placement
	p.coverage = map[string][]string{"go-selected": due}
	script := &proofStepScript{results: make(map[string]string), reuseGroup: true}
	for i, s := range peers {
		runScriptedGroup(t, s, script, due, false)
		assertGroupVerdicts(t, s, due)
		if script.starts != (proofStepCounts{selection: i, assessment: i + 1}) || p.launches.Load() != 1 {
			t.Fatalf(
				"stage %s: %+v, %d launches, want one assessment per stage for one physical attempt",
				s.key.Stage,
				script.starts,
				p.launches.Load(),
			)
		}
	}
}

func runScriptedGroup(
	t *testing.T,
	s *groupStage,
	script *proofStepScript,
	due []string,
	interrupt bool,
) *proofObservation {
	t.Helper()
	model, err := s.p.model(
		&v1.ProofRecord_Scope{Change: s.spec.Change, Repository: s.spec.Repository, Candidate: s.spec.Candidate},
		s.spec.Actor,
	)
	if err != nil {
		t.Fatal(err)
	}
	model.Steps = script
	s.placement.finish = true
	s.runs = enginehost.NewProofCoordinator(s.p.st, s.p.host.captures, s.p.check, s.placement, &model)
	executor := &proofObservation{groupPlacement: s.placement, interrupt: interrupt}
	s.runs.Services.Executor = executor
	s.driver.Runs = s.runs
	if err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
		t.Fatal(err)
	}
	return executor
}

func TestBatchAssessmentPreservesRefusal(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	script := &proofStepScript{results: make(map[string]string), refuseSockets: true}
	runScriptedGroup(t, s, script, groupObligations(), false)
	rows, err := s.p.InspectDelivery(t.Context(), s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	lint, sockets := groupRow(rows, "whole-lint"), groupRow(rows, "whole-sockets")
	if script.starts != (proofStepCounts{assessment: 1}) || lint == nil || !lint.Resolved() ||
		lint.Verdicts.GetAssertion().GetReason() != "lint passed" ||
		sockets == nil || sockets.Disposition != proof.Outstanding ||
		sockets.ApplicationID == "" || sockets.ApplicationID == lint.ApplicationID || sockets.VerdictID != "" ||
		!strings.Contains(sockets.Explanation, "unmeasured sockets") {
		t.Fatalf("starts %+v, lint %+v, sockets %+v", script.starts, lint, sockets)
	}
}
