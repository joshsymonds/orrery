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
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type activationRepository struct{ t *testing.T }

func (r activationRepository) ReadProofBlob(
	_ context.Context,
	repo, _, commit, path string,
) (string, []byte, bool, error) {
	data, err := os.ReadFile(filepath.Join(repo, path))
	if err != nil {
		return "", nil, false, err
	}
	return buildWiringGit(r.t, repo, "rev-parse", commit+":"+path), data, true, nil
}

func productionFixture(t *testing.T) (*productionStages, *proof.Pin, *proof.StagePin, proof.StagePolicy) {
	t.Helper()
	return productionFixtureWithPolicy(t, "")
}

func productionFixtureWithPolicy(
	t *testing.T,
	policyText string,
) (*productionStages, *proof.Pin, *proof.StagePin, proof.StagePolicy) {
	t.Helper()
	return productionFixtureFiles(t, policyText, "")
}

func productionFixtureFiles(
	t *testing.T,
	policyText, decl string,
) (*productionStages, *proof.Pin, *proof.StagePin, proof.StagePolicy) {
	t.Helper()
	st, getenv := openLimitStore(t)
	writeRoutingFile(
		t,
		filepath.Join(getenv("XDG_CONFIG_HOME"), "orrery", "role-definitions.toml"),
		roleDefinitionsText("verifier", "warden", "planner"),
	)
	host, _ := startSessionsHost(t, st, getenv, &recordingRouter{})
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Error(err)
		}
	})
	p := host.proofStages
	verifier, installed := host.proofRuns.Services.Model.(*stageVerifier)
	app, bound := host.proofRuns.Services.Application.(enginehost.ProofApplicability)
	if p == nil || p.assessments == nil || p.assessments.notice != st ||
		host.broker == nil || host.pools != host.broker || host.warden == nil ||
		!host.captures.SupportsProofRuns(host.broker) ||
		!installed || verifier == nil || verifier.productionStages != p || !bound || app.Model != verifier ||
		host.proofRuns.Services.Resolver != p ||
		host.proofRuns.Ledger != st {
		t.Fatal("daemon did not install the broker-backed proof service")
	}
	var _ interpret.ReleaseStages = p
	ctx := t.Context()
	repo, _ := buildWiringRepo(t)
	for _, path := range []string{proof.DeclarationPath, proof.StagePolicyPath} {
		data, err := os.ReadFile(filepath.Join("../..", path))
		if err != nil {
			t.Fatal(err)
		}
		if path == proof.DeclarationPath && decl != "" {
			data = []byte(decl)
		}
		if path == proof.StagePolicyPath && policyText != "" {
			data = []byte(policyText)
		}
		writeRoutingFile(t, filepath.Join(repo, path), string(data))
	}
	buildWiringGit(t, repo, "add", ".orrery")
	buildWiringGit(t, repo, "commit", "-qm", "reviewed")
	base := buildWiringGit(t, repo, "rev-parse", "HEAD")
	source := activationRepository{t}
	pin, err := proof.Resolve(
		ctx,
		source,
		proof.ResolveRequest{Repository: repo, Host: noticesWiringHost, Base: base, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	object, data, _, err := source.ReadProofBlob(ctx, repo, noticesWiringHost, base, proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	stages, err := proof.PinStages(pin, object, data)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := stages.Policy(pin)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.CheckStagePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	return p, pin, stages, policy
}

func TestProductionProofActivation(t *testing.T) {
	t.Parallel()
	p, pin, stages, policy := productionFixture(t)
	st, repo, base := p.st, pin.Repository, pin.Base
	t.Run("composition and release", func(t *testing.T) {
		exerciseActivation(t, p, pin, stages, policy)
	})
	t.Run("missing service", func(t *testing.T) {
		missing := &productionStages{st: p.st, host: &sessionHost{}, hosts: p.hosts, getenv: p.getenv}
		if !errors.Is(missing.CheckStagePolicy(t.Context(), policy), proof.ErrUnavailable) {
			t.Fatal("missing services accepted")
		}
	})
	t.Run("retained execution", func(t *testing.T) {
		createBuildWiringEpic(t, st, repo, base)
		plan, planErr := p.ResolveTaskProof(
			t.Context(),
			enginehost.TaskProofRequest{Change: buildWiringEpic, Stage: enginehost.TaskGate, Gate: "check"},
		)
		if planErr != nil || !plan.Unbound {
			t.Fatalf("retained gate %v: %v", plan, planErr)
		}
	})
	t.Run("reviewed execution", func(t *testing.T) {
		req := enginehost.TaskProofRequest{Task: "T1", Version: 1, Slot: new(uint32), Stage: enginehost.TaskCandidate}
		task := store.ChangeTask{Seq: 1, Version: 1, Contributes: []string{"R7", "R8"}}
		epic := store.ChangeRow{Tasks: []store.ChangeTask{task}}
		links, linkErr := taskLinks(epic, req)
		if linkErr != nil || !slices.Equal(links, task.Contributes) {
			t.Fatalf("contributions %v: %v", links, linkErr)
		}
		req.Requirement = "R9"
		if _, linkErr = taskLinks(epic, req); !errors.Is(linkErr, proof.ErrForbidden) {
			t.Fatal("foreign requirement")
		}
		req.Requirement = ""
		epic.Tasks[0].Contributes = nil
		if links, linkErr = taskLinks(epic, req); linkErr != nil || len(links) != 0 {
			t.Fatal("invented canonical claim")
		}
		req.Item.Conclusion = "substituted"
		if _, linkErr = taskLinks(epic, req); !errors.Is(linkErr, proof.ErrStale) {
			t.Fatal("substituted evidence")
		}
	})
}

func activationChange(
	t *testing.T,
	p *productionStages,
	pin *proof.Pin,
	stages *proof.StagePin,
) store.ChangeRow {
	t.Helper()
	return activationDelivery(t, p, pin, stages, nil)
}

func activationDelivery(
	t *testing.T,
	p *productionStages,
	pin *proof.Pin,
	stages *proof.StagePin,
	gates []store.EpicGate,
	peers ...string,
) store.ChangeRow {
	t.Helper()
	return activationWithPeerPolicy(t, p, pin, stages, stages, gates, false, peers...)
}

func activationWithPeerPolicy(
	t *testing.T,
	p *productionStages,
	pin *proof.Pin,
	stages, peerStages *proof.StagePin,
	gates []store.EpicGate,
	twoClaims bool,
	peers ...string,
) store.ChangeRow {
	t.Helper()
	return beginActivation(t, p, pin, stages, peerStages, gates, nil, twoClaims, peers...)
}

func beginActivation(
	t *testing.T,
	p *productionStages,
	pin *proof.Pin,
	stages, peerStages *proof.StagePin,
	gates []store.EpicGate,
	done []string,
	twoClaims bool,
	peers ...string,
) store.ChangeRow {
	t.Helper()
	ctx := t.Context()
	st := p.st
	const design = "proof-activation"
	const contract = "test-1234567/agreement"
	const id = "test-1234567/proof"
	const actor = "proof-writer"
	at := routingNow()
	if err := st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: actor, Dir: pin.Repository, State: "idle"}},
		at,
	); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDesign(
		ctx,
		store.Design{ID: design, Title: "Proof", Conversation: actor, Created: at},
	); err != nil {
		t.Fatal(err)
	}
	claims := []string{"R1"}
	requirements := `{"id":"R1","text":"Output matches","item":{"conclusion":"Output matches"}}`
	if twoClaims {
		claims = append(claims, "R2")
		requirements += `,{"id":"R2","text":"No warnings","item":{"conclusion":"No warnings"}}`
	}
	body := func(name string) string {
		return fmt.Sprintf(
			`{"id":%q,"title":"Proof","repository":%q,"intent":"Measure","requirements":[%s]}`,
			name,
			pin.Repository,
			requirements,
		)
	}
	if err := st.ProposeContractInDesign(
		ctx,
		design,
		contract,
		store.ContractVersion{
			Title:      "Proof",
			Repository: pin.Repository,
			Body:       body(contract),
			Writer:     actor,
			At:         at.Unix(),
		},
	); err != nil {
		t.Fatal(err)
	}
	change := &v1.DeliveryChange{
		Id:            id,
		Title:         "Proof",
		Repository:    pin.Repository,
		Host:          pin.Host,
		Base:          pin.Base,
		Target:        "main",
		Reason:        "Measure",
		Owns:          claims,
		Specification: body(id),
	}
	changes := make([]*v1.DeliveryChange, 1, 1+len(peers))
	changes[0] = change
	for _, peer := range peers {
		contributor := proto.CloneOf(change)
		contributor.Id, contributor.Specification = peer, body(peer)
		contributor.Owns, contributor.Contributes = nil, claims
		changes = append(changes, contributor)
	}
	open := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	plan, err := st.DecideDelivery(
		ctx,
		&v1.DeliveryDecideRequest{
			Contract: contract,
			Version:  1,
			Action:   "plan",
			Reason:   "Measure",
			Proposed: &v1.DeliveryPlan{Changes: changes},
		},
		"director",
		actor,
		at,
		nil,
		open,
	)
	if err != nil {
		t.Fatal(err)
	}
	row := store.ChangeRow{
		ID:          id,
		Repository:  pin.Repository,
		Title:       change.Title,
		Base:        pin.Base,
		Host:        pin.Host,
		Created:     at,
		Changed:     at,
		Phase:       "accepted",
		ProofPin:    pin,
		ProofStages: stages,
		Gates:       gates,
		DoneGates:   done,
	}
	row.Workflow.Name = store.DefaultWorkflowName
	spec, err := store.DeliverySpecification(plan.Plan.Changes[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range spec.Requirements {
		row.Requirements = append(row.Requirements, store.RequirementOf(r))
	}
	rows := make([]store.ChangeRow, 1, 1+len(peers))
	rows[0] = row
	if stages == nil && peerStages == nil {
		rows[0].ProofPin = nil
	}
	for _, peer := range peers {
		extra := row
		extra.ID = peer
		extra.ProofStages = peerStages
		rows = append(rows, extra)
	}
	if _, err = st.DecideDelivery(
		ctx,
		&v1.DeliveryDecideRequest{
			Contract: contract,
			Version:  1,
			Plan:     plan.Plan.Revision,
			Action:   "begin",
			Reason:   "Measure",
		},
		"owner",
		"",
		at,
		rows,
		open,
	); err != nil {
		t.Fatal(err)
	}
	if len(peers) > 0 || len(gates) > 0 {
		return row
	}
	if stages == nil && peerStages == nil {
		planActivationTask(t, p, id)
		return row
	}
	t.Run("planned task", func(t *testing.T) { activationTask(t, p, id, pin.Base) })
	if err = st.StartNodes(
		ctx,
		id,
		[]store.NodeRun{
			{Path: "compose", ID: "compose", Node: "compose", Kind: "integrate", Attempt: 1, Mark: 1},
			{Path: "publish", ID: "publish", Node: "publish", Kind: "release", Attempt: 1, Mark: 2},
		},
		nil,
		at,
	); err != nil {
		t.Fatal(err)
	}
	row, err = st.Epic(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func exerciseActivation(
	t *testing.T,
	p *productionStages,
	pin *proof.Pin,
	stages *proof.StagePin,
	policy proof.StagePolicy,
) {
	t.Helper()
	ctx := t.Context()
	row := activationChange(t, p, pin, stages)
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	plan, err := p.ResolveRelease(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var binding proof.StageBinding
	for _, b := range policy.Bindings {
		if b.Stage == "release" {
			binding = b
		}
	}
	a := plan.Authority
	t.Run("composition", func(t *testing.T) {
		composition := plan.Spec
		composition.Node, composition.Generation = "compose", 1
		for _, stage := range policy.Bindings {
			if stage.Stage != "integrate" {
				continue
			}
			key, prepareErr := p.st.PrepareStage(ctx, a, composition, stage)
			if prepareErr != nil {
				t.Fatal(prepareErr)
			}
			if key.Stage != stage.Stage || key.Activation.Key() == "" {
				t.Fatal("no integration authority")
			}
			rows, inspectErr := p.InspectDelivery(ctx, a, key.Activation)
			if inspectErr != nil || len(rows) != 0 {
				t.Fatalf("unmeasured composition %v: %v", rows, inspectErr)
			}
			return
		}
		t.Fatal("missing integration binding")
	})
	k, err := p.PrepareStage(ctx, a, plan.Spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Solutions, []string{"accepted-claim"}) || k.Stage != "release" || k.Activation.Key() == "" ||
		plan.Spec.PolicyDigest != stages.SHA256 ||
		plan.Spec.Authorized.Version != 1 {
		t.Fatal("missing reviewed release authority")
	}
	stale := plan.Spec
	stale.Generation++
	if _, err = p.PrepareStage(ctx, a, stale, binding); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("stale release generation: %v", err)
	}
	a.Access.Stage = k
	if err = p.host.proofRuns.Resume(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err = p.ProveRelease(ctx, a, k, []string{"whole-lint"}); err == nil {
		t.Fatal("fixture without a reporter proved release")
	}
	if !strings.Contains(err.Error(), "go run ./scripts/proofproject discover go-whole") {
		t.Fatalf("expected failure at reviewed discovery, got %v", err)
	}
	rows, err := p.InspectDelivery(ctx, a, k.Activation)
	if err != nil || len(rows) != 0 {
		t.Fatalf("credit without reporter %v: %v", rows, err)
	}
	activationRecovery(t, p, a, plan, binding, pin)
}

type activationPlacement struct {
	fixtureInputs map[string][]string
	*productionStages
	sources            []*v1.ProofRecord_Input
	failAssertion      bool
	failRequirement    string
	changedChange      string
	changedRequirement string
	interruptReview    bool
	finish             bool
	launches           int
	decisions          int
	fence              proof.Fence
	// mu guards launches, decisions and fence, which concurrent runs of one placement write.
	mu sync.Mutex
}

func (f *activationPlacement) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return f.Resolve(ctx, a, in)
}

func (f *activationPlacement) Resolve(
	_ context.Context,
	_ proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	m := proto.CloneOf(in.Requested)
	m.Tree = "controlled-tree"
	m.Coverage.Members = []string{in.Receiver.Obligation}
	inputs := make([]*v1.ProofRecord_Input, 0, 3)
	for _, name := range append([]string{"base", "candidate", "devenv"}, f.fixtureInputs[m.Recipe]...) {
		inputs = append(
			inputs,
			&v1.ProofRecord_Input{
				Name:       name,
				Identity:   m.Coverage.Basis,
				Sha256:     m.DeclarationSha256,
				Provenance: "isolated checkout",
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
			},
		)
	}
	m.SelectionBases, m.Environment, m.Config, m.External, m.Toolchain, m.Sources, m.Dependencies = inputs, inputs, inputs, inputs, inputs, inputs, inputs
	if f.sources != nil {
		m.Sources = f.sources
	}
	if f.changedChange != "" && in.Receiver.Scope.Change == f.changedChange &&
		in.Receiver.Requirement == f.changedRequirement {
		m.External = []*v1.ProofRecord_Input{proto.CloneOf(inputs[0])}
		m.External[0].Identity = "new external input"
	}
	if in.Receiver.Task != "" {
		input := proto.CloneOf(inputs[0])
		input.Name = "accepted claim authority and witnesses"
		m.External = append(m.External, input)
	}
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	m.Digest = digest
	return proof.ResolvedInputs{InputRequest: proof.InputRequest{Receiver: in.Receiver, Requested: m}, Actual: m}, nil
}
func (f *activationPlacement) Decide(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	if f.interruptReview && j.Request.GetRequest().GetReview() != nil {
		return nil, proof.ErrUnavailable
	}
	if j.Request.GetRequest().GetApplicability() != nil || j.Request.GetRequest().GetReview() != nil {
		result := activationJudgment(j.Request)
		pair := result.GetDecision().GetReview()
		fail := f.failRequirement != "" && pair.GetReceiver().GetRequirement() == f.failRequirement
		if pair != nil && (f.failAssertion || fail) {
			pair.Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			pair.Assertion.Reason = "consumer cannot read producer"
		}
		return result, nil
	}
	sel := j.Request.GetRequest().GetSelection()
	if len(sel.GetObligationIds()) != 1 {
		return nil, proof.ErrUnavailable
	}
	f.mu.Lock()
	f.decisions++
	f.mu.Unlock()
	answer := proto.CloneOf(j.Request)
	answer.Reason = "Measure the changed lint inputs"
	answer.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: j.Request.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{
						{ObligationId: sel.ObligationIds[0], Action: "run", Reason: answer.Reason},
					},
				},
			},
		},
	}
	return answer, nil
}

func (f *activationPlacement) Launch(
	ctx context.Context,
	_ proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	f.mu.Lock()
	f.launches++
	f.fence = w.Fence
	f.mu.Unlock()
	c := w.Source.Inputs.Receiver
	row := store.Capture{
		ID:         "controlled-capture" + f.suffix(w),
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
	if err := f.st.BindProofPlacement(ctx, w.Fence, nil, []byte("placement"), row, run); err != nil {
		return nil, err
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

func activationJudgment(request *proof.Record) *proof.Record {
	req := request.GetRequest()
	answer := proto.CloneOf(request)
	answer.Id += "/decision"
	answer.State = v1.ProofRecord_OUTCOME_SUCCEEDED
	answer.Reason = "The controlled report covers the selected lint member"
	decision := &v1.ProofRecord_Decision{RequestRecordId: request.Id}
	answer.Payload = &v1.ProofRecord_Decision_{Decision: decision}
	if app := req.GetApplicability(); app != nil {
		decision.Operation = &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver:      req.Receiver,
				ObservationId: app.ObservationId,
				Applicable:    answer.State,
				Coverage:      proto.CloneOf(app.Required),
			},
		}
	} else {
		review := req.GetReview()
		execution := &v1.ProofRecord_Verdict{
			Outcome:        answer.State,
			Reason:         "Completed with zero exit",
			ObservationIds: review.ObservationIds,
			ExpectationIds: review.ExpectationIds,
			Members:        []string{req.Receiver.Obligation},
		}
		assertion := proto.CloneOf(execution)
		assertion.Reason = "Report records no lint findings"
		decision.Operation = &v1.ProofRecord_Decision_Review{
			Review: &v1.ProofRecord_Verdicts{Receiver: req.Receiver, Execution: execution, Assertion: assertion},
		}
	}
	return answer
}

// Clean has nothing to remove: Observe keeps only the report in the store, with no holder or checkout.
func (f *activationPlacement) Clean(context.Context, proof.RunAuthority, proof.RunWork) error {
	return nil
}

func (f *activationPlacement) Observe(
	ctx context.Context,
	_ proof.RunAuthority,
	work proof.RunWork,
	retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	if !f.finish {
		return nil, proof.ErrUnavailable
	}
	path, err := store.Path(f.getenv)
	if err != nil {
		return nil, fmt.Errorf("test state: %w", err)
	}
	report := []byte("no lint findings")
	size := int64(len(report))
	digest := fmt.Sprintf("%x", sha256.Sum256(report))
	blobs := filepath.Join(filepath.Dir(path), "evidence", "blobs")
	if err = os.MkdirAll(blobs, 0700); err != nil {
		return nil, fmt.Errorf("test blobs: %w", err)
	}
	if err = os.WriteFile(filepath.Join(blobs, digest+".log"), report, 0600); err != nil {
		return nil, fmt.Errorf("test report: %w", err)
	}
	end := store.EvidenceCapture{LogHash: digest, LogBytes: size, At: routingNow()}
	attempt := work.Attempt
	if err = f.st.KeepProofCapture(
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
	member := work.Source.Inputs.Receiver.Obligation
	observation := &v1.ProofRecord_Observation{
		AttemptId:  attempt.AttemptId,
		ManifestId: attempt.ManifestId,
		Integrity:  passed,
		ExitCode:   new(int32),
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "reported",
			Basis:   attempt.AttemptId,
			Members: []string{member},
		},
		Members: []*v1.ProofRecord_Member{
			{
				Name:    member,
				Witness: member,
				State:   passed,
				Reason:  "no lint findings",
				Outputs: []*v1.ProofRecord_Output{out},
			},
		},
		Outputs: []*v1.ProofRecord_Output{out},
	}
	data, err := proto.Marshal(observation)
	if err != nil {
		return nil, fmt.Errorf("encode report: %w", err)
	}
	observation.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	record := &proof.Record{
		Version:   proof.Version,
		Id:        "controlled-observation" + f.suffix(work),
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

func activationRecovery(
	t *testing.T,
	p *productionStages,
	a proof.RunAuthority,
	plan interpret.ReleasePlan,
	b proof.StageBinding,
	pin *proof.Pin,
) {
	t.Helper()
	ctx := t.Context()
	completeProductionProof(t, p, a, plan, b, pin)
	if err := p.InvalidateStage(ctx, a, a.Access.Stage.Activation, "candidate replaced"); err != nil {
		t.Fatal(err)
	}
	remaining, err := p.st.StageRunAuthorities(ctx)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("retired memberships %v: %v", remaining, err)
	}
	if _, err = p.InspectDelivery(ctx, a, a.Access.Stage.Activation); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("retired stage inspection: %v", err)
	}
}

func completeProductionProof(
	t *testing.T,
	p *productionStages,
	a proof.RunAuthority,
	plan interpret.ReleasePlan,
	b proof.StageBinding,
	pin *proof.Pin,
) {
	t.Helper()
	ctx := t.Context()
	placement := &activationPlacement{productionStages: p}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	// The stub launched this work, so the production coordinator that detaches it must clean with the same stub.
	p.host.proofRuns.Services.Executor = placement
	driver := enginehost.ProofStageDriver{StageService: placement, Runs: runs}
	err := driver.RunBinding(ctx, a, plan.Spec, b, *pin, "", []string{"whole-lint"}, nil)
	if !errors.Is(err, proof.ErrUnavailable) || placement.decisions != 0 || placement.launches != 1 {
		t.Fatalf("controlled placement %d decisions %d launches: %v", placement.decisions, placement.launches, err)
	}
	authorities, err := p.st.StageRunAuthorities(ctx)
	if err != nil || len(authorities) != 1 || authorities[0].Access.Stage != a.Access.Stage {
		t.Fatalf("recover authority %v: %v", authorities, err)
	}
	work, err := runs.Services.Ownership.Recoverable(ctx, a)
	if err != nil || len(work) != 1 || work[0].Attempt == nil || work[0].Attempt.WardenRequest != "" {
		t.Fatalf("physical work %v: %v", work, err)
	}
	shared := work[0].Source
	shared.RequestID += "/second"
	shared.Inputs.Receiver = proto.CloneOf(shared.Inputs.Receiver)
	shared.Inputs.Receiver.ConsumerId += "/second"
	shared.Execution = proto.CloneOf(shared.Execution)
	shared.Execution.Consumers = []*v1.ProofRecord_Consumer{shared.Inputs.Receiver}
	joined, err := runs.Offer(ctx, a, []proof.MemberSet{shared})
	if err != nil || len(joined) != 1 || joined[0].Fence != work[0].Fence || len(joined[0].Owners) != 2 ||
		placement.launches != 1 {
		t.Fatalf("shared attempt launches %d: %v, %v", placement.launches, joined, err)
	}
	stale := placement.fence
	stale.Generation++
	if err = p.st.KeepProofCapture(
		ctx,
		stale,
		[]byte("placement"),
		work[0].Attempt.Capture,
		work[0].WardenRequest,
		store.EvidenceCapture{},
	); !errors.Is(
		err,
		proof.ErrStale,
	) {
		t.Fatalf("stale placement: %v", err)
	}
	if err = runs.Resume(ctx, a); !errors.Is(err, proof.ErrUnavailable) || placement.launches != 1 {
		t.Fatalf("relaunches %d: %v", placement.launches, err)
	}

	if err = runs.Detach(ctx, a, work[0].Fence, shared.Inputs.Receiver); err != nil {
		t.Fatal(err)
	}
	placement.finish = true
	if err = runs.Resume(ctx, a); err != nil {
		t.Fatal(err)
	}
	completed, err := p.InspectDelivery(ctx, a, a.Access.Stage.Activation)
	if err != nil || len(completed) != 1 || !completed[0].Resolved() ||
		completed[0].Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		placement.launches != 1 {
		t.Fatalf("completed release verdict %v after %d starts: %v", completed, placement.launches, err)
	}
}

func planActivationTask(t *testing.T, service *productionStages, id string) {
	t.Helper()
	ctx := t.Context()
	turn, err := service.st.ClaimTurn(ctx, id, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	planned := buildWiringPlan()
	planned.Tasks[0].Requirements = nil
	planned.Tasks[0].Contributes = []string{"R1"}
	if err = service.st.CompleteTurn(ctx, id, turn.Seq, planned, routingNow()); err != nil {
		t.Fatal(err)
	}
}
func activationTask(t *testing.T, service *productionStages, id, base string) {
	t.Helper()
	planActivationTask(t, service, id)
	ctx := t.Context()
	epic, err := service.st.Epic(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	task := epic.Tasks[0]
	req := enginehost.TaskProofRequest{
		Change:     id,
		Task:       "T1",
		Stage:      enginehost.TaskBaseline,
		Version:    task.Version,
		Generation: task.Generation,
		Try:        1,
		Slot:       new(uint32),
		Base:       base,
		Candidate:  base,
		Item:       task.Evidence,
	}
	plan, err := service.ResolveTaskProof(ctx, req)
	if err != nil || plan.Unbound || !slices.Equal(plan.Links, []string{"R1"}) ||
		!slices.Equal(plan.Obligations, []string{"accepted-claim"}) {
		t.Fatalf("contributed baseline %+v: %v", plan, err)
	}
	req.Stage, req.Gate = enginehost.TaskGate, "check"
	gate, err := service.ResolveTaskProof(ctx, req)
	if err != nil || gate.Unbound || len(gate.Links) != 0 || !slices.Contains(gate.Obligations, "whole-lint") {
		t.Fatalf("writer gate %+v: %v", gate, err)
	}
	req.Generation++
	if _, err = service.ResolveTaskProof(ctx, req); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("stale writer: %v", err)
	}
}

func selectProductionHead(
	t *testing.T,
	p *productionStages,
	row store.ChangeRow,
	tip, origin, head string,
) interpret.ReleaseRequest {
	t.Helper()
	ctx := t.Context()
	if err := p.st.PrepareNode(ctx, row.ID, "publish", 1, head, ""); err != nil {
		t.Fatal(err)
	}
	run := store.ReleaseRun{
		Attempt:  1,
		Start:    tip,
		Head:     head,
		Passed:   true,
		At:       routingNow(),
		Evidence: origin + " refs/heads/main",
	}
	if err := p.st.RecordCandidate(ctx, row.ID, run); err != nil {
		t.Fatal(err)
	}
	return productionRequest(t, p, row)
}

func productionRequest(t *testing.T, p *productionStages, row store.ChangeRow) interpret.ReleaseRequest {
	t.Helper()
	flow, err := p.st.EpicFlow(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := flow.ReleaseSelection("publish", 1, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	return interpret.ReleaseRequest{
		Change: row.ID, Repository: row.Repository, Host: row.Host, Node: "publish", Attempt: 1, NodeMark: 2,
		AgreementBase: row.Base, ExecutionBase: row.StoredBase, Candidate: selection.Head, Tip: selection.Tip,
		Origin: selection.Origin, Branch: selection.Target, PolicyDigest: row.ProofStages.SHA256,
		Generation: store.ReleaseGeneration(flow.Releases, 1), SelectionDigest: selection.Digest,
	}
}

func TestProductionReleaseAuthority(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"installed", "merged", "edited", "stale", "re-prepared"} {
		t.Run(name, func(t *testing.T) {
			p, pin, stages, policy := productionFixture(t)
			p.host.stopFlow()
			<-p.host.flowDone
			row := activationChange(t, p, pin, stages)
			tip, origin, head := row.Base, row.Base, row.StoredBase
			if name != "installed" {
				tip, origin, head = productionMerge(t, row.Repository, name == "edited")
				row = releaseIntegratedTip(t, p.st, row.ID, tip)
				recordMergeReturn(t, p.st, row, origin, head)
			}
			req := selectProductionHead(t, p, row, tip, origin, head)
			var binding proof.StageBinding
			for _, b := range policy.Bindings {
				if b.Stage == "release" {
					binding = b
				}
			}
			plan, key := prepareProductionRelease(t, p, req, binding)
			if plan.Spec.Provisional != (name != "installed") || plan.Spec.Candidate != head {
				t.Fatalf("wrong candidate %s provisional %v", plan.Spec.Candidate, plan.Spec.Provisional)
			}
			switch name {
			case "stale":
				staleProductionRelease(t, p, req, plan, key, binding)
			case "re-prepared":
				reprepareProductionRelease(t, p, row, req, plan, key, binding)
			default:
				plan.Authority.Access.Stage = key
				activationRecovery(t, p, plan.Authority, plan, binding, pin)
			}
		})
	}
}

// Move the integrated tip through the same batch and release transitions that
// authorize a merge when the target moves.
func releaseIntegratedTip(t *testing.T, st *store.Store, id, tip string) store.ChangeRow {
	t.Helper()
	ctx := t.Context()
	if err := st.PrepareNode(ctx, id, "compose", 1, tip, ""); err != nil {
		t.Fatal(err)
	}
	end := store.BatchEnd{Path: "compose", Attempt: 1, Outcome: "passed"}
	if err := st.EndBatch(ctx, id, end, nil, routingNow()); err != nil {
		t.Fatal(err)
	}
	if err := st.EndEpic(ctx, id, store.PhaseClean, "", nil, routingNow()); err != nil {
		t.Fatal(err)
	}
	if err := st.StartRelease(ctx, id, routingNow()); err != nil {
		t.Fatal(err)
	}
	row, err := st.Epic(ctx, id)
	if err != nil || row.StoredBase != tip || row.Phase != store.PhaseReleasing {
		t.Fatalf("release tip %q in %q: %v", row.StoredBase, row.Phase, err)
	}
	return row
}

// Even an empty selection of Done gates requires a completed
// integrator step for this exact generation and commit.
func recordMergeReturn(t *testing.T, st *store.Store, row store.ChangeRow, origin, head string) {
	t.Helper()
	ctx := t.Context()
	prepared, err := json.Marshal(kinds.ReleaseResult{
		Behind: true, Tip: row.StoredBase, Origin: origin, Branch: "refs/heads/main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.RecordNodeResult(ctx, row.ID, "publish", 1, string(prepared)); err != nil {
		t.Fatal(err)
	}
	flow, err := st.ReleaseAuthority(ctx, row.ID, "publish", false)
	if err != nil {
		t.Fatal(err)
	}
	id := kinds.IntegratorStepID(flow.Run, flow.Releases)
	choices := make([]string, 0, len(row.DoneGates))
	for _, gate := range row.DoneGates {
		choices = append(choices, fmt.Sprintf(`{"gate":%q,"run":true,"reason":"required"}`, gate))
	}
	result := releaseMergeAnswer(strings.Join(choices, ","))
	if err = st.ApplyEngine(ctx, []store.EngineOp{
		store.StepAdd{ID: id, Epic: row.ID, Task: "publish", Revision: row.StoredBase,
			Schema: interpret.OrdinaryIntegratorSchema, DoneValue: "done"},
		store.StepLoop{ID: id, Round: 1},
		store.StepReturn{ID: id, Result: result, Checks: []store.StepCheck{
			{Name: "head", Round: 1, OK: true, Revision: head},
		}},
		store.StepEnd{ID: id, End: "done", Status: "done"},
	}, routingNow()); err != nil {
		t.Fatal(err)
	}
	gen := store.ReleaseGeneration(flow.Releases, flow.Run.Attempt)
	if err = st.RecordIntegratorRound(ctx, row.ID, store.ReleaseRun{
		Part: store.ReleasePartIntegrator, Position: store.ReleaseIntegratorPosition(gen), Attempt: 1,
		Step: "release integrator", Start: row.StoredBase, Head: head, End: "done", Passed: true,
		Commits: []string{head}, At: routingNow(),
	}, false, nil); err != nil {
		t.Fatal(err)
	}
}

func productionMerge(t *testing.T, repo string, edited bool) (string, string, string) {
	t.Helper()
	git := func(args ...string) string { return buildWiringGit(t, repo, args...) }
	git("checkout", "-qb", "change")
	writeRoutingFile(t, filepath.Join(repo, "change"), "change")
	git("add", "change")
	git("commit", "-qm", "tip")
	tip := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	writeRoutingFile(t, filepath.Join(repo, "target"), "target")
	git("add", "target")
	git("commit", "-qm", "target")
	origin := git("rev-parse", "HEAD")
	git("checkout", "-q", "change")
	git("merge", "--no-commit", "main")
	if edited {
		writeRoutingFile(t, filepath.Join(repo, "change"), "integrator edit")
		git("add", "change")
	}
	git("commit", "-qm", "integrate")
	return tip, origin, git("rev-parse", "HEAD")
}

func prepareProductionRelease(
	t *testing.T,
	p *productionStages,
	req interpret.ReleaseRequest,
	b proof.StageBinding,
) (interpret.ReleasePlan, proof.StageKey) {
	t.Helper()
	plan, err := p.ResolveRelease(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	key, err := p.PrepareStage(t.Context(), plan.Authority, plan.Spec, b)
	if err != nil {
		t.Fatal(err)
	}
	return plan, key
}

func staleProductionRelease(
	t *testing.T,
	p *productionStages,
	req interpret.ReleaseRequest,
	plan interpret.ReleasePlan,
	key proof.StageKey,
	binding proof.StageBinding,
) {
	t.Helper()
	ctx := t.Context()
	for _, mutate := range []func(*interpret.ReleaseRequest){
		func(r *interpret.ReleaseRequest) { r.Candidate = r.Tip },
		func(r *interpret.ReleaseRequest) { r.Origin = r.Tip },
		func(r *interpret.ReleaseRequest) { r.Tip = r.Origin },
		func(r *interpret.ReleaseRequest) { r.AgreementBase = r.Tip },
		func(r *interpret.ReleaseRequest) { r.ExecutionBase = r.Origin },
		func(r *interpret.ReleaseRequest) { r.PolicyDigest = "changed" },
		func(r *interpret.ReleaseRequest) { r.SelectionDigest = "changed" },
		func(r *interpret.ReleaseRequest) { r.Attempt++ },
		func(r *interpret.ReleaseRequest) { r.Generation++ },
		func(r *interpret.ReleaseRequest) { r.NodeMark++ },
		func(r *interpret.ReleaseRequest) { r.Round++ },
		func(r *interpret.ReleaseRequest) { r.Branch = "refs/heads/other" },
	} {
		changed := req
		mutate(&changed)
		if _, err := p.ResolveRelease(ctx, changed); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("accepted changed selection %+v: %v", changed, err)
		}
	}
	substitute := plan.Spec
	substitute.InputDigest = "changed"
	if _, err := p.PrepareStage(ctx, plan.Authority, substitute, binding); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("registered substituted inputs: %v", err)
	}
	if err := p.InvalidateStage(ctx, plan.Authority, key.Activation, "withdrawn"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PrepareStage(ctx, plan.Authority, plan.Spec, binding); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("revived invalidated authority: %v", err)
	}
}

func reprepareProductionRelease(
	t *testing.T,
	p *productionStages,
	row store.ChangeRow,
	req interpret.ReleaseRequest,
	plan interpret.ReleasePlan,
	key proof.StageKey,
	binding proof.StageBinding,
) {
	t.Helper()
	ctx := t.Context()
	auth := plan.Authority
	auth.Access.Stage = key
	completeProductionProof(t, p, auth, plan, binding, row.ProofPin)
	if err := p.st.MarkCandidateStale(
		ctx,
		row.ID,
		req.Node,
		1,
		req.Candidate,
		"target moved",
		routingNow(),
	); err != nil {
		t.Fatal(err)
	}
	recordMergeReturn(t, p.st, row, req.Origin, req.Candidate)
	next := selectProductionHead(t, p, row, req.Tip, req.Origin, req.Candidate)
	fresh, replacement := prepareProductionRelease(t, p, next, binding)
	if rows, err := p.InspectDelivery(ctx, fresh.Authority, replacement.Activation); err != nil || len(rows) != 0 {
		t.Fatalf("replacement inherited progress %v: %v", rows, err)
	}
	if next.Generation != 1 || replacement == key {
		t.Fatal("reused original selection")
	}
	step := store.ReleaseRun{
		Part:     store.ReleasePartStep,
		Attempt:  1,
		Position: 1,
		Passed:   true,
		Start:    req.Candidate,
		Head:     req.Candidate,
		At:       routingNow(),
	}
	if err := p.st.RecordRelease(ctx, row.ID, step); err != nil {
		t.Fatal(err)
	}
	later := productionRequest(t, p, row)
	current, laterKey := prepareProductionRelease(t, p, later, binding)
	if laterKey == replacement {
		t.Fatal("step revived earlier credit")
	}
	if rows, err := p.InspectDelivery(ctx, current.Authority, laterKey.Activation); err != nil || len(rows) != 0 {
		t.Fatalf("later step progress %v: %v", rows, err)
	}
	buildWiringGit(t, row.Repository, "commit", "-q", "--allow-empty", "-m", "release step")
	step.Head = buildWiringGit(t, row.Repository, "rev-parse", "HEAD")
	step.Commits = []string{step.Head}
	step.Position++
	if err := p.st.RecordRelease(ctx, row.ID, step); err != nil {
		t.Fatal(err)
	}
	advanced := productionRequest(t, p, row)
	if advanced.Candidate != step.Head {
		t.Fatalf("ignored step head %s", step.Head)
	}
	// The merge receipt still belongs to the original merge. Neither
	// substituting that head at the new cursor nor carrying its verdicts
	// onto the writing step's head is valid.
	substitute := advanced
	substitute.Candidate = later.Candidate
	if _, err := p.ResolveRelease(ctx, substitute); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("accepted the earlier merge head at the writing step's cursor: %v", err)
	}
	written, writtenKey := prepareProductionRelease(t, p, advanced, binding)
	if written.Spec.Candidate != step.Head || writtenKey == laterKey {
		t.Fatalf("writing step did not get a new activation at %s", step.Head)
	}
	if rows, err := p.InspectDelivery(ctx, written.Authority, writtenKey.Activation); err != nil || len(rows) != 0 {
		t.Fatalf("writing step inherited merge progress %v: %v", rows, err)
	}
	written.Authority.Access.Stage = writtenKey
	if sources, err := p.st.ReleaseSources(ctx, written.Authority, writtenKey); err != nil || len(sources) != 0 {
		t.Fatalf("writing step inherited earlier release evidence %v: %v", sources, err)
	}
	// An observed change of HEAD alone is not an attested writing step.
	step.Position++
	step.Start = step.Head
	buildWiringGit(t, row.Repository, "commit", "-q", "--allow-empty", "-m", "unreported release step")
	step.Head = buildWiringGit(t, row.Repository, "rev-parse", "HEAD")
	step.Commits = nil
	if err := p.st.RecordRelease(ctx, row.ID, step); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ResolveRelease(ctx, productionRequest(t, p, row)); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("release step inherited the merge evidence of a different commit: %v", err)
	}
	for _, old := range []proof.StageKey{key, replacement, laterKey} {
		if _, err := p.InspectDelivery(ctx, plan.Authority, old.Activation); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("old receiver: %v", err)
		}
	}
}

func TestPinnedProofLimit(t *testing.T) {
	repo, _ := buildWiringRepo(t)
	path := filepath.Join(repo, ".orrery", "project.toml")
	writeRoutingFile(t, path, `[gates.quick]
argv=["./first"]
limit=120
[gates.long]
argv=["./second"]
limit=1800
`)
	buildWiringGit(t, repo, "add", ".orrery")
	buildWiringGit(t, repo, "commit", "-qm", "gates")
	epic := store.ChangeRow{
		Repository: repo,
		Base:       buildWiringGit(t, repo, "rev-parse", "HEAD"),
		DoneGates:  []string{"quick", "long"},
	}
	writeRoutingFile(t, path, "broken")
	p := productionStages{hosts: hostexec.LocalHosts()}
	check := func(gate string, want int64) {
		t.Helper()
		limit, err := p.proofLimit(t.Context(), epic, gate)
		if err != nil || limit != want {
			t.Fatalf("gate %q limit=%d want %d: %v", gate, limit, want, err)
		}
	}
	check("", 1800)
	check("quick", 120)
	epic.Gates = []store.EpicGate{{Name: "quick", Argv: []string{"./local"}, Limit: 90}}
	check("quick", 90)
	check("", 1800)
}

func TestRecoveryRole(t *testing.T) {
	p, _, _, _ := productionFixture(t)
	if name, err := p.recoveryRole(); err != nil || name != "verifier" {
		t.Fatal(name, err)
	}
	writeRoutingFile(
		t,
		filepath.Join(p.getenv("XDG_CONFIG_HOME"), "orrery", "role-definitions.toml"),
		roleDefinitionsText("verifier", "recovery"),
	)
	if name, err := p.recoveryRole(); err != nil || name != "recovery" {
		t.Fatal(name, err)
	}
}

func TestUpgradeWriterGateResolution(t *testing.T) {
	ctx := t.Context()
	p, pin, stages, _ := productionFixture(t)
	initial := activationChange(t, p, pin, nil)
	row, err := p.st.Epic(ctx, initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	task := row.Tasks[0]
	req := enginehost.TaskProofRequest{
		Change:     row.ID,
		Task:       "T1",
		Stage:      enginehost.TaskGate,
		Gate:       "check_changed",
		Base:       row.Base,
		Version:    task.Version,
		Generation: task.Generation,
		Try:        1,
		Slot:       new(uint32),
	}
	before, err := p.ResolveTaskProof(ctx, req)
	if err != nil || !before.Unbound {
		t.Fatal("original gate", before, err)
	}
	row.ProofPin, row.ProofStages = pin, stages
	if err = p.st.UpgradeWriterProof(
		ctx,
		row,
		"checked main",
		store.Maker{By: store.MakerOwner},
		row.Created,
	); err != nil {
		t.Fatal(err)
	}
	gate, err := p.ResolveTaskProof(ctx, req)
	if err != nil || gate.Unbound || len(gate.Obligations) == 0 || gate.Spec.PolicyDigest != stages.SHA256 {
		t.Fatal("writer proof unavailable", gate, err)
	}
	older := req
	older.Base = buildWiringGit(t, pin.Repository, "rev-parse", pin.Base+"^")
	legacy, legacyErr := p.ResolveTaskProof(ctx, older)
	if legacyErr != nil || !legacy.Unbound {
		t.Fatalf("pre-upgrade task switched policy: %v", legacyErr)
	}
	req.Stage = enginehost.TaskBaseline
	req.Gate = ""
	baseline, err := p.ResolveTaskProof(ctx, req)
	if err != nil || !baseline.Unbound {
		t.Fatal("changed existing evidence", baseline, err)
	}
}

// Keep the real reviewed declaration and bind one writer obligation for the
// scripted verifier. The earlier baseline was refused before send_back.
func TestProductionWriterGateReadoption(t *testing.T) {
	t.Parallel()
	testWriterProofReturn(t, false)
}

func TestProductionEarlyWriterGate(t *testing.T) {
	t.Parallel()
	testWriterProofReturn(t, true)
}

func testWriterProofReturn(t *testing.T, early bool) {
	t.Helper()
	b := missingBaseline(t, baselineSetup{moveBase: true, writerPolicy: `version = 1
[[bindings]]
stage = "task-baseline"
scope = {required=true, phases=["red"]}
[[bindings]]
stage = "task-gate"
gate = "check"
scope = {required=true, phases=["claim"]}
[[bindings]]
stage = "release"
scope = {required=true, phases=["check", "coverage", "check-changed", "shared-input", "green"]}
`})
	ctx := t.Context()
	gate := *b.build.gate
	plan, err := b.ResolveTaskProof(ctx, gate)
	if err != nil || plan.Unbound || len(plan.Obligations) != 1 {
		t.Fatalf("writer binding: %+v, %v", plan, err)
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
	if early {
		loop.Stage = store.StepStageTurn
	}
	if err = b.st.ApplyEngine(ctx, []store.EngineOp{step, loop}, routingNow()); err != nil {
		t.Fatal(err)
	}
	gate.Candidate, gate.Round = head, 1
	if early {
		verifyEarlyReturn(t, b, gate, step)
		return
	}
	beforeRestart, interrupt := context.WithCancel(ctx)
	defer interrupt()
	// A lone mandatory gate needs no selection turn. Interrupt discovery
	// after registration, before the first launch. Both attempts must
	// still be able to inspect the baseline recorded at the moved base.
	inventories := 0
	b.driver.Inventory = func() proof.StageDiscovery {
		inventories++
		if historyErr := writerSelectionHistory(ctx, b, plan.Authority.Access); historyErr != nil {
			t.Error(historyErr)
		}
		if inventories == 1 {
			interrupt()
		}
		return b.activationPlacement
	}
	// Enter through the live writer's actual binding. Registration survives
	// interruption and must be usable by the restored loop.
	plan, err = b.build.stages.TaskPlan(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.build.stages.RequireTaskProof(
		beforeRestart,
		gate,
		plan,
	); !errors.Is(err, context.Canceled) ||
		b.launches != 1 {
		t.Fatalf("expected interrupted gate before launch, got %v, launches %d", err, b.launches)
	}
	stale := gate
	stale.Generation++
	if _, err = b.build.stages.RequireTaskProof(ctx, stale, plan); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("registered stale gate: %v", err)
	}
	t.Run("restored writer", func(t *testing.T) {
		row := readoptWriter(t, b.host.steps, gate.Step, head)
		if !enginehost.TaskGateProved(row, head) || enginehost.TaskGateProved(row, gate.Base) || b.launches != 2 ||
			inventories != 2 || b.decisions != 0 {
			t.Fatalf("restored gate, inventories %d, selections %d, launches %d, checks %+v reason %s",
				inventories, b.decisions, b.launches, row.Checks, row.Reason)
		}
	})
}

func writerSelectionHistory(ctx context.Context, b *baselineFixture, access proof.Access) error {
	role, err := proof.BuildContext(ctx, b.st, access, "proof judge",
		&v1.ProofsGetRequest{Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: b.change}})
	if err != nil {
		return fmt.Errorf("judge context: %w", err)
	}
	page, err := role.Page(ctx, "history", "", "")
	if err != nil {
		return fmt.Errorf("selection history: %w", err)
	}
	entries := page.GetContext().GetEntries()
	if len(entries) != 1 || entries[0].GetHistory().GetObservationId() == "" ||
		entries[0].Availability != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		!strings.Contains(entries[0].Reason, b.build.gate.Base) {
		return fmt.Errorf("expected recorded baseline at the moved base, got %v", entries)
	}
	return nil
}

type writerAdopter struct {
	id       string
	observer enginehost.StepObserver
}

func (a *writerAdopter) ExpectStep(id string, observer enginehost.StepObserver) {
	if id == a.id {
		a.observer = observer
	}
}

func (a *writerAdopter) StepLive(id string) bool { return a.id == id }

func readoptWriter(t *testing.T, steps *enginehost.Steps, id, head string) store.StepRow {
	t.Helper()
	ctx := t.Context()
	a := &writerAdopter{id: id}
	if err := steps.Readopt(ctx, a); err != nil || a.observer == nil {
		t.Fatalf("readopt writer: %v", err)
	}
	sub, err := steps.Subscribe(ctx, []string{id})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err = steps.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	a.observer.Return(
		session.TurnEnded{StructuredOutput: json.RawMessage(fmt.Sprintf(`{"status":"done","commit":%q}`, head))},
	)
	select {
	case <-sub.Ready():
		return sub.Take()[0]
	case <-time.After(15 * time.Second):
		row, statusErr := steps.Status(ctx, id)
		t.Fatalf("writer did not finish: %+v, %v", row.Checks, statusErr)
		return store.StepRow{}
	}
}

func TestProofInventoryOwner(t *testing.T) {
	var reads int
	load := func(_ context.Context, id string) (store.ChangeRow, error) {
		reads++
		return store.ChangeRow{ID: id}, nil
	}
	for round := 1; round <= 2; round++ {
		read := inventoryOwner(load)
		for range 64 {
			if row, err := read(t.Context(), "current"); err != nil || row.ID != "current" {
				t.Fatal(row, err)
			}
		}
		if reads != round {
			t.Fatalf("inventory %d: %d reads of change", round, reads)
		}
		if _, err := read(t.Context(), "foreign"); !errors.Is(err, proof.ErrStale) {
			t.Fatal("mixed inventory", err)
		}
	}
}

func verifyEarlyReturn(t *testing.T, b *baselineFixture, gate enginehost.TaskProofRequest, step store.StepAdd) {
	t.Helper()
	ctx := t.Context()
	head, repo := gate.Candidate, step.Workspace
	current, resolveErr := b.ResolveTaskProof(ctx, gate)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	key, keyErr := gate.WriterGateKey(current)
	if keyErr != nil {
		t.Fatal(keyErr)
	}
	sub := store.CommandRun{
		Caller:     step.ID,
		Host:       step.Host,
		Dir:        step.Worktree,
		Repository: repo,
		Argv: []string{
			"orrery",
			"task-check",
			step.Epic,
			step.GateName,
			head,
		},
		Run:     []string{"", key.Key()},
		Limit:   time.Minute,
		Created: routingNow(),
		State:   store.CommandQueued,
	}
	id, addErr := b.st.AddCommandRun(ctx, sub)
	if addErr != nil {
		t.Fatal(addErr)
	}
	earlyKey, gateErr := b.build.stages.RequireTaskProof(ctx, gate, current)
	if endErr := b.st.RecordCommandEnd(
		ctx,
		id,
		store.CommandEnd{State: "exited", Ended: routingNow()},
	); endErr != nil {
		t.Fatal(endErr)
	}
	if gateErr != nil || earlyKey == "" || b.launches != 2 || current.Exclusive {
		t.Fatal("early gate", gateErr)
	}
	before := b.launches
	row := readoptWriter(t, b.host.steps, gate.Step, head)
	if !enginehost.TaskGateProved(row, head) || b.launches != before ||
		!strings.Contains(row.Checks[len(row.Checks)-1].Detail, earlyKey) {
		t.Fatalf(
			"return failed to reuse %s: before %d after %d, checks %+v",
			earlyKey,
			before,
			b.launches,
			row.Checks,
		)
	}
}
