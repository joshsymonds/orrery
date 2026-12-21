package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type writerGate struct {
	retired  bool
	blocked  bool
	source   *proofGraph
	order    int64
	progress map[string]proof.StageProgress
}

func (owner *stageOwner) canReuseWriterChecks() bool {
	spec := owner.spec
	return spec.WriterStep != "" && spec.Provisional && spec.TaskStage == "" && spec.Requirement == "" &&
		len(spec.Delivery)+len(spec.Overlay) == 0 && spec.Claim == nil && owner.snapshot != "" &&
		shareableBinding(owner.binding) && !owner.binding.Scope.Always
}

// Only checkStage grants live authority. A historical writer can supply a
// physical observation, never permission to run, write or reopen its task.
func (g *proofGraph) writerStages(ctx context.Context, offering bool) (gates []writerGate, err error) {
	want := g.owner.spec
	current := g.writerOrder[g.owner.key.Key()]
	if current == 0 || !g.owner.canReuseWriterChecks() {
		return nil, nil
	}
	rows, err := g.tx.QueryContext(
		ctx,
		`SELECT a.activation_key,a.candidate,a.identity_json,a.retired_reason IS NOT NULL,
 s.id,s.revision,s.gate_name,s.gate_source,s.host,s.read_only
 FROM proof_activations a JOIN steps s ON s.id=convert_from(a.identity_json,'UTF8')::json->>'writerStep'
 WHERE a.change_id=$1 AND a.provisional=1 AND s.epic=$1 AND s.task=$2 AND s.gate_name=$3`,
		want.Change,
		want.Task,
		g.owner.key.Gate,
	)
	if err != nil {
		return nil, fmt.Errorf("writer registrations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id, head string
		var raw []byte
		var retired bool
		var step sqlcgen.StepDetail
		if err = rows.Scan(
			&id,
			&head,
			&raw,
			&retired,
			&step.ID,
			&step.Revision,
			&step.GateName,
			&step.GateSource,
			&step.Host,
			&step.ReadOnly,
		); err != nil {
			return nil, fmt.Errorf("writer registration: %w", err)
		}
		source := g.registeredWriter(id, head, raw)
		if source == nil {
			return nil, g.badWriterRegistration(ctx, id, offering)
		}
		order := g.writerOrder[source.owner.key.Key()]
		if order >= current {
			continue
		}
		spec := source.owner.spec
		if order == 0 {
			// Registrations have no write sequence. An interrupted turn fences
			// older offers. A later registration in this same turn cannot
			// retroactively revoke a settled citation. A saved choice with
			// no settlement yet must still qualify on the next offer.
			turn := compareWriterTurn(spec, want)
			if turn > 0 || turn == 0 && !offering {
				continue
			}
		}
		blocked := order == 0 || !sameWriterGate(step, spec, want)
		gates = append(gates, writerGate{source: source, order: order, retired: retired, blocked: blocked})
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read writer registrations: %w", err)
	}
	slices.SortFunc(gates, compareWriterGates)
	return gates, nil
}

func (g *proofGraph) badWriterRegistration(ctx context.Context, id string, offering bool) error {
	if !offering {
		return proof.ErrIntegrity
	}
	g.writerGap = "Prior checks unavailable due to an unreadable writer registration."
	if g.writerLog != nil {
		g.writerLog.WarnContext(ctx, "unreadable writer registration prevents offering prior checks", "activation", id)
	}
	return nil
}

func compareWriterGates(a, b writerGate) int {
	if turn := compareWriterTurn(b.source.owner.spec, a.source.owner.spec); turn != 0 {
		return turn
	}
	// Within a turn an unmeasured registration has no proven predecessor.
	if a.order == 0 || b.order == 0 {
		return cmp.Compare(a.order, b.order)
	}
	return cmp.Compare(b.order, a.order)
}

// The activation binds the task generation, version, build attempt,
// writer rerun and loop round. Round numbers restart on a handoff.
func compareWriterTurn(a, b proof.ActivationSpec) int {
	return cmp.Or(cmp.Compare(a.Generation, b.Generation), cmp.Compare(a.TaskVersion, b.TaskVersion),
		cmp.Compare(a.Try, b.Try), cmp.Compare(a.Attempt, b.Attempt), cmp.Compare(a.Round, b.Round))
}

// ResolveTaskProof binds the execution base, candidate and declared gate
// together. Check both resolutions against the same retained gate digest.
func sameWriterGate(step sqlcgen.StepDetail, old, current proof.ActivationSpec) bool {
	if step.ReadOnly || step.Host != old.Host || step.Revision != old.ExecutionBase ||
		validateWriterSource(step, old) != nil {
		return false
	}
	raw := step.GateSource
	var gate struct {
		Digest string `json:"gateDigest"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(raw, "task-proof-v1:")), &gate) != nil || gate.Digest == "" {
		return false
	}
	for _, spec := range []proof.ActivationSpec{old, current} {
		if proofHash([]byte(spec.ExecutionBase+"\x00"+spec.Candidate+"\x00"+gate.Digest)) != spec.ResolutionDigest {
			return false
		}
	}
	return true
}

func (g *proofGraph) registeredWriter(id, head string, raw []byte) *proofGraph {
	var saved struct {
		proof.ActivationSpec
		// Unmarshal folds case. The ledger comparison below requires the original ownerSHA256 spelling.
		Owner string `json:"ownerSha256"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.Owner == "" || saved.Candidate != head || saved.Slot == nil {
		return nil
	}
	activation, err := proof.FreezeActivation(saved.ActivationSpec)
	ledger := stageLedger{snapshot: saved.Owner}
	if err != nil || id != activation.Key() || string(raw) != string(ledger.identity(activation)) {
		return nil
	}
	source, owner := *g, *g.owner
	owner.spec, owner.key.Activation, owner.snapshot = saved.ActivationSpec, activation, saved.Owner
	source.owner, source.access.Stage, source.in.Scope = &owner, owner.key, owner.scope()
	return &source
}

// Only ordinary checks can span a task edit. The original step and frozen
// registration independently bind the former task version, try and slot.
// Everything outside that lifecycle, including actor, base, policy and all
// three agreement revisions, must match the currently authorized gate.
func (g *proofGraph) sameWriterTask(source *proofGraph) bool {
	want, old := g.owner.spec, source.owner.spec
	if old.InputDigest == "" || old.ResolutionDigest == "" {
		return false
	}
	if old.WriterStep == want.WriterStep {
		if source.owner.snapshot != g.owner.snapshot || old.Round > want.Round {
			return false
		}
	} else {
		want.WriterStep, want.TaskVersion, want.Try = old.WriterStep, old.TaskVersion, old.Try
		want.Attempt, want.Generation = old.Attempt, old.Generation
	}
	want.Round, want.Candidate = old.Round, old.Candidate
	want.InputDigest, want.ResolutionDigest = old.InputDigest, old.ResolutionDigest
	return reflect.DeepEqual(old, want)
}

func writerInputs(side proof.ApplicationSide) proof.ResolvedInputs {
	return proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: side.Obligation.GetObligation().Consumer},
		Actual:       side.Manifest.GetManifest(),
	}
}

func (g *proofGraph) compatibleWriterChecks(chain proof.ApplicationEvidence) bool {
	return proof.ReusableCheck(chain.Source.Obligation.GetObligation()) &&
		proof.ReusableCheck(chain.Receiver.Obligation.GetObligation()) &&
		proof.ComparableWriterChecks(
			g.owner.spec.ExecutionBase,
			writerInputs(chain.Source),
			writerInputs(chain.Receiver),
		)
}

func (g *proofGraph) writerHistory(ctx context.Context, offering bool) ([]writerGate, error) {
	// All citations in one append or inspection share its transaction.
	// Keep their individual authority, ownership and output checks.
	if g.writerKey == g.owner.key && g.writerOffering == offering {
		return g.writerGates, nil
	}
	gates, err := g.writerStages(ctx, offering)
	if err != nil {
		return nil, err
	}
	var keys []string
	index := make(map[string]int)
	for i, gate := range gates {
		if gate.blocked || !g.sameWriterTask(gate.source) {
			break
		}
		key := gate.source.owner.key.Key()
		keys = append(keys, key)
		index[key] = i
		gates[i].progress = make(map[string]proof.StageProgress)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	// Load the receiver in the same snapshot. A settled receipt is
	// bounded by its own review, never by the first inventory write.
	current := g.owner.key.Key()
	rows, err := g.q.CurrentStageProgress(ctx, append(keys, current))
	if err != nil {
		return nil, proofLookupError(err)
	}
	g.writerSettled = make(map[string]int64)
	for _, row := range rows {
		if row.StageKey == current {
			p := progressOf(g.owner.key.Activation, row)
			if p.Disposition == proof.Settled {
				g.writerSettled[row.Obligation] = g.writerReviews[p.VerdictID]
			}
			continue
		}
		gate := gates[index[row.StageKey]]
		key := gate.source.owner.key
		progress := progressOf(key.Activation, row)
		if progress.Key != key || row.ActivationKey != key.Activation.Key() {
			return nil, proof.ErrIntegrity
		}
		gate.progress[row.Obligation] = progress
	}
	g.writerOffering = offering
	g.writerKey, g.writerGates = g.owner.key, gates[:len(keys)]
	return g.writerGates, nil
}

func (g *proofGraph) offerWriterChecks(
	ctx context.Context,
	logger *slog.Logger,
	auth proof.RunAuthority,
	inputs map[string]proof.ResolvedInputs,
	offers *proof.PriorOffers,
) error {
	g.writerLog = logger
	err := g.writerPriors(ctx, auth, inputs, offers.ByObligation)
	offers.Unavailable = g.writerGap
	return err
}

func (g *proofGraph) writerPriors(
	ctx context.Context,
	auth proof.RunAuthority,
	inputs map[string]proof.ResolvedInputs,
	out map[string][]proof.RecordedObservation,
) error {
	if auth.Isolation != g.in.Scope.Repository || auth.Independent || auth.Fresh || auth.FreshnessID != "" {
		return nil
	}
	gates, err := g.writerHistory(ctx, true)
	if err != nil || len(gates) == 0 {
		return err
	}
	for id, in := range inputs {
		if !proto.Equal(in.Receiver.GetScope(), g.in.Scope) || id != in.Receiver.GetObligation() ||
			!g.owner.accepts(in.Receiver) {
			continue
		}
		prior, priorErr := g.writerPrior(ctx, gates, in)
		if priorErr != nil {
			return priorErr
		}
		if prior.Observation != nil {
			out[id] = []proof.RecordedObservation{prior}
		}
	}
	return nil
}

func (g *proofGraph) writerPrior(
	ctx context.Context,
	gates []writerGate,
	in proof.ResolvedInputs,
) (proof.RecordedObservation, error) {
	var none proof.RecordedObservation
	source, p, withdrawn := g.writerProducer(gates, in.Receiver)
	if source == nil || withdrawn != "" {
		return none, nil
	}
	app := g.nodes[p.ApplicationID].GetResult().GetApplicability()
	obs := g.nodes[app.ObservationIds[0]]
	m, err := source.fullManifest(ctx, obs.GetObservation().ManifestId)
	if err != nil {
		return none, err
	}
	before := proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: app.Receiver},
		Actual:       m.GetManifest(),
	}
	if !proof.ComparableWriterChecks(g.owner.spec.ExecutionBase, before, in) {
		return none, nil
	}
	if checkErr := source.verifyPrior(ctx, &p, app.Receiver, obs.Id); checkErr != nil {
		if unavailablePeer(checkErr) {
			return none, nil
		}
		return none, checkErr
	}
	return proof.RecordedObservation{Observation: obs, Attempt: g.nodes[obs.GetObservation().AttemptId]}, nil
}

// Use the committed review of this obligation, never a sibling's
// review or wall clock. Missing progress still fences earlier work.
func (g *proofGraph) writerProgress(gate writerGate, id string) proof.StageProgress {
	p := gate.progress[id]
	if end := g.writerSettled[id]; end != 0 && g.writerReviews[p.VerdictID] >= end {
		return proof.StageProgress{}
	}
	return p
}

// Never search past a failure, missing review or unresolved gate. A reused
// judgment can only point back to the same physical observation. It never
// substitutes for validation of that observation's actual producer.
func (g *proofGraph) writerProducer(
	gates []writerGate,
	receiver *proofConsumer,
) (*proofGraph, proof.StageProgress, string) {
	order := func(gate writerGate) int64 {
		return max(gate.order, g.writerReviews[g.writerProgress(gate, receiver.Obligation).VerdictID])
	}
	slices.SortFunc(gates, func(a, b writerGate) int { return cmp.Compare(order(b), order(a)) })
	var id, withdrawn string
	for _, gate := range gates {
		source := gate.source
		p := g.writerProgress(gate, receiver.Obligation)
		app := source.nodes[p.ApplicationID].GetResult().GetApplicability()
		review := source.nodes[p.VerdictID]
		if p.Disposition != proof.Settled || len(app.GetObservationIds()) != 1 ||
			!proto.Equal(review.GetResult().GetReview().GetReceiver(), app.Receiver) ||
			!source.local(p.ApplicationID, "result") || !source.local(p.VerdictID, "result") ||
			!source.writerReceiver(app.Receiver, receiver) || !successfulPrior(review.GetResult().GetReview()) ||
			len(review.Uncertainties) > 0 || id != "" && id != app.ObservationIds[0] {
			break
		}
		id = app.ObservationIds[0]
		if gate.retired {
			withdrawn = source.owner.key.Activation.Key()
		}
		if source.local(id, "observation") {
			return source, p, withdrawn
		}
	}
	return nil, proof.StageProgress{}, ""
}

func (g *proofGraph) writerReceiver(c, receiver *proofConsumer) bool {
	if c == nil || receiver == nil || !proto.Equal(c.Scope, g.in.Scope) || c.Requirement != "" ||
		!g.owner.accepts(c) {
		return false
	}
	want := proto.CloneOf(receiver)
	want.Scope, want.TaskVersion, want.TaskTry = g.in.Scope, c.TaskVersion, c.TaskTry
	ob, _, err := g.obligation(c)
	return err == nil && !ob.Scope.Always && !ob.Scope.Fresh && !ob.Scope.AfterRelease && g.priorReceiver(c, want)
}

func (g *proofGraph) writerSource(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	gates, err := g.writerHistory(ctx, false)
	if err != nil {
		return nil, err
	}
	source, p, withdrawn := g.writerProducer(gates, receiver)
	if source == nil || !source.local(app.ObservationId, "observation") {
		return nil, proof.ErrForbidden
	}
	if checkErr := source.verifyPrior(ctx, &p, app.Source, app.ObservationId); checkErr != nil {
		return nil, checkErr
	}
	if withdrawn != "" {
		return nil, fmt.Errorf("%w for %s from writer %s", ErrStalePeerSource, receiver.Obligation, withdrawn)
	}
	return source, nil
}
