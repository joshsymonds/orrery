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
	ctx context.Context, spec proof.ActivationSpec, rows kinds.Rows, brief *enginehost.ReleaseBrief,
) error {
	for _, task := range kinds.ComparisonTasks(rows.Epic) {
		items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
		before := store.OrdinaryBaseline(rows.Checks, task)
		after := store.OrdinaryCandidate(rows.Checks, task)
		var slots []int
		var due []evidence.Item
		for i, item := range items {
			if item.AfterRelease {
				continue
			}
			if item.Kind == evidence.KindTest {
				check, err := kinds.ComparisonWitness(rows, task, i)
				if errors.Is(err, kinds.ErrComparisonSkipped) {
					// The independent reviewer already has to resolve this explicit skip.
					continue
				}
				if err != nil {
					return err
				}
				before[i] = check
			}
			if before[i].ID == "" || after[i].ID == "" || before[i].TimedOut || after[i].TimedOut {
				return fmt.Errorf("T%d evidence %d: %w", task.Seq, i, proof.ErrMissingProgress)
			}
			slots, due = append(slots, i), append(due, item)
		}
		if len(due) == 0 {
			continue
		}
		claims, err := r.blindClaims(ctx, spec, task, brief.Requirements, due)
		if err != nil {
			return fmt.Errorf("identify T%d comparisons: %w", task.Seq, err)
		}
		for i, pos := range slots {
			c := &claims[i]
			c.Task, c.Run = fmt.Sprintf("T%d", task.Seq), before[pos].ID
			brief.Comparisons = append(brief.Comparisons, enginehost.ReleaseComparison{
				Task: c.Task, Slot: pos, Basis: c.Basis, Claim: c.Structured, Before: before[pos], After: after[pos],
			})
		}
		if err := checkControls(claims); err != nil {
			return err
		}
	}
	return nil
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
		return nil, err
	}
	key := fmt.Sprintf("%s/g%d", activation.Key(), task.Generation)
	return model.IdentifyComparisons(ctx, key, target, items, strings.Join(claims, "\n"))
}
