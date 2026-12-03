package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GrantUpkeep records the owner's standing upkeep authorization for repository's failure ledger, granted with words
// at at, and returns it. Blank words are refused. A repository that holds a live authorization is ErrUpkeepGranted,
// and the error names that grant. The check and the insert are one store write, so no two grants of a repository are
// live.
func (s *Store) GrantUpkeep(ctx context.Context, repository, words string, at time.Time) (UpkeepAuthorization, error) {
	if strings.TrimSpace(words) == "" {
		return UpkeepAuthorization{}, errors.New("upkeep words: blank")
	}
	var granted UpkeepAuthorization
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		live, err := queries.GetLiveUpkeepAuthorization(ctx, repository)
		if err == nil {
			return fmt.Errorf("repository %s: %w: authorization %d, granted with %q",
				repository, ErrUpkeepGranted, live.ID, live.Words)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read live upkeep authorization of %s: %w", repository, err)
		}
		id, err := queries.InsertUpkeepAuthorization(ctx, sqlcgen.InsertUpkeepAuthorizationParams{
			Repository: repository, Words: words, Granted: at.Unix(),
		})
		if err != nil {
			return fmt.Errorf("insert upkeep authorization of %s: %w", repository, err)
		}
		granted = UpkeepAuthorization{
			ID: id, Repository: repository, Words: words, Granted: time.Unix(at.Unix(), 0),
		}
		return nil
	})
	if err != nil {
		return UpkeepAuthorization{}, err
	}
	return granted, nil
}

// RevokeUpkeep revokes repository's live upkeep authorization with words at at, and returns it as revoked, with the
// upkeep epics of it that have not settled. It touches no epic, and no new upkeep epic starts from it. A repository
// with no live authorization is ErrNoUpkeepAuthorization.
func (s *Store) RevokeUpkeep(ctx context.Context, repository, words string, at time.Time) (UpkeepAuthorization, error) {
	var revoked UpkeepAuthorization
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		live, err := queries.GetLiveUpkeepAuthorization(ctx, repository)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("repository %s: %w", repository, ErrNoUpkeepAuthorization)
		}
		if err != nil {
			return fmt.Errorf("read live upkeep authorization of %s: %w", repository, err)
		}
		if _, err = queries.RevokeUpkeepAuthorization(ctx, sqlcgen.RevokeUpkeepAuthorizationParams{
			Revoked: at.Unix(), Words: words, Repository: repository,
		}); err != nil {
			return fmt.Errorf("revoke upkeep authorization %d: %w", live.ID, err)
		}
		epics, err := upkeepEpicsOf(ctx, queries)
		if err != nil {
			return err
		}
		revoked = upkeepAuthorizationWith(live, nil)
		revoked.Revoked = time.Unix(at.Unix(), 0)
		revoked.RevokeWords = words
		for _, epic := range epics[live.ID] {
			if epic.Settled.IsZero() {
				revoked.Epics = append(revoked.Epics, epic)
			}
		}
		return nil
	})
	if err != nil {
		return UpkeepAuthorization{}, err
	}
	return revoked, nil
}

// UpkeepAuthorizations returns every upkeep authorization, live and revoked, newest first, each with every upkeep epic
// made under it, in the order the epics were listed by id.
func (s *Store) UpkeepAuthorizations(ctx context.Context) ([]UpkeepAuthorization, error) {
	var out []UpkeepAuthorization
	err := s.readUpkeepAuthorizations(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.ListUpkeepAuthorizations(ctx)
		if err != nil {
			return fmt.Errorf("list upkeep authorizations: %w", err)
		}
		epics, err := upkeepEpicsOf(ctx, queries)
		if err != nil {
			return err
		}
		out = make([]UpkeepAuthorization, 0, len(rows))
		for _, row := range rows {
			out = append(out, upkeepAuthorizationWith(row, epics[row.ID]))
		}
		slices.Reverse(out)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LiveUpkeepAuthorization returns repository's live upkeep authorization and true, or false, and no error, when it
// holds none.
func (s *Store) LiveUpkeepAuthorization(ctx context.Context, repository string) (UpkeepAuthorization, bool, error) {
	var (
		live  UpkeepAuthorization
		found bool
	)
	err := s.readUpkeepAuthorizations(ctx, func(queries *sqlcgen.Queries) error {
		row, err := queries.GetLiveUpkeepAuthorization(ctx, repository)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read live upkeep authorization of %s: %w", repository, err)
		}
		epics, err := upkeepEpicsOf(ctx, queries)
		if err != nil {
			return err
		}
		live, found = upkeepAuthorizationWith(row, epics[row.ID]), true
		return nil
	})
	if err != nil {
		return UpkeepAuthorization{}, false, err
	}
	return live, found, nil
}

// readUpkeepAuthorizations runs read on the store's read pool in one read transaction, so the reads it makes see one
// state of the upkeep authorizations.
func (s *Store) readUpkeepAuthorizations(ctx context.Context, read func(queries *sqlcgen.Queries) error) error {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin upkeep authorization read: %w", err)
	}
	if err = read(sqlcgen.New(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("end upkeep authorization read: %w", err)
	}
	return nil
}

// upkeepEpicsOf returns the upkeep epics of every authorization, read with queries, keyed by the id of the
// authorization each was made under. Each epic carries the failure items it was made to fix.
func upkeepEpicsOf(ctx context.Context, queries *sqlcgen.Queries) (map[int64][]UpkeepEpic, error) {
	rows, err := queries.ListUpkeepEpics(ctx)
	if err != nil {
		return nil, fmt.Errorf("list upkeep epics: %w", err)
	}
	itemRows, err := queries.ListUpkeepEpicItems(ctx)
	if err != nil {
		return nil, fmt.Errorf("list upkeep epic items: %w", err)
	}
	items := make(map[string][]int64)
	for _, row := range itemRows {
		items[row.Epic] = append(items[row.Epic], row.Item)
	}
	byAuthorization := make(map[int64][]UpkeepEpic)
	for _, row := range rows {
		byAuthorization[row.Authorization] = append(byAuthorization[row.Authorization], UpkeepEpic{
			Epic:          row.Epic,
			Repository:    row.Repository,
			Authorization: row.Authorization,
			Items:         items[row.Epic],
			Created:       upkeepTime(row.Created),
			Settled:       upkeepTime(row.Settled),
			SettledPhase:  row.SettledPhase,
		})
	}
	return byAuthorization, nil
}

// upkeepAuthorizationWith returns row as an upkeep authorization with the epics given.
func upkeepAuthorizationWith(row sqlcgen.UpkeepAuthorization, epics []UpkeepEpic) UpkeepAuthorization {
	return UpkeepAuthorization{
		ID:          row.ID,
		Repository:  row.Repository,
		Words:       row.Words,
		Granted:     upkeepTime(row.Granted),
		Revoked:     upkeepTime(row.Revoked),
		RevokeWords: row.RevokeWords,
		Epics:       epics,
	}
}

// upkeepTime returns the time of unix seconds sec, or the zero time when sec is 0, which a stored zero reads back as.
func upkeepTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}
