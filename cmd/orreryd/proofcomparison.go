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
		if len(due) == 0 {
			continue
		}
		claims, err := r.blindClaims(ctx, spec, task, brief.Requirements, due)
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
	scope := spec.Scope()
	scope.Candidate = task.Build.Base
	model, err := r.stages.model(scope, spec.Actor)
	if err != nil {
		return nil, err
	}
	model.Start.Revision = task.Build.Revision
	target := &v1.ProofRecord_Consumer{
		Scope: scope, Task: fmt.Sprintf("T%d", task.Seq), TaskVersion: task.Version,
		TaskTry: max(1, task.Build.Attempt), Phase: evidence.PhaseRed,
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return nil, fmt.Errorf("comparison activation: %w", err)
	}
	key := fmt.Sprintf("%s/g%d", activation.Key(), task.Generation)
	identified, err := model.IdentifyComparisons(ctx, key, target, items, strings.Join(claims, "\n"))
	if err != nil {
		return nil, fmt.Errorf("identify comparisons: %w", err)
	}
	return identified, nil
}
