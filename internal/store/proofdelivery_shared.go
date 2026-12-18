package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type deliveryProjection struct {
	*proofGraph
	shared   map[string][]sharedReview
	pins     map[deliveryPinKey]deliveryPin
	owners   map[string]checkedDeliveryOwner
	detached map[deliveryConsumer]bool
}

// These facts belong to one delivery read. Never carry them across
// transactions, writes, or a wait for a verifier.
type deliveryPinKey struct{ change, host, repository, base string }
type deliveryPin struct {
	pin    proof.Pin
	policy *proof.StagePin
}
type checkedDeliveryOwner struct {
	identity string
	owner    *stageOwner
}

type sharedReview struct {
	claim          *v1.DeliveryRequirement
	source         *proofConsumer
	stage, verdict string
}

// Find reviews for receivers that were absent at launch. Read their current
// progress together, and only when the history contains such a review.
func (g *deliveryProjection) indexShared(
	ctx context.Context,
	ids []string,
	claims map[string]*v1.DeliveryRequirement,
	key string,
) (err error) {
	reviews := g.indirectReviews(ids, claims, key)
	if len(reviews) == 0 {
		return nil
	}
	rows, err := g.tx.QueryContext(ctx, `SELECT p.stage_key,p.gate,p.application_id,p.verdict_id,a.identity_json
 FROM proof_records v JOIN proof_writes w ON w.seq=v.write_seq
 JOIN proof_stage_progress p ON p.stage_key=split_part(w.write_id,'/',2) AND p.verdict_id=v.id
 JOIN proof_activations a USING(activation_key)
 WHERE v.id=ANY($1::text[]) AND p.stage='fulfillment' AND p.disposition='settled'
 AND a.retired_reason IS NULL AND NOT EXISTS (SELECT 1 FROM proof_stage_progress n
 WHERE n.stage_key=p.stage_key AND n.obligation=p.obligation AND n.revision>p.revision)
 ORDER BY p.stage_key,p.obligation`, pq.Array(reviews))
	if err != nil {
		return fmt.Errorf("shared reviews: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	g.shared = make(map[string][]sharedReview)
	for rows.Next() {
		var stage, gate, app, review string
		var raw []byte
		if err = rows.Scan(&stage, &gate, &app, &review, &raw); err != nil {
			return fmt.Errorf("read shared review: %w", err)
		}
		var spec proof.ActivationSpec
		if err = json.Unmarshal(raw, &spec); err != nil {
			return fmt.Errorf("shared receiver: %w", err)
		}
		activation, freezeErr := proof.FreezeActivation(spec)
		if freezeErr != nil {
			return fmt.Errorf("shared activation: %w", freezeErr)
		}
		k := proof.StageKey{Activation: activation, Stage: fulfillmentStage, Gate: gate}
		pair := g.nodes[review].GetResult().GetReview()
		id := pair.Execution.ObservationIds[0]
		decision := g.nodes[g.nodes[app].GetResult().GetDecisionId()].GetDecision()
		source := g.nodes[decision.GetRequestRecordId()].GetRequest().GetApplicability().GetSource()
		producer, ok := k.ForRequirement(source.GetRequirement())
		if !ok || k.Key() != stage || spec.Requirement != pair.Receiver.Requirement ||
			!g.reviewedDelivery(pair.Receiver, id, app, review) {
			continue
		}
		g.shared[id] = append(g.shared[id], sharedReview{claims[spec.Requirement], source, producer.Key(), review})
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list shared reviews: %w", err)
	}
	return nil
}

// Called only after checking the physical run and producer. The receiver's
// live activation has to match that producer exactly except for the claim.
// Start from the measurement before either assertion verdict is applied.
func (g *deliveryProjection) creditShared(
	ctx context.Context,
	item *v1.DeliveryProof,
	consumer *proofConsumer,
	stage string,
) error {
	for _, r := range g.shared[item.Run] {
		if r.stage != stage || !proto.Equal(r.source, consumer) {
			continue
		}
		pair := g.nodes[r.verdict].GetResult().GetReview()
		if err := g.liveConsumer(ctx, item.Run, pair.Receiver); err != nil {
			if errors.Is(err, proof.ErrForbidden) || errors.Is(err, proof.ErrStale) ||
				errors.Is(err, proof.ErrInvalid) {
				continue
			}
			return err
		}
		shared := proto.CloneOf(item)
		shared.Requirement = r.claim.Id
		describeReview(shared, r.verdict, pair)
		r.claim.Evidence = append(r.claim.Evidence, shared)
	}
	return nil
}

func (g *deliveryProjection) indirectReviews(
	ids []string,
	claims map[string]*v1.DeliveryRequirement,
	key string,
) []string {
	var reviews []string
	for _, id := range ids {
		r := g.nodes[id]
		pair := r.GetResult().GetReview()
		if pair == nil || r.Scope.DeliverySnapshot == "" || !matchesCombination(r.Scope, key) ||
			claims[pair.Receiver.GetRequirement()] == nil || len(pair.Execution.GetObservationIds()) != 1 {
			continue
		}
		obs := g.nodes[pair.Execution.ObservationIds[0]].GetObservation()
		if obs != nil && !containsConsumer(g.nodes[obs.AttemptId].GetAttempt().GetConsumers(), pair.Receiver) {
			reviews = append(reviews, id)
		}
	}
	return reviews
}

// A delivery can credit the same observation to several different receivers.
// Check each exact pair against cancellations in this transaction's history.
type deliveryConsumer struct{ observation, key string }

func (g *deliveryProjection) readDetachments(ctx context.Context) (err error) {
	var ids []string
	for id, r := range g.nodes {
		if r.GetObservation() != nil {
			ids = append(ids, id)
		}
	}
	rows, err := g.tx.QueryContext(ctx, `-- name: DeliveryDetachments :many
SELECT r.observation_id,c.consumer_key
 FROM proof_run_results r JOIN proof_run_consumers c ON c.work_id=r.work_id
 WHERE r.observation_id=ANY($1::text[]) AND c.detached=1`, pq.Array(ids))
	if err != nil {
		return fmt.Errorf("check delivery cancellations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	g.detached = make(map[deliveryConsumer]bool)
	for rows.Next() {
		var c deliveryConsumer
		if err = rows.Scan(&c.observation, &c.key); err != nil {
			return fmt.Errorf("read delivery cancellation: %w", err)
		}
		g.detached[c] = true
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list delivery cancellations: %w", err)
	}
	return nil
}
