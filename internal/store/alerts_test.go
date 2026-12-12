package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// alertStoreRow returns an alert of id raised at at, for one user, with the content of a notice.
func alertStoreRow(id string, at int64) AlertRow {
	return AlertRow{
		ID: id, User: "josh@example.com", Key: NoticeHistoryKey{Alert: id},
		State: "waiting", Title: "Claude is waiting", Body: "the session has been idle", Block: "step-7",
		BlockRef: "orrery-0123456/epic-one", Message: 42, Quiet: true, Time: at,
	}
}

// recordAlertOK records row and fails the test when the write fails.
func recordAlertOK(t *testing.T, s *Store, row AlertRow) bool {
	t.Helper()
	recorded, err := s.RecordAlert(context.Background(), row)
	if err != nil {
		t.Fatalf("RecordAlert %s: %v", row.ID, err)
	}
	return recorded
}

// alertOK returns the alert of id and fails the test when it is not stored.
func alertOK(t *testing.T, s *Store, id string) AlertRow {
	t.Helper()
	row, err := s.Alert(context.Background(), id)
	if err != nil {
		t.Fatalf("Alert %s: %v", id, err)
	}
	return row
}

func TestAlertStoreRecordOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	row := alertStoreRow("alert-1", 1_700_000_100)
	if !recordAlertOK(t, s, row) {
		t.Fatal("RecordAlert of a new id reported not recorded")
	}
	again := row
	again.Title = "a second title"
	if recordAlertOK(t, s, again) {
		t.Fatal("RecordAlert of a stored id reported recorded")
	}
	if got := alertOK(t, s, "alert-1"); !reflect.DeepEqual(got, row) {
		t.Fatalf("Alert after a repeat = %+v, want the first record %+v", got, row)
	}
	if _, err := s.Alert(ctx, "missing"); !errors.Is(err, ErrNoAlert) {
		t.Fatalf("Alert of an unknown id: %v, want ErrNoAlert", err)
	}
	if open, err := s.OpenAlerts(ctx); err != nil || !reflect.DeepEqual(open, []AlertRow{row}) {
		t.Fatalf("OpenAlerts = %+v, %v, want the one alert", open, err)
	}
}

func TestAlertStoreClearOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	recordAlertOK(t, s, alertStoreRow("alert-1", 1_700_000_200))
	recordAlertOK(t, s, alertStoreRow("alert-2", 1_700_000_100))
	open, err := s.OpenAlerts(ctx)
	if err != nil || len(open) != 2 || open[0].ID != "alert-2" || open[1].ID != "alert-1" {
		t.Fatalf("OpenAlerts = %+v, %v, want alert-2 then alert-1, oldest first", open, err)
	}
	changed, err := s.ClearAlert(ctx, "alert-1", 1_700_000_300, "dismissed")
	if err != nil || !changed {
		t.Fatalf("ClearAlert = %v, %v, want a change", changed, err)
	}
	changed, err = s.ClearAlert(ctx, "alert-1", 1_700_000_400, "seen")
	if err != nil || changed {
		t.Fatalf("ClearAlert of a cleared alert = %v, %v, want no change", changed, err)
	}
	cleared := alertOK(t, s, "alert-1")
	if cleared.Cleared != 1_700_000_300 || cleared.ClearedReason != "dismissed" || cleared.Read {
		t.Fatalf("cleared alert = %+v, want cleared at 1700000300 for dismissed, unread", cleared)
	}
	open, err = s.OpenAlerts(ctx)
	if err != nil || len(open) != 1 || open[0].ID != "alert-2" {
		t.Fatalf("OpenAlerts after a clear = %+v, %v, want only alert-2", open, err)
	}
	changed, err = s.ClearAlert(ctx, "alert-2", 1_700_000_500, "seen")
	if err != nil || !changed {
		t.Fatalf("ClearAlert seen = %v, %v, want a change", changed, err)
	}
	if seen := alertOK(t, s, "alert-2"); seen.Cleared != 1_700_000_500 || seen.ClearedReason != "seen" || !seen.Read {
		t.Fatalf("alert cleared as seen = %+v, want cleared for seen and read", seen)
	}
	if _, err = s.ClearAlert(ctx, "missing", 1_700_000_600, "seen"); !errors.Is(err, ErrNoAlert) {
		t.Fatalf("ClearAlert of an unknown id: %v, want ErrNoAlert", err)
	}
}

func TestAlertStoreAcksKeepEarliest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	recordAlertOK(t, s, alertStoreRow("alert-1", 1_700_000_100))
	ack := func(device string, delivered, seen int64) bool {
		t.Helper()
		changed, err := s.AckAlert(ctx, AlertAckRow{Alert: "alert-1", Device: device, Delivered: delivered, Seen: seen})
		if err != nil {
			t.Fatalf("AckAlert %s: %v", device, err)
		}
		return changed
	}
	if !ack("device-a", 1_700_000_110, 0) {
		t.Fatal("first ack of device-a reported unchanged")
	}
	if !ack("device-a", 1_700_000_090, 1_700_000_120) {
		t.Fatal("an earlier delivered and a first seen reported unchanged")
	}
	if ack("device-a", 1_700_000_090, 1_700_000_120) {
		t.Fatal("a repeat of the same ack reported changed")
	}
	if ack("device-a", 1_700_000_095, 1_700_000_130) {
		t.Fatal("later delivered and seen times reported changed")
	}
	if !ack("device-b", 0, 1_700_000_200) {
		t.Fatal("first ack of device-b reported unchanged")
	}
	acks, err := s.AlertAcks(ctx, "alert-1")
	if err != nil {
		t.Fatalf("AlertAcks: %v", err)
	}
	want := []AlertAckRow{
		{Alert: "alert-1", Device: "device-a", Delivered: 1_700_000_090, Seen: 1_700_000_120},
		{Alert: "alert-1", Device: "device-b", Delivered: 0, Seen: 1_700_000_200},
	}
	if !reflect.DeepEqual(acks, want) {
		t.Fatalf("AlertAcks = %+v, want %+v", acks, want)
	}
}

func TestAlertStorePushOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	push := func(device, endpoint string, published int64) bool {
		t.Helper()
		recorded, err := s.RecordAlertPush(ctx, AlertPushRow{
			Alert: "alert-1", Device: device, Endpoint: endpoint, Published: published,
		})
		if err != nil {
			t.Fatalf("RecordAlertPush %s %s: %v", device, endpoint, err)
		}
		return recorded
	}
	if !push("device-a", "endpoint-a", 1_700_000_100) {
		t.Fatal("first push to device-a's endpoint-a reported not recorded")
	}
	if push("device-a", "endpoint-a", 1_700_000_150) {
		t.Fatal("a repeat push to device-a's endpoint-a reported recorded")
	}
	push("device-a", "endpoint-b", 1_700_000_100)
	push("device-b", "endpoint-c", 1_700_000_100)
	if err := s.AcceptAlertPush(ctx, "alert-1", "device-a", "endpoint-a", 1_700_000_200); err != nil {
		t.Fatalf("AcceptAlertPush: %v", err)
	}
	if err := s.AcceptAlertPush(ctx, "alert-1", "device-a", "endpoint-a", 1_700_000_300); err != nil {
		t.Fatalf("AcceptAlertPush again: %v", err)
	}
	pushes, err := s.AlertPushes(ctx, "alert-1")
	if err != nil {
		t.Fatalf("AlertPushes: %v", err)
	}
	wantPushes := []AlertPushRow{
		{
			Alert:     "alert-1",
			Device:    "device-a",
			Endpoint:  "endpoint-a",
			Published: 1_700_000_100,
			Accepted:  1_700_000_200,
		},
		{Alert: "alert-1", Device: "device-a", Endpoint: "endpoint-b", Published: 1_700_000_100},
		{Alert: "alert-1", Device: "device-b", Endpoint: "endpoint-c", Published: 1_700_000_100},
	}
	if !reflect.DeepEqual(pushes, wantPushes) {
		t.Fatalf("AlertPushes = %+v, want %+v", pushes, wantPushes)
	}
	unaccepted, err := s.UnacceptedAlertPushes(ctx)
	if err != nil {
		t.Fatalf("UnacceptedAlertPushes: %v", err)
	}
	wantUnaccepted := []AlertPushRow{
		{Alert: "alert-1", Device: "device-a", Endpoint: "endpoint-b", Published: 1_700_000_100},
		{Alert: "alert-1", Device: "device-b", Endpoint: "endpoint-c", Published: 1_700_000_100},
	}
	if !reflect.DeepEqual(unaccepted, wantUnaccepted) {
		t.Fatalf("UnacceptedAlertPushes = %+v, want %+v", unaccepted, wantUnaccepted)
	}
}

func TestAlertStoreUsers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if users, err := s.Users(ctx); err != nil || len(users) != 0 {
		t.Fatalf("Users of an empty inbox = %v, %v, want none", users, err)
	}
	for i, login := range []string{"zoe@example.com", "amy@example.com"} {
		if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
			return queries.InsertUser(ctx, sqlcgen.InsertUserParams{Login: login, Created: int64(i + 1)})
		}); err != nil {
			t.Fatalf("InsertUser %s: %v", login, err)
		}
	}
	users, err := s.Users(ctx)
	if err != nil {
		t.Fatalf("Users: %v", err)
	}
	if want := []string{"amy@example.com", "zoe@example.com"}; !reflect.DeepEqual(users, want) {
		t.Fatalf("Users = %v, want %v", users, want)
	}
}

func TestAlertStoreNoticeAlertID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	notice := NoticeRow{
		ID: 1, Pane: "%3", Session: "session-a", State: "waiting", Time: 1_700_000_100, AlertID: "alert-1",
	}
	if err := s.PutNotice(ctx, notice); err != nil {
		t.Fatalf("PutNotice: %v", err)
	}
	notices, err := s.Notices(ctx)
	if err != nil || len(notices) != 1 || notices[0].AlertID != "alert-1" {
		t.Fatalf("Notices after a put = %+v, %v, want alert id alert-1", notices, err)
	}
	notice.State = "idle"
	if err = s.PutNotice(ctx, notice); err != nil {
		t.Fatalf("PutNotice again: %v", err)
	}
	notices, err = s.Notices(ctx)
	if err != nil || len(notices) != 1 || notices[0].AlertID != "alert-1" || notices[0].State != "idle" {
		t.Fatalf("Notices after a second put = %+v, %v, want state idle and alert id alert-1", notices, err)
	}
}

func TestAlertStoreNewestOfKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	key := NoticeHistoryKey{Alert: "queue warden on box"}
	if _, err := s.NewestAlert(ctx, key); !errors.Is(err, ErrNoAlert) {
		t.Fatalf("NewestAlert of a key with no alert: %v, want ErrNoAlert", err)
	}
	older := alertStoreRow("alert-1", 1_700_000_200)
	older.Key = key
	newer := alertStoreRow("alert-2", 1_700_000_100)
	newer.Key = key
	other := alertStoreRow("alert-3", 1_700_000_300)
	for _, row := range []AlertRow{older, newer, other} {
		recordAlertOK(t, s, row)
	}
	// The newest is the last recorded, whatever its time says, and a clear does not change which it is.
	if _, err := s.ClearAlert(ctx, "alert-2", 1_700_000_400, "seen"); err != nil {
		t.Fatalf("ClearAlert: %v", err)
	}
	got, err := s.NewestAlert(ctx, key)
	if err != nil || got.ID != "alert-2" || got.ClearedReason != "seen" {
		t.Fatalf("NewestAlert = %+v, %v, want alert-2, cleared as seen", got, err)
	}
}

func TestAlertStoreChangeBody(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	row := alertStoreRow("alert-1", 1_700_000_100)
	recordAlertOK(t, s, row)
	if _, err := s.ChangeAlertBody(ctx, "missing", "new words"); !errors.Is(err, ErrNoAlert) {
		t.Fatalf("ChangeAlertBody of an unknown id: %v, want ErrNoAlert", err)
	}
	want := row
	want.Body = "new words"
	changed, err := s.ChangeAlertBody(ctx, "alert-1", "new words")
	if err != nil || !reflect.DeepEqual(changed, want) {
		t.Fatalf("ChangeAlertBody = %+v, %v, want the alert with the new body %+v", changed, err, want)
	}
	if got := alertOK(t, s, "alert-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Alert after the change = %+v, want %+v", got, want)
	}
	if _, err = s.ClearAlert(ctx, "alert-1", 1_700_000_200, "dismissed"); err != nil {
		t.Fatalf("ClearAlert: %v", err)
	}
	changed, err = s.ChangeAlertBody(ctx, "alert-1", "later words")
	if err != nil || changed.Body != "later words" || changed.Cleared != 1_700_000_200 ||
		changed.ClearedReason != "dismissed" {
		t.Fatalf("ChangeAlertBody of a cleared alert = %+v, %v, want the new body and the clear kept", changed, err)
	}
}
