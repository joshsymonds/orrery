package store

import (
	"context"
	"database/sql"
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
	delivery *v1.DeliveryRecord,
	changes map[string]*deliveryRevisions,
) error {
	key := combinationKey(delivery, changes)
	pinned := false
	for _, change := range changes {
		pinned = pinned || change.pin != ""
	}
	if pinned {
		graph := runGraph(db, proof.Append{})
		graph.delivery = delivery
		if err := graph.load(ctx); err != nil {
			return err
		}
		projection := deliveryProjection{proofGraph: graph}
		if err := projection.deliveryFacts(ctx, changes, key); err != nil {
			return err
		}
	}
	facts := []string{key}
	for _, claim := range delivery.Requirements {
		for _, change := range delivery.Plan.Changes {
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
	delivery.Snapshot = deliveryDigest(facts)
	if pinned {
		delivery.Snapshot = key + "." + delivery.Snapshot
	}
	return nil
}

func (change *deliveryRevisions) afterRelease(claim *v1.DeliveryRequirement) {
	for i, run := range change.after {
		if run.Step != claim.Id {
			continue
		}
		item := &v1.DeliveryProof{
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
			item.Verdict = evidence.VerdictHolds
		} else if run.End == ReleaseEndUndetermined {
			item.Verdict = evidence.VerdictUndetermined
		}
		if run.Head == "" || run.Head != change.ReleasedRevision ||
			slices.ContainsFunc(change.after[i+1:], func(next ReleaseRun) bool { return next.Step == claim.Id }) {
			item.InapplicableReason = "superseded after-release check"
		} else {
			item.Applicable = true
		}
		claim.Evidence = append(claim.Evidence, item)
	}
}

func (g *deliveryProjection) deliveryFacts(
	ctx context.Context,
	changes map[string]*deliveryRevisions,
	key string,
) error {
	claims := map[string]*v1.DeliveryRequirement{}
	for _, claim := range g.delivery.Requirements {
		claims[claim.Id] = claim
	}
	ids := slices.Sorted(stdmaps.Keys(g.nodes))
	if err := g.indexShared(ctx, ids, claims, key); err != nil {
		return err
	}
	for _, id := range ids {
		record := g.nodes[id]
		change := changes[record.Scope.Change]
		if change == nil || record.Scope.Effective.Version != g.delivery.Version ||
			record.Scope.Effective.Plan != g.delivery.Plan.Revision {
			continue
		}
		if record.GetObservation() == nil {
			if record.Scope.Candidate == change.ReleasedRevision && matchesCombination(record.Scope, key) {
				g.deliveryDisposition(record, claims)
			}
			continue
		}
		if err := g.claimObservations(ctx, record, claims, change, key); err != nil {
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

func (g *proofGraph) deliveryDisposition(record *proof.Record, claims map[string]*v1.DeliveryRequirement) {
	rows := record.GetResult().GetSelection().GetDispositions()
	if record.GetDecision() != nil {
		rows = record.GetDecision().GetSelection().GetDispositions()
	}
	for _, row := range rows {
		ob := g.nodes[row.ObligationId].GetObligation()
		consumer := ob.GetConsumer()
		claim := claims[consumer.GetRequirement()]
		if claim == nil {
			continue
		}
		reason := strings.TrimSpace(row.Action + " " + row.Reason)
		if g.retired[record.Id] || g.retired[row.ObligationId] {
			reason = "superseded: " + reason
		}
		claim.Evidence = append(
			claim.Evidence,
			&v1.DeliveryProof{
				Run:                record.Id,
				Change:             record.Scope.Change,
				Requirement:        claim.Id,
				Revision:           record.Scope.Candidate,
				Phase:              regressionDisposition,
				Specification:      row.ObligationId,
				Verdict:            row.State.String(),
				Reason:             reason,
				InapplicableReason: "selection is not an observation",
			},
		)
	}
}

func (g *deliveryProjection) deliveryObservation(
	ctx context.Context,
	record *proof.Record,
	consumer *proofConsumer,
	change *deliveryRevisions,
	key string,
) (*v1.DeliveryProof, error) {
	obs := record.GetObservation()

	item := &v1.DeliveryProof{
		Run:           record.Id,
		Change:        change.Id,
		Task:          consumer.Task,
		Requirement:   consumer.Requirement,
		Version:       record.Scope.Effective.Version,
		Plan:          record.Scope.Effective.Plan,
		Revision:      record.Scope.Candidate,
		Target:        record.Scope.Target,
		Phase:         localObservation,
		Reason:        record.Reason,
		Specification: obs.ManifestId,
		Verdict:       evidence.VerdictUndetermined,
	}
	switch {
	case g.retired[record.Id] || g.retired[obs.AttemptId] || g.retired[obs.ManifestId]:
		item.InapplicableReason = "superseded observation, attempt or manifest"
	case consumer.Phase == evidence.PhaseRed:
		item.InapplicableReason = "baseline evidence"
	case record.Scope.Target != change.Target || record.Scope.Repository != change.Repository || item.Revision == "" || item.Revision != change.ReleasedRevision:
		item.InapplicableReason = "outside delivered revision"
	case !matchesCombination(record.Scope, key):
		item.InapplicableReason = "different delivered combination"
	default:
		manifest, err := g.fullManifest(ctx, obs.ManifestId)
		if err != nil {
			return nil, err
		}
		return g.measureDelivery(ctx, record, consumer, item, manifest.GetManifest(), key)
	}
	return item, nil
}

func (g *deliveryProjection) measureDelivery(
	ctx context.Context,
	record *proof.Record,
	consumer *proofConsumer,
	item *v1.DeliveryProof,
	manifest *v1.ProofRecord_Manifest, key string,
) (*v1.DeliveryProof, error) {
	if err := g.liveConsumer(ctx, record.Id, consumer); err != nil {
		if !errors.Is(err, proof.ErrStale) && !errors.Is(err, proof.ErrForbidden) &&
			!errors.Is(err, proof.ErrInvalid) {
			return nil, err
		}
		item.InapplicableReason = "consumer no longer current"
		return item, nil
	}
	ob, witness, err := g.obligation(consumer)
	if err != nil {
		return nil, err
	}
	if ob.Scope.AfterRelease && record.Scope.DeliverySnapshot == "" {
		item.InapplicableReason = "no after-release binding"
		return item, nil
	}
	if replacedInput(g.delivery.Plan, item.Change, manifest) {
		item.InapplicableReason = "different delivered combination"
		return item, nil
	}
	if jointInputs(g.delivery.Plan, item.Change, manifest) {
		item.Phase = jointObservation
	}
	item.Applicable = true
	item.Verdict = observationOutcome(record, manifest, witness.Member)
	if record.Scope.DeliverySnapshot != "" && consumer.Task == "" {
		if creditErr := g.fulfillmentCredit(ctx, key, record, consumer, item); creditErr != nil {
			return nil, creditErr
		}
	}
	if ob.Scope.AfterRelease && item.Phase == localObservation {
		item.Phase = afterObservation
	}
	return item, nil
}

// An observation made before verification has no snapshot to fence it. If it
// names a peer at another revision, it measured a combination that was replaced.
// An absent or unresolved peer leaves it a local result.
func replacedInput(plan *v1.DeliveryPlan, local string, manifest *v1.ProofRecord_Manifest) bool {
	for _, change := range plan.Changes {
		if change.Id != local && slices.ContainsFunc(manifest.Sources, func(input *v1.ProofRecord_Input) bool {
			return input.Name == change.Id && input.Identity != "" && input.Identity != change.ReleasedRevision
		}) {
			return true
		}
	}
	return false
}

// A local candidate identifies itself. Every other delivered Change must
// appear as a resolved source at its actual revision in the same invocation.
func jointInputs(plan *v1.DeliveryPlan, local string, manifest *v1.ProofRecord_Manifest) bool {
	for _, change := range plan.Changes {
		if change.Id == local {
			continue
		}
		found := false
		for _, input := range manifest.Sources {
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

func observationOutcome(record *proof.Record, manifest *v1.ProofRecord_Manifest, member string) string {
	obs := record.GetObservation()
	const success = v1.ProofRecord_OUTCOME_SUCCEEDED
	if obs.GetExitCode() != 0 || record.State == v1.ProofRecord_OUTCOME_FAILED {
		return evidence.VerdictFails
	}
	if obs.ExitCode == nil || obs.Integrity != success || obs.Truncated || len(record.Uncertainties) > 0 ||
		len(obs.Coverage.GetGaps()) > 0 ||
		!resolvedManifest(manifest, []string{member}) {
		return evidence.VerdictUndetermined
	}
	for _, result := range obs.Members {
		if result.Name == member && result.State == success && record.State == success {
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
	if g.owner == nil || !g.owner.fulfillment {
		ctx = collectionWake(ctx, current)
	}
	return updateDeliveryAttention(ctx, g.q, current, time.UnixMicro(g.in.Records[0].RecordedUnixMicros))
}

func matchesCombination(scope *proofScope, key string) bool {
	return scope.DeliverySnapshot == "" || strings.HasPrefix(scope.DeliverySnapshot, key+".")
}

func (g *deliveryProjection) liveConsumer(ctx context.Context, id string, consumer *proofConsumer) error {
	if err := g.consumer(ctx, consumer); err != nil {
		return err
	}
	attempt := g.nodes[g.nodes[id].GetObservation().AttemptId].GetAttempt()
	if err := g.sourceSlot(ctx, consumer, attempt.Run); err != nil {
		return err
	}
	key, err := proof.RunConsumerKey(consumer)
	if err != nil {
		return fmt.Errorf("credit consumer: %w", err)
	}
	if g.detached == nil {
		if readErr := g.readDetachments(ctx); readErr != nil {
			return readErr
		}
	}
	if g.detached[deliveryConsumer{id, key}] {
		return proof.ErrForbidden
	}
	return nil
}

// Keep both independent rulings with the observation. A command exit cannot
// overrule a failed assertion, and a stale review cannot revive a retired run.
func (g *proofGraph) deliveryReview(
	record *proof.Record,
	pair *v1.ProofRecord_Verdicts,
	claim *v1.DeliveryRequirement,
) {
	if claim == nil || g.retired[record.Id] || g.retired[record.GetResult().DecisionId] {
		return
	}
	for _, item := range claim.Evidence {
		if !item.Applicable || item.Change != record.Scope.Change ||
			(!slices.Contains(pair.Assertion.GetObservationIds(), item.Run) && !slices.Contains(pair.Execution.GetObservationIds(), item.Run)) {
			continue
		}
		obs := g.nodes[item.Run].GetObservation()
		if obs == nil || !containsConsumer(g.nodes[obs.AttemptId].GetAttempt().Consumers, pair.Receiver) {
			continue
		}
		describeReview(item, record.Id, pair)
	}
}

func describeReview(item *v1.DeliveryProof, id string, pair *v1.ProofRecord_Verdicts) {
	item.Reason += fmt.Sprintf(
		" [review %s, execution %s, assertion %s]",
		id,
		pair.Execution.GetOutcome(),
		pair.Assertion.GetOutcome(),
	)
	applyReviewOutcomes(item, pair)
}

func applyReviewOutcomes(item *v1.DeliveryProof, pair *v1.ProofRecord_Verdicts) {
	for _, v := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if v.GetOutcome() == v1.ProofRecord_OUTCOME_FAILED {
			item.Verdict = evidence.VerdictFails
		}
		if item.Verdict == evidence.VerdictHolds &&
			(v.GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(v.GetUncertainties()) != 0) {
			item.Verdict = evidence.VerdictUndetermined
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
 WHERE r.contract=$1 AND r.contract_version=$2 AND r.plan=$3 AND a.retired_reason IS NULL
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
	for i, change := range plan.Changes {
		if change.Id == spec.Change && change.ReleasedRevision != spec.Candidate {
			return false
		}
		if len(spec.Delivery) == 0 {
			continue
		}
		member := spec.Delivery[i]
		auth := proof.AgreementRevision{
			Contract: g.delivery.Contract,
			Version:  change.AuthorizedVersion,
			Plan:     change.AuthorizedPlan,
		}
		if member.Change != change.Id || member.Repository != change.Repository || member.TargetRef != change.Target ||
			member.Candidate != change.ReleasedRevision ||
			member.Authorized != auth {
			return false
		}
	}
	return true
}

// loadPolicy checks these scope fields and the stored pin. The observation
// and its consumer still go through their own revision and credit checks.
func (g *deliveryProjection) deliveryPin(ctx context.Context, host string) error {
	scope := g.in.Scope
	key := deliveryPinKey{scope.Change, host, scope.Repository, scope.Base}
	if cached, ok := g.pins[key]; ok {
		g.pin, g.policy = cached.pin, cached.policy
		return nil
	}
	if err := g.loadPolicy(ctx, host); err != nil {
		return err
	}
	if g.pins == nil {
		g.pins = make(map[deliveryPinKey]deliveryPin)
	}
	g.pins[key] = deliveryPin{g.pin, g.policy}
	return nil
}

func (g *deliveryProjection) claimObservations(
	ctx context.Context,
	record *proof.Record,
	claims map[string]*v1.DeliveryRequirement,
	change *deliveryRevisions,
	key string,
) error {
	g.in.Scope = record.Scope
	if err := g.deliveryPin(ctx, change.Host); err != nil {
		return err
	}
	attempt := g.nodes[record.GetObservation().AttemptId].GetAttempt()
	for _, c := range attempt.GetConsumers() {
		claim := claims[c.Requirement]
		if claim == nil {
			continue
		}
		p, err := g.deliveryObservation(ctx, record, c, change, key)
		if err != nil {
			return err
		}
		claim.Evidence = append(claim.Evidence, p)
	}
	return nil
}

// The reservation identifies managed observations even during the interval
// between retaining a physical report and committing its independent review.
func (g *deliveryProjection) fulfillmentCredit(
	ctx context.Context,
	key string,
	record *proof.Record,
	consumer *proofConsumer,
	item *v1.DeliveryProof,
) error {
	var stage, gate, app, review string
	var identity []byte
	err := g.tx.QueryRowContext(ctx, `SELECT (run.reservation::json #>> '{stage}'),COALESCE(p.gate,''),
 COALESCE(p.application_id,''),COALESCE(p.verdict_id,''),a.identity_json
 FROM proof_runs run LEFT JOIN proof_stage_progress p ON p.stage_key=(run.reservation::json #>> '{stage}')
 AND p.obligation=$1 AND p.stage='fulfillment'
 LEFT JOIN proof_activations a ON a.activation_key=p.activation_key AND a.retired_reason IS NULL
 WHERE run.attempt_id=$2 AND (run.reservation::json #>> '{stage}')<>''
 ORDER BY p.revision DESC LIMIT 1`, consumer.Obligation, record.GetObservation().AttemptId).Scan(&stage, &gate, &app, &review, &identity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delivery review: %w", err)
	}
	if review == "" {
		if item.Verdict == evidence.VerdictHolds {
			item.Verdict = evidence.VerdictUndetermined
		}
		item.Reason += " [awaiting applicability and review]"
		return nil
	}
	if !g.reviewedDelivery(consumer, record.Id, app, review) || len(identity) == 0 {
		item.Applicable = false
		item.InapplicableReason = "superseded delivery review or activation"
		return nil
	}
	err = g.verifyDeliveryRun(ctx, key, record, stage, gate, identity)
	if err == nil {
		return g.creditShared(ctx, item, consumer, stage)
	}
	if errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrForbidden) || errors.Is(err, proof.ErrNotFound) {
		item.Applicable = false
		item.InapplicableReason = "delivery authority, inputs or placement changed"
		return nil
	}
	return err
}

func (g *deliveryProjection) verifyDeliveryRun(
	ctx context.Context,
	key string,
	record *proof.Record,
	stage, gate string,
	identity []byte,
) error {
	live := *g.proofGraph
	// The read is still assembling the evidence digest. Only the combination
	// and its actual sources participate in the execution fence.
	live.delivery = &v1.DeliveryRecord{Plan: g.delivery.Plan, Contract: g.delivery.Contract, Design: g.delivery.Design,
		Requirements: g.delivery.Requirements, State: PhaseVerifying, Snapshot: key + "."}
	if saved, ok := g.owners[stage]; ok {
		if saved.identity != string(identity) || saved.owner.key.Gate != gate ||
			!proto.Equal(saved.owner.scope(), record.Scope) {
			return proof.ErrIntegrity
		}
		live.owner = saved.owner
	} else {
		if err := live.bindDeliveryOwner(ctx, record.Scope, stage, gate, identity); err != nil {
			return err
		}
		if g.owners == nil {
			g.owners = make(map[string]checkedDeliveryOwner)
		}
		g.owners[stage] = checkedDeliveryOwner{string(identity), live.owner}
	}
	// Authority is shared. Each attempt and its measured result are distinct.
	physical, err := live.physical(ctx, g.nodes[record.GetObservation().AttemptId].GetAttempt())
	if err != nil {
		return err
	}
	return physical.measurement(record.GetObservation())
}

func (g *proofGraph) bindDeliveryOwner(
	ctx context.Context,
	scope *proofScope,
	stage, gate string,
	identity []byte,
) error {
	var spec proof.ActivationSpec
	if err := json.Unmarshal(identity, &spec); err != nil {
		return fmt.Errorf("delivery authority: %w", err)
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return fmt.Errorf("delivery identity: %w", err)
	}
	owner := &stageOwner{spec: spec, key: proof.StageKey{Activation: activation, Stage: fulfillmentStage, Gate: gate}}
	if owner.key.Key() != stage || !proto.Equal(owner.scope(), scope) {
		return proof.ErrIntegrity
	}
	g.owner = owner
	if bindingErr := g.checkBinding(false); bindingErr != nil {
		return bindingErr
	}
	return g.liveOwner(ctx)
}

func (g *proofGraph) reviewedDelivery(consumer *proofConsumer, id, app, review string) bool {
	applied := g.nodes[app]
	verdict := g.nodes[review].GetResult()
	pair := verdict.GetReview()
	return !g.retired[review] && !g.retired[app] && !g.retired[verdict.GetDecisionId()] &&
		!g.retired[applied.GetResult().GetDecisionId()] && applied.GetState() == v1.ProofRecord_OUTCOME_SUCCEEDED &&
		proto.Equal(
			pair.GetReceiver(),
			consumer,
		) && slices.Equal(applied.GetResult().GetApplicability().GetObservationIds(), []string{id}) &&
		slices.Equal(
			pair.GetExecution().GetObservationIds(),
			[]string{id},
		) && slices.Equal(pair.GetAssertion().GetObservationIds(), []string{id})
}
