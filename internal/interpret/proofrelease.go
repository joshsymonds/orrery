package interpret

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// ReleaseRequest keeps the integration parents separate from both agreement
// bases and from the actual head a publishing step will use.
type ReleaseRequest struct {
	Change, Repository, Host, Node                               string
	Attempt, Round, Generation, NodeMark                         int64
	AgreementBase, ExecutionBase, Tip, Origin, Branch, Candidate string
	PolicyDigest                                                 string
	AfterRelease                                                 bool
}

// ReleasePlan comes from authenticated host discovery. Solutions names the
// exact additional obligations for accepted claims and task witnesses.
type ReleasePlan struct {
	Authority proof.RunAuthority
	Spec      proof.ActivationSpec
	Solutions []string
}

// ReleaseStages is the release adapter on the shared lifecycle service.
// ResolveRelease reads live authority, policy and physical inputs without
// launching work. ProveRelease drives selection, scheduling and review for
// this receiver, returning only once the ledger can be inspected.
type ReleaseStages interface {
	proof.StageService
	ResolveRelease(context.Context, ReleaseRequest) (ReleasePlan, error)
	ProveRelease(context.Context, proof.RunAuthority, proof.StageKey, []string) error
}

var (
	errReleaseUnknown = errors.New("after-release proof undetermined")
	errReleaseMoved   = errors.New("release target moved")
)

func (r *Runner) releaseBarrier(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	position int64,
	branch string,
	at time.Time,
) (bool, error) {
	policy, err := r.store.ReleasePolicy(ctx, epic.ID)
	if err != nil {
		return false, fmt.Errorf("release policy: %w", err)
	}
	if policy == nil {
		return true, nil
	}
	start := ""
	if position > 0 {
		start = act.Items[1]
	}
	_, err = r.proveRelease(ctx, epic.ID, act.Run, position, start, branch, policy, true)
	if err == nil {
		return true, nil
	}
	why := "release proof: " + err.Error()
	switch {
	case errors.Is(err, errReleaseMoved) && position == 1:
		err = r.store.MarkCandidateStale(ctx, epic.ID, act.Path, act.Run.Attempt, start, why, at)
	case errors.Is(err, errReleaseUnknown) && position == 0:
		err = r.store.VerifyRelease(ctx, epic.ID, act.Run.Attempt, why, at)
	default:
		err = r.store.StopRelease(ctx, epic.ID, act.Path, act.Run.Attempt, why, at)
	}
	if err != nil {
		return false, fmt.Errorf("record proof refusal: %w", err)
	}
	return false, nil
}

// releaseLaunch runs at every holder launch, including retries after a restart.
// Reconstruct ownership from the immutable work ID, never from step arguments.
func (r *Runner) releaseLaunch(ctx context.Context, check store.NodeCheck) (string, error) {
	policy, err := r.store.ReleasePolicy(ctx, check.Epic)
	if err != nil {
		return "", fmt.Errorf("launch policy: %w", err)
	}
	if policy == nil {
		return "", nil
	}
	flow, err := r.store.EpicFlow(ctx, check.Epic)
	if err != nil {
		return "", fmt.Errorf("launch owner: %w", err)
	}
	for _, run := range flow.Runs {
		if run.Path != check.Path || run.Kind != kindRelease {
			continue
		}
		for i, step := range flow.Epic.ReleaseSteps {
			position := int64(i + 1)
			if !releaseCheckID(flow, run, position, check.ID) {
				continue
			}
			return r.checkReleaseLaunch(ctx, check, run, position, step, flow.Epic.Title, policy)
		}
	}
	return "", proof.ErrStale
}

func (r *Runner) checkReleaseLaunch(
	ctx context.Context,
	check store.NodeCheck,
	run store.NodeRun,
	position int64,
	step store.EpicReleaseStep,
	title string,
	policy []byte,
) (string, error) {
	argv := releasestep.Argv(step.Kind, step.Params, check.Revision, title)
	if !slices.Equal(argv, check.Argv) || check.OnController != onController(step) {
		return "", proof.ErrStale
	}
	expected, err := r.proveRelease(
		ctx,
		check.Epic,
		run,
		position,
		check.Revision,
		step.Params.Branch,
		policy,
		false,
	)
	if err != nil {
		return "", err
	}
	if step.Kind == releasestep.KindPushMain {
		return expected, nil
	}
	return "", nil
}

func releaseCheckID(flow store.EpicFlow, run store.NodeRun, position int64, id string) bool {
	for k := 0; ; k++ {
		work := store.ReleaseStepRunID(run, flow.Releases, position, k)
		if work == id {
			return true
		}
		if !slices.ContainsFunc(flow.Checks, func(c store.NodeCheck) bool { return c.ID == work }) {
			return false
		}
	}
}

func releaseRequest(
	flow store.EpicFlow,
	run store.NodeRun,
	position int64,
	start, branch string,
	policy []byte,
) (ReleaseRequest, error) {
	epic := flow.Epic
	live := slices.ContainsFunc(flow.Runs, func(n store.NodeRun) bool {
		return n.Path == run.Path && n.Kind == kindRelease && n.State == store.NodeRunning &&
			n.Attempt == run.Attempt &&
			n.Round == run.Round && n.Mark == run.Mark
	})
	if !live || epic.Phase != store.PhaseReleasing || epic.Paused || epic.Parked != "" || epic.SupersededBy != "" {
		return ReleaseRequest{}, proof.ErrStale
	}
	candidate, origin, target, err := releaseSelection(flow.Releases, run.Attempt, branch)
	if err != nil {
		return ReleaseRequest{}, err
	}
	head, err := publishingHead(flow, candidate.Head, position, start)
	if err != nil {
		return ReleaseRequest{}, err
	}
	return ReleaseRequest{
		Change:        epic.ID,
		Repository:    epic.Repository,
		Host:          epic.Host,
		Node:          run.Path,
		Attempt:       run.Attempt,
		Round:         run.Round,
		NodeMark:      run.Mark,
		Generation:    store.ReleaseGeneration(flow.Releases, run.Attempt),
		AgreementBase: epic.Base,
		ExecutionBase: epic.StoredBase,
		Tip:           candidate.Start,
		Origin:        origin,
		Branch:        target,
		Candidate:     head,
		PolicyDigest:  fmt.Sprintf("%x", sha256.Sum256(policy)),
		AfterRelease:  position == 0,
	}, nil
}

func releaseSelection(runs []store.ReleaseRun, attempt int64, branch string) (store.ReleaseRun, string, string, error) {
	since := store.LastReplan(runs)
	var candidate store.ReleaseRun
	for _, row := range runs {
		if row.Part == store.ReleasePartCandidate && row.Passed && row.Attempt > since {
			candidate = row
		}
		if row.Part == store.ReleasePartStop && row.Attempt == attempt {
			return store.ReleaseRun{}, "", "", proof.ErrStale
		}
	}
	if kinds.CandidateStale(attempt, candidate, runs) {
		return store.ReleaseRun{}, "", "", proof.ErrStale
	}
	_, selection, _ := strings.Cut(candidate.Evidence, " ")
	origin, target, found := strings.Cut(selection, " ")
	if !found || origin == "" || target == "" || candidate.Start == "" || candidate.Head == "" ||
		branch != "" && target != "refs/heads/"+branch {
		return store.ReleaseRun{}, "", "", proof.ErrStale
	}
	return candidate, origin, target, nil
}

func publishingHead(flow store.EpicFlow, head string, position int64, start string) (string, error) {
	since := store.LastReplan(flow.Releases)
	for i := range flow.Epic.ReleaseSteps {
		pos := int64(i + 1)
		passed := slices.IndexFunc(flow.Releases, func(row store.ReleaseRun) bool {
			return row.Part == store.ReleasePartStep && row.Position == pos && row.Attempt > since && row.Passed
		})
		if pos == position {
			if passed >= 0 || head != start {
				return "", proof.ErrStale
			}
			break
		}
		if passed < 0 {
			return "", proof.ErrStale
		}
		head = flow.Releases[passed].Head
	}
	if head == "" || position > int64(len(flow.Epic.ReleaseSteps)) {
		return "", proof.ErrStale
	}
	return head, nil
}

func (r *Runner) proveRelease(
	ctx context.Context,
	id string,
	run store.NodeRun,
	position int64,
	start, branch string,
	policy []byte,
	drive bool,
) (string, error) {
	flow, err := r.store.EpicFlow(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read release: %w", err)
	}
	req, err := releaseRequest(flow, run, position, start, branch, policy)
	if err != nil {
		return "", err
	}
	stages, ok := r.proofStages.StageService.(ReleaseStages)
	if !ok {
		return "", proof.ErrUnavailable
	}
	verdict := evaluateRelease(ctx, stages, req, policy, flow.Epic, drive)
	if verdict != nil && !errors.Is(verdict, errReleaseUnknown) {
		return "", verdict
	}
	expected, err := r.liveRelease(ctx, req, run, position, start, branch)
	if err != nil {
		return "", err
	}
	return expected, verdict
}

func evaluateRelease(
	ctx context.Context,
	stages ReleaseStages,
	req ReleaseRequest,
	policy []byte,
	epic store.ChangeRow,
	drive bool,
) error {
	bindings, err := proof.ParseStagePolicy(policy)
	if err != nil {
		return fmt.Errorf("release bindings: %w", err)
	}
	plan, err := stages.ResolveRelease(ctx, req)
	if err != nil {
		return fmt.Errorf("resolve release: %w", err)
	}
	if planErr := checkReleasePlan(req, plan); planErr != nil {
		return planErr
	}
	frozen, err := proof.FreezeActivation(plan.Spec)
	if err != nil {
		return fmt.Errorf("freeze release: %w", err)
	}
	solutions := slices.Clone(plan.Solutions)
	verdict := runReleaseStages(ctx, stages, epic, bindings, req, plan, drive)
	if verdict != nil && !errors.Is(verdict, errReleaseUnknown) {
		return verdict
	}
	// No proof work may run between this read and the final ownership check.
	now, err := stages.ResolveRelease(ctx, req)
	if err != nil {
		return fmt.Errorf("revalidate release: %w", err)
	}
	current, err := proof.FreezeActivation(now.Spec)
	if err != nil {
		return fmt.Errorf("freeze live release: %w", err)
	}
	if frozen != current || !slices.Equal(solutions, now.Solutions) ||
		plan.Authority.Access.Principal != now.Authority.Access.Principal {
		return proof.ErrStale
	}
	return verdict
}

func (r *Runner) liveRelease(
	ctx context.Context,
	req ReleaseRequest,
	run store.NodeRun,
	position int64,
	start, branch string,
) (string, error) {
	policy, err := r.store.ReleasePolicy(ctx, req.Change)
	if err != nil {
		return "", fmt.Errorf("recheck policy: %w", err)
	}
	flow, err := r.store.EpicFlow(ctx, req.Change)
	if err != nil {
		return "", fmt.Errorf("recheck owner: %w", err)
	}
	live, err := releaseRequest(flow, run, position, start, branch, policy)
	if err != nil || live != req {
		return "", proof.ErrStale
	}
	host, err := r.hostOf(flow.Epic)
	if err != nil {
		return "", err
	}
	tip, ok, err := build.BranchTip(ctx, host, req.Repository, req.Change)
	if err != nil {
		return "", fmt.Errorf("release tip: %w", err)
	}
	if !ok || tip != req.Tip {
		return "", proof.ErrStale
	}
	target, origin, err := r.fetchOrigin(ctx, host, flow.Epic, releaseRef(flow.Epic, "origin"))
	if err != nil {
		return "", err
	}
	if target != req.Branch {
		return "", errReleaseMoved
	}
	if origin != req.Origin {
		// A completed push can be replayed as a no-op. Later steps can
		// observe the published candidate or a descendant of it.
		held, checkErr := isAncestor(ctx, host, req.Repository, req.Candidate, origin)
		if checkErr != nil {
			return "", checkErr
		}
		if !held {
			return "", errReleaseMoved
		}
	}
	return req.Origin, nil
}

func checkReleasePlan(req ReleaseRequest, progress ReleasePlan) error {
	spec := progress.Spec
	if spec.PolicyDigest != req.PolicyDigest || spec.InputDigest == "" || spec.ResolutionDigest == "" ||
		spec.DeclarationDigest == "" {
		return proof.ErrStale
	}
	if strings.TrimPrefix(spec.TargetRef, "refs/heads/") != strings.TrimPrefix(req.Branch, "refs/heads/") ||
		spec.Actor == "" || spec.Actor != progress.Authority.Access.Principal.ID {
		return proof.ErrStale
	}
	return checkReleaseIdentity(req, spec)
}

func checkReleaseIdentity(req ReleaseRequest, spec proof.ActivationSpec) error {
	if spec.Change != req.Change || spec.Repository != req.Repository || spec.Host != req.Host ||
		spec.Node != req.Node ||
		spec.Attempt != req.Attempt || spec.Round != req.Round ||
		spec.Generation != req.NodeMark ||
		spec.AgreementBase != req.AgreementBase ||
		spec.ExecutionBase != req.ExecutionBase ||
		spec.Candidate != req.Candidate {
		return proof.ErrStale
	}
	return nil
}

func runReleaseStages(
	ctx context.Context,
	stages ReleaseStages,
	epic store.ChangeRow,
	policy proof.StagePolicy,
	req ReleaseRequest,
	plan ReleasePlan,
	drive bool,
) error {
	// Even a fast-forward to the same head can have new integration parents.
	basis := fmt.Sprintf("%d\x00%s\x00%s\x00%s", req.Generation, req.Tip, req.Origin, plan.Spec.ResolutionDigest)
	plan.Spec.ResolutionDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(basis)))
	activation, err := proof.FreezeActivation(plan.Spec)
	if err != nil {
		return fmt.Errorf("release identity: %w", err)
	}
	var keys []proof.StageKey
	var due [][]string
	var scopes []proof.Scope
	for _, binding := range policy.Bindings {
		if binding.Stage != "release" || binding.Scope.AfterRelease != req.AfterRelease {
			continue
		}
		ids, dueErr := releaseObligations(epic, plan, binding)
		if dueErr != nil {
			return dueErr
		}
		key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
		if drive {
			if driveErr := driveReleaseBinding(ctx, stages, plan, binding, key, ids); driveErr != nil {
				return driveErr
			}
		}
		keys = append(keys, key)
		due = append(due, ids)
		scopes = append(scopes, binding.Scope)
	}
	if len(keys) == 0 {
		if req.AfterRelease && len(plan.Solutions) == 0 {
			return nil
		}
		return proof.ErrNotFound
	}
	rows, err := stages.InspectDelivery(ctx, plan.Authority, activation)
	if err != nil {
		return fmt.Errorf("inspect release: %w", err)
	}
	for i, key := range keys {
		if verdictErr := releaseVerdicts(
			key,
			due[i],
			rows,
			req,
			scopes[i],
			epic.ProofPin.Effective.Obligations,
			plan.Solutions,
		); verdictErr != nil {
			return verdictErr
		}
	}
	return nil
}

func driveReleaseBinding(
	ctx context.Context,
	stages ReleaseStages,
	plan ReleasePlan,
	binding proof.StageBinding,
	key proof.StageKey,
	ids []string,
) error {
	auth := plan.Authority
	if binding.Scope.AfterRelease || binding.Scope.Fresh {
		auth.Fresh = true
		auth.FreshnessID = key.Key()
	}
	prepared, err := stages.PrepareStage(ctx, auth, plan.Spec, binding)
	if err != nil {
		return fmt.Errorf("prepare release: %w", err)
	}
	if prepared != key {
		return proof.ErrStale
	}
	if err = stages.ProveRelease(ctx, auth, key, slices.Clone(ids)); err != nil {
		return fmt.Errorf("prove release: %w", err)
	}
	return nil
}

func releaseObligations(epic store.ChangeRow, plan ReleasePlan, binding proof.StageBinding) ([]string, error) {
	ids := slices.Clone(plan.Solutions)
	if epic.ProofPin == nil || epic.ProofPin.SHA256 != plan.Spec.DeclarationDigest {
		return nil, proof.ErrStale
	}
	for _, obligation := range epic.ProofPin.Effective.Obligations {
		if slices.ContainsFunc(
			obligation.Scope.Phases,
			func(phase string) bool { return slices.Contains(binding.Scope.Phases, phase) },
		) {
			if !slices.Contains(ids, obligation.ID) {
				ids = append(ids, obligation.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, proof.ErrNotFound
	}
	return ids, nil
}

func releaseVerdicts(
	key proof.StageKey,
	due []string,
	rows []proof.StageProgress,
	req ReleaseRequest,
	scope proof.Scope,
	obs []proof.Obligation,
	solutions []string,
) error {
	current, err := currentReleaseProofs(key, rows)
	if err != nil {
		return err
	}
	for _, id := range due {
		if !current[id].Resolved() {
			return fmt.Errorf("%s: %w", id, proof.ErrNotFound)
		}
	}
	var unknown error
	for id, progress := range current {
		if !progress.Resolved() {
			return fmt.Errorf("%s: %w", id, proof.ErrUnavailable)
		}
		if progress.Disposition == proof.Inapplicable {
			if slices.Contains(solutions, id) || !slices.ContainsFunc(obs, func(ob proof.Obligation) bool {
				return ob.ID == id && progress.AllowsExclusion(scope, ob.Scope)
			}) {
				return fmt.Errorf("%s exclusion: %w", id, proof.ErrUnavailable)
			}
			continue
		}
		if verdictErr := releaseVerdict(id, progress.Verdicts, req); verdictErr != nil {
			if !errors.Is(verdictErr, errReleaseUnknown) {
				return verdictErr
			}
			unknown = verdictErr
		}
	}
	return unknown
}

func currentReleaseProofs(key proof.StageKey, rows []proof.StageProgress) (map[string]proof.StageProgress, error) {
	current := map[string]proof.StageProgress{}
	for _, progress := range rows {
		if progress.Key != key {
			continue
		}
		prior, ok := current[progress.Obligation]
		if ok && progress.Revision == prior.Revision {
			return nil, proof.ErrConflict
		}
		if !ok || progress.Revision > prior.Revision {
			current[progress.Obligation] = progress
		}
	}
	return current, nil
}

func releaseVerdict(id string, verdicts *v1.ProofRecord_Verdicts, req ReleaseRequest) error {
	receiver := verdicts.GetReceiver()
	if receiver.GetScope().GetCandidate() != req.Candidate || receiver.GetScope().GetChange() != req.Change ||
		receiver.GetObligation() != id {
		return proof.ErrStale
	}
	execution := verdicts.GetExecution().GetOutcome()
	assertion := verdicts.GetAssertion().GetOutcome()
	if req.AfterRelease && execution == v1.ProofRecord_OUTCOME_SUCCEEDED &&
		assertion == v1.ProofRecord_OUTCOME_UNKNOWN {
		return fmt.Errorf("%s: %w", id, errReleaseUnknown)
	}
	if execution != v1.ProofRecord_OUTCOME_SUCCEEDED || assertion != v1.ProofRecord_OUTCOME_SUCCEEDED {
		return fmt.Errorf("%s execution %s assertion %s: %w", id, execution, assertion, proof.ErrInvalid)
	}
	return nil
}
