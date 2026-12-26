package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrBadTitle is what CleanTitle returns for a title that is blank, or longer than maxTitleRunes runes, once trimmed.
var ErrBadTitle = errors.New("title must be 1 to 120 runes")

// maxTitleRunes is the longest title CleanTitle accepts, in runes.
const maxTitleRunes = 120

// CleanTitle returns title trimmed, with each run of whitespace collapsed to one space. It returns ErrBadTitle when the
// result is empty, longer than maxTitleRunes runes, or contains a U+0000, which the PostgreSQL TEXT title column cannot
// hold.
func CleanTitle(title string) (string, error) {
	clean := strings.Join(strings.Fields(title), " ")
	if strings.ContainsRune(clean, 0) {
		return "", ErrBadTitle
	}
	if n := utf8.RuneCountInString(clean); n == 0 || n > maxTitleRunes {
		return "", ErrBadTitle
	}
	return clean, nil
}

// UntitledSession is an engine session that has no stored title and has at least one prompt: its id, its dir, and the
// text of its oldest engine_prompt event.
type UntitledSession struct {
	ID, Dir, FirstPrompt string
}

// UntitledSession returns the engine session id as UntitledSessions lists it, and true, when the session is untitled
// and has a prompt. It returns false, and no error, when it is not: a titled session, a session with no prompt, a step
// or pane session, and an unknown id.
func (s *Store) UntitledSession(ctx context.Context, id string) (UntitledSession, bool, error) {
	row, err := sqlcgen.New(s.read).GetUntitledEngineSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return UntitledSession{}, false, nil
	}
	if err != nil {
		return UntitledSession{}, false, fmt.Errorf("get untitled engine session %s: %w", id, err)
	}
	return UntitledSession{ID: row.ID, Dir: row.Dir, FirstPrompt: row.FirstPrompt}, true, nil
}

// UntitledSessions returns the engine sessions with no stored title that have an engine_prompt event, in id order.
func (s *Store) UntitledSessions(ctx context.Context) ([]UntitledSession, error) {
	rows, err := sqlcgen.New(s.read).ListUntitledEngineSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list untitled engine sessions: %w", err)
	}
	untitled := make([]UntitledSession, 0, len(rows))
	for _, row := range rows {
		untitled = append(untitled, UntitledSession{ID: row.ID, Dir: row.Dir, FirstPrompt: row.FirstPrompt})
	}
	return untitled, nil
}

// SetSessionTitle stores title as the title of the engine session id when the session has no stored title, and leaves a
// stored title as it is, so a title is written once. A pane or step session, and an unknown id, is not written and is
// not an error.
func (s *Store) SetSessionTitle(ctx context.Context, id, title string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.SetSessionTitle(ctx, sqlcgen.SetSessionTitleParams{Title: title, ID: id}); err != nil {
			return fmt.Errorf("set title of session %s: %w", id, err)
		}
		return nil
	})
}

// RenameSession stores title as the title of the engine session id, replacing any title it has, since the owner's
// words are kept over a title a model wrote. It returns an error matching ErrNoEngineSession when id names no engine
// session.
func (s *Store) RenameSession(ctx context.Context, id, title string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.RenameSession(ctx, sqlcgen.RenameSessionParams{Title: title, ID: id})
		if err != nil {
			return fmt.Errorf("rename session %s: %w", id, err)
		}
		return engineRowAffected(id, affected)
	})
}
