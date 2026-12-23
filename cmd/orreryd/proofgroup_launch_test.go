package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// groupObligations are two compatible obligations of the reviewed go-whole recipe in phase check. Each has one
// witness, and both measure the same clean manifest, so one physical launch can carry both members.
func groupObligations() []string { return []string{"whole-lint", "whole-sockets"} }

// Integration selects the corresponding members from the affected packages.
func integrationObligations() []string { return []string{"selected-lint", "selected-sockets"} }

// groupPlacement stands in for the external edges only: the project inventory (Resolve), the verifier (Decide,
// DecideSelections) and the physical executor's launch and observation. The store, ownership ledger, coordinator
// and driver are the production path.
type groupPlacement struct {
	*productionStages
	// launches counts physical attempts. Offers run concurrently, so the count is atomic.
	launches atomic.Int64
	// finish lets Observe report. Until then the attempt stays open.
	failed        string
	finish        bool
	peer          bool
	peerPhase     string
	changedTree   bool
	changedMember string
	coverage      map[string][]string
}

func (g *groupPlacement) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return g.Resolve(ctx, a, in)
}

// Resolve returns the same clean measured manifest for every receiver of the recipe. Its coverage names the whole
// group, so the requested and actual manifests of both members are equal.
func (g *groupPlacement) Resolve(
	_ context.Context,
	_ proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	m := proto.CloneOf(in.Requested)
	m.Tree = "controlled-tree"
	m.Coverage.Members = groupObligations()
	if g.changedTree {
		m.Tree = "changed-tree"
	}
	if g.coverage != nil {
		m.Coverage.Members = g.coverage[m.Recipe]
	}
	names := []string{"base", "candidate", "devenv"}
	if m.Recipe == "go-selected" {
		names = append(
			names,
			"production and test reverse imports",
			"holdertest binary consumers",
			"integration and tmuxconf binary readers",
		)
	}
	inputs := make([]*v1.ProofRecord_Input, 0, len(names))
	for _, name := range names {
		inputs = append(inputs, &v1.ProofRecord_Input{
			Name:       name,
			Identity:   m.Coverage.Basis,
			Sha256:     m.DeclarationSha256,
			Provenance: "isolated checkout",
			State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
		})
	}
	m.SelectionBases, m.Environment, m.Config = inputs, inputs, inputs
	m.External, m.Toolchain, m.Sources, m.Dependencies = inputs, inputs, inputs, inputs
	if g.changedMember != "" && g.changedMember == in.Receiver.Obligation {
		m.External = []*v1.ProofRecord_Input{proto.CloneOf(inputs[0])}
		m.External[0].Identity = "updated external input"
	}
	if g.peer {
		declared := g.peerPhase
		if m.Recipe == "go-selected" {
			declared = "check-changed"
		}
		if declared != "" {
			phase := proto.CloneOf(inputs[0])
			phase.Name, phase.Identity = proof.PeerPhaseSeal, declared
			phase.Sha256 = fmt.Sprintf("%x", sha256.Sum256([]byte(declared)))
			m.Config = append(m.Config, phase)
		}
		for _, name := range []string{proof.MeasurementSeal, proof.ReceiverSeal} {
			value := "same physical inputs"
			if name == proof.ReceiverSeal {
				value = in.Receiver.Scope.Change
			}
			m.Config = append(
				m.Config,
				&v1.ProofRecord_Input{
					Name:       name,
					Sha256:     m.DeclarationSha256,
					Identity:   fmt.Sprintf("%x", sha256.Sum256([]byte(value))),
					Provenance: "reviewed",
					State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				},
			)
		}
	}
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	m.Digest = digest
	if g.peer {
		in.Requested = proto.CloneOf(in.Requested)
		in.Requested.Digest, err = proof.ManifestDigest(in.Requested)
		return proof.ResolvedInputs{InputRequest: in, Actual: m}, err
	}
	return proof.ResolvedInputs{InputRequest: proof.InputRequest{Receiver: in.Receiver, Requested: m}, Actual: m}, nil
}

// Decide runs each selection and answers each review or applicability for its own receiver.
func (g *groupPlacement) Decide(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	req := j.Request.GetRequest()
	if req.GetApplicability() != nil || req.GetReview() != nil {
		answer := activationJudgment(j.Request)
		if req.GetReview() != nil && req.Receiver.Obligation == g.failed {
			answer.GetDecision().GetReview().Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			answer.GetDecision().GetReview().Assertion.Reason = "recorded negative result"
		}
		return answer, nil
	}
	sel := req.GetSelection()
	if len(sel.GetObligationIds()) != 1 {
		return nil, proof.ErrUnavailable
	}
	answer := proto.CloneOf(j.Request)
	answer.Reason = "Measure the changed lint inputs"
	answer.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: j.Request.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{{
						ObligationId: sel.ObligationIds[0],
						Action:       "run",
						Reason:       answer.Reason,
					}},
				},
			},
		},
	}
	return answer, nil
}

// DecideSelections judges each selection alone, as the batch path asks of the model.
func (g *groupPlacement) DecideSelections(ctx context.Context, js []proof.Judgment) ([]*proof.Record, error) {
	answers := make([]*proof.Record, 0, len(js))
	for _, j := range js {
		answer, err := g.Decide(ctx, j)
		if err != nil {
			return nil, err
		}
		answers = append(answers, answer)
	}
	return answers, nil
}

// Launch admits one physical attempt and binds its capture to the ledger, as the warden would.
func (g *groupPlacement) Launch(
	ctx context.Context,
	_ proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	n := g.launches.Add(1)
	c := w.Source.Inputs.Receiver
	row := store.Capture{
		ID:         fmt.Sprintf("controlled-capture-%d", n),
		Epic:       c.Scope.Change,
		Repository: c.Scope.Repository,
		Commit:     c.Scope.Candidate,
		Host:       noticesWiringHost,
		Runner:     "local",
		Argv:       w.Source.Inputs.Actual.Argv,
		Limit:      60,
		Created:    routingNow(),
		Started:    routingNow(),
		Holder:     "holder",
		Grant:      "held",
	}
	run := store.EvidenceRun{ID: w.WardenRequest, Item: c.Requirement, Phase: c.Phase}
	if err := g.st.BindProofPlacement(ctx, w.Fence, nil, []byte("placement"), row, run); err != nil {
		return nil, fmt.Errorf("bind placement: %w", err)
	}
	return &v1.ProofRecord_Attempt{
		AttemptId:  row.ID,
		Generation: w.Generation,
		ManifestId: w.Source.Execution.ManifestId,
		Run:        run.ID,
		Capture:    row.ID,
		Host:       row.Host,
		Consumers:  w.Source.Execution.Consumers,
	}, nil
}

// Clean has nothing to remove: the fixture keeps no holder or checkout.
func (*groupPlacement) Clean(context.Context, proof.RunAuthority, proof.RunWork) error { return nil }

// Observe reports every member of the launch from one controlled run: one output, one observation, one part per member.
func (g *groupPlacement) Observe(
	ctx context.Context,
	_ proof.RunAuthority,
	work proof.RunWork,
	retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if !g.finish {
		return nil, proof.ErrUnavailable
	}
	path, err := store.Path(g.getenv)
	if err != nil {
		return nil, fmt.Errorf("test state: %w", err)
	}
	report := []byte("no lint findings")
	size := int64(len(report))
	digest := fmt.Sprintf("%x", sha256.Sum256(report))
	blobs := filepath.Join(filepath.Dir(path), "evidence", "blobs")
	if err = os.MkdirAll(blobs, 0o700); err != nil {
		return nil, fmt.Errorf("test blobs: %w", err)
	}
	if err = os.WriteFile(filepath.Join(blobs, digest+".log"), report, 0o600); err != nil {
		return nil, fmt.Errorf("test report: %w", err)
	}
	attempt := work.Attempt
	end := store.EvidenceCapture{LogHash: digest, LogBytes: size, At: routingNow()}
	if err = g.st.KeepProofCapture(
		ctx,
		work.Fence,
		[]byte("placement"),
		attempt.Capture,
		work.WardenRequest,
		end,
	); err != nil {
		return nil, fmt.Errorf("save report: %w", err)
	}
	const passed = v1.ProofRecord_OUTCOME_SUCCEEDED
	out := &v1.ProofRecord_Output{Run: attempt.Run, Kind: "log", Sha256: digest, Size: &size, Integrity: passed}
	members := slices.Clone(work.Source.Execution.Members)
	parts := make([]*v1.ProofRecord_Member, 0, len(members))
	for _, name := range members {
		parts = append(parts, &v1.ProofRecord_Member{
			Name:    name,
			Witness: name,
			State:   passed,
			Reason:  "no lint findings",
			Outputs: []*v1.ProofRecord_Output{out},
		})
	}
	observation := &v1.ProofRecord_Observation{
		AttemptId:  attempt.AttemptId,
		ManifestId: attempt.ManifestId,
		Integrity:  passed,
		ExitCode:   new(int32),
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "reported",
			Basis:   attempt.AttemptId,
			Members: members,
		},
		Members: parts,
		Outputs: []*v1.ProofRecord_Output{out},
	}
	if g.failed != "" {
		observation.Coverage.Kind = "reported-members-v1"
		for _, part := range parts {
			if part.Name == g.failed {
				part.State = v1.ProofRecord_OUTCOME_FAILED
				part.Reason = "controlled failure"
			}
		}
	}
	data, err := proto.Marshal(observation)
	if err != nil {
		return nil, fmt.Errorf("encode report: %w", err)
	}
	observation.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	record := &proof.Record{
		Version:   proof.Version,
		Id:        "controlled-observation-" + attempt.AttemptId,
		RequestId: work.Source.RequestID,
		Scope:     work.Source.Inputs.Receiver.Scope,
		State:     passed,
		Reason:    "controlled lint",
		Payload:   &v1.ProofRecord_Observation_{Observation: observation},
	}
	if err = retain(record); err != nil {
		return nil, fmt.Errorf("retain report: %w", err)
	}
	return &v1.ProofRecord_Executed{Attempt: attempt, ObservationIds: []string{record.Id}}, nil
}

// groupStage is the task-gate stage of one writer's check gate, driven by the production driver on the real store.
type groupStage struct {
	p           *productionStages
	pin         *proof.Pin
	spec        proof.ActivationSpec
	binding     proof.StageBinding
	composition proof.StageBinding
	a           proof.RunAuthority
	key         proof.StageKey
	placement   *groupPlacement
	runs        *enginehost.ProofCoordinator
	driver      enginehost.ProofStageDriver
}

// newGroupStage prepares the task gate "check" of a writer's commit. missingBaseline runs the production build to the
// writer's live step, and the gate it records is the one the reviewed policy binds. The step and loop are real store
// rows, built as TestProductionWriterGateReadoption builds them. The stage is registered at store level: the production
// PrepareStage would also drive the gate's whole check inventory, and this test offers its two members alone.
func newGroupStage(t *testing.T) *groupStage {
	t.Helper()
	ctx := t.Context()
	b := missingBaseline(t, baselineSetup{})
	gate := *b.build.gate
	epic, err := b.st.Epic(ctx, b.change)
	if err != nil {
		t.Fatal(err)
	}
	repo := epic.Repository
	writeRoutingFile(t, filepath.Join(repo, "solution"), "changed")
	buildWiringGit(t, repo, "add", "solution")
	buildWiringGit(t, repo, "commit", "-qm", "writer")
	head := buildWiringGit(t, repo, "rev-parse", "HEAD")
	data, err := json.Marshal(gate)
	if err != nil {
		t.Fatal(err)
	}
	step := store.StepAdd{
		ID:         gate.Step,
		Epic:       gate.Change,
		Task:       gate.Task,
		Revision:   gate.Base,
		Host:       epic.Host,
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
	plan, err := b.ResolveTaskProof(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Unbound || plan.Binding.Stage != enginehost.TaskGate || plan.Binding.Gate != gate.Gate {
		t.Fatalf("task gate not bound by the reviewed policy: %+v", plan)
	}
	// The activation fields of this gate, as TaskProofRequest.activation sets them for a production gate.
	current, err := json.Marshal(gate)
	if err != nil {
		t.Fatal(err)
	}
	spec := plan.Spec
	spec.InputDigest = fmt.Sprintf("%x", sha256.Sum256(append(current, spec.InputDigest...)))
	spec.Change, spec.ExecutionBase, spec.Candidate = gate.Change, gate.Base, gate.Candidate
	spec.Task, spec.TaskVersion, spec.Try, spec.Slot = gate.Task, gate.Version, gate.Try, gate.Slot
	spec.Attempt, spec.Generation, spec.Round = gate.Rerun, gate.Generation, gate.Round
	spec.WriterStep, spec.Provisional = gate.Step, true
	binding := plan.Binding
	a := plan.Authority
	key, err := b.st.PrepareStage(ctx, a, spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	a.Access.Stage = key
	placement := &groupPlacement{productionStages: b.productionStages}
	runs := enginehost.NewProofCoordinator(b.st, b.host.captures, b.check, placement, placement)
	runs.Services.Executor = placement
	return &groupStage{
		p:         b.productionStages,
		pin:       epic.ProofPin,
		spec:      spec,
		binding:   binding,
		a:         a,
		key:       key,
		placement: placement,
		runs:      runs,
		driver:    enginehost.ProofStageDriver{StageService: placement, Runs: runs},
	}
}

// groupOwners lists the obligations of the receivers a physical work item saved as its consumers.
func groupOwners(work proof.RunWork) []string {
	out := make([]string, 0, len(work.Owners))
	for _, owner := range work.Owners {
		out = append(out, owner.Receiver.GetObligation())
	}
	slices.Sort(out)
	return out
}

// assertOneGroupLaunch offers due to the stage's driver and checks the one physical launch it makes. The launch must
// carry every member, stop at the controlled observation and save one consumer per member. It then settles that launch
// with one resume, checks each member's own verdict, and checks that a repeated binding of settled members launches
// nothing. label names the stage in the launch-count message.
func assertOneGroupLaunch(t *testing.T, s *groupStage, label string, due []string) {
	t.Helper()
	ctx := t.Context()
	err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
	if got := s.placement.launches.Load(); got != 1 {
		t.Fatalf("one %s made %d physical launches, want 1 carrying both members: %v", label, got, err)
	}
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("launch did not stop at the controlled observation: %v", err)
	}
	works, err := s.runs.Services.Ownership.Recoverable(ctx, s.a)
	if err != nil {
		t.Fatalf("recoverable work: %v", err)
	}
	if len(works) != 1 {
		t.Fatalf("%d physical work items, want 1 for the group", len(works))
	}
	work := works[0]
	if members := slices.Sorted(slices.Values(work.Source.Execution.Members)); !slices.Equal(members, due) {
		t.Fatalf("launch members %v, want %v", members, due)
	}
	if owners := groupOwners(work); !slices.Equal(owners, due) {
		t.Fatalf("saved consumers %v, want one per member %v", owners, due)
	}
	// The controlled run now reports. One resume settles the launch; each member then carries its own verdict.
	s.placement.finish = true
	if err := s.runs.Resume(ctx, s.a); err != nil {
		t.Fatalf("settle the grouped launch: %v", err)
	}
	if got := s.placement.launches.Load(); got != 1 {
		t.Fatalf("settling the launch started another: %d launches", got)
	}
	assertGroupVerdicts(t, s, due)
}

func assertGroupVerdicts(t *testing.T, s *groupStage, due []string) {
	t.Helper()
	ctx := t.Context()
	rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	verdicts := make(map[string]string, len(due))
	for _, ob := range due {
		progress := groupRow(rows, ob)
		if progress == nil || !progress.Resolved() {
			t.Fatalf("%s is not resolved: %+v", ob, progress)
		}
		assertion := progress.Verdicts.GetAssertion()
		if assertion.GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED ||
			!slices.Equal(assertion.GetMembers(), []string{ob}) {
			t.Fatalf("%s verdict %v, want its own success", ob, assertion)
		}
		verdicts[ob] = progress.VerdictID
	}
	if verdicts[due[0]] == verdicts[due[1]] {
		t.Fatalf("both members share verdict %q", verdicts[due[0]])
	}

	// A repeated binding of settled members has nothing to offer.
	if err = s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, rows); err != nil {
		t.Fatalf("repeated binding of settled members: %v", err)
	}
	if got := s.placement.launches.Load(); got != 1 {
		t.Fatalf("repeated binding launched again: %d launches", got)
	}
}

// TestWholeLintAndSocketsShareOneLaunch measures whole-lint and whole-sockets of one reviewed recipe on the same clean
// manifest. The group must reach one physical launch that carries both members, file one verdict for each, and launch
// nothing again on a repeated binding.
func TestWholeLintAndSocketsShareOneLaunch(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	assertOneGroupLaunch(t, s, "reviewed group", groupObligations())
}

// newIntegrationGroupStage prepares the non-task integration stage of one activation: the "integration" binding an older
// pin carries beside "integrate", which names no gate and no task. Its spec is bound to a running integrate node of the
// epic, the node kind the store's integration checks read, with no task in its consumers.
func newIntegrationGroupStage(t *testing.T) *groupStage {
	t.Helper()
	ctx := t.Context()
	reviewed, err := os.ReadFile("../../" + proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	p, pin, stages, policy := productionFixtureWithPolicy(t, string(reviewed)+`
[[bindings]]
stage = "integration"
scope = { required = true, phases = ["check-changed", "shared-input", "claim"] }
`)
	row := activationChange(t, p, pin, stages)
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	plan, err := p.ResolveRelease(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var binding, composition proof.StageBinding
	for _, b := range policy.Bindings {
		if b.Stage == "integrate" {
			composition = b
		}
		if b.Stage == "integration" {
			binding = b
		}
	}
	if binding.Stage != "integration" || binding.Gate != "" {
		t.Fatalf("integration binding missing or gated: %+v", binding)
	}
	const path = "integrate"
	node := store.NodeRun{
		Path: path, ID: "integrate-run", Node: path, Kind: "integrate",
		Attempt: 1, Round: 1, Mark: 1, Revision: row.StoredBase, State: "running",
	}
	if err = p.st.StartNodes(ctx, row.ID, []store.NodeRun{node}, nil, routingNow()); err != nil {
		t.Fatal(err)
	}
	spec := plan.Spec
	spec.Node, spec.Attempt, spec.Round, spec.Generation = path, node.Attempt, node.Round, node.Mark
	a := plan.Authority
	key, err := p.st.PrepareStage(ctx, a, spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	a.Access.Stage = key
	placement := &groupPlacement{
		productionStages: p,
		coverage:         map[string][]string{"go-selected": integrationObligations()},
	}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	return &groupStage{
		p:           p,
		pin:         pin,
		spec:        spec,
		binding:     binding,
		composition: composition,
		a:           a,
		key:         key,
		placement:   placement,
		runs:        runs,
		driver:      enginehost.ProofStageDriver{StageService: placement, Runs: runs},
	}
}

// TestIntegrationSiblingsShareOneLaunch is the non-task counterpart of TestWholeLintAndSocketsShareOneLaunch. Two clean
// siblings of an older pin's "integration" stage, which has no gate and no task, measure the same manifest. The stage must
// reach one physical launch that carries both members, settle that launch with one resume, and file one verdict for each.
func TestIntegrationSiblingsShareOneLaunch(t *testing.T) {
	t.Parallel()
	s := newIntegrationGroupStage(t)
	assertOneGroupLaunch(t, s, "integration group", integrationObligations())
}

func groupRow(rows []proof.StageProgress, obligation string) *proof.StageProgress {
	for i := range rows {
		if rows[i].Obligation == obligation {
			return &rows[i]
		}
	}
	return nil
}

// A per-row judge and a batch judge must produce identical work for these siblings.
func TestReviewedGroupAcrossDecisions(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	s.runs.Services.Model = proof.RespondFunc(s.placement.Decide)
	assertOneGroupLaunch(t, s, "per-row selection", groupObligations())
}

type interruptedOffers struct{ proof.Coordinator }

func (interruptedOffers) Offer(context.Context, proof.RunAuthority, []proof.MemberSet) ([]proof.RunWork, error) {
	return nil, context.Canceled
}

func TestReviewedGroupResumeBeforeAdmission(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	before := s.driver
	before.Scheduler = interruptedOffers{}
	due := groupObligations()
	err := before.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil)
	if !errors.Is(err, context.Canceled) || s.placement.launches.Load() != 0 {
		t.Fatalf("expected interruption before admission: %v", err)
	}
	assertOneGroupLaunch(t, s, "recovered decisions", due)
}

func TestReviewedGroupSamplePolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		sample *bool
		want   int64
	}{
		{"cost caveat", proto.Bool(false), 1},
		{"independent control", proto.Bool(true), 2},
		{"legacy doubt", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// An eligible prior gives both members a real sampling choice.
			// A mandatory first measurement has no selection turn.
			s := measuredWriter(t)
			assertOneGroupLaunch(t, s, "first measurement", groupObligations())
			nextWriterCandidate(t, s, "check sampling policy")
			s.placement.finish = false
			before := s.placement.launches.Load()
			var selections atomic.Int64
			s.runs.Services.Model = proof.RespondFunc(
				func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
					r, err := s.placement.Decide(ctx, j)
					if rows := r.GetDecision().GetSelection().GetDispositions(); len(rows) == 1 {
						if !slices.ContainsFunc(
							j.Citations,
							func(c *proof.Record) bool { return c.GetObservation() != nil },
						) {
							t.Error("missing prior at sampling decision")
						}
						selections.Add(1)
						rows[0].Uncertainties = []string{"cost unknown"}
						rows[0].SeparateSample = tc.sample
					}
					return r, err
				},
			)
			err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", groupObligations(), nil)
			if selections.Load() != 2 {
				t.Fatalf("got %d sampling decisions, want 2", selections.Load())
			}
			if !errors.Is(err, proof.ErrUnavailable) || s.placement.launches.Load()-before != tc.want {
				t.Fatalf("want %d launches, got %d: %v", tc.want, s.placement.launches.Load()-before, err)
			}
		})
	}
}

func TestReviewedGroupPartialAdmission(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	due := groupObligations()
	for i := 1; i <= len(due); i++ {
		err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due[:i], nil)
		if !errors.Is(err, proof.ErrUnavailable) || s.placement.launches.Load() != int64(i) {
			t.Fatalf("after %d due: %d launches: %v", i, s.placement.launches.Load(), err)
		}
	}
}

func TestReviewedGroupDeclinedReuse(t *testing.T) {
	t.Parallel()
	s := newGroupStage(t)
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := s.placement.Decide(ctx, j)
		if rows := r.GetDecision().GetSelection().GetDispositions(); len(rows) == 1 {
			rows[0].SeparateSample = proto.Bool(false)
			if strings.Contains(rows[0].ObligationId, "whole-lint") {
				rows[0].Action = "reuse"
				rows[0].Coverage = &v1.ProofRecord_Coverage{Basis: "prior claimed", Members: []string{"missing"}}
			}
		}
		return r, err
	})
	assertOneGroupLaunch(t, s, "declined reuse", groupObligations())
}

func TestReviewedGroupCompletedEvidence(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"identical", "different tree", "independent", "fresh source"} {
		t.Run(test, func(t *testing.T) {
			t.Parallel()
			checkCompletedEvidence(t, test)
		})
	}
}

func checkCompletedEvidence(t *testing.T, test string) {
	t.Helper()
	ctx := t.Context()
	s := newIntegrationGroupStage(t)
	due := integrationObligations()
	if test == "fresh source" {
		s.placement.finish = true
		s.a.Fresh = true
		s.a.FreshnessID = "sample"
		err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
		if err != nil || s.placement.launches.Load() != 2 {
			t.Fatalf("fresh launches: %d %v", s.placement.launches.Load(), err)
		}
		s.a.Fresh = false
		s.a.FreshnessID = ""
	} else {
		assertOneGroupLaunch(t, s, "first stage", due)
	}
	s.placement.changedTree = test == "different tree"
	rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	binding := s.composition
	auth := s.a
	auth.Access.Stage = proof.StageKey{}
	key, err := s.p.st.PrepareStage(ctx, auth, s.spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	auth.Access.Stage = key
	auth.Independent = test == "independent"
	var offered atomic.Int64
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := s.placement.Decide(ctx, j)
		if choices := r.GetDecision().GetSelection().GetDispositions(); len(choices) == 1 {
			for _, rec := range j.Citations {
				if rec.GetObservation() == nil {
					continue
				}
				offered.Add(1)
				choices[0].Action = "reuse"
				choices[0].Reason = "Same measured inputs and witness"
				choices[0].Coverage = &v1.ProofRecord_Coverage{Basis: "same check", Members: []string{rec.Id}}
				break
			}
		}
		return r, err
	})
	err = s.driver.RunBinding(ctx, auth, s.spec, binding, *s.pin, "", due, rows)
	wantOffers, wantLaunches := int64(2), int64(1)
	switch test {
	case "different tree":
		wantOffers, wantLaunches = 0, 2
	case "independent", "fresh source":
		wantOffers, wantLaunches = 0, 3
	}
	if err != nil || offered.Load() != wantOffers || s.placement.launches.Load() != wantLaunches {
		t.Fatalf(
			"offered %d prior observations, total launches %d: %v",
			offered.Load(),
			s.placement.launches.Load(),
			err,
		)
	}
	after, err := s.p.InspectDelivery(ctx, auth, key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range due {
		old := groupRow(rows, id)
		if !slices.ContainsFunc(after, func(r proof.StageProgress) bool {
			return r.Key == key && r.Obligation == id && r.Resolved() && r.ApplicationID != old.ApplicationID &&
				r.VerdictID != old.VerdictID
		}) {
			t.Fatalf("missing independent review for %s", id)
		}
	}
}

func TestReviewedGroupEightReceivers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newGroupStage(t)
	s.runs.Services.Model = proof.RespondFunc(s.placement.Decide)
	whole := []string{"whole-race", "whole-sockets", "whole-budget", "coverage-profile", "coverage-floor"}
	selected := []string{"selected-race", "selected-sockets", "selected-budget"}
	s.placement.coverage = map[string][]string{"go-whole": whole, "go-selected": selected}
	due := slices.Concat(whole, selected)
	err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
	if !errors.Is(err, proof.ErrUnavailable) || s.placement.launches.Load() != 2 {
		t.Fatalf("want two launches, got %d: %v", s.placement.launches.Load(), err)
	}
	works, err := s.runs.Services.Ownership.Recoverable(ctx, s.a)
	if err != nil || len(works) != 2 {
		t.Fatalf("recover %d: %v", len(works), err)
	}
	for _, work := range works {
		want := slices.Sorted(slices.Values(s.placement.coverage[work.Source.Inputs.Actual.Recipe]))
		if !slices.Equal(groupOwners(work), want) {
			t.Fatalf("owners %v want %v", groupOwners(work), want)
		}
	}
	s.placement.finish = true
	if err = s.runs.Resume(ctx, s.a); err != nil {
		t.Fatal(err)
	}
	rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range due {
		r := groupRow(rows, id)
		if r == nil || !r.Resolved() || !slices.Equal(r.Verdicts.GetAssertion().GetMembers(), []string{id}) {
			t.Fatalf("missing verdict for %s", id)
		}
	}
}

func TestIndependentMemberVerdicts(t *testing.T) {
	t.Parallel()
	for _, failed := range integrationObligations() {
		t.Run(failed, func(t *testing.T) {
			t.Parallel()
			s := newIntegrationGroupStage(t)
			s.placement.finish = true
			s.placement.failed = failed
			ctx := t.Context()
			err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", integrationObligations(), nil)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range integrationObligations() {
				row := groupRow(rows, id)
				want := v1.ProofRecord_OUTCOME_SUCCEEDED
				if id == failed {
					want = v1.ProofRecord_OUTCOME_FAILED
				}
				if row == nil || !row.Resolved() || row.Verdicts.Assertion.Outcome != want {
					t.Errorf("missing %s verdict for %s: %+v", want, id, row)
				}
			}
			if got := s.placement.launches.Load(); got != 1 {
				t.Fatalf("%d launches", got)
			}
		})
	}
}
