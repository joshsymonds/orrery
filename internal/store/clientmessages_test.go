package store_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// openClientMessageStore returns a migrated store at a fresh path, and a raw handle to the same file for the test's own
// reads and writes. The store is closed when the test ends.
func openClientMessageStore(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	store.SeedMigrated(t, path)
	s, err := store.Open(ctx, path, store.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	raw := pgtest.Admin(t, path)
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	return s, raw
}

// countClientMessageWrites makes raw record each row the store writes to client_messages, by triggers that log each
// insert and update of the table in client_message_writes. It returns a function that reports how many rows have been
// written so far.
func countClientMessageWrites(t *testing.T, raw *sql.DB) func() int {
	t.Helper()
	for _, stmt := range []string{
		`CREATE TABLE client_message_writes (id TEXT NOT NULL)`,
		`CREATE FUNCTION record_client_write() RETURNS trigger LANGUAGE plpgsql AS $$
   BEGIN INSERT INTO client_message_writes (id) VALUES (NEW.id); RETURN NEW; END $$`,
		`CREATE TRIGGER client_message_changed AFTER INSERT OR UPDATE ON client_messages
   FOR EACH ROW EXECUTE FUNCTION record_client_write()`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("exec %s: %v", stmt, err)
		}
	}
	return func() int {
		t.Helper()
		var n int
		if err := raw.QueryRow(`SELECT count(*) FROM client_message_writes`).Scan(&n); err != nil {
			t.Fatalf("count client message writes: %v", err)
		}
		return n
	}
}

// sentClientMessage returns a say that device-a sent to session-a as its device_seq seq, named id, received and sent
// at the same second, queued and not yet told of any change.
func sentClientMessage(id string, seq int64) store.ClientMessage {
	return store.ClientMessage{
		ID: id, Device: "device-a", DeviceSeq: seq, Kind: "say", Target: "session:session-a",
		Body: []byte(`{"say":{"text":"continue"}}`), Received: 1700000000, State: "sent", StateAt: 1700000000,
		Queued: true, Told: true,
	}
}

// clientMessageIDs returns the ids of messages, in order.
func clientMessageIDs(messages []store.ClientMessage) []string {
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	return ids
}

// TestClientMessageStore checks the client message methods of the store: storing a message and reading it back, the
// repeat and the refusals of an id, the pending and untold lists, the state change and its told mark, the begun mark,
// and finding a message by its work item. Each subtest opens its own store and counts the rows the store writes to
// client_messages, never the time a call takes.
func TestClientMessageStore(t *testing.T) {
	t.Parallel()

	t.Run("stores a message and reads it back with its device, kind, target, body and queued mark", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		writes := countClientMessageWrites(t, raw)
		msg := sentClientMessage("message-a", 1)

		got, found, err := s.StoreClientMessage(ctx, msg)
		if err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}
		if found {
			t.Errorf("StoreClientMessage found = true for a new id, want false")
		}
		if !reflect.DeepEqual(got, msg) {
			t.Errorf("StoreClientMessage = %+v, want %+v", got, msg)
		}
		if n := writes(); n != 1 {
			t.Errorf("rows written by StoreClientMessage = %d, want 1", n)
		}

		read, err := s.ClientMessage(ctx, "message-a")
		if err != nil {
			t.Fatalf("ClientMessage: %v", err)
		}
		if !reflect.DeepEqual(read, msg) {
			t.Errorf("ClientMessage = %+v, want %+v", read, msg)
		}
	})

	t.Run("a repeat of a stored id from its device answers the stored row with no second write", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		writes := countClientMessageWrites(t, raw)
		msg := sentClientMessage("message-a", 1)
		if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}
		before := writes()

		repeat := msg
		repeat.State = "delivered"
		repeat.Body = []byte(`{"say":{"text":"changed"}}`)
		got, found, err := s.StoreClientMessage(ctx, repeat)
		if err != nil {
			t.Fatalf("StoreClientMessage repeat: %v", err)
		}
		if !found {
			t.Errorf("StoreClientMessage repeat found = false, want true")
		}
		if !reflect.DeepEqual(got, msg) {
			t.Errorf("StoreClientMessage repeat = %+v, want the stored row %+v", got, msg)
		}
		if after := writes(); after != before {
			t.Errorf("rows written by the repeat = %d, want 0", after-before)
		}
	})

	t.Run("an id of another device is refused with ErrClientMessageTaken and nothing is written", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		writes := countClientMessageWrites(t, raw)
		msg := sentClientMessage("message-a", 1)
		if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}
		before := writes()

		other := sentClientMessage("message-a", 1)
		other.Device = "device-b"
		if _, _, err := s.StoreClientMessage(ctx, other); !errors.Is(err, store.ErrClientMessageTaken) {
			t.Fatalf("StoreClientMessage of another device's id: err = %v, want ErrClientMessageTaken", err)
		}
		if after := writes(); after != before {
			t.Errorf("rows written by the refused store = %d, want 0", after-before)
		}
		read, err := s.ClientMessage(ctx, "message-a")
		if err != nil {
			t.Fatalf("ClientMessage: %v", err)
		}
		if !reflect.DeepEqual(read, msg) {
			t.Errorf("ClientMessage after the refusal = %+v, want the stored %+v", read, msg)
		}
	})

	t.Run("a reused device_seq under another id is refused with ErrClientMessageTaken", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		writes := countClientMessageWrites(t, raw)
		if _, _, err := s.StoreClientMessage(ctx, sentClientMessage("message-a", 1)); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}
		before := writes()

		reused := sentClientMessage("message-b", 1)
		if _, _, err := s.StoreClientMessage(ctx, reused); !errors.Is(err, store.ErrClientMessageTaken) {
			t.Fatalf("StoreClientMessage with a reused device_seq: err = %v, want ErrClientMessageTaken", err)
		}
		if after := writes(); after != before {
			t.Errorf("rows written by the refused store = %d, want 0", after-before)
		}
		if _, err := s.ClientMessage(ctx, "message-b"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ClientMessage of the refused id: err = %v, want one that matches sql.ErrNoRows", err)
		}

		otherDevice := sentClientMessage("message-c", 1)
		otherDevice.Device = "device-b"
		if _, found, err := s.StoreClientMessage(ctx, otherDevice); err != nil || found {
			t.Errorf("StoreClientMessage of device-b's seq 1 = found %v, err %v; want a new message", found, err)
		}
	})

	t.Run("pending messages are listed in stored order, without the delivered and failed ones", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openClientMessageStore(t)
		// The ids are not in sorted order, so the list is in stored order, not id order.
		for _, msg := range []store.ClientMessage{
			sentClientMessage("message-z", 1),
			sentClientMessage("message-y", 2),
			sentClientMessage("message-a", 3),
		} {
			if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
				t.Fatalf("StoreClientMessage %s: %v", msg.ID, err)
			}
		}
		if err := s.ChangeClientMessage(ctx, "message-y", "delivered", "", "", 1700000010); err != nil {
			t.Fatalf("ChangeClientMessage: %v", err)
		}

		pending, err := s.PendingClientMessages(ctx)
		if err != nil {
			t.Fatalf("PendingClientMessages: %v", err)
		}
		if got, want := clientMessageIDs(pending), []string{"message-z", "message-a"}; !reflect.DeepEqual(got, want) {
			t.Errorf("PendingClientMessages ids = %v, want %v", got, want)
		}
	})

	t.Run("a change of state clears told, and telling the device sets it", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		writes := countClientMessageWrites(t, raw)
		msg := sentClientMessage("message-a", 1)
		if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}
		before := writes()

		if err := s.ChangeClientMessage(ctx, "message-a", "failed", "Unavailable", "the host is not connected",
			1700000020); err != nil {
			t.Fatalf("ChangeClientMessage: %v", err)
		}
		if n := writes() - before; n != 1 {
			t.Errorf("rows written by ChangeClientMessage = %d, want 1", n)
		}
		changed := msg
		changed.State = "failed"
		changed.Code = "Unavailable"
		changed.Reason = "the host is not connected"
		changed.StateAt = 1700000020
		changed.Told = false
		read, err := s.ClientMessage(ctx, "message-a")
		if err != nil {
			t.Fatalf("ClientMessage: %v", err)
		}
		if !reflect.DeepEqual(read, changed) {
			t.Errorf("ClientMessage after the change = %+v, want %+v", read, changed)
		}
		untold, err := s.UntoldClientMessages(ctx)
		if err != nil {
			t.Fatalf("UntoldClientMessages: %v", err)
		}
		if got, want := clientMessageIDs(untold), []string{"message-a"}; !reflect.DeepEqual(got, want) {
			t.Errorf("UntoldClientMessages after the change = %v, want %v", got, want)
		}

		before = writes()
		if err := s.ToldClientMessage(ctx, "message-a"); err != nil {
			t.Fatalf("ToldClientMessage: %v", err)
		}
		if n := writes() - before; n != 1 {
			t.Errorf("rows written by ToldClientMessage = %d, want 1", n)
		}
		told, err := s.ClientMessage(ctx, "message-a")
		if err != nil {
			t.Fatalf("ClientMessage after told: %v", err)
		}
		if !told.Told {
			t.Errorf("ClientMessage after ToldClientMessage: Told = false, want true")
		}
		untold, err = s.UntoldClientMessages(ctx)
		if err != nil {
			t.Fatalf("UntoldClientMessages after told: %v", err)
		}
		if len(untold) != 0 {
			t.Errorf("UntoldClientMessages after told = %v, want none", clientMessageIDs(untold))
		}
	})

	t.Run("begin sets the begun mark once, and a second begin is refused", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, raw := openClientMessageStore(t)
		if _, _, err := s.StoreClientMessage(ctx, sentClientMessage("message-a", 1)); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}

		if err := s.BeginClientMessage(ctx, "message-a", 1700000030); err != nil {
			t.Fatalf("BeginClientMessage: %v", err)
		}
		begun, err := s.ClientMessage(ctx, "message-a")
		if err != nil {
			t.Fatalf("ClientMessage: %v", err)
		}
		if !begun.Begun {
			t.Errorf("ClientMessage after BeginClientMessage: Begun = false, want true")
		}
		var begunAt int64
		if err := raw.QueryRowContext(ctx, `SELECT begun FROM client_messages WHERE id = $1`, "message-a").
			Scan(&begunAt); err != nil {
			t.Fatalf("read begun column: %v", err)
		}
		if begunAt != 1700000030 {
			t.Errorf("begun column = %d, want 1700000030", begunAt)
		}
		if err := s.BeginClientMessage(ctx, "message-a", 1700000040); !errors.Is(err, store.ErrClientMessageTaken) {
			t.Errorf("second BeginClientMessage: err = %v, want ErrClientMessageTaken", err)
		}
	})

	t.Run("a message is found by its work item, with the work's settled Result", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openClientMessageStore(t)
		work, err := s.QueueWork(ctx, "host-a", fleetv1.WorkKind_WORK_KIND_SEND_TEXT, []byte("work"),
			time.Unix(1700000040, 0))
		if err != nil {
			t.Fatalf("QueueWork: %v", err)
		}
		msg := sentClientMessage("message-a", 1)
		msg.Work = work
		if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
			t.Fatalf("StoreClientMessage: %v", err)
		}

		unsettled, err := s.ClientMessageByWork(ctx, work)
		if err != nil {
			t.Fatalf("ClientMessageByWork before settle: %v", err)
		}
		if !reflect.DeepEqual(unsettled, msg) {
			t.Errorf("ClientMessageByWork before settle = %+v, want %+v", unsettled, msg)
		}

		if _, err := s.SettleWork(ctx, "host-a", work, []byte("result"), time.Unix(1700000041, 0)); err != nil {
			t.Fatalf("SettleWork: %v", err)
		}
		settled := msg
		settled.Result = []byte("result")
		byWork, err := s.ClientMessageByWork(ctx, work)
		if err != nil {
			t.Fatalf("ClientMessageByWork after settle: %v", err)
		}
		if !reflect.DeepEqual(byWork, settled) {
			t.Errorf("ClientMessageByWork after settle = %+v, want %+v", byWork, settled)
		}
		pending, err := s.PendingClientMessages(ctx)
		if err != nil {
			t.Fatalf("PendingClientMessages: %v", err)
		}
		if len(pending) != 1 || !reflect.DeepEqual(pending[0], settled) {
			t.Errorf("PendingClientMessages after settle = %+v, want [%+v]", pending, settled)
		}
	})

	t.Run("a missing id is an error that matches sql.ErrNoRows", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openClientMessageStore(t)
		if _, err := s.ClientMessage(ctx, "message-missing"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ClientMessage: err = %v, want one that matches sql.ErrNoRows", err)
		}
		if _, err := s.ClientMessageByWork(ctx, 999); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ClientMessageByWork: err = %v, want one that matches sql.ErrNoRows", err)
		}
		if err := s.BeginClientMessage(ctx, "message-missing", 1700000050); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("BeginClientMessage: err = %v, want one that matches sql.ErrNoRows", err)
		}
		err := s.ChangeClientMessage(ctx, "message-missing", "failed", "", "", 1700000050)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ChangeClientMessage: err = %v, want one that matches sql.ErrNoRows", err)
		}
		if err := s.ToldClientMessage(ctx, "message-missing"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ToldClientMessage: err = %v, want one that matches sql.ErrNoRows", err)
		}
	})
}
