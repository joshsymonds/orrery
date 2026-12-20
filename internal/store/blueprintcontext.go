package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// BlueprintContext links the effective agreement to the version accepted at Begin.
// Requirements lists the Change's assignments. A combined review covers the whole agreement.
// The zero value has no Blueprint work to brief.
type BlueprintContext struct {
	Contract                string
	Version, Plan, Original int64
	Requirements            []string
	Blueprints              []*enginev1.DesignBlueprint
}

// ChangeBlueprints reads the current Plan membership, even when the local specification
// was prepared against an earlier agreement. Standalone and removed Changes have none.
func (s *Store) ChangeBlueprints(ctx context.Context, change string) (BlueprintContext, error) {
	return s.blueprintContext(ctx, change, "", "")
}

// FulfillmentBlueprints only annotates the outstanding combined judgment. Other
// design events and superseded generations must not acquire a new agreement.
func (s *Store) FulfillmentBlueprints(ctx context.Context, contract, event string) (BlueprintContext, error) {
	return s.blueprintContext(ctx, "", contract, event)
}

// Read both pins in one statement. Leave proof history, local specifications and
// the rest of the agreement out of the result, including on the ordinary path.
func (s *Store) blueprintContext(ctx context.Context, change, contract, event string) (BlueprintContext, error) {
	var result BlueprintContext
	var drawings, assignment string
	err := s.read.QueryRowContext(ctx, `WITH target AS (
 SELECT contract, revision FROM delivery_changes WHERE change_id=$1
 UNION ALL
 SELECT contract, NULL FROM delivery_attention WHERE contract=$2 AND state=$3
   AND 'delivery:' || contract || ':' || generation = $4
)
SELECT p.contract, p.version, p.revision, first.version, json_build_object('blueprints', drawings.items),
 CASE WHEN $1<>'' THEN (
   SELECT json_build_object('owns', unit->'owns', 'contributes', unit->'contributes')
   FROM json_array_elements(orrery_internal.project_json(p.body)->'changes') unit WHERE unit->>'id'=$1
 ) ELSE '{}' END
FROM target t
JOIN delivery_plans p ON p.contract=t.contract AND (t.revision IS NULL OR p.revision=t.revision)
JOIN delivery_decisions first ON first.contract=p.contract AND first.action=$5
JOIN contract_versions v ON v.contract=p.contract AND v.version=p.version
CROSS JOIN LATERAL (SELECT orrery_internal.project_json(v.body)->'blueprints' AS items) drawings
WHERE p.revision=(SELECT MAX(revision) FROM delivery_plans WHERE contract=t.contract)
 AND drawings.items IS NOT NULL`, change, contract, PhaseVerifying, event, deliveryBegin).
		Scan(&result.Contract, &result.Version, &result.Plan, &result.Original, &drawings, &assignment)
	if errors.Is(err, sql.ErrNoRows) {
		return BlueprintContext{}, nil
	}
	if err != nil {
		return BlueprintContext{}, fmt.Errorf("read Blueprint context: %w", err)
	}
	body, err := decodeEpicContract(drawings)
	if err != nil {
		return BlueprintContext{}, err
	}
	result.Blueprints = body.GetBlueprints()
	if len(result.Blueprints) == 0 {
		return BlueprintContext{}, nil
	}
	var member v1.DeliveryChange
	if err = protojson.Unmarshal([]byte(assignment), &member); err != nil {
		return BlueprintContext{}, fmt.Errorf("decode Blueprint assignments: %w", err)
	}
	result.Requirements = slices.Concat(member.GetOwns(), member.GetContributes())
	return result, nil
}
