package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/planner"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// NewProofStages belongs to the private daemon host. No RPC or pin installs it.
func (*sessionHost) NewProofStages(service proof.StageService) enginehost.ProofStages {
	return enginehost.NewProofStages(service)
}

type productionStages struct {
	writerMu     sync.Mutex
	writerChecks map[string]*writerCheck
	proof.StageCompletion
	proof.DeliveryInspection
	proof.StageDecisions
	proof.StageScheduling
	driver    enginehost.ProofStageDriver
	discovery *enginehost.RecipeDiscovery
	st        *store.Store
	host      *sessionHost
	hosts     hostexec.Hosts
	getenv    func(string) string
	// assessments addresses fulfillment assessments to the Design's working Director.
	assessments *fulfillmentDesk
}

// Reconciliation can restart a writer before captures and the warden are
// installed. Only that writer's checks wait for the complete proof service.
func (h *sessionHost) writerStages(ctx context.Context) (enginehost.ProofStages, error) {
	select {
	case <-ctx.Done():
		return enginehost.ProofStages{}, fmt.Errorf("restore writer proof service: %w", ctx.Err())
	case <-h.proofReady:
		return enginehost.NewProofStages(h.proofStages), nil
	}
}

func (h *sessionHost) installProofStages(st *store.Store, hosts hostexec.Hosts, getenv func(string) string) {
	service := &productionStages{
		st:                 st,
		host:               h,
		hosts:              hosts,
		getenv:             getenv,
		StageCompletion:    st,
		DeliveryInspection: st,
		assessments:        newFulfillmentDesk(st, h.fleetNow),
		discovery:          new(enginehost.RecipeDiscovery),
	}
	service.assessments.logger = h.logger
	h.proofStages = service
	h.proofRuns = enginehost.NewProofCoordinator(st, h.captures, service.check, service, &stageVerifier{service})
	h.proofRuns.WakeChecks = h.flowWake.Wake
	h.installReleaseReview(service, st)
	driver := enginehost.ProofStageDriver{StageService: service, Runs: h.proofRuns}
	driver.Inventory = func() proof.StageDiscovery {
		return service.newInventory(service.hosts)
	}
	service.driver = driver
	service.StageDecisions, service.StageScheduling = driver, driver
}

func (p *productionStages) newInventory(hosts hostexec.Hosts) *enginehost.RecipeInventory {
	read := inventoryOwner(p.st.Epic)
	return &enginehost.RecipeInventory{
		Prepare: func(ctx context.Context, auth proof.RunAuthority, key proof.StageKey, in proof.InputRequest) (enginehost.ProjectRecipes, error) {
			return p.loadProject(ctx, auth, key, in, read, hosts)
		},
	}
}

func (p *productionStages) CheckStagePolicy(_ context.Context, policy proof.StagePolicy) error {
	if p.st == nil || p.host.steps == nil || p.host.proofRuns == nil || p.host.warden == nil ||
		!p.host.captures.SupportsProofRuns(p.host.pools) ||
		p.hosts == nil ||
		len(policy.Bindings) == 0 {
		return proof.ErrUnavailable
	}
	if _, err := roles.Get(p.getenv, "verifier"); err != nil {
		return fmt.Errorf("proof verifier: %w", err)
	}
	return nil
}

func (p *productionStages) agreement(
	ctx context.Context,
	epic store.ChangeRow,
) (proof.ActivationSpec, proof.RunAuthority, *v1.DeliveryRecord, error) {
	var spec proof.ActivationSpec
	var auth proof.RunAuthority
	delivery, err := p.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: epic.ID})
	if err != nil {
		return spec, auth, nil, fmt.Errorf("proof agreement: %w", err)
	}
	actor, err := p.st.DesignConversation(ctx, delivery.Design)
	if err != nil {
		return spec, auth, nil, fmt.Errorf("proof actor: %w", err)
	}
	spec, auth, err = p.deliveryAgreement(epic, delivery, actor)
	return spec, auth, delivery, err
}

func (p *productionStages) deliveryAgreement(
	epic store.ChangeRow, delivery *v1.DeliveryRecord, actor string,
) (proof.ActivationSpec, proof.RunAuthority, error) {
	var spec proof.ActivationSpec
	var auth proof.RunAuthority
	pin := epic.ProofPin
	if pin == nil || epic.ProofStages == nil || actor == "" {
		return spec, auth, proof.ErrUnavailable
	}
	revision := func(v, plan int64) proof.AgreementRevision {
		return proof.AgreementRevision{Contract: delivery.Contract, Version: v, Plan: plan}
	}
	spec = proof.ActivationSpec{
		Actor:             actor,
		Authority:         pin.Authority,
		Host:              epic.Host,
		Repository:        epic.Repository,
		Design:            delivery.Design,
		Change:            epic.ID,
		Snapshot:          delivery.Snapshot,
		Effective:         revision(delivery.Version, delivery.Plan.GetRevision()),
		AgreementBase:     pin.Base,
		ExecutionBase:     epic.StoredBase,
		DeclarationDigest: pin.SHA256,
		PolicyDigest:      epic.ProofStages.SHA256,
	}
	for _, decision := range delivery.Decisions {
		if decision.Action == "begin" {
			spec.Original = revision(decision.Version, decision.Plan)
			break
		}
	}
	if epic.WriterUpgrade != nil {
		spec.AgreementBase = epic.WriterUpgrade.AgreementBase
	}
	for _, member := range delivery.Plan.GetChanges() {
		if member.Id == epic.ID {
			spec.Authorized = revision(member.AuthorizedVersion, member.AuthorizedPlan)
			spec.TargetRef = member.Target
			break
		}
	}
	if spec.Original.Version == 0 || spec.Authorized.Version == 0 {
		return spec, auth, proof.ErrStale
	}
	auth = proof.RunAuthority{Access: enginehost.ProofRunAccess(p.st, actor), Isolation: epic.Repository}
	return spec, auth, nil
}

func taskLinks(epic store.ChangeRow, req enginehost.TaskProofRequest) (*store.ChangeTask, []string, error) {
	for _, task := range epic.Tasks {
		if fmt.Sprintf("T%d", task.Seq) != req.Task {
			continue
		}
		item, err := task.StageEvidence(req.Stage, req.Version, req.Slot)
		if err != nil || task.Generation != req.Generation {
			return nil, nil, proof.ErrStale
		}
		if req.Stage == enginehost.TaskGate {
			return &task, nil, nil
		}
		if !evidence.Current(item, req.Item) {
			return nil, nil, proof.ErrStale
		}
		links := linkedRequirements(task)
		if req.Requirement != "" && !slices.Contains(links, req.Requirement) {
			return nil, nil, proof.ErrForbidden
		}
		return &task, links, nil
	}
	return nil, nil, proof.ErrStale
}

func (p *productionStages) ResolveTaskProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	epic, err := p.st.Epic(ctx, req.Change)
	if err != nil {
		return nil, fmt.Errorf("proof task: %w", err)
	}
	if bindErr := p.bindWriterUpgrade(ctx, &epic, req); bindErr != nil {
		return nil, bindErr
	}
	if epic.ProofStages == nil {
		return &enginehost.TaskProofPlan{Unbound: true}, nil
	}
	policy, err := epic.ProofStages.Policy(epic.ProofPin)
	if err != nil {
		return nil, fmt.Errorf("proof policy: %w", err)
	}
	var plan enginehost.TaskProofPlan
	plan.Binding = taskStageBinding(policy, req)
	if plan.Binding.Stage == "" {
		if unboundTask(policy, req) {
			return &enginehost.TaskProofPlan{Unbound: true}, nil
		}
		return nil, proof.ErrUnavailable
	}
	if checkErr := p.CheckStagePolicy(ctx, policy); checkErr != nil {
		return nil, checkErr
	}
	task, links, err := taskLinks(epic, req)
	plan.Links = links
	if err != nil {
		return nil, err
	}
	if integratedTaskComparison(epic, policy, req, *task) {
		return &enginehost.TaskProofPlan{Unbound: true}, nil
	}
	var delivery *v1.DeliveryRecord
	plan.Spec, plan.Authority, delivery, err = p.agreement(ctx, epic)
	if err != nil {
		return nil, err
	}
	plan.Spec.ResolutionDigest = fmt.Sprintf(
		"%x",
		sha256.Sum256([]byte(req.Base+"\x00"+req.Candidate+"\x00"+req.GateDigest)),
	)
	plan.Obligations = dueObligations(epic, plan.Binding)
	plan.Exclusive = epic.ProofPin.Overrides != nil ||
		!plan.Binding.AllowsCheckObservers(epic.ProofPin.Effective.Obligations)
	if needsIdentification(req, plan.Links) {
		if checkErr := p.identify(ctx, epic, req, &plan, delivery, identificationItems(*task, req)); checkErr != nil {
			return nil, checkErr
		}
		plan.CheckControls = p.taskControls(*task, req, plan.Spec.ClaimBasis)
	}
	return &plan, nil
}

func integratedTaskComparison(
	epic store.ChangeRow, policy proof.StagePolicy, req enginehost.TaskProofRequest, task store.ChangeTask,
) bool {
	return req.Gate == "" && req.Amendment == 0 &&
		(req.Stage == proof.TaskBaseline || req.Stage == proof.TaskCandidate) &&
		integratesClaims(epic, policy) &&
		kinds.PlainAssignment(epic.Requirements, task)
}

// A delta in the closing slot already supplies independent proof for earlier
// controls. Otherwise check the settled siblings, including when a control
// came first. Do not read sibling receipts while another slot is still due.
func (p *productionStages) taskControls(
	task store.ChangeTask, req enginehost.TaskProofRequest, basis proof.Basis,
) func(context.Context) error {
	if basis == proof.Defect || basis == proof.Direct {
		return nil
	}
	if req.Slot == nil || int(*req.Slot) > len(task.AdditionalEvidence) {
		return func(context.Context) error { return proof.ErrStale }
	}
	if slices.ContainsFunc(task.AdditionalEvidence[*req.Slot:], func(item evidence.Item) bool {
		return !item.AfterRelease
	}) {
		return nil
	}
	task.Build.ProofPos = int64(*req.Slot)
	return func(ctx context.Context) error {
		claims, err := p.st.PriorSolutionClaims(ctx, req.Change, task, req.Requirement)
		if err != nil {
			return fmt.Errorf("check prior task proofs: %w: %w", proof.ErrStale, err)
		}
		return checkControls(append(claims, proof.RecipeClaim{
			Task: req.Task, Run: req.Run, Requirement: req.Requirement, Basis: basis,
		}))
	}
}

func checkControls(claims []proof.RecipeClaim) error {
	if c := proof.UncoveredControl(claims); c != nil {
		return fmt.Errorf("%w: %s preservation run %s needs separate evidence of the change for %s",
			enginehost.ErrMissingDelta, c.Task, c.Run, cmp.Or(c.Requirement, "the assignment"))
	}
	return nil
}

func matchesRelease(
	request interpret.ReleaseRequest,
	spec proof.ActivationSpec,
	selection store.ReleaseSelection,
) bool {
	return selection.Head == request.Candidate && selection.Tip == request.Tip && selection.Origin == request.Origin &&
		selection.Target == request.Branch && selection.Digest == request.SelectionDigest &&
		request.Repository == spec.Repository && request.Host == spec.Host && request.PolicyDigest == spec.PolicyDigest &&
		request.AgreementBase == spec.AgreementBase && request.ExecutionBase == spec.ExecutionBase &&
		strings.TrimPrefix(request.Branch, "refs/heads/") == strings.TrimPrefix(spec.TargetRef, "refs/heads/")
}

// MergeAgreement resolves the authorization that will be used for release
// before the checked candidate can be selected.
func (p *productionStages) MergeAgreement(ctx context.Context, epic store.ChangeRow) (proof.ActivationSpec, error) {
	spec, _, _, err := p.agreement(ctx, epic)
	return spec, err
}

func claimSolutions(epic store.ChangeRow) []string {
	var ids []string
	for _, ob := range epic.ProofPin.Effective.Obligations {
		if slices.Contains(ob.Scope.Phases, "claim") && !ob.Scope.AfterRelease {
			ids = append(ids, ob.ID)
		}
	}
	return ids
}

func (p *productionStages) ResolveRelease(
	ctx context.Context,
	request interpret.ReleaseRequest,
) (interpret.ReleasePlan, error) {
	var plan interpret.ReleasePlan
	flow, err := p.st.ReleaseAuthority(ctx, request.Change, request.Node, false)
	if err != nil {
		return plan, fmt.Errorf("proof release: %w", err)
	}
	epic := flow.Epic
	spec, auth, _, err := p.agreement(ctx, epic)
	if err != nil {
		return plan, err
	}
	selection, err := flow.ReleaseSelection(request.Node, request.Attempt, request.Round, request.NodeMark)
	if err != nil {
		return plan, fmt.Errorf("release selection: %w", err)
	}
	if !matchesRelease(request, spec, selection) || !releaseHeadsRecorded(flow.Releases) ||
		store.ReleaseGeneration(flow.Releases, request.Attempt) != request.Generation {
		return plan, proof.ErrStale
	}
	data, err := json.Marshal([]any{
		request.Change, request.Repository, request.Host, request.Node, request.Attempt, request.Round,
		request.Generation, request.NodeMark, request.AgreementBase, request.ExecutionBase, request.Tip,
		request.Origin, request.Branch, request.Candidate, request.PolicyDigest, request.AfterRelease,
	})
	if err != nil {
		return plan, fmt.Errorf("release inputs: %w", err)
	}
	plan.HasEarlierSteps = selection.Next > 1
	plan.ReadOnController = !request.AfterRelease && interpret.ReleaseReadsOnController(epic, selection.Next)
	spec.InputDigest = selection.Digest
	spec.ResolutionDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	spec.Node, spec.Attempt, spec.Round, spec.Generation = request.Node, request.Attempt, request.Round, request.NodeMark
	spec.Candidate = selection.Head
	spec.Provisional = selection.Head != epic.Candidate && selection.Head != epic.StoredBase
	if !request.AfterRelease {
		plan.Solutions = claimSolutions(epic)
	}
	// Only a merge owes merge receipts. The activation still proves the
	// current head, including commits made by earlier release steps.
	if selection.Candidate != epic.StoredBase {
		live, readErr := p.st.EpicFlow(ctx, epic.ID)
		if readErr != nil {
			return plan, fmt.Errorf("release gates: %w", readErr)
		}
		hosts, readErr := p.releaseReadHosts(epic.Host, plan.ReadOnController)
		if readErr != nil {
			return plan, readErr
		}
		if _, gateErr := interpret.MergeGateEvidence(ctx, hosts, live, flow.Run, spec); gateErr != nil {
			return plan, fmt.Errorf("release gate evidence: %w", gateErr)
		}
	}
	plan.Spec, plan.Authority = spec, auth
	return plan, nil
}

func (p *productionStages) model(scope *v1.ProofRecord_Scope, actor string) (enginehost.ProofModel, error) {
	var model enginehost.ProofModel
	if scope == nil || actor == "" || p.host.steps == nil {
		return model, proof.ErrUnavailable
	}
	role, err := roles.Get(p.getenv, "verifier")
	if err != nil {
		return model, fmt.Errorf("proof role: %w", err)
	}
	definition, err := json.Marshal(role.Inline())
	if err != nil {
		return model, fmt.Errorf("proof role definition: %w", err)
	}
	model = enginehost.ProofModel{
		Steps:    p.host.steps,
		Reader:   p.st,
		Access:   enginehost.ProofRunAccess(p.st, actor),
		Reviewer: fmt.Sprintf("%x", sha256.Sum256(definition)),
		Start: enginehost.StepStart{
			Agent:     role.Name,
			ReadOnly:  true,
			Workspace: scope.Repository,
			Revision:  scope.Candidate,
			DoneValue: proofStepDone,
			Epic:      scope.Change,
			Role:      "evidence-judge",
			Purpose:   "Judge the reviewed proof for this candidate.",
			Caller:    store.EpicCaller{Session: actor},
		},
	}
	return model, nil
}

func (p *productionStages) recoveryRole() (string, error) {
	role, err := roles.GetOr(p.getenv, "recovery", "verifier")
	if err != nil {
		return "", fmt.Errorf("proof recovery role: %w", err)
	}
	return role.Name, nil
}

// Only the installed verifier can combine judgments. Other responders may
// embed the stage service for placement while supplying their own Decide.
type stageVerifier struct{ *productionStages }

func (p *stageVerifier) AssessProof(
	ctx context.Context,
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	m, err := p.model(j.Request.GetScope(), j.Request.GetActor())
	if err != nil {
		return nil, nil, err
	}
	defer p.driver.Runs.LogProofTime(j.Request.Scope.Change, "judgment", j.Request.Id, time.Now())
	if j.Stage.Stage == fulfillmentStage {
		decision, verdicts, err := p.assessments.ask(ctx, m, j, expectation)
		if err != nil {
			return nil, nil, fmt.Errorf("assessment by the Director: %w", err)
		}
		return decision, verdicts, nil
	}
	decision, verdicts, err := m.AssessProof(ctx, j, expectation)
	if err != nil {
		return nil, nil, fmt.Errorf("proof assessment: %w", err)
	}
	return decision, verdicts, nil
}

// AssessProofs runs the verifier for one physical attempt's compatible receivers.
func (p *stageVerifier) AssessProofs(
	ctx context.Context,
	claims []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error) {
	if len(claims) == 0 {
		return nil, proof.ErrInvalid
	}
	req := claims[0].Judgment.Request
	m, err := p.model(req.GetScope(), req.GetActor())
	if err != nil {
		return nil, err
	}
	out, err := m.AssessProofs(ctx, claims)
	if err != nil {
		return nil, fmt.Errorf("proof assessments: %w", err)
	}
	return out, nil
}

func (p *productionStages) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	m, err := p.model(j.Request.GetScope(), j.Request.GetActor())
	if err != nil {
		return nil, err
	}
	if j.Request.GetRequest().GetRecovery() != nil {
		m.Start.Agent, err = p.recoveryRole()
		if err != nil {
			return nil, err
		}
		m.Start.Purpose = "Decide how to recover interrupted proof work."
	}
	start := time.Now()
	result, opErr := m.Decide(ctx, j)
	p.driver.Runs.LogProofTime(j.Request.Scope.Change, "judgment", j.Request.Id, start)
	if opErr != nil {
		return result, fmt.Errorf("proof Decide: %w", opErr)
	}
	return result, nil
}

func (p *productionStages) prepareProject(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in proof.InputRequest,
) (enginehost.ProjectRecipes, error) {
	return p.loadProject(ctx, auth, key, in, p.st.Epic, p.hosts)
}

func asksForStage(spec proof.ActivationSpec, auth proof.RunAuthority, in proof.InputRequest) bool {
	return spec.Actor == auth.Access.Principal.ID &&
		spec.Change == in.Receiver.GetScope().GetChange() &&
		spec.Candidate == in.Receiver.GetScope().GetCandidate()
}

func (p *productionStages) loadProject(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in proof.InputRequest, read proofOwnerReader, hosts hostexec.Hosts,
) (enginehost.ProjectRecipes, error) {
	var project enginehost.ProjectRecipes
	var spec proof.ActivationSpec
	if key.Key() == "" || json.Unmarshal([]byte(key.Activation.Identity()), &spec) != nil ||
		!asksForStage(spec, auth, in) {
		return project, proof.ErrForbidden
	}
	epic, err := read(ctx, spec.Change)
	if err != nil {
		return project, fmt.Errorf("recipe owner: %w", err)
	}
	if epic.WriterUpgrade != nil && key.Stage == enginehost.TaskGate && spec.WriterStep != "" {
		epic.ProofStages = &epic.WriterUpgrade.Policy
	}
	if epic.ProofPin == nil || epic.ProofStages == nil || epic.ProofStages.SHA256 != spec.PolicyDigest ||
		epic.ProofPin.SHA256 != spec.DeclarationDigest {
		return project, proof.ErrStale
	}
	project = enginehost.ProjectRecipes{Hosts: hosts, Stage: key, Pin: *epic.ProofPin, Arrived: epic.Created}
	if p.host != nil {
		project.Logger = p.host.logger
	}
	if bindErr := p.bindRecipes(ctx, &project, epic, spec, key, in); bindErr != nil {
		return project, bindErr
	}
	return project, nil
}

func (p *productionStages) DiscoverStage(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	r, err := p.prepareProject(ctx, auth, key, in)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	if !auth.Fresh && !auth.Independent && auth.FreshnessID == "" {
		r.Discovery = p.discovery
	}
	result, opErr := r.DiscoverStage(ctx, auth, key, in)
	if opErr != nil {
		return result, fmt.Errorf("proof DiscoverStage: %w", opErr)
	}
	return result, nil
}

func (p *productionStages) Resolve(
	ctx context.Context,
	a proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return p.DiscoverStage(ctx, a, a.Access.Stage, in)
}

func (p *productionStages) Materialize(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	id string,
	in proof.ResolvedInputs,
) (proof.Recipe, error) {
	r, err := p.prepareProject(ctx, auth, key, in.InputRequest)
	if err != nil {
		return proof.Recipe{}, err
	}
	result, opErr := r.Materialize(ctx, auth, key, id, in)
	if opErr != nil {
		return result, fmt.Errorf("proof Materialize: %w", opErr)
	}
	return result, nil
}

func (p *productionStages) check(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
) (enginehost.ProofCheck, error) {
	r, err := p.prepareProject(ctx, auth, auth.Access.Stage, work.Source.Inputs.InputRequest)
	if err != nil {
		return enginehost.ProofCheck{}, err
	}
	// Resolve command limits at launch only. Discovery has no gate to run.
	if len(r.Claims) == 0 {
		epic, readErr := p.st.Epic(ctx, work.Source.Inputs.Receiver.Scope.Change)
		if readErr != nil {
			return enginehost.ProofCheck{}, fmt.Errorf("read proof gates: %w", readErr)
		}
		r.Limit, err = p.proofLimit(ctx, epic, auth.Access.Stage.Gate)
		if err != nil {
			return enginehost.ProofCheck{}, err
		}
	}
	result, opErr := r.Check(ctx, auth, work)
	if opErr != nil {
		return result, fmt.Errorf("proof Check: %w", opErr)
	}
	return result, nil
}

func (p *productionStages) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	key, err := p.st.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		return key, fmt.Errorf("register stage: %w", err)
	}
	if binding.Stage == releaseStage {
		return key, nil
	}
	if key.Stage == enginehost.TaskGate && enginehost.ShareableTaskGate(auth, spec, binding) {
		// Both callers registered above. Each independently inspects delivery after the drive.
		driveErr := p.driveWriter(ctx, key.Key(), func(shared context.Context) error {
			return p.drive(shared, auth, key, spec, binding, nil)
		})
		if driveErr != nil {
			return key, fmt.Errorf("drive writer check: %w", driveErr)
		}
		return key, nil
	}
	return key, p.drive(ctx, auth, key, spec, binding, nil)
}

func (p *productionStages) BeginCompositionCheck(key proof.StageKey, binding proof.StageBinding) func(bool) {
	if p.host == nil || p.host.commandRuns == nil {
		return func(bool) {}
	}
	return p.host.commandRuns.BeginCompositionCheck(key, binding)
}

func (p *productionStages) ProveRelease(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	due []string,
) error {
	var spec proof.ActivationSpec
	if key.Stage != releaseStage || json.Unmarshal([]byte(key.Activation.Identity()), &spec) != nil {
		return proof.ErrInvalid
	}
	epic, err := p.st.Epic(ctx, spec.Change)
	if err != nil {
		return fmt.Errorf("release binding: %w", err)
	}
	if epic.ProofStages == nil {
		return proof.ErrStale
	}
	policy, err := epic.ProofStages.Policy(epic.ProofPin)
	if err != nil {
		return fmt.Errorf("release policy: %w", err)
	}
	for _, b := range policy.Bindings {
		if b.Stage == key.Stage && b.Gate == key.Gate {
			return p.driveBound(ctx, epic, auth, key, spec, b, due)
		}
	}
	return proof.ErrForbidden
}

func (p *productionStages) drive(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
	due []string,
) error {
	epic, err := p.st.Epic(ctx, spec.Change)
	if err != nil {
		return fmt.Errorf("stage owner: %w", err)
	}
	return p.driveBound(ctx, epic, auth, key, spec, binding, due)
}

func (p *productionStages) prepareBoundClaims(
	ctx context.Context, epic store.ChangeRow, stage string, spec proof.ActivationSpec,
) error {
	if epic.ProofPin == nil || epic.ProofPin.SHA256 != spec.DeclarationDigest {
		return proof.ErrStale
	}
	if stage == releaseStage || spec.Composition != nil {
		return p.prepareComparisons(ctx, epic, spec)
	}
	return nil
}

// ProveRelease already resolved the binding from this Change. Use the same
// snapshot for the claims, leaving current authority checks at execution.
func (p *productionStages) driveBound(
	ctx context.Context, epic store.ChangeRow, auth proof.RunAuthority, key proof.StageKey,
	spec proof.ActivationSpec, binding proof.StageBinding, due []string,
) error {
	auth.Access.Stage = key
	if err := p.prepareBoundClaims(ctx, epic, key.Stage, spec); err != nil {
		return err
	}
	// A sibling whose physical cleanup failed keeps its own run open for a later resume. A task gate still judges its
	// independent obligations, and the cleanup failure is returned with whatever the stage then reports.
	var recovery error
	if resumeErr := p.resumeBinding(ctx, auth); resumeErr != nil {
		if !continuesPastCleanup(key, resumeErr) {
			return fmt.Errorf("recover %s: %w", key.Stage, resumeErr)
		}
		recovery = fmt.Errorf("recover %s: %w", key.Stage, resumeErr)
	}
	rows, err := p.stageProgress(ctx, auth, key.Activation)
	if err != nil {
		return errors.Join(recovery, err)
	}
	claim, claimErr := p.stageClaim(ctx, epic, spec)
	if claimErr != nil {
		return errors.Join(recovery, claimErr)
	}
	if recovery != nil {
		remaining, filterErr := p.dueAfterCleanup(ctx, auth, key, epic, binding, due)
		if filterErr != nil {
			return errors.Join(recovery, filterErr)
		}
		if len(remaining) == 0 {
			return recovery
		}
		due = remaining
	}
	if runErr := p.runBinding(ctx, auth, spec, binding, *epic.ProofPin, claim, due, rows); runErr != nil {
		if errors.Is(runErr, proof.ErrCheckRunning) && recovery == nil {
			return proof.ErrCheckRunning
		}
		return errors.Join(recovery, fmt.Errorf("drive binding: %w", runErr))
	}
	return recovery
}

// runBinding first offers a baseline the capture that another Requirement of
// its Task already took.
func (p *productionStages) runBinding(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
	pin proof.Pin,
	claim string,
	due []string,
	rows []proof.StageProgress,
) error {
	if auth.Access.Stage.Stage == enginehost.TaskBaseline {
		settled, err := p.driver.ReviewLinkedBaseline(ctx, auth, spec, binding, pin, claim, rows)
		if err != nil {
			return fmt.Errorf("linked baseline: %w", err)
		}
		if settled {
			return nil
		}
	}
	if err := p.driver.RunBinding(ctx, auth, spec, binding, pin, claim, due, rows); err != nil {
		return fmt.Errorf("run binding: %w", err)
	}
	return nil
}

// Reopen settlements only when the source of borrowed evidence was withdrawn.
func (p *productionStages) stageProgress(
	ctx context.Context,
	auth proof.RunAuthority,
	activation proof.Activation,
) ([]proof.StageProgress, error) {
	rows, err := p.InspectDelivery(ctx, auth, activation)
	if errors.Is(err, store.ErrStalePeerSource) {
		if reopenErr := p.st.ReopenWithdrawnChecks(ctx, auth); reopenErr != nil {
			return nil, errors.Join(err, fmt.Errorf("reopen project checks: %w", reopenErr))
		}
		rows, err = p.InspectDelivery(ctx, auth, activation)
	}
	if err != nil {
		return nil, fmt.Errorf("stage progress: %w", err)
	}
	return rows, nil
}

// continuesPastCleanup reports whether a task gate may judge its independent obligations after a sibling's resume
// failed. It holds only when every failure is a physical cleanup. Stale, forbidden and unknown failures stop the drive.
func continuesPastCleanup(key proof.StageKey, err error) bool {
	return key.Stage == enginehost.TaskGate && physicalCleanupOnly(err)
}

// physicalCleanupOnly reports whether every failure in err is a physical cleanup of a retained attempt, and none of
// them is a stale or forbidden refusal. It walks the tree node by node, so a joined or wrapped failure is judged by
// each of its leaves, and any leaf that is not a cleanup fails the walk.
func physicalCleanupOnly(err error) bool {
	if err == nil {
		return true
	}
	if cleanup, ok := any(err).(enginehost.ProofCleanupError); ok {
		return !errors.Is(cleanup, proof.ErrStale) && !errors.Is(cleanup, proof.ErrForbidden)
	}
	children := unwrapped(err)
	if len(children) == 0 {
		return false
	}
	for _, child := range children {
		if !physicalCleanupOnly(child) {
			return false
		}
	}
	return true
}

// unwrapped returns the errors that err directly wraps: several for a join, one for a wrapper, none for a leaf.
func unwrapped(err error) []error {
	if many, ok := any(err).(interface{ Unwrap() []error }); ok {
		return many.Unwrap()
	}
	if one := errors.Unwrap(err); one != nil {
		return []error{one}
	}
	return nil
}

// dueAfterCleanup keeps the due obligations that no attached reservation of the stage holds. After a sibling's cleanup
// failed, its obligations stay attached to their own reservation. Rediscovering one could reserve it a second time under
// a changed manifest, so each is excluded whatever its manifest now is. The result is never nil, because nil due means
// every obligation.
func (p *productionStages) dueAfterCleanup(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	epic store.ChangeRow,
	binding proof.StageBinding,
	due []string,
) ([]string, error) {
	attached, err := p.st.AttachedStageObligations(ctx, key, auth.Isolation)
	if err != nil {
		return nil, fmt.Errorf("attached obligations: %w", err)
	}
	remaining := []string{}
	for _, id := range dueObligations(epic, binding) {
		if (due == nil || slices.Contains(due, id)) && !slices.Contains(attached, id) {
			remaining = append(remaining, id)
		}
	}
	return remaining, nil
}

func (p *productionStages) recover(ctx context.Context, logger *slog.Logger) {
	// The captures of retired attempts are reconciled here as well as at a restart's Resume: a sweep ends each that is still
	// running, without waiting on any stop, and it runs alongside Resume safely.
	if captures := p.host.captures; captures != nil {
		if err := captures.SweepRetiredProofs(ctx); err != nil {
			logger.ErrorContext(ctx, "sweep retired proof captures", "error", err)
		}
	}
	authorities, err := p.st.StageRunAuthorities(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "recover proof authorities", "error", err)
		return
	}
	type releaseHolder struct {
		key       proof.StageKey
		principal string
	}
	releases := make(map[releaseHolder][]proof.RunAuthority)
	var wg sync.WaitGroup
	for _, auth := range authorities {
		if auth.Access.Stage.Stage == fulfillmentStage {
			continue
		}
		key := auth.Access.Stage
		auth.Access = enginehost.ProofRunAccess(p.st, auth.Access.Principal.ID)
		auth.Access.Stage = key
		if p.host.proofRuns.ReleaseReviewed(key) {
			// A release stage's held reservations resume together, so one integrated review judges their claims.
			holder := releaseHolder{key: key, principal: auth.Access.Principal.ID}
			releases[holder] = append(releases[holder], auth)
			continue
		}
		wg.Go(func() {
			if resumeErr := p.host.proofRuns.ResumeStartup(ctx, auth); resumeErr != nil {
				logger.ErrorContext(ctx, "resume proof stage", "stage", key.Key(), "error", resumeErr)
			}
		})
	}
	for holder, held := range releases {
		wg.Go(func() {
			if resumeErr := p.host.proofRuns.ResumeRelease(ctx, held); resumeErr != nil {
				logger.ErrorContext(ctx, "resume proof stage", "stage", holder.key.Key(), "error", resumeErr)
			}
		})
	}
	wg.Wait()
}

func (p *productionStages) identify(
	ctx context.Context,
	epic store.ChangeRow,
	req enginehost.TaskProofRequest,
	plan *enginehost.TaskProofPlan,
	delivery *v1.DeliveryRecord, items []evidence.Item,
) error {
	if len(plan.Obligations) != 1 {
		return proof.ErrUnavailable
	}
	spec := &plan.Spec
	var err error
	spec.Overlay, err = enginehost.WitnessOverlay(ctx, p.hosts, *epic.ProofPin, req.Base, req.Candidate, req.Item.Tests)
	if err != nil {
		return fmt.Errorf("measure witness: %w", err)
	}
	inputs, inputErr := req.WitnessInputs(*spec)
	if inputErr != nil {
		return fmt.Errorf("witness inputs: %w", inputErr)
	}
	spec.Claim, spec.ClaimBasis, err = p.st.PriorWitness(ctx, inputs)
	if err != nil {
		return fmt.Errorf("prior witness: %w", err)
	}
	if spec.Claim != nil {
		return nil
	}
	claim := req.Item.Conclusion
	if req.Requirement != "" {
		claim = ""
		for _, requirement := range delivery.Requirements {
			if requirement.Id == req.Requirement {
				claim = requirement.Claim
			}
		}
	}
	return p.identifyAssertion(ctx, epic, req, plan, inputs, items, claim)
}

// Group only the original blind question for a single linked Requirement.
// A reassessment asks about its own slot. Deferred items never enter the prompt.
func identificationItems(task store.ChangeTask, req enginehost.TaskProofRequest) []evidence.Item {
	if req.Requirement != "" && req.IdentifyAfter == "" && req.Rerun == 0 && req.Amendment == 0 &&
		len(task.AdditionalEvidence) > 0 && !task.Evidence.AfterRelease &&
		!slices.ContainsFunc(task.AdditionalEvidence, func(item evidence.Item) bool { return item.AfterRelease }) {
		return slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	}
	return []evidence.Item{req.Item}
}

func (p *productionStages) identifyAssertion(
	ctx context.Context,
	epic store.ChangeRow,
	req enginehost.TaskProofRequest,
	plan *enginehost.TaskProofPlan,
	inputs proof.ActivationSpec, items []evidence.Item, claim string,
) error {
	spec := &plan.Spec
	scope := &v1.ProofRecord_Scope{
		Repository:       epic.Repository,
		Change:           epic.ID,
		Candidate:        req.Base,
		Base:             spec.AgreementBase,
		Design:           spec.Design,
		DeliverySnapshot: spec.Snapshot,
	}
	receiver := &v1.ProofRecord_Consumer{
		Scope:       scope,
		Task:        req.Task,
		TaskVersion: req.Version,
		TaskTry:     req.Try,
		Slot:        req.Slot,
		Phase:       evidence.PhaseRed,
		Requirement: req.Requirement,
		Obligation:  plan.Obligations[0],
	}
	for _, ob := range epic.ProofPin.Effective.Obligations {
		if ob.ID == receiver.Obligation && len(ob.Witnesses) == 1 {
			receiver.Expectation = ob.Witnesses[0].ID
		}
	}
	if receiver.Expectation == "" {
		return proof.ErrUnavailable
	}
	m, err := p.model(scope, spec.Actor)
	if err != nil {
		return err
	}
	m.Start.Revision = req.Candidate
	m.Start.ID, err = m.WitnessStepID(inputs, receiver, req.IdentifyAfter, items)
	if err != nil {
		return fmt.Errorf("derive identification step: %w", err)
	}
	spec.Claim, spec.ClaimBasis, err = m.IdentifyClaim(ctx, receiver, items, claim)
	if err != nil {
		return fmt.Errorf("identify task proof: %w", err)
	}

	return nil
}

func (p *productionStages) projectClaims(ctx context.Context,
	epic store.ChangeRow,
	spec proof.ActivationSpec,
	in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	agreement := in.Receiver.Scope.Effective
	phase := in.Receiver.Phase
	if spec.TaskStage != "" {
		return taskClaim(epic, spec, agreement, phase)
	}
	// A provisional writer can only establish its own contribution. The
	// Change's capture may depend on work its consumers have yet to start.
	if spec.Provisional && spec.WriterStep != "" {
		item, err := stageItem(epic, spec)
		if err != nil {
			return nil, 0, err
		}
		if !item.AfterRelease && len(item.Capture) > 0 {
			claim := proof.RecipeClaim{
				Agreement:  agreement,
				Task:       spec.Task,
				Run:        spec.WriterStep,
				Phase:      phase,
				Conclusion: item.Conclusion,
				Argv:       item.Capture,
			}
			return []proof.RecipeClaim{claim}, item.Limit, nil
		}
	}
	if spec.Composition != nil {
		if spec.Task != "" || len(spec.Delivery) > 0 || spec.Node == "" {
			return nil, 0, proof.ErrForbidden
		}
		epic.Tasks = slices.DeleteFunc(slices.Clone(epic.Tasks), func(task store.ChangeTask) bool {
			return !slices.Contains(spec.Composition.Tasks, task.Seq)
		})
		if len(epic.Tasks) != len(spec.Composition.Tasks) {
			return nil, 0, proof.ErrStale
		}
		// Recheck contributing witnesses in the merged tree. Only the
		// owner can make the Change-level capture due before release.
		epic.Requirements = slices.DeleteFunc(slices.Clone(epic.Requirements), func(req store.ChangeRequirement) bool {
			return !slices.ContainsFunc(epic.Tasks, func(task store.ChangeTask) bool {
				return slices.Contains(task.Requirements, req.ID)
			})
		})
	}
	return p.changeClaims(ctx, epic, spec, in)
}

func (p *productionStages) changeClaims(
	ctx context.Context,
	epic store.ChangeRow,
	spec proof.ActivationSpec,
	in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	agreement, phase := in.Receiver.Scope.Effective, in.Receiver.Phase
	var claims []proof.RecipeClaim
	var limit int64
	for _, requirement := range epic.Requirements {
		if len(spec.Delivery) > 0 && requirement.ID != spec.Requirement {
			continue
		}
		if requirement.Item.AfterRelease && len(spec.Delivery) == 0 {
			continue
		}
		if len(requirement.Item.Capture) == 0 {
			if len(spec.Delivery) > 0 {
				continue
			}
			return nil, 0, fmt.Errorf("claim %s requires linked observations: %w", requirement.ID, proof.ErrUnavailable)
		}
		claims = append(
			claims,
			proof.RecipeClaim{
				Agreement:   agreement,
				Requirement: requirement.ID,
				Conclusion:  requirement.Item.Conclusion,
				Phase:       phase,
				Argv:        requirement.Item.Capture,
				Artifacts:   requirement.Item.Artifacts,
			},
		)
		limit = max(limit, requirement.Item.Limit)
	}
	if spec.Task == "" {
		extra, additional, err := p.solutionClaims(ctx, epic, spec, in)
		if err != nil {
			return nil, 0, err
		}
		claims = append(claims, extra...)
		limit = max(limit, additional)
	}
	if len(claims) == 0 {
		return nil, 0, proof.ErrUnavailable
	}
	return claims, limit, nil
}

func (p *productionStages) ReviewTaskCommand(
	ctx context.Context,
	auth proof.RunAuthority,
	req *proof.Record,
) (*v1.ProofRecord_Verdicts, error) {
	var spec proof.ActivationSpec
	if json.Unmarshal([]byte(auth.Access.Stage.Activation.Identity()), &spec) != nil ||
		spec.Actor != auth.Access.Principal.ID {
		return nil, proof.ErrForbidden
	}
	review := req.GetRequest().GetReview()
	if len(review.GetObservationIds()) != 1 {
		return nil, proof.ErrInvalid
	}
	run, err := p.st.StageReport(ctx, auth, req.GetRequest().Receiver, review.ApplicabilityId, review.ObservationIds[0])
	if err != nil {
		return nil, fmt.Errorf("read witness report: %w", err)
	}
	model, err := p.model(req.Scope, spec.Actor)
	if err != nil {
		return nil, err
	}
	if spec.Solution != "" {
		model.Start.Revision = spec.Solution
	}
	result, opErr := run.AssessCommand(ctx, enginehost.CommandReviewer{ProofModel: model}, req, spec)
	if opErr != nil {
		return result, fmt.Errorf("proof ReviewCommand: %w", opErr)
	}
	return result, nil
}

func (p *productionStages) stageClaim(
	ctx context.Context,
	epic store.ChangeRow,
	spec proof.ActivationSpec,
) (string, error) {
	if spec.Requirement != "" {
		claim, err := p.st.DeliveryClaim(ctx, spec.Effective.Contract, spec.Effective.Version, spec.Requirement)
		if err != nil {
			return "", fmt.Errorf("stage claim: %w", err)
		}
		return claim, nil
	}
	if spec.TaskStage == "" {
		return "", nil
	}
	item, err := stageItem(epic, spec)
	return item.Conclusion, err
}

func stageItem(epic store.ChangeRow, spec proof.ActivationSpec) (evidence.Item, error) {
	for _, task := range epic.Tasks {
		if fmt.Sprintf("T%d", task.Seq) != spec.Task {
			continue
		}
		if task.Generation != spec.Generation {
			return evidence.Item{}, proof.ErrStale
		}
		item, err := task.StageEvidence(spec.TaskStage, spec.TaskVersion, spec.Slot)
		if err != nil {
			return evidence.Item{}, fmt.Errorf("stage evidence: %w", err)
		}
		return item, nil
	}
	return evidence.Item{}, proof.ErrStale
}

func linkedRequirements(task store.ChangeTask) []string {
	links := slices.Concat(task.Requirements, task.Contributes)
	slices.Sort(links)
	return slices.Compact(links)
}

func linksSeveral(epic store.ChangeRow, id string) bool {
	return slices.ContainsFunc(epic.Tasks, func(task store.ChangeTask) bool {
		return fmt.Sprintf("T%d", task.Seq) == id && len(linkedRequirements(task)) > 1
	})
}

func taskClaim(
	epic store.ChangeRow,
	spec proof.ActivationSpec,
	agreement *v1.ProofRecord_Agreement,
	phase string,
) ([]proof.RecipeClaim, int64, error) {
	item, err := stageItem(epic, spec)
	if err != nil {
		return nil, 0, err
	}
	data, err := json.Marshal(item)
	if err != nil {
		return nil, 0, fmt.Errorf("authorized evidence: %w", err)
	}
	if spec.EvidenceDigest != fmt.Sprintf("%x", sha256.Sum256(data)) || len(item.Capture) == 0 {
		return nil, 0, proof.ErrStale
	}
	if spec.TaskStage != enginehost.TaskBaseline &&
		(spec.Claim == nil || spec.Claim.ItemDigest != spec.EvidenceDigest) {
		return nil, 0, proof.ErrForbidden
	}
	claim := proof.RecipeClaim{
		Agreement:   agreement,
		Requirement: spec.Requirement,
		Task:        spec.Task,
		Conclusion:  item.Conclusion,
		Phase:       phase,
		Argv:        item.Capture,
		Structured:  spec.Claim,
		Basis:       spec.ClaimBasis,
		Run:         spec.EvidenceRun,
	}
	if spec.Claim != nil {
		claim.Witnesses = spec.Claim.Tests
	}
	// Several Requirements can read one baseline capture. Seal the Task's run
	// as its authority. The receiver, obligation and review name each reader.
	if spec.TaskStage == enginehost.TaskBaseline && linksSeveral(epic, spec.Task) {
		claim.Requirement = ""
	}
	return []proof.RecipeClaim{claim}, item.Limit, nil
}

func (p *productionStages) bindRecipes(ctx context.Context,
	recipes *enginehost.ProjectRecipes,
	epic store.ChangeRow,
	spec proof.ActivationSpec,
	key proof.StageKey,
	in proof.InputRequest,
) error {
	var err error
	if key.Stage == fulfillmentStage {
		for _, ob := range recipes.Pin.Effective.Obligations {
			if ob.ID == in.Receiver.Obligation {
				recipes.AfterRelease = ob.Scope.AfterRelease
			}
		}
	}
	for _, recipe := range recipes.Pin.Effective.Recipes {
		if recipe.ID != in.Requested.GetRecipe() || len(recipe.Discovery) != 1 || recipe.Discovery[0].Kind != "claim" {
			continue
		}
		recipes.Claims, recipes.Limit, err = p.inventoryClaims(ctx, epic, spec, key.Stage, in)
		if err != nil {
			return err
		}
		if len(spec.Overlay) > 0 {
			recipes.ApplyWitness(spec)
		}
	}
	return nil
}

func (p *productionStages) inventoryClaims(
	ctx context.Context, epic store.ChangeRow, spec proof.ActivationSpec, stage string, in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	if spec.Composition != nil && stage != "take_main" && stage != "integrate" && stage != "round" {
		return nil, 0, proof.ErrForbidden
	}
	if stage == "take_main" && spec.Composition.Pending(in.Requested.GetRecipe()) {
		// Discovery inventories the authorized commands as usual. Only
		// the selection judge can decide the scope of this receiver.
		epic.Tasks = nil
		return p.changeClaims(ctx, epic, spec, in)
	}
	return p.projectClaims(ctx, epic, spec, in)
}

func dueObligations(epic store.ChangeRow, binding proof.StageBinding) []string {
	var ids []string
	for _, ob := range epic.ProofPin.Effective.Obligations {
		if slices.ContainsFunc(
			ob.Scope.Phases,
			func(phase string) bool { return slices.Contains(binding.Scope.Phases, phase) },
		) {
			ids = append(ids, ob.ID)
		}
	}
	return ids
}

func needsIdentification(req enginehost.TaskProofRequest, links []string) bool {
	return req.Stage == enginehost.TaskWitness && (req.Requirement != "" || len(links) == 0)
}

// Wake every reservation for the binding, including fresh and independent
// occurrences whose invocation identities differ from the stage default.
func (p *productionStages) resumeBinding(ctx context.Context, auth proof.RunAuthority) error {
	authorities, err := p.st.StageRunAuthoritiesFor(ctx, auth.Access.Stage, auth.Isolation)
	if err != nil {
		return fmt.Errorf("list reservations: %w", err)
	}
	if runs := p.host.proofRuns; runs.ReleaseReviewed(auth.Access.Stage) {
		// One integrated review judges every claim the stage's held reservations deliver.
		if resumeErr := runs.ResumeRelease(ctx, reservationsHeldBy(auth, authorities)); resumeErr != nil {
			return fmt.Errorf("resume release: %w", resumeErr)
		}
		return nil
	}
	return resumeReservations(ctx, auth, authorities, p.host.proofRuns.Resume)
}

// reservationsHeldBy returns the reservations held by auth's principal, each under auth's access.
func reservationsHeldBy(auth proof.RunAuthority, authorities []proof.RunAuthority) []proof.RunAuthority {
	held := make([]proof.RunAuthority, 0, len(authorities))
	for _, a := range authorities {
		if a.Access.Principal.ID == auth.Access.Principal.ID {
			a.Access = auth.Access
			held = append(held, a)
		}
	}
	return held
}

func resumeReservations(
	ctx context.Context,
	auth proof.RunAuthority,
	authorities []proof.RunAuthority,
	resume func(context.Context, proof.RunAuthority) error,
) error {
	var pending []error
	for _, held := range reservationsHeldBy(auth, authorities) {
		err := resume(ctx, held)
		pending = append(pending, err)
		// The runner must reconcile the branch and retire this activation.
		// Do not start another reservation for the same refused merge.
		if _, refused := errors.AsType[*enginehost.UnstartableMergeError](err); refused {
			break
		}
	}
	return errors.Join(pending...)
}

// InvalidateStage drops only this activation's memberships. A shared attempt
// is cancelled by the coordinator when the last interested receiver leaves.
func (p *productionStages) InvalidateStage(
	ctx context.Context,
	auth proof.RunAuthority,
	activation proof.Activation,
	reason string,
) error {
	if strings.TrimSpace(reason) == "" {
		return proof.ErrInvalid
	}
	authorities, err := p.st.ActivationRunAuthorities(ctx, activation)
	if err != nil {
		return fmt.Errorf("list retiring memberships: %w", err)
	}
	for _, held := range authorities {
		key := held.Access.Stage
		if held.Access.Principal.ID != auth.Access.Principal.ID {
			continue
		}
		held.Access = auth.Access
		held.Access.Stage = key
		work, readErr := p.host.proofRuns.Services.Ownership.Recoverable(ctx, held)
		if readErr != nil {
			return fmt.Errorf("load retiring memberships: %w", readErr)
		}
		for _, run := range work {
			for _, owner := range run.Owners {
				if detachErr := p.host.proofRuns.Detach(ctx, held, run.Fence, owner.Receiver); detachErr != nil {
					return fmt.Errorf("detach stage: %w", detachErr)
				}
			}
		}
	}
	if retireErr := p.st.InvalidateStage(ctx, auth, activation, reason); retireErr != nil {
		return fmt.Errorf("retire stage: %w", retireErr)
	}
	return nil
}

// Re-execute the task witnesses against the composed tree. Keep their
// individual expectations in the sealed claims inventory, even when several
// claims share the reviewed aggregate member.
func (p *productionStages) solutionClaims(
	ctx context.Context,
	epic store.ChangeRow, spec proof.ActivationSpec,
	in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	var integrated bool
	// Only task-stage policies produce sealed task claims. The raw command
	// receipts are still due for independent review in every project.
	if epic.ProofStages != nil {
		policy, err := epic.ProofStages.Policy(epic.ProofPin)
		if err != nil {
			return nil, 0, fmt.Errorf("solution policy: %w", err)
		}
		integrated = integratesClaims(epic, policy)
		if !policy.HasTaskEvidence() {
			return nil, 0, nil
		}
	}
	return p.sealedTaskClaims(ctx, epic, spec, in, integrated)
}

func integratesClaims(epic store.ChangeRow, policy proof.StagePolicy) bool {
	return epic.WriterUpgrade == nil && epic.DirectAssignment() &&
		policy.CanIntegrateClaims(epic.ProofPin)
}

// A control and its change belong to one task, so each task's claims are
// checked as they are read.
func (p *productionStages) sealedTaskClaims(
	ctx context.Context, epic store.ChangeRow, spec proof.ActivationSpec, in proof.InputRequest, integrated bool,
) ([]proof.RecipeClaim, int64, error) {
	var claims []proof.RecipeClaim
	var limit int64
	for _, task := range epic.Tasks {
		if id := in.Receiver.Requirement; id != "" && !slices.Contains(task.Requirements, id) &&
			!slices.Contains(task.Contributes, id) {
			continue
		}
		var rows []proof.RecipeClaim
		var duration int64
		var err error
		if integrated && kinds.PlainAssignment(epic.Requirements, task) {
			if task.Status != "done" {
				continue
			}
			rows, duration, err = p.integratedClaims(ctx, spec, epic.Requirements, task, in)
		} else {
			rows, duration, err = p.recordedClaims(ctx, epic.ID, task, in)
			if err == nil {
				err = checkControls(rows)
			}
		}
		if err != nil {
			return nil, 0, fmt.Errorf("claims for T%d: %w", task.Seq, err)
		}
		claims = append(claims, rows...)
		limit = max(limit, duration)
	}
	return claims, limit, nil
}

func (p *productionStages) recordedClaims(
	ctx context.Context, change string, task store.ChangeTask, in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	var claims []proof.RecipeClaim
	var limit int64
	items := append([]evidence.Item{task.Evidence}, task.AdditionalEvidence...)
	for slot, item := range items {
		if item.AfterRelease {
			continue
		}
		expected, err := p.st.SolutionClaims(ctx, change, task, slot)
		if err != nil {
			return nil, 0, fmt.Errorf("solution T%d slot %d: %w", task.Seq, slot, err)
		}
		for _, claim := range expected {
			if in.Receiver.Requirement != "" && claim.Requirement != in.Receiver.Requirement {
				continue
			}
			claim.Agreement = in.Receiver.Scope.Effective
			claim.Phase = in.Receiver.Phase
			claims = append(claims, claim)
		}
		limit = max(limit, item.Limit)
	}
	return claims, limit, nil
}

func (p *productionStages) DecideSelections(ctx context.Context, js []proof.Judgment) ([]*proof.Record, error) {
	if len(js) == 0 {
		return nil, proof.ErrInvalid
	}
	m, err := p.model(js[0].Request.GetScope(), js[0].Request.GetActor())
	if err != nil {
		return nil, err
	}
	start := time.Now()
	records, err := m.DecideSelections(ctx, js)
	p.driver.Runs.LogProofTime(js[0].Request.Scope.Change, "selection", js[0].Request.Id, start)
	if err != nil {
		return nil, fmt.Errorf("proof selection: %w", err)
	}
	return records, nil
}

// Follow the task resolver's precedence and base. A combined binding
// inherits the longest command limit among its Done gates.
func (p *productionStages) proofLimit(ctx context.Context, epic store.ChangeRow, name string) (int64, error) {
	names := epic.DoneGates
	if name != "" {
		names = []string{name}
	}
	if len(names) == 0 {
		for _, g := range epic.Gates {
			if len(g.Argv) > 0 {
				names = append(names, g.Name)
			}
		}
	}
	defined, err := planner.DefineEpicGates(epic.Gates)
	if err != nil {
		return 0, fmt.Errorf("proof gate definitions: %w", err)
	}
	host, err := p.hosts.Host(epic.Host)
	if err != nil {
		return 0, fmt.Errorf("proof gate host: %w", err)
	}
	var limit time.Duration
	for _, gate := range names {
		resolved, resolveErr := gates.ResolveAtBase(ctx, host, gate, defined, epic.Repository, epic.Base)
		if resolveErr != nil {
			return 0, fmt.Errorf("proof gate %q: %w", gate, resolveErr)
		}
		if len(resolved.Argv) > 0 {
			limit = max(limit, resolved.Limit)
		}
	}
	if limit <= 0 {
		return 0, fmt.Errorf("no command limit for proof gates %q at %s: %w", names, epic.Base, proof.ErrUnavailable)
	}
	return int64(limit / time.Second), nil
}

func (p *productionStages) bindWriterUpgrade(
	ctx context.Context,
	epic *store.ChangeRow,
	req enginehost.TaskProofRequest,
) error {
	if epic.WriterUpgrade != nil && req.Stage == enginehost.TaskGate {
		matches, matchErr := enginehost.WriterPolicyMatches(
			ctx,
			p.hosts,
			epic.ProofPin,
			&epic.WriterUpgrade.Policy,
			req.Base,
		)
		if matchErr != nil {
			return fmt.Errorf("writer gate: %w", matchErr)
		}
		if !matches {
			return nil
		}
		epic.ProofStages = &epic.WriterUpgrade.Policy
	}
	return nil
}

// A project may reserve assessment for the integrated candidate. The
// engine still records the red and green command receipts. Once any task
// evidence boundary is bound, missing siblings are an error.
func unboundTask(policy proof.StagePolicy, req enginehost.TaskProofRequest) bool {
	switch req.Stage {
	case enginehost.TaskBaseline, enginehost.TaskCandidate:
		return req.Amendment == 0 && req.Gate == "" && len(req.Item.Capture) > 0 &&
			!policy.HasTaskEvidence()
	case enginehost.TaskGate:
		return !slices.ContainsFunc(policy.Bindings, func(b proof.StageBinding) bool { return b.Gate == req.Gate })
	}
	return false
}

func taskStageBinding(policy proof.StagePolicy, req enginehost.TaskProofRequest) proof.StageBinding {
	for _, binding := range policy.Bindings {
		if binding.Stage == req.Stage && binding.Gate == req.Gate {
			return binding
		}
	}
	return proof.StageBinding{}
}

type proofOwnerReader func(context.Context, string) (store.ChangeRow, error)

// One serial inventory belongs to one immutable stage. Keep the owner
// snapshot local to that inventory. Execution, reinspection and the store's
// write-time authority checks always use live state.
func inventoryOwner(read proofOwnerReader) proofOwnerReader {
	var owner store.ChangeRow
	return func(ctx context.Context, id string) (store.ChangeRow, error) {
		if owner.ID == "" {
			row, err := read(ctx, id)
			if err != nil {
				return store.ChangeRow{}, err
			}
			owner = row
		}
		if owner.ID != id {
			return store.ChangeRow{}, proof.ErrStale
		}
		return owner, nil
	}
}

// The early command and the mandatory return can overlap. Neither caller
// owns the other's deadline. Wait for cancellation cleanup before allowing
// a new drive of the same activation.
type writerCheck struct {
	done    chan struct{}
	cancel  context.CancelFunc
	callers int
	err     error
}

func (p *productionStages) driveWriter(ctx context.Context, key string, drive func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start writer gate: %w", err)
	}
	p.writerMu.Lock()
	if p.writerChecks == nil {
		p.writerChecks = make(map[string]*writerCheck)
	}
	flight := p.writerChecks[key]
	if flight != nil && flight.callers == 0 {
		p.writerMu.Unlock()
		return proof.ErrCheckRunning
	}
	if flight == nil {
		shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &writerCheck{done: make(chan struct{}), cancel: cancel}
		p.writerChecks[key] = flight
		go func() {
			defer cancel()
			flight.err = drive(shared)
			p.writerMu.Lock()
			delete(p.writerChecks, key)
			close(flight.done)
			p.writerMu.Unlock()
		}()
	}
	flight.callers++
	p.writerMu.Unlock()
	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		p.writerMu.Lock()
		flight.callers--
		last := flight.callers == 0
		p.writerMu.Unlock()
		if last {
			flight.cancel()
			<-flight.done
		}
		return fmt.Errorf("leave writer gate: %w", ctx.Err())
	}
}
