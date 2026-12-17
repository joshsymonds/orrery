package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrHoldChanged means that a fetch or a tell raced a new Plan or a pause.
var ErrHoldChanged = errors.New("the change's hold moved; read the plan again")

// A direct create must not run a second execution for a planned agreement, nor
// take a reserved Change id before the graph starts. Check inside the write.
func refusePlannedExecution(ctx context.Context, db sqlcgen.DBTX, id string) error {
	var planned bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM delivery_agreements WHERE contract=$1)
		OR EXISTS(SELECT 1 FROM delivery_changes WHERE change_id=$2)`, id, id).Scan(&planned)
	if err != nil {
		return fmt.Errorf("look up plan of %s: %w", id, err)
	}
	if planned {
		return fmt.Errorf("%s belongs to a delivery plan; begin or revise that plan instead: %w", id, ErrContractState)
	}
	return nil
}

func executionPhase(ctx context.Context, db sqlcgen.DBTX, id string) (string, error) {
	var phase string
	err := db.QueryRowContext(ctx, `SELECT phase FROM epics WHERE id=$1`, id).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read phase of change %s: %w", id, err)
	}
	return phase, nil
}

func writeDeliveryHold(ctx context.Context, db sqlcgen.DBTX, change *v1.DeliveryChange, revision int64) error {
	ids := make([]string, 0, len(change.GetAfter()))
	for _, edge := range change.GetAfter() {
		ids = append(ids, edge.GetChange())
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("encode dependencies of %s: %w", change.GetId(), err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO delivery_holds (epic, revision, predecessors) VALUES ($1, $2, $3)
		ON CONFLICT(epic) DO UPDATE SET revision=excluded.revision, predecessors=excluded.predecessors, told=''`,
		change.GetId(), revision, string(encoded))
	if err != nil {
		return fmt.Errorf("hold change %s: %w", change.GetId(), err)
	}
	return nil
}

// A hold survives a restart. Read only its dependency ids and their current
// phases, never a whole Plan or an execution specification on a runner pass.
func readDeliveryHold(ctx context.Context, db sqlcgen.DBTX, held *HeldEpic) error {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT h.revision,h.predecessors,h.told,e.paused FROM delivery_holds h
		JOIN epics e ON e.id=h.epic WHERE h.epic=$1`, held.ID).Scan(&held.Plan, &raw, &held.Told, &held.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read hold of change %s: %w", held.ID, err)
	}
	var ids []string
	if err = json.Unmarshal([]byte(raw), &ids); err != nil {
		return fmt.Errorf("decode dependencies of change %s: %w", held.ID, err)
	}
	for _, id := range ids {
		var phase string
		var since int64
		err = db.QueryRowContext(ctx, `SELECT phase, phase_at FROM epics WHERE id=$1`, id).Scan(&phase, &since)
		if err != nil {
			return fmt.Errorf("read change %s required by %s: %w", id, held.ID, err)
		}
		held.Predecessors = append(
			held.Predecessors,
			HeldPredecessor{Contract: id, EpicPhase: phase, PhaseAt: time.Unix(since, 0)},
		)
	}
	return nil
}

// The dependency check precedes the fetch, then runs again under the writer
// lock. Even a recut to already shipped predecessors invalidates the fetched base.
func checkDeliveryStart(ctx context.Context, db sqlcgen.DBTX, read HeldEpic) error {
	if err := requireHeld(ctx, sqlcgen.New(db), read.ID); err != nil {
		return err
	}
	current := HeldEpic{ID: read.ID}
	if err := readDeliveryHold(ctx, db, &current); err != nil {
		return err
	}
	if current.Plan != read.Plan || current.Paused {
		return ErrHoldChanged
	}
	for _, predecessor := range current.Predecessors {
		if !ShippedPhase(predecessor.EpicPhase) {
			return fmt.Errorf("still waiting for change %s: %w", predecessor.Contract, ErrHoldChanged)
		}
	}
	return nil
}

// TellDeliveryHold wakes only the Director, once for this stopped dependency
// set, including across restart. The Director can replan instead of bypassing
// the graph with a forced start or an owner question.
func (s *Store) TellDeliveryHold(ctx context.Context, read HeldEpic, text string, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := db.ExecContext(
			withEpicEvent(ctx),
			`UPDATE delivery_holds SET told=$1,told_at=$2,generation=generation+1 WHERE epic=$3 AND revision=$4
			AND told=$5 AND told<>$6 AND EXISTS (SELECT 1 FROM epics WHERE id=$7 AND phase='held' AND paused=0)`,
			text,
			at.Unix(),
			read.ID,
			read.Plan,
			read.Told,
			text,
			read.ID,
		)
		if err != nil {
			return fmt.Errorf("mark dependency notice of change %s: %w", read.ID, err)
		}
		return nil
	})
}
