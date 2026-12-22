package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Keep the outcomes out of the identification request. Only the independent
// release reviewer sees the answers alongside their corresponding receipts.
func (r *releaseReview) comparisons(
	ctx context.Context, spec proof.ActivationSpec, witness kinds.IntegrationWitness, checks []store.NodeCheck,
	brief *enginehost.ReleaseBrief,
) error {
	for _, task := range witness.Tasks {
		pairs, due, err := comparisonPairs(witness, task, checks)
		if err != nil {
			return err
		}
		if witness.Required && len(due) != 1+len(task.AdditionalEvidence) {
			return proof.ErrMissingProgress
		}
		if len(due) == 0 {
			continue
		}
		var claims []proof.RecipeClaim
		if witness.Required {
			claims, err = r.stages.assignmentClaims(ctx, spec, task, false)
		} else {
			claims, err = r.blindClaims(ctx, spec, task, brief.Requirements, due)
		}
		if err != nil {
			return fmt.Errorf("identify T%d comparisons: %w", task.Seq, err)
		}
		for i := range pairs {
			c := &claims[i]
			c.Task, c.Run = pairs[i].Task, pairs[i].Before.ID
			pairs[i].Basis, pairs[i].Claim = c.Basis, c.Structured
		}
		brief.Comparisons = append(brief.Comparisons, pairs...)
		if err := checkControls(claims); err != nil {
			return err
		}
	}
	return nil
}

func comparisonPairs(witness kinds.IntegrationWitness, task store.ChangeTask, checks []store.NodeCheck) (
	[]enginehost.ReleaseComparison, []evidence.Item, error,
) {
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	before := store.OrdinaryBaseline(checks, task)
	after := store.OrdinaryCandidate(checks, task)
	var pairs []enginehost.ReleaseComparison
	var due []evidence.Item
	for i, item := range items {
		if item.AfterRelease {
			continue
		}
		if item.Kind == evidence.KindTest {
			check, err := witness.ComparisonWitness(task, i)
			if errors.Is(err, kinds.ErrComparisonSkipped) {
				// The independent reviewer already has to resolve this explicit skip.
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("comparison overlay: %w", err)
			}
			before[i] = check
		}
		if before[i].ID == "" || after[i].ID == "" || before[i].TimedOut || after[i].TimedOut {
			return nil, nil, fmt.Errorf("task %d evidence %d: %w", task.Seq, i, proof.ErrMissingProgress)
		}
		due = append(due, item)
		pairs = append(pairs, enginehost.ReleaseComparison{
			Task: fmt.Sprintf("T%d", task.Seq), Slot: i, Before: before[i], After: after[i],
		})
	}
	return pairs, due, nil
}

func (r *releaseReview) blindClaims(
	ctx context.Context, spec proof.ActivationSpec, task store.ChangeTask,
	requirements []enginehost.ReleaseRequirement, items []evidence.Item,
) ([]proof.RecipeClaim, error) {
	var claims []string
	for _, id := range linkedRequirements(task) {
		i := slices.IndexFunc(requirements, func(req enginehost.ReleaseRequirement) bool { return req.ID == id })
		if i < 0 {
			return nil, proof.ErrStale
		}
		claims = append(claims, id+" "+requirements[i].Claim)
	}
	return r.stages.identifyItems(ctx, spec, task, items, strings.Join(claims, "\n"), true)
}

// The question concerns this assignment. Release retries and shipment
// progress do not change it. The model binds the items, text, principal,
// checkout and scope. The review still binds the full activation.
func (p *productionStages) identifyItems(
	ctx context.Context, spec proof.ActivationSpec, task store.ChangeTask,
	items []evidence.Item, claim string, start bool,
) ([]proof.RecipeClaim, error) {
	scope := spec.Scope()
	scope.DeliverySnapshot, scope.Candidate = "", task.Build.Base
	assignment := fmt.Sprintf("assigned/%q/%q/%s/%s/%d", spec.Authority, spec.Host,
		spec.PolicyDigest, spec.DeclarationDigest, task.Generation)
	attempts, err := p.st.ComparisonAttempts(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("comparison history: %w", err)
	}
	key := enginehost.ComparisonKey{Assignment: assignment, Attempts: attempts}
	model, err := p.model(scope, spec.Actor)
	if err != nil {
		return nil, err
	}
	model.Start.Revision = task.Build.Revision
	target := &v1.ProofRecord_Consumer{
		Scope: scope, Task: fmt.Sprintf("T%d", task.Seq), TaskVersion: task.Version,
		TaskTry: max(1, task.Build.Attempt), Phase: evidence.PhaseRed,
	}
	identify := model.ReadComparisons
	if start {
		identify = model.IdentifyComparisons
	}
	identified, err := identify(ctx, key, target, items, claim)
	if err != nil {
		return nil, fmt.Errorf("identify comparisons: %w", err)
	}
	return identified, nil
}

// Only a registered stage may commission the blind identification. The
// stage driver, inventory and reviewer agree on the question, while each
// physical check is still bound to its own candidate and delivery snapshot.
func (p *productionStages) prepareComparisons(
	ctx context.Context,
	epic store.ChangeRow,
	spec proof.ActivationSpec,
) error {
	plan := kinds.Comparisons(epic)
	if !plan.Required {
		return nil
	}
	for _, task := range plan.Tasks {
		if spec.Composition != nil && !slices.Contains(spec.Composition.Tasks, task.Seq) {
			continue
		}
		if _, err := p.assignmentClaims(ctx, spec, task, true); err != nil {
			return fmt.Errorf("identify comparisons for T%d: %w", task.Seq, err)
		}
	}
	return nil
}

func (p *productionStages) assignmentClaims(
	ctx context.Context, spec proof.ActivationSpec, task store.ChangeTask, start bool,
) ([]proof.RecipeClaim, error) {
	links := linkedRequirements(task)
	if len(links) != 1 || task.Build.Revision == "" || task.Build.Base == "" {
		return nil, proof.ErrStale
	}
	claim, err := p.st.DeliveryClaim(ctx, spec.Effective.Contract, spec.Effective.Version, links[0])
	if err != nil {
		return nil, fmt.Errorf("read agreement: %w", err)
	}
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	return p.identifyItems(ctx, spec, task, items, links[0]+" "+claim, start)
}

// Attach identities to the exact successful runs. They select what the
// project must measure again and confer no credit for a different tree.
func (p *productionStages) integratedClaims(
	ctx context.Context, spec proof.ActivationSpec, task store.ChangeTask, in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	claims, err := p.assignmentClaims(ctx, spec, task, false)
	if err != nil {
		return nil, 0, err
	}
	checks, err := p.st.OrdinaryChecks(ctx, spec.Change, task, evidence.PhaseGreen, task.Build.Revision)
	if err != nil {
		return nil, 0, fmt.Errorf("candidate receipts: %w", err)
	}
	receipts := store.OrdinaryCandidate(checks, task)
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	link := linkedRequirements(task)[0]
	var limit int64
	for i, item := range items {
		if receipts[i].ID == "" {
			return nil, 0, proof.ErrMissingProgress
		}
		c := &claims[i]
		c.Task, c.Run, c.Requirement = fmt.Sprintf("T%d", task.Seq), receipts[i].ID, link
		c.Agreement, c.Phase = in.Receiver.Scope.Effective, in.Receiver.Phase
		c.Conclusion, c.Argv, c.Witnesses = item.Conclusion, item.Capture, c.Structured.Tests
		limit = max(limit, item.Limit)
	}
	return claims, limit, nil
}
