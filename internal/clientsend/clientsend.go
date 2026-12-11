// Package clientsend is the sender of Inbox.Send. It stores each ClientMessage a registered device sends in
// client_messages, answers its receipt once stored, carries the messages to each target out in stored order, and queues
// each later change of a receipt to the device that sent it.
package clientsend

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Kind is the kind of a client message: the field of ClientMessage's body oneof it sets, as client_messages.kind holds
// it.
type Kind string

// The kinds of client message, one for each field of ClientMessage's body oneof.
const (
	// KindSay is a say, as the Control service's Say takes it.
	KindSay Kind = "say"
	// KindAnswer is an answer, as the Control service's Answer takes it.
	KindAnswer Kind = "answer"
	// KindSendText is a text sent to a pane, as the Panes service's SendText takes it.
	KindSendText Kind = "send_text"
	// KindSendKeys is keys sent to a pane, as the Panes service's SendKeys takes it.
	KindSendKeys Kind = "send_keys"
	// KindEpicAnswer is an epic answer, as the Epics service's Answer takes it.
	KindEpicAnswer Kind = "epic_answer"
	// KindDesignAnswer is a design answer, as the Designs service's Answer takes it.
	KindDesignAnswer Kind = "design_answer"
	// KindDesignSay is a design say, as the Designs service's Say takes it.
	KindDesignSay Kind = "design_say"
	// KindContractAnswer is a contract answer, as the Contracts service's Answer takes it.
	KindContractAnswer Kind = "contract_answer"
)

// errNoBody is the error for a message whose body oneof sets no field.
var errNoBody = errors.New("the message has no body")

// SessionTarget returns the target of the client messages about the session id, session:<id>. It is the one place that
// target is built: bodyOf stores a say and an answer under it, and the read of a session's say messages is given it.
func SessionTarget(id string) string {
	return "session:" + id
}

// bodyOf returns the kind of msg's body and the target it is about, or errNoBody for a message with no body.
func bodyOf(msg *orreryv1.ClientMessage) (Kind, string, error) {
	switch body := msg.GetBody().(type) {
	case *orreryv1.ClientMessage_Say:
		return KindSay, SessionTarget(body.Say.GetId()), nil
	case *orreryv1.ClientMessage_Answer:
		return KindAnswer, SessionTarget(body.Answer.GetId()), nil
	case *orreryv1.ClientMessage_SendText:
		return KindSendText, "pane:" + body.SendText.GetHost() + "/" + body.SendText.GetPane(), nil
	case *orreryv1.ClientMessage_SendKeys:
		return KindSendKeys, "pane:" + body.SendKeys.GetHost() + "/" + body.SendKeys.GetPane(), nil
	case *orreryv1.ClientMessage_EpicAnswer:
		return KindEpicAnswer, "epic:" + body.EpicAnswer.GetEpicId(), nil
	case *orreryv1.ClientMessage_DesignAnswer:
		return KindDesignAnswer, "design:" + body.DesignAnswer.GetDesign(), nil
	case *orreryv1.ClientMessage_DesignSay:
		return KindDesignSay, "design:" + body.DesignSay.GetDesign(), nil
	case *orreryv1.ClientMessage_ContractAnswer:
		return KindContractAnswer, "contract:" + body.ContractAnswer.GetId(), nil
	default:
		return "", "", errNoBody
	}
}

// KindOf returns the kind of message, which is the field its body oneof sets. It is an error for a message with no
// body.
func KindOf(msg *orreryv1.ClientMessage) (Kind, error) {
	kind, _, err := bodyOf(msg)
	return kind, err
}

// TargetOf returns the target message is about: session:<id> for a say and an answer, pane:<host>/<pane> for a send
// text and send keys, epic:<epic_id> for an epic answer, design:<design> for a design answer and a design say, and
// contract:<id> for a contract answer. It is an error for a message with no body.
func TargetOf(msg *orreryv1.ClientMessage) (string, error) {
	_, target, err := bodyOf(msg)
	return target, err
}

// Repeatable reports whether a message of kind may be carried out again: true for a say, a send text, a send keys and
// an epic answer, whose paths dedupe by the message's id.
func Repeatable(kind Kind) bool {
	switch kind {
	case KindSay, KindSendText, KindSendKeys, KindEpicAnswer:
		return true
	default:
		return false
	}
}

// Outcome is how a carry-out of a client message ended. State is delivered, failed with Code and Reason, or sent, in
// which case Work is the id of the host Work that now holds the message. An Outcome whose State is neither delivered
// nor failed changes nothing.
type Outcome struct {
	State  orreryv1.ReceiptState
	Code   string
	Reason string
	Work   int64
}

// Carrier carries client messages out to their targets.
type Carrier interface {
	// Queued reports whether the target's host holds no open stream as msg is stored. It is false for a target on
	// no host. msg's Body is the ClientMessage the device sent, marshaled.
	Queued(ctx context.Context, msg store.ClientMessage) (bool, error)
	// Carry carries msg out once through today's path, and returns its Outcome. A Carry of a pane message queues its
	// Work and sets the message's work, which is how a sent Outcome with Work is recorded.
	Carry(ctx context.Context, msg store.ClientMessage) Outcome
}

// Store is the store of the client messages the sender keeps. *store.Store satisfies it.
type Store interface {
	// StoreClientMessage stores message, or reads back the stored message with its id, in one write. The bool reports
	// whether the id was already stored under message's device. It returns an error matching
	// store.ErrClientMessageTaken when another device stored message's id, or another message of message's device
	// holds its device_seq, and then stores nothing.
	StoreClientMessage(ctx context.Context, message store.ClientMessage) (store.ClientMessage, bool, error)
	// ClientMessage returns the stored client message with id.
	ClientMessage(ctx context.Context, id string) (store.ClientMessage, error)
	// ClientMessageByWork returns the stored client message that queued host_inbox row work.
	ClientMessageByWork(ctx context.Context, work int64) (store.ClientMessage, error)
	// PendingClientMessages returns the stored client messages that are neither delivered nor failed, in stored order.
	PendingClientMessages(ctx context.Context) ([]store.ClientMessage, error)
	// UntoldClientMessages returns the stored client messages whose written change of state is not yet queued to their
	// devices, in stored order.
	UntoldClientMessages(ctx context.Context) ([]store.ClientMessage, error)
	// BeginClientMessage records that the carry-out of the client message id began at at. It returns
	// store.ErrClientMessageTaken when the carry-out already began.
	BeginClientMessage(ctx context.Context, id string, at int64) error
	// ChangeClientMessage records the client message id's change to state, with code and reason, at at.
	ChangeClientMessage(ctx context.Context, id, state, code, reason string, at int64) error
	// ToldClientMessage records that the written change of state of the client message id is queued to its device.
	ToldClientMessage(ctx context.Context, id string) error
}

var _ Store = (*store.Store)(nil)

// Config is what a Sender is built over. Store keeps the messages, Registry knows the devices, and Queue holds the
// items queued for them. Carrier carries the messages out. Now gives the time a change is stored at, and Logger logs
// the sender's work. A nil Now is time.Now, and a nil Logger is slog.Default().
type Config struct {
	Store    Store
	Registry clientinbox.Registry
	Queue    clientinbox.Queue
	Carrier  Carrier
	Now      func() time.Time
	Logger   *slog.Logger
}
