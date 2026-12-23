package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

var errMergeChecking = errors.New("waiting for the release merge check")

// The release selection does not exist yet when we check the merge. Use the
// agreement that will authorize it, omitting only later proof and publication
// progress. A new Director, policy, plan or target cannot inherit this gate.
type mergeAgreement interface {
	MergeAgreement(context.Context, store.ChangeRow) (proof.ActivationSpec, error)
}

func (r *Runner) mergeAgreement(ctx context.Context, epic store.ChangeRow) (proof.ActivationSpec, error) {
	service, ok := r.proofStages.StageService.(mergeAgreement)
	if !ok {
		return proof.ActivationSpec{}, proof.ErrUnavailable
	}
	spec, err := service.MergeAgreement(ctx, epic)
	if err != nil {
		return spec, fmt.Errorf("read release agreement: %w", err)
	}
	return spec, nil
}

// A review's frozen activation and the current Change must still have the
// same execution, policy and publication authority.
func mergeAuthorized(epic store.ChangeRow, spec proof.ActivationSpec) bool {
	return releaseActive(epic) && epic.ProofPin != nil && epic.ProofStages != nil &&
		spec.Change == epic.ID && spec.Host == epic.Host && spec.Repository == epic.Repository &&
		spec.ExecutionBase == epic.StoredBase && spec.AgreementBase == epic.ProofPin.Base &&
		spec.Authority == epic.ProofPin.Authority && spec.DeclarationDigest == epic.ProofPin.SHA256 &&
		spec.PolicyDigest == epic.ProofStages.SHA256
}

func mergePrepared(run store.NodeRun, spec proof.ActivationSpec) bool {
	result, err := kinds.ParseReleaseResult(run.Result)
	return err == nil && result.Error == "" && result.Origin != "" && result.Candidate == "" &&
		result.Tip != "" && spec.ExecutionBase == result.Tip && spec.TargetRef != "" &&
		strings.TrimPrefix(result.Branch, "refs/heads/") == strings.TrimPrefix(spec.TargetRef, "refs/heads/")
}

func mergeReturn(
	row store.StepRow,
	run store.NodeRun,
	head string,
	spec proof.ActivationSpec,
) (integratorReturn, error) {
	if !mergePrepared(run, spec) || row.Epic != spec.Change || row.Task != run.Path ||
		row.Revision != spec.ExecutionBase ||
		row.End != releaseDone {
		return integratorReturn{}, proof.ErrStale
	}
	ret, err := storedIntegratorReturn(row)
	if err != nil || ret.Status != releaseDone || head == "" || ret.Commit != head {
		return integratorReturn{}, proof.ErrStale
	}
	return ret, nil
}

// mergeChecks derives every request from the pinned Done gates and the stored
// return. Neither a command string nor a claimed result supplies an invocation.
func mergeChecks(
	flow store.EpicFlow,
	run store.NodeRun,
	head string,
	spec proof.ActivationSpec,
	gates []resolvedGate,
) ([]store.NodeCheck, error) {
	epic := flow.Epic
	step := kinds.IntegratorStepID(run, flow.Releases)
	if !mergeAuthorized(epic, spec) {
		return nil, proof.ErrStale
	}
	selected, err := mergeGateChoices(flow, run, head, spec, doneGatesOf(gates))
	if err != nil {
		return nil, err
	}
	checks := make([]store.NodeCheck, 0, len(selected))
	for i, choice := range selected {
		if !choice.Run {
			continue
		}
		gate := gates[i].gate
		scope, marshalErr := json.Marshal(
			[]any{"merge-gate-v1", epic.ID, epic.Host, epic.Repository, epic.Base, epic.StoredBase,
				run.Path, run.Round, run.Mark, run.Result, head, choice.Gate, gate,
				spec.Design, spec.Snapshot, spec.Actor, spec.Authority, spec.Original, spec.Effective, spec.Authorized,
				spec.AgreementBase, spec.TargetRef, spec.DeclarationDigest, spec.PolicyDigest},
		)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode merge gate: %w", marshalErr)
		}
		checks = append(checks, store.NodeCheck{
			ID:       store.NodeWorkID(step, run.Attempt, string(scope)),
			Epic:     epic.ID,
			Path:     store.OrdinaryMergePath(step),
			Revision: head,
			Gate:     choice.Gate,
			Argv:     gate.Argv,
			Limit:    int64(gate.Limit / time.Second),
			Needs:    gateNeeds(gate.Needs),
		})
	}
	return checks, nil
}

// Pass the reason to the release state machine so recovery sees a durable stop.
type mergeOutcome struct {
	missing *store.NodeCheck
	reason  string
	refused *store.NodeCheck // only an admitted failure under the current agreement
}

func mergeStop(stage string, reason error) (mergeOutcome, error) {
	return mergeOutcome{reason: fmt.Sprintf("Release stopped at merge %s: %v", stage, reason)}, nil
}

// Drive one missing gate at a time. The next decision reads the durable check,
// including on restart. A failed, lost or mismatched run is never resubmitted.
func (r *Runner) checkMerge(
	ctx context.Context, flow store.EpicFlow, run store.NodeRun, head string, gates []resolvedGate,
) (string, error) {
	out, err := r.driveMerge(ctx, flow, run, head, gates)
	return out.reason, err
}

func (r *Runner) driveMerge(
	ctx context.Context,
	flow store.EpicFlow,
	run store.NodeRun,
	head string,
	gates []resolvedGate,
) (mergeOutcome, error) {
	out, err := r.inspectMerge(ctx, flow, run, head, gates)
	if err != nil || out.missing == nil {
		return out, err
	}
	check := *out.missing
	if flow.Epic.RemoteOnly() {
		return mergeOutcome{
			reason: "Release stopped before admission. A remote-only gate requires a runner that can attest the merge checkout.",
		}, nil
	}
	if r.checks == nil {
		return mergeOutcome{}, missingService("check")
	}
	if _, err = r.checks.Run(ctx, check); err != nil {
		return mergeOutcome{}, fmt.Errorf("run merge gate %s: %w", check.Gate, err)
	}
	return mergeOutcome{}, errMergeChecking
}

// Reading another Change's verdict must never start its gate.
func (r *Runner) inspectMerge(
	ctx context.Context, flow store.EpicFlow, run store.NodeRun, head string, gates []resolvedGate,
) (mergeOutcome, error) {
	if !mergePending(flow, run) {
		return mergeOutcome{reason: "Release stopped because the merge is no longer authorized."}, nil
	}
	spec, err := r.mergeAgreement(ctx, flow.Epic)
	if errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrUnavailable) || errors.Is(err, proof.ErrForbidden) {
		return mergeStop("authority", err)
	}
	if err != nil {
		return mergeOutcome{}, fmt.Errorf("merge authority: %w", err)
	}
	checks, selectionErr := mergeChecks(flow, run, head, spec, gates)
	if selectionErr != nil {
		return mergeStop("selection", selectionErr)
	}
	for _, check := range checks {
		_, readErr := flow.MergeReceipt(check)
		if errors.Is(readErr, store.ErrNoNodeCheck) {
			return mergeOutcome{missing: &check}, nil
		}
		if readErr != nil {
			return failedMergeReceipt(flow.Checks, check, readErr), nil
		}
	}
	return mergeOutcome{}, nil
}

// Only a completed admitted failure of this exact request may be shared.
// A missing grant or changed request stops its owner separately.
func failedMergeReceipt(checks []store.NodeCheck, want store.NodeCheck, err error) mergeOutcome {
	out := mergeOutcome{
		reason: fmt.Sprintf("Release stopped at Done gate %s on merge %s: %v", want.Gate, want.Revision, err),
	}
	if errors.Is(err, proof.ErrInvalid) {
		for i := range checks {
			if checks[i].ID == want.ID {
				out.refused = &checks[i]
				break
			}
		}
	}
	return out
}

// MergeGateEvidence rederives the exact checks at review and publication. It
// only reads evidence, including when a previous judgment is being recovered.
func MergeGateEvidence(
	ctx context.Context,
	hosts hostexec.Hosts,
	flow store.EpicFlow,
	run store.NodeRun,
	spec proof.ActivationSpec,
) ([]store.NodeCheck, error) {
	selection, err := flow.ReleaseSelection(spec.Node, spec.Attempt, spec.Round, spec.Generation)
	if err != nil || selection.Digest != spec.InputDigest || selection.Head != spec.Candidate ||
		!slices.Contains(flow.Runs, run) || run.Path != spec.Node || run.Attempt != spec.Attempt {
		return nil, proof.ErrStale
	}
	original, _, ok := kinds.IntegratorPrepare(run, selection)
	if !ok {
		return nil, proof.ErrStale
	}
	var gates []resolvedGate
	if len(flow.Epic.DoneGates) > 0 {
		if hosts == nil {
			return nil, proof.ErrUnavailable
		}
		host, hostErr := hosts.Host(flow.Epic.Host)
		if hostErr != nil {
			return nil, fmt.Errorf("release gate host: %w", hostErr)
		}
		gates = resolveGatesOn(ctx, host, nil, flow.Epic)
	}
	checks, err := mergeChecks(flow, original, selection.Candidate, spec, gates)
	if err != nil {
		return nil, err
	}
	for i, want := range checks {
		got, readErr := flow.MergeReceipt(want)
		if readErr != nil {
			return nil, fmt.Errorf("merge gate %s: %w: %w", want.Gate, proof.ErrUnavailable, readErr)
		}
		checks[i] = got
	}
	return checks, nil
}

// Only an unsettled round of the live attempt can request or accept a check.
func mergePending(flow store.EpicFlow, run store.NodeRun) bool {
	if !releaseActive(flow.Epic) || run.Kind != kindRelease || run.State != store.NodeRunning ||
		!slices.Contains(flow.Runs, run) {
		return false
	}
	position := store.ReleaseIntegratorPosition(store.ReleaseGeneration(flow.Releases, run.Attempt))
	return !slices.ContainsFunc(flow.Releases, func(rec store.ReleaseRun) bool {
		return rec.Attempt == run.Attempt && (rec.Part == store.ReleasePartStop ||
			rec.Part == store.ReleasePartIntegrator && rec.Position == position)
	})
}

// mergeLaunch runs after grant waits. Rebuild from live ownership even when
// the queued check was recovered from a previous controller.
func (r *Runner) mergeLaunch(ctx context.Context, check store.NodeCheck) error {
	flow, flowErr := r.store.EpicFlow(ctx, check.Epic)
	if flowErr != nil {
		return fmt.Errorf("merge gate owner: %w", flowErr)
	}
	if flow.Epic.Paused {
		return fmt.Errorf("merge gate did not launch because the Change was paused: %w", proof.ErrStale)
	}
	if !slices.ContainsFunc(flow.Checks, func(c store.NodeCheck) bool {
		return c.State == store.NodeRunning && c.MatchesMergeGate(check)
	}) {
		return proof.ErrStale
	}
	for _, run := range flow.Runs {
		if run.Kind != kindRelease ||
			store.OrdinaryMergePath(kinds.IntegratorStepID(run, flow.Releases)) != check.Path ||
			!mergePending(flow, run) {
			continue
		}
		spec, err := r.mergeAgreement(ctx, flow.Epic)
		if err != nil {
			return err
		}
		checks, err := mergeChecks(flow, run, check.Revision, spec, r.resolveDoneGates(ctx, flow.Epic))
		if err != nil {
			return err
		}
		if slices.ContainsFunc(checks, check.MatchesMergeGate) {
			return nil
		}
	}
	return proof.ErrStale
}

// A mechanical merge has no agent return or proposed skips. Settle the
// pinned project gates with the same default for every unselected gate.
func mergeGateChoices(
	flow store.EpicFlow,
	run store.NodeRun,
	head string,
	spec proof.ActivationSpec,
	done []kinds.DoneGate,
) ([]kinds.GateChoice, error) {
	result, err := kinds.ParseReleaseResult(run.Result)
	if err != nil {
		return nil, proof.ErrStale
	}
	if result.Shipment != "" {
		if !shipmentMerge(flow, run, spec, result, head) {
			return nil, proof.ErrStale
		}
		selected, _ := kinds.SettleGates(done, nil)
		for i := range selected {
			selected[i].Reason = "Check the interaction on the combined commit."
		}
		if refused := kinds.GateChoiceFailures(done, selected); len(refused) > 0 {
			return nil, fmt.Errorf("%s: %w", strings.Join(refused, "; "), proof.ErrStale)
		}
		return selected, nil
	}
	row, err := stepIn(flow, kinds.IntegratorStepID(run, flow.Releases))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", proof.ErrUnavailable, err)
	}
	ret, err := mergeReturn(row, run, head, spec)
	if err != nil {
		return nil, err
	}
	if refused := kinds.GateChoiceFailures(done, ret.Gates); len(refused) > 0 {
		return nil, fmt.Errorf("%s: %w", strings.Join(refused, "; "), proof.ErrStale)
	}
	selected, _ := kinds.SettleGates(done, ret.Gates)
	return selected, nil
}

func shipmentMerge(
	flow store.EpicFlow,
	run store.NodeRun,
	spec proof.ActivationSpec,
	result kinds.ReleaseResult,
	head string,
) bool {
	d, err := store.LastShipping(flow.Releases)
	return err == nil && d.ID == result.Shipment && d.State == store.ShippingSelected && len(d.Members) > 1 &&
		slices.Contains(
			d.Members,
			flow.Epic.ID,
		) && result.Combined == head && d.Origin == result.Origin && d.Branch == result.Branch && mergePrepared(run, spec)
}
