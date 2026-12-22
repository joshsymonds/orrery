package store

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The receiver is authenticated by withApplication. Search only the frozen
// contract and candidate, never a global catalog of commands or results.
func (g *proofGraph) completedChecks(
	ctx context.Context,
	auth proof.RunAuthority,
	inputs map[string]proof.ResolvedInputs,
	out map[string][]proof.RecordedObservation,
	waiting map[string]proof.CheckProducer,
) error {
	if g.owner == nil || !g.sharesEvidence(auth) {
		return nil
	}
	eligible := g.measuredChecks(inputs)
	if len(eligible) == 0 {
		return nil
	}
	earlier, peers, err := g.checkSources(ctx, false)
	if err != nil {
		return err
	}
	if earlierErr := g.earlierChecks(ctx, auth.Isolation, eligible, earlier, out); earlierErr != nil {
		return earlierErr
	}
	for _, source := range peers {
		matched := g.matchingChecks(source.owner.binding, eligible)
		if len(matched) == 0 {
			continue
		}
		if waiting != nil {
			activeErr := source.activeChecks(ctx, auth.Isolation, matched, waiting)
			if activeErr != nil && !unavailablePeer(activeErr) {
				return activeErr
			}
		}
		if offerErr := source.offerChecks(ctx, auth.Isolation, matched, out, waiting); offerErr != nil {
			return offerErr
		}
	}
	return nil
}

// sharesEvidence refuses earlier results to a private, independent or fresh
// sample.
func (g *proofGraph) sharesEvidence(auth proof.RunAuthority) bool {
	return auth.Isolation == g.in.Scope.Repository && !auth.Independent && !auth.Fresh && auth.FreshnessID == ""
}

// checkSources separates this Change's other activations from its peers'.
func (g *proofGraph) checkSources(ctx context.Context, localOnly bool) (earlier, peers []*proofGraph, err error) {
	specs, err := g.peerSpecs(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, peer := range specs {
		if localOnly && peer.spec.Change != g.owner.spec.Change {
			continue
		}
		source, sourceErr := g.peerGraph(ctx, peer.spec, peer.stage)
		switch {
		case unavailablePeer(sourceErr):
		case sourceErr != nil:
			return nil, nil, sourceErr
		case peer.spec.Change == g.owner.spec.Change:
			earlier = append(earlier, source)
		default:
			peers = append(peers, source)
		}
	}
	return earlier, peers, nil
}

// repeatsChecks names the boundaries whose completed checks another
// activation can cite.
func repeatsChecks(stage string) bool {
	return stage == integrateKind || stage == TakeMainKind || stage == releaseKind
}

// earlierReview is one activation's current progress on a check. order is the
// ledger sequence of its review, or of its first inventory without a review.
type earlierReview struct {
	source *proofGraph
	row    proof.StageProgress
	order  int64
}

// earlierChecks offers this Change's own measurements from other attempts at
// the same candidate.
func (g *proofGraph) earlierChecks(
	ctx context.Context,
	isolation string,
	inputs map[string]proof.ResolvedInputs,
	sources []*proofGraph,
	out map[string][]proof.RecordedObservation,
) error {
	if len(sources) == 0 {
		return nil
	}
	reviews, err := g.earlierReviews(ctx, sources)
	if err != nil {
		return err
	}
	for id, in := range inputs {
		if len(out[id]) != 0 {
			continue
		}
		prior, priorErr := g.earlierCheck(ctx, isolation, in, reviews[id])
		if priorErr != nil {
			return priorErr
		}
		if prior.Observation != nil {
			out[id] = []proof.RecordedObservation{prior}
		}
	}
	return nil
}

// The newest attempt that reached the check speaks first. Never search past
// its failure or unresolved gate to find an older success.
func (g *proofGraph) earlierCheck(
	ctx context.Context,
	isolation string,
	in proof.ResolvedInputs,
	reviews []earlierReview,
) (proof.RecordedObservation, error) {
	var none proof.RecordedObservation
	for _, review := range reviews {
		if !g.matchesCheck(review.source.owner.binding, in.Receiver.Phase) {
			continue
		}
		verdicts := g.nodes[review.row.VerdictID].GetResult().GetReview()
		if review.row.Disposition != proof.Settled || !successfulPrior(verdicts) {
			return none, nil
		}
		// An attempt that borrowed its evidence is no physical source.
		// Its producer is older and is checked in its own right.
		prior, _, err := review.source.completedCheck(ctx, isolation, in)
		if err == nil || !unavailablePeer(err) {
			return prior, err
		}
	}
	return none, nil
}

// earlierReviews indexes current progress by obligation, newest first.
func (g *proofGraph) earlierReviews(ctx context.Context, sources []*proofGraph) (map[string][]earlierReview, error) {
	keys := make([]string, 0, len(sources))
	byKey := make(map[string]*proofGraph, len(sources))
	for _, source := range sources {
		key := source.owner.key.Key()
		keys = append(keys, key)
		byKey[key] = source
	}
	rows, err := g.q.CurrentStageProgress(ctx, keys)
	if err != nil {
		return nil, proofLookupError(err)
	}
	reviews := make(map[string][]earlierReview)
	for _, record := range rows {
		source := byKey[record.StageKey]
		row := progressOf(source.owner.key.Activation, record)
		if row.Key != source.owner.key || record.ActivationKey != row.Key.Activation.Key() {
			return nil, proof.ErrIntegrity
		}
		reviews[row.Obligation] = append(reviews[row.Obligation], earlierReview{
			source: source, row: row,
			order: max(g.stageOrder[record.StageKey], g.stageReviews[row.VerdictID]),
		})
	}
	for _, list := range reviews {
		slices.SortFunc(list, func(a, b earlierReview) int { return cmp.Compare(b.order, a.order) })
	}
	return reviews, nil
}

func (g *proofGraph) measuredChecks(inputs map[string]proof.ResolvedInputs) map[string]proof.ResolvedInputs {
	eligible := make(map[string]proof.ResolvedInputs)
	for id, in := range inputs {
		if g.peerPhase(in.Receiver, in.Actual) && proof.Measurement(in.Actual) != nil {
			eligible[id] = in
		}
	}
	return eligible
}

// Check the individual obligation's first phase even when a whole command
// cannot be mapped because other obligations have different first phases.
func (g *proofGraph) peerPhase(c *proofConsumer, m *v1.ProofRecord_Manifest) bool {
	if !g.owner.binding.RepeatsCheck(c.GetPhase(), m) {
		return false
	}
	ob, _, err := g.obligation(c)
	scope := ob.Scope
	return err == nil && scope.Required && !scope.Always && !scope.Fresh && !scope.AfterRelease &&
		len(scope.Phases) > 0 && scope.Phases[0] == c.Phase
}

func (g *proofGraph) matchingChecks(
	source proof.StageBinding,
	eligible map[string]proof.ResolvedInputs,
) map[string]proof.ResolvedInputs {
	matched := make(map[string]proof.ResolvedInputs)
	for id, in := range eligible {
		if g.matchesCheck(source, in.Receiver.Phase) {
			matched[id] = in
		}
	}
	return matched
}

// A release check only ever repeats the same release binding. The project maps
// composition checks to each other and says nothing about publication.
func (g *proofGraph) matchesCheck(source proof.StageBinding, phase string) bool {
	if g.owner.binding.Stage == releaseKind || source.Stage == releaseKind {
		return reflect.DeepEqual(g.owner.binding, source)
	}
	want, receiverOK := g.owner.binding.CompositionChecks(phase)
	have, sourceOK := source.CompositionChecks(phase)
	return receiverOK && sourceOK && reflect.DeepEqual(want, have)
}

func (g *proofGraph) peerGraph(ctx context.Context, spec proof.ActivationSpec, stage string) (*proofGraph, error) {
	want := g.owner.spec
	if spec.Actor != g.access.Principal.ID || !matchingPeer(spec, want) || !repeatsChecks(stage) ||
		stage == releaseKind && spec.Change != want.Change ||
		spec.Task != "" || spec.Requirement != "" || len(spec.Overlay)+len(spec.Delivery) > 0 {
		return nil, proof.ErrForbidden
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return nil, fmt.Errorf("peer activation: %w", err)
	}
	// Siblings inside one activation answer to siblingSource.
	if activation == g.owner.key.Activation {
		return nil, proof.ErrForbidden
	}
	key := proof.StageKey{Stage: stage, Activation: activation}
	owner := &stageOwner{key: key, spec: spec, writes: g.owner.writes}
	source, err := g.checkScope(ctx, owner.scope())
	if err != nil {
		return nil, err
	}
	source.owner = owner
	source.access.Stage = key
	if checkErr := source.checkBinding(false); checkErr != nil {
		return nil, checkErr
	}
	return source, nil
}

// Reuse this transaction's already authorized scope and pinned policy for
// the same Change. Another scope still requires its own authority check.
func (g *proofGraph) checkScope(ctx context.Context, scope *proofScope) (*proofGraph, error) {
	if !proto.Equal(scope, g.in.Scope) {
		return g.historical(ctx, scope)
	}
	source := *g
	source.historicalRun = true
	return &source, nil
}

// Only the physical producer may supply evidence. The producing verdict is
// not transferred. Verify every output before exposing a citation to a model.
func (g *proofGraph) completedCheck(
	ctx context.Context,
	isolation string,
	in proof.ResolvedInputs,
) (proof.RecordedObservation, *proof.Record, error) {
	var none proof.RecordedObservation
	row, err := g.lastProgress(ctx, proof.StageProgress{Key: g.owner.key, Obligation: in.Receiver.Obligation})
	if err != nil {
		return none, nil, err
	}
	app := g.nodes[row.ApplicationID].GetResult().GetApplicability()
	if len(app.GetObservationIds()) != 1 || app.Receiver.GetExpectation() != in.Receiver.Expectation ||
		app.Receiver.GetPhase() != in.Receiver.Phase {
		return none, nil, proof.ErrStale
	}
	id := app.ObservationIds[0]
	if !g.local(id, "observation") {
		return none, nil, proof.ErrStale
	}
	var data string
	err = g.tx.QueryRowContext(ctx, `SELECT r.reservation FROM proof_runs r JOIN proof_run_results x
 ON x.work_id=r.work_id AND x.generation=r.generation
 WHERE x.observation_id=$1 AND r.state='retired' AND r.isolation=$2`, id, isolation).Scan(&data)
	if err != nil {
		return none, nil, proofLookupError(err)
	}
	var r reservationIdentity
	if json.Unmarshal([]byte(data), &r) != nil || !r.sameCheck(g.owner.key, in) {
		return none, nil, proof.ErrStale
	}
	if checkErr := g.verifyPrior(ctx, &row, app.Receiver, id); checkErr != nil {
		return none, nil, checkErr
	}
	obs := g.nodes[id]
	attempt := g.nodes[obs.GetObservation().AttemptId]
	if !g.local(attempt.GetId(), "attempt") ||
		!slices.ContainsFunc(
			attempt.GetAttempt().GetConsumers(),
			func(c *v1.ProofRecord_Consumer) bool { return proto.Equal(c, app.Receiver) },
		) {
		return none, nil, proof.ErrForbidden
	}
	ref := &v1.ProofRecord_Applicability{Source: app.Receiver, SourceManifestId: obs.GetObservation().ManifestId}
	if checkErr := g.verifyObservation(
		ctx,
		ref,
		proof.ApplicationEvidence{Attempt: attempt, Observation: obs},
	); checkErr != nil {
		return none, nil, checkErr
	}
	return proof.RecordedObservation{Attempt: attempt, Observation: obs}, g.nodes[row.VerdictID], nil
}

func (r reservationIdentity) sameCheck(key proof.StageKey, in proof.ResolvedInputs) bool {
	var measured v1.ProofRecord_Manifest
	if proto.Unmarshal(r.Actual, &measured) != nil {
		return false
	}
	physical := proof.Measurement(&measured)
	if physical == nil || !bytes.Equal(physical, proof.Measurement(in.Actual)) {
		return false
	}
	// Retain strict comparison of the requested command and all reservation
	// fences. The two receiver seals are checked by their own stage graphs.
	in.Actual = &measured
	return r.matchesPrior(key, in)
}

// ErrStalePeerSource names a withdrawn producer or writer citation. Missing records,
// integrity failures and authority refusals must still stop the drive.
var ErrStalePeerSource = errors.New("withdrawn project check source")

// Reconstruct the original stage on every Apply and Check. A historical
// Change by itself has no authority to supply a stage-only obligation.
func (g *proofGraph) peerSource(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	if app.Source.Obligation != receiver.Obligation ||
		app.Source.Expectation != receiver.Expectation ||
		app.Source.Phase != receiver.Phase {
		return nil, proof.ErrForbidden
	}
	var raw []byte
	var stage, key string
	var retired sql.NullString
	err := g.tx.QueryRowContext(ctx, `SELECT a.identity_json,p.stage,p.stage_key,a.retired_reason FROM proof_run_results x
 JOIN proof_runs r ON r.work_id=x.work_id AND r.generation=x.generation
 JOIN proof_stage_progress p ON p.stage_key=(r.reservation::json #>> '{stage}')
 JOIN proof_activations a ON a.activation_key=p.activation_key
 WHERE x.observation_id=$1 AND r.state='retired' AND a.change_id=$2 AND a.candidate=$3
 AND p.obligation=$4`, app.ObservationId, app.Source.Scope.Change, g.in.Scope.Candidate, receiver.Obligation).
		Scan(&raw, &stage, &key, &retired)
	if err != nil {
		return nil, proofLookupError(err)
	}
	var spec proof.ActivationSpec
	if json.Unmarshal(raw, &spec) != nil {
		return nil, proof.ErrIntegrity
	}
	source, err := g.peerGraph(ctx, spec, stage)
	if err != nil {
		return nil, err
	}
	if key != source.owner.key.Key() || !g.matchesCheck(source.owner.binding, receiver.Phase) ||
		!source.local(app.ObservationId, "observation") {
		return nil, proof.ErrForbidden
	}
	if retired.Valid {
		return nil, fmt.Errorf(
			"%w for %s from Change %s: %s",
			ErrStalePeerSource,
			receiver.Obligation,
			spec.Change,
			retired.String,
		)
	}
	if checkErr := g.checkPriorRun(ctx, source.owner.key, app.ObservationId); checkErr != nil {
		return nil, checkErr
	}
	if checkErr := source.checkPrior(ctx, app.Source, app.ObservationId); checkErr != nil {
		return nil, checkErr
	}
	if spec.Change == g.in.Scope.Change {
		if checkErr := g.checkEarlier(ctx, source.owner.key, receiver); checkErr != nil {
			return nil, checkErr
		}
	}
	return source, nil
}

// A proposal can race another attempt. Recheck the same ordered progress as
// selection, once per receiving graph. A newer failed or unresolved check
// prevents silent use of an older pass, even with an explicit citation.
func (g *proofGraph) checkEarlier(ctx context.Context, key proof.StageKey, receiver *proofConsumer) error {
	if g.previousChecks == nil || g.previousKey != g.owner.key {
		sources, _, err := g.checkSources(ctx, true)
		if err != nil {
			return err
		}
		reviews, err := g.earlierReviews(ctx, sources)
		if err != nil {
			return err
		}
		g.previousKey, g.previousChecks = g.owner.key, reviews
	}
	for _, r := range g.previousChecks[receiver.Obligation] {
		if !g.matchesCheck(r.source.owner.binding, receiver.Phase) {
			continue
		}
		if r.source.owner.key == key {
			return nil
		}
		pair := g.nodes[r.row.VerdictID].GetResult().GetReview()
		if r.row.Disposition != proof.Settled || !successfulPrior(pair) {
			break
		}
	}
	return fmt.Errorf("%w: superseded attempt for %s", ErrStalePeerSource, receiver.Obligation)
}

type checkPeer struct {
	spec  proof.ActivationSpec
	stage string
}

// A reservation can predate its first progress row. Use the composition node
// kind as a lookup hint only. The exact stage key fences the run and its
// current progress, and peerSource reconstructs it from the retained proof.
func (g *proofGraph) peerSpecs(ctx context.Context) (specs []checkPeer, err error) {
	kinds := []string{integrateKind, TakeMainKind}
	release := g.owner.key.Stage == releaseKind
	if release {
		kinds = []string{releaseKind}
	}
	rows, err := g.tx.QueryContext(ctx, `SELECT a.identity_json,n.kind
 FROM proof_activations a JOIN delivery_changes d ON d.change_id=a.change_id
 JOIN epic_node_runs n ON n.epic=a.change_id AND n.path=convert_from(a.identity_json,'UTF8')::json->>'node'
 WHERE d.contract=$1 AND d.version=$2 AND d.revision=$3 AND a.activation_key<>$4 AND a.candidate=$5
 AND a.retired_reason IS NULL AND n.kind=ANY($6::text[]) AND (NOT $7::boolean OR a.change_id=$8)
 ORDER BY a.activation_key`, g.delivery.Contract, g.delivery.Version, g.delivery.Plan.Revision,
		g.owner.key.Activation.Key(), g.in.Scope.Candidate, kinds, release, g.in.Scope.Change)
	if err != nil {
		return nil, fmt.Errorf("find completed checks: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw []byte
		var peer checkPeer
		if err = rows.Scan(&raw, &peer.stage); err != nil {
			break
		}
		if json.Unmarshal(raw, &peer.spec) == nil {
			specs = append(specs, peer)
		}
	}
	if err = errors.Join(err, rows.Err()); err != nil {
		return nil, fmt.Errorf("read completed checks: %w", err)
	}
	return specs, nil
}

func matchingPeer(spec, want proof.ActivationSpec) bool {
	return spec.Actor == want.Actor &&
		spec.Repository == want.Repository &&
		spec.Candidate == want.Candidate &&
		spec.Design == want.Design &&
		spec.Original == want.Original &&
		spec.Host == want.Host &&
		spec.AgreementBase == want.AgreementBase &&
		spec.ExecutionBase == want.ExecutionBase &&
		spec.TargetRef == want.TargetRef &&
		spec.Authorized == want.Authorized &&
		spec.Effective == want.Effective &&
		spec.Snapshot == want.Snapshot &&
		spec.DeclarationDigest == want.DeclarationDigest &&
		spec.PolicyDigest == want.PolicyDigest
}

func unavailablePeer(err error) bool {
	return errors.Is(err, proof.ErrForbidden) || errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrIntegrity) ||
		errors.Is(err, proof.ErrUnavailable) ||
		errors.Is(err, proof.ErrNotFound)
}

func (g *proofGraph) offerChecks(
	ctx context.Context,
	isolation string,
	inputs map[string]proof.ResolvedInputs,
	out map[string][]proof.RecordedObservation,
	waiting map[string]proof.CheckProducer,
) error {
	for id, in := range inputs {
		if len(out[id]) != 0 {
			continue
		}
		prior, review, priorErr := g.completedCheck(ctx, isolation, in)
		if priorErr != nil && !unavailablePeer(priorErr) {
			return priorErr
		}
		if priorErr != nil {
			continue
		}
		pair := review.GetResult().GetReview()
		if successfulPrior(pair) {
			out[id] = []proof.RecordedObservation{prior}
		} else if waiting != nil {
			peer := waiting[id]
			if peer.Previous == "" || review.RecordedUnixMicros > peer.PreviousAt {
				peer.PreviousAt = review.RecordedUnixMicros
				peer.Previous = CapTurnText(fmt.Sprintf(
					"Earlier producer %s reported execution %s (%q) and assertion %s (%q). This review cannot supply credit.",
					g.in.Scope.Change,
					pair.Execution.Outcome,
					pair.Execution.Reason,
					pair.Assertion.Outcome,
					pair.Assertion.Reason,
				))
				waiting[id] = peer
			}
		}
	}
	return nil
}

// Look for an attached, live producer in the same authorized snapshot as
// completed observations. A restarted receiver never takes over its run.
func (g *proofGraph) activeChecks(
	ctx context.Context,
	isolation string,
	inputs map[string]proof.ResolvedInputs,
	waiting map[string]proof.CheckProducer,
) (err error) {
	if checkErr := g.liveOwner(ctx); checkErr != nil {
		return checkErr
	}
	if checkErr := g.registration(ctx, false); checkErr != nil {
		return checkErr
	}
	key := g.owner.key
	rows, err := g.tx.QueryContext(
		ctx,
		`SELECT r.work_id,r.generation,r.state,r.reservation,c.consumer_key,coalesce(e.created,0)
 FROM proof_runs r JOIN proof_run_consumers c USING(work_id,generation)
 LEFT JOIN evidence_captures e ON e.id=r.attempt_id
 WHERE r.isolation=$1 AND r.state IN ('reserved','running') AND c.detached=0
 AND COALESCE(r.reservation::json #>> '{stage}','')=$2 ORDER BY r.work_id,r.generation`,
		isolation,
		key.Key(),
	)
	if err != nil {
		return fmt.Errorf("active check: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		p := proof.CheckProducer{Stage: key.Key()}
		var raw, consumer []byte
		if err = rows.Scan(&p.Run.WorkID, &p.Run.Generation, &p.State, &raw, &consumer, &p.Since); err != nil {
			return fmt.Errorf("producer: %w", err)
		}
		var c proofConsumer
		if proto.Unmarshal(consumer, &c) != nil {
			return proof.ErrIntegrity
		}
		in, ok := inputs[c.Obligation]
		if !ok || waiting[c.Obligation].Stage != "" || c.Expectation != in.Receiver.Expectation ||
			c.Phase != in.Receiver.Phase || !proto.Equal(c.Scope, g.in.Scope) {
			continue
		}
		var r reservationIdentity
		if json.Unmarshal(raw, &r) != nil {
			return proof.ErrIntegrity
		}
		if r.sameCheck(key, in) {
			previous := waiting[c.Obligation]
			p.Previous, p.PreviousAt = previous.Previous, previous.PreviousAt
			waiting[c.Obligation] = p
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read producers: %w", err)
	}
	return nil
}

// ReopenWithdrawnChecks appends a new revision only for settlements whose
// source is still withdrawn under the live receiver's write authority.
// The prior application and verdict remain in the stage history.
func (s *Store) ReopenWithdrawnChecks(ctx context.Context, auth proof.RunAuthority) error {
	key := auth.Access.Stage
	if !repeatsChecks(key.Stage) && key.Stage != writerGateStage {
		return proof.ErrForbidden
	}
	return s.stageTransaction(ctx, auth, key, nil, func(g *proofGraph) error {
		rows, err := g.q.CurrentStageProgress(ctx, []string{key.Key()})
		if err != nil {
			return proofLookupError(err)
		}
		for _, record := range rows {
			last := progressOf(key.Activation, record)
			if last.Key != key || record.ActivationKey != key.Activation.Key() {
				return proof.ErrIntegrity
			}
			if reopenErr := g.reopenWithdrawnCheck(ctx, last); reopenErr != nil {
				return reopenErr
			}
		}
		return nil
	})
}

func (g *proofGraph) reopenWithdrawnCheck(ctx context.Context, last proof.StageProgress) error {
	if last.Disposition != proof.Settled {
		return nil
	}
	err := g.verifyProgress(ctx, &last)
	if !errors.Is(err, ErrStalePeerSource) {
		return err
	}
	return g.appendProgress(ctx, last, proof.StageProgress{
		Key: last.Key, Obligation: last.Obligation, Revision: last.Revision + 1,
		Disposition: proof.Outstanding, Explanation: err.Error(),
	})
}
