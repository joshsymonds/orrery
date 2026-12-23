package interpret

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const proofRound = "round"

type compositionTarget struct {
	stage, commit string
	task, round   int64
}

// A refused registration and its policy come from the same read. Recovery
// must not assemble a second snapshot after the refusal.
type mergeRegistration struct {
	spec     proof.ActivationSpec
	bindings []proof.StageBinding
}

type compositionReport struct {
	registration    *mergeRegistration
	text            string
	failed, waiting bool
	retireMerge     func() error
}

// A failed drive wakes nobody. Give the proof error to the run's normal
// failure path unless this drive was canceled or lost authority to settle it.
func compositionOutcome(ctx context.Context, report compositionReport, err error) (compositionReport, error) {
	if canceled := ctx.Err(); canceled != nil {
		return report, fmt.Errorf("composition interrupted: %w", canceled)
	}
	if err == nil || errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrForbidden) {
		return report, err
	}
	return compositionReport{failed: true, text: "\nComposition proof failed: " + err.Error()}, nil
}

type compositionAuthority interface {
	Delivery(context.Context, *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	DesignConversation(context.Context, string) (string, error)
}

// A declaration alone (including a writer-only upgrade) cannot authorize
// delivery. Standalone engine work can have neither pin nor agreement.
func (r *Runner) checkUnpinnedWork(ctx context.Context, epic store.ChangeRow) error {
	if epic.ProofPin == nil && epic.ProofStages == nil {
		members, ok := r.store.(enginehost.OrdinaryChanges)
		if !ok {
			return nil
		}
		member, err := members.OrdinaryDeliveryMember(ctx, epic.ID)
		if err != nil {
			return fmt.Errorf("read delivery membership: %w", err)
		}
		if !member {
			return nil
		}
	}
	return fmt.Errorf("no pinned proof policy: %w", proof.ErrUnavailable)
}

// Use the reviewed policy validated when the execution was loaded.
func (r *Runner) compositionProof(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	target compositionTarget,
) (compositionReport, error) {
	var report compositionReport
	pin := epic.ProofPin
	if pin == nil || epic.ProofStages == nil {
		return report, r.checkUnpinnedWork(ctx, epic)
	}
	data := epic.ProofStages.Original
	policy, err := proof.ParseStagePolicy(data)
	if err != nil {
		return report, fmt.Errorf("composition policy: %w", err)
	}
	bindings := slices.DeleteFunc(policy.Bindings, func(b proof.StageBinding) bool { return b.Stage != target.stage })
	if len(bindings) == 0 {
		return report, nil
	}
	for _, binding := range bindings {
		if gateErr := r.checkCompositionGates(ctx, epic, binding); gateErr != nil {
			return report, gateErr
		}
	}
	spec, err := r.compositionSpec(ctx, epic, act, target)
	if err != nil {
		return report, err
	}
	spec.PolicyDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	report, err = r.inspectComposition(ctx, spec, bindings, pin.Effective.Obligations)
	if target.stage == kindTakeMain && errors.Is(err, store.ErrStageRegistrationConflict) {
		report.registration = &mergeRegistration{spec: spec, bindings: bindings}
	}
	return report, err
}

func (r *Runner) compositionSpec(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	target compositionTarget,
) (proof.ActivationSpec, error) {
	pin := epic.ProofPin
	spec := proof.ActivationSpec{
		Authority:         pin.Authority,
		Host:              epic.Host,
		Repository:        epic.Repository,
		Change:            epic.ID,
		AgreementBase:     pin.Base,
		ExecutionBase:     epic.StoredBase,
		Candidate:         target.commit,
		DeclarationDigest: pin.SHA256,
		Node:              act.Path,
		Attempt:           act.Run.Attempt,
		Round:             act.Run.Round,
		Generation:        act.Run.Mark,
		Provisional:       target.commit != epic.Candidate && target.commit != epic.StoredBase,
	}
	reader, ok := r.store.(compositionAuthority)
	if !ok {
		return spec, proof.ErrUnavailable
	}
	delivery, err := reader.Delivery(ctx, &v1.DeliveryGetRequest{Change: epic.ID})
	if err != nil {
		return spec, fmt.Errorf("composition agreement: %w", err)
	}
	spec.Design, spec.Snapshot = delivery.Design, delivery.Snapshot
	spec.Actor, err = reader.DesignConversation(ctx, delivery.Design)
	if err != nil {
		return spec, fmt.Errorf("composition actor: %w", err)
	}
	revision := func(version, plan int64) proof.AgreementRevision {
		return proof.AgreementRevision{Contract: delivery.Contract, Version: version, Plan: plan}
	}
	spec.Effective = revision(delivery.Version, delivery.Plan.GetRevision())
	for _, decision := range delivery.Decisions {
		if decision.Action == "begin" {
			spec.Original = revision(decision.Version, decision.Plan)
			break
		}
	}
	for _, member := range delivery.Plan.GetChanges() {
		if member.Id == epic.ID {
			spec.Authorized = revision(member.AuthorizedVersion, member.AuthorizedPlan)
			spec.TargetRef = member.Target
			break
		}
	}
	if spec.Authorized.Version == 0 || spec.Original.Version == 0 {
		return spec, proof.ErrStale
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return spec, fmt.Errorf("composition inputs: %w", err)
	}
	if flow.Epic.Revision != epic.Revision {
		return spec, proof.ErrStale
	}
	flow.Steps, err = r.store.LabelledSteps(ctx, epic.ID, act.Path)
	if err != nil {
		return spec, fmt.Errorf("composition step returns: %w", err)
	}
	spec.Composition, err = r.compositionScope(ctx, flow, act.Path, target)
	if err != nil {
		return spec, err
	}
	return bindComposition(spec, flow, act, target)
}

func (r *Runner) compositionScope(
	ctx context.Context, flow store.EpicFlow, path string, target compositionTarget,
) (*proof.Composition, error) {
	scope, err := r.carriedTasks(ctx, flow, path, target.commit)
	if err != nil {
		return nil, err
	}
	if target.stage == kindTakeMain && len(scope.Tasks) == 0 {
		scope.PendingRecipes = pendingClaims(flow.Epic)
	}
	return scope, nil
}

// Before the first contribution the project can inventory the final
// selectors, but the sync contains no Change work to judge yet.
func pendingClaims(epic store.ChangeRow) []string {
	if epic.Candidate != "" || len(epic.Tasks) == 0 {
		return nil
	}
	var pending []string
	for _, recipe := range epic.ProofPin.Effective.Recipes {
		if len(recipe.Discovery) == 1 && recipe.Discovery[0].Kind == "claim" {
			pending = append(pending, recipe.ID)
		}
	}
	return pending
}

// A green sibling need not be in this tree. Check the actual commits of
// earlier batches since the last send-back, including stranded work.
func (r *Runner) carriedTasks(
	ctx context.Context,
	flow store.EpicFlow,
	path, commit string,
) (*proof.Composition, error) {
	scope := new(proof.Composition)
	b := readBatches(flow.Runs, path)
	for _, task := range flow.Epic.Tasks {
		commits := b.commitsSince(task)
		if len(commits) == 0 {
			continue
		}
		host, err := r.hostOf(flow.Epic)
		if err != nil {
			return nil, err
		}
		held, err := holdsAny(ctx, host, flow.Epic.Repository, commit, commits)
		if err != nil {
			return nil, err
		}
		if held {
			scope.Tasks = append(scope.Tasks, task.Seq)
		}
	}
	return scope, nil
}

// The run result carries the ordered commits, verification choices or sync
// origin and resolver account. Include the step returns for edits outside conflicts.
func bindComposition(
	spec proof.ActivationSpec,
	flow store.EpicFlow,
	act Action,
	target compositionTarget,
) (proof.ActivationSpec, error) {
	epic := flow.Epic
	resolution := []string{act.Run.Result, act.Run.Revision}
	if target.stage != kindTakeMain {
		var batch batchResult
		if err := json.Unmarshal([]byte(act.Run.Result), &batch); err != nil {
			return spec, fmt.Errorf("composition base: %w", err)
		}
		resolution = append(resolution, batch.Base)
		if spec.Composition == nil {
			spec.Composition = new(proof.Composition)
		}
		for _, item := range batch.Composed {
			spec.Composition.Tasks = append(spec.Composition.Tasks, item.Task)
		}
		if target.task != 0 {
			spec.Round = target.round
			spec.Composition.Tasks = append(spec.Composition.Tasks, target.task)
		}
		slices.Sort(spec.Composition.Tasks)
		spec.Composition.Tasks = slices.Compact(spec.Composition.Tasks)
	}
	for _, step := range flow.Steps {
		resolution = append(resolution, step.ID, step.Revision, step.Result)
	}
	data, err := json.Marshal(resolution)
	if err != nil {
		return spec, fmt.Errorf("composition resolutions: %w", err)
	}
	spec.ResolutionDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	data, err = json.Marshal(
		[]any{
			epic.Base,
			epic.StoredBase,
			epic.Candidate,
			epic.ProofPin.Effective,
			epic.Requirements,
			epic.Amendments,
			epic.Tasks,
			flow.Rounds,
			epic.Gates,
			epic.DoneGates,
			act.Run.ID,
			act.Run.Refs,
			target.task,
			flow.Checks,
			flow.Evidence,
			flow.Rulings,
		},
	)
	if err != nil {
		return spec, fmt.Errorf("composition inputs: %w", err)
	}
	spec.InputDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	return spec, nil
}

func (r *Runner) compositionAccess(spec proof.ActivationSpec) proof.RunAuthority {
	auth := proof.RunAuthority{
		Access:    proof.Access{Principal: proof.Principal{Kind: "session", ID: spec.Actor}},
		Isolation: spec.Repository,
	}
	if st, ok := r.store.(*store.Store); ok {
		auth.Access = enginehost.ProofRunAccess(st, spec.Actor)
	}
	return auth
}

func (r *Runner) inspectComposition(
	ctx context.Context,
	spec proof.ActivationSpec,
	bindings []proof.StageBinding,
	obs []proof.Obligation,
) (compositionReport, error) {
	var report compositionReport
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return report, fmt.Errorf("composition identity: %w", err)
	}
	auth := r.compositionAccess(spec)
	for _, binding := range bindings {
		key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
		// The stage key already scopes ownership. Only a fresh sample needs
		// a separate execution identity, and it belongs to this binding alone.
		bound := auth
		if binding.Scope.Fresh {
			bound.Fresh, bound.FreshnessID = true, key.Key()
		}
		finish := r.observeComposition(key, binding, obs)
		prepared, prepareErr := r.proofStages.PrepareStage(ctx, bound, spec, binding)
		if prepareErr != nil || prepared != key {
			finish(false)
		}
		if gap, ok := errors.AsType[*enginehost.UnstartableMergeError](
			prepareErr,
		); ok && binding.Stage == kindTakeMain &&
			prepared == key {
			report.text = gap.Error()
			report.retireMerge = func() error {
				return r.proofStages.InvalidateStage(ctx, bound, activation, gap.Error())
			}
			return report, fmt.Errorf("prepare merge proof: %w", prepareErr)
		}
		if errors.Is(prepareErr, proof.ErrCheckRunning) {
			report.waiting = true
			continue
		}
		if prepareErr != nil {
			return report, fmt.Errorf("prepare %s proof: %w", binding.Stage, prepareErr)
		}
		if prepared != key {
			return report, proof.ErrStale
		}
		if inspectErr := r.inspectBoundStage(ctx, bound, key, binding, obs, &report, finish); inspectErr != nil {
			return report, inspectErr
		}
	}
	return report, nil
}

func (r *Runner) inspectBoundStage(
	ctx context.Context,
	bound proof.RunAuthority,
	key proof.StageKey,
	binding proof.StageBinding,
	obs []proof.Obligation,
	report *compositionReport,
	finish func(bool),
) error {
	rows, inspectErr := r.proofStages.InspectDelivery(ctx, bound, key.Activation)
	if inspectErr != nil {
		finish(false)
		return fmt.Errorf("inspect %s proof: %w", binding.Stage, inspectErr)
	}
	var stage compositionReport
	stage.addStage(key, binding, obs, rows)
	finish(!stage.failed && !stage.waiting)
	report.text += stage.text
	report.failed = report.failed || stage.failed
	report.waiting = report.waiting || stage.waiting
	return nil
}

type compositionObserver interface {
	BeginCompositionCheck(proof.StageKey, proof.StageBinding) func(bool)
}

func (r *Runner) observeComposition(key proof.StageKey, b proof.StageBinding, obs []proof.Obligation) func(bool) {
	observer, ok := r.proofStages.StageService.(compositionObserver)
	if !ok || len(b.Checks) == 0 || !b.AllowsCheckObservers(obs) {
		return func(bool) {}
	}
	return observer.BeginCompositionCheck(key, b)
}

func (report *compositionReport) addStage(
	key proof.StageKey,
	binding proof.StageBinding,
	obs []proof.Obligation,
	rows []proof.StageProgress,
) {
	latest := make(map[string]proof.StageProgress)
	for _, progress := range rows {
		if progress.Key == key && progress.Revision > latest[progress.Obligation].Revision {
			latest[progress.Obligation] = progress
		}
	}
	report.text += "\nProof " + key.Stage + " " + key.Key()
	for _, check := range binding.Checks {
		report.text += "\nProject check " + check.Name + " via required phase " + check.Phase
	}
	matched := false
	for _, ob := range obs {
		if !slices.ContainsFunc(
			ob.Scope.Phases,
			func(phase string) bool { return slices.Contains(binding.Scope.Phases, phase) },
		) {
			continue
		}

		matched = true
		progress := latest[ob.ID]
		delete(latest, ob.ID)
		if ob.Scope.AfterRelease {
			report.text += "\n" + ob.ID + " due after release"
			continue
		}
		if progress.Disposition == proof.Inapplicable &&
			slices.ContainsFunc(
				binding.Checks,
				func(c proof.BoundCheck) bool { return slices.Contains(ob.Scope.Phases, c.Phase) },
			) {
			report.failed = true
			report.text += "\n" + ob.ID + " cannot exclude a required project check"
			continue
		}
		report.addProgress(ob.ID, progress, binding.Scope, ob.Scope)
	}
	if !matched && len(latest) == 0 {
		report.failed = true
		report.text += " missing dispositions for " + strings.Join(binding.Scope.Phases, ", ")
	}
	// The service can also require agreement and independent controls.
	for _, progress := range rows {
		if current, ok := latest[progress.Obligation]; ok && progress.Key == key {
			report.addProgress(progress.Obligation, current, binding.Scope)
			delete(latest, progress.Obligation)
		}
	}
}

func (report *compositionReport) addProgress(id string, progress proof.StageProgress, scopes ...proof.Scope) {
	fresh := false
	for _, scope := range scopes {
		fresh = fresh || scope.Fresh
	}
	report.text += "\n" + id + " "
	if progress.Disposition == proof.Requested || progress.Disposition == proof.Outstanding {
		report.waiting = true
		return
	}
	valid := progress.Resolved()
	if progress.Disposition == proof.Inapplicable {
		valid = progress.AllowsExclusion(scopes...)
	} else {
		valid = valid && (!fresh || progress.RevalidationID == "") &&
			progress.Verdicts.GetExecution().GetOutcome() == v1.ProofRecord_OUTCOME_SUCCEEDED &&
			progress.Verdicts.GetAssertion().GetOutcome() == v1.ProofRecord_OUTCOME_SUCCEEDED
	}
	if !valid {
		report.failed = true
		report.text += "missing or unsuccessful evidence "
	}
	report.text += strings.TrimSpace(
		fmt.Sprintf(
			"%s %s request=%s decision=%s application=%s verdict=%s revalidation=%s",
			progress.Disposition,
			progress.Explanation,
			progress.RequestID,
			progress.DecisionID,
			progress.ApplicationID,
			progress.VerdictID,
			progress.RevalidationID,
		),
	)
}

// Recheck the binding against the actual gate at the pinned base before
// accepting a phase in its place. No resource policy is silently discarded.
func (r *Runner) checkCompositionGates(ctx context.Context, epic store.ChangeRow, binding proof.StageBinding) error {
	if len(binding.Checks) == 0 {
		return nil
	}
	if _, err := epic.ProofStages.Policy(epic.ProofPin); err != nil {
		return fmt.Errorf("composition check policy: %w", err)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	if gateErr := enginehost.ValidateProjectChecks(
		ctx,
		host,
		epic.Repository,
		epic.ProofPin.Base,
		binding.Checks,
	); gateErr != nil {
		return fmt.Errorf("composition gates: %w", gateErr)
	}
	return nil
}
