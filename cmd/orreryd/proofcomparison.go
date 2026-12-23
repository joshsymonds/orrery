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
		if witness.Required {
			if err := r.assignedPairs(ctx, spec, witness, task, pairs); err != nil {
				return fmt.Errorf("identify T%d comparisons: %w", task.Seq, err)
			}
			brief.Comparisons = append(brief.Comparisons, pairs...)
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

// assignedPairs gives every pair of a mandatory comparison its subject. The
// reviewer judges and quotes each separately, whatever receipts they share.
func (r *releaseReview) assignedPairs(
	ctx context.Context, spec proof.ActivationSpec, witness kinds.IntegrationWitness, task store.ChangeTask,
	pairs []enginehost.ReleaseComparison,
) error {
	subjects, known := witness.Subjects(task)
	if !known {
		return proof.ErrStale
	}
	claims, err := r.stages.assignmentClaims(ctx, spec, task, subjects, false)
	if err != nil {
		return err
	}
	return bindPairs(pairs, claims, subjects)
}

func bindPairs(pairs []enginehost.ReleaseComparison, claims []proof.RecipeClaim, subjects []string) error {
	if len(pairs) != len(claims) || len(subjects) != len(claims) {
		return proof.ErrStale
	}
	claims = slices.Clone(claims)
	for i := range pairs {
		c := &claims[i]
		c.Task, c.Run = pairs[i].Task, pairs[i].Before.ID
		pairs[i].Requirement, pairs[i].Basis, pairs[i].Claim = subjects[i], c.Basis, c.Structured
	}
	return checkSubjects(claims, subjects)
}

// checkSubjects holds a Requirement's own control to a change shown for that
// Requirement. A supporting control stands for none, so any change the
// assignment shows accompanies it.
func checkSubjects(claims []proof.RecipeClaim, subjects []string) error {
	var owned []proof.RecipeClaim
	whole := slices.Clone(claims)
	for i, subject := range subjects {
		whole[i].Requirement = ""
		if subject != "" {
			c := claims[i]
			c.Requirement = subject
			owned = append(owned, c)
		}
	}
	if err := checkControls(owned); err != nil {
		return err
	}
	return checkControls(whole)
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
		subjects, known := kinds.AssignmentSubjects(epic.Requirements, task)
		if !known {
			return fmt.Errorf("comparison subjects of T%d: %w", task.Seq, proof.ErrStale)
		}
		if _, err := p.assignmentClaims(ctx, spec, task, subjects, true); err != nil {
			return fmt.Errorf("identify comparisons for T%d: %w", task.Seq, err)
		}
	}
	return nil
}

// assignmentClaims reads one blind answer for every item of task. The host,
// not the answer, says which Requirement each item proves.
func (p *productionStages) assignmentClaims(
	ctx context.Context, spec proof.ActivationSpec, task store.ChangeTask, subjects []string, start bool,
) ([]proof.RecipeClaim, error) {
	if len(subjects) != 1+len(task.AdditionalEvidence) || task.Build.Revision == "" || task.Build.Base == "" {
		return nil, proof.ErrStale
	}
	texts := make(map[string]string)
	for _, id := range subjects {
		if _, read := texts[id]; read || id == "" {
			continue
		}
		claim, err := p.st.DeliveryClaim(ctx, spec.Effective.Contract, spec.Effective.Version, id)
		if err != nil {
			return nil, fmt.Errorf("read agreement: %w", err)
		}
		texts[id] = claim
	}
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	return p.identifyItems(ctx, spec, task, items, assignmentQuestion(subjects, texts), start)
}

// assignmentQuestion states each linked claim once. Several claims also say
// which item was accepted for which, so an answer is bound to that order.
func assignmentQuestion(subjects []string, texts map[string]string) string {
	var claims, items []string
	for i, id := range subjects {
		if id == "" {
			items = append(items, fmt.Sprintf("Item %d supports the assignment.", i+1))
			continue
		}
		items = append(items, fmt.Sprintf("Item %d is the accepted evidence for %s.", i+1, id))
		if claim := id + " " + texts[id]; !slices.Contains(claims, claim) {
			claims = append(claims, claim)
		}
	}
	if len(claims) == 1 {
		return claims[0]
	}
	return strings.Join(slices.Concat(claims, items), "\n")
}

// Attach identities to the exact successful runs. They select what the
// project must measure again and confer no credit for a different tree.
func (p *productionStages) integratedClaims(
	ctx context.Context, spec proof.ActivationSpec, requirements []store.ChangeRequirement,
	task store.ChangeTask, in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	subjects, known := kinds.AssignmentSubjects(requirements, task)
	if !known {
		return nil, 0, proof.ErrStale
	}
	claims, err := p.assignmentClaims(ctx, spec, task, subjects, false)
	if err != nil {
		return nil, 0, err
	}
	checks, err := p.st.OrdinaryChecks(ctx, spec.Change, task, evidence.PhaseGreen, task.Build.Revision)
	if err != nil {
		return nil, 0, fmt.Errorf("candidate receipts: %w", err)
	}
	return receiptClaims(task, subjects, claims, store.OrdinaryCandidate(checks, task), in)
}

// receiptClaims gives each position its own subject and receipt. The whole
// assignment must be sound before a receiver of one Requirement reads its
// part, which includes the supporting evidence and no other Requirement's.
func receiptClaims(
	task store.ChangeTask, subjects []string, claims []proof.RecipeClaim, receipts []store.NodeCheck,
	in proof.InputRequest,
) ([]proof.RecipeClaim, int64, error) {
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	if len(subjects) != len(items) || len(claims) != len(items) || len(receipts) != len(items) {
		return nil, 0, proof.ErrStale
	}
	claims = slices.Clone(claims)
	for i, item := range items {
		if receipts[i].ID == "" {
			return nil, 0, proof.ErrMissingProgress
		}
		c := &claims[i]
		c.Task, c.Run, c.Requirement = fmt.Sprintf("T%d", task.Seq), receipts[i].ID, subjects[i]
		c.Agreement, c.Phase = in.Receiver.Scope.Effective, in.Receiver.Phase
		c.Conclusion, c.Argv, c.Witnesses = item.Conclusion, item.Capture, c.Structured.Tests
	}
	if err := checkSubjects(claims, subjects); err != nil {
		return nil, 0, err
	}
	var due []proof.RecipeClaim
	var limit int64
	for i, c := range claims {
		if id := in.Receiver.Requirement; id != "" && c.Requirement != "" && c.Requirement != id {
			continue
		}
		due = append(due, c)
		limit = max(limit, items[i].Limit)
	}
	return due, limit, nil
}
