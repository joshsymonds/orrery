package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryEvidence reads the retained baseline and candidate evidence of one Change.
type ordinaryEvidence interface {
	OrdinaryEvidence(ctx context.Context, change string) (string, error)
}

// releaseReview is the private ordinary controller's integrated release review. It reads the live agreement, release
// selection, destination and retained before and after evidence for the release under judgment, then asks one
// read-only verifier to review the candidate and judge every claim it was given.
type releaseReview struct {
	stages   *productionStages
	evidence ordinaryEvidence
}

var _ enginehost.ReleaseJudge = (*releaseReview)(nil)

// installReleaseReview makes the integrated review the only judge of release claims, for the whole private ordinary
// controller and every restart of it. A normal controller keeps its existing release judgment.
func (h *sessionHost) installReleaseReview(service *productionStages, st *store.Store) {
	if ordinary.Enabled() {
		h.proofRuns.Release = &releaseReview{stages: service, evidence: st}
	}
}

// JudgeRelease checks the activation's authority, reads the brief and runs one review of every claim.
func (r *releaseReview) JudgeRelease(
	ctx context.Context,
	auth proof.RunAuthority,
	claims []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error) {
	var spec proof.ActivationSpec
	key := auth.Access.Stage
	if key.Stage != "release" || len(claims) == 0 ||
		json.Unmarshal([]byte(key.Activation.Identity()), &spec) != nil ||
		spec.Actor == "" || spec.Actor != auth.Access.Principal.ID {
		return nil, proof.ErrForbidden
	}
	brief, err := r.brief(ctx, spec)
	if err != nil {
		return nil, err
	}
	m, err := r.stages.model(claims[0].Judgment.Request.GetScope(), spec.Actor)
	if err != nil {
		return nil, err
	}
	m.Start.Role = "release-reviewer"
	m.Start.Purpose = "Review the integrated release candidate and judge every release claim."
	defer r.stages.driver.Runs.LogProofTime(spec.Change, "release review", key.Key(), time.Now())
	verdicts, err := m.ReviewRelease(ctx, brief, claims)
	if err != nil {
		return nil, fmt.Errorf("release review: %w", err)
	}
	return verdicts, nil
}

// brief reads the release's live agreement, selection and evidence. A moved agreement or selection is stale: the
// review never judges a release other than the one its activation names.
func (r *releaseReview) brief(ctx context.Context, spec proof.ActivationSpec) (enginehost.ReleaseBrief, error) {
	var brief enginehost.ReleaseBrief
	st := r.stages.st
	delivery, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: spec.Change})
	if err != nil {
		return brief, fmt.Errorf("release agreement: %w", err)
	}
	if delivery.GetVersion() != spec.Effective.Version || delivery.GetPlan().GetRevision() != spec.Effective.Plan {
		return brief, proof.ErrStale
	}
	flow, err := st.ReleaseAuthority(ctx, spec.Change, spec.Node, false)
	if err != nil {
		return brief, fmt.Errorf("release authority: %w", err)
	}
	selection, err := flow.ReleaseSelection(spec.Node, spec.Attempt, spec.Round, spec.Generation)
	if err != nil {
		return brief, fmt.Errorf("release selection: %w", err)
	}
	if selection.Head != spec.Candidate {
		return brief, proof.ErrStale
	}
	evidence, err := r.evidence.OrdinaryEvidence(ctx, spec.Change)
	if err != nil {
		return brief, fmt.Errorf("release before and after: %w", err)
	}
	attempt, err := st.EpicFlow(ctx, spec.Change)
	if err != nil {
		return brief, fmt.Errorf("read integration witness: %w", err)
	}
	if attempt.Epic.StoredBase != spec.Candidate {
		return brief, proof.ErrStale
	}
	witness, err := kinds.OrdinaryWitness(kinds.Rows{Epic: attempt.Epic, Runs: attempt.Runs, Checks: attempt.Checks})
	if err != nil || witness == "" {
		return brief, fmt.Errorf("incomplete integration witness: %w", err)
	}
	duties, err := reviewers.Merge(reviewers.Defaults())
	if err != nil {
		return brief, fmt.Errorf("review duties: %w", err)
	}
	for _, duty := range reviewers.Generate(duties, attempt.Epic.Exclusions) {
		if duty.Enabled {
			brief.Duties = append(
				brief.Duties,
				enginehost.ReleaseDuty{Name: duty.Name, Must: duty.Must, MustNot: duty.MustNot, Prompt: duty.Prompt},
			)
		}
	}
	revision := func(a proof.AgreementRevision) string {
		return fmt.Sprintf("%s v%d plan %d", a.Contract, a.Version, a.Plan)
	}
	brief = enginehost.ReleaseBrief{
		Design:        spec.Design,
		Contract:      delivery.GetContract(),
		Original:      revision(spec.Original),
		Effective:     revision(spec.Effective),
		Authorized:    revision(spec.Authorized),
		Change:        spec.Change,
		Repository:    spec.Repository,
		Candidate:     spec.Candidate,
		Origin:        selection.Origin,
		Tip:           selection.Tip,
		AgreementBase: spec.AgreementBase,
		ExecutionBase: spec.ExecutionBase,
		Target:        spec.TargetRef,
		Authority:     spec.Authority,
		Director:      spec.Actor,
		BeforeAfter:   evidence + "\n" + witness,
		Duties:        brief.Duties,
		Intent:        attempt.Epic.Intent,
		Approach:      attempt.Epic.Approach,
		Exclusions:    attempt.Epic.Exclusions,
	}
	for _, req := range delivery.GetRequirements() {
		brief.Requirements = append(brief.Requirements, enginehost.ReleaseRequirement{
			ID: req.GetId(), Claim: req.GetClaim(),
		})
	}
	for _, step := range flow.Epic.ReleaseSteps {
		brief.Steps = append(brief.Steps, enginehost.ReleaseStep{Step: step.Step, Target: step.Target, Undo: step.Undo})
	}
	return brief, nil
}
