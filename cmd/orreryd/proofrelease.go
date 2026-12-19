package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseFacts are the live reads a release review is briefed from and judged against: the agreement, the release
// node's authority, the Change's integration and pinned reviewer roster, and the retained before and after evidence.
type releaseFacts interface {
	Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	ReleaseAuthority(ctx context.Context, id, path string, launch bool) (store.ReleaseAuthority, error)
	EpicFlow(ctx context.Context, id string) (store.EpicFlow, error)
	OrdinaryEvidence(ctx context.Context, change string) (string, error)
}

// releaseReview is the private ordinary controller's integrated release review. It reads the live agreement, release
// selection, destination, the Change's pinned reviewers and retained before and after evidence for the release under
// judgment, then asks one read-only verifier to review the candidate and judge every claim it was given.
type releaseReview struct {
	stages *productionStages
	facts  releaseFacts
}

var _ enginehost.ReleaseJudge = (*releaseReview)(nil)

// installReleaseReview makes the integrated review the only judge of release claims, for the whole private ordinary
// controller and every restart of it. A normal controller keeps its existing release judgment.
func (h *sessionHost) installReleaseReview(service *productionStages, st *store.Store) {
	if ordinary.Enabled() {
		h.proofRuns.Release = &releaseReview{stages: service, facts: st}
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
	if key.Stage != reviewers.StageRelease || len(claims) == 0 ||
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
	return r.judge(ctx, spec, brief, claims, m.ReviewRelease)
}

// releaseReviewer runs one integrated review of a brief and its claims: enginehost.ProofModel.ReviewRelease.
type releaseReviewer func(
	context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error)

// judge runs one review of brief, then reads the release again. A release whose agreement, selection or integrated
// candidate moved while the reviewer worked is stale, so none of that review's verdicts commits against it.
func (r *releaseReview) judge(
	ctx context.Context,
	spec proof.ActivationSpec,
	brief enginehost.ReleaseBrief,
	claims []enginehost.ReleaseClaim,
	review releaseReviewer,
) ([]enginehost.ReleaseVerdict, error) {
	verdicts, err := review(ctx, brief, claims)
	if err != nil {
		return nil, fmt.Errorf("release review: %w", err)
	}
	if _, err = r.live(ctx, spec); err != nil {
		return nil, fmt.Errorf("release after its review: %w", err)
	}
	return verdicts, nil
}

// releaseLive is the release as it stands now: its agreement, its node's authority and selection, and the Change's
// integration.
type releaseLive struct {
	delivery *v1.DeliveryRecord
	flow     store.ReleaseAuthority
	selected store.ReleaseSelection
	attempt  store.EpicFlow
}

// live reads the release the activation names. A moved agreement, selection or integrated candidate is stale: the
// review never judges a release other than the one its activation names.
func (r *releaseReview) live(ctx context.Context, spec proof.ActivationSpec) (releaseLive, error) {
	var now releaseLive
	var err error
	if now.delivery, err = r.facts.Delivery(ctx, &v1.DeliveryGetRequest{Change: spec.Change}); err != nil {
		return now, fmt.Errorf("release agreement: %w", err)
	}
	if now.delivery.GetVersion() != spec.Effective.Version ||
		now.delivery.GetPlan().GetRevision() != spec.Effective.Plan {
		return now, proof.ErrStale
	}
	if now.flow, err = r.facts.ReleaseAuthority(ctx, spec.Change, spec.Node, false); err != nil {
		return now, fmt.Errorf("release authority: %w", err)
	}
	now.selected, err = now.flow.ReleaseSelection(spec.Node, spec.Attempt, spec.Round, spec.Generation)
	if err != nil {
		return now, fmt.Errorf("release selection: %w", err)
	}
	if now.selected.Head != spec.Candidate {
		return now, proof.ErrStale
	}
	if now.attempt, err = r.facts.EpicFlow(ctx, spec.Change); err != nil {
		return now, fmt.Errorf("read integration witness: %w", err)
	}
	if now.attempt.Epic.StoredBase != spec.Candidate {
		return now, proof.ErrStale
	}
	return now, nil
}

// brief reads the release's live agreement, selection, evidence, the checks the integration's selection skipped and
// the duties of the Change's pinned roster.
func (r *releaseReview) brief(ctx context.Context, spec proof.ActivationSpec) (enginehost.ReleaseBrief, error) {
	var brief enginehost.ReleaseBrief
	now, err := r.live(ctx, spec)
	if err != nil {
		return brief, err
	}
	evidence, err := r.facts.OrdinaryEvidence(ctx, spec.Change)
	if err != nil {
		return brief, fmt.Errorf("release before and after: %w", err)
	}
	attempt := now.attempt
	witness, skips, err := kinds.OrdinaryWitness(
		kinds.Rows{Epic: attempt.Epic, Runs: attempt.Runs, Checks: attempt.Checks},
	)
	if err == nil && witness == "" {
		return brief, fmt.Errorf("empty integration witness: %w", proof.ErrUnavailable)
	}
	if err != nil {
		return brief, fmt.Errorf("incomplete integration witness: %w", err)
	}
	revision := func(a proof.AgreementRevision) string {
		return fmt.Sprintf("%s v%d plan %d", a.Contract, a.Version, a.Plan)
	}
	brief = enginehost.ReleaseBrief{
		Design:        spec.Design,
		Contract:      now.delivery.GetContract(),
		Original:      revision(spec.Original),
		Effective:     revision(spec.Effective),
		Authorized:    revision(spec.Authorized),
		Change:        spec.Change,
		Repository:    spec.Repository,
		Candidate:     spec.Candidate,
		Origin:        now.selected.Origin,
		Tip:           now.selected.Tip,
		AgreementBase: spec.AgreementBase,
		ExecutionBase: spec.ExecutionBase,
		Target:        spec.TargetRef,
		Authority:     spec.Authority,
		Director:      spec.Actor,
		BeforeAfter:   evidence + "\n" + witness,
		Skips:         skips,
		Duties:        releaseDuties(attempt.Epic.Reviewers, attempt.Epic.Exclusions),
		Intent:        attempt.Epic.Intent,
		Approach:      attempt.Epic.Approach,
		Exclusions:    attempt.Epic.Exclusions,
	}
	for _, req := range now.delivery.GetRequirements() {
		brief.Requirements = append(brief.Requirements, enginehost.ReleaseRequirement{
			ID: req.GetId(), Claim: req.GetClaim(),
		})
	}
	for _, step := range now.flow.Epic.ReleaseSteps {
		brief.Steps = append(brief.Steps, enginehost.ReleaseStep{Step: step.Step, Target: step.Target, Undo: step.Undo})
	}
	return brief, nil
}

// integratedDuties are the responsibilities the integrated release review always carries, whatever the roster
// enables. The private ordinary contract disables the separate default reviewers because this one review takes them on.
func integratedDuties() []enginehost.ReleaseDuty {
	return []enginehost.ReleaseDuty{
		{
			Name: "conformance",
			Must: []string{"The candidate delivers every agreed Requirement as the effective agreement states it."},
			MustNot: []string{
				"The candidate does something the agreement did not ask for, or anything its exclusions rule out.",
				"The cumulative effect departs materially from the owner's agreement, or threatens an accepted " +
					"guarantee, without the owner's authorization.",
			},
		},
		{
			Name: "performance",
			MustNot: []string{
				"The candidate adds operationally expensive behavior under realistic load: an unbounded query, scan, " +
					"loop, allocation or fan-out, or work repeated where it was done once.",
			},
		},
		{
			Name: "security",
			MustNot: []string{
				"The candidate opens a security, data-loss or resource failure that a reachable precondition triggers.",
			},
		},
		{
			Name: "assurance",
			Must: []string{
				"The retained evidence shows each named test failing before the change for the intended reason and " +
					"passing on the candidate, and those tests would fail if the behavior they cover were removed.",
			},
			MustNot: []string{
				"The candidate breaks an existing consumer of the behavior it changes, weakens a check that judges " +
					"it, or leaves it brittle or hard to maintain.",
			},
		},
		{
			Name: reviewers.StageRelease,
			MustNot: []string{
				"Publishing the candidate to its destination carries a danger the agreement did not anticipate, or a " +
					"release step lacks a target or an undo.",
			},
		},
	}
}

// releaseDuties are the integrated review's own duties joined by name with every reviewer the Change's pinned roster
// enables at the epic or release stage, the stages this one review of the integrated candidate stands in for. The
// roster's conformance reviewer carries the contract's exclusions (reviewers.Generate). A roster reviewer that shares a
// duty's name adds its must, must_not and role text to that duty, and any other becomes a duty of its own, so none is
// dropped. A disabled reviewer adds nothing, and a task-stage reviewer keeps its own task review.
func releaseDuties(roster []reviewers.Reviewer, exclusions []string) []enginehost.ReleaseDuty {
	duties := integratedDuties()
	generated := reviewers.Generate(roster, exclusions)
	joined := map[string]bool{}
	for _, rev := range slices.Concat(
		reviewers.ForStage(generated, reviewers.StageEpic),
		reviewers.ForStage(generated, reviewers.StageRelease),
	) {
		if joined[rev.Name] {
			continue
		}
		joined[rev.Name] = true
		i := slices.IndexFunc(duties, func(d enginehost.ReleaseDuty) bool { return d.Name == rev.Name })
		if i < 0 {
			duties = append(duties, enginehost.ReleaseDuty{Name: rev.Name})
			i = len(duties) - 1
		}
		d := &duties[i]
		d.Must = slices.Concat(d.Must, rev.Must)
		d.MustNot = slices.Concat(d.MustNot, rev.MustNot)
		d.Prompt = rev.Prompt
	}
	return duties
}
