package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// LinkedBaseline finds a completed capture that another Requirement of the
// same Task took for this exact baseline. It returns false if there is none.
// The caller still needs its own applicability decision and review.
func (s *Store) LinkedBaseline(ctx context.Context, auth proof.RunAuthority) (proof.LinkedCapture, bool, error) {
	var capture proof.LinkedCapture
	var found bool
	owner, err := decodeOwner(auth.Access.Stage)
	if err != nil {
		return capture, false, err
	}
	err = s.withApplication(
		ctx,
		auth.Access,
		proof.Append{Scope: owner.scope(), Actor: auth.Access.Principal.ID},
		func(ctx context.Context, g *proofGraph) error {
			keys, readErr := g.linkedBaselines(ctx)
			for i := 0; readErr == nil && !found && i < len(keys); i++ {
				capture, found, readErr = g.linkedCapture(ctx, keys[i])
			}
			return readErr
		},
	)
	return capture, found, err
}

// linkedBaselines lists the live baselines of the Task's other Requirements.
func (g *proofGraph) linkedBaselines(ctx context.Context) (keys []proof.StageKey, err error) {
	spec := g.owner.spec
	rows, err := g.tx.QueryContext(ctx, `SELECT identity_json FROM proof_activations
 WHERE change_id=$1 AND candidate=$2 AND retired_reason IS NULL
 AND (convert_from(identity_json,'UTF8')::json #>> '{taskStage}')=$3 ORDER BY activation_key`,
		spec.Change, spec.Candidate, baselineStage)
	if err != nil {
		return nil, fmt.Errorf("linked baselines: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("read linked baseline: %w", err)
		}
		var other proof.ActivationSpec
		if json.Unmarshal(raw, &other) != nil {
			return nil, proof.ErrIntegrity
		}
		activation, freezeErr := proof.FreezeActivation(other)
		if freezeErr != nil {
			return nil, fmt.Errorf("linked activation: %w", freezeErr)
		}
		key := proof.StageKey{Activation: activation, Stage: g.owner.key.Stage, Gate: g.owner.key.Gate}
		if g.owner.key.SharesBaseline(key) {
			keys = append(keys, key)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list linked baselines: %w", err)
	}
	return keys, nil
}

func (g *proofGraph) wroteBaseline(key proof.StageKey, id string) bool {
	return strings.HasPrefix(g.owner.writes[id], stageWritePrefix+key.Key()+"/")
}

func (g *proofGraph) linkedCapture(ctx context.Context, key proof.StageKey) (proof.LinkedCapture, bool, error) {
	var none proof.LinkedCapture
	var records []*proof.Record
	for id, record := range g.nodes {
		if record.GetObservation() != nil && g.wroteBaseline(key, id) {
			records = append(records, record)
		}
	}
	// A restart has to find the same capture that an interrupted review cites.
	slices.SortFunc(records, func(a, b *proof.Record) int {
		return cmp.Or(cmp.Compare(b.RecordedUnixMicros, a.RecordedUnixMicros), strings.Compare(a.Id, b.Id))
	})
	for _, record := range records {
		obs := record.GetObservation()
		attempt := g.nodes[obs.AttemptId]
		if len(attempt.GetAttempt().GetConsumers()) != 1 {
			continue
		}
		_, err := g.linkedSource(ctx, key, attempt.GetAttempt().Consumers[0], record.Id)
		if errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrForbidden) {
			continue
		}
		if err != nil {
			return none, false, err
		}
		manifest, err := g.fullManifest(ctx, obs.ManifestId)
		if err != nil {
			return none, false, err
		}
		return proof.LinkedCapture{
			RecordedObservation: proof.RecordedObservation{Observation: record, Attempt: attempt},
			Manifest:            manifest.GetManifest(),
		}, true, nil
	}
	return none, false, nil
}

// linkedSource resolves the stage that took the capture under its own live
// authority. Its registration, completed run and receiver are checked again
// at every use, so withdrawing the capture withdraws it from each borrower.
// The producer's verdict is never consulted.
func (g *proofGraph) linkedSource(
	ctx context.Context,
	key proof.StageKey,
	consumer *proofConsumer,
	id string,
) (*proofGraph, error) {
	if g.owner == nil || !g.owner.key.SharesBaseline(key) || !shareableBinding(g.owner.binding) ||
		g.owner.binding.Scope.Always {
		return nil, proof.ErrForbidden
	}
	owner, err := decodeOwner(key)
	if err != nil {
		return nil, err
	}
	owner.writes = g.owner.writes
	source := *g
	source.owner = owner
	source.access.Stage = key
	if !source.local(id, "observation") {
		return nil, proof.ErrStale
	}
	if stageErr := source.checkStage(ctx, false); stageErr != nil {
		return nil, stageErr
	}
	if runErr := g.checkPriorRun(ctx, key, id); runErr != nil {
		return nil, runErr
	}
	if creditErr := source.runCredit(ctx, id, consumer); creditErr != nil {
		return nil, creditErr
	}
	return &source, nil
}

// citedBaseline finds the producer of a capture that this baseline cites for a
// different Requirement of the same Task, version, try and slot.
func (g *proofGraph) citedBaseline(
	ctx context.Context,
	app *v1.ProofRecord_Applicability,
	receiver *proofConsumer,
) (*proofGraph, error) {
	same := proto.CloneOf(app.Source)
	same.ConsumerId, same.Requirement = receiver.GetConsumerId(), receiver.GetRequirement()
	if !proto.Equal(same, receiver) {
		return nil, proof.ErrForbidden
	}
	keys, err := g.linkedBaselines(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if g.wroteBaseline(key, app.ObservationId) {
			return g.linkedSource(ctx, key, app.Source, app.ObservationId)
		}
	}
	// The producer is no longer live, or never measured this baseline.
	return nil, proof.ErrStale
}

func (g *proofGraph) borrowsBaseline(source *proofGraph) bool {
	return g.owner != nil && source.owner != nil && g.owner.key.SharesBaseline(source.owner.key)
}

// acceptsSource requires a borrowed baseline to have the same sealed inputs on
// both sides and an obligation that does not ask for a sample of its own.
func (g *proofGraph) acceptsSource(source *proofGraph, chain proof.ApplicationEvidence) bool {
	if !g.borrowsBaseline(source) {
		return g.compatibleSource(source, chain)
	}
	ob := chain.Receiver.Obligation.GetObligation()
	return !ob.Fresh && !ob.Always && !ob.AfterRelease &&
		ob.Recipe == chain.Source.Obligation.GetObligation().Recipe &&
		len(proof.InputGaps(chain.Receiver.Manifest.GetManifest())) == 0 &&
		proto.Equal(chain.Source.Manifest.GetManifest(), chain.Receiver.Manifest.GetManifest())
}
