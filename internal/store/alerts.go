package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoAlert is the error for an alert no row holds.
var ErrNoAlert = errors.New("no alert")

// clearedSeen is the reason an alert is cleared when a client has shown it to the owner. Such an alert is also read.
const clearedSeen = "seen"

// AlertRow is one alert in the owner's inbox, made from a notice the router sent. ID is the alert's id and User the
// login the alert is for. Key names the notice's key, with Alert set. State, Title, Body, Block and BlockRef are the
// notice's content, and Message is the seq of the event that asks, or 0 for none. Time is the unix second the alert was
// raised, and Quiet is whether the alert is quiet. Read reports whether a client has read it. Cleared is the unix second
// the alert was cleared, 0 while it is open, and ClearedReason is why it was cleared.
type AlertRow struct {
	ID            string
	User          string
	Key           NoticeHistoryKey
	State         string
	Title         string
	Body          string
	Block         string
	BlockRef      string
	Message       int64
	Quiet         bool
	Time          int64
	Read          bool
	Cleared       int64
	ClearedReason string
}

// AlertAckRow is a device's ack of an alert. Delivered is the unix second the device received the alert, and Seen is
// the unix second the device showed it to the owner. Each is 0 for none.
type AlertAckRow struct {
	Alert     string
	Device    string
	Delivered int64
	Seen      int64
}

// AlertPushRow is one push of an alert to a device's endpoint. Published is the unix second the push was published, and
// Accepted is the unix second the endpoint accepted it, 0 while it has not.
type AlertPushRow struct {
	Alert     string
	Device    string
	Endpoint  string
	Published int64
	Accepted  int64
}

// RecordAlert records row as a new alert and reports whether it did. An alert whose id is already stored is not
// recorded again, and nothing is written for it. The row is written in one write, and its id is required.
func (s *Store) RecordAlert(ctx context.Context, row AlertRow) (bool, error) {
	if row.ID == "" {
		return false, errors.New("store: record alert with no id")
	}
	recorded := false
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		_, err := queries.GetAlertNoticeHistory(ctx, row.ID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read alert %s: %w", row.ID, err)
		}
		key := row.Key
		err = queries.InsertAlertNoticeHistory(ctx, sqlcgen.InsertAlertNoticeHistoryParams{
			Host: key.Host, Pane: key.Pane, Session: key.Session, Epic: key.Epic, Alert: key.Alert,
			Account: key.Account, Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
			DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep,
			State: row.State, Title: row.Title, Body: row.Body, Block: row.Block, BlockRef: row.BlockRef,
			Time: row.Time, Message: row.Message, AlertID: row.ID, User: row.User, Quiet: row.Quiet,
		})
		if err != nil {
			return fmt.Errorf("insert alert %s: %w", row.ID, err)
		}
		recorded = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return recorded, nil
}

// Alert returns the alert with id, and ErrNoAlert when none has that id.
func (s *Store) Alert(ctx context.Context, id string) (AlertRow, error) {
	row, err := sqlcgen.New(s.read).GetAlertNoticeHistory(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return AlertRow{}, fmt.Errorf("alert %s: %w", id, ErrNoAlert)
	}
	if err != nil {
		return AlertRow{}, fmt.Errorf("read alert %s: %w", id, err)
	}
	return alertRowOf(row), nil
}

// OpenAlerts returns the alerts not yet cleared, oldest first.
func (s *Store) OpenAlerts(ctx context.Context) ([]AlertRow, error) {
	rows, err := sqlcgen.New(s.read).ListOpenAlertNoticeHistory(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open alerts: %w", err)
	}
	out := make([]AlertRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, alertRowOf(row))
	}
	return out, nil
}

// NewestAlert returns the newest alert of key, open or cleared, and ErrNoAlert when key has none.
func (s *Store) NewestAlert(ctx context.Context, key NoticeHistoryKey) (AlertRow, error) {
	row, err := sqlcgen.New(s.read).GetNewestAlertNoticeHistory(ctx, sqlcgen.GetNewestAlertNoticeHistoryParams{
		Host: key.Host, Pane: key.Pane, Session: key.Session, Epic: key.Epic, Alert: key.Alert,
		Account: key.Account, Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
		DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return AlertRow{}, fmt.Errorf("newest alert of %+v: %w", key, ErrNoAlert)
	}
	if err != nil {
		return AlertRow{}, fmt.Errorf("read the newest alert of %+v: %w", key, err)
	}
	return alertRowOf(row), nil
}

// ChangeAlertBody sets the body of the alert with id to body, in one write, and returns the alert as it then is. Its
// time, its read mark and its clear are left as they were. ErrNoAlert is returned when no alert has that id.
func (s *Store) ChangeAlertBody(ctx context.Context, id, body string) (AlertRow, error) {
	var changed AlertRow
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		row, err := queries.GetAlertNoticeHistory(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("alert %s: %w", id, ErrNoAlert)
		}
		if err != nil {
			return fmt.Errorf("read alert %s: %w", id, err)
		}
		if err = queries.SetAlertNoticeHistoryBody(ctx, sqlcgen.SetAlertNoticeHistoryBodyParams{
			Body: body, AlertID: id,
		}); err != nil {
			return fmt.Errorf("change the body of alert %s: %w", id, err)
		}
		row.Body = body
		changed = alertRowOf(row)
		return nil
	})
	if err != nil {
		return AlertRow{}, err
	}
	return changed, nil
}

// ClearAlert records the alert with id as cleared at at for reason, and reports whether it changed an open alert.
// ErrNoAlert is returned when no alert has that id. When reason is seen, the alert's row is marked read in the same
// write.
func (s *Store) ClearAlert(ctx context.Context, id string, at int64, reason string) (bool, error) {
	changed := false
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.GetAlertNoticeHistory(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("alert %s: %w", id, ErrNoAlert)
			}
			return fmt.Errorf("read alert %s: %w", id, err)
		}
		if reason == clearedSeen {
			if err := queries.MarkAlertNoticeHistoryRead(ctx, id); err != nil {
				return fmt.Errorf("mark alert %s read: %w", id, err)
			}
		}
		rows, err := queries.ClearAlertNoticeHistory(ctx, sqlcgen.ClearAlertNoticeHistoryParams{
			Cleared: at, ClearedReason: reason, AlertID: id,
		})
		if err != nil {
			return fmt.Errorf("clear alert %s: %w", id, err)
		}
		changed = rows > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// AckAlert records a device's ack of an alert, and reports whether it changed the stored ack. Each of delivered and
// seen keeps the earliest non-zero of its stored and given value, so a later ack changes nothing.
func (s *Store) AckAlert(ctx context.Context, row AlertAckRow) (bool, error) {
	changed := false
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.UpsertAlertAck(ctx, sqlcgen.UpsertAlertAckParams{
			Alert: row.Alert, Device: row.Device, Delivered: nullTime(row.Delivered), Seen: nullTime(row.Seen),
		})
		if err != nil {
			return fmt.Errorf("ack alert %s by device %s: %w", row.Alert, row.Device, err)
		}
		changed = rows > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// AlertAcks returns the acks of the alert with id, one per device that acked it, by device.
func (s *Store) AlertAcks(ctx context.Context, id string) ([]AlertAckRow, error) {
	rows, err := sqlcgen.New(s.read).ListAlertAcks(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list acks of alert %s: %w", id, err)
	}
	out := make([]AlertAckRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, AlertAckRow{Alert: row.Alert, Device: row.Device, Delivered: row.Delivered, Seen: row.Seen})
	}
	return out, nil
}

// RecordAlertPush records a push of an alert to an endpoint, and reports whether it recorded a new push. A push already
// recorded for the alert, device and endpoint is left as it is.
func (s *Store) RecordAlertPush(ctx context.Context, row AlertPushRow) (bool, error) {
	recorded := false
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.InsertAlertPushIfNew(ctx, sqlcgen.InsertAlertPushIfNewParams{
			Alert: row.Alert, Device: row.Device, Endpoint: row.Endpoint, Published: row.Published,
		})
		if err != nil {
			return fmt.Errorf("record push of alert %s to %s: %w", row.Alert, row.Endpoint, err)
		}
		recorded = rows > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return recorded, nil
}

// AcceptAlertPush records that the endpoint of the push of alert to device accepted it at at. A push already accepted
// keeps its time.
func (s *Store) AcceptAlertPush(ctx context.Context, alert, device, endpoint string, at int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.SetAlertPushAccepted(ctx, sqlcgen.SetAlertPushAcceptedParams{
			Accepted: at, Alert: alert, Device: device, Endpoint: endpoint,
		}); err != nil {
			return fmt.Errorf("accept push of alert %s to %s: %w", alert, endpoint, err)
		}
		return nil
	})
}

// AlertPushes returns the pushes of the alert with id, by device and endpoint.
func (s *Store) AlertPushes(ctx context.Context, id string) ([]AlertPushRow, error) {
	rows, err := sqlcgen.New(s.read).ListAlertPushesByAlert(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list pushes of alert %s: %w", id, err)
	}
	out := make([]AlertPushRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, AlertPushRow{
			Alert: row.Alert, Device: row.Device, Endpoint: row.Endpoint, Published: row.Published,
			Accepted: row.Accepted,
		})
	}
	return out, nil
}

// UnacceptedAlertPushes returns the pushes no endpoint has accepted yet, by alert, device and endpoint.
func (s *Store) UnacceptedAlertPushes(ctx context.Context) ([]AlertPushRow, error) {
	rows, err := sqlcgen.New(s.read).ListUnacceptedAlertPushes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list unaccepted alert pushes: %w", err)
	}
	out := make([]AlertPushRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, AlertPushRow{
			Alert: row.Alert, Device: row.Device, Endpoint: row.Endpoint, Published: row.Published,
		})
	}
	return out, nil
}

// Users returns the logins the client inbox knows, in login order.
func (s *Store) Users(ctx context.Context) ([]string, error) {
	logins, err := sqlcgen.New(s.read).ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return append([]string{}, logins...), nil
}

// alertRowOf returns the alert that row, a notice_history row, holds.
func alertRowOf(row sqlcgen.NoticeHistory) AlertRow {
	return AlertRow{
		ID:   row.AlertID,
		User: row.User,
		Key: NoticeHistoryKey{
			Host: row.Host, Pane: row.Pane, Session: row.Session, Epic: row.Epic, Alert: row.Alert,
			Account: row.Account, Design: row.Design, DesignEpic: row.DesignEpic, DesignContract: row.DesignContract,
			DesignQuestion: row.DesignQuestion, DesignStep: row.DesignStep,
		},
		State: row.State, Title: row.Title, Body: row.Body, Block: row.Block, BlockRef: row.BlockRef,
		Message: row.Message, Quiet: row.Quiet, Time: row.Time, Read: row.Read,
		Cleared: row.Cleared, ClearedReason: row.ClearedReason,
	}
}

// nullTime is t as a nullable unix-second column: NULL for 0, which is none.
func nullTime(t int64) sql.NullInt64 {
	return sql.NullInt64{Int64: t, Valid: t != 0}
}
