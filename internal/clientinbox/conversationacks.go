package clientinbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ConversationAckStore is the store a device's acks of its place in conversations are written to. *store.Store
// satisfies it.
type ConversationAckStore interface {
	// RecordConversationAcks writes acks of device in one write, as store.Store.RecordConversationAcks does.
	RecordConversationAcks(ctx context.Context, device string, acks []store.ConversationAck, at time.Time) error
}

var _ ConversationAckStore = (*store.Store)(nil)

// NewAckConversations returns the AckConversations part that writes the acks of one call to st in one write, stamped
// with the time now returns. An ack names its conversation as session:<session> when session alone names it, and as
// pane:<host>/<pane> when pane and host do. An ack that names both a session and a pane, or neither, or that has an
// empty transcript, refuses the whole call with invalid_argument, and the part writes nothing.
func NewAckConversations(st ConversationAckStore, now func() time.Time) AckConversations {
	return func(ctx context.Context, caller Caller, acks []*orreryv1.ConversationAck) error {
		named := make([]store.ConversationAck, 0, len(acks))
		for i, ack := range acks {
			conversation, err := conversationOf(ack)
			if err != nil {
				return connect.NewError(
					connect.CodeInvalidArgument,
					fmt.Errorf("clientinbox: conversation ack %d: %w", i, err),
				)
			}
			named = append(named, store.ConversationAck{
				Conversation: conversation,
				Transcript:   ack.GetTranscript(),
				Seq:          ack.GetSeq(),
			})
		}
		return st.RecordConversationAcks(ctx, caller.Device, named, now())
	}
}

// conversationOf returns the key of the conversation ack names, and an error when it names both a session and a pane,
// neither of them whole, or it has no transcript.
func conversationOf(ack *orreryv1.ConversationAck) (string, error) {
	session, pane, host := ack.GetSession(), ack.GetPane(), ack.GetHost()
	var conversation string
	switch {
	case session != "" && (pane != "" || host != ""):
		return "", errors.New("names both a session and a pane")
	case session != "":
		conversation = "session:" + session
	case pane != "" && host != "":
		conversation = "pane:" + host + "/" + pane
	default:
		return "", errors.New("names neither a session nor a pane with its host")
	}
	if ack.GetTranscript() == "" {
		return "", errors.New("has no transcript")
	}
	return conversation, nil
}
