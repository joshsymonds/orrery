package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ConversationAck is one device's ack of a conversation's transcript: Seq is the seq of the last conversation item the
// device read in Transcript. Conversation names the conversation, as session:<session> or pane:<host>/<pane>.
type ConversationAck struct {
	Conversation string
	Transcript   string
	Seq          int64
}

// RecordConversationAcks writes acks, the acks of device, in one write. Each ack keeps its row per (device,
// conversation, transcript): the row takes the ack's seq only when that seq is higher than the one it holds, so an
// older position never replaces a newer one. The row's at becomes at when its seq moves, and keeps its value when it
// does not.
func (s *Store) RecordConversationAcks(ctx context.Context, device string, acks []ConversationAck, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		for _, ack := range acks {
			if err := queries.UpsertConversationAck(ctx, sqlcgen.UpsertConversationAckParams{
				Device: device, Conversation: ack.Conversation, Transcript: ack.Transcript, Seq: ack.Seq, At: at.Unix(),
			}); err != nil {
				return fmt.Errorf("record conversation ack of %s: %w", ack.Conversation, err)
			}
		}
		return nil
	})
}
