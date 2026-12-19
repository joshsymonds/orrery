package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The trusted writer supplies the actual session, not a role label from the model.
func (g *proofGraph) actor(ctx context.Context, change string) error {
	working, err := readDesignConversation(ctx, g.q, g.delivery.Design)
	if err != nil {
		return err
	}
	if g.in.Actor == working {
		return nil
	}
	step, err := requireStep(ctx, g.q, g.in.Actor)
	if errors.Is(err, ErrNoStep) {
		return proof.ErrForbidden
	}
	if err != nil {
		return err
	}
	if step.EndValue != "" {
		return proof.ErrForbidden
	}
	if step.Epic == change {
		return nil
	}
	if step.Role == SourceOrchestrator &&
		slices.ContainsFunc(
			g.delivery.Plan.GetChanges(),
			func(consumer *v1.DeliveryChange) bool { return consumer.Id == step.Epic },
		) {
		return nil
	}
	return proof.ErrForbidden
}

func originalAgreement(delivery *v1.DeliveryRecord) *proofRevisionKey {
	for _, decision := range delivery.Decisions {
		if decision.Action == deliveryBegin {
			return &proofRevisionKey{Contract: delivery.Contract, Version: decision.Version, Plan: decision.Plan}
		}
	}
	return nil
}

func (g *proofGraph) authority(ctx context.Context) error {
	scope, delivery := g.in.Scope, g.delivery
	effective := &proofRevisionKey{
		Contract: delivery.Contract,
		Version:  delivery.Version,
		Plan:     delivery.Plan.GetRevision(),
	}
	if !proto.Equal(scope.Effective, effective) {
		return proof.ErrStale
	}
	if !g.currentSnapshot(scope, delivery.Snapshot) {
		return proof.ErrStale
	}
	if scope.Design != delivery.Design || scope.Original == nil ||
		!proto.Equal(scope.Original, originalAgreement(delivery)) {
		return proof.ErrForbidden
	}
	member := slices.IndexFunc(
		delivery.Plan.GetChanges(),
		func(consumer *v1.DeliveryChange) bool { return consumer.Id == scope.Change },
	)
	if member < 0 {
		return proof.ErrForbidden
	}
	change := delivery.Plan.Changes[member]
	if change.Repository != scope.Repository || change.Target != scope.Target || change.Base != scope.Base {
		return proof.ErrForbidden
	}
	auth := &proofRevisionKey{
		Contract: delivery.Contract,
		Version:  change.AuthorizedVersion,
		Plan:     change.AuthorizedPlan,
	}
	if !proto.Equal(scope.Authorized, auth) {
		return proof.ErrForbidden
	}
	var host string
	err := g.tx.QueryRowContext(ctx, `SELECT e.host FROM delivery_changes d
 JOIN delivery_changes a ON a.contract=d.contract AND a.change_id=d.change_id
 AND a.revision=d.authorized_plan AND a.version=d.authorized_version
 JOIN epics e ON e.id=d.change_id WHERE d.change_id=$1 AND d.contract=$2 AND d.version=$3 AND d.revision=$4
 AND d.authorized_version=$5 AND d.authorized_plan=$6 AND e.repository=$7`, scope.Change, delivery.Contract, delivery.Version, effective.Plan, auth.Version, auth.Plan, scope.Repository).Scan(&host)
	if err != nil {
		return proofLookupError(err)
	}
	if g.owner == nil {
		if candidateErr := g.candidate(ctx, scope); candidateErr != nil {
			return candidateErr
		}
	}
	return g.loadPolicy(ctx, host)
}

func (g *proofGraph) loadPolicy(ctx context.Context, host string) error {
	stored, err := g.q.GetProofPin(ctx, g.in.Scope.Change)
	if err != nil {
		return proofLookupError(err)
	}
	var pin executionPin
	if err = json.Unmarshal(stored.PinJson, &pin); err != nil {
		return fmt.Errorf("%w: decode pin: %w", proof.ErrIntegrity, err)
	}
	g.pin, g.policy = pin.Pin, pin.Stages
	agreementBase := pin.Base
	if pin.Writer != nil {
		if pin.Stages != nil || pin.Writer.AgreementBase == "" {
			return proof.ErrIntegrity
		}
		agreementBase = pin.Writer.AgreementBase
		if g.owner != nil {
			if g.owner.spec.WriterStep == "" || (g.owner.key.Stage != "" && g.owner.key.Stage != writerGateStage) {
				return proof.ErrForbidden
			}
			g.policy = &pin.Writer.Policy
		}
	}
	return g.checkPin(stored, host, agreementBase)
}

func (g *proofGraph) candidate(ctx context.Context, scope *proofScope) error {
	if g.owner != nil && proto.Equal(scope, g.in.Scope) {
		return nil
	}
	var current bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM epics e WHERE e.id=$1 AND $2<>'' AND
 ($2=COALESCE(NULLIF(e.candidate,''),e.stored_base) OR EXISTS
 (SELECT 1 FROM epic_tasks t WHERE t.epic=e.id AND t.status='open' AND $2 IN (t.base,t.revision))))`, scope.Change, scope.Candidate).Scan(&current)
	if err != nil {
		return fmt.Errorf("check candidate: %w", err)
	}
	if !current {
		return proof.ErrStale
	}
	return nil
}

func (g *proofGraph) checkPin(row sqlcgen.ProofPin, host, agreementBase string) error {
	pin := g.pin
	if row.Version != proof.Version || pin.Version != proof.Version || pin.Effective.Version != proof.Version {
		return proof.ErrUnsupportedVersion
	}
	if pin.Host != host || agreementBase != g.in.Scope.Base || pin.Repository != g.in.Scope.Repository ||
		pin.Authority == "" {
		return proof.ErrForbidden
	}
	if pin.GitObject != row.GitObject || pin.SHA256 != row.Sha256 || pin.SHA256 != proofHash(pin.Original) {
		return proof.ErrIntegrity
	}
	return nil
}

func (g *proofGraph) declaration(record *v1.ProofRecord_Declaration) error {
	effective, err := json.Marshal(g.pin.Effective)
	if err != nil {
		return fmt.Errorf("effective pin: %w", err)
	}
	overrides, err := json.Marshal(g.pin.Overrides)
	if err != nil {
		return fmt.Errorf("pin overrides: %w", err)
	}
	want := &v1.ProofRecord_Declaration{
		GitObject:     g.pin.GitObject,
		Sha256:        g.pin.SHA256,
		SchemaVersion: g.pin.Version,
		OriginalToml:  g.pin.Original,
		Authority:     g.pin.Authority,
		EffectiveJson: string(effective),
		OverridesJson: string(overrides),
	}
	if g.pin.Overrides == nil && record.OverridesJson == "" {
		want.OverridesJson = ""
	}
	if !proto.Equal(record, want) {
		return proof.ErrIntegrity
	}
	return nil
}

func (g *proofGraph) claim(id string) string {
	for _, req := range g.delivery.Requirements {
		if req.Id == id && (req.Owner == g.in.Scope.Change || slices.Contains(req.Contributors, g.in.Scope.Change)) {
			return req.Claim
		}
	}
	return ""
}

func (g *proofGraph) obligation(consumer *proofConsumer) (proof.Obligation, proof.Witness, error) {
	for _, ob := range g.pin.Effective.Obligations {
		if consumer.Obligation != ob.ID || !slices.Contains(ob.Scope.Phases, consumer.Phase) {
			continue
		}
		for _, witness := range ob.Witnesses {
			if consumer.Expectation == witness.ID {
				return ob, witness, nil
			}
		}
	}
	return proof.Obligation{}, proof.Witness{}, proof.ErrInvalid
}

func (g *proofGraph) taskOnly(consumer *proofConsumer) bool {
	if g.owner == nil || consumer.Task == "" || consumer.Requirement != "" || g.owner.spec.WriterStep != "" ||
		g.owner.spec.TaskStage != g.owner.key.Stage || g.owner.spec.EvidenceRun == "" || g.owner.spec.EvidenceDigest == "" || g.owner.item.Conclusion == "" || !g.owner.accepts(consumer) {
		return false
	}
	switch g.owner.key.Stage {
	case baselineStage, witnessStage:
		return consumer.Phase == evidence.PhaseRed
	case candidateStage:
		return consumer.Phase == evidence.PhaseGreen
	}
	return false
}

func (g *proofGraph) hasClaim(consumer *proofConsumer) bool {
	if consumer.Requirement == "" {
		return g.owner != nil &&
			(consumer.Task == "" || g.taskOnly(consumer) || g.owner.key.Stage == writerGateStage && g.owner.spec.WriterStep != "")
	}
	return g.claim(consumer.Requirement) != ""
}

func (g *proofGraph) consumer(ctx context.Context, consumer *proofConsumer) error {
	if consumer == nil || !proto.Equal(consumer.Scope, g.in.Scope) || consumer.ConsumerId == "" ||
		consumer.Slot == nil ||
		!g.hasClaim(consumer) {
		return proof.ErrForbidden
	}
	if g.owner != nil && !g.owner.accepts(consumer) {
		return proof.ErrForbidden
	}
	if _, _, err := g.obligation(consumer); err != nil {
		return err
	}
	if consumer.Task == "" {
		if consumer.TaskVersion != 0 || consumer.TaskTry != 0 || consumer.GetSlot() != 0 {
			return proof.ErrInvalid
		}
		return nil
	}
	if consumer.Requirement == "" && !g.taskOnly(consumer) {
		return nil // the registered writer gate has already checked the task and slot
	}
	_, _, err := g.taskSlot(ctx, consumer)
	return err
}

func proofTaskNumber(consumer *proofConsumer) (int64, error) {
	seq, err := strconv.ParseInt(strings.TrimPrefix(consumer.Task, "T"), 10, 64)
	if err != nil || seq < 1 || fmt.Sprintf("T%d", seq) != consumer.Task {
		return 0, proof.ErrInvalid
	}
	return seq, nil
}

// Only the exact receiver can consume the run checked by taskEvidence in this transaction.
func (owner *stageOwner) ownsPendingRed(consumer *proofConsumer) bool {
	return owner != nil && owner.pendingRed != nil && owner.key.Stage == baselineStage &&
		consumer.Phase == evidence.PhaseRed && owner.accepts(consumer) && proto.Equal(consumer.Scope, owner.scope())
}

// Only the exact candidate receiver can consume the unlinked green unit checked by taskEvidence in this transaction.
func (owner *stageOwner) ownsPendingGreen(consumer *proofConsumer) bool {
	return owner != nil && owner.pendingGreen != nil && owner.key.Stage == candidateStage &&
		owner.spec.TaskStage == candidateStage && consumer.Phase == evidence.PhaseGreen && owner.accepts(consumer) &&
		proto.Equal(consumer.Scope, owner.scope())
}

func (owner *stageOwner) ownsTaskCheck(consumer *proofConsumer) bool {
	if owner.key.Stage != owner.spec.TaskStage || !owner.accepts(consumer) ||
		!proto.Equal(consumer.Scope, owner.scope()) {
		return false
	}
	switch owner.key.Stage {
	case baselineStage, witnessStage:
		return consumer.Phase == evidence.PhaseRed
	case candidateStage:
		return consumer.Phase == evidence.PhaseGreen
	}
	return false
}

// Reuse the task reader's applied version overlay and its ordered, spec-checked primary and additional run lists.
func (g *proofGraph) taskSlot(ctx context.Context, consumer *proofConsumer) (int64, *EvidenceRun, error) {
	seq, err := proofTaskNumber(consumer)
	if err != nil {
		return 0, nil, err
	}
	if linkErr := g.taskLink(ctx, seq, consumer.Scope.Change, consumer.Requirement); linkErr != nil {
		return 0, nil, linkErr
	}
	if consumer.Requirement == "" && !g.taskOnly(consumer) {
		return 0, nil, proof.ErrForbidden
	}
	// A command authorizes this receiver only. There is no evidence run
	// for runOwner to cite or for the witness to borrow as its overlay.
	if owner := g.owner; owner != nil && owner.taskCheck {
		if !owner.ownsTaskCheck(consumer) {
			return 0, nil, proof.ErrForbidden
		}
		return seq, nil, nil
	}
	if g.owner.ownsPendingRed(consumer) {
		return seq, g.owner.pendingRed, nil
	}
	if g.owner.ownsPendingGreen(consumer) {
		return seq, g.owner.pendingGreen, nil
	}
	return g.persistedTaskSlot(ctx, consumer, seq)
}

func (g *proofGraph) persistedTaskSlot(
	ctx context.Context,
	consumer *proofConsumer,
	seq int64,
) (int64, *EvidenceRun, error) {
	row, err := g.q.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: consumer.Scope.Change, Seq: seq})
	if err != nil {
		return 0, nil, proofLookupError(err)
	}
	versions, err := g.q.ListEpicTaskVersions(ctx, consumer.Scope.Change)
	if err != nil {
		return 0, nil, proofLookupError(err)
	}
	byTask, err := taskVersionsOf(versions)
	if err != nil {
		return 0, nil, err
	}
	task, err := taskOf(ctx, g.q, row, nil, nil, nil, nil, nil, nil, byTask[seq])
	if err != nil {
		return 0, nil, err
	}
	if row.Status == "failed" || task.Version != consumer.TaskVersion || row.Attempt != consumer.TaskTry {
		return 0, nil, proof.ErrStale
	}
	if !taskCandidate(row, consumer, g.owner != nil) {
		return 0, nil, proof.ErrStale
	}
	return slotRun(seq, task, consumer)
}

func taskCandidate(row sqlcgen.EpicTask, consumer *proofConsumer, staged bool) bool {
	revision := row.Revision
	if consumer.Phase == evidence.PhaseRed {
		revision = row.Base
	}
	return !staged && revision == "" || revision == consumer.Scope.Candidate
}

func slotRun(seq int64, task ChangeTask, consumer *proofConsumer) (int64, *EvidenceRun, error) {
	runs := TaskProofRuns{Red: task.Red, Green: task.Green}
	if slot := int(consumer.GetSlot()); slot > 0 {
		if slot > len(task.AdditionalRuns) {
			return 0, nil, proof.ErrInvalid
		}
		runs = task.AdditionalRuns[slot-1]
	}
	if consumer.Phase == evidence.PhaseRed {
		return seq, runs.Red, nil
	}
	return seq, runs.Green, nil
}

func (g *proofGraph) runOwner(ctx context.Context, consumer *proofConsumer, run EvidenceRun) error {
	var task int64
	switch {
	case consumer.Task == "":
		if run.Item != consumer.Requirement {
			return proof.ErrForbidden
		}
	case g.historicalRun && consumer.Requirement != "":
		seq, err := proofTaskNumber(consumer)
		if err != nil || run.Item != consumer.Task {
			return proof.ErrForbidden
		}
		task = seq
	default:
		seq, slot, err := g.taskSlot(ctx, consumer)
		if err != nil {
			return err
		}
		if slot == nil || slot.ID != run.ID || run.Item != consumer.Task {
			return proof.ErrStale
		}
		if consumer.Requirement == "" {
			return g.taskOnlyRun(consumer, run)
		}
		task = seq
	}
	if run.Phase != consumer.Phase {
		return proof.ErrForbidden
	}
	return g.deliveryProofOwner(ctx, consumer, run.ID, task)
}

func (g *proofGraph) deliveryProofOwner(ctx context.Context, consumer *proofConsumer, id string, task int64) error {
	var found bool
	scope := consumer.Scope
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM delivery_proofs WHERE run=$1 AND change_id=$2 AND task=$3 AND requirement=$4 AND contract=$5 AND version=$6 AND plan=$7 AND target=$8)`, id, scope.Change, task, consumer.Requirement, scope.Effective.Contract, scope.Effective.Version, scope.Effective.Plan, scope.Target).
		Scan(&found)
	if err != nil {
		return fmt.Errorf("check run ownership: %w", err)
	}
	if !found {
		return proof.ErrForbidden
	}
	return nil
}

type physicalProof struct {
	timeout  sql.NullBool
	run      EvidenceRun
	exit     int64
	captured bool
	cpu      sql.NullInt64
}

func (g *proofGraph) physical(ctx context.Context, attempt *v1.ProofRecord_Attempt) (physicalProof, error) {
	var physical physicalProof
	if attempt.Host == "" || attempt.Run == "" && attempt.Capture == "" && attempt.Check == "" {
		return physical, proof.ErrInvalid
	}
	if attempt.Capture == "" && attempt.WardenRequest == "" && attempt.Host != g.pin.Host {
		return physical, proof.ErrForbidden
	}
	if err := g.measuredRun(ctx, attempt, &physical); err != nil {
		return physical, err
	}
	err := g.checkInstruments(ctx, attempt, &physical)
	return physical, err
}

func (g *proofGraph) checkInstruments(
	ctx context.Context,
	attempt *v1.ProofRecord_Attempt,
	physical *physicalProof,
) error {
	if err := g.instrument(ctx, attempt, physical); err != nil {
		return err
	}
	if err := g.nodeCheck(ctx, attempt, physical); err != nil {
		return err
	}
	return g.warden(ctx, attempt)
}

func (g *proofGraph) measuredRun(ctx context.Context, attempt *v1.ProofRecord_Attempt, physical *physicalProof) error {
	if err := g.recordedRun(ctx, attempt, physical); err != nil || attempt.Run == "" {
		return err
	}
	run := physical.run
	for _, consumer := range attempt.Consumers {
		if g.owner != nil && attempt.Capture != "" {
			if ownerErr := g.stageRunOwner(ctx, attempt, consumer, run); ownerErr != nil {
				return ownerErr
			}
			continue
		}
		if runOwnerErr := g.runOwner(ctx, consumer, run); runOwnerErr != nil {
			return runOwnerErr
		}
	}
	return nil
}

// recordedRun checks the original measurement's identity. Only measuredRun
// also establishes whether today's receiver owns it.
func (g *proofGraph) recordedRun(ctx context.Context, attempt *v1.ProofRecord_Attempt, physical *physicalProof) error {
	if attempt.Run == "" {
		return nil
	}
	run, err := taskRunOf(ctx, g.q, attempt.Run)
	if err != nil {
		return proofLookupError(err)
	}
	if run.Epic != g.in.Scope.Change || run.Revision != g.in.Scope.Candidate || run.Capture != attempt.Capture {
		return proof.ErrForbidden
	}
	if attempt.Capture == "" && !slices.Equal(run.Spec.Capture, g.nodes[attempt.ManifestId].GetManifest().Argv) {
		return proof.ErrIntegrity
	}
	physical.run = run
	physical.captured = (run.State == runEnded || run.State == runJudging) && run.NotCaptured == ""
	physical.exit = int64(run.Exit)
	return nil
}

func (g *proofGraph) stageRunOwner(
	ctx context.Context,
	attempt *v1.ProofRecord_Attempt,
	consumer *proofConsumer,
	run EvidenceRun,
) error {
	if err := g.consumer(ctx, consumer); err != nil {
		return err
	}
	phase := evidence.PhaseGreen
	if consumer.Phase == evidence.PhaseRed {
		phase = evidence.PhaseRed
	}
	if run.Item != stageWritePrefix+g.owner.key.Key()+"/"+attempt.Capture || run.Phase != phase {
		return proof.ErrForbidden
	}
	key, err := proof.RunConsumerKey(consumer)
	if err != nil {
		return fmt.Errorf("stage receiver: %w", err)
	}
	var reservation, write string
	err = g.tx.QueryRowContext(
		ctx,
		`SELECT r.reservation,w.write_id FROM proof_runs r
 JOIN proof_placements p USING(work_id,generation)
 JOIN proof_run_consumers c USING(work_id,generation)
 JOIN proof_records s ON s.id=c.request_record JOIN proof_writes w ON w.seq=s.write_seq
 WHERE r.warden_request=$1 AND p.capture=$2 AND r.generation=$3 AND r.manifest_id=$4
 AND c.consumer_key=$5 AND c.detached=0 AND (r.attempt_id=$6 OR (r.attempt_id IS NULL AND r.state='reserved'))`,
		run.ID,
		attempt.Capture,
		attempt.Generation,
		attempt.ManifestId,
		[]byte(key),
		attempt.AttemptId,
	).Scan(&reservation, &write)
	if err != nil {
		return proofLookupError(err)
	}
	var identity reservationIdentity
	stage := g.owner.key.Key()
	if stage == "" || json.Unmarshal([]byte(reservation), &identity) != nil || identity.Stage != stage ||
		!strings.HasPrefix(write, stageWritePrefix+stage+"/") {
		return proof.ErrForbidden
	}
	return nil
}

func matchesWork(key *fleetv1.FleetWorkKey, attempt *v1.ProofRecord_Attempt, repo string) bool {
	if key.Repository != repo || key.WorkId != attempt.WardenWork || key.WorkId == "" {
		return false
	}
	switch key.Kind {
	case fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN:
		return key.WorkId == attempt.Run
	case fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE:
		return key.WorkId == attempt.Capture
	case fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION, fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE:
		return key.WorkId == attempt.Check
	default:
		return false
	}
}

func (g *proofGraph) warden(ctx context.Context, attempt *v1.ProofRecord_Attempt) error {
	if attempt.WardenRequest == "" && attempt.WardenWork == "" && attempt.WardenAttempt == "" {
		return nil
	}
	row, err := g.q.GetFleetRequest(ctx, attempt.WardenRequest)
	if err != nil {
		return proofLookupError(err)
	}
	history, err := readFleetHistory(ctx, g.q, row)
	if err != nil {
		return err
	}
	manifest := g.nodes[attempt.ManifestId].GetManifest()
	revision := history.Request.GetPins().GetCodeRevision()
	if revision.GetCommit() != g.in.Scope.Candidate || revision.GetTree() != manifest.Tree ||
		!slices.Equal(history.Request.Argv, manifest.Argv) {
		return proof.ErrIntegrity
	}
	if !slices.ContainsFunc(
		history.Request.Keys,
		func(key *fleetv1.FleetWorkKey) bool { return matchesWork(key, attempt, g.in.Scope.Repository) },
	) {
		return proof.ErrForbidden
	}
	var found bool
	for _, record := range history.Records {
		if record.SupersedesRecordId == attempt.WardenAttempt {
			return proof.ErrStale
		}
		if record.RecordId == attempt.WardenAttempt && record.GetAttempt().GetMachine().GetMachineId() == attempt.Host {
			found = true
		}
	}
	if !found {
		return proof.ErrForbidden
	}
	return nil
}

func (g *proofGraph) invocation(raw, manifest string) error {
	argv, err := decodeStrings(raw)
	if err != nil {
		return err
	}
	if !slices.Equal(argv, g.nodes[manifest].GetManifest().Argv) {
		return proof.ErrIntegrity
	}
	return nil
}

func (g *proofGraph) instrument(ctx context.Context, attempt *v1.ProofRecord_Attempt, physical *physicalProof) error {
	scope := g.in.Scope
	if attempt.Capture == "" {
		return nil
	}
	capture, err := g.q.GetEvidenceCapture(ctx, attempt.Capture)
	if err != nil {
		return proofLookupError(err)
	}
	if capture.Epic != scope.Change || capture.Repository != scope.Repository ||
		capture.CommitSha != scope.Candidate ||
		capture.Host != attempt.Host {
		return proof.ErrForbidden
	}
	if invokeErr := g.invocation(capture.Argv, attempt.ManifestId); invokeErr != nil {
		return invokeErr
	}
	if attempt.Run != "" && physical.captured && physical.exit != capture.Exit {
		return proof.ErrIntegrity
	}
	physical.cpu, physical.exit, physical.captured = capture.CpuUsec, capture.Exit, capture.State == runEnded &&
		capture.NotCaptured == ""
	physical.timeout = sql.NullBool{Valid: physical.captured, Bool: capture.TimedOut != 0}
	return nil
}

func (g *proofGraph) nodeCheck(ctx context.Context, attempt *v1.ProofRecord_Attempt, physical *physicalProof) error {
	scope := g.in.Scope
	if attempt.Check != "" {
		// The witness needs its own execution on the pre-fix checkout.
		// A task check at that base is not its isolated measurement.
		if owner := g.owner; owner != nil && owner.taskCheck &&
			(owner.spec.TaskStage == witnessStage || attempt.Check != owner.spec.EvidenceRun) {
			return proof.ErrForbidden
		}
		check, err := g.q.GetEpicNodeCheck(ctx, attempt.Check)
		if err != nil {
			return proofLookupError(err)
		}
		if check.Epic != scope.Change || check.Revision != scope.Candidate || attempt.Capture != "" ||
			attempt.Run != "" {
			return proof.ErrForbidden
		}
		if invokeErr := g.invocation(check.Argv, attempt.ManifestId); invokeErr != nil {
			return invokeErr
		}
		physical.cpu, physical.exit, physical.captured = check.CpuUsec, check.Exit, check.State == runEnded &&
			check.NotRun == ""
	}
	return nil
}

func (g *proofGraph) taskOnlyRun(consumer *proofConsumer, run EvidenceRun) error {
	if !g.taskOnly(consumer) || run.Phase != consumer.Phase || run.Revision != consumer.Scope.Candidate ||
		!evidence.Current(g.owner.item, run.Spec) {
		return proof.ErrForbidden
	}
	return nil
}

// Only a registered delivery stage may span evidence growth. Registration
// compares the entire initial snapshot and liveOwner remeasures inputs.
func (g *proofGraph) currentSnapshot(scope *proofScope, snapshot string) bool {
	if scope.DeliverySnapshot == snapshot {
		return true
	}
	key, _, pinned := strings.Cut(snapshot, ".")
	return pinned && g.owner != nil && (g.owner.key.Stage == fulfillmentStage || g.owner.key.Stage == "") &&
		deliveryOwner(
			g.owner.spec,
		) && proto.Equal(scope, g.owner.scope()) && strings.HasPrefix(scope.DeliverySnapshot, key+".")
}

func (g *proofGraph) taskLink(ctx context.Context, seq int64, change, requirement string) error {
	var linked bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM epic_task_requirements WHERE epic=$1 AND task=$2 AND ($3='' OR requirement=$3)
 UNION ALL SELECT 1 FROM epic_task_contributes WHERE epic=$1 AND task=$2 AND ($3='' OR requirement=$3))`, change, seq, requirement).
		Scan(&linked)
	if err != nil {
		return fmt.Errorf("task claim: %w", err)
	}
	if linked == (requirement == "") {
		return proof.ErrForbidden
	}
	return nil
}
