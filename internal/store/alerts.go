package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoAlert is the error for an alert no row holds.
var ErrNoAlert = errors.New("no alert")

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

// alertNotBuilt is the error the alert stubs return until their contract builds them.
func alertNotBuilt(method string) error {
	return fmt.Errorf("store: %s is not built yet", method)
}

// RecordAlert records row as a new alert and reports whether it did. An alert whose id is already stored is not
// recorded again.
func (s *Store) RecordAlert(context.Context, AlertRow) (bool, error) {
	return false, alertNotBuilt("RecordAlert")
}

// Alert returns the alert with id, and ErrNoAlert when none has that id.
func (s *Store) Alert(_ context.Context, id string) (AlertRow, error) {
	return AlertRow{ID: id}, alertNotBuilt("Alert")
}

// OpenAlerts returns the alerts not yet cleared.
func (s *Store) OpenAlerts(context.Context) ([]AlertRow, error) {
	return []AlertRow{}, alertNotBuilt("OpenAlerts")
}

// ClearAlert records the alert with id as cleared at at for reason, and reports whether it changed an open alert.
// ErrNoAlert is returned when no alert has that id.
func (s *Store) ClearAlert(context.Context, string, int64, string) (bool, error) {
	return false, alertNotBuilt("ClearAlert")
}

// AckAlert records a device's ack of an alert, and reports whether it changed the stored ack.
func (s *Store) AckAlert(context.Context, AlertAckRow) (bool, error) {
	return false, alertNotBuilt("AckAlert")
}

// AlertAcks returns the acks of the alert with id, one per device that acked it.
func (s *Store) AlertAcks(context.Context, string) ([]AlertAckRow, error) {
	return []AlertAckRow{}, alertNotBuilt("AlertAcks")
}

// RecordAlertPush records a push of an alert to an endpoint, and reports whether it recorded a new push.
func (s *Store) RecordAlertPush(context.Context, AlertPushRow) (bool, error) {
	return false, alertNotBuilt("RecordAlertPush")
}

// AcceptAlertPush records that the endpoint of the push of alert to device accepted it at at.
func (s *Store) AcceptAlertPush(context.Context, string, string, string, int64) error {
	return alertNotBuilt("AcceptAlertPush")
}

// AlertPushes returns the pushes of the alert with id.
func (s *Store) AlertPushes(context.Context, string) ([]AlertPushRow, error) {
	return []AlertPushRow{}, alertNotBuilt("AlertPushes")
}

// UnacceptedAlertPushes returns the pushes no endpoint has accepted yet.
func (s *Store) UnacceptedAlertPushes(context.Context) ([]AlertPushRow, error) {
	return []AlertPushRow{}, alertNotBuilt("UnacceptedAlertPushes")
}

// Users returns the logins the client inbox knows.
func (s *Store) Users(context.Context) ([]string, error) {
	return []string{}, alertNotBuilt("Users")
}
