package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PushedRow is the last push of one pane, one session, one epic, one alert, one limit question's account or one design
// key. Exactly one of Pane, Session, Epic, Alert, Account and Design is set: a pane row has an empty Session, Epic,
// Alert, Account and Design, a session row an empty Pane, Epic, Alert, Account and Design, an epic row an empty Pane,
// Session, Alert, Account and Design, an alert row an empty Pane, Session, Epic, Account and Design, an account row an
// empty Pane, Session, Epic, Alert and Design, and a design row an empty Pane, Session, Epic, Alert and Account. A
// design row sets exactly one of DesignEpic, DesignContract, DesignQuestion and DesignStep, and its other design fields
// are empty. Host is the orrery name of the pane's host, set with Pane and only with Pane. Account is the account key,
// <account id>@<reset>. Time is the unix second of the push.
type PushedRow struct {
	Host           string
	Pane           string
	Session        string
	Epic           string
	Alert          string
	Account        string
	Design         string
	DesignEpic     string
	DesignContract string
	DesignQuestion string
	DesignStep     string
	Time           int64
}

// PutPushed inserts the row for row's pane, session, epic, alert, account or design key, or replaces the time of the
// row already stored under that key. A pane's key includes its host, and a design key includes its design fields.
func (s *Store) PutPushed(ctx context.Context, row PushedRow) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		switch {
		case row.Epic != "":
			if err := queries.UpsertPushedEpicNotice(ctx, sqlcgen.UpsertPushedEpicNoticeParams{
				Epic: row.Epic, Time: row.Time,
			}); err != nil {
				return fmt.Errorf("put pushed epic notice %q: %w", row.Epic, err)
			}
		case row.Alert != "":
			if err := queries.UpsertPushedAlertNotice(ctx, sqlcgen.UpsertPushedAlertNoticeParams{
				Alert: row.Alert, Time: row.Time,
			}); err != nil {
				return fmt.Errorf("put pushed alert notice %q: %w", row.Alert, err)
			}
		case row.Account != "":
			if err := queries.UpsertPushedAccountNotice(ctx, sqlcgen.UpsertPushedAccountNoticeParams{
				AccountKey: row.Account, Time: row.Time,
			}); err != nil {
				return fmt.Errorf("put pushed account notice %q: %w", row.Account, err)
			}
		case row.Design != "":
			if err := queries.UpsertPushedDesignNotice(ctx, sqlcgen.UpsertPushedDesignNoticeParams{
				Design:         row.Design,
				DesignEpic:     row.DesignEpic,
				DesignContract: row.DesignContract,
				DesignQuestion: row.DesignQuestion,
				DesignStep:     row.DesignStep,
				Time:           row.Time,
			}); err != nil {
				return fmt.Errorf("put pushed design notice %q: %w", row.Design, err)
			}
		default:
			if err := queries.UpsertPushedNotice(ctx, sqlcgen.UpsertPushedNoticeParams{
				Host: row.Host, Pane: row.Pane, Session: row.Session, Time: row.Time,
			}); err != nil {
				return fmt.Errorf("put pushed notice %q/%q: %w", row.Pane, row.Session, err)
			}
		}
		return nil
	})
}

// DeletePushed removes the row for host, pane and session. A key that is not stored is not an error.
func (s *Store) DeletePushed(ctx context.Context, host, pane, session string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeletePushedNotice(ctx, sqlcgen.DeletePushedNoticeParams{
			Host: host, Pane: pane, Session: session,
		}); err != nil {
			return fmt.Errorf("delete pushed notice %q/%q/%q: %w", host, pane, session, err)
		}
		return nil
	})
}

// DeletePushedEpic removes the row for epic. A key that is not stored is not an error.
func (s *Store) DeletePushedEpic(ctx context.Context, epic string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeletePushedEpicNotice(ctx, epic); err != nil {
			return fmt.Errorf("delete pushed epic notice %q: %w", epic, err)
		}
		return nil
	})
}

// DeletePushedAlert removes the row for alert. An alert that is not stored is not an error.
func (s *Store) DeletePushedAlert(ctx context.Context, alert string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeletePushedAlertNotice(ctx, alert); err != nil {
			return fmt.Errorf("delete pushed alert notice %q: %w", alert, err)
		}
		return nil
	})
}

// DeletePushedAccount removes the row for account, an account key. An account that is not stored is not an error.
func (s *Store) DeletePushedAccount(ctx context.Context, account string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeletePushedAccountNotice(ctx, account); err != nil {
			return fmt.Errorf("delete pushed account notice %q: %w", account, err)
		}
		return nil
	})
}

// DeletePushedDesign removes the row for the design key whose design fields are design, designEpic, designContract,
// designQuestion and designStep. A key that is not stored is not an error.
func (s *Store) DeletePushedDesign(
	ctx context.Context, design, designEpic, designContract, designQuestion, designStep string,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeletePushedDesignNotice(ctx, sqlcgen.DeletePushedDesignNoticeParams{
			Design:         design,
			DesignEpic:     designEpic,
			DesignContract: designContract,
			DesignQuestion: designQuestion,
			DesignStep:     designStep,
		}); err != nil {
			return fmt.Errorf("delete pushed design notice %q/%q/%q/%q/%q: %w",
				design, designEpic, designContract, designQuestion, designStep, err)
		}
		return nil
	})
}

// Pushed returns every stored push: the pane and session rows ordered by host, then pane, then session, then the
// epic rows ordered by epic, then the alert rows ordered by alert, then the account rows ordered by account key, then
// the design rows ordered by their design fields. The five tables are read in one read transaction, so they come from
// one snapshot.
func (s *Store) Pushed(ctx context.Context) ([]PushedRow, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin pushed read: %w", err)
	}
	queries := sqlcgen.New(tx)
	rows, err := queries.ListPushedNotices(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list pushed notices: %w", err), tx.Rollback())
	}
	epics, err := queries.ListPushedEpicNotices(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list pushed epic notices: %w", err), tx.Rollback())
	}
	alerts, err := queries.ListPushedAlertNotices(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list pushed alert notices: %w", err), tx.Rollback())
	}
	accounts, err := queries.ListPushedAccountNotices(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list pushed account notices: %w", err), tx.Rollback())
	}
	designs, err := queries.ListPushedDesignNotices(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list pushed design notices: %w", err), tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end pushed read: %w", err)
	}
	out := make([]PushedRow, 0, len(rows)+len(epics)+len(alerts)+len(accounts)+len(designs))
	for _, row := range rows {
		out = append(out, PushedRow{Host: row.Host, Pane: row.Pane, Session: row.Session, Time: row.Time})
	}
	for _, row := range epics {
		out = append(out, PushedRow{Epic: row.Epic, Time: row.Time})
	}
	for _, row := range alerts {
		out = append(out, PushedRow{Alert: row.Alert, Time: row.Time})
	}
	for _, row := range accounts {
		out = append(out, PushedRow{Account: row.AccountKey, Time: row.Time})
	}
	for _, row := range designs {
		out = append(out, PushedRow{
			Design:         row.Design,
			DesignEpic:     row.DesignEpic,
			DesignContract: row.DesignContract,
			DesignQuestion: row.DesignQuestion,
			DesignStep:     row.DesignStep,
			Time:           row.Time,
		})
	}
	return out, nil
}
