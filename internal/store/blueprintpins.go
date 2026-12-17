package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PutPins replaces the drawing's pins in one write. A pin may move on the sheet,
// but its number still identifies the same original requirement and Change.
// A duplicate number or an invalid association leaves the drawing untouched.
func (s *Store) PutPins(ctx context.Context, design string, pins []*v1.BlueprintPin) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		prior, err := takeBlueprintPins(ctx, queries, design)
		if err != nil {
			return err
		}
		var agreement *pinAgreement
		for _, pin := range pins {
			number := int64(pin.GetNumber())
			original, exists := prior[number]
			if !exists && agreement == nil {
				agreement, err = newPinAgreement(ctx, db, design)
				if err != nil {
					return err
				}
			}
			params := sqlcgen.InsertBlueprintPinParams{
				Design:          design,
				Number:          number,
				Sheet:           pin.GetSheet(),
				Region:          pin.GetRegion(),
				Words:           pin.GetWords(),
				Requirement:     pin.GetRequirement(),
				MovedAtRevision: int64(pin.GetMovedAtRevision()),
			}
			if err = linkBlueprintPin(&params, pin, original, exists, agreement); err != nil {
				return fmt.Errorf("link pin %d of design %s: %w", number, design, err)
			}
			if err = queries.InsertBlueprintPin(ctx, params); err != nil {
				return fmt.Errorf("insert pin %d of design %s: %w", number, design, err)
			}
		}
		return nil
	})
}

// takeBlueprintPins retains the prior associations by number while the write replaces the drawing.
func takeBlueprintPins(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design string,
) (map[int64]sqlcgen.ListBlueprintPinsRow, error) {
	rows, err := queries.ListBlueprintPins(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("read prior pins of design %s: %w", design, err)
	}
	prior := make(map[int64]sqlcgen.ListBlueprintPinsRow, len(rows))
	for _, row := range rows {
		prior[row.Number] = row
	}
	if deleteErr := queries.DeleteBlueprintPins(ctx, design); deleteErr != nil {
		return nil, fmt.Errorf("delete pins of design %s: %w", design, deleteErr)
	}
	return prior, nil
}

// pinAgreement indexes the canonical ids once per drawing. It needs neither the
// history of decisions nor the evidence for each individual Change.
type pinAgreement struct {
	contract      string
	version, plan int64
	requirements  map[string]*v1.DeliveryRequirement
}

func newPinAgreement(ctx context.Context, db sqlcgen.DBTX, design string) (*pinAgreement, error) {
	contract, err := deliveryDesignContract(ctx, db, design)
	if errors.Is(err, ErrNoContract) {
		// A drawing may predate a proposal. It has no contract provenance yet.
		return &pinAgreement{}, nil
	}
	if err != nil {
		return nil, err
	}
	record, err := blueprintPlan(ctx, db, contract)
	if err != nil {
		return nil, err
	}
	if bodyErr := readDeliveryBody(ctx, sqlcgen.New(db), record); bodyErr != nil {
		return nil, bodyErr
	}
	agreement := &pinAgreement{
		contract: contract, version: record.GetVersion(), plan: record.GetPlan().GetRevision(),
		requirements: make(map[string]*v1.DeliveryRequirement, len(record.GetRequirements())),
	}
	for _, requirement := range record.GetRequirements() {
		agreement.requirements[requirement.GetId()] = requirement
	}
	return agreement, nil
}

func linkBlueprintPin(
	params *sqlcgen.InsertBlueprintPinParams, pin *v1.BlueprintPin,
	prior sqlcgen.ListBlueprintPinsRow, exists bool, agreement *pinAgreement,
) error {
	if exists {
		if prior.Requirement != pin.GetRequirement() {
			return fmt.Errorf("pin already identifies requirement %s", prior.Requirement)
		}
		params.Contract, params.ContractVersion = prior.Contract, prior.ContractVersion
		params.PlanRevision, params.Epic = prior.PlanRevision, prior.Epic
	} else {
		params.Contract, params.ContractVersion = agreement.contract, agreement.version
		params.PlanRevision, params.Epic = agreement.plan, pin.GetEpic()
		if err := agreement.assign(params); err != nil {
			return err
		}
	}
	if pin.GetContract() != "" && pin.GetContract() != params.Contract ||
		pin.GetContractVersion() != 0 && pin.GetContractVersion() != params.ContractVersion ||
		pin.GetPlanRevision() != 0 && pin.GetPlanRevision() != params.PlanRevision ||
		pin.GetEpic() != "" && pin.GetEpic() != params.Epic {
		return fmt.Errorf("expected contract %s version %d, plan %d, original Change %s",
			params.Contract, params.ContractVersion, params.PlanRevision, params.Epic)
	}
	return nil
}

func (a *pinAgreement) assign(params *sqlcgen.InsertBlueprintPinParams) error {
	if a.contract == "" {
		return nil
	}
	requirement, found := a.requirements[params.Requirement]
	if !found {
		return fmt.Errorf("contract %s version %d has no requirement %s", a.contract, a.version, params.Requirement)
	}
	if params.Epic == "" {
		params.Epic = requirement.GetOwner()
	} else if params.Epic != requirement.GetOwner() && !slices.Contains(requirement.GetContributors(), params.Epic) {
		return fmt.Errorf("change %s does not cover %s in Plan %d", params.Epic, params.Requirement, a.plan)
	}
	return nil
}

// bindBlueprintPins attaches drawings made before an agreement existed to its
// first Plan's requirements. Do not rewrite the original Change or credit that
// Plan with having drawn the pin. A historical association must match too.
func bindBlueprintPins(ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, plan *v1.DeliveryPlan) error {
	_, err := db.ExecContext(ctx, `UPDATE blueprint_pins SET contract = $1, contract_version = $2
		WHERE design = $3 AND contract = '' AND EXISTS (
			SELECT 1 FROM delivery_plans AS p, json_array_elements(p.body::json->'changes') AS c(value)
			WHERE p.contract = $4 AND p.revision = $5
			AND (blueprint_pins.epic = '' OR blueprint_pins.epic = (c.value::json #>> '{id}'))
			AND (blueprint_pins.requirement IN (SELECT value FROM json_array_elements_text(c.value->'owns') AS items(value))
				OR blueprint_pins.requirement IN (SELECT value FROM json_array_elements_text(c.value->'contributes') AS items(value)))
		)`, current.GetContract(), plan.GetVersion(), current.GetDesign(), current.GetContract(), plan.GetRevision())
	if err != nil {
		return fmt.Errorf("bind existing pins of design %s: %w", current.GetDesign(), err)
	}
	return nil
}

// Pins returns a design's pins in number order, with their original association
// and the responsible Change in the current Plan read from the same snapshot.
func (s *Store) Pins(ctx context.Context, design string) ([]*v1.BlueprintPin, error) {
	var pins []*v1.BlueprintPin
	err := readEngineDBTx(ctx, s.read.DB, func(db sqlcgen.DBTX) error {
		var readErr error
		pins, readErr = readBlueprintPins(ctx, db, design)
		return readErr
	})
	return pins, err
}

func readBlueprintPins(ctx context.Context, db sqlcgen.DBTX, design string) ([]*v1.BlueprintPin, error) {
	rows, err := sqlcgen.New(db).ListBlueprintPins(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list pins of design %s: %w", design, err)
	}
	owners := make(map[string]map[string]string)
	pins := make([]*v1.BlueprintPin, 0, len(rows))
	for _, row := range rows {
		number, numberInRange := int32Of(row.Number)
		moved, movedInRange := int32Of(row.MovedAtRevision)
		if !numberInRange || !movedInRange {
			return nil, fmt.Errorf("pin %d of design %s holds a number outside the range of int32", row.Number, design)
		}
		if row.Contract != "" && owners[row.Contract] == nil {
			owners[row.Contract], err = blueprintOwners(ctx, db, row.Contract)
			if err != nil {
				return nil, err
			}
		}
		pins = append(pins, &v1.BlueprintPin{
			Number: number, Sheet: row.Sheet, Region: row.Region, Words: row.Words,
			Requirement: row.Requirement, Epic: row.Epic, MovedAtRevision: moved,
			Contract: row.Contract, ContractVersion: row.ContractVersion, PlanRevision: row.PlanRevision,
			CurrentChange: owners[row.Contract][row.Requirement],
		})
	}
	return pins, nil
}

func blueprintPlan(ctx context.Context, db sqlcgen.DBTX, contract string) (*v1.DeliveryRecord, error) {
	listing, err := readContractListing(ctx, sqlcgen.New(db), contract)
	if err != nil {
		return nil, err
	}
	record := &v1.DeliveryRecord{Contract: contract, Version: listing.Version}
	request := &v1.DeliveryGetRequest{Contract: contract}
	if planErr := readDeliveryPlan(ctx, db, request, record); planErr != nil {
		return nil, planErr
	}
	return record, nil
}

func blueprintOwners(ctx context.Context, db sqlcgen.DBTX, contract string) (map[string]string, error) {
	record, err := blueprintPlan(ctx, db, contract)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]string)
	for _, change := range record.GetPlan().GetChanges() {
		for _, id := range change.GetOwns() {
			owners[id] = change.GetId()
		}
	}
	return owners, nil
}
