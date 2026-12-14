package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// stageLedger is private to the lifecycle transaction. The caller must verify
// live actor, agreement, pin and task/node generation before registering or
// using a composition. Public proofGraph.candidate never consults this ledger.
type stageLedger struct {
	q        *sqlcgen.Queries
	snapshot string
}

// The activation freezes host inputs. Also remember the database inputs used
// to grant it, including refs and batch members that can move within a try.
func (l stageLedger) identity(a proof.Activation) []byte {
	if l.snapshot == "" {
		return []byte(a.Identity())
	}
	return []byte(strings.TrimSuffix(a.Identity(), "}") + `,"ownerSHA256":"` + l.snapshot + `"}`)
}

func (l stageLedger) register(ctx context.Context, activation proof.Activation) error {
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(activation.Identity()), &spec); err != nil {
		return fmt.Errorf("decode activation: %w", err)
	}
	row := sqlcgen.RegisterProofActivationParams{
		ActivationKey: activation.Key(),
		ChangeID:      spec.Change,
		Candidate:     spec.Candidate,
		IdentityJson:  l.identity(activation),
	}
	if spec.Provisional {
		row.Provisional = 1
	}
	if err := l.q.RegisterProofActivation(ctx, row); err != nil {
		return fmt.Errorf("register activation: %w", err)
	}
	return nil
}

func (l stageLedger) provisional(ctx context.Context, activation proof.Activation, change, candidate string) error {
	row, err := l.q.LiveProofActivation(ctx, sqlcgen.LiveProofActivationParams{
		ActivationKey: activation.Key(), ChangeID: change, Candidate: candidate,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("lookup activation: %w", err)
	}
	if row.Provisional != 1 || string(row.IdentityJson) != string(l.identity(activation)) {
		return proof.ErrForbidden
	}
	return nil
}

func (l stageLedger) retire(ctx context.Context, activation proof.Activation, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return proof.ErrInvalid
	}
	affected, err := l.q.RetireProofActivation(ctx, sqlcgen.RetireProofActivationParams{
		ActivationKey: activation.Key(), Reason: sql.NullString{String: reason, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("retire activation: %w", err)
	}
	if affected != 1 {
		return proof.ErrStale
	}
	return nil
}

const stageWritePrefix = "proof-stage/"

type stageOwner struct {
	writes   map[string]string
	key      proof.StageKey
	spec     proof.ActivationSpec
	snapshot string
	binding  proof.StageBinding
}

func (owner *stageOwner) owns(id string) bool {
	write, prior := owner.writes[id]
	return !prior || strings.HasPrefix(write, stageWritePrefix+owner.key.Key()+"/")
}

func (owner *stageOwner) accepts(consumer *proofConsumer) bool {
	spec := owner.spec
	return consumer.Task == spec.Task && consumer.TaskVersion == spec.TaskVersion && consumer.TaskTry == spec.Try &&
		(spec.Slot == nil || consumer.GetSlot() == *spec.Slot) && slices.Contains(owner.binding.Scope.Phases, consumer.Phase)
}

func stageRevision(r proof.AgreementRevision) *proofRevisionKey {
	return &proofRevisionKey{Contract: r.Contract, Version: r.Version, Plan: r.Plan}
}

func (owner *stageOwner) scope() *proofScope {
	spec := owner.spec
	return &proofScope{
		Original:         stageRevision(spec.Original),
		Effective:        stageRevision(spec.Effective),
		Authorized:       stageRevision(spec.Authorized),
		Change:           spec.Change,
		Repository:       spec.Repository,
		Target:           spec.TargetRef,
		Base:             spec.AgreementBase,
		Candidate:        spec.Candidate,
		Design:           spec.Design,
		DeliverySnapshot: spec.Snapshot,
	}
}

func decodeOwner(key proof.StageKey) (*stageOwner, error) {
	owner := &stageOwner{key: key}
	if key.Activation.Key() == "" || json.Unmarshal([]byte(key.Activation.Identity()), &owner.spec) != nil {
		return nil, proof.ErrInvalid
	}
	return owner, nil
}

func (g *proofGraph) checkStage(ctx context.Context, prepare bool) error {
	owner := g.owner
	spec := owner.spec
	if g.access.Principal.ID != spec.Actor || g.in.Actor != spec.Actor ||
		!proto.Equal(g.in.Scope, owner.scope()) {
		return proof.ErrForbidden
	}
	if err := checkProofAccess(ctx, g.access, g.in.Scope, nil); err != nil {
		return fmt.Errorf("stage access: %w", err)
	}
	if err := g.authority(ctx); err != nil {
		return err
	}
	if err := g.checkBinding(prepare); err != nil {
		return err
	}
	if err := g.liveOwner(ctx); err != nil {
		return err
	}
	return g.registration(ctx, prepare)
}

func (g *proofGraph) checkBinding(prepare bool) error {
	owner := g.owner
	spec := owner.spec
	if g.policy == nil || g.pin.Authority != spec.Authority || g.pin.Host != spec.Host ||
		g.pin.SHA256 != spec.DeclarationDigest ||
		g.policy.SHA256 != spec.PolicyDigest {
		return proof.ErrForbidden
	}
	policy, err := g.policy.Policy(&g.pin)
	if err != nil {
		return fmt.Errorf("stage policy: %w", err)
	}
	if owner.key.Stage != "" {
		idx := slices.IndexFunc(
			policy.Bindings,
			func(b proof.StageBinding) bool { return b.Stage == owner.key.Stage && b.Gate == owner.key.Gate },
		)
		if idx < 0 || prepare && !reflect.DeepEqual(owner.binding, policy.Bindings[idx]) {
			return proof.ErrForbidden
		}
		owner.binding = policy.Bindings[idx]
	}
	return nil
}

func (g *proofGraph) registration(ctx context.Context, prepare bool) error {
	owner := g.owner
	spec := owner.spec
	ledger := stageLedger{q: g.q, snapshot: owner.snapshot}
	row, err := g.q.LiveProofActivation(
		ctx,
		sqlcgen.LiveProofActivationParams{
			ActivationKey: owner.key.Activation.Key(),
			ChangeID:      spec.Change,
			Candidate:     spec.Candidate,
		},
	)
	if errors.Is(err, sql.ErrNoRows) {
		if prepare {
			return g.registerOwner(ctx)
		}
		return proof.ErrStale
	}
	if err != nil {
		return proofLookupError(err)
	}
	if string(row.IdentityJson) != string(ledger.identity(owner.key.Activation)) ||
		(row.Provisional == 1) != spec.Provisional {
		return proof.ErrStale
	}
	return nil
}

func (g *proofGraph) registerOwner(ctx context.Context) error {
	owner := g.owner
	spec := owner.spec
	// A changed input snapshot needs explicit invalidation. Concurrent retries of
	// the exact identity already returned above, under the same writer lock.
	var exists bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM proof_activations WHERE activation_key=? OR
 (change_id=? AND retired_reason IS NULL AND json_extract(CAST(identity_json AS TEXT),'$.task')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.node')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.slot') IS ?
 AND json_extract(CAST(identity_json AS TEXT),'$.effective.version')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.effective.plan')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.taskVersion')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.generation')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.try')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.attempt')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.round')=?
 AND json_extract(CAST(identity_json AS TEXT),'$.candidate')=?))`, owner.key.Activation.Key(), spec.Change, spec.Task, spec.Node, spec.Slot, spec.Effective.Version, spec.Effective.Plan, spec.TaskVersion, spec.Generation, spec.Try, spec.Attempt, spec.Round, spec.Candidate).Scan(&exists)
	if err != nil {
		return proofLookupError(err)
	}
	if exists {
		return proof.ErrStale
	}
	return (stageLedger{q: g.q, snapshot: owner.snapshot}).register(ctx, owner.key.Activation)
}

func (g *proofGraph) liveOwner(ctx context.Context) error {
	spec := g.owner.spec
	epic, err := g.q.GetEpic(ctx, spec.Change)
	if err != nil {
		return proofLookupError(err)
	}
	if epic.SupersededBy != "" || epic.Phase == PhaseHeld || epic.Phase == PhaseClosedAbandoned ||
		epic.Phase == PhaseClosedSuperseded ||
		epic.StoredBase != spec.ExecutionBase ||
		spec.InputDigest == "" ||
		spec.ResolutionDigest == "" {
		return proof.ErrStale
	}
	if len(spec.Delivery) > 0 {
		if !deliveryOwner(spec) {
			return proof.ErrStale
		}
		return g.deliveryMembers(spec.Delivery)
	}
	if spec.Task != "" {
		return g.liveTask(ctx, spec)
	}
	return g.liveNode(ctx, epic)
}

func deliveryOwner(spec proof.ActivationSpec) bool {
	return spec.Task == "" && spec.TaskVersion == 0 && spec.Try == 0 && !spec.Provisional && spec.Node == deliveryKey &&
		spec.Generation == spec.Effective.Plan && spec.Attempt == 0 && spec.Round == 0 && spec.Snapshot != ""
}

func (g *proofGraph) liveNode(ctx context.Context, epic sqlcgen.Epic) error {
	spec := g.owner.spec
	node, err := g.q.GetEpicNodeRun(ctx, sqlcgen.GetEpicNodeRunParams{Epic: spec.Change, Path: spec.Node})
	if err != nil {
		return proofLookupError(err)
	}
	if spec.TaskVersion != 0 || spec.Try != 0 || node.State != NodeRunning || node.Attempt != spec.Attempt ||
		node.Mark != spec.Generation {
		return proof.ErrStale
	}
	// Round checks run on the recorded merge before ComposeIntegrateRound
	// installs it as the node revision. Inspection has no binding yet.
	stage := g.owner.key.Stage
	if node.Kind == integrateKind && (stage == "round" || stage == "" && node.Revision != spec.Candidate) {
		return g.liveRound(ctx, epic, node)
	}
	if node.Round != spec.Round || !stageCandidate(spec, epic, node) {
		return proof.ErrStale
	}
	return g.nodeSnapshot(ctx, epic, node)
}

func (g *proofGraph) liveRound(ctx context.Context, epic sqlcgen.Epic, node sqlcgen.EpicNodeRun) error {
	spec := g.owner.spec
	rounds, err := readIntegrateRounds(ctx, g.q, spec.Change)
	if err != nil {
		return err
	}
	for _, round := range rounds {
		checked := node
		checked.Revision = round.Head
		if round.Path == node.Path && round.Attempt == node.Attempt && round.Round == spec.Round &&
			round.Verdict == "merged" && round.Outcome == "" && spec.Provisional && stageCandidate(spec, epic, checked) {
			return g.nodeSnapshot(ctx, epic, node, round)
		}
	}
	return proof.ErrStale
}

func stageCandidate(spec proof.ActivationSpec, epic sqlcgen.Epic, node sqlcgen.EpicNodeRun) bool {
	if spec.Provisional {
		return node.Revision == spec.Candidate && epic.Candidate != spec.Candidate && epic.StoredBase != spec.Candidate
	}
	return spec.Candidate == firstCandidate(epic) && (node.Revision == "" || node.Revision == spec.Candidate)
}

func (g *proofGraph) nodeSnapshot(
	ctx context.Context, epic sqlcgen.Epic, node sqlcgen.EpicNodeRun, rounds ...IntegrateRound,
) error {
	spec := g.owner.spec
	tasks, err := g.q.ListEpicTasks(ctx, spec.Change)
	if err != nil {
		return proofLookupError(err)
	}
	batch := slices.DeleteFunc(
		tasks,
		func(t sqlcgen.EpicTask) bool { return t.Batch != node.Path && t.Batch != node.ID && t.Seq != node.Task },
	)
	releases, err := g.q.ListEpicReleaseRuns(ctx, spec.Change)
	if err != nil {
		return proofLookupError(err)
	}
	if len(rounds) != 0 {
		return g.owner.freezeRows(epic.Candidate, epic.ReleaseTag, node, batch, releases, rounds)
	}
	return g.owner.freezeRows(epic.Candidate, epic.ReleaseTag, node, batch, releases)
}

func (owner *stageOwner) freezeRows(rows ...any) error {
	data, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("stage rows: %w", err)
	}
	owner.snapshot = proofHash(data)
	return nil
}

func firstCandidate(epic sqlcgen.Epic) string {
	if epic.Candidate != "" {
		return epic.Candidate
	}
	return epic.StoredBase
}

func (g *proofGraph) deliveryMembers(members []proof.DeliveryMember) error {
	if len(members) != len(g.delivery.Plan.Changes) {
		return proof.ErrStale
	}
	for i, member := range members {
		change := g.delivery.Plan.Changes[i]
		want := proof.AgreementRevision{
			Contract: g.delivery.Contract,
			Version:  change.AuthorizedVersion,
			Plan:     change.AuthorizedPlan,
		}
		if member.Change != change.Id || member.Repository != change.Repository || member.Base != change.Base ||
			member.TargetRef != change.Target ||
			member.Authorized != want ||
			member.Inputs == "" ||
			member.Resolution == "" {
			return proof.ErrForbidden
		}
		if change.ReleasedRevision == "" || change.ReleasedRevision != member.Candidate ||
			(change.Id == g.owner.spec.Change && member.Candidate != g.owner.spec.Candidate) {
			return proof.ErrStale
		}
	}
	return nil
}

func (g *proofGraph) liveTask(ctx context.Context, spec proof.ActivationSpec) error {
	seq, err := proofTaskNumber(&proofConsumer{Task: spec.Task})
	if err != nil {
		return err
	}
	row, err := g.q.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: spec.Change, Seq: seq})
	if err != nil {
		return proofLookupError(err)
	}
	if spec.Attempt != 0 || spec.Round != 0 || spec.Provisional || row.Status != "open" || row.Attempt != spec.Try ||
		row.Generation != spec.Generation ||
		(row.Base != spec.Candidate && row.Revision != spec.Candidate) {
		return proof.ErrStale
	}
	return g.taskSnapshot(ctx, row, spec)
}

func (g *proofGraph) taskSnapshot(ctx context.Context, row sqlcgen.EpicTask, spec proof.ActivationSpec) error {
	versions, err := g.q.ListEpicTaskVersions(ctx, spec.Change)
	if err != nil {
		return proofLookupError(err)
	}
	byTask, err := taskVersionsOf(versions)
	if err != nil {
		return err
	}
	task, err := taskOf(ctx, g.q, row, nil, nil, nil, nil, nil, nil, byTask[row.Seq])
	if err != nil {
		return err
	}
	if task.Version != spec.TaskVersion || int(*spec.Slot) > len(task.AdditionalEvidence) {
		return proof.ErrStale
	}
	return g.owner.freezeRows(row.Base, row.Revision, row.Refs, row.Batch, task.Evidence, task.AdditionalEvidence)
}

// PrepareStage registers the exact lifecycle receiver without publishing its candidate.
func (s *Store) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return proof.StageKey{}, fmt.Errorf("prepare: %w", err)
	}
	key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
	if key.Key() == "" {
		return proof.StageKey{}, proof.ErrInvalid
	}
	err = s.stageTransaction(ctx, auth, key, &binding, func(*proofGraph) error { return nil })
	if err != nil {
		return proof.StageKey{}, err
	}
	return key, nil
}

func (s *Store) stageTransaction(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	binding *proof.StageBinding,
	fn func(*proofGraph) error,
) error {
	owner, err := decodeOwner(key)
	if err != nil {
		return err
	}
	if binding != nil {
		owner.binding = *binding
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		delivery, readErr := readDelivery(ctx, db, &v1.DeliveryGetRequest{Change: owner.spec.Change})
		if readErr != nil {
			return proofLookupError(readErr)
		}
		graph := &proofGraph{
			owner:    owner,
			tx:       db,
			q:        sqlcgen.New(db),
			delivery: delivery,
			access:   auth.Access,
			reads:    s.proofReads,
			in: proof.Append{
				Actor: owner.spec.Actor,
				Scope: owner.scope(),
			},
			nodes:   map[string]*proof.Record{},
			retired: map[string]bool{},
		}
		if actorErr := graph.actor(ctx, owner.spec.Change); actorErr != nil {
			return actorErr
		}
		if checkErr := graph.checkStage(ctx, binding != nil); checkErr != nil {
			return checkErr
		}
		return fn(graph)
	})
}

// AppendStageProofs is the private lifecycle submission path. The key never
// broadens the candidates accepted by ordinary AppendProofs.
func (s *Store) AppendStageProofs(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in proof.Append,
) (proof.Receipt, error) {
	if key.Key() == "" || in.WriteID == "" {
		return proof.Receipt{}, proof.ErrInvalid
	}
	owner, err := decodeOwner(key)
	if err != nil {
		return proof.Receipt{}, err
	}
	in.WriteID = stageWritePrefix + key.Key() + "/" + in.WriteID
	return s.appendWithStage(ctx, auth.Access, in, owner)
}

// InvalidateStage fences even a registration whose task or node has already moved.
func (s *Store) InvalidateStage(
	ctx context.Context,
	auth proof.RunAuthority,
	activation proof.Activation,
	reason string,
) error {
	owner, err := decodeOwner(proof.StageKey{Activation: activation})
	if err != nil {
		return err
	}
	if auth.Access.Principal.ID != owner.spec.Actor || auth.Access.Authorizer == nil {
		return proof.ErrForbidden
	}
	if err = checkProofAccess(ctx, auth.Access, owner.scope(), nil); err != nil {
		return fmt.Errorf("retire: %w", err)
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		var retired sql.NullString
		if readErr := db.QueryRowContext(ctx, "SELECT retired_reason FROM proof_activations WHERE activation_key=?", activation.Key()).
			Scan(&retired); readErr != nil {
			return proofLookupError(readErr)
		}
		if retired.Valid && retired.String == reason {
			return nil
		}
		return (stageLedger{q: sqlcgen.New(db)}).retire(ctx, activation, reason)
	})
}

func progressRow(progress proof.StageProgress) sqlcgen.AppendStageProgressParams {
	ref := func(id string) sql.NullString { return sql.NullString{String: id, Valid: id != ""} }
	return sqlcgen.AppendStageProgressParams{
		StageKey:      progress.Key.Key(),
		ActivationKey: progress.Key.Activation.Key(),
		Stage:         progress.Key.Stage,
		Gate:          progress.Key.Gate,
		Obligation:    progress.Obligation,
		Revision:      progress.Revision,
		Disposition:   string(progress.Disposition),
		Explanation:   progress.Explanation,
		RequestID:     ref(progress.RequestID),
		DecisionID: ref(
			progress.DecisionID,
		),
		ApplicationID:  ref(progress.ApplicationID),
		VerdictID:      ref(progress.VerdictID),
		RevalidationID: ref(progress.RevalidationID),
	}
}

func progressOf(activation proof.Activation, record sqlcgen.ProofStageProgress) proof.StageProgress {
	return proof.StageProgress{
		Key:        proof.StageKey{Activation: activation, Stage: record.Stage, Gate: record.Gate},
		Obligation: record.Obligation,
		Revision:   record.Revision,
		Disposition: proof.Disposition(
			record.Disposition,
		),
		Explanation:    record.Explanation,
		RequestID:      record.RequestID.String,
		DecisionID:     record.DecisionID.String,
		ApplicationID:  record.ApplicationID.String,
		VerdictID:      record.VerdictID.String,
		RevalidationID: record.RevalidationID.String,
	}
}

// CompleteStage compares the predecessor and resolves references inside the writer transaction.
func (s *Store) CompleteStage(ctx context.Context, auth proof.RunAuthority, progress proof.StageProgress) error {
	if progress.Key.Key() == "" || progress.Revision < 1 {
		return proof.ErrInvalid
	}
	return s.stageTransaction(ctx, auth, progress.Key, nil, func(graph *proofGraph) error {
		if err := graph.verifyProgress(ctx, &progress); err != nil {
			return err
		}
		return graph.advanceProgress(ctx, progress)
	})
}

func (g *proofGraph) advanceProgress(ctx context.Context, progress proof.StageProgress) error {
	history, err := g.q.StageHistory(ctx, progress.Key.Key())
	if err != nil {
		return proofLookupError(err)
	}
	var last proof.StageProgress
	for _, record := range history {
		if record.Obligation == progress.Obligation {
			last = progressOf(progress.Key.Activation, record)
		}
	}
	row := progressRow(progress)
	if last.Revision == progress.Revision && progressRow(last) == row {
		return nil
	}
	if last.Revision+1 != progress.Revision || last.Disposition == proof.Superseded {
		return proof.ErrStale
	}
	n, err := g.q.AppendStageProgress(ctx, row)
	if err != nil {
		return fmt.Errorf("record progress: %w", err)
	}
	if n != 1 {
		return proof.ErrStale
	}
	return nil
}

func (g *proofGraph) boundObligation(id string) bool {
	for _, ob := range g.pin.Effective.Obligations {
		if ob.ID == id {
			return slices.ContainsFunc(
				ob.Scope.Phases,
				func(phase string) bool { return slices.Contains(g.owner.binding.Scope.Phases, phase) },
			)
		}
	}
	return false
}

func (g *proofGraph) progressRecord(ctx context.Context, id string) (*proof.Record, error) {
	if g.owner.writes == nil {
		if err := g.load(ctx); err != nil {
			return nil, err
		}
	}
	record := g.nodes[id]
	if record == nil || g.retired[id] || !proto.Equal(record.Scope, g.in.Scope) {
		return nil, proof.ErrStale
	}
	if !g.owner.owns(id) {
		return nil, proof.ErrForbidden
	}
	return record, nil
}

func (g *proofGraph) verifyProgress(ctx context.Context, progress *proof.StageProgress) error {
	if !g.boundObligation(progress.Obligation) {
		return proof.ErrForbidden
	}
	var receiver *proofConsumer
	for _, id := range []string{progress.RequestID, progress.DecisionID, progress.ApplicationID, progress.VerdictID, progress.RevalidationID} {
		if id == "" {
			continue
		}
		record, err := g.progressRecord(ctx, id)
		if err != nil {
			return err
		}
		consumer := g.receiver(record)
		if consumer.GetObligation() != progress.Obligation || receiver != nil && !proto.Equal(receiver, consumer) {
			return proof.ErrForbidden
		}
		if consumerErr := g.consumer(ctx, consumer); consumerErr != nil {
			return consumerErr
		}
		receiver = consumer
	}
	return g.validateProgress(ctx, progress, receiver)
}

func (g *proofGraph) validateProgress(
	ctx context.Context,
	progress *proof.StageProgress,
	receiver *proofConsumer,
) error {
	if err := g.progressLinks(progress); err != nil {
		return err
	}
	if progress.Disposition == proof.Settled {
		if err := g.checkApplied(ctx, progress.ApplicationID, receiver); err != nil {
			return err
		}
		return g.validate(ctx, g.nodes[progress.VerdictID])
	}
	if progress.Disposition == proof.Inapplicable {
		return g.validate(ctx, g.nodes[progress.DecisionID])
	}
	return nil
}

func (g *proofGraph) progressLinks(progress *proof.StageProgress) error {
	request := g.nodes[progress.RequestID].GetRequest()
	decision := g.nodes[progress.DecisionID].GetDecision()
	app := g.nodes[progress.ApplicationID].GetResult()
	verdict := g.nodes[progress.VerdictID].GetResult()
	if progress.RequestID != "" && request == nil || progress.DecisionID != "" && decision == nil ||
		progress.ApplicationID != "" &&
			app.GetApplicability() == nil || progress.VerdictID != "" && verdict.GetReview() == nil ||
		progress.RevalidationID != "" && (app == nil || app.DecisionId != progress.RevalidationID) {
		return proof.ErrInvalid
	}
	return g.disposition(progress)
}

func (g *proofGraph) disposition(progress *proof.StageProgress) error {
	request := g.nodes[progress.RequestID].GetRequest()
	decision := g.nodes[progress.DecisionID].GetDecision()
	app := g.nodes[progress.ApplicationID].GetResult()
	verdict := g.nodes[progress.VerdictID].GetResult()
	progress.Verdicts = verdict.GetReview()
	switch progress.Disposition {
	case proof.Requested:
		if request == nil {
			return proof.ErrInvalid
		}
	case proof.Outstanding, proof.Superseded:
	case proof.Inapplicable:
		if !progress.Resolved() ||
			decision.GetApplicability().GetApplicable() != v1.ProofRecord_OUTCOME_NOT_APPLICABLE {
			return proof.ErrInvalid
		}
	case proof.Settled:
		if !progress.Resolved() || request.GetReview().GetApplicabilityId() != progress.ApplicationID ||
			g.nodes[verdict.DecisionId].GetDecision().GetRequestRecordId() != progress.RequestID ||
			g.retired[verdict.DecisionId] || g.retired[app.DecisionId] {
			return proof.ErrInvalid
		}
	default:
		return proof.ErrInvalid
	}
	return nil
}

// InspectDelivery returns the latest revision per binding and obligation only.
func (s *Store) InspectDelivery(
	ctx context.Context,
	auth proof.RunAuthority,
	activation proof.Activation,
) ([]proof.StageProgress, error) {
	var out []proof.StageProgress
	err := s.stageTransaction(ctx, auth, proof.StageKey{Activation: activation}, nil, func(graph *proofGraph) error {
		policy, policyErr := graph.policy.Policy(&graph.pin)
		if policyErr != nil {
			return fmt.Errorf("inspect policy: %w", policyErr)
		}
		for _, binding := range policy.Bindings {
			graph.owner.binding = binding
			key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
			graph.owner.key = key
			if inspectErr := graph.inspectBinding(ctx, key, &out); inspectErr != nil {
				return inspectErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (g *proofGraph) inspectBinding(ctx context.Context, key proof.StageKey, out *[]proof.StageProgress) error {
	history, readErr := g.q.StageHistory(ctx, key.Key())
	if readErr != nil {
		return proofLookupError(readErr)
	}
	for i, record := range history {
		if i+1 < len(history) && history[i+1].Obligation == record.Obligation {
			continue
		}
		progress := progressOf(key.Activation, record)
		if progress.Key != key || record.ActivationKey != key.Activation.Key() {
			return proof.ErrIntegrity
		}
		if err := g.verifyProgress(ctx, &progress); err != nil {
			return err
		}
		*out = append(*out, progress)
	}
	return nil
}

// RevalidateStage only returns a receiving decision already recorded against
// the new inputs. A source settlement cannot be copied into another receiver.
func (s *Store) RevalidateStage(
	ctx context.Context,
	auth proof.RunAuthority,
	prior proof.StageProgress,
	key proof.StageKey,
) (proof.StageProgress, error) {
	rows, err := s.InspectDelivery(ctx, auth, key.Activation)
	if err != nil {
		return proof.StageProgress{}, err
	}
	for _, progress := range rows {
		if progress.Key == key && progress.Obligation == prior.Obligation && progress.RevalidationID != "" &&
			progress.Resolved() {
			return progress, nil
		}
	}
	return proof.StageProgress{}, proof.ErrUnavailable
}
