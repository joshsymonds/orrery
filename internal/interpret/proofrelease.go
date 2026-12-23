package interpret

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/failtext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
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
	PolicyDigest, SelectionDigest                                string
	AfterRelease                                                 bool
}

// ReleasePlan comes from authenticated host discovery. Solutions names the
// exact additional obligations for accepted claims and task witnesses.
type ReleasePlan struct {
	Authority        proof.RunAuthority
	Spec             proof.ActivationSpec
	Solutions        []string
	HasEarlierSteps  bool
	ReadOnController bool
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

// A failed read supplies no verdict. Retry on the existing wake timer. If
// the same read fails again without any progress, give the failure to the
// planner through StopRelease. Never retry a proof refusal as a read.
type releaseReadFailure struct {
	attempt, position, mark int64
	path, failure           string
}

type releaseReadError struct{ error }

func (e releaseReadError) Unwrap() error { return e.error }

func (r *Runner) retryReleaseRead(id string, run store.NodeRun, position int64, err error) bool {
	r.heldMu.Lock()
	last, seen := r.releaseReads[id]
	delete(r.releaseReads, id)
	_, read := errors.AsType[releaseReadError](err)
	_, refused := errors.AsType[proof.ProtocolError](err)
	if !read || refused {
		r.heldMu.Unlock()
		return false
	}
	now := releaseReadFailure{
		attempt:  run.Attempt,
		position: position,
		mark:     run.Mark,
		path:     run.Path,
		failure:  failtext.Normalize(err.Error()),
	}
	if seen && last == now {
		r.heldMu.Unlock()
		return false
	}
	if r.releaseReads == nil {
		r.releaseReads = make(map[string]releaseReadFailure)
	}
	r.releaseReads[id] = now
	r.heldMu.Unlock()
	r.armReadRetry(id)
	return true
}

func (r *Runner) releaseBarrier(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	position int64,
	branch string,
	mode shipmentCheck,
	at time.Time,
) (bool, error) {
	if r.retryPending(epic.ID) {
		return false, nil
	}
	policy, err := r.store.ReleasePolicy(ctx, epic.ID)
	start := ""
	if position > 0 {
		start = act.Items[1]
	}
	switch {
	case err != nil:
		err = releaseReadError{fmt.Errorf("release policy: %w", err)}
	case policy == nil:
		err = proof.ErrUnavailable
	default:
		if position > 0 {
			err = r.shipmentPeers(ctx, epic, position, start, mode)
		}
		if err == nil {
			_, err = r.proveRelease(ctx, epic.ID, act.Run, position, start, branch, policy, true)
		}
		if err == nil && position > 0 {
			err = r.currentPublisher(ctx, epic, position, mode)
		}
	}
	if ctx.Err() != nil {
		return false, fmt.Errorf("release interrupted: %w", ctx.Err())
	}
	if r.retryReleaseRead(epic.ID, act.Run, position, err) {
		return false, nil
	}
	if err == nil {
		return true, nil
	}
	return false, r.refusedSubmission(ctx, epic, act, position, start, mode, at, err)
}

func (r *Runner) refusedSubmission(ctx context.Context, epic store.ChangeRow, act Action, position int64,
	start string, mode shipmentCheck, at time.Time, err error) error {
	if recheckSelection(position, mode, err) {
		if changed, readErr := r.changedSelection(ctx, epic.ID, "", err, at); changed || readErr != nil {
			return readErr
		}
	}
	if correction, ok := errors.AsType[*enginehost.CandidateCorrectionError](err); ok &&
		canReturnCandidate(epic, correction, position, mode, start) {
		if returned, returnErr := r.returnCandidate(ctx, epic, act.Run, correction, at); returned || returnErr != nil {
			return returnErr
		}
	}
	return r.releaseRefusal(ctx, epic, act, position, start, at, err)
}

func canReturnCandidate(epic store.ChangeRow, correction *enginehost.CandidateCorrectionError,
	position int64, mode shipmentCheck, start string,
) bool {
	if mode != authorizeShipment || correction.Change != epic.ID || !epic.DirectAssignment() {
		return false
	}
	if len(epic.ReleaseSteps) == 0 {
		return position == 0 && correction.Candidate == epic.StoredBase
	}
	return position == 1 && correction.Candidate == start
}

// A request for correction still needs the live policy, target and ownership
// checks that precede publication. Stale findings cannot reopen work.
func finalRefusal(verdict error) bool {
	_, correction := errors.AsType[*enginehost.CandidateCorrectionError](verdict)
	return verdict != nil && !errors.Is(verdict, errReleaseUnknown) && !correction
}

func (r *Runner) returnCandidate(ctx context.Context, epic store.ChangeRow, release store.NodeRun,
	request *enginehost.CandidateCorrectionError, at time.Time,
) (bool, error) {
	flow, err := loadFlow(epic)
	if err != nil {
		return false, fmt.Errorf("load correction workflow: %w", err)
	}
	def, ok := replanPlan(flow.Nodes)
	if !ok {
		return false, nil
	}
	path := kinds.ReplanPrefix(release.Path, release.Attempt) + def.ID
	engineer := store.NodeRun{
		Path: path, ID: store.NodeRunID(epic.ID, path, release.Round, "start"),
		Node: def.ID, Kind: store.EngineerRun, Round: release.Round,
	}
	returned, err := r.store.ReturnCandidate(ctx, epic.ID, release, engineer,
		request.Candidate, request.Step, request.Error(), at)
	if err != nil {
		return false, fmt.Errorf("return candidate: %w", err)
	}
	return returned, nil
}

// A hold can interrupt review before the first launch. Check whether
// the selection was withdrawn before parking the publisher. An in-flight
// effect still needs reconciliation.
func recheckSelection(position int64, mode shipmentCheck, err error) bool {
	first := position == 1 && mode == authorizeShipment && !errors.Is(err, proof.ErrCheckRunning)
	return first || position > 0 && errors.Is(err, proof.ErrStale)
}

func (r *Runner) releaseRefusal(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	position int64,
	start string,
	at time.Time,
	err error,
) error {
	why := "release proof: " + err.Error()
	switch {
	case errors.Is(err, proof.ErrCheckRunning):
		// The peer recovery watch wakes this Change on settlement.
		return nil
	case position == 1 && errors.Is(err, errShippingDirection):
		return r.reconsiderShipping(ctx, epic.ID, start, at)
	case errors.Is(err, errReleaseMoved) && (position == 1 || act.Outcome == phaseDone):
		if act.Outcome == phaseDone {
			start = epic.StoredBase
		}
		err = r.staleShipment(ctx, epic, act, start, why, at)
	case errors.Is(err, errReleaseUnknown) && position == 0:
		err = r.store.VerifyRelease(ctx, epic.ID, act.Run.Attempt, why, at)
	default:
		err = r.store.StopRelease(ctx, epic.ID, act.Path, act.Run.Attempt, why, at)
	}
	if err != nil {
		return fmt.Errorf("record proof refusal: %w", err)
	}
	return nil
}

// releaseLaunch runs at every holder launch, including retries after a restart.
// Reconstruct ownership from the immutable work ID, never from step arguments.
func (r *Runner) releaseLaunch(ctx context.Context, check store.NodeCheck) (string, error) {
	if store.IsOrdinaryMergeCheck(check) {
		return "", r.mergeLaunch(ctx, check)
	}
	flow, err := r.store.ReleaseAuthority(ctx, check.Epic, check.Path, true)
	if err != nil {
		return "", fmt.Errorf("launch owner: %w", err)
	}
	for i, step := range flow.Epic.ReleaseSteps {
		position := int64(i + 1)
		if releaseCheckID(flow, position, check.ID) {
			return r.checkReleaseLaunch(ctx, check, flow, position, step)
		}
	}
	return "", proof.ErrStale
}

func (r *Runner) checkReleaseLaunch(
	ctx context.Context,
	check store.NodeCheck,
	flow store.ReleaseAuthority,
	position int64,
	step store.EpicReleaseStep,
) (string, error) {
	argv := releasestep.Argv(step.Kind, step.Params, check.Revision, flow.Epic.Title)
	if !slices.Equal(argv, check.Argv) || check.OnController != onController(step) {
		return "", proof.ErrStale
	}
	// A recovered command cannot replace the policy that authorized it.
	if flow.Epic.ProofStages == nil {
		return "", proof.ErrStale
	}
	if position == 1 && !kinds.ReleaseReviewsHeld(flow.Run, flow.Epic, flow.Releases, check.Revision) {
		return "", proof.ErrStale
	}
	if err := r.shipmentPeers(ctx, flow.Epic, position, check.Revision, launchShipment); err != nil {
		return "", err
	}
	expected, err := r.proveReleaseFrom(ctx, flow, flow.Run, position, check.Revision,
		step.Params.Branch, flow.Epic.ProofStages.Original, false)
	if err != nil {
		return "", err
	}
	if publishErr := r.currentPublisher(ctx, flow.Epic, position, launchShipment); publishErr != nil {
		return "", publishErr
	}
	if step.Kind == releasestep.KindPushMain {
		return expected, nil
	}
	return "", nil
}

func releaseCheckID(flow store.ReleaseAuthority, position int64, id string) bool {
	for k := 0; ; k++ {
		work := store.ReleaseStepRunID(flow.Run, flow.Releases, position, k)
		if work == id {
			return true
		}
		if !slices.Contains(flow.CheckIDs, work) {
			return false
		}
	}
}

func releaseActive(epic store.ChangeRow) bool {
	return epic.Phase == store.PhaseReleasing && !epic.Paused && epic.Parked == "" && epic.SupersededBy == ""
}

func releaseRequest(
	flow store.ReleaseAuthority,
	run store.NodeRun,
	position int64,
	start, branch string,
	policy []byte,
) (ReleaseRequest, error) {
	epic := flow.Epic
	if !releaseActive(epic) {
		return ReleaseRequest{}, proof.ErrStale
	}
	selection, err := flow.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
	if err != nil {
		return ReleaseRequest{}, fmt.Errorf("release selection: %w", err)
	}
	// A held Change may now be building on a prerequisite's release.
	// Use the same agreement identity as the stage service, independently
	// of the live execution base and the remote publication lease.
	if epic.ProofPin == nil {
		return ReleaseRequest{}, proof.ErrUnavailable
	}
	agreement := epic.ProofPin.Base
	if epic.WriterUpgrade != nil {
		agreement = epic.WriterUpgrade.AgreementBase
	}
	if branch != "" && selection.Target != "refs/heads/"+branch ||
		!releasePositionMatches(epic, selection, position, start) {
		return ReleaseRequest{}, proof.ErrStale
	}
	return ReleaseRequest{
		Change:          epic.ID,
		Repository:      epic.Repository,
		Host:            epic.Host,
		Node:            run.Path,
		Attempt:         run.Attempt,
		Round:           run.Round,
		NodeMark:        run.Mark,
		Generation:      store.ReleaseGeneration(flow.Releases, run.Attempt),
		AgreementBase:   agreement,
		ExecutionBase:   epic.StoredBase,
		Tip:             selection.Tip,
		Origin:          selection.Origin,
		Branch:          selection.Target,
		Candidate:       selection.Head,
		PolicyDigest:    fmt.Sprintf("%x", sha256.Sum256(policy)),
		AfterRelease:    position == 0,
		SelectionDigest: selection.Digest,
	}, nil
}

// Position zero is the ending. With no steps the integrated revision is
// both the source of the selection and the revision delivered to the Design.
func releasePositionMatches(epic store.ChangeRow, selection store.ReleaseSelection, position int64, start string) bool {
	count := int64(len(epic.ReleaseSteps))
	if position != 0 {
		return position == selection.Next && position <= count && start == selection.Head
	}
	if selection.Next != count+1 {
		return false
	}
	return count != 0 || selection.Head == epic.StoredBase && selection.Tip == epic.StoredBase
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
	flow, err := r.store.ReleaseAuthority(ctx, id, run.Path, false)
	if err != nil {
		return "", releaseReadError{fmt.Errorf("read release: %w", err)}
	}
	return r.proveReleaseFrom(ctx, flow, run, position, start, branch, policy, drive)
}

func (r *Runner) proveReleaseFrom(
	ctx context.Context,
	flow store.ReleaseAuthority,
	run store.NodeRun,
	position int64,
	start, branch string,
	policy []byte,
	drive bool,
) (string, error) {
	req, err := releaseRequest(flow, run, position, start, branch, policy)
	if err != nil {
		return "", err
	}
	stages, ok := r.proofStages.StageService.(ReleaseStages)
	if !ok {
		return "", proof.ErrUnavailable
	}
	// With no publishing step the ending is the first and only boundary.
	// The candidate still owes every pre-release claim before any later checks.
	var verdict error
	if len(flow.Epic.ReleaseSteps) == 0 {
		before := req
		before.AfterRelease = false
		verdict = CheckReleaseProof(ctx, stages, before, policy, flow.Epic, drive)
	}
	if verdict == nil {
		verdict = CheckReleaseProof(ctx, stages, req, policy, flow.Epic, drive)
	}
	if finalRefusal(verdict) {
		return "", verdict
	}
	expected, err := r.liveRelease(ctx, req, run, position, start, branch)
	if err != nil {
		return "", err
	}
	return expected, verdict
}

// CheckReleaseProof checks every due assertion for the supplied publication.
// The caller still verifies live ownership and the remote target before acting.
func CheckReleaseProof(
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
		return releaseReadError{fmt.Errorf("resolve release: %w", err)}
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
	if finalRefusal(verdict) {
		return verdict
	}
	// No proof work may run between this read and the final ownership check.
	now, err := stages.ResolveRelease(ctx, req)
	if err != nil {
		return releaseReadError{fmt.Errorf("revalidate release: %w", err)}
	}
	current, err := proof.FreezeActivation(now.Spec)
	if err != nil {
		return fmt.Errorf("freeze live release: %w", err)
	}
	if frozen != current || plan.ReadOnController != now.ReadOnController || !slices.Equal(solutions, now.Solutions) ||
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
	flow, err := r.store.ReleaseAuthority(ctx, req.Change, req.Node, false)
	if err != nil {
		return "", releaseReadError{fmt.Errorf("recheck owner: %w", err)}
	}
	if flow.Epic.ProofStages == nil {
		return "", proof.ErrStale
	}
	live, err := releaseRequest(flow, run, position, start, branch, flow.Epic.ProofStages.Original)
	if err != nil || live != req {
		return "", proof.ErrStale
	}
	host, err := r.releaseReadHost(ctx, flow.Epic, position, req)
	if err != nil {
		return "", err
	}
	target, origin, err := r.fetchOrigin(ctx, host, flow.Epic, releaseRef(flow.Epic, "origin"))
	if err != nil {
		return "", releaseReadError{err}
	}
	if target != req.Branch {
		return "", errReleaseMoved
	}
	// Without a publication the reviewed revision is the integrated head.
	// An unrelated push to the same branch changes no publication lease.
	if len(flow.Epic.ReleaseSteps) != 0 && origin != req.Origin {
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

// ReleaseReadsOnController identifies the same checkout for prior evidence,
// merge gate definitions and the final live read. Position zero is the ending.
func ReleaseReadsOnController(epic store.ChangeRow, position int64) bool {
	return position > 1 && storedOnController(epic, position)
}

// The first publication still needs the live Change branch. A later
// controller step runs against the selected immutable commit, including
// while the controller's protocol is ahead of the member it must update.
// The member's private branch need not exist in the controller checkout.
func (r *Runner) releaseReadHost(
	ctx context.Context,
	epic store.ChangeRow,
	position int64,
	req ReleaseRequest,
) (hostexec.Host, error) {
	local := ReleaseReadsOnController(epic, position) && epic.Host != r.controller
	host, err := r.hostFor(epic, local)
	if err != nil {
		return nil, err
	}
	if !local {
		return host, checkReleaseTip(ctx, host, epic, req.Tip)
	}
	resolved, err := gitOutput(ctx, host, req.Repository, "rev-parse", "--verify", req.Candidate+"^{commit}")
	if err != nil {
		return nil, releaseReadError{err}
	}
	if strings.TrimSpace(resolved) != req.Candidate {
		return nil, proof.ErrStale
	}
	return host, nil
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
	var checks []releaseBinding
	for _, binding := range policy.Bindings {
		if binding.Stage != "release" || binding.Scope.AfterRelease != req.AfterRelease {
			continue
		}
		ids, dueErr := releaseObligations(epic, plan, binding)
		if dueErr != nil {
			return dueErr
		}
		check := releaseBinding{
			key: proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate},
			due: ids, binding: binding,
		}
		if checkErr := check.resolve(ctx, stages, plan, drive); checkErr != nil {
			return checkErr
		}
		checks = append(checks, check)
	}
	if len(checks) == 0 {
		if req.AfterRelease && len(plan.Solutions) == 0 {
			return nil
		}
		return proof.ErrNotFound
	}
	rows, err := stages.InspectDelivery(ctx, plan.Authority, activation)
	if err != nil {
		return fmt.Errorf("inspect release: %w", err)
	}
	for _, check := range checks {
		verdictErr := check.verdicts(rows, req, epic.ProofPin.Effective.Obligations, plan.Solutions)
		if verdictErr != nil {
			return verdictErr
		}
	}
	return nil
}

// Earlier verdicts keep their own keys. A result filed for the current action
// always takes precedence, even when it is incomplete or negative.
type releaseBinding struct {
	key     proof.StageKey
	binding proof.StageBinding
	due     []string
	earlier map[string]proof.StageProgress
}

type releaseEvidenceReader interface {
	ReleaseEvidence(
		context.Context, ReleasePlan, proof.StageKey, []string, bool,
	) (map[string]proof.StageProgress, error)
}

func (b *releaseBinding) resolve(ctx context.Context, stages ReleaseStages, plan ReleasePlan, drive bool) error {
	auth := plan.Authority
	if b.binding.Scope.AfterRelease || b.binding.Scope.Fresh {
		auth.Fresh = true
		auth.FreshnessID = b.key.Key()
	}
	if drive {
		prepared, err := stages.PrepareStage(ctx, auth, plan.Spec, b.binding)
		if err != nil {
			return fmt.Errorf("prepare release: %w", err)
		}
		if prepared != b.key {
			return proof.ErrStale
		}
	}
	if reader, ok := stages.(releaseEvidenceReader); ok && plan.HasEarlierSteps && !auth.Fresh && !auth.Independent {
		previous, err := reader.ReleaseEvidence(ctx, plan, b.key, b.due, drive)
		if err != nil {
			return fmt.Errorf("resolve release evidence: %w", err)
		}
		b.earlier = previous
	}
	if !drive {
		return nil
	}
	remaining := slices.DeleteFunc(slices.Clone(b.due), func(id string) bool { return b.earlier[id].Resolved() })
	if len(remaining) > 0 {
		if err := stages.ProveRelease(ctx, auth, b.key, remaining); err != nil {
			return fmt.Errorf("prove release: %w", err)
		}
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

func (b *releaseBinding) verdicts(
	rows []proof.StageProgress,
	req ReleaseRequest,
	obs []proof.Obligation,
	solutions []string,
) error {
	current, err := b.currentReleaseProofs(rows)
	if err != nil {
		return err
	}
	var unknown error
	for id, progress := range current {
		if !progress.Resolved() {
			return fmt.Errorf("%s: %w", id, proof.ErrUnavailable)
		}
		if progress.Disposition == proof.Inapplicable {
			if slices.Contains(solutions, id) || !slices.ContainsFunc(obs, func(ob proof.Obligation) bool {
				return ob.ID == id && progress.AllowsExclusion(b.binding.Scope, ob.Scope)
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

func (b *releaseBinding) currentReleaseProofs(rows []proof.StageProgress) (map[string]proof.StageProgress, error) {
	current := map[string]proof.StageProgress{}
	for _, progress := range rows {
		if progress.Key != b.key {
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
	for _, id := range b.due {
		if _, found := current[id]; !found {
			current[id] = b.earlier[id]
		}
		if !current[id].Resolved() {
			return nil, fmt.Errorf("%s: %w", id, proof.ErrNotFound)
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
	if len(verdicts.Execution.Uncertainties)+len(verdicts.Assertion.Uncertainties) > 0 {
		return fmt.Errorf("%s has unresolved proof uncertainties: %w", id, proof.ErrUnavailable)
	}
	return nil
}
