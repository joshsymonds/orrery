package clientinbox_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/clientinbox"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// ackWrite is one write a countingStore received: the device it was for, its acks and the time they were stamped with.
type ackWrite struct {
	device string
	acks   []store.ConversationAck
	at     time.Time
}

// countingStore is a clientinbox.ConversationAckStore that keeps each write it receives. It is safe for concurrent use.
type countingStore struct {
	mu     sync.Mutex
	writes []ackWrite
}

var _ clientinbox.ConversationAckStore = (*countingStore)(nil)

// RecordConversationAcks keeps the write.
func (c *countingStore) RecordConversationAcks(
	_ context.Context,
	device string,
	acks []store.ConversationAck,
	at time.Time,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, ackWrite{device: device, acks: acks, at: at})
	return nil
}

// written returns the writes received so far, in order.
func (c *countingStore) written() []ackWrite {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ackWrite(nil), c.writes...)
}

// fakeClock is a clock that tells the time it was made with.
type fakeClock struct {
	now time.Time
}

// Now returns the time the clock was made with.
func (c fakeClock) Now() time.Time {
	return c.now
}

// ackUnix is the unix second the fake clock of the conversation ack tests tells.
const ackUnix = 1700000200

// newAckHandlers returns Handlers whose AckConversations part writes to st at the time of a fake clock that tells
// ackUnix.
func newAckHandlers(st clientinbox.ConversationAckStore) *clientinbox.Handlers {
	clock := fakeClock{now: time.Unix(ackUnix, 0)}
	h := clientinbox.NewHandlers()
	h.SetAckConversations(clientinbox.NewAckConversations(st, clock.Now))
	return h
}

// TestConversationAckCoalesced checks that the acks of one Ack make one write, and that a device's stream of frames
// that sends no Ack makes none.
func TestConversationAckCoalesced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("one Ack naming several conversations makes one write", func(t *testing.T) {
		t.Parallel()
		st := &countingStore{}
		_, inbox := serveClients(t, newAckHandlers(st))

		_, err := inbox.Ack(ctx, withServeHeaders(connect.NewRequest(&vadav1.InboxAckRequest{
			Conversations: []*vadav1.ConversationAck{
				{Session: "vada-1", Transcript: "transcript-1", Seq: 4},
				{Pane: "%3", Host: "host-a", Transcript: "transcript-2", Seq: 9},
				{Session: "vada-2", Transcript: "transcript-3", Seq: 2},
			},
		})))
		if err != nil {
			t.Fatalf("Inbox.Ack = %v, want nil", err)
		}
		want := []ackWrite{{
			device: testDevice,
			at:     time.Unix(ackUnix, 0),
			acks: []store.ConversationAck{
				{Conversation: "session:vada-1", Transcript: "transcript-1", Seq: 4},
				{Conversation: "pane:host-a/%3", Transcript: "transcript-2", Seq: 9},
				{Conversation: "session:vada-2", Transcript: "transcript-3", Seq: 2},
			},
		}}
		if got := st.written(); !reflect.DeepEqual(got, want) {
			t.Errorf("writes = %+v, want %+v", got, want)
		}
	})

	t.Run("a stream of many frames to a device that sends no Ack makes no write", func(t *testing.T) {
		t.Parallel()
		const frames = 500
		st := &countingStore{}
		h := newAckHandlers(st)
		h.SetTake(func(
			_ context.Context,
			_ clientinbox.Caller,
			_ *vadav1.InboxTakeRequest,
			send func(*vadav1.InboxTakeResponse) error,
		) error {
			for seq := int64(1); seq <= frames; seq++ {
				if err := send(&vadav1.InboxTakeResponse{Seq: seq}); err != nil {
					return err
				}
			}
			return nil
		})
		_, inbox := serveClients(t, h)

		items, err := drainServeTake(ctx, inbox, withServeHeaders(connect.NewRequest(&vadav1.InboxTakeRequest{})))
		if err != nil || len(items) != frames {
			t.Fatalf("Inbox.Take = %d items, %v; want %d items", len(items), err, frames)
		}
		if got := st.written(); len(got) != 0 {
			t.Fatalf("writes after %d frames with no Ack = %+v, want none", frames, got)
		}

		// An Ack after the stream makes its one write, so the store is wired and the empty count above is not a
		// store that never counts.
		_, err = inbox.Ack(ctx, withServeHeaders(connect.NewRequest(&vadav1.InboxAckRequest{
			Conversations: []*vadav1.ConversationAck{{Session: "vada-1", Transcript: "transcript-1", Seq: frames}},
		})))
		if err != nil {
			t.Fatalf("Inbox.Ack = %v, want nil", err)
		}
		if got := st.written(); len(got) != 1 {
			t.Fatalf("writes after one Ack = %d, want 1", len(got))
		}
	})
}

// TestConversationAckRefusesWholeCall checks that an Ack whose conversation names both a session and a pane, neither,
// or has an empty transcript is refused as invalid_argument, and that no ack of the call is written, even one that
// names its conversation correctly.
func TestConversationAckRefusesWholeCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		bad  *vadav1.ConversationAck
	}{
		{
			name: "names both a session and a pane",
			bad: &vadav1.ConversationAck{
				Session: "vada-1", Pane: "%3", Host: "host-a", Transcript: "transcript-1", Seq: 4,
			},
		},
		{
			name: "names neither a session nor a pane",
			bad:  &vadav1.ConversationAck{Transcript: "transcript-1", Seq: 4},
		},
		{
			name: "names a pane without its host",
			bad:  &vadav1.ConversationAck{Pane: "%3", Transcript: "transcript-1", Seq: 4},
		},
		{
			name: "has an empty transcript",
			bad:  &vadav1.ConversationAck{Session: "vada-1", Seq: 4},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &countingStore{}
			_, inbox := serveClients(t, newAckHandlers(st))

			valid := &vadav1.ConversationAck{Session: "vada-2", Transcript: "transcript-2", Seq: 4}
			_, err := inbox.Ack(ctx, withServeHeaders(connect.NewRequest(&vadav1.InboxAckRequest{
				Conversations: []*vadav1.ConversationAck{valid, tc.bad},
			})))
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("Inbox.Ack = %v, want code %v", err, connect.CodeInvalidArgument)
			}
			if got := st.written(); len(got) != 0 {
				t.Errorf("writes = %+v, want none", got)
			}
		})
	}
}
