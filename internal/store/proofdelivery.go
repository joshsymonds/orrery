package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdmaps "maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	localObservation      = "observation"
	afterObservation      = "after-release observation"
	jointObservation      = "interaction"
	regressionDisposition = "disposition"
)

// The combination key stays fixed as measurements arrive. Only the decision
// fence includes their digest. An index write or judgment cannot wake itself.
func bindDeliveryProof(
	ctx context.Context,
	db sqlcgen.DBTX,
	d *v1.DeliveryRecord,
	changes map[string]*deliveryRevisions,
) error {
	key := combinationKey(d, changes)
	pinned := false
	for _, change := range changes {
		pinned = pinned || change.pin != ""
	}
	if pinned {
		graph := runGraph(db, proof.Append{})
		graph.delivery = d
		if err := graph.load(ctx); err != nil {
			return err
		}
		if err := graph.deliveryFacts(ctx, changes, key); err != nil {
			return err
		}
	}
	facts := []string{key}
	for _, claim := range d.Requirements {
		for _, change := range d.Plan.Changes {
			changes[change.Id].afterRelease(claim)
		}
		for _, p := range claim.Evidence {
			if !p.Applicable && p.Phase != regressionDisposition && p.Phase != ReleasePartAfterRelease {
				continue
			}
			data, err := proto.MarshalOptions{Deterministic: true}.Marshal(p)
			if err != nil {
				return fmt.Errorf("encode delivery evidence: %w", err)
			}
			facts = append(facts, proofHash(data))
		}
	}
	d.Snapshot = deliveryDigest(facts)
	if pinned {
		d.Snapshot = key + "." + d.Snapshot
	}
	return nil
}

func (change *deliveryRevisions) afterRelease(claim *v1.DeliveryRequirement) {
	for i, run := range change.after {
		if run.Step != claim.Id {
			continue
		}
		p := &v1.DeliveryProof{
			Requirement:   claim.Id,
			Change:        change.Id,
			Phase:         ReleasePartAfterRelease,
			Revision:      run.Head,
			Target:        change.Target,
			Reason:        run.Reason,
			Run:           fmt.Sprintf("afterrelease:%s:%d:%d", change.Id, run.Attempt, run.Position),
			Specification: run.Evidence,
			Verdict:       evidence.VerdictFails,
		}
		if run.Passed {
			p.Verdict = evidence.VerdictHolds
		} else if run.End == ReleaseEndUndetermined {
			p.Verdict = evidence.VerdictUndetermined
		}
		if run.Head == "" || run.Head != change.ReleasedRevision ||
			slices.ContainsFunc(change.after[i+1:], func(next ReleaseRun) bool { return next.Step == claim.Id }) {
			p.InapplicableReason = "superseded after-release check"
		} else {
			p.Applicable = true
		}
		claim.Evidence = append(claim.Evidence, p)
	}
}

func (g *proofGraph) deliveryFacts(ctx context.Context, changes map[string]*deliveryRevisions, key string) error {
	claims := map[string]*v1.DeliveryRequirement{}
	for _, claim := range g.delivery.Requirements {
		claims[claim.Id] = claim
	}
	ids := slices.Sorted(stdmaps.Keys(g.nodes))
	for _, id := range ids {
		r := g.nodes[id]
		change := changes[r.Scope.Change]
		if change == nil || r.Scope.Effective.Version != g.delivery.Version ||
			r.Scope.Effective.Plan != g.delivery.Plan.Revision {
			continue
		}
		if r.GetObservation() == nil {
			if r.Scope.Candidate == change.ReleasedRevision && matchesCombination(r.Scope, key) {
				g.deliveryDisposition(r, claims)
			}
			continue
		}
		if err := g.claimObservations(ctx, r, claims, change, key); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if pair := g.nodes[id].GetResult().GetReview(); pair != nil {
			g.deliveryReview(g.nodes[id], pair, claims[pair.Receiver.GetRequirement()])
		}
	}
	return g.deliveryRegressions(ctx, claims, key)
}

func (g *proofGraph) deliveryDisposition(r *proof.Record, claims map[string]*v1.DeliveryRequirement) {
	rows := r.GetResult().GetSelection().GetDispositions()
	if r.GetDecision() != nil {
		rows = r.GetDecision().GetSelection().GetDispositions()
	}
	for _, row := range rows {
		ob := g.nodes[row.ObligationId].GetObligation()
		c := ob.GetConsumer()
		claim := claims[c.GetRequirement()]
		if claim == nil {
			continue
		}
		reason := strings.TrimSpace(row.Action + " " + row.Reason)
		if g.retired[r.Id] || g.retired[row.ObligationId] {
			reason = "superseded: " + reason
		}
		claim.Evidence = append(
			claim.Evidence,
			&v1.DeliveryProof{
				Run:                r.Id,
				Change:             r.Scope.Change,
				Requirement:        claim.Id,
				Revision:           r.Scope.Candidate,
				Phase:              regressionDisposition,
				Specification:      row.ObligationId,
				Verdict:            row.State.String(),
				Reason:             reason,
				InapplicableReason: "selection is not an observation",
			},
		)
	}
}

func (g *proofGraph) deliveryObservation(
	ctx context.Context,
	r *proof.Record,
	c *proofConsumer,
	change *deliveryRevisions,
	key string,
) (*v1.DeliveryProof, error) {
	obs := r.GetObservation()
	manifest := g.nodes[obs.ManifestId].GetManifest()
	p := &v1.DeliveryProof{
		Run:           r.Id,
		Change:        change.Id,
		Task:          c.Task,
		Requirement:   c.Requirement,
		Version:       r.Scope.Effective.Version,
		Plan:          r.Scope.Effective.Plan,
		Revision:      r.Scope.Candidate,
		Target:        r.Scope.Target,
		Phase:         localObservation,
		Reason:        r.Reason,
		Specification: obs.ManifestId,
		Verdict:       evidence.VerdictUndetermined,
	}
	switch {
	case g.retired[r.Id] || g.retired[obs.AttemptId] || g.retired[obs.ManifestId]:
		p.InapplicableReason = "superseded observation, attempt or manifest"
	case c.Phase == evidence.PhaseRed:
		p.InapplicableReason = "baseline evidence"
	case r.Scope.Target != change.Target || r.Scope.Repository != change.Repository || p.Revision == "" || p.Revision != change.ReleasedRevision:
		p.InapplicableReason = "outside delivered revision"
	case !matchesCombination(r.Scope, key):
		p.InapplicableReason = "different delivered combination"
	default:
		return g.measureDelivery(ctx, r, c, p, manifest)
	}
	return p, nil
}

func (g *proofGraph) measureDelivery(
	ctx context.Context,
	r *proof.Record,
	c *proofConsumer,
	p *v1.DeliveryProof,
	manifest *v1.ProofRecord_Manifest,
) (*v1.DeliveryProof, error) {
	if err := g.liveConsumer(ctx, r.Id, c); err != nil {
		if !errors.Is(err, proof.ErrStale) && !errors.Is(err, proof.ErrForbidden) &&
			!errors.Is(err, proof.ErrInvalid) {
			return nil, err
		}
		p.InapplicableReason = "consumer no longer current"
		return p, nil
	}
	ob, witness, err := g.obligation(c)
	if err != nil {
		return nil, err
	}
	if ob.Scope.AfterRelease && r.Scope.DeliverySnapshot == "" {
		p.InapplicableReason = "no after-release binding"
		return p, nil
	}
	if jointInputs(g.delivery.Plan, p.Change, manifest) {
		p.Phase = jointObservation
	}
	p.Applicable = true
	p.Verdict = observationOutcome(r, manifest, witness.Member)
	if ob.Scope.AfterRelease && p.Phase == localObservation {
		p.Phase = afterObservation
	}
	return p, nil
}

// A local candidate identifies itself. Every other delivered Change must
// appear as a resolved source at its actual revision in the same invocation.
func jointInputs(plan *v1.DeliveryPlan, local string, m *v1.ProofRecord_Manifest) bool {
	for _, change := range plan.Changes {
		if change.Id == local {
			continue
		}
		found := false
		for _, input := range m.Sources {
			if input.Name != change.Id {
				continue
			}
			if input.Identity == "" || input.Identity != change.ReleasedRevision ||
				input.State != v1.ProofRecord_OUTCOME_SUCCEEDED ||
				input.Provenance == "" {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return true
}

func observationOutcome(r *proof.Record, m *v1.ProofRecord_Manifest, member string) string {
	obs := r.GetObservation()
	const success = v1.ProofRecord_OUTCOME_SUCCEEDED
	if obs.GetExitCode() != 0 || r.State == v1.ProofRecord_OUTCOME_FAILED {
		return evidence.VerdictFails
	}
	if obs.ExitCode == nil || obs.Integrity != success || obs.Truncated || len(r.Uncertainties) > 0 ||
		len(obs.Coverage.GetGaps()) > 0 ||
		!resolvedManifest(m, []string{member}) {
		return evidence.VerdictUndetermined
	}
	for _, result := range obs.Members {
		if result.Name == member && result.State == success && r.State == success {
			return evidence.VerdictHolds
		}
	}
	return evidence.VerdictUndetermined
}

func (g *proofGraph) wakeDelivery(ctx context.Context) error {
	if g.delivery.Snapshot == "" {
		return nil
	}
	current, err := readDelivery(ctx, g.tx, &v1.DeliveryGetRequest{Contract: g.delivery.Contract})
	if err != nil {
		return err
	}
	if current.State != PhaseVerifying || current.Snapshot == g.delivery.Snapshot {
		return nil
	}
	return updateDeliveryAttention(ctx, g.q, current, time.UnixMicro(g.in.Records[0].RecordedUnixMicros))
}

func matchesCombination(scope *proofScope, key string) bool {
	return scope.DeliverySnapshot == "" || strings.HasPrefix(scope.DeliverySnapshot, key+".")
}

func (g *proofGraph) liveConsumer(ctx context.Context, id string, c *proofConsumer) error {
	if err := g.consumer(ctx, c); err != nil {
		return err
	}
	attempt := g.nodes[g.nodes[id].GetObservation().AttemptId].GetAttempt()
	if err := g.sourceSlot(ctx, c, attempt.Run); err != nil {
		return err
	}
	return g.runCredit(ctx, id, c)
}

// Keep both independent rulings with the observation. A command exit cannot
// overrule a failed assertion, and a stale review cannot revive a retired run.
func (g *proofGraph) deliveryReview(r *proof.Record, pair *v1.ProofRecord_Verdicts, claim *v1.DeliveryRequirement) {
	if claim == nil || g.retired[r.Id] || g.retired[r.GetResult().DecisionId] {
		return
	}
	for _, p := range claim.Evidence {
		if !p.Applicable || p.Change != r.Scope.Change ||
			(!slices.Contains(pair.Assertion.GetObservationIds(), p.Run) && !slices.Contains(pair.Execution.GetObservationIds(), p.Run)) {
			continue
		}
		obs := g.nodes[p.Run].GetObservation()
		if obs == nil || !containsConsumer(g.nodes[obs.AttemptId].GetAttempt().Consumers, pair.Receiver) {
			continue
		}
		p.Reason += fmt.Sprintf(
			" [review %s, execution %s, assertion %s]",
			r.Id,
			pair.Execution.GetOutcome(),
			pair.Assertion.GetOutcome(),
		)
		applyReviewOutcomes(p, pair)
	}
}

func applyReviewOutcomes(p *v1.DeliveryProof, pair *v1.ProofRecord_Verdicts) {
	for _, v := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if v.GetOutcome() == v1.ProofRecord_OUTCOME_FAILED {
			p.Verdict = evidence.VerdictFails
		}
		if p.Verdict == evidence.VerdictHolds &&
			(v.GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(v.GetUncertainties()) != 0) {
			p.Verdict = evidence.VerdictUndetermined
		}
	}
}

// Stage explanations can be more specific than the selection itself. Only
// the latest decision for an active receiver describes the current exclusion.
func (g *proofGraph) deliveryRegressions(
	ctx context.Context,
	claims map[string]*v1.DeliveryRequirement,
	key string,
) (err error) {
	rows, err := g.tx.QueryContext(ctx, `SELECT a.identity_json,p.decision_id,p.obligation,p.explanation
 FROM proof_stage_progress p JOIN proof_activations a USING(activation_key)
 JOIN proof_records r ON r.id=p.decision_id
 WHERE r.contract=? AND r.contract_version=? AND r.plan=? AND a.retired_reason IS NULL
 AND p.disposition='inapplicable' AND NOT EXISTS (SELECT 1 FROM proof_stage_progress n
 WHERE n.stage_key=p.stage_key AND n.obligation=p.obligation AND n.revision>p.revision)
 ORDER BY p.stage_key,p.obligation`, g.delivery.Contract, g.delivery.Version, g.delivery.Plan.Revision)
	if err != nil {
		return fmt.Errorf("read delivery exclusions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw []byte
		var id, obligation, explanation string
		if err = rows.Scan(&raw, &id, &obligation, &explanation); err != nil {
			return fmt.Errorf("read regression decision: %w", err)
		}
		var spec proof.ActivationSpec
		if err = json.Unmarshal(raw, &spec); err != nil {
			return fmt.Errorf("read regression receiver: %w", err)
		}
		r := g.nodes[id]
		claim := claims[g.receiver(r).GetRequirement()]
		if claim == nil || g.retired[id] || !matchesCombination(r.Scope, key) || !g.deliveredActivation(spec, r.Scope) {
			continue
		}
		claim.Evidence = append(
			claim.Evidence,
			&v1.DeliveryProof{
				Change:             spec.Change,
				Requirement:        claim.Id,
				Phase:              regressionDisposition,
				Run:                id,
				Revision:           spec.Candidate,
				Verdict:            string(proof.Inapplicable),
				Reason:             obligation + " " + explanation,
				InapplicableReason: explanation,
			},
		)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list delivery exclusions: %w", err)
	}
	return nil
}

func (g *proofGraph) deliveredActivation(spec proof.ActivationSpec, scope *proofScope) bool {
	if spec.Change != scope.Change || spec.Candidate != scope.Candidate || spec.Snapshot != scope.DeliverySnapshot {
		return false
	}
	plan := g.delivery.Plan
	if len(spec.Delivery) != 0 && len(spec.Delivery) != len(plan.Changes) {
		return false
	}
	for i, c := range plan.Changes {
		if c.Id == spec.Change && c.ReleasedRevision != spec.Candidate {
			return false
		}
		if len(spec.Delivery) == 0 {
			continue
		}
		m := spec.Delivery[i]
		auth := proof.AgreementRevision{
			Contract: g.delivery.Contract,
			Version:  c.AuthorizedVersion,
			Plan:     c.AuthorizedPlan,
		}
		if m.Change != c.Id || m.Repository != c.Repository || m.TargetRef != c.Target ||
			m.Candidate != c.ReleasedRevision ||
			m.Authorized != auth {
			return false
		}
	}
	return true
}

func (g *proofGraph) claimObservations(
	ctx context.Context,
	r *proof.Record,
	claims map[string]*v1.DeliveryRequirement,
	change *deliveryRevisions,
	key string,
) error {
	g.in.Scope = r.Scope
	g.pin = proof.Pin{}
	if err := g.loadPolicy(ctx, change.Host); err != nil {
		return err
	}
	attempt := g.nodes[r.GetObservation().AttemptId].GetAttempt()
	for _, c := range attempt.GetConsumers() {
		claim := claims[c.Requirement]
		if claim == nil {
			continue
		}
		p, err := g.deliveryObservation(ctx, r, c, change, key)
		if err != nil {
			return err
		}
		claim.Evidence = append(claim.Evidence, p)
	}
	return nil
}
