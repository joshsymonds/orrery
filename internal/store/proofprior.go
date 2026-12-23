package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// StagePriors offers settled sibling observations and authorized project checks.
// The caller's progress snapshot is a lookup hint. Read all candidates under
// one authorized snapshot and never use a prior verdict as the new verdict.
func (s *Store) StagePriors(
	ctx context.Context,
	auth proof.RunAuthority,
	inputs map[string]proof.ResolvedInputs,
	rows []proof.StageProgress,
	waiting map[string]proof.CheckProducer,
) (proof.PriorOffers, error) {
	key := auth.Access.Stage
	scope, candidates := priorCandidates(key, inputs, rows)
	if scope == nil {
		return proof.PriorOffers{}, nil
	}
	out := make(map[string][]proof.RecordedObservation)
	offers := proof.PriorOffers{ByObligation: out}
	err := s.withApplication(
		ctx,
		auth.Access,
		proof.Append{Scope: scope, Actor: auth.Access.Principal.ID},
		func(ctx context.Context, g *proofGraph) error {
			if key.Stage == writerGateStage {
				return g.offerWriterChecks(ctx, s.read.slow.logger, auth, inputs, &offers)
			}
			for _, row := range candidates {
				prior, err := g.priorCandidate(ctx, auth.Isolation, inputs[row.Obligation], row)
				if err != nil {
					return err
				}
				if prior.Observation != nil {
					out[row.Obligation] = append(out[row.Obligation], prior)
				}
			}
			if key.Stage == fulfillmentStage {
				return nil
			}
			return g.completedChecks(ctx, auth, inputs, out, waiting)
		},
	)
	return offers, err
}

func priorCandidates(
	key proof.StageKey,
	inputs map[string]proof.ResolvedInputs,
	rows []proof.StageProgress,
) (*proofScope, []proof.StageProgress) {
	var scope *proofScope
	var candidates []proof.StageProgress
	for _, row := range rows {
		in, ok := inputs[row.Obligation]
		if !ok || row.Key == key || row.Disposition != proof.Settled {
			continue
		}
		eligible := row.Key.Activation == key.Activation
		if key.Stage == fulfillmentStage {
			eligible = row.Key.Stage == key.Stage && row.Key.Gate == key.Gate
		}
		if eligible {
			scope = in.Receiver.Scope
			candidates = append(candidates, row)
		}
	}
	if repeatsChecks(key.Stage) || key.Stage == writerGateStage {
		for _, in := range inputs {
			scope = in.Receiver.Scope
			break
		}
	}
	return scope, candidates
}

func (g *proofGraph) priorCandidate(
	ctx context.Context,
	isolation string,
	in proof.ResolvedInputs,
	row proof.StageProgress,
) (proof.RecordedObservation, error) {
	var none proof.RecordedObservation
	app := g.nodes[row.ApplicationID].GetResult().GetApplicability()
	if len(app.GetObservationIds()) != 1 || !g.priorReceiver(app.Receiver, in.Receiver) {
		return none, nil
	}
	id := app.ObservationIds[0]
	var data string
	err := g.tx.QueryRowContext(ctx, `SELECT r.reservation FROM proof_runs r
 JOIN proof_run_results x ON x.work_id=r.work_id AND x.generation=r.generation
 WHERE x.observation_id=$1 AND r.state='retired' AND r.isolation=$2 AND COALESCE((r.reservation::json #>> '{stage}'),'')=$3`, id, isolation, row.Key.Key()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return none, nil
	}
	if err != nil {
		return none, fmt.Errorf("prior reservation: %w", err)
	}
	var identity reservationIdentity
	if err = json.Unmarshal([]byte(data), &identity); err != nil {
		return none, fmt.Errorf("prior identity: %w", err)
	}
	if !identity.matchesPrior(row.Key, in) {
		return none, nil
	}
	source, err := g.siblingSource(ctx, row.Key, app.Receiver, id)
	if err != nil {
		if errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrForbidden) || errors.Is(err, proof.ErrIntegrity) ||
			errors.Is(err, proof.ErrUnavailable) {
			return none, nil
		}
		return none, err
	}
	obs := source.nodes[id]
	return proof.RecordedObservation{Observation: obs, Attempt: source.nodes[obs.GetObservation().AttemptId]}, nil
}

func (r reservationIdentity) matchesPrior(key proof.StageKey, in proof.ResolvedInputs) bool {
	if r.Stage != key.Key() || r.Fresh || r.Freshness != "" || r.Private != "" || len(r.Unknowns)+len(in.Unknowns) > 0 {
		return false
	}
	enc := proto.MarshalOptions{Deterministic: true}
	requested, err := enc.Marshal(in.Requested)
	if err != nil || !bytes.Equal(requested, r.Requested) {
		return false
	}
	actual, err := enc.Marshal(in.Actual)
	return err == nil && bytes.Equal(actual, r.Actual)
}

func (g *proofGraph) priorReceiver(a, b *proofConsumer) bool {
	if a == nil || b == nil {
		return false
	}
	c := proto.CloneOf(a)
	c.ConsumerId = b.ConsumerId
	if g.owner.key.Stage == fulfillmentStage && a.Requirement != "" && b.Requirement == g.owner.spec.Requirement {
		c.Requirement = b.Requirement
	}
	return proto.Equal(c, b)
}

// Resolve the physical producer only, never a chain of reused reviews.
// Recheck its live binding, attached ownership and settled application at use.
func (g *proofGraph) siblingSource(
	ctx context.Context,
	key proof.StageKey,
	consumer *proofConsumer,
	id string,
) (*proofGraph, error) {
	if g.owner == nil || key == g.owner.key {
		return nil, proof.ErrForbidden
	}
	if g.owner.key.Stage == fulfillmentStage {
		want, ok := g.owner.key.ForRequirement(consumer.GetRequirement())
		if !ok || want != key || g.owner.binding.Scope.Always {
			return nil, proof.ErrForbidden
		}
	} else if key.Activation != g.owner.key.Activation {
		return nil, proof.ErrForbidden
	}
	owner, err := decodeOwner(key)
	if err != nil {
		return nil, err
	}
	source := *g
	source.owner = owner
	source.access.Stage = key
	owner.writes = g.owner.writes
	if !source.local(id, "observation") {
		return nil, proof.ErrStale
	}
	if stageErr := g.checkSiblingStage(ctx, &source); stageErr != nil {
		return nil, stageErr
	}
	if !shareableBinding(owner.binding) || !shareableBinding(g.owner.binding) {
		return nil, proof.ErrForbidden
	}
	if priorErr := source.checkPrior(ctx, consumer, id); priorErr != nil {
		return nil, priorErr
	}
	return &source, nil
}

// earlierReleaseKeys checked the registration, digest and history for
// this exact activation. Its sibling shares that authority but must bind
// its own gate. An old cursor cannot pass the live launch check.
func (g *proofGraph) checkSiblingStage(ctx context.Context, source *proofGraph) error {
	read := g.owner.source.reading
	if read.activation.Key() == "" {
		return source.checkStage(ctx, false)
	}
	key := source.owner.key
	if !g.owner.release || key.Stage != releaseKind || key.Activation != read.activation ||
		!proto.Equal(source.owner.scope(), g.in.Scope) {
		return proof.ErrForbidden
	}
	if err := source.checkBinding(false); err != nil {
		return err
	}
	if source.owner.binding.Scope.Always {
		return proof.ErrForbidden
	}
	return nil
}

func (g *proofGraph) checkPrior(ctx context.Context, consumer *proofConsumer, id string) error {
	progress, err := g.lastProgress(
		ctx,
		proof.StageProgress{Key: g.owner.key, Obligation: consumer.Obligation},
	)
	if err != nil {
		return err
	}
	if verifyErr := g.verifyPrior(ctx, &progress, consumer, id); verifyErr != nil {
		return verifyErr
	}
	if !successfulPrior(progress.Verdicts) {
		return proof.ErrStale
	}
	return nil
}

// A verified negative review can inform selection but never grant credit.
func (g *proofGraph) verifyPrior(
	ctx context.Context,
	progress *proof.StageProgress,
	consumer *proofConsumer,
	id string,
) error {
	app := g.nodes[progress.ApplicationID].GetResult().GetApplicability()
	if progress.Disposition != proof.Settled || !proto.Equal(app.GetReceiver(), consumer) ||
		!slices.Equal(app.GetObservationIds(), []string{id}) {
		return proof.ErrStale
	}
	// Check the producer at selection and again at application. A replacement
	// retires the generation before its successor supersedes the attempt.
	if err := g.checkPriorRun(ctx, g.owner.key, id); err != nil {
		return err
	}
	if creditErr := g.runCredit(ctx, id, consumer); creditErr != nil {
		return creditErr
	}
	return g.verifyProgress(ctx, progress)
}

func successfulPrior(pair *v1.ProofRecord_Verdicts) bool {
	for _, v := range []*v1.ProofRecord_Verdict{pair.GetExecution(), pair.GetAssertion()} {
		if v.GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(v.Uncertainties) > 0 {
			return false
		}
	}
	return true
}

func (g *proofGraph) peerSide(side proof.ApplicationSide) bool {
	ob := side.Obligation.GetObligation()
	return proof.PeerObligation(ob) && g.peerPhase(ob.Consumer, side.Manifest.GetManifest())
}

func (g *proofGraph) compatibleSource(source *proofGraph, chain proof.ApplicationEvidence) bool {
	if source == g || source.owner == nil {
		return true
	}
	if g.owner.key.Stage == writerGateStage && source.owner.key.Activation != g.owner.key.Activation {
		return g.compatibleWriterChecks(chain)
	}
	if g.owner.key.Stage == fulfillmentStage {
		return proof.FulfillmentCheck(chain.Receiver.Obligation.GetObligation()) &&
			proof.FulfillmentCheck(chain.Source.Obligation.GetObligation()) &&
			proto.Equal(chain.Source.Manifest.GetManifest(), chain.Receiver.Manifest.GetManifest())
	}
	// Each activation seals its own review. Only the physical inputs can match,
	// whether the other activation belongs to a peer or to an earlier attempt.
	if source.owner.key.Activation != g.owner.key.Activation {
		measurement := proof.Measurement(chain.Source.Manifest.GetManifest())
		return measurement != nil &&
			bytes.Equal(measurement, proof.Measurement(chain.Receiver.Manifest.GetManifest())) &&
			g.peerSide(chain.Receiver) && source.peerSide(chain.Source)
	}
	return proof.ReusableCheck(chain.Receiver.Obligation.GetObligation()) &&
		proof.ReusableCheck(chain.Source.Obligation.GetObligation()) &&
		proto.Equal(chain.Source.Manifest.GetManifest(), chain.Receiver.Manifest.GetManifest())
}

// ErrStaleFulfillmentSource identifies a receiver whose physical source
// has gone away, even when the receiver's own measurements still match.
var ErrStaleFulfillmentSource = errors.New("stale fulfillment source")

func (g *proofGraph) priorSource(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	if g.owner.key.Stage == fulfillmentStage {
		key, ok := g.owner.key.ForRequirement(app.Source.GetRequirement())
		if !ok {
			return nil, proof.ErrForbidden
		}
		source, err := g.siblingSource(ctx, key, app.Source, app.ObservationId)
		if errors.Is(err, proof.ErrStale) {
			return nil, fmt.Errorf("%w: %w", ErrStaleFulfillmentSource, err)
		}
		return source, err
	}
	policy, err := g.policy.Policy(&g.pin)
	if err != nil {
		return nil, fmt.Errorf("prior binding: %w", err)
	}
	for _, binding := range policy.Bindings {
		key := proof.StageKey{Activation: g.owner.key.Activation, Stage: binding.Stage, Gate: binding.Gate}
		if key != g.owner.key && (&stageOwner{key: key, writes: g.owner.writes}).owns(app.ObservationId) {
			source, sourceErr := g.siblingSource(ctx, key, app.Source, app.ObservationId)
			return g.borrowed(source, app.ObservationId, sourceErr)
		}
	}
	if !repeatsChecks(g.owner.key.Stage) {
		return nil, proof.ErrForbidden
	}
	source, err := g.peerSource(ctx, app, receiver)
	return g.borrowed(source, app.ObservationId, err)
}

// borrowed records which physical run a release cursor's receipt traced to.
func (g *proofGraph) borrowed(source *proofGraph, observation string, err error) (*proofGraph, error) {
	if read := &g.owner.source.reading; read.activation.Key() != "" && err == nil {
		read.observation = observation
	}
	return source, err
}

func shareableBinding(binding proof.StageBinding) bool {
	return !binding.Scope.Fresh && !binding.Scope.AfterRelease
}

const completedPriorRun = ` FROM proof_runs r
 JOIN proof_run_results x ON x.work_id=r.work_id AND x.generation=r.generation
 WHERE r.state='retired' AND r.isolation=$2
 AND EXISTS (SELECT 1 FROM proof_run_events e WHERE e.work_id=r.work_id
 AND e.generation=r.generation AND e.event_id LIKE 'complete:%' OFFSET 0)
 AND (r.reservation::json #>> '{freshness}')='' AND (r.reservation::jsonb -> 'fresh')::boolean=FALSE
 AND (r.reservation::json #>> '{private}')='' AND r.reservation::json->'unknowns' IS NOT NULL
 AND json_array_length(COALESCE((r.reservation::json->>'unknowns')::json,'[]'::json))=0`

// A citation alone cannot expose a private attempt, an unfinished execution
// or a measurement from a different stage.
func (g *proofGraph) checkPriorRun(ctx context.Context, key proof.StageKey, id string) error {
	var ok bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+completedPriorRun+
		` AND x.observation_id=$1 AND COALESCE((r.reservation::json #>> '{stage}'),'')=$3)`,
		id, g.owner.spec.Repository, key.Key()).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check completed reservation: %w", err)
	}
	if !ok {
		return proof.ErrForbidden
	}
	return nil
}
