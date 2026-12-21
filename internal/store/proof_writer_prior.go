package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The receiver has already passed checkStage. A previous round cannot
// launch or write now. Its registration must bind the exact same live task
// snapshot and writer, with only the candidate-specific request replaced.
func (g *proofGraph) writerStages(ctx context.Context, candidate string) (sources []*proofGraph, err error) {
	want := g.owner.spec
	if want.WriterStep == "" || !want.Provisional || want.TaskStage != "" || want.Requirement != "" ||
		len(want.Delivery)+len(want.Overlay) > 0 || want.Claim != nil || g.owner.snapshot == "" ||
		!shareableBinding(g.owner.binding) || g.owner.binding.Scope.Always {
		return nil, nil
	}
	rows, err := g.tx.QueryContext(ctx, `SELECT activation_key,candidate,identity_json FROM proof_activations
 WHERE change_id=$1 AND provisional=1 AND retired_reason IS NULL AND ($2='' OR candidate=$2)
 AND convert_from(identity_json,'UTF8')::json->>'writerStep'=$3
 ORDER BY (convert_from(identity_json,'UTF8')::json->>'round')::bigint DESC,activation_key`, want.Change, candidate, want.WriterStep)
	if err != nil {
		return nil, fmt.Errorf("writer registrations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id, head string
		var raw []byte
		if err = rows.Scan(&id, &head, &raw); err != nil {
			return nil, fmt.Errorf("writer registration: %w", err)
		}
		var spec proof.ActivationSpec
		if json.Unmarshal(raw, &spec) != nil || spec.Candidate != head || !earlierWriter(spec, want) {
			continue
		}
		activation, freezeErr := proof.FreezeActivation(spec)
		ledger := stageLedger{snapshot: g.owner.snapshot}
		if freezeErr != nil || id != activation.Key() || string(raw) != string(ledger.identity(activation)) {
			continue
		}
		source, owner := *g, *g.owner
		owner.spec, owner.key.Activation = spec, activation
		source.owner, source.access.Stage, source.in.Scope = &owner, owner.key, owner.scope()
		sources = append(sources, &source)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read writer registrations: %w", err)
	}
	return sources, nil
}

func earlierWriter(spec, want proof.ActivationSpec) bool {
	if spec.Round >= want.Round || spec.InputDigest == "" || spec.ResolutionDigest == "" {
		return false
	}
	want.Round, want.Candidate = spec.Round, spec.Candidate
	want.InputDigest, want.ResolutionDigest = spec.InputDigest, spec.ResolutionDigest
	return reflect.DeepEqual(spec, want)
}

func writerInputs(side proof.ApplicationSide) proof.ResolvedInputs {
	return proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: side.Obligation.GetObligation().Consumer},
		Actual:       side.Manifest.GetManifest(),
	}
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
	sources, err := g.writerStages(ctx, "")
	if err != nil {
		return err
	}
	for _, source := range sources {
		if len(out) == len(inputs) {
			break
		}
		if checkErr := source.authorize(ctx, source.access, source.in.Scope, nil); checkErr != nil {
			if unavailablePeer(checkErr) {
				continue
			}
			return checkErr
		}
		key := source.owner.key
		rows, readErr := g.q.CurrentStageProgress(ctx, []string{key.Key()})
		if readErr != nil {
			return proofLookupError(readErr)
		}
		for _, row := range rows {
			in, ok := inputs[row.Obligation]
			progress := progressOf(key.Activation, row)
			if !ok || len(out[row.Obligation]) > 0 || progress.Key != key ||
				row.ActivationKey != key.Activation.Key() ||
				progress.Disposition != proof.Settled {
				continue
			}
			app := g.nodes[progress.ApplicationID].GetResult().GetApplicability()
			if len(app.GetObservationIds()) != 1 || !source.writerReceiver(app.Receiver, in.Receiver) {
				continue
			}
			id := app.ObservationIds[0]
			if !source.local(id, "observation") {
				continue
			}
			obs := g.nodes[id]
			m, manifestErr := source.fullManifest(ctx, obs.GetObservation().ManifestId)
			if manifestErr != nil {
				return manifestErr
			}
			before := proof.ResolvedInputs{
				InputRequest: proof.InputRequest{Receiver: app.Receiver},
				Actual:       m.GetManifest(),
			}
			if !proof.ComparableWriterChecks(g.owner.spec.ExecutionBase, before, in) {
				continue
			}
			if checkErr := source.verifyPrior(ctx, &progress, app.Receiver, id); checkErr != nil {
				if unavailablePeer(checkErr) {
					continue
				}
				return checkErr
			}
			if successfulPrior(progress.Verdicts) {
				out[row.Obligation] = []proof.RecordedObservation{
					{Observation: obs, Attempt: g.nodes[obs.GetObservation().AttemptId]},
				}
			}
		}
	}
	return nil
}

func (source *proofGraph) writerReceiver(c, receiver *proofConsumer) bool {
	if c == nil || receiver == nil || !proto.Equal(c.Scope, source.in.Scope) || c.Requirement != "" {
		return false
	}
	want := proto.CloneOf(receiver)
	want.Scope = source.in.Scope
	ob, _, err := source.obligation(c)
	return err == nil && !ob.Scope.Always && !ob.Scope.Fresh && !ob.Scope.AfterRelease && source.priorReceiver(c, want)
}

// Resolve the physical owner again at application, append and inspection.
// A later review that cites the same observation is never its producer.
func (g *proofGraph) writerSource(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	sources, err := g.writerStages(ctx, app.Source.GetScope().GetCandidate())
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		if !source.local(app.ObservationId, "observation") || !source.writerReceiver(app.Source, receiver) {
			continue
		}
		if err = source.authorize(ctx, source.access, source.in.Scope, nil); err != nil {
			return nil, err
		}
		if err = source.checkPrior(ctx, app.Source, app.ObservationId); err != nil {
			return nil, err
		}
		return source, nil
	}
	return nil, proof.ErrForbidden
}
