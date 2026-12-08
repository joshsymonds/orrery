package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrClientMessageTaken is the error BeginClientMessage returns for a message whose carry-out has already begun, so the
// carry-out of a kind that is not carried out twice is not begun again.
var ErrClientMessageTaken = errors.New("store: client message's carry-out has already begun")

// ErrClientMessageSeqTaken is the error StoreClientMessage returns for a message whose device_seq another message of
// the same device holds, so the message is not stored.
var ErrClientMessageSeqTaken = errors.New("store: client message's device_seq is held by another message")

// ClientMessage is a message a device sent, as client_messages holds it. ID, Device, DeviceSeq, Kind, Target, Body and
// Received are what the device sent and when the controller received it. State, StateAt, Code and Reason are its
// receipt: State is sent, delivered or failed, and StateAt is when it entered that state. Work is the id of the
// host_inbox row the message queued, 0 for none. Queued is whether the receipt says the message is queued. Begun is
// whether the carry-out of a kind that is not carried out twice has begun. Told is false while a written change of
// State is not yet queued to the device that sent the message. Result is the marshaled fleet Result of Work once its
// host_inbox item has settled, nil otherwise.
type ClientMessage struct {
	ID        string
	Device    string
	DeviceSeq int64
	Kind      string
	Target    string
	Body      []byte
	Received  int64
	State     string
	StateAt   int64
	Code      string
	Reason    string
	Work      int64
	Queued    bool
	Begun     bool
	Told      bool
	Result    []byte
}

// clientMessageUnbuiltFormat is the error the client message methods return until the epic's task that builds them lands,
// with the name of the method.
const clientMessageUnbuiltFormat = "store: %s is not built yet; a later task of epic client-inbox-sends builds it"

// clientMessageUnbuilt returns the error of the client message method named method.
func clientMessageUnbuilt(method string) error {
	return fmt.Errorf(clientMessageUnbuiltFormat, method)
}

// unbuiltClientMessage returns the zero T and the error of the client message method named method, for a method that
// returns a value as well as its error.
func unbuiltClientMessage[T any](method string) (T, error) {
	var zero T
	return zero, fmt.Errorf(clientMessageUnbuiltFormat, method)
}

// StoreClientMessage stores message, or reads back the stored message with its id, in one write. The bool reports
// whether the id was already stored.
func (s *Store) StoreClientMessage(_ context.Context, _ ClientMessage) (ClientMessage, bool, error) {
	message, err := unbuiltClientMessage[ClientMessage]("StoreClientMessage")
	return message, false, err
}

// ClientMessage returns the stored client message with id.
func (s *Store) ClientMessage(_ context.Context, _ string) (ClientMessage, error) {
	return unbuiltClientMessage[ClientMessage]("ClientMessage")
}

// ClientMessageByWork returns the stored client message that queued host_inbox row work.
func (s *Store) ClientMessageByWork(_ context.Context, _ int64) (ClientMessage, error) {
	return unbuiltClientMessage[ClientMessage]("ClientMessageByWork")
}

// PendingClientMessages returns the stored client messages that are neither delivered nor failed, in stored order.
func (s *Store) PendingClientMessages(_ context.Context) ([]ClientMessage, error) {
	return unbuiltClientMessage[[]ClientMessage]("PendingClientMessages")
}

// UntoldClientMessages returns the stored client messages whose written change of state is not yet queued to their
// devices, in stored order.
func (s *Store) UntoldClientMessages(_ context.Context) ([]ClientMessage, error) {
	return unbuiltClientMessage[[]ClientMessage]("UntoldClientMessages")
}

// BeginClientMessage records that the carry-out of the client message id began at at. It returns ErrClientMessageTaken
// when the carry-out has already begun.
func (s *Store) BeginClientMessage(_ context.Context, _ string, _ int64) error {
	return clientMessageUnbuilt("BeginClientMessage")
}

// ChangeClientMessage records the client message id's change to state, with code and reason, at at, and clears its
// told mark in the same write, so the change waits to be queued to its device.
func (s *Store) ChangeClientMessage(_ context.Context, _, _, _, _ string, _ int64) error {
	return clientMessageUnbuilt("ChangeClientMessage")
}

// ToldClientMessage records that the written change of state of the client message id is queued to its device.
func (s *Store) ToldClientMessage(_ context.Context, _ string) error {
	return clientMessageUnbuilt("ToldClientMessage")
}
