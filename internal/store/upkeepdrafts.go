package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// insertUpkeepNoticeQuery stores an upkeep notice. The sqlc queries have none, so the write runs it itself.
const insertUpkeepNoticeQuery = `INSERT INTO upkeep_notices (repository, kind, epic, items, text, at) VALUES (?, ?, ?, ?, ?, ?)`

// deleteUpkeepSetAsideQuery drops the upkeep_set_asides row of one item. The sqlc queries have none, so the write runs
// it itself.
const deleteUpkeepSetAsideQuery = `DELETE FROM upkeep_set_asides WHERE item = ?`

// UpkeepSlot reports whether repository's drafting slot is held, and by what. The slot is held while a drafting run over
// the repository has not ended, by that run's step, or while an upkeep epic of the repository has not settled, by that
// epic.
func (s *Store) UpkeepSlot(ctx context.Context, repository string) (held bool, by string, err error) {
	queries := sqlcgen.New(s.read)
	draft, err := queries.GetRunningUpkeepDraft(ctx, repository)
	if err == nil {
		return true, draft.Step, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, "", fmt.Errorf("read the running upkeep draft of %s: %w", repository, err)
	}
	epics, err := queries.ListUnsettledUpkeepEpics(ctx)
	if err != nil {
		return false, "", fmt.Errorf("list unsettled upkeep epics: %w", err)
	}
	for _, epic := range epics {
		if epic.Repository == repository {
			return true, epic.Epic, nil
		}
	}
	return false, "", nil
}

// UpkeepLedgerMark returns the mark of repository's open failure items: the id of each item in state open, in id order,
// with its occurrence count, as "id:count" joined by commas. The mark changes exactly when an open item is added or
// leaves the open state, or an open item gains an occurrence. A set aside, fixing or closed item is not in it.
func (s *Store) UpkeepLedgerMark(ctx context.Context, repository string) (string, error) {
	items, err := s.OpenFailureItems(ctx, repository)
	if err != nil {
		return "", fmt.Errorf("read the open failure items of %s: %w", repository, err)
	}
	slices.SortFunc(items, func(a, b FailureItem) int { return cmp.Compare(a.ID, b.ID) })
	marks := make([]string, 0, len(items))
	for _, item := range items {
		marks = append(marks, fmt.Sprintf("%d:%d", item.ID, item.Occurrences))
	}
	return strings.Join(marks, ","), nil
}

// StartUpkeepDraft records the start of the drafting run draft: its step, its repository, the upkeep authorization it
// runs under, the ledger mark it reads and when it started. The run has not ended, so it holds the repository's slot
// until EndUpkeepDraft ends it. Ended, Outcome and Why are EndUpkeepDraft's to set, and are not stored here.
func (s *Store) StartUpkeepDraft(ctx context.Context, draft UpkeepDraft) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertUpkeepDraft(ctx, sqlcgen.InsertUpkeepDraftParams{
			Step: draft.Step, Repository: draft.Repository, Authorization: draft.Authorization, Mark: draft.Mark,
			Started: draft.Started.Unix(),
		}); err != nil {
			return fmt.Errorf("start upkeep draft %s: %w", draft.Step, err)
		}
		return nil
	})
}

// EndUpkeepDraft records that the drafting run step ended at at with outcome, one of the UpkeepDraft constants, and
// why. In the same write, an outcome of UpkeepDraftFailed stores a draft_failed notice for the run's repository, naming
// the step and why. It returns an error when no run of step is running.
func (s *Store) EndUpkeepDraft(ctx context.Context, step, outcome, why string, at time.Time) error {
	switch outcome {
	case UpkeepDraftStarted, UpkeepDraftNone, UpkeepDraftFailed:
	default:
		return fmt.Errorf("upkeep draft %s outcome %q: not an outcome of a drafting run", step, outcome)
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		running, err := queries.ListRunningUpkeepDrafts(ctx)
		if err != nil {
			return fmt.Errorf("list running upkeep drafts: %w", err)
		}
		i := slices.IndexFunc(running, func(draft sqlcgen.UpkeepDraft) bool { return draft.Step == step })
		if i < 0 {
			return fmt.Errorf("upkeep draft %s is not running", step)
		}
		if _, err = queries.EndUpkeepDraft(ctx, sqlcgen.EndUpkeepDraftParams{
			Ended: at.Unix(), Outcome: outcome, Why: why, Step: step,
		}); err != nil {
			return fmt.Errorf("end upkeep draft %s: %w", step, err)
		}
		if outcome != UpkeepDraftFailed {
			return nil
		}
		return insertUpkeepNotice(ctx, db, UpkeepNotice{
			Repository: running[i].Repository, Kind: UpkeepNoticeDraftFailed,
			Text: fmt.Sprintf("Upkeep draft %s over %s failed: %s", step, running[i].Repository, why), At: at,
		})
	})
}

// RunningUpkeepDrafts returns every drafting run that has not ended, in the order they started.
func (s *Store) RunningUpkeepDrafts(ctx context.Context) ([]UpkeepDraft, error) {
	rows, err := sqlcgen.New(s.read).ListRunningUpkeepDrafts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list running upkeep drafts: %w", err)
	}
	drafts := make([]UpkeepDraft, 0, len(rows))
	for _, row := range rows {
		drafts = append(drafts, upkeepDraftOf(row))
	}
	return drafts, nil
}

// LastUpkeepDraft returns the newest drafting run over repository and true, or false, and no error, when there is none.
func (s *Store) LastUpkeepDraft(ctx context.Context, repository string) (UpkeepDraft, bool, error) {
	row, err := sqlcgen.New(s.read).GetLastUpkeepDraft(ctx, repository)
	if errors.Is(err, sql.ErrNoRows) {
		return UpkeepDraft{}, false, nil
	}
	if err != nil {
		return UpkeepDraft{}, false, fmt.Errorf("read the last upkeep draft of %s: %w", repository, err)
	}
	return upkeepDraftOf(row), true, nil
}

// RecordUpkeepEpic records epic as an upkeep epic of repository, made under authorization at at, to fix the failure
// items. In one write it stores the epic and one row for each item, moves each item to fixing with words naming the
// epic, drops the upkeep_set_asides row of each set-aside item, and stores an epic_created notice naming the repository
// and each item's id and test or package. It refuses an item that is not of repository or is neither open nor set
// aside, and writes nothing then.
func (s *Store) RecordUpkeepEpic(
	ctx context.Context, epic, repository string, authorization int64, items []int64, at time.Time,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		named, err := upkeepItemsToFix(ctx, queries, epic, repository, items)
		if err != nil {
			return err
		}
		if err = queries.InsertUpkeepEpic(ctx, sqlcgen.InsertUpkeepEpicParams{
			Epic: epic, Repository: repository, Authorization: authorization, Created: at.Unix(),
		}); err != nil {
			return fmt.Errorf("record upkeep epic %s: %w", epic, err)
		}
		names := make([]string, 0, len(named))
		for _, item := range named {
			err = fixUpkeepItem(ctx, db, epic, item, at)
			if err != nil {
				return err
			}
			names = append(names, upkeepItemName(item))
		}
		return insertUpkeepNotice(ctx, db, UpkeepNotice{
			Repository: repository, Kind: UpkeepNoticeEpicCreated, Epic: epic, Items: items,
			Text: fmt.Sprintf("Upkeep epic %s in %s was made to fix %s.", epic, repository, strings.Join(names, ", ")),
			At:   at,
		})
	})
}

// upkeepItemsToFix returns the failure items the upkeep epic epic would fix, as they are now. It refuses, with an error,
// an item that is not of repository or is neither open nor set aside.
func upkeepItemsToFix(
	ctx context.Context, queries *sqlcgen.Queries, epic, repository string, items []int64,
) ([]sqlcgen.FailureItem, error) {
	named := make([]sqlcgen.FailureItem, 0, len(items))
	for _, id := range items {
		item, err := queries.GetFailureItem(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("upkeep epic %s: failure item %d: %w", epic, id, ErrFailureItemNotFound)
		}
		if err != nil {
			return nil, fmt.Errorf("read failure item %d: %w", id, err)
		}
		if item.Repository != repository {
			return nil, fmt.Errorf(
				"upkeep epic %s: failure item %d is of %s, not %s",
				epic,
				id,
				item.Repository,
				repository,
			)
		}
		if item.State != FailureOpen && item.State != FailureSetAside {
			return nil, fmt.Errorf("upkeep epic %s: failure item %d is %s, not open or set aside", epic, id, item.State)
		}
		named = append(named, item)
	}
	return named, nil
}

// fixUpkeepItem records item as one of epic's items, drops its set aside when it has one, and moves it to fixing with
// words naming the epic.
func fixUpkeepItem(ctx context.Context, db sqlcgen.DBTX, epic string, item sqlcgen.FailureItem, at time.Time) error {
	queries := sqlcgen.New(db)
	if err := queries.InsertUpkeepEpicItem(ctx, sqlcgen.InsertUpkeepEpicItemParams{
		Epic: epic, Item: item.ID,
	}); err != nil {
		return fmt.Errorf("record failure item %d of upkeep epic %s: %w", item.ID, epic, err)
	}
	if item.State == FailureSetAside {
		if _, err := db.ExecContext(ctx, deleteUpkeepSetAsideQuery, item.ID); err != nil {
			return fmt.Errorf("drop the set aside of failure item %d: %w", item.ID, err)
		}
	}
	if _, err := queries.SetFailureItemState(ctx, sqlcgen.SetFailureItemStateParams{
		State: FailureFixing, Words: "Fixing in upkeep epic " + epic, Changed: at.Unix(), ID: item.ID,
	}); err != nil {
		return fmt.Errorf("move failure item %d to fixing: %w", item.ID, err)
	}
	return nil
}

// insertUpkeepNotice stores notice in upkeep_notices, as db's write runs it. Its items are stored as a JSON array.
func insertUpkeepNotice(ctx context.Context, db sqlcgen.DBTX, notice UpkeepNotice) error {
	items := notice.Items
	if items == nil {
		items = []int64{}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode the items of an upkeep notice: %w", err)
	}
	if _, err = db.ExecContext(ctx, insertUpkeepNoticeQuery,
		notice.Repository, notice.Kind, notice.Epic, string(encoded), notice.Text, notice.At.Unix(),
	); err != nil {
		return fmt.Errorf("store an upkeep notice of %s: %w", notice.Kind, err)
	}
	return nil
}

// upkeepItemName names a failure item in a notice: its id and its test, or its package when it names no test.
func upkeepItemName(item sqlcgen.FailureItem) string {
	label := item.Test
	if label == "" {
		label = item.Package
	}
	return fmt.Sprintf("failure item %d (%s)", item.ID, label)
}

// upkeepDraftOf returns row as a drafting run. Ended is zero while the run runs.
func upkeepDraftOf(row sqlcgen.UpkeepDraft) UpkeepDraft {
	draft := UpkeepDraft{
		Step: row.Step, Repository: row.Repository, Authorization: row.Authorization, Mark: row.Mark,
		Started: time.Unix(row.Started, 0), Outcome: row.Outcome, Why: row.Why,
	}
	if row.Ended != 0 {
		draft.Ended = time.Unix(row.Ended, 0)
	}
	return draft
}
