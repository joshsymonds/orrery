package store

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// attachedObligationsQuery reads the consumers still attached to one stage's reservations in one isolation. The
// isolation and stage seek through proof_runs_recovery, so only that stage's reservations are read.
const attachedObligationsQuery = `SELECT c.consumer_key FROM proof_runs r
 JOIN proof_run_consumers c ON c.work_id=r.work_id AND c.generation=r.generation
 WHERE r.isolation=? AND COALESCE(json_extract(r.reservation,'$.stage'),'')=? AND c.detached=0`

// AttachedStageObligations returns the receiver obligations still attached to a stage's reservations in one
// isolation, whatever their state or freshness. Each attached consumer is decoded and kept only when its scope is the
// activation's change, because a consumer of another change is not this stage's receiver.
func (s *Store) AttachedStageObligations(
	ctx context.Context,
	key proof.StageKey,
	isolation string,
) (obligations []string, err error) {
	if isolation == "" || key.Key() == "" {
		return nil, proof.ErrInvalid
	}
	owner, _, err := s.activationStagesOf(ctx, key.Activation)
	if err != nil {
		return nil, err
	}
	if _, ok := owner.stages[key.Key()]; !ok {
		return nil, proof.ErrInvalid
	}
	rows, err := s.read.QueryContext(ctx, attachedObligationsQuery, isolation, key.Key())
	if err != nil {
		return nil, fmt.Errorf("list attached obligations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("read attached obligation: %w", err)
		}
		consumer := new(proofConsumer)
		if err = proto.Unmarshal(data, consumer); err != nil {
			return nil, fmt.Errorf("decode attached consumer: %w", err)
		}
		if consumer.GetScope().GetChange() != owner.change {
			continue
		}
		obligations = append(obligations, consumer.GetObligation())
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read attached obligations: %w", err)
	}
	return obligations, nil
}
