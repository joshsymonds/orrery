package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Decisions, final shipments and renewed proof update this projection in
// their own write. An inbox read never has to load historical proof or Plans.
const deliveryStates = `SELECT a.design, t.state FROM delivery_agreements AS a
 JOIN delivery_attention AS t ON t.contract=a.contract`

func designWithDelivery(ctx context.Context, db sqlcgen.DBTX, id string) (DesignRecord, error) {
	record, err := readDesign(ctx, sqlcgen.New(db), id)
	if err != nil {
		return DesignRecord{}, err
	}
	var design string
	err = db.QueryRowContext(ctx, deliveryStates+` WHERE a.design=$1`, id).Scan(&design, &record.DeliveryState)
	if errors.Is(err, sql.ErrNoRows) {
		return record, nil
	}
	if err != nil {
		return DesignRecord{}, fmt.Errorf("read delivery state of %s: %w", id, err)
	}
	record.State = DesignState(record)
	return record, nil
}

func designsWithDelivery(ctx context.Context, db sqlcgen.DBTX) (records []DesignRecord, err error) {
	records, err = readDesigns(ctx, sqlcgen.New(db))
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, deliveryStates)
	if err != nil {
		return nil, fmt.Errorf("list delivery states: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	byDesign := make(map[string]string)
	for rows.Next() {
		var design, state string
		if err = rows.Scan(&design, &state); err != nil {
			return nil, fmt.Errorf("read delivery state: %w", err)
		}
		byDesign[design] = state
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scan delivery states: %w", err)
	}
	for i := range records {
		if state := byDesign[records[i].ID]; state != "" {
			records[i].DeliveryState = state
			records[i].State = state
		}
	}
	return records, nil
}

// releasedPhrase is the phrase DesignState returns for a design whose every open contract has shipped.
const releasedPhrase = "released"

// DesignState returns the phrase that says what state the design record is in, as its contracts and their epics show
// it. A delivery agreement supplies its current proof state. Earlier records use their contracts: each contract's State and EpicPhase, and the After lists for the
// held rule. It returns the first of these phrases that applies, in this order:
//
//   - "no contracts yet": the design has no contracts.
//   - "set aside": every contract is set aside.
//   - "held: a predecessor stopped short": some held epic starts after a contract that has stopped short of shipping
//     (PredecessorStoppedShort).
//   - "drafting: A of N accepted": some contract is proposed.
//   - "released": every contract not set aside has an epic that is released, done or closed shipped.
//   - "building: R of N released": some epic is neither held nor in an ended phase.
//   - "waiting: H held": some epic is held.
//   - "accepted: E of N started": anything else.
//
// N is the contracts not set aside, A the accepted ones among them, R the epics released, done or closed shipped, H the
// held epics and E the contracts with an epic.
func DesignState(record DesignRecord) string {
	if record.DeliveryState != "" {
		return record.DeliveryState
	}
	if len(record.Contracts) == 0 {
		return "no contracts yet"
	}
	tally := tallyDesign(record.Contracts)
	switch {
	case tally.open == 0:
		return "set aside"
	case tally.stoppedShort:
		return "held: a predecessor stopped short"
	case tally.proposed:
		return fmt.Sprintf("drafting: %d of %d accepted", tally.accepted, tally.open)
	case tally.allShipped:
		return releasedPhrase
	case tally.building:
		return fmt.Sprintf("building: %d of %d released", tally.shipped, tally.open)
	case tally.held > 0:
		return fmt.Sprintf("waiting: %d held", tally.held)
	default:
		return fmt.Sprintf("accepted: %d of %d started", tally.started, tally.open)
	}
}

// designTally counts a design's contracts and epics for DesignState, and records the facts its phrases test. open is
// N, accepted is A, shipped is R, held is H and started is E. allShipped is true when every contract not set aside has
// an epic that ships.
type designTally struct {
	open, accepted, shipped, held, started int

	proposed, building, stoppedShort, allShipped bool
}

// tallyDesign counts the contracts of a design for DesignState.
func tallyDesign(contracts []DesignContract) designTally {
	byID := make(map[string]DesignContract, len(contracts))
	for _, contract := range contracts {
		byID[contract.ID] = contract
	}
	tally := designTally{allShipped: true}
	for _, contract := range contracts {
		tally.addContract(contract)
		tally.addEpic(contract, byID)
	}
	return tally
}

// addContract counts a contract toward N, A and the proposed and allShipped facts, when it is not set aside.
func (t *designTally) addContract(contract DesignContract) {
	if contract.State == ContractSetAside {
		return
	}
	t.open++
	if contract.State == ContractAccepted {
		t.accepted++
	}
	if contract.State == ContractProposed {
		t.proposed = true
	}
	if !ShippedPhase(contract.EpicPhase) {
		t.allShipped = false
	}
}

// addEpic counts the epic of a contract, when it has one, toward R, H, E and the building and stoppedShort facts. byID
// holds the contracts of the design by id.
func (t *designTally) addEpic(contract DesignContract, byID map[string]DesignContract) {
	if ShippedPhase(contract.EpicPhase) {
		t.shipped++
	}
	if contract.EpicPhase != "" {
		t.started++
	}
	switch {
	case contract.EpicPhase == PhaseHeld:
		t.held++
		if stopsShort(contract.After, byID) {
			t.stoppedShort = true
		}
	case contract.EpicPhase != "" && !EndedPhase(contract.EpicPhase):
		t.building = true
	}
}

// stopsShort reports whether one of the contracts a held epic starts after, named by after, has stopped short of
// shipping (PredecessorStoppedShort). byID holds the contracts of the design by id; an id it does not hold, as a
// predecessor that is still a draft is not, reads as a contract with no state and no epic.
func stopsShort(after []string, byID map[string]DesignContract) bool {
	for _, id := range after {
		predecessor := byID[id]
		if PredecessorStoppedShort(HeldPredecessor{
			Contract: id, ContractState: predecessor.State, EpicPhase: predecessor.EpicPhase,
		}) {
			return true
		}
	}
	return false
}
