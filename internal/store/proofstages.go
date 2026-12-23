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
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrStageRegistrationConflict identifies a frozen registration slot.
// Repeating the same registration cannot replace its existing identity.
var ErrStageRegistrationConflict = fmt.Errorf("%w: proof registration already frozen or retired", proof.ErrStale)

// stageLedger is private to the lifecycle transaction. The caller must verify
// live actor, agreement, pin and task/node generation before registering or
// using a composition. Public proofGraph.candidate never consults this ledger.
type stageLedger struct {
	q        *sqlcgen.Queries
	snapshot string
	source   releaseSource
}

// The activation freezes host inputs. Also remember the database inputs used
// to grant it, including refs and batch members that can move within a try.
func (l stageLedger) identity(a proof.Activation) []byte {
	if l.snapshot == "" {
		return []byte(a.Identity())
	}
	identity := strings.TrimSuffix(a.Identity(), "}") + `,"ownerSHA256":"` + l.snapshot + `"`
	if l.source.digest != "" {
		identity += fmt.Sprintf(`,"releaseSource":"%s","releaseNext":%d`, l.source.digest, l.source.next)
	}
	return []byte(identity + "}")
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

const fulfillmentStage = "fulfillment"

type stageOwner struct {
	taskProgress bool         // a new task receipt was appended in this transaction
	taskCheck    bool         // exact command receipt verified in this transaction
	pendingRed   *EvidenceRun // validated under the current transaction before KeepProof
	pendingGreen *EvidenceRun // the live green unit, validated under the current transaction before Decide links it
	fulfillment  bool
	item         evidence.Item
	writes       map[string]string
	key          proof.StageKey
	spec         proof.ActivationSpec
	snapshot     string
	release      bool
	source       releaseSource
	binding      proof.StageBinding
}

func (owner *stageOwner) owns(id string) bool {
	write, prior := owner.writes[id]
	return !prior || strings.HasPrefix(write, stageWritePrefix+owner.key.Key()+"/")
}

func (owner *stageOwner) accepts(consumer *proofConsumer) bool {
	spec := owner.spec
	return (spec.TaskStage == "" && len(spec.Delivery) == 0 || spec.Requirement == consumer.Requirement) &&
		consumer.Task == spec.Task &&
		consumer.TaskVersion == spec.TaskVersion &&
		consumer.TaskTry == spec.Try &&
		(spec.Slot == nil || consumer.GetSlot() == *spec.Slot) &&
		slices.Contains(owner.binding.Scope.Phases, consumer.Phase)
}

func (owner *stageOwner) scope() *proofScope { return owner.spec.Scope() }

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
	if err := g.authorize(ctx, g.access, g.in.Scope, nil); err != nil {
		return fmt.Errorf("stage access: %w", err)
	}
	if err := g.authority(ctx); err != nil {
		return err
	}
	if err := g.checkBinding(prepare); err != nil {
		return err
	}
	if err := g.checkLiveOwner(ctx, !prepare && g.baselineReceipt()); err != nil {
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
	policy, err := g.reads.declarations.Policy(*g.policy, &g.pin)
	if err != nil {
		return fmt.Errorf("stage policy: %w", err)
	}
	return owner.bind(policy, prepare)
}

func (owner *stageOwner) bind(policy proof.StagePolicy, prepare bool) error {
	if owner.spec.Node == deliveryKey &&
		slices.ContainsFunc(policy.Bindings, func(b proof.StageBinding) bool { return b.Stage == fulfillmentStage }) {
		if owner.key.Stage != "" && owner.key.Stage != fulfillmentStage {
			return proof.ErrForbidden
		}
		owner.fulfillment = true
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
	ledger := stageLedger{q: g.q, snapshot: owner.snapshot, source: owner.source}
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
			if spec.Snapshot != g.delivery.Snapshot {
				return proof.ErrStale
			}
			return g.registerOwner(ctx)
		}
		return proof.ErrStale
	}
	if err != nil {
		return proofLookupError(err)
	}
	// Older registrations still fence this exact cursor but cannot supply
	// evidence to a later one without a recorded source identity.
	if (row.Provisional == 1) != spec.Provisional {
		return proof.ErrStale
	}
	if string(row.IdentityJson) != string(ledger.identity(owner.key.Activation)) {
		ledger.source = releaseSource{}
		if !owner.release || string(row.IdentityJson) != string(ledger.identity(owner.key.Activation)) {
			return proof.ErrStale
		}
	}
	return nil
}

func (g *proofGraph) registerOwner(ctx context.Context) error {
	owner := g.owner
	spec := owner.spec
	// A changed input snapshot needs explicit invalidation. Concurrent retries of
	// the exact identity already returned above, under the same writer lock.
	// For a release, liveRelease verified the digest of append-only history.
	// Its next step or selection is a new receiver even at the same commit.
	var exists bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM proof_activations WHERE activation_key=$1 OR
 (change_id=$2 AND retired_reason IS NULL AND (convert_from(identity_json,'UTF8')::json #>> '{task}')=$3
 AND (convert_from(identity_json,'UTF8')::json #>> '{node}')=$4
 AND (convert_from(identity_json,'UTF8')::json #>> '{slot}')::bigint IS NOT DISTINCT FROM $5
 AND (convert_from(identity_json,'UTF8')::json #>> '{effective,version}')::bigint=$6
 AND (convert_from(identity_json,'UTF8')::json #>> '{effective,plan}')::bigint=$7
 AND (convert_from(identity_json,'UTF8')::json #>> '{taskVersion}')::bigint=$8
 AND (convert_from(identity_json,'UTF8')::json #>> '{generation}')::bigint=$9
 AND (convert_from(identity_json,'UTF8')::json #>> '{try}')::bigint=$10
 AND (convert_from(identity_json,'UTF8')::json #>> '{attempt}')::bigint=$11
 AND (convert_from(identity_json,'UTF8')::json #>> '{round}')::bigint=$12
 AND COALESCE((convert_from(identity_json,'UTF8')::json #>> '{taskStage}'),'')=$13
 AND COALESCE((convert_from(identity_json,'UTF8')::json #>> '{requirement}'),'')=$14
 AND (NOT $15::boolean OR (convert_from(identity_json,'UTF8')::json #>> '{inputDigest}')=$16)
 AND (convert_from(identity_json,'UTF8')::json #>> '{candidate}')=$17
 AND ($18<>'fulfillment' OR ((convert_from(identity_json,'UTF8')::json #>> '{actor}')=$19 AND (convert_from(identity_json,'UTF8')::json #>> '{inputDigest}')=$20))))`, owner.key.Activation.Key(), spec.Change, spec.Task, spec.Node, spec.Slot, spec.Effective.Version, spec.Effective.Plan, spec.TaskVersion, spec.Generation, spec.Try, spec.Attempt, spec.Round, spec.TaskStage, spec.Requirement, owner.release, spec.InputDigest, spec.Candidate, owner.key.Stage, spec.Actor, spec.InputDigest).Scan(&exists)
	if err != nil {
		return proofLookupError(err)
	}
	if exists {
		return ErrStageRegistrationConflict
	}
	return (stageLedger{q: g.q, snapshot: owner.snapshot, source: owner.source}).register(ctx, owner.key.Activation)
}

func matchesProofEpic(epic sqlcgen.Epic, spec proof.ActivationSpec) bool {
	return epic.SupersededBy == "" && epic.Phase != PhaseHeld && epic.Phase != PhaseClosedAbandoned &&
		epic.Phase != PhaseClosedSuperseded && (spec.Task != "" || epic.StoredBase == spec.ExecutionBase) &&
		spec.InputDigest != "" && spec.ResolutionDigest != ""
}

// A pause stops stage preparation, inspection and new run ownership. An
// already registered receiver can still retain a capture and file its verdict.
// The exact registration, task and evidence are checked on every write.
func (g *proofGraph) baselineReceipt() bool {
	if g.owner.key.Stage != baselineStage {
		return false
	}
	switch g.runOp {
	case retainOp, "complete":
		return true
	case "":
		// Ownership refresh and receiver progress have no records. Only
		// assessments may append records outside a physical run operation.
		for _, record := range g.in.Records {
			if record.GetRequest().GetReview() == nil && record.GetRequest().GetApplicability() == nil &&
				record.GetDecision().GetReview() == nil && record.GetDecision().GetApplicability() == nil &&
				record.GetResult().GetReview() == nil && record.GetResult().GetApplicability() == nil {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (g *proofGraph) liveOwner(ctx context.Context) error {
	return g.checkLiveOwner(ctx, false)
}

func (g *proofGraph) checkLiveOwner(ctx context.Context, receipt bool) error {
	spec := g.owner.spec
	epic, err := g.q.GetEpic(ctx, spec.Change)
	if err != nil {
		return proofLookupError(err)
	}
	if !matchesProofEpic(epic, spec) {
		return proof.ErrStale
	}
	if g.owner.fulfillment || g.owner.key.Stage == fulfillmentStage {
		return g.fulfillmentOwner(ctx)
	}
	if len(spec.Delivery) > 0 {
		if !deliveryOwner(spec) {
			return proof.ErrStale
		}
		return g.deliveryMembers(spec.Delivery)
	}
	if spec.Task != "" {
		if spec.TaskStage == baselineStage && !receipt && (epic.Paused != 0 || epic.Parked != "") {
			return proof.ErrStale
		}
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
	if node.Kind == integrateKind &&
		(stage == "round" || stage == "" && spec.Provisional && node.Revision != spec.Candidate) {
		return g.liveRound(ctx, epic, node)
	}
	if node.Kind == releaseKind {
		return g.liveRelease(ctx, epic, node)
	}
	if node.Round != spec.Round || !stageCandidate(spec, epic, node) {
		return proof.ErrStale
	}
	return g.nodeSnapshot(ctx, epic, node)
}

func (g *proofGraph) liveRelease(ctx context.Context, epic sqlcgen.Epic, node sqlcgen.EpicNodeRun) error {
	spec := g.owner.spec
	if stage := g.owner.key.Stage; stage != releaseKind && stage != "" {
		return proof.ErrStale
	}
	runs, err := readReleaseRuns(ctx, g.q, spec.Change)
	if err != nil {
		return err
	}
	selection, err := ReleaseProofSelection(runs, node.Attempt, node.Revision)
	if err != nil {
		return err
	}
	if spec.InputDigest != selection.Digest {
		return proof.ErrStale
	}
	// A resumed attempt can inherit a candidate. A passed release step
	// can advance it. Keep the real node in the ownership snapshot.
	checked := node
	checked.Revision = selection.Head
	g.owner.release = true
	g.owner.source.next = selection.Next
	if node.Round != spec.Round || !stageCandidate(spec, epic, checked) {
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
	if g.owner.release {
		if sourceErr := g.owner.releaseInputs(epic.Candidate, node, batch, releases); sourceErr != nil {
			return sourceErr
		}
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
	if !liveTaskVersion(row, spec) {
		return proof.ErrStale
	}
	if spec.WriterStep != "" {
		if writerErr := g.writerGate(ctx, row, spec); writerErr != nil {
			return writerErr
		}
	} else if spec.Round != 0 || spec.Provisional || (row.Base != spec.Candidate && row.Revision != spec.Candidate) {
		return proof.ErrStale
	}
	if spec.Solution != "" && (spec.Solution != row.Revision || spec.Candidate != row.Base) {
		return proof.ErrStale
	}
	if checkErr := g.taskSnapshot(ctx, row, spec); checkErr != nil {
		return checkErr
	}
	if spec.TaskStage == candidateStage {
		return g.solutionWitness(ctx, spec)
	}
	return nil
}

func (g *proofGraph) writerGate(ctx context.Context, row sqlcgen.EpicTask, spec proof.ActivationSpec) error {
	step, err := g.q.GetStep(ctx, spec.WriterStep)
	if err != nil {
		return proofLookupError(err)
	}
	if !matchesWriterGate(step, row, spec, g.owner.key) {
		return proof.ErrStale
	}
	if step.LoopStage == StepStageTurn && spec.Round > step.LoopRound {
		if earlyErr := g.requireEarlyGate(ctx, step); earlyErr != nil {
			return earlyErr
		}
	}
	return validateWriterSource(step, spec)
}

func matchesWriterGate(
	step sqlcgen.StepDetail,
	row sqlcgen.EpicTask,
	spec proof.ActivationSpec,
	key proof.StageKey,
) bool {
	return spec.Provisional && row.Step == step.ID && !step.ReadOnly && step.EndValue == "" &&
		step.Epic == spec.Change && step.Task == spec.Task && step.Revision == spec.ExecutionBase &&
		writerGateRound(step, spec.Round) && step.Host == spec.Host && step.GateName != "" &&
		(key.Stage == "" || key.Stage == writerGateStage && key.Gate == step.GateName)
}

// The stage and delivery reads use the same activation. Only a live
// controller-created subscription can authorize the next round early.
func (g *proofGraph) requireEarlyGate(ctx context.Context, step sqlcgen.StepDetail) error {
	key := proof.StageKey{Activation: g.owner.key.Activation, Stage: writerGateStage, Gate: step.GateName}
	open, err := g.q.OpenStepCommands(ctx, step.ID)
	if err != nil {
		return proofLookupError(err)
	}
	for _, item := range open {
		row, readErr := g.q.CommandRunByID(ctx, item.ID)
		if readErr != nil {
			return proofLookupError(readErr)
		}
		if row.Fenced != 0 || row.Producer.Valid || row.LegacyWatch != 0 || row.Host != step.Host ||
			row.Dir != step.Worktree {
			continue
		}
		run, decodeErr := commandRunOf(row)
		if decodeErr != nil {
			return decodeErr
		}
		if slices.Equal(run.Run, []string{"", key.Key()}) &&
			slices.Equal(run.Argv, []string{"orrery", "task-check", step.Epic, step.GateName, g.owner.spec.Candidate}) {
			return nil
		}
	}
	return proof.ErrStale
}

// enterChecks persists the checks stage before the writer calls its task
// gate. commitReturn advances LoopRound only after that gate finishes.
// An explicit task-check during the writing turn uses that same next round.
// The ordinary return still resolves and inspects its own exact activation.
func writerGateRound(step sqlcgen.StepDetail, round int64) bool {
	early := step.LoopStage == StepStageTurn && !step.LoopHeld
	return round == step.LoopRound || ((early || step.LoopStage == StepStageChecks) && round == step.LoopRound+1)
}

func validateWriterSource(step sqlcgen.StepDetail, spec proof.ActivationSpec) error {
	var source struct {
		Step       string  `json:"step"`
		Change     string  `json:"change"`
		Task       string  `json:"task"`
		Gate       string  `json:"gate"`
		Stage      string  `json:"stage"`
		Base       string  `json:"base"`
		Version    int64   `json:"version"`
		Try        int64   `json:"try"`
		Generation int64   `json:"generation"`
		Rerun      int64   `json:"rerun"`
		Slot       *uint32 `json:"slot"`
	}
	data, found := strings.CutPrefix(step.GateSource, "task-proof-v1:")
	if !found || json.Unmarshal([]byte(data), &source) != nil || source.Step != step.ID ||
		source.Change != spec.Change || source.Task != spec.Task || source.Gate != step.GateName ||
		source.Stage != writerGateStage || source.Base != step.Revision || source.Version != spec.TaskVersion ||
		source.Try != spec.Try || source.Generation != spec.Generation || source.Rerun != spec.Attempt ||
		source.Slot == nil || *source.Slot != *spec.Slot {
		return proof.ErrForbidden
	}
	return nil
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
	g.owner.item, err = task.StageEvidence(spec.TaskStage, spec.TaskVersion, spec.Slot)
	if err != nil {
		return err
	}
	if spec.TaskStage != "" {
		if runErr := g.taskEvidence(ctx, row, task, spec); runErr != nil {
			return runErr
		}
	}
	return g.owner.freezeRows(row.Base, row.Revision, row.Refs, row.Batch, task.Evidence, task.AdditionalEvidence)
}

// ParallelBaseline reports whether the first red unit of a new task or
// checking version owns all ordinary capture slots. Reruns and partially
// consumed baselines authorize only their current unit.
func (task ChangeTask) ParallelBaseline() bool {
	b := task.Build
	if b.Stage != evidence.PhaseRed || b.ProofPos != 0 || b.Rerun != 0 ||
		b.Held != "" || task.Park.Parked() || len(task.AdditionalEvidence) == 0 {
		return false
	}
	_, checking := task.Checking()
	return (b.Attempt == 0 || checking) && task.OrdinaryCaptures()
}

// StageEvidence selects the same version and slot for discovery, execution and
// the store's authority check. Only the active red unit measures a proposed
// version. Its evidence does not become the task's until the version settles.
func (task ChangeTask) StageEvidence(stage string, version int64, slot *uint32) (evidence.Item, error) {
	if slot == nil || int(*slot) > len(task.AdditionalEvidence) {
		return evidence.Item{}, proof.ErrStale
	}
	if checking, ok := task.Checking(); ok && stage == baselineStage {
		if task.Build.Stage != evidence.PhaseRed || version != checking.Version ||
			(int64(*slot) != task.Build.ProofPos && !task.ParallelBaseline()) {
			return evidence.Item{}, proof.ErrStale
		}
		task.Build.ProofPos = int64(*slot)
		return task.RunItem(evidence.PhaseRed), nil
	}
	if task.Version != version {
		return evidence.Item{}, proof.ErrStale
	}
	if *slot > 0 {
		return task.AdditionalEvidence[*slot-1], nil
	}
	return task.Evidence, nil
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
	if prepErr := s.prepareProofHistory(ctx, owner.scope()); prepErr != nil {
		return prepErr
	}
	if binding != nil {
		owner.binding = *binding
	}
	err = s.writeDB(ctx, func(db sqlcgen.DBTX) error {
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
	// Stage rows are keyed by activation and do not move the Change revision.
	// Wake the owning build after commit, never on rollback or receipt replay.
	if err == nil && owner.taskProgress {
		s.fireEpicsChanged([]string{owner.spec.Change})
	}
	return err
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
		if readErr := db.QueryRowContext(ctx, "SELECT retired_reason FROM proof_activations WHERE activation_key=$1", activation.Key()).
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

// RecordProofReceiver advances one live receiver. A completed physical run
// can be delivered again after any restart.
func (s *Store) RecordProofReceiver(ctx context.Context, auth proof.RunAuthority, p proof.StageProgress) error {
	if p.Key.Key() == "" || p.Key != auth.Access.Stage || p.ApplicationID == "" ||
		(p.Disposition != proof.Outstanding && p.Disposition != proof.Settled) {
		return proof.ErrInvalid
	}
	return s.stageTransaction(ctx, auth, p.Key, nil, func(g *proofGraph) error {
		last, err := g.lastProgress(ctx, p)
		if err != nil {
			return err
		}
		p.Revision = last.Revision + 1
		if last.ApplicationID == p.ApplicationID {
			p.Revision = last.Revision
		}
		if verifyErr := g.verifyProgress(ctx, &p); verifyErr != nil {
			return verifyErr
		}
		if last.Disposition == proof.Settled && last.ApplicationID != p.ApplicationID {
			// A late negative delivery cannot undo a receiver's settlement.
			if p.Disposition == proof.Outstanding {
				return nil
			}
			return proof.ErrStale
		}
		if appendErr := g.appendProgress(ctx, last, p); appendErr != nil {
			return appendErr
		}
		if last.Revision == p.Revision || p.Disposition != proof.Outstanding {
			return nil
		}
		return g.returnReceiver(ctx, p)
	})
}

func (g *proofGraph) returnReceiver(ctx context.Context, p proof.StageProgress) error {
	result := g.nodes[p.ApplicationID]
	applied := result.GetResult().GetApplicability()
	if result.GetResult().GetDecisionId() != p.DecisionID ||
		g.nodes[p.DecisionID].GetDecision().GetRequestRecordId() != p.RequestID ||
		len(applied.GetRemainingObligationIds()) == 0 || result.State == v1.ProofRecord_OUTCOME_SUCCEEDED {
		return proof.ErrIntegrity
	}
	if p.Key.Stage == baselineStage {
		// The build consumes the latest disposition after the whole delivery
		// and parks just this task with the ordinary retryable planner wake.
		return nil
	}
	if g.owner.fulfillment {
		g.in.Records = []*proof.Record{result}
		return g.wakeDelivery(ctx)
	}
	spec := g.owner.spec
	cause := fmt.Sprintf(
		"Proof %s %s %s remains outstanding (%s). %s Inspect application %s and its observation. Correct the evidence or approach in place if needed. Preserve the agreed claim and prior runs.",
		spec.Task,
		p.Key.Stage,
		p.Obligation,
		spec.Requirement,
		CapTurnText(result.Reason),
		p.ApplicationID,
	)
	return insertTriggerOnce(ctx, g.q, spec.Change, "proof-receiver/"+p.ApplicationID, cause, time.Now())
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
		if err := graph.advanceProgress(ctx, progress); err != nil {
			return err
		}
		if progress.Key.Stage == fulfillmentStage && progress.DecisionID != "" {
			graph.in.Records = []*proof.Record{graph.nodes[progress.DecisionID]}
			return graph.wakeDelivery(ctx)
		}
		return nil
	})
}

func (g *proofGraph) lastProgress(ctx context.Context, progress proof.StageProgress) (proof.StageProgress, error) {
	history, err := g.q.StageHistory(ctx, progress.Key.Key())
	if err != nil {
		return proof.StageProgress{}, proofLookupError(err)
	}
	var last proof.StageProgress
	for _, record := range history {
		if record.Obligation == progress.Obligation {
			last = progressOf(progress.Key.Activation, record)
		}
	}
	return last, nil
}

func (g *proofGraph) advanceProgress(ctx context.Context, progress proof.StageProgress) error {
	last, err := g.lastProgress(ctx, progress)
	if err != nil {
		return err
	}
	return g.appendProgress(ctx, last, progress)
}

func (g *proofGraph) appendProgress(ctx context.Context, last, progress proof.StageProgress) error {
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
	g.owner.taskProgress = g.owner.spec.Task != ""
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
	if err := g.progressLinks(ctx, progress); err != nil {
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

func (g *proofGraph) progressLinks(ctx context.Context, progress *proof.StageProgress) error {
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
	return g.disposition(ctx, progress)
}

func (g *proofGraph) disposition(ctx context.Context, progress *proof.StageProgress) error {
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
		progress.Exclusion = nil
		if decision.GetSelection() != nil {
			return g.readerExclusion(ctx, progress)
		}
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
		policy, policyErr := graph.reads.declarations.Policy(*graph.policy, &graph.pin)
		if policyErr != nil {
			return fmt.Errorf("inspect policy: %w", policyErr)
		}
		return graph.inspectBindings(ctx, activation, policy.Bindings, &out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (g *proofGraph) inspectBindings(
	ctx context.Context, activation proof.Activation, bindings []proof.StageBinding, out *[]proof.StageProgress,
) error {
	ids := make([]string, len(bindings))
	for i, b := range bindings {
		key := proof.StageKey{Activation: activation, Stage: b.Stage, Gate: b.Gate}
		ids[i] = key.Key()
	}
	// Query by the expected keys. Filtering by activation alone would
	// silently omit a row whose activation_key was corrupted.
	rows, readErr := g.q.CurrentStageProgress(ctx, ids)
	if readErr != nil {
		return proofLookupError(readErr)
	}
	byKey := make(map[string][]sqlcgen.ProofStageProgress, len(bindings))
	for _, row := range rows {
		byKey[row.StageKey] = append(byKey[row.StageKey], row)
	}
	for i, b := range bindings {
		key := proof.StageKey{Activation: activation, Stage: b.Stage, Gate: b.Gate}
		g.owner.binding, g.owner.key = b, key
		if inspectErr := g.inspectBinding(ctx, key, byKey[ids[i]], out); inspectErr != nil {
			return inspectErr
		}
	}
	return nil
}

func (g *proofGraph) inspectBinding(
	ctx context.Context, key proof.StageKey, rows []sqlcgen.ProofStageProgress, out *[]proof.StageProgress,
) error {
	for _, record := range rows {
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

func (g *proofGraph) readerExclusion(ctx context.Context, progress *proof.StageProgress) error {
	req := g.nodes[progress.RequestID].GetRequest()
	sel := req.GetSelection()
	if len(sel.GetManifestIds()) != 1 || len(sel.GetObligationIds()) != 1 {
		return proof.ErrInvalid
	}
	ob, witness, err := g.obligation(req.Receiver)
	if err != nil {
		return err
	}
	manifestID, id := sel.ManifestIds[0], sel.ObligationIds[0]
	for _, ref := range []string{progress.RequestID, progress.DecisionID, manifestID, id} {
		if g.owner.writes[ref] == "" || !g.owner.owns(ref) || g.retired[ref] ||
			!proto.Equal(g.nodes[ref].GetScope(), g.in.Scope) {
			return proof.ErrStale
		}
	}
	if len(ob.Witnesses) != 1 || !proto.Equal(g.nodes[id].GetObligation().GetConsumer(), req.Receiver) ||
		g.nodes[manifestID].GetManifest().
			GetRecipe() !=
			ob.Recipe || g.manifest(g.nodes[manifestID].GetManifest()) != nil {
		return proof.ErrInvalid
	}
	manifest, err := g.fullManifest(ctx, manifestID)
	if err != nil {
		return err
	}
	progress.Exclusion = &proof.ReaderExclusion{
		Request:  g.nodes[progress.RequestID],
		Decision: g.nodes[progress.DecisionID],
		Manifest: manifest,
		Member:   witness.Member,
	}
	if !progress.AllowsExclusion(ob.Scope, g.owner.binding.Scope) {
		return proof.ErrForbidden
	}
	return nil
}

const baselineStage = "task-baseline"
const candidateStage = "task-candidate"
const writerGateStage = "task-gate"

func (g *proofGraph) solutionWitness(ctx context.Context, spec proof.ActivationSpec) error {
	stage, _, found := strings.Cut(spec.Witness, "/")
	if !found || stage == "" || spec.Claim == nil {
		return proof.ErrStale
	}
	history, err := g.q.StageHistory(ctx, stage)
	if err != nil {
		return proofLookupError(err)
	}
	if len(history) == 0 {
		return proof.ErrStale
	}
	row, err := g.q.LiveProofActivation(
		ctx,
		sqlcgen.LiveProofActivationParams{
			ActivationKey: history[0].ActivationKey,
			ChangeID:      spec.Change,
			Candidate:     spec.ExecutionBase,
		},
	)
	if err != nil {
		return proofLookupError(err)
	}
	var before proof.ActivationSpec
	if json.Unmarshal(row.IdentityJson, &before) != nil {
		return proof.ErrIntegrity
	}
	if !matchingWitness(before, spec) {
		return proof.ErrStale
	}
	activation, err := proof.FreezeActivation(before)
	if err != nil {
		return fmt.Errorf("restore witness: %w", err)
	}
	key := proof.StageKey{Activation: activation, Stage: witnessStage}
	if key.Key() != stage {
		return proof.ErrStale
	}
	return g.verifyWitness(ctx, key, spec.Witness)
}

func matchingWitness(before, solution proof.ActivationSpec) bool {
	if before.TaskStage != witnessStage || before.Candidate != solution.ExecutionBase ||
		before.Solution != solution.Candidate ||
		before.Witness != "" {
		return false
	}
	// The two requests differ in phase and only the red checkout carries an overlay.
	solution.InputDigest = before.InputDigest
	solution.Witness = ""
	solution.Candidate, solution.Solution = solution.ExecutionBase, solution.Candidate
	solution.TaskStage = before.TaskStage
	solution.Overlay = before.Overlay
	return reflect.DeepEqual(before, solution)
}

func (g *proofGraph) verifyWitness(ctx context.Context, key proof.StageKey, expected string) error {
	owner, err := decodeOwner(key)
	if err != nil {
		return err
	}
	red := &proofGraph{
		owner:    owner,
		tx:       g.tx,
		q:        g.q,
		delivery: g.delivery,
		access:   g.access,
		reads:    g.reads,
		in: proof.Append{
			Actor: owner.spec.Actor,
			Scope: owner.scope(),
		},
		nodes:   map[string]*proof.Record{},
		retired: map[string]bool{},
	}
	red.access.Stage = key
	if checkErr := red.actor(ctx, owner.spec.Change); checkErr != nil {
		return checkErr
	}
	if checkErr := red.checkStage(ctx, false); checkErr != nil {
		return checkErr
	}
	var rows []proof.StageProgress
	bindings := []proof.StageBinding{red.owner.binding}
	if checkErr := red.inspectBindings(ctx, key.Activation, bindings, &rows); checkErr != nil {
		return checkErr
	}
	if len(rows) != 1 || !rows[0].Resolved() ||
		rows[0].Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		proof.WitnessIdentity(key, rows) != expected {
		return proof.ErrStale
	}
	return nil
}

const witnessStage = "task-witness"

func baselineAtBase(row sqlcgen.EpicTask, spec proof.ActivationSpec) bool {
	return spec.TaskStage == baselineStage && row.Stage == evidence.PhaseRed && row.Base != "" &&
		row.Base == spec.Candidate && spec.Slot != nil && spec.WriterStep == ""
}

func activeBaseline(row sqlcgen.EpicTask, spec proof.ActivationSpec) bool {
	return baselineAtBase(row, spec) && int64(*spec.Slot) == row.ProofPos
}

func (g *proofGraph) stageSlotRun(
	ctx context.Context,
	row sqlcgen.EpicTask,
	task ChangeTask,
	spec proof.ActivationSpec,
	phase string,
) (*EvidenceRun, error) {
	_, linked, err := slotRun(row.Seq, task, &proofConsumer{Slot: spec.Slot, Phase: phase})
	if err != nil {
		return nil, proof.ErrStale
	}
	if phase != evidence.PhaseRed {
		if linked != nil {
			return linked, nil
		}
		return g.stagePendingGreen(ctx, row, task, spec)
	}
	_, checking := task.Checking()
	// After the first attempt a link is the accepted run of the planner's version. A checking version reruns the
	// red unit under its own evidence while that link stays in place, so its run is reconstructed below instead.
	// The link is replaced only by the decision.
	if linked != nil && row.Attempt != 0 && !checking {
		return linked, nil
	}
	// Decide publishes the slot only after judgment. Reconstruct the runner's
	// exact unit from the same task snapshot, without writing a provisional link.
	if linked != nil && row.Attempt == 0 && linked.ID != spec.EvidenceRun || !activeBaseline(row, spec) ||
		g.owner.item.AfterRelease ||
		task.ProofRunID(task.UnitScope(row.Epic), row.Stage, row.Attempt, row.Rerun) != spec.EvidenceRun {
		return nil, proof.ErrStale
	}
	if linkErr := g.taskLink(ctx, row.Seq, row.Epic, spec.Requirement); linkErr != nil {
		return nil, linkErr
	}
	run, err := taskRunOf(ctx, g.q, spec.EvidenceRun)
	if err != nil {
		return nil, proofLookupError(err)
	}
	g.owner.pendingRed = &run
	return &run, nil
}

// activeSolution reports whether the task row is at the live green unit of the spec's slot, at the spec's base and
// solution. The pre-fix witness names the solution separately from its base checkout; the candidate stage runs on it.
func activeSolution(row sqlcgen.EpicTask, spec proof.ActivationSpec) bool {
	var solution string
	switch spec.TaskStage {
	case witnessStage:
		solution = spec.Solution
	case candidateStage:
		solution = spec.Candidate
	default:
		return false
	}
	return row.Stage == evidence.PhaseGreen && row.Base != "" && row.Base == spec.ExecutionBase &&
		row.Revision != "" && row.Revision == solution && spec.Slot != nil && int64(*spec.Slot) == row.ProofPos
}

// stagePendingGreen reconstructs the runner's exact green unit while it is unlinked. RequireSolution assesses the
// completed run before Decide links it after judgment, so, as for a pending red, the store accepts only the unit the
// runner gives this try, rerun, slot and item at the row's solution, and writes no provisional link. It is kept apart
// from the red overlay: a checking version never measures green.
func (g *proofGraph) stagePendingGreen(
	ctx context.Context,
	row sqlcgen.EpicTask,
	task ChangeTask,
	spec proof.ActivationSpec,
) (*EvidenceRun, error) {
	if !activeSolution(row, spec) || g.owner.item.AfterRelease ||
		task.ProofRunID(task.UnitScope(row.Epic), evidence.PhaseGreen, row.Attempt, row.Rerun) != spec.EvidenceRun {
		return nil, proof.ErrStale
	}
	if linkErr := g.taskLink(ctx, row.Seq, row.Epic, spec.Requirement); linkErr != nil {
		return nil, linkErr
	}
	run, err := taskRunOf(ctx, g.q, spec.EvidenceRun)
	if err != nil {
		return nil, proofLookupError(err)
	}
	g.owner.pendingGreen = &run
	return &run, nil
}

func (g *proofGraph) taskEvidence(
	ctx context.Context,
	row sqlcgen.EpicTask,
	task ChangeTask,
	spec proof.ActivationSpec,
) error {
	data, encodeErr := json.Marshal(g.owner.item)
	if encodeErr != nil {
		return fmt.Errorf("task evidence: %w", encodeErr)
	}
	if spec.EvidenceDigest != proofHash(data) || spec.WriterStep != "" ||
		g.owner.key.Stage != "" && g.owner.key.Stage != spec.TaskStage {
		return proof.ErrStale
	}
	phase := evidence.PhaseGreen
	if spec.TaskStage == baselineStage {
		phase = evidence.PhaseRed
	}
	if task.OrdinaryCaptures() {
		return g.stageTaskCheck(ctx, row, task, spec)
	}
	run, err := g.stageSlotRun(ctx, row, task, spec, phase)
	if err != nil {
		return err
	}
	if run == nil || run.ID != spec.EvidenceRun || !evidence.Current(g.owner.item, run.Spec) {
		return proof.ErrStale
	}
	if !currentStageRun(row, spec, run, phase) {
		return proof.ErrStale
	}
	consumer := &proofConsumer{
		Scope:       g.owner.scope(),
		Task:        spec.Task,
		TaskVersion: spec.TaskVersion,
		TaskTry:     spec.Try,
		Slot:        spec.Slot,
		Requirement: spec.Requirement,
		Phase:       phase,
	}
	if spec.Requirement != "" {
		return g.deliveryProofOwner(ctx, consumer, run.ID, row.Seq)
	}
	return nil
}

// Both solution stages name the same successful green capture. The witness
// itself is measured independently against the base, then verified again
// by solutionWitness before a candidate can use its judgment.
func (g *proofGraph) stageTaskCheck(
	ctx context.Context, row sqlcgen.EpicTask, task ChangeTask, spec proof.ActivationSpec,
) error {
	// StageEvidence has checked the item, version and slot bounds. Derive
	// exactly this sibling's check from the live task, leaving the durable
	// cursor in place until the builder has all judgments.
	if baselineAtBase(row, spec) && task.ParallelBaseline() {
		task.Build.ProofPos = int64(*spec.Slot)
	} else if !activeBaseline(row, spec) && !activeSolution(row, spec) {
		return proof.ErrStale
	}
	if g.owner.item.AfterRelease || spec.EvidenceRun != task.CaptureCheckID(row.Epic, row.Rerun) {
		return proof.ErrStale
	}
	if err := g.taskLink(ctx, row.Seq, row.Epic, spec.Requirement); err != nil {
		return err
	}
	check, err := latestTaskCapture(ctx, g.tx, row.Epic, task)
	if err != nil {
		return err
	}
	if !task.MatchesCapture(row.Epic, check) {
		return proof.ErrStale
	}
	g.owner.taskCheck = true
	if spec.Requirement == "" {
		return nil
	}
	consumer := &proofConsumer{Scope: g.owner.scope(), Requirement: spec.Requirement}
	return g.deliveryProofOwner(ctx, consumer, check.ID, row.Seq)
}

// Select by insertion order, since several retries can finish in one
// clock tick. A later failed or timed-out execution supersedes a pass.
// Runs which never measured the command supply no observation.
func latestTaskCapture(ctx context.Context, db sqlcgen.DBTX, change string, task ChangeTask) (NodeCheck, error) {
	b := task.Build
	item := task.RunItem(b.Stage)
	argv, err := encodeList(item.Capture)
	if err != nil {
		return NodeCheck{}, err
	}
	var id string
	err = db.QueryRowContext(ctx, `SELECT id FROM epic_node_checks
 WHERE epic=$1 AND path=$2 AND revision=$3 AND argv=$4 AND limit_seconds=$5
 AND step='' AND gate='' AND sample='' AND stopped='' AND on_controller=0
 AND state='ended' AND not_run='' AND (exit<>$6 OR timed_out<>0)
 ORDER BY source_ordinal DESC LIMIT 1`, change, OrdinaryReceiptPath(task.Seq, task.Generation, b.Stage, b.ProofPos),
		b.captureRevision(), argv, item.Limit, EnvironmentExit).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeCheck{}, proof.ErrStale
	}
	if err != nil {
		return NodeCheck{}, proofLookupError(err)
	}
	row, err := sqlcgen.New(db).GetEpicNodeCheck(ctx, id)
	if err != nil {
		return NodeCheck{}, proofLookupError(err)
	}
	return nodeCheckOf(row)
}

// PriorWitness recovers an already identified assertion before asking the
// model again. This is only an input to PrepareStage, which rechecks authority.
func (s *Store) PriorWitness(
	ctx context.Context,
	spec proof.ActivationSpec,
) (*proof.ClaimExpectation, proof.Basis, error) {
	if spec.TaskStage != witnessStage || spec.InputDigest == "" {
		return nil, "", proof.ErrInvalid
	}
	var identity []byte
	err := s.read.QueryRowContext(ctx, `SELECT identity_json FROM proof_activations
 WHERE change_id=$1 AND candidate=$2 AND retired_reason IS NULL
 AND (convert_from(identity_json,'UTF8')::json #>> '{taskStage}')=$3 AND (convert_from(identity_json,'UTF8')::json #>> '{inputDigest}')=$4
 AND (convert_from(identity_json,'UTF8')::json #>> '{snapshot}')=$5 AND (convert_from(identity_json,'UTF8')::json #>> '{actor}')=$6`,
		spec.Change, spec.Candidate, spec.TaskStage, spec.InputDigest, spec.Snapshot, spec.Actor).Scan(&identity)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", proofLookupError(err)
	}
	var prior proof.ActivationSpec
	if json.Unmarshal(identity, &prior) != nil || prior.Claim == nil {
		return nil, "", proof.ErrIntegrity
	}
	spec.Claim, spec.ClaimBasis = prior.Claim, prior.ClaimBasis
	left, leftErr := proof.FreezeActivation(spec)
	right, rightErr := proof.FreezeActivation(prior)
	if leftErr != nil || rightErr != nil || left != right {
		return nil, "", proof.ErrStale
	}
	return spec.Claim, spec.ClaimBasis, nil
}

func currentStageRun(row sqlcgen.EpicTask, spec proof.ActivationSpec, run *EvidenceRun, phase string) bool {
	revision := row.Revision
	if phase == evidence.PhaseRed {
		revision = row.Base
	}
	return run.Epic == spec.Change && run.Item == spec.Task && run.Phase == phase && run.Revision == revision &&
		!run.Ended.IsZero()
}

// PriorSolutionClaims reads only completed sibling slots of the active
// candidate. Ordinary receipts here are private to the task. SolutionClaims
// keeps them out of integration until the task itself is done.
func (s *Store) PriorSolutionClaims(
	ctx context.Context, change string, task ChangeTask, requirement string,
) ([]proof.RecipeClaim, error) {
	var claims []proof.RecipeClaim
	if task.Build.ProofPos < 0 || task.Build.ProofPos > int64(len(task.AdditionalEvidence)) {
		return nil, proof.ErrInvalid
	}
	for slot := range int(task.Build.ProofPos) {
		rows, err := s.solutionClaims(ctx, change, task, slot, []string{requirement})
		if err != nil {
			return nil, err
		}
		claims = append(claims, rows...)
	}
	return claims, nil
}

// SolutionClaims reads required tests from the authorized candidate
// expectations, independently of the receiving checkout or test report.
// The returned claims grant no credit. Composition measures them again.
func (s *Store) SolutionClaims(
	ctx context.Context,
	change string,
	task ChangeTask,
	slot int,
) ([]proof.RecipeClaim, error) {
	if slot < 0 || slot > len(task.AdditionalEvidence) {
		return nil, proof.ErrInvalid
	}
	if task.OrdinaryCaptures() && task.Status != taskDone {
		return nil, nil
	}
	links := slices.Concat(task.Requirements, task.Contributes)
	slices.Sort(links)
	if len(links) == 0 {
		links = []string{""}
	}
	return s.solutionClaims(ctx, change, task, slot, slices.Compact(links))
}

func (s *Store) solutionClaims(
	ctx context.Context, change string, task ChangeTask, slot int, links []string,
) ([]proof.RecipeClaim, error) {
	task.Build.Stage, task.Build.ProofPos = evidence.PhaseGreen, int64(slot)
	item := task.RunItem(evidence.PhaseGreen)
	if item.AfterRelease || item.Kind == evidence.KindClosure {
		return nil, nil
	}
	runID, check, err := s.solutionReceipt(ctx, change, task, item)
	if err != nil || runID == "" {
		return nil, err
	}
	data, err := json.Marshal(item)
	if err != nil {
		return nil, fmt.Errorf("solution item: %w", err)
	}
	claims := make([]proof.RecipeClaim, 0, len(links))
	for _, link := range links {
		spec, readErr := s.solutionSpec(ctx, change, task, runID, link)
		if readErr != nil {
			return nil, readErr
		}
		task.Build.Rerun = spec.Attempt
		if check != nil && !task.MatchesCapture(change, *check) {
			return nil, proof.ErrStale
		}
		if !matchesSolutionClaim(spec, task.Build.Base, runID, data) {
			return nil, proof.ErrStale
		}
		claims = append(
			claims,
			proof.RecipeClaim{
				Task:        spec.Task,
				Requirement: link,
				Run:         runID,
				Conclusion:  item.Conclusion,
				Argv:        item.Capture,
				Structured:  spec.Claim,
				Basis:       spec.ClaimBasis,
				Witnesses:   spec.Claim.Tests,
			},
		)
	}
	return claims, nil
}

func (s *Store) solutionSpec(
	ctx context.Context,
	change string,
	task ChangeTask,
	runID, link string,
) (proof.ActivationSpec, error) {
	var spec proof.ActivationSpec
	var identity []byte
	err := s.read.QueryRowContext(ctx, `SELECT MIN(convert_from(identity_json,'UTF8')) FROM proof_activations a
 WHERE change_id=$1 AND candidate=$2 AND retired_reason IS NULL
 AND (convert_from(identity_json,'UTF8')::json #>> '{taskStage}')='task-candidate'
 AND (convert_from(identity_json,'UTF8')::json #>> '{task}')=$3 AND (convert_from(identity_json,'UTF8')::json #>> '{taskVersion}')::bigint=$4
 AND (convert_from(identity_json,'UTF8')::json #>> '{generation}')::bigint=$5 AND (convert_from(identity_json,'UTF8')::json #>> '{try}')::bigint=$6
 AND (convert_from(identity_json,'UTF8')::json #>> '{slot}')::bigint=$7
 AND (convert_from(identity_json,'UTF8')::json #>> '{evidenceRun}')=$8
 AND COALESCE((convert_from(identity_json,'UTF8')::json #>> '{requirement}'),'')=$9
 AND (SELECT p.disposition FROM proof_stage_progress p
      WHERE p.activation_key=a.activation_key AND p.stage='task-candidate'
      ORDER BY p.revision DESC LIMIT 1)='settled'
 HAVING COUNT(*)=1`, change, task.Build.Revision, fmt.Sprintf("T%d", task.Seq), task.Version, task.Generation, task.Build.Attempt, task.Build.ProofPos, runID, link).Scan(&identity)
	if err != nil {
		return spec, proofLookupError(err)
	}
	if json.Unmarshal(identity, &spec) != nil {
		return spec, proof.ErrIntegrity
	}
	return spec, nil
}

func matchesSolutionClaim(spec proof.ActivationSpec, base, runID string, data []byte) bool {
	return spec.ExecutionBase == base && spec.EvidenceRun == runID &&
		spec.Claim != nil && spec.Witness != "" && spec.EvidenceDigest == proofHash(data) &&
		spec.Claim.ItemDigest == spec.EvidenceDigest
}

func (s *Store) solutionReceipt(
	ctx context.Context, change string, task ChangeTask, item evidence.Item,
) (string, *NodeCheck, error) {
	if task.OrdinaryCaptures() {
		check, err := latestTaskCapture(ctx, s.read, change, task)
		if err != nil {
			return "", nil, err
		}
		if check.Exit != 0 || check.TimedOut {
			return "", nil, proof.ErrStale
		}
		return check.ID, &check, nil
	}
	run := task.Green
	if slot := int(task.Build.ProofPos); slot > 0 {
		if slot > len(task.AdditionalRuns) {
			return "", nil, proof.ErrStale
		}
		run = task.AdditionalRuns[slot-1].Green
	}
	if run == nil && task.Status != taskDone {
		return "", nil, nil
	}
	if !matchesSolutionRun(change, task, item, run) {
		return "", nil, proof.ErrStale
	}
	return run.ID, nil, nil
}

func matchesSolutionRun(change string, task ChangeTask, item evidence.Item, run *EvidenceRun) bool {
	return run != nil && run.ID != "" && run.Epic == change && run.Item == fmt.Sprintf("T%d", task.Seq) &&
		run.Phase == evidence.PhaseGreen && evidence.Current(item, run.Spec) && run.Revision == task.Build.Revision
}

func liveTaskVersion(row sqlcgen.EpicTask, spec proof.ActivationSpec) bool {
	attempt := row.Attempt
	if attempt == 0 {
		// stageSlotRun and stageTaskCheck enforce slot ownership after
		// loading the current version and its mode of evidence collection.
		if !baselineAtBase(row, spec) {
			return false
		}
		attempt = 1
	}
	return row.Status == "open" && attempt == spec.Try && row.Generation == spec.Generation &&
		row.Rerun == spec.Attempt &&
		(row.Base == "" || row.Base == spec.ExecutionBase)
}

// FulfillmentSpec freezes the released sources in Plan order. Reuse the original
// evidence fence only for an already registered receiver of these exact inputs.
func (s *Store) FulfillmentSpec(
	ctx context.Context,
	delivery *v1.DeliveryRecord,
	spec proof.ActivationSpec,
) (proof.ActivationSpec, error) {
	inputs, err := s.FulfillmentInputs(ctx, delivery, spec.Actor)
	if err != nil {
		return spec, err
	}
	return inputs.Receiver(spec)
}

// FulfillmentInputs holds one released combination and its original evidence
// fences. It is only a preparation hint. PrepareStage and every proof write
// remeasure the combination under live authority.
type FulfillmentInputs struct {
	actor, digest, snapshot string
	generation              int64
	members                 []proof.DeliveryMember
	fences                  map[fulfillmentClaim]string
}

type fulfillmentClaim struct{ change, requirement string }

// FulfillmentInputs measures the released vector once for all its receivers.
func (s *Store) FulfillmentInputs(
	ctx context.Context, delivery *v1.DeliveryRecord, actor string,
) (inputs FulfillmentInputs, err error) {
	var spec proof.ActivationSpec
	if measureErr := measureDeliveryInputs(ctx, sqlcgen.New(s.read), delivery, &spec); measureErr != nil {
		return inputs, measureErr
	}
	inputs = FulfillmentInputs{
		actor: actor, digest: spec.InputDigest, snapshot: delivery.Snapshot,
		generation: delivery.Plan.Revision, members: spec.Delivery, fences: make(map[fulfillmentClaim]string),
	}
	changes := make([]string, len(spec.Delivery))
	for i, member := range spec.Delivery {
		changes[i] = member.Change
	}
	rows, err := s.read.QueryContext(ctx, `SELECT change_id,
 COALESCE(convert_from(identity_json,'UTF8')::json->>'requirement',''), convert_from(identity_json,'UTF8')::json->>'snapshot'
 FROM proof_activations WHERE change_id = ANY($1::text[]) AND retired_reason IS NULL
 AND convert_from(identity_json,'UTF8')::json->>'node'='delivery'
 AND convert_from(identity_json,'UTF8')::json->>'actor'=$2
 AND convert_from(identity_json,'UTF8')::json->>'inputDigest'=$3`, changes, actor, spec.InputDigest)
	if err != nil {
		return inputs, fmt.Errorf("read delivery activations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var claim fulfillmentClaim
		var snapshot string
		if err = rows.Scan(&claim.change, &claim.requirement, &snapshot); err != nil {
			return inputs, fmt.Errorf("read delivery activation: %w", err)
		}
		if _, found := inputs.fences[claim]; found {
			return inputs, proof.ErrIntegrity
		}
		inputs.fences[claim] = snapshot
	}
	if err = rows.Err(); err != nil {
		return inputs, fmt.Errorf("delivery activations: %w", err)
	}
	return inputs, nil
}

// Registered reports a live fence at the time of the delivery read.
// Only a fresh inspection can establish which evidence still applies.
func (in FulfillmentInputs) Registered(change, requirement string) bool {
	_, ok := in.fences[fulfillmentClaim{change, requirement}]
	return ok
}

// Receiver keeps the exact original snapshot for a previously registered claim.
func (in FulfillmentInputs) Receiver(spec proof.ActivationSpec) (proof.ActivationSpec, error) {
	if spec.Actor != in.actor {
		return spec, proof.ErrForbidden
	}
	for _, member := range in.members {
		if member.Change != spec.Change {
			continue
		}
		spec.Node, spec.Generation, spec.Snapshot = deliveryKey, in.generation, in.snapshot
		spec.Delivery, spec.InputDigest = slices.Clone(in.members), in.digest
		spec.Candidate, spec.ResolutionDigest = member.Candidate, member.Resolution
		if snapshot, ok := in.fences[fulfillmentClaim{spec.Change, spec.Requirement}]; ok {
			spec.Snapshot = snapshot
		}
		return spec, nil
	}
	return spec, proof.ErrStale
}

func measureDeliveryInputs(
	ctx context.Context,
	queries *sqlcgen.Queries,
	delivery *v1.DeliveryRecord,
	spec *proof.ActivationSpec,
) error {
	combination, _, ok := strings.Cut(delivery.Snapshot, ".")
	if !ok || delivery.State != PhaseVerifying {
		return proof.ErrStale
	}
	spec.Delivery = nil
	for _, change := range delivery.Plan.Changes {
		if !ShippedPhase(change.Phase) || change.ReleasedRevision == "" {
			return proof.ErrStale
		}
		member, err := measureDeliveryMember(ctx, queries, change, delivery.Contract)
		if err != nil {
			return err
		}
		spec.Delivery = append(spec.Delivery, member)
		if change.Id == spec.Change {
			spec.Candidate = change.ReleasedRevision
			spec.ResolutionDigest = member.Resolution
		}
	}
	raw, err := json.Marshal(spec.Delivery)
	if err != nil {
		return fmt.Errorf("encode delivery inputs: %w", err)
	}
	spec.InputDigest = proofHash(append([]byte(combination), raw...))
	return nil
}

func measureDeliveryMember(
	ctx context.Context,
	queries *sqlcgen.Queries,
	change *v1.DeliveryChange,
	contract string,
) (proof.DeliveryMember, error) {
	member := proof.DeliveryMember{
		Change:     change.Id,
		Repository: change.Repository,
		TargetRef:  change.Target,
		Base:       change.Base,
		Candidate:  change.ReleasedRevision,
		Authorized: proof.AgreementRevision{
			Contract: contract,
			Version:  change.AuthorizedVersion,
			Plan:     change.AuthorizedPlan,
		},
	}
	epic, err := queries.GetEpic(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	if epic.SupersededBy != "" || epic.Repository != change.Repository || epic.Host != change.Host {
		return member, proof.ErrStale
	}
	runs, err := queries.ListEpicReleaseRuns(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	resolved, err := json.Marshal([]any{member, epic.Host, epic.StoredBase, epic.ReleaseTag, runs})
	if err != nil {
		return member, fmt.Errorf("release inputs: %w", err)
	}
	member.Resolution = proofHash(resolved)
	tasks, err := queries.ListEpicTasks(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	claims, err := queries.ListEpicRequirements(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	owns, err := queries.ListEpicTaskRequirements(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	contributes, err := queries.ListEpicTaskContributes(ctx, change.Id)
	if err != nil {
		return member, proofLookupError(err)
	}
	pin, err := queries.GetProofPin(ctx, change.Id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return member, proofLookupError(err)
	}
	raw, err := json.Marshal([]any{member, pin, change.Specification, tasks, claims, owns, contributes})
	if err != nil {
		return member, fmt.Errorf("delivery inputs: %w", err)
	}
	member.Inputs = proofHash(raw)
	return member, nil
}

func (g *proofGraph) fulfillmentOwner(ctx context.Context) error {
	spec := g.owner.spec
	actor, err := readDesignConversation(ctx, g.q, g.delivery.Design)
	if err != nil {
		return err
	}
	if actor != spec.Actor || !deliveryOwner(spec) || spec.Requirement != "" && g.claim(spec.Requirement) == "" {
		return proof.ErrForbidden
	}
	if spec.Requirement == "" && slices.ContainsFunc(g.delivery.Requirements, func(r *v1.DeliveryRequirement) bool {
		return r.Owner == spec.Change || slices.Contains(r.Contributors, spec.Change)
	}) {
		return proof.ErrForbidden
	}
	current := spec
	if inputErr := measureDeliveryInputs(ctx, g.q, g.delivery, &current); inputErr != nil {
		return inputErr
	}
	if !slices.Equal(spec.Delivery, current.Delivery) || spec.InputDigest != current.InputDigest ||
		spec.ResolutionDigest != current.ResolutionDigest || spec.Candidate != current.Candidate {
		return proof.ErrStale
	}
	return nil
}

// ComparisonAttempts supplies the existing node retry identities to search
// before commissioning a blind answer. Only the registered node's own
// attempt comes last and may start work. The other nodes are read-only
// history. A round, release recheck or restart does not increment attempt.
func (s *Store) ComparisonAttempts(ctx context.Context, spec proof.ActivationSpec) (attempts []string, err error) {
	rows, err := s.read.QueryContext(ctx, `SELECT path, attempt FROM epic_node_runs
 WHERE epic=$1 AND kind IN ('integrate','take_main','release') AND attempt>0 ORDER BY source_ordinal`, spec.Change)
	if err != nil {
		return nil, fmt.Errorf("list comparison retries: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	registered := spec.Attempt == 0
	const first = "original"
	current := first
	if spec.Attempt > 0 {
		current = fmt.Sprintf("%s/%d", spec.Node, spec.Attempt)
		attempts = append(attempts, first)
	}
	for rows.Next() {
		var path string
		var n int64
		if err = rows.Scan(&path, &n); err != nil {
			return nil, fmt.Errorf("read comparison retry: %w", err)
		}
		if path == spec.Node {
			if n != spec.Attempt {
				return nil, proof.ErrStale
			}
			registered = true
			n--
		}
		for i := range n {
			attempts = append(attempts, fmt.Sprintf("%s/%d", path, i+1))
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list comparison retries: %w", err)
	}
	if !registered {
		return nil, proof.ErrStale
	}
	return append(attempts, current), nil
}
