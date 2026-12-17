package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func (g *proofGraph) local(id, kind string) bool {
	record := g.nodes[id]
	return record != nil && !g.retired[id] && (g.owner == nil || g.owner.owns(id)) &&
		proto.Equal(record.Scope, g.in.Scope) && proofArm(record) == kind
}

func (g *proofGraph) validate(ctx context.Context, record *proof.Record) error {
	switch {
	case record.GetDeclaration() != nil:
		return g.declaration(record.GetDeclaration())
	case record.GetManifest() != nil:
		return g.manifest(record.GetManifest())
	case record.GetAttempt() != nil:
		return g.attempt(ctx, record)
	case record.GetObservation() != nil:
		return g.observation(ctx, record)
	}
	receiver := g.receiver(record)
	if err := g.consumer(ctx, receiver); err != nil {
		return err
	}
	switch {
	case record.GetObligation() != nil || record.GetExpectation() != nil:
		return g.expected(record, receiver)
	case record.GetLink() != nil:
		return g.link(ctx, record.GetLink())
	default:
		return g.operation(ctx, record, receiver)
	}
}

func (g *proofGraph) expected(record *proof.Record, consumer *proofConsumer) error {
	ob, witness, err := g.obligation(consumer)
	if err != nil {
		return err
	}
	if exp := record.GetExpectation(); exp != nil {
		return matchExpectation(exp, witness)
	}
	claim := g.claim(consumer.Requirement)
	if g.taskOnly(consumer) {
		claim = g.owner.item.Conclusion
	}
	row := record.GetObligation()
	if row == nil || !g.local(row.DeclarationId, "declaration") || row.Recipe != ob.Recipe ||
		row.Claim != claim {
		return proof.ErrInvalid
	}
	if row.Required != ob.Scope.Required || row.Always != ob.Scope.Always || row.Fresh != ob.Scope.Fresh ||
		row.AfterRelease != ob.Scope.AfterRelease {
		return proof.ErrInvalid
	}
	return g.expectations(row.ExpectationIds, consumer)
}

func (g *proofGraph) expectations(ids []string, consumer *proofConsumer) error {
	if len(ids) == 0 {
		return proof.ErrInvalid
	}
	for _, id := range ids {
		if !g.local(id, "expectation") || !proto.Equal(g.receiver(g.nodes[id]), consumer) {
			return proof.ErrForbidden
		}
	}
	return nil
}

func (g *proofGraph) manifest(m *v1.ProofRecord_Manifest) error {
	if m.DeclarationSha256 != g.pin.SHA256 || m.Digest == "" {
		return proof.ErrIntegrity
	}
	for _, recipe := range g.pin.Effective.Recipes {
		if recipe.ID == m.Recipe && recipe.Directory == m.Directory && slices.Equal(recipe.Argv, m.Argv) {
			return nil
		}
	}
	return proof.ErrInvalid
}

func (g *proofGraph) batch(ctx context.Context, manifest string, consumers []*proofConsumer) error {
	if !g.local(manifest, "manifest") || len(consumers) == 0 {
		return proof.ErrInvalid
	}
	for _, consumer := range consumers {
		if err := g.consumer(ctx, consumer); err != nil {
			return err
		}
		ob, _, err := g.obligation(consumer)
		if err != nil {
			return err
		}
		if ob.Recipe != g.nodes[manifest].GetManifest().Recipe {
			return proof.ErrInvalid
		}
	}
	return nil
}

func samePhysical(attempt, b *v1.ProofRecord_Attempt) bool {
	return attempt.Run != "" && attempt.Run == b.Run || attempt.Check != "" && attempt.Check == b.Check ||
		attempt.Capture != "" && attempt.Capture == b.Capture ||
		attempt.WardenAttempt != "" && attempt.WardenAttempt == b.WardenAttempt
}

func (g *proofGraph) attempt(ctx context.Context, record *proof.Record) error {
	attempt := record.GetAttempt()
	if attempt.AttemptId != record.Id || len(record.SupersedesIds) > 1 {
		return proof.ErrInvalid
	}
	if err := g.batch(ctx, attempt.ManifestId, attempt.Consumers); err != nil {
		return err
	}
	generation := int64(1)
	if len(record.SupersedesIds) > 0 {
		prior := g.nodes[record.SupersedesIds[0]].GetAttempt()
		if ownerErr := g.checkManaged(ctx, prior.AttemptId, "start"); ownerErr != nil {
			return ownerErr
		}
		if !sameAttemptLine(prior, attempt) {
			return proof.ErrForbidden
		}
		generation = prior.Generation + 1
	}
	if attempt.Generation != generation {
		return proof.ErrStale
	}
	for _, other := range g.nodes {
		if other != record && other.GetAttempt() != nil && samePhysical(attempt, other.GetAttempt()) {
			return proof.ErrConflict
		}
	}
	_, err := g.physical(ctx, attempt)
	return err
}

func sameSubject(before, after *proofConsumer) bool {
	if before == nil || after == nil {
		return before == after
	}
	return before.Requirement == after.Requirement && before.Task == after.Task && before.Phase == after.Phase &&
		before.GetSlot() == after.GetSlot() &&
		before.Obligation == after.Obligation &&
		before.Expectation == after.Expectation
}

func sameAttemptLine(before, after *v1.ProofRecord_Attempt) bool {
	for _, prior := range before.Consumers {
		for _, next := range after.Consumers {
			if sameSubject(prior, next) {
				return true
			}
		}
	}
	return false
}

func (g *proofGraph) observation(ctx context.Context, record *proof.Record) error {
	obs := record.GetObservation()
	if !g.local(obs.AttemptId, "attempt") || !g.local(obs.ManifestId, "manifest") {
		return proof.ErrStale
	}
	attempt := g.nodes[obs.AttemptId].GetAttempt()
	if ownerErr := g.checkManaged(ctx, obs.AttemptId, "retain"); ownerErr != nil {
		return ownerErr
	}
	if obs.ManifestId != attempt.ManifestId || !validOutcome(obs.Integrity) {
		return proof.ErrInvalid
	}
	for _, other := range g.nodes {
		if g.runOp != "retain" && other != record && other.GetObservation().GetAttemptId() == obs.AttemptId {
			return proof.ErrConflict
		}
	}
	if err := g.batch(ctx, attempt.ManifestId, attempt.Consumers); err != nil {
		return err
	}
	physical, err := g.physical(ctx, attempt)
	if err != nil {
		return err
	}
	if measurementErr := physical.measurement(obs); measurementErr != nil {
		return measurementErr
	}
	for _, member := range obs.Members {
		if memberErr := g.reported(member, attempt); memberErr != nil {
			return memberErr
		}
	}
	return nil
}

// A command may report additional members. It cannot bind them to a different expected witness.
func (g *proofGraph) reported(member *v1.ProofRecord_Member, attempt *v1.ProofRecord_Attempt) error {
	if member.GetName() == "" || !validOutcome(member.GetState()) {
		return proof.ErrInvalid
	}
	if member.Witness == "" {
		return nil
	}
	for _, consumer := range attempt.Consumers {
		_, witness, err := g.obligation(consumer)
		if err != nil {
			return err
		}
		if witness.ID == member.Witness && witness.Member == member.Name {
			return nil
		}
	}
	return proof.ErrForbidden
}

func (p physicalProof) measurement(obs *v1.ProofRecord_Observation) error {
	if obs.TimedOut != nil && p.timeout != (sql.NullBool{Valid: true, Bool: obs.GetTimedOut()}) {
		return proof.ErrIntegrity
	}
	if obs.ExitCode != nil && (!p.captured || int64(obs.GetExitCode()) != p.exit) {
		return proof.ErrIntegrity
	}
	if cost := obs.Cost; cost != nil {
		if cost.GetCpuMicros() < 0 || cost.GetElapsedMicros() < 0 || cost.GetUsdMicros() < 0 || cost.MeasuredBy == "" {
			return proof.ErrInvalid
		}
		if cost.CpuMicros != nil && (!p.cpu.Valid || p.cpu.Int64 != cost.GetCpuMicros()) {
			return proof.ErrIntegrity
		}
	}
	return p.outputs(obs)
}

func (p physicalProof) outputs(obs *v1.ProofRecord_Observation) error {
	for _, output := range observationOutputs(obs) {
		if output.GetRun() == "" || output.Run != p.run.ID {
			return proof.ErrForbidden
		}
		if _, err := resolveOutput(p.run, output); err != nil {
			return err
		}
	}
	return nil
}

func containsConsumer(consumers []*proofConsumer, consumer *proofConsumer) bool {
	return slices.ContainsFunc(consumers, func(other *proofConsumer) bool { return proto.Equal(other, consumer) })
}

// Only observations can cross Changes. No foreign judgment or execution authority travels with them.
func (g *proofGraph) source(ctx context.Context, id string) (*v1.ProofRecord_Attempt, error) {
	record := g.nodes[id]
	obs := record.GetObservation()
	if obs == nil {
		return nil, proof.ErrInvalid
	}
	if g.retired[id] || g.retired[obs.AttemptId] || g.retired[obs.ManifestId] {
		return nil, proof.ErrStale
	}
	if !proto.Equal(record.Scope.Effective, g.in.Scope.Effective) ||
		record.Scope.DeliverySnapshot != g.in.Scope.DeliverySnapshot {
		return nil, proof.ErrStale
	}
	if actorErr := g.actor(ctx, record.Scope.Change); actorErr != nil {
		return nil, actorErr
	}
	attempt := g.nodes[obs.AttemptId].GetAttempt()
	if attempt == nil {
		return nil, proof.ErrIntegrity
	}
	if err := g.candidate(ctx, record.Scope); err != nil {
		return nil, err
	}
	return g.sourceAttempt(ctx, record, attempt)
}

func (g *proofGraph) sourceAttempt(
	ctx context.Context,
	record *proof.Record,
	attempt *v1.ProofRecord_Attempt,
) (*v1.ProofRecord_Attempt, error) {
	if g.owner != nil && attempt.Capture != "" && g.owner.owns(attempt.AttemptId) {
		if _, err := g.physical(ctx, attempt); err != nil {
			return nil, err
		}
		return attempt, nil
	}
	for _, consumer := range attempt.Consumers {
		if !proto.Equal(consumer.Scope, record.Scope) {
			return nil, proof.ErrForbidden
		}
		if err := g.sourceSlot(ctx, consumer, attempt.Run); err != nil {
			return nil, err
		}
	}
	return attempt, nil
}

func (g *proofGraph) sourceSlot(ctx context.Context, consumer *proofConsumer, run string) error {
	if consumer.Task == "" {
		return nil
	}
	_, slot, err := g.taskSlot(ctx, consumer)
	if err != nil {
		return err
	}
	if run != "" && (slot == nil || slot.ID != run) {
		return proof.ErrStale
	}
	return nil
}

func (g *proofGraph) link(ctx context.Context, link *v1.ProofRecord_Link) error {
	from, to := g.nodes[link.FromId], g.nodes[link.ToId]
	if from == nil || to == nil || from == to || link.Relation == "" || g.retired[link.FromId] || g.retired[link.ToId] {
		return proof.ErrInvalid
	}
	if !proto.Equal(from.Scope, g.in.Scope) || !proto.Equal(g.receiver(from), link.Receiver) {
		return proof.ErrForbidden
	}
	return g.linkTarget(ctx, from, to, link)
}

func (g *proofGraph) linkTarget(ctx context.Context, from, to *proof.Record, link *v1.ProofRecord_Link) error {
	if to.GetObservation() != nil {
		if creditErr := g.runCredit(ctx, to.Id, link.Receiver); creditErr != nil {
			return creditErr
		}
		return g.observationLink(ctx, from, to, link.Receiver)
	}
	if !proto.Equal(to.Scope, g.in.Scope) {
		return proof.ErrForbidden
	}
	if other := g.receiver(to); other != nil && !proto.Equal(other, link.Receiver) {
		return proof.ErrForbidden
	}
	return nil
}

func (g *proofGraph) observationLink(ctx context.Context, from, to *proof.Record, receiver *proofConsumer) error {
	if g.strictApplication(from.Id) && from.GetResult().GetApplicability() != nil {
		if !slices.Contains(from.GetResult().GetApplicability().ObservationIds, to.Id) {
			return proof.ErrForbidden
		}
		return g.checkApplied(ctx, from.Id, receiver)
	}
	result := from.GetResult().GetReview()
	if result != nil && !slices.Contains(result.Execution.GetObservationIds(), to.Id) &&
		!slices.Contains(result.Assertion.GetObservationIds(), to.Id) {
		return proof.ErrForbidden
	}
	if result != nil {
		appID := g.nodes[g.nodes[from.GetResult().DecisionId].GetDecision().GetRequestRecordId()].GetRequest().
			GetReview().
			GetApplicabilityId()
		if g.strictApplication(appID) &&
			slices.Contains(g.nodes[appID].GetResult().GetApplicability().ObservationIds, to.Id) {
			return g.checkApplied(ctx, appID, receiver)
		}
	}
	_, err := g.source(ctx, to.Id)
	return err
}

func (g *proofGraph) operation(ctx context.Context, record *proof.Record, consumer *proofConsumer) error {
	if record.RequestId == "" {
		return proof.ErrInvalid
	}
	if req := record.GetRequest(); req != nil {
		if recovery := req.GetRecovery(); recovery != nil && g.retired[recovery.AttemptId] {
			return proof.ErrStale
		}
		return g.request(ctx, req)
	}
	decision := record
	if result := record.GetResult(); result != nil {
		if !g.local(result.DecisionId, "decision") {
			return proof.ErrInvalid
		}
		decision = g.nodes[result.DecisionId]
		if decision.RequestId != record.RequestId || proofArm(result) != proofArm(decision.GetDecision()) {
			return proof.ErrConflict
		}
	}
	choice := decision.GetDecision()
	if choice == nil || !g.local(choice.RequestRecordId, "request") {
		return proof.ErrInvalid
	}
	prior := g.nodes[choice.RequestRecordId]
	if prior.RequestId != record.RequestId || proofArm(prior.GetRequest()) != proofArm(choice) {
		return proof.ErrConflict
	}
	if prior.GetRequest().GetApplicability().GetRequired() != nil {
		return g.validateApplication(ctx, prior, decision, record.GetResult())
	}
	if err := g.request(ctx, prior.GetRequest()); err != nil {
		return err
	}
	return g.answer(ctx, prior.GetRequest(), choice, record.GetResult(), consumer, decision.Actor)
}

func (g *proofGraph) request(ctx context.Context, req *v1.ProofRecord_Request) error {
	switch op := req.Operation.(type) {
	case *v1.ProofRecord_Request_Selection:
		for _, id := range op.Selection.ObligationIds {
			if !g.local(id, "obligation") {
				return proof.ErrInvalid
			}
		}
		for _, id := range op.Selection.ManifestIds {
			if !g.local(id, "manifest") {
				return proof.ErrInvalid
			}
		}
	case *v1.ProofRecord_Request_Execution:
		if op.Execution.Generation <= 0 || !containsConsumer(op.Execution.Consumers, req.Receiver) {
			return proof.ErrInvalid
		}
		return g.batch(ctx, op.Execution.ManifestId, op.Execution.Consumers)
	case *v1.ProofRecord_Request_Recovery:
		return g.recovery(op.Recovery, req.Receiver)
	case *v1.ProofRecord_Request_Applicability:
		return g.applicationRequest(ctx, req)
	case *v1.ProofRecord_Request_Review:
		return g.review(ctx, req.Receiver, op.Review)
	default:
		return proof.ErrInvalid
	}
	return nil
}

func (g *proofGraph) applicationRequest(ctx context.Context, req *v1.ProofRecord_Request) error {
	app := req.GetApplicability()
	if app.Required != nil {
		_, err := g.applicationEvidence(ctx, req)
		return err
	}
	attempt, err := g.source(ctx, app.ObservationId)
	if err != nil {
		return err
	}
	if creditErr := g.runCredit(ctx, app.ObservationId, req.Receiver); creditErr != nil {
		return creditErr
	}
	if attempt.ManifestId != app.SourceManifestId || !containsConsumer(attempt.Consumers, app.Source) {
		return proof.ErrForbidden
	}
	return g.batch(ctx, app.ReceiverManifestId, []*proofConsumer{req.Receiver})
}

func (g *proofGraph) review(ctx context.Context, consumer *proofConsumer, review *v1.ProofRecord_Review) error {
	if err := g.expectations(review.ExpectationIds, consumer); err != nil {
		return err
	}
	var applied *v1.ProofRecord_Applied
	if id := review.ApplicabilityId; id != "" {
		applied = g.nodes[id].GetResult().GetApplicability()
		if !g.local(id, "result") || !proto.Equal(applied.GetReceiver(), consumer) {
			return proof.ErrForbidden
		}
	}
	if g.strictApplication(review.ApplicabilityId) {
		if err := g.checkApplied(ctx, review.ApplicabilityId, consumer); err != nil {
			return err
		}
	}
	for _, id := range review.ObservationIds {
		if g.strictApplication(review.ApplicabilityId) && slices.Contains(applied.GetObservationIds(), id) {
			continue
		}
		attempt, err := g.source(ctx, id)
		if err != nil {
			return err
		}
		if creditErr := g.runCredit(ctx, id, consumer); creditErr != nil {
			return creditErr
		}
		if !containsConsumer(attempt.Consumers, consumer) && !slices.Contains(applied.GetObservationIds(), id) {
			return proof.ErrForbidden
		}
	}
	return nil
}

func (g *proofGraph) recovery(rec *v1.ProofRecord_Recovery, receiver *proofConsumer) error {
	if !containsConsumer(rec.Consumers, receiver) {
		return proof.ErrForbidden
	}
	attempt := g.nodes[rec.AttemptId].GetAttempt()
	if attempt == nil || attempt.Generation != rec.Generation ||
		!proto.Equal(g.nodes[rec.AttemptId].Scope, g.in.Scope) {
		return proof.ErrStale
	}
	for _, consumer := range rec.Consumers {
		if !containsConsumer(attempt.Consumers, consumer) {
			return proof.ErrForbidden
		}
	}
	return g.attemptObservations(attempt, rec.ObservationIds)
}

func (g *proofGraph) attemptObservations(attempt *v1.ProofRecord_Attempt, ids []string) error {
	for _, id := range ids {
		if !g.local(id, "observation") || g.nodes[id].GetObservation().AttemptId != attempt.AttemptId {
			return proof.ErrForbidden
		}
	}
	return nil
}

func (g *proofGraph) answer(
	ctx context.Context,
	req *v1.ProofRecord_Request,
	choice *v1.ProofRecord_Decision,
	result *v1.ProofRecord_Result,
	consumer *proofConsumer, actor string,
) error {
	switch op := choice.Operation.(type) {
	case *v1.ProofRecord_Decision_Review:
		if result != nil && !proto.Equal(op.Review, result.GetReview()) {
			return proof.ErrConflict
		}
		if !proto.Equal(consumer, op.Review.Receiver) {
			return proof.ErrForbidden
		}
		return g.verdicts(req.GetReview(), op.Review, actor)
	case *v1.ProofRecord_Decision_Applicability:
		return g.application(req, op.Applicability, result.GetApplicability())
	case *v1.ProofRecord_Decision_Selection:
		if err := g.dispositions(req.GetSelection(), op.Selection.Dispositions); err != nil {
			return err
		}
		for _, batch := range result.GetSelection().GetBatches() {
			if err := g.batch(ctx, batch.ManifestId, batch.Consumers); err != nil {
				return err
			}
		}
		return g.dispositions(req.GetSelection(), result.GetSelection().GetDispositions())
	case *v1.ProofRecord_Decision_Execution:
		if result != nil {
			if err := g.checkManaged(ctx, op.Execution.Attempt.GetAttemptId(), "complete"); err != nil {
				return err
			}
		}
		return g.executed(req, op.Execution.Attempt, result, consumer)
	case *v1.ProofRecord_Decision_Recovery:
		return g.recovered(req.GetRecovery(), op.Recovery, result.GetRecovery())
	default:
		return proof.ErrInvalid
	}
}

func (g *proofGraph) matches(attempt *v1.ProofRecord_Attempt) bool {
	return attempt != nil && g.local(attempt.AttemptId, "attempt") &&
		proto.Equal(attempt, g.nodes[attempt.AttemptId].GetAttempt())
}

func (g *proofGraph) recovered(
	req *v1.ProofRecord_Recovery,
	choice *v1.ProofRecord_RecoveryDecision,
	result *v1.ProofRecord_Recovered,
) error {
	if choice.PriorAttemptId != req.AttemptId || choice.ExpectedGeneration != req.Generation {
		return proof.ErrStale
	}
	for _, consumer := range append(slices.Clone(choice.Consumers), result.GetDetached()...) {
		if !containsConsumer(req.Consumers, consumer) {
			return proof.ErrForbidden
		}
	}
	if g.retired[req.AttemptId] && result.GetCurrent() == nil {
		return proof.ErrStale
	}
	if result == nil {
		return nil
	}
	if result.PriorAttemptId != req.AttemptId {
		return proof.ErrInvalid
	}
	if attempt := result.Current; attempt != nil {
		if !g.matches(attempt) || !slices.Contains(g.nodes[attempt.AttemptId].SupersedesIds, req.AttemptId) {
			return proof.ErrStale
		}
	}
	return g.attemptObservations(g.nodes[req.AttemptId].GetAttempt(), result.ObservationIds)
}

func (g *proofGraph) dispositions(req *v1.ProofRecord_Selection, rows []*v1.ProofRecord_Disposition) error {
	for _, row := range rows {
		if !slices.Contains(req.ObligationIds, row.GetObligationId()) || !g.local(row.GetObligationId(), "obligation") {
			return proof.ErrInvalid
		}
	}
	return nil
}

func (g *proofGraph) application(
	req *v1.ProofRecord_Request,
	choice *v1.ProofRecord_ApplicabilityDecision,
	result *v1.ProofRecord_Applied,
) error {
	if !proto.Equal(req.Receiver, choice.Receiver) || choice.ObservationId != req.GetApplicability().ObservationId ||
		!validOutcome(choice.Applicable) {
		return proof.ErrInvalid
	}
	if result == nil {
		return nil
	}
	if !proto.Equal(result.Receiver, choice.Receiver) {
		return proof.ErrForbidden
	}
	for _, id := range result.ObservationIds {
		if id != choice.ObservationId || choice.Applicable != v1.ProofRecord_OUTCOME_SUCCEEDED {
			return proof.ErrForbidden
		}
	}
	for _, id := range result.RemainingObligationIds {
		if !g.local(id, "obligation") {
			return proof.ErrInvalid
		}
	}
	return nil
}

func (g *proofGraph) verdicts(req *v1.ProofRecord_Review, pair *v1.ProofRecord_Verdicts, actor string) error {
	if err := g.checkReportedMembers(req, pair); err != nil {
		return err
	}
	for _, verdict := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if verdict == nil || !validOutcome(verdict.Outcome) || verdict.Reason == "" || verdict.Actor != actor {
			return proof.ErrInvalid
		}
		for _, id := range verdict.ObservationIds {
			if !slices.Contains(req.ObservationIds, id) {
				return proof.ErrForbidden
			}
		}
		for _, id := range verdict.ExpectationIds {
			if !slices.Contains(req.ExpectationIds, id) {
				return proof.ErrForbidden
			}
		}
		for _, member := range verdict.Members {
			if !g.citedMember(verdict, member) {
				return fmt.Errorf("%w: uncited member", proof.ErrInvalid)
			}
		}
	}
	return nil
}

func (g *proofGraph) citedMember(verdict *v1.ProofRecord_Verdict, member string) bool {
	for _, id := range verdict.ObservationIds {
		for _, part := range g.nodes[id].GetObservation().Members {
			if part.Name == member {
				return true
			}
		}
	}
	for _, id := range verdict.ExpectationIds {
		if g.nodes[id].GetExpectation().Member == member {
			return true
		}
	}
	return false
}

func (g *proofGraph) executed(
	req *v1.ProofRecord_Request,
	attempt *v1.ProofRecord_Attempt,
	result *v1.ProofRecord_Result,
	consumer *proofConsumer,
) error {
	if !g.matches(attempt) || req.GetExecution().Generation != attempt.Generation ||
		req.GetExecution().ManifestId != attempt.ManifestId ||
		!containsConsumer(attempt.Consumers, consumer) {
		return proof.ErrStale
	}
	executed := result.GetExecution()
	if result != nil && !proto.Equal(attempt, executed.GetAttempt()) {
		return proof.ErrConflict
	}
	return g.attemptObservations(attempt, executed.GetObservationIds())
}

// Recheck cancellation even when a decision cites a request filed before detach.
func (g *proofGraph) runCredit(ctx context.Context, id string, c *proofConsumer) error {
	key, err := proof.RunConsumerKey(c)
	if err != nil {
		return fmt.Errorf("credit consumer: %w", err)
	}
	var blocked bool
	err = g.tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM proof_run_results r JOIN proof_run_consumers c ON c.work_id=r.work_id
 WHERE r.observation_id=$1 AND c.consumer_key=$2 AND c.detached=1)`, id, []byte(key)).Scan(&blocked)
	if err != nil {
		return fmt.Errorf("check cancellation: %w", err)
	}
	if blocked {
		return proof.ErrForbidden
	}
	return nil
}

func (g *proofGraph) checkManaged(ctx context.Context, id, op string) error {
	if g.runOp == op {
		return nil
	}
	var owned bool
	if err := g.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM proof_runs WHERE attempt_id=$1)", id).
		Scan(&owned); err != nil {
		return fmt.Errorf("check physical ownership: %w", err)
	}
	if owned {
		return proof.ErrForbidden
	}
	return nil
}

func matchExpectation(exp *v1.ProofRecord_Expectation, witness proof.Witness) error {
	if exp.Witness != witness.ID || exp.Member != witness.Member || exp.Artifact != witness.Artifact ||
		exp.Assertion != witness.Assertion {
		return proof.ErrInvalid
	}
	return nil
}

func (g *proofGraph) checkReportedMembers(req *v1.ProofRecord_Review, pair *v1.ProofRecord_Verdicts) error {
	if pair.Assertion.GetOutcome() == v1.ProofRecord_OUTCOME_SUCCEEDED {
		for _, id := range req.ObservationIds {
			obs := g.nodes[id].GetObservation()
			if obs.GetCoverage().GetKind() != proof.MemberReport {
				continue
			}
			for _, exp := range req.ExpectationIds {
				name := g.nodes[exp].GetExpectation().GetMember()
				if !slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool {
					return m.Name == name && m.State == v1.ProofRecord_OUTCOME_SUCCEEDED
				}) {
					return proof.ErrForbidden
				}
			}
		}
	}
	return nil
}
