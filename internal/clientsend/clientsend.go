// Package clientsend is the sender of Inbox.Send. It stores each ClientMessage a registered device sends in
// client_messages, answers its receipt once stored, carries the messages to each target out in stored order, and queues
// each later change of a receipt to the device that sent it.
package clientsend

import (
	"context"
	"fmt"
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

// clientsendUnbuilt is the error the stubs of this package return until the epic's task that builds them lands.
func clientsendUnbuilt(name string) error {
	return fmt.Errorf("clientsend: %s is not built yet; a later task of epic client-inbox-sends builds it", name)
}

// KindOf returns the kind of message, which is the field its body oneof sets. It is an error for a message with no body.
func KindOf(_ *orreryv1.ClientMessage) (Kind, error) {
	return "", clientsendUnbuilt("KindOf")
}

// TargetOf returns the target message is about: session:<id> for a say and an answer, pane:<host>/<pane> for a send
// text and send keys, epic:<epic_id> for an epic answer, design:<design> for a design answer and a design say, and
// contract:<id> for a contract answer. It is an error for a message with no body.
func TargetOf(_ *orreryv1.ClientMessage) (string, error) {
	return "", clientsendUnbuilt("TargetOf")
}

// Repeatable reports whether a message of kind may be carried out again: true for a say, a send text, a send keys and an
// epic answer, whose paths dedupe by the message's id.
func Repeatable(_ Kind) bool {
	return false
}

// Outcome is how a carry-out of a client message ended. State is delivered, failed with Code and Reason, or sent, in
// which case Work is the id of the host Work that now holds the message.
type Outcome struct {
	State  orreryv1.ReceiptState
	Code   string
	Reason string
	Work   int64
}

// Carrier carries client messages out to their targets.
type Carrier interface {
	// Queued reports whether the target's host holds no open stream as msg is stored. It is false for a target on no host.
	Queued(ctx context.Context, msg store.ClientMessage) (bool, error)
	// Carry carries msg out once through today's path, and returns its Outcome.
	Carry(ctx context.Context, msg store.ClientMessage) Outcome
}

// Store is the store of the client messages the sender keeps. *store.Store satisfies it.
type Store interface {
	// StoreClientMessage stores message, or reads back the stored message with its id, in one write. The bool reports
	// whether the id was already stored.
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
	// BeginClientMessage records that the carry-out of the client message id began at at.
	BeginClientMessage(ctx context.Context, id string, at int64) error
	// ChangeClientMessage records the client message id's change to state, with code and reason, at at.
	ChangeClientMessage(ctx context.Context, id, state, code, reason string, at int64) error
	// ToldClientMessage records that the written change of state of the client message id is queued to its device.
	ToldClientMessage(ctx context.Context, id string) error
}

var _ Store = (*store.Store)(nil)

// Config is what a Sender is built over. Registry and Queue are the client inbox's devices and the items queued for
// them. Now gives the time a change is stored at. Logger logs the sender's work.
type Config struct {
	Store    Store
	Registry clientinbox.Registry
	Queue    clientinbox.Queue
	Carrier  Carrier
	Now      func() time.Time
	Logger   *slog.Logger
}

// Sender is the sender of Inbox.Send. Its methods are safe for concurrent use.
type Sender struct {
	cfg Config
}

var _ clientinbox.Receipts = (*Sender)(nil)

// New returns the Sender of cfg.
func New(cfg Config) *Sender {
	return &Sender{cfg: cfg}
}

// Part returns the part of Inbox.Send: it stores the message its caller sends, answers its receipt, and carries it out.
func (s *Sender) Part() clientinbox.SendPart {
	return func(context.Context, clientinbox.Caller, *orreryv1.InboxSendRequest) (*orreryv1.InboxSendResponse, error) {
		return nil, clientsendUnbuilt("Part")
	}
}

// Start resumes the stored client messages that are neither delivered nor failed, and the stored changes of receipt no
// queue has yet taken.
func (s *Sender) Start(_ context.Context) error {
	return clientsendUnbuilt("Start")
}

// Settled records out, the outcome of the host Work work, which holds a client message.
func (s *Sender) Settled(_ context.Context, _ int64, _ Outcome) error {
	return clientsendUnbuilt("Settled")
}

// Receipt returns the current receipt of the client message id.
func (s *Sender) Receipt(_ context.Context, _ string) (*orreryv1.MessageReceipt, error) {
	return nil, clientsendUnbuilt("Receipt")
}

// Close stops the sender's work. It has no work to stop yet.
func (s *Sender) Close() {}
