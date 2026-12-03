package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// listUpkeepEpicItemsQuery reads the ids of the failure items an upkeep epic was made to fix, in id order. The sqlc
// queries have no read of one epic's items, so the store runs it itself.
const listUpkeepEpicItemsQuery = `SELECT item FROM upkeep_epic_items WHERE epic = ? ORDER BY item`

// SetAsideFailure records that the drafting run step set failure item aside for reason, at at. In one write it moves an
// open item to set_aside with reason as its words, stores its upkeep_set_asides row, in place of any row an earlier set
// aside left, and stores a set_aside notice naming the item and reason. It returns an error that matches
// ErrFailureItemNotFound when no item has id, and an error when the item is not open or reason is blank, and writes
// nothing then.
func (s *Store) SetAsideFailure(ctx context.Context, item int64, step, reason string, at time.Time) error {
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("set aside failure item %d: blank reason", item)
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		row, err := queries.GetFailureItem(ctx, item)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failure item %d: %w", item, ErrFailureItemNotFound)
		}
		if err != nil {
			return fmt.Errorf("read failure item %d: %w", item, err)
		}
		if row.State != FailureOpen {
			return fmt.Errorf("failure item %d is %s, not open", item, row.State)
		}
		if _, err = queries.SetFailureItemState(ctx, sqlcgen.SetFailureItemStateParams{
			State: FailureSetAside, Words: reason, Changed: at.Unix(), ID: item,
		}); err != nil {
			return fmt.Errorf("set failure item %d aside: %w", item, err)
		}
		if _, err = db.ExecContext(ctx, deleteUpkeepSetAsideQuery, item); err != nil {
			return fmt.Errorf("drop an earlier set aside of failure item %d: %w", item, err)
		}
		if err = queries.InsertUpkeepSetAside(ctx, sqlcgen.InsertUpkeepSetAsideParams{
			Item: item, Reason: reason, Step: step, At: at.Unix(),
		}); err != nil {
			return fmt.Errorf("record the set aside of failure item %d: %w", item, err)
		}
		return insertUpkeepNotice(ctx, db, UpkeepNotice{
			Repository: row.Repository, Kind: UpkeepNoticeSetAside, Items: []int64{item},
			Text: fmt.Sprintf("Set aside %s in %s: %s", upkeepItemName(row), row.Repository, reason), At: at,
		})
	})
}

// SetAsideFailures returns the failure items of repository that are set aside, in the order they were set aside. Each
// carries its reason, the step that set it aside, the time it was set aside, and the occurrences it gained after that
// time, oldest first. The read sees one state of the ledger.
func (s *Store) SetAsideFailures(ctx context.Context, repository string) ([]UpkeepSetAside, error) {
	var sets []UpkeepSetAside
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.ListUpkeepSetAsides(ctx, repository)
		if err != nil {
			return fmt.Errorf("list set aside failure items of %s: %w", repository, err)
		}
		sets = make([]UpkeepSetAside, 0, len(rows))
		for _, row := range rows {
			// An item an owner reopened keeps its upkeep_set_asides row until it is set aside again, so only an item
			// still in state set aside is listed.
			if row.State != FailureSetAside {
				continue
			}
			set, setErr := upkeepSetAsideOf(ctx, queries, row)
			if setErr != nil {
				return setErr
			}
			sets = append(sets, set)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sets, nil
}

// upkeepSetAsideOf returns row as a set aside item, with the occurrences it gained after it was set aside, read with
// queries.
func upkeepSetAsideOf(
	ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.ListUpkeepSetAsidesRow,
) (UpkeepSetAside, error) {
	item, err := failureItemWithOccurrences(ctx, queries, sqlcgen.FailureItem{
		ID: row.ID, Repository: row.Repository, Package: row.Package, Test: row.Test, File: row.File, Sign: row.Sign,
		Kind: row.Kind, Description: row.Description, State: row.State, Words: row.Words, Created: row.Created,
		Changed: row.Changed,
	})
	if err != nil {
		return UpkeepSetAside{}, err
	}
	rows, err := queries.ListFailureOccurrencesAfter(ctx, sqlcgen.ListFailureOccurrencesAfterParams{
		Item: row.ID, After: row.At,
	})
	if err != nil {
		return UpkeepSetAside{}, fmt.Errorf("list occurrences of failure item %d after its set aside: %w", row.ID, err)
	}
	since := make([]FailureOccurrence, 0, len(rows))
	for _, occurrence := range rows {
		since = append(since, failureOccurrenceOf(occurrence))
	}
	return UpkeepSetAside{
		Item: item, Reason: row.Reason, Step: row.Step, At: time.Unix(row.At, 0), Since: since,
	}, nil
}

// SettleUpkeepEpics settles each upkeep epic whose epic has reached an end, in one write per epic, and returns the epics
// it settled, each with Settled set to at and SettledPhase to the phase it ended in. An epic in a shipped phase
// (ShippedPhase) closes its items, with words naming the epic. An epic closed as superseded or abandoned returns its
// items to open, with words holding its id, its phase, the epic that replaces it when it names one, and its report. An
// epic in any other phase, stopped, ended_with_gaps or live, settles nothing: its items stay fixing and its slot stays
// held. Each write reads the epic's phase and changes no epics row. An epic that fails to settle is named in the error,
// and the other epics settle regardless.
func (s *Store) SettleUpkeepEpics(ctx context.Context, at time.Time) ([]UpkeepEpic, error) {
	unsettled, err := sqlcgen.New(s.read).ListUnsettledUpkeepEpics(ctx)
	if err != nil {
		return nil, fmt.Errorf("list unsettled upkeep epics: %w", err)
	}
	var (
		settled []UpkeepEpic
		errs    []error
	)
	for _, row := range unsettled {
		epic, ok, settleErr := s.settleUpkeepEpic(ctx, row, at)
		if settleErr != nil {
			errs = append(errs, settleErr)
			continue
		}
		if ok {
			settled = append(settled, epic)
		}
	}
	return settled, errors.Join(errs...)
}

// settleUpkeepEpic settles the upkeep epic row, as its phase says, at at, in one write. It reports whether it settled the
// epic. An epic whose phase settles nothing, or that a write settled before this one, writes nothing and reports false.
func (s *Store) settleUpkeepEpic(
	ctx context.Context, row sqlcgen.ListUnsettledUpkeepEpicsRow, at time.Time,
) (UpkeepEpic, bool, error) {
	var (
		settled UpkeepEpic
		ok      bool
	)
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		epic, err := queries.GetEpic(ctx, row.Epic)
		if err != nil {
			return fmt.Errorf("read epic %s: %w", row.Epic, err)
		}
		state, words, settles := upkeepSettleOf(row.Epic, epic)
		if !settles {
			return nil
		}
		moved, err := queries.SettleUpkeepEpic(ctx, sqlcgen.SettleUpkeepEpicParams{
			Settled: at.Unix(), SettledPhase: epic.Phase, Epic: row.Epic,
		})
		if err != nil {
			return fmt.Errorf("settle upkeep epic %s: %w", row.Epic, err)
		}
		if moved == 0 {
			return nil
		}
		items, err := upkeepEpicItems(ctx, db, row.Epic)
		if err != nil {
			return err
		}
		for _, item := range items {
			changed, moveErr := queries.SetFailureItemState(ctx, sqlcgen.SetFailureItemStateParams{
				State: state, Words: words, Changed: at.Unix(), ID: item,
			})
			if moveErr != nil {
				return fmt.Errorf("move failure item %d of upkeep epic %s to %s: %w", item, row.Epic, state, moveErr)
			}
			if changed == 0 {
				return fmt.Errorf("failure item %d of upkeep epic %s: %w", item, row.Epic, ErrFailureItemNotFound)
			}
		}
		settled = UpkeepEpic{
			Epic: row.Epic, Repository: row.Repository, Authorization: row.Authorization, Items: items,
			Created: time.Unix(row.Created, 0), Settled: time.Unix(at.Unix(), 0), SettledPhase: epic.Phase,
		}
		ok = true
		return nil
	})
	return settled, ok, err
}

// upkeepSettleOf returns what settling upkeep epic epic does to its items, as its row reads: the state they move to, the
// words they move with, and whether its phase settles it at all. A shipped epic closes its items. An epic closed as
// superseded or abandoned returns them to open. Any other phase settles nothing.
func upkeepSettleOf(epic string, row sqlcgen.Epic) (string, string, bool) {
	switch {
	case ShippedPhase(row.Phase):
		return FailureClosed, fmt.Sprintf("Closed in upkeep epic %s, which ended %s.", epic, row.Phase), true
	case row.Phase == PhaseClosedSuperseded || row.Phase == PhaseClosedAbandoned:
		return FailureOpen, upkeepReopenWords(epic, row), true
	default:
		return "", "", false
	}
}

// upkeepReopenWords returns the words an item an upkeep epic returns to open carries: the epic's id, the phase it ended
// in, the epic that replaces it when it names one, and its report.
func upkeepReopenWords(epic string, row sqlcgen.Epic) string {
	words := fmt.Sprintf("Back to open: upkeep epic %s ended %s", epic, row.Phase)
	if row.SupersededBy != "" {
		words += ", superseded by " + row.SupersededBy
	}
	words += "."
	if row.ReportWhy != "" {
		words += " Report: " + row.ReportWhy
	}
	return words
}

// upkeepEpicItems returns the ids of the failure items upkeep epic epic was made to fix, in id order, read through db.
func upkeepEpicItems(ctx context.Context, db sqlcgen.DBTX, epic string) (items []int64, err error) {
	rows, err := db.QueryContext(ctx, listUpkeepEpicItemsQuery, epic)
	if err != nil {
		return nil, fmt.Errorf("list failure items of upkeep epic %s: %w", epic, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var item int64
		if scanErr := rows.Scan(&item); scanErr != nil {
			return nil, fmt.Errorf("read a failure item of upkeep epic %s: %w", epic, scanErr)
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list failure items of upkeep epic %s: %w", epic, err)
	}
	return items, nil
}
