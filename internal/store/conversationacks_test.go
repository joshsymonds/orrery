package store_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// storedConversationAck reads the seq and at of the conversation ack row of device, conversation and transcript, and
// fails the test when there is none.
func storedConversationAck(t *testing.T, raw *sql.DB, device, conversation, transcript string) (seq, at int64) {
	t.Helper()
	err := raw.QueryRow(
		`SELECT seq, at FROM conversation_acks WHERE device = $1 AND conversation = $2 AND transcript = $3`,
		device, conversation, transcript,
	).Scan(&seq, &at)
	if err != nil {
		t.Fatalf("read conversation ack of %s %s %s: %v", device, conversation, transcript, err)
	}
	return seq, at
}

// TestConversationAckCoalescedNeverOlder checks RecordConversationAcks on a real store: a call's acks keep the higher
// seq of each row, so an older position, in the same call or a later one, never replaces a newer one, and the row's at
// moves only when its seq does.
func TestConversationAckCoalescedNeverOlder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, raw := openClientMessageStore(t)
	const device, conversation, transcript = "device-1", "pane:host-a/%3", "transcript-1"
	// The times are fixed instants, so each row's at is the one its call was given.
	first := time.Unix(1700000100, 0)
	later := first.Add(time.Minute)
	latest := later.Add(time.Minute)
	record := func(at time.Time, acks ...int64) {
		t.Helper()
		batch := make([]store.ConversationAck, 0, len(acks))
		for _, seq := range acks {
			batch = append(batch, store.ConversationAck{Conversation: conversation, Transcript: transcript, Seq: seq})
		}
		if err := s.RecordConversationAcks(ctx, device, batch, at); err != nil {
			t.Fatalf("RecordConversationAcks at %d: %v", at.Unix(), err)
		}
	}
	assertStored := func(wantSeq int64, wantAt time.Time) {
		t.Helper()
		seq, at := storedConversationAck(t, raw, device, conversation, transcript)
		if seq != wantSeq || at != wantAt.Unix() {
			t.Fatalf("stored ack = seq %d at %d, want seq %d at %d", seq, at, wantSeq, wantAt.Unix())
		}
	}

	// One call with an older seq after a newer one stores the newer seq, at the call's time.
	record(first, 4, 12, 7)
	assertStored(12, first)

	// A later call with an older seq leaves the newer position and its at in place.
	record(later, 7)
	assertStored(12, first)

	// A later call with the same seq does not move the row, so its at stays.
	record(later, 12)
	assertStored(12, first)

	// A later call with a newer seq moves the row, and its at becomes that call's time.
	record(latest, 15)
	assertStored(15, latest)
}
