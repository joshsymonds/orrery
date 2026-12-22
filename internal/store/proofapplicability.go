package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ApplicationEvidence resolves citations before model invocation without holding
// the writer lock. Append repeats the checks in its own transaction.
func (s *Store) ApplicationEvidence(
	ctx context.Context,
	access proof.Access,
	in proof.Append,
	req *proof.Record,
) (proof.ApplicationEvidence, error) {
	var evidence proof.ApplicationEvidence
	err := s.withApplication(ctx, access, in, func(ctx context.Context, graph *proofGraph) error {
		if req.GetRequest().GetApplicability().GetRequired() == nil || req.Actor != in.Actor ||
			!proto.Equal(req.Scope, in.Scope) {
			return proof.ErrInvalid
		}
		var err error
		evidence, err = graph.applicationEvidence(ctx, req.GetRequest())
		return err
	})
	return evidence, err
}

// CheckProofApplication verifies a stored result for this exact receiver.
// Inspection of a historical result alone does not confer credit.
func (s *Store) CheckProofApplication(
	ctx context.Context,
	access proof.Access,
	actor, id string,
	receiver *proofConsumer,
) error {
	return s.withApplication(
		ctx,
		access,
		proof.Append{Scope: receiver.GetScope(), Actor: actor},
		func(ctx context.Context, graph *proofGraph) error {
			return graph.checkApplied(ctx, id, receiver)
		},
	)
}

// AppliedInputs returns the immutable receiver inventory for live reinspection.
func (s *Store) AppliedInputs(
	ctx context.Context,
	access proof.Access,
	actor, id string,
	receiver *proofConsumer,
) (proof.InputRequest, error) {
	var input proof.InputRequest
	err := s.withApplication(
		ctx,
		access,
		proof.Append{Scope: receiver.GetScope(), Actor: actor},
		func(ctx context.Context, graph *proofGraph) error {
			if err := graph.checkApplied(ctx, id, receiver); err != nil {
				return err
			}
			decision := graph.nodes[graph.nodes[id].GetResult().DecisionId].GetDecision()
			app := graph.nodes[decision.RequestRecordId].GetRequest().GetApplicability()
			record, err := graph.fullManifest(ctx, app.ReceiverManifestId)
			if err != nil {
				return err
			}
			input = proof.InputRequest{Receiver: receiver, Requested: record.GetManifest()}
			return nil
		},
	)
	return input, err
}

func (s *Store) withApplication(
	ctx context.Context,
	access proof.Access,
	in proof.Append,
	check func(context.Context, *proofGraph) error,
) error {
	if err := checkProofAccess(ctx, access, in.Scope, nil); err != nil {
		return err
	}
	tx, err := s.contextRead.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("application read: %w", err)
	}
	ctx, release := s.bindProofTx(ctx, tx)
	defer release()
	graph := proofGraph{
		tx:      proofReader{tx, s.proofReads.history},
		q:       sqlcgen.New(tx),
		in:      in,
		nodes:   make(map[string]*proof.Record),
		retired: make(map[string]bool),
		access:  access,
		reads:   s.proofReads,
	}
	if err = graph.loadApplication(ctx); err == nil {
		err = check(ctx, &graph)
	}
	return errors.Join(err, tx.Rollback())
}

// Checking an already registered fulfillment receiver needs the current
// combination and member inputs. Only a filed judgment can make its state
// depend on the evidence suffix. Keep full reads for every decision and write.
func (graph *proofGraph) applicationDelivery(ctx context.Context) (*v1.DeliveryRecord, error) {
	req := &v1.DeliveryGetRequest{Change: graph.in.Scope.Change}
	if graph.access.Stage.Stage != fulfillmentStage {
		return readDelivery(ctx, graph.tx, req)
	}
	id, err := deliveryRoot(ctx, graph.tx, req)
	if err != nil {
		return nil, err
	}
	d, err := readDeliveryAgreement(ctx, graph.tx, req, id)
	if err != nil {
		return nil, err
	}
	var judged bool
	if err = graph.tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM delivery_judgments WHERE contract=$1)`, id).Scan(&judged); err != nil {
		return nil, fmt.Errorf("check delivery judgments: %w", err)
	}
	if judged || d.State != deliveryRunning {
		if evidenceErr := loadDeliveryEvidence(ctx, graph.tx, d); evidenceErr != nil {
			return nil, evidenceErr
		}
		return d, nil
	}
	changes := make(map[string]*deliveryRevisions)
	for _, member := range d.Plan.GetChanges() {
		changes[member.Id] = &deliveryRevisions{DeliveryChange: member}
	}
	if revisionsErr := readDeliveryRevisions(ctx, graph.tx, d, changes); revisionsErr != nil {
		return nil, revisionsErr
	}
	pinned := false
	for _, change := range changes {
		if !FinalPhase(change.Phase) || !ShippedPhase(change.Phase) {
			return nil, proof.ErrStale
		}
		pinned = pinned || change.pin != ""
	}
	if !pinned {
		return nil, proof.ErrStale
	}
	d.State = PhaseVerifying
	d.Snapshot = combinationKey(d, changes) + "."
	return d, nil
}

func (graph *proofGraph) loadApplication(ctx context.Context) error {
	var err error
	// Recovery already read the delivery in this transaction.
	if graph.delivery == nil {
		graph.delivery, err = graph.applicationDelivery(ctx)
		if err != nil {
			return proofLookupError(err)
		}
	}
	if actorErr := graph.actor(ctx, graph.in.Scope.Change); actorErr != nil {
		return actorErr
	}
	if graph.access.Stage != (proof.StageKey{}) {
		graph.owner, err = decodeOwner(graph.access.Stage)
		if err != nil {
			return err
		}
		if stageErr := graph.checkStage(ctx, false); stageErr != nil {
			return stageErr
		}
	} else if authorityErr := graph.authority(ctx); authorityErr != nil {
		return authorityErr
	}
	return graph.load(ctx)
}

func (graph *proofGraph) strictApplication(id string) bool {
	choice := graph.nodes[graph.nodes[id].GetResult().GetDecisionId()].GetDecision()
	return graph.nodes[choice.GetRequestRecordId()].GetRequest().GetApplicability().GetRequired() != nil
}

func (graph *proofGraph) checkApplied(ctx context.Context, id string, receiver *proofConsumer) error {
	row := graph.nodes[id]
	applied := row.GetResult().GetApplicability()
	if !graph.local(id, "result") || !graph.strictApplication(id) || !proto.Equal(receiver, applied.GetReceiver()) ||
		len(applied.GetObservationIds()) != 1 {
		return proof.ErrForbidden
	}
	return graph.validate(ctx, row)
}

func (graph *proofGraph) applicationReceiver(ctx context.Context, req *v1.ProofRecord_Request) error {
	if graph.owner == nil && req.Receiver.GetTask() == "" {
		var current string
		if err := graph.tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(candidate,''),stored_base) FROM epics WHERE id=$1`, graph.in.Scope.Change).
			Scan(&current); err != nil {
			return proofLookupError(err)
		}
		if current != graph.in.Scope.Candidate {
			return proof.ErrStale
		}
	}
	return graph.consumer(ctx, req.Receiver)
}

func (graph *proofGraph) applicationEvidence(
	ctx context.Context,
	req *v1.ProofRecord_Request,
) (proof.ApplicationEvidence, error) {
	// The request, decision, result, linked review and link can each reach
	// the same immutable request. Share only its checked inputs inside this
	// validation batch. Every decision and result still validates its own
	// bindings and verdict. A later append or read starts with fresh authority.
	if checked, ok := graph.applications[req]; ok {
		if err := graph.authorizeOutputs(ctx, checked.Observation, nil); err != nil {
			return proof.ApplicationEvidence{}, err
		}
		return checked, nil
	}
	chain, err := graph.resolveApplicationEvidence(ctx, req)
	if err == nil && graph.applications != nil {
		graph.applications[req] = chain
	}
	return chain, err
}

func (graph *proofGraph) resolveApplicationEvidence(
	ctx context.Context, req *v1.ProofRecord_Request,
) (proof.ApplicationEvidence, error) {
	var chain proof.ApplicationEvidence
	app := req.GetApplicability()
	if err := graph.applicationReceiver(ctx, req); err != nil {
		return chain, err
	}
	if err := graph.authorize(ctx, graph.access, graph.in.Scope, nil); err != nil {
		return chain, err
	}
	source, err := graph.applicationSource(ctx, app, req.Receiver)
	if err != nil {
		return chain, err
	}
	chain.Source, err = source.applicationSide(ctx, app.Source, app.SourceManifestId)
	if err != nil {
		return chain, err
	}
	chain.Receiver, err = graph.applicationSide(ctx, req.Receiver, app.ReceiverManifestId)
	if err != nil {
		return chain, err
	}
	if !graph.acceptsSource(source, chain) {
		return chain, proof.ErrForbidden
	}
	exp := chain.Receiver.Expectation.GetExpectation()
	if !slices.Equal(app.Required.Members, []string{exp.Member}) || app.Required.Basis != exp.Assertion ||
		len(app.Required.Gaps) > 0 {
		return chain, proof.ErrInvalid
	}
	if !source.local(app.ObservationId, "observation") {
		return chain, proof.ErrStale
	}
	if creditErr := graph.runCredit(ctx, app.ObservationId, req.Receiver); creditErr != nil {
		return chain, creditErr
	}
	chain.Observation = graph.nodes[app.ObservationId]
	obs := chain.Observation.GetObservation()
	if !source.local(obs.AttemptId, "attempt") {
		if keepErr := graph.retainedWitness(ctx, source, chain.Observation, req.Receiver, exp.Member); keepErr != nil {
			return chain, keepErr
		}
	}
	chain.Attempt = graph.nodes[obs.AttemptId]
	if verifyErr := source.verifyObservation(ctx, app, chain); verifyErr != nil {
		return chain, verifyErr
	}
	graph.measurementAuthority(&chain, source, req)
	return chain, nil
}

// Use the immutable run ownership and original delivery assignment only for a
// new applicability request. Never move a task slot back to its old run.
func (graph *proofGraph) historical(ctx context.Context, scope *proofScope) (*proofGraph, error) {
	current := graph.in.Scope
	if scope == nil || scope.Repository != current.Repository || scope.Design != current.Design ||
		!proto.Equal(scope.Original, current.Original) ||
		scope.Effective.GetContract() != graph.delivery.Contract {
		return nil, proof.ErrForbidden
	}
	if err := graph.actor(ctx, scope.Change); err != nil {
		return nil, err
	}
	if err := graph.authorize(ctx, graph.access, scope, nil); err != nil {
		return nil, err
	}
	var host string
	err := graph.tx.QueryRowContext(ctx, `SELECT e.host FROM delivery_changes d JOIN epics e ON e.id=d.change_id
 WHERE d.contract=$1 AND d.version=$2 AND d.revision=$3 AND d.change_id=$4 AND d.authorized_version=$5 AND d.authorized_plan=$6 AND e.repository=$7`, graph.delivery.Contract, scope.Effective.Version, scope.Effective.Plan, scope.Change, scope.Authorized.GetVersion(), scope.Authorized.GetPlan(), scope.Repository).
		Scan(&host)
	if err != nil {
		return nil, proofLookupError(err)
	}
	source := *graph
	source.owner = nil
	source.in.Scope = scope
	source.historicalRun = true
	if policyErr := source.historicalPolicy(ctx, host); policyErr != nil {
		return nil, policyErr
	}
	return &source, nil
}

func (graph *proofGraph) historicalPolicy(ctx context.Context, host string) error {
	scope := graph.in.Scope
	graph.delivery = &v1.DeliveryRecord{Contract: scope.Effective.Contract}
	req := &v1.DeliveryGetRequest{Plan: scope.Effective.Plan, Version: scope.Effective.Version}
	if readDeliveryPlanErr := readDeliveryPlan(ctx, graph.tx, req, graph.delivery); readDeliveryPlanErr != nil {
		return readDeliveryPlanErr
	}
	if readDeliveryBodyErr := readDeliveryBody(ctx, graph.q, graph.delivery); readDeliveryBodyErr != nil {
		return readDeliveryBodyErr
	}
	if !slices.ContainsFunc(graph.delivery.Plan.GetChanges(), func(change *v1.DeliveryChange) bool {
		return change.Id == scope.Change && change.Target == scope.Target && change.Repository == scope.Repository &&
			change.Base == scope.Base
	}) {
		return proof.ErrForbidden
	}
	graph.pin = proof.Pin{}
	return graph.loadPolicy(ctx, host)
}

func (graph *proofGraph) applicationSide(
	ctx context.Context,
	consumer *proofConsumer,
	id string,
) (proof.ApplicationSide, error) {
	var side proof.ApplicationSide
	if !graph.local(id, "manifest") || !proto.Equal(consumer.GetScope(), graph.in.Scope) {
		return side, proof.ErrStale
	}
	if err := graph.reads.declarations.Validate(&graph.pin); err != nil {
		return side, fmt.Errorf("%w: %w", proof.ErrIntegrity, err)
	}
	record, readErr := graph.fullManifest(ctx, id)
	if readErr != nil {
		return side, readErr
	}
	side.Manifest = record
	manifest := side.Manifest.GetManifest()
	digest, err := proof.ManifestDigest(manifest)
	if err != nil || manifest.Digest != digest {
		return side, proof.ErrIntegrity
	}
	if manifestErr := graph.manifest(manifest); manifestErr != nil {
		return side, manifestErr
	}
	for _, recipe := range graph.pin.Effective.Recipes {
		if recipe.ID == manifest.Recipe {
			side.RequiredInputs = recipe.Inputs
		}
	}
	return graph.resolveObligation(consumer, side)
}

func (graph *proofGraph) resolveObligation(
	consumer *proofConsumer,
	side proof.ApplicationSide,
) (proof.ApplicationSide, error) {
	manifest := side.Manifest.GetManifest()
	for key, row := range graph.nodes {
		if row.GetObligation() != nil && proto.Equal(row.GetObligation().Consumer, consumer) &&
			graph.local(key, "obligation") {
			if side.Obligation != nil {
				return side, proof.ErrConflict
			}
			side.Obligation = row
		}
	}
	ob := side.Obligation.GetObligation()
	if ob == nil || ob.Recipe != manifest.Recipe || len(ob.ExpectationIds) != 1 ||
		!graph.local(ob.DeclarationId, "declaration") ||
		!graph.local(ob.ExpectationIds[0], "expectation") {
		return side, proof.ErrStale
	}
	side.Expectation = graph.nodes[ob.ExpectationIds[0]]
	side.Declaration = graph.nodes[ob.DeclarationId]
	if err := graph.declaration(side.Declaration.GetDeclaration()); err != nil {
		return side, err
	}
	if err := graph.expected(side.Expectation, consumer); err != nil {
		return side, err
	}
	return side, graph.expected(side.Obligation, consumer)
}

func (graph *proofGraph) verifyObservation(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	chain proof.ApplicationEvidence,
) error {
	attempt, observation := chain.Attempt.GetAttempt(), chain.Observation.GetObservation()
	if !containsConsumer(attempt.Consumers, app.Source) || attempt.ManifestId != app.SourceManifestId ||
		observation.ManifestId != attempt.ManifestId ||
		attempt.AttemptId != observation.AttemptId ||
		attempt.Generation < 1 ||
		observation.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED {
		return proof.ErrIntegrity
	}
	for _, consumer := range attempt.Consumers {
		if !proto.Equal(consumer.Scope, graph.in.Scope) {
			return proof.ErrForbidden
		}
	}
	physical, err := graph.physical(ctx, attempt)
	if err != nil {
		return err
	}
	if !physical.captured {
		return proof.ErrIntegrity
	}
	if measurementErr := physical.measurement(observation); measurementErr != nil {
		return measurementErr
	}
	// The run is loaded once in this transaction. Only the initial
	// resolution collects content addresses for the final byte check.
	view := proofView{proofReadConfig: graph.reads, q: graph.q, access: graph.access}
	return graph.authorizeOutputs(ctx, chain.Observation, func(linked *proofOutput) error {
		blob, blobErr := view.outputBlob(ctx, chain.Observation, linked, &physical.run)
		if blobErr != nil {
			return blobErr
		}
		if batch := graph.batchBlobs; batch != nil && batch.seen != nil {
			batch.include(blob, chain.Observation.Id, linked.GetName())
			return nil
		}
		return view.copyBlob(blob, io.Discard)
	})
}

// Every reference needs current authority even when its immutable inputs
// were already resolved in this write. Bind the policy to the same transaction.
func (graph *proofGraph) authorizeOutputs(
	ctx context.Context, record *proof.Record, visit func(*proofOutput) error,
) error {
	ctx, release := graph.policyContext(ctx)
	defer release()
	observation := record.GetObservation()
	scoped, isScoped := graph.access.Authorizer.(proof.ScopeAuthorizer)
	if isScoped {
		if scopeErr := checkProofScope(ctx, graph.access, record.Scope, scoped); scopeErr != nil {
			return scopeErr
		}
	}
	outputs := observationOutputs(observation)
	if !isScoped && len(outputs) == 0 {
		return checkProofAccess(ctx, graph.access, record.Scope, nil)
	}
	index := indexOutputs(outputs)
	for _, out := range outputs {
		linked, linkErr := index.linked(observation, out)
		if linkErr != nil {
			return linkErr
		}
		if !isScoped {
			if authErr := checkProofAccess(ctx, graph.access, record.Scope, linked); authErr != nil {
				return authErr
			}
		}
		if visit != nil {
			if err := visit(linked); err != nil {
				return err
			}
		}
	}
	return nil
}

func (graph *proofGraph) validateApplication(
	ctx context.Context,
	req, decision *proof.Record,
	result *v1.ProofRecord_Result,
) error {
	chain, err := graph.applicationEvidence(ctx, req.GetRequest())
	if err != nil {
		return err
	}
	if checkDecisionErr := chain.CheckDecision(req, decision); checkDecisionErr != nil {
		return fmt.Errorf("validate application: %w", checkDecisionErr)
	}
	choice := decision.GetDecision().GetApplicability()
	if !slices.EqualFunc(
		choice.Differences,
		chain.Differences(),
		func(a, b *v1.ProofRecord_Input) bool { return proto.Equal(a, b) },
	) {
		return proof.ErrIntegrity
	}
	for _, gap := range chain.Gaps() {
		if !slices.Contains(choice.Coverage.GetGaps(), gap) {
			return proof.ErrInvalid
		}
	}
	applied := result.GetApplicability()
	if result == nil {
		return graph.application(req.GetRequest(), choice, nil)
	}

	if applied == nil {
		return proof.ErrInvalid
	}
	if !proto.Equal(choice.Coverage, applied.GetCoverage()) {
		return proof.ErrIntegrity
	}
	if choice.Applicable == v1.ProofRecord_OUTCOME_SUCCEEDED {
		if len(applied.ObservationIds) != 1 || len(applied.RemainingObligationIds) != 0 {
			return proof.ErrInvalid
		}
	} else if !slices.Equal(applied.RemainingObligationIds, []string{chain.Receiver.Obligation.Id}) {
		return proof.ErrInvalid
	}
	return graph.application(req.GetRequest(), choice, applied)
}

// A stage's own measurement must retain its live owner. Historical authority
// can never substitute for a missing placement or a retired activation.
func (graph *proofGraph) applicationSource(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	scope := app.Source.GetScope()
	if graph.owner == nil {
		return graph.historical(ctx, scope)
	}
	if graph.local(app.ObservationId, "observation") && proto.Equal(graph.in.Scope, scope) {
		return graph, nil
	}
	stage := graph.owner.key.Stage
	if !graph.owner.owns(app.ObservationId) {
		if stage == writerGateStage {
			return graph.writerSource(ctx, app, receiver)
		}
		if stage == baselineStage && app.Source.GetRequirement() != receiver.GetRequirement() {
			return graph.citedBaseline(ctx, app, receiver)
		}
		if graph.priorReceiver(app.Source, receiver) {
			return graph.priorSource(ctx, app, receiver)
		}
	}
	if scope.GetChange() != graph.in.Scope.Change && app.Source.GetRequirement() == "" &&
		receiver.GetRequirement() == "" && (stage == integrateKind || stage == TakeMainKind) {
		if scope == nil {
			return nil, proof.ErrForbidden
		}
		return graph.peerSource(ctx, app, receiver)
	}
	return graph.historical(ctx, scope)
}

// StageReport reads the command and stdout from the same verified member.
// The reporter's own exit is a separate measurement.
func (s *Store) StageReport(
	ctx context.Context,
	auth proof.RunAuthority,
	consumer *proofConsumer,
	application, observation string,
) (proof.WitnessRun, error) {
	var run proof.WitnessRun
	err := s.withApplication(
		ctx,
		auth.Access,
		proof.Append{Actor: auth.Access.Principal.ID, Scope: consumer.Scope},
		func(ctx context.Context, graph *proofGraph) error {
			if graph.owner == nil || graph.owner.spec.Claim == nil {
				return proof.ErrForbidden
			}
			if err := graph.checkApplied(ctx, application, consumer); err != nil {
				return err
			}
			run.Applicability = graph.nodes[application]
			if !slices.Equal(run.Applicability.GetResult().GetApplicability().ObservationIds, []string{observation}) ||
				!graph.local(observation, "observation") {
				return proof.ErrForbidden
			}
			run.Observation = graph.nodes[observation]
			obs := run.Observation.GetObservation()
			if obs.Truncated || len(obs.Members) != 1 || obs.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED ||
				obs.ExitCode == nil ||
				*obs.ExitCode != 0 {
				return proof.ErrIntegrity
			}
			run.Attempt = graph.nodes[obs.AttemptId]

			side, err := graph.applicationSide(ctx, consumer, obs.ManifestId)
			if err != nil {
				return err
			}
			run.Manifest = side.Manifest
			run.Expectation = side.Expectation
			return graph.readCommand(ctx, auth, &run)
		},
	)
	return run, err
}

func (graph *proofGraph) readCommand(ctx context.Context, auth proof.RunAuthority, run *proof.WitnessRun) error {
	var err error
	obs := run.Observation.GetObservation()
	view := proofView{proofReadConfig: graph.reads, q: graph.q, access: auth.Access}
	var command struct {
		Argv []string `json:"argv"`
		Exit *int32   `json:"exitCode"`
	}
	for _, out := range obs.Members[0].Outputs {
		switch {
		case strings.HasSuffix(out.Name, "-stdout"):
			if run.Output != nil {
				return proof.ErrConflict
			}
			run.Output = out
			run.Report, err = view.bytes(ctx, run.Observation, out)
			if err != nil {
				return err
			}
		case strings.HasSuffix(out.Name, "-command"):
			data, readErr := view.bytes(ctx, run.Observation, out)
			if readErr != nil {
				return readErr
			}
			if command.Exit != nil || json.Unmarshal(data, &command) != nil || command.Exit == nil {
				return proof.ErrIntegrity
			}
		}
	}
	if run.Output == nil || command.Exit == nil || !slices.Equal(command.Argv, graph.owner.item.Capture) {
		return proof.ErrIntegrity
	}
	run.Current, run.Complete = true, true
	run.CommandExit = command.Exit
	return nil
}

func (graph *proofGraph) measurementAuthority(
	chain *proof.ApplicationEvidence,
	source *proofGraph,
	req *v1.ProofRecord_Request,
) {
	app := req.GetApplicability()
	chain.OwnExecution = source == graph && graph.owner != nil && chain.Attempt.GetAttempt().Capture != "" &&
		proto.Equal(req.Receiver, app.Source) &&
		app.SourceManifestId == app.ReceiverManifestId
	if chain.OwnExecution {
		stage := graph.owner.key.Stage
		chain.NegativeControl = stage == baselineStage ||
			stage == witnessStage && graph.owner.spec.ClaimBasis == proof.Defect
	}
	// A baseline records what was there before the change. A failed command is
	// the usual finding, for each Requirement that reads the capture.
	if graph.borrowsBaseline(source) {
		chain.NegativeControl = true
	}
}

// A replacement fences the previous physical attempt. Its settled siblings
// still cite that attempt. Permit only the original stage's registered result
// for a reported member excluded from the successor. All current authority,
// measurement and applicability checks still apply.
func (graph *proofGraph) retainedWitness(
	ctx context.Context, source *proofGraph, record *proof.Record, receiver *proofConsumer, member string,
) error {
	obs := record.GetObservation()
	prior := graph.nodes[obs.AttemptId]
	if source != graph || graph.owner == nil || !graph.retired[obs.AttemptId] || !graph.owner.owns(obs.AttemptId) ||
		prior.GetAttempt() == nil || !proto.Equal(prior.Scope, graph.in.Scope) || !reportedMember(obs, member) {
		return proof.ErrStale
	}
	key, err := proof.RunConsumerKey(receiver)
	if err != nil {
		return fmt.Errorf("retained consumer: %w", err)
	}
	var retained bool
	err = graph.tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM proof_runs r JOIN proof_run_results o USING(work_id,generation)
 JOIN proof_run_consumers c USING(work_id,generation,member)
 JOIN proof_runs n ON n.work_id=r.work_id AND n.generation=r.generation+1
 WHERE r.attempt_id=$1 AND r.state='retired' AND o.observation_id=$2 AND o.member=$3
 AND c.consumer_key=$4 AND c.detached=0
 AND NOT EXISTS (SELECT 1 FROM proof_run_members m WHERE m.work_id=n.work_id
 AND m.generation=n.generation AND m.member=o.member))`, obs.AttemptId, record.Id, member, []byte(key)).Scan(&retained)
	if err != nil {
		return fmt.Errorf("check retained replacement witness: %w", err)
	}
	if !retained {
		return proof.ErrStale
	}
	return nil
}
