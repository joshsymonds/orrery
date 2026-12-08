package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrClientMessageTaken is the error a client message method returns for a message whose id or device sequence number
// is already taken: StoreClientMessage refuses an id stored under another device and a device_seq the device already
// used under another id, and BeginClientMessage refuses a carry-out that has already begun.
var ErrClientMessageTaken = errors.New("store: client message is already taken")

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

// StoreClientMessage stores message in one write, and returns the stored row with false. The stored row takes message's
// device, device_seq, kind, target, body, received, state, state_at, code, reason, work, queued and told as given. Its
// begun mark is NULL, since a new message's carry-out has not begun and BeginClientMessage sets the mark, and Result is
// the settled Result of its work item, if it has one. When the id of message is already stored under the same device,
// it writes nothing and returns the stored row with true. An id stored under another device, or a device_seq the device
// already used under another id, returns ErrClientMessageTaken and writes nothing.
func (s *Store) StoreClientMessage(ctx context.Context, message ClientMessage) (ClientMessage, bool, error) {
	stored, found, err := checkClientMessage(ctx, sqlcgen.New(s.read), message)
	if err != nil {
		return ClientMessage{}, false, err
	}
	if found {
		return stored, true, nil
	}
	err = s.write(ctx, func(queries *sqlcgen.Queries) error {
		// The check runs again inside the write, since another write may have stored the message since the read above.
		var checkErr error
		stored, found, checkErr = checkClientMessage(ctx, queries, message)
		if checkErr != nil || found {
			return checkErr
		}
		if insertErr := queries.InsertClientMessage(ctx, insertClientMessageParams(message)); insertErr != nil {
			return fmt.Errorf("insert client message %s: %w", message.ID, insertErr)
		}
		row, readErr := queries.GetClientMessageWithResult(ctx, message.ID)
		if readErr != nil {
			return fmt.Errorf("read client message %s: %w", message.ID, readErr)
		}
		var convErr error
		stored, convErr = clientMessageOf(row.ClientMessage, row.Result)
		return convErr
	})
	if err != nil {
		return ClientMessage{}, false, err
	}
	return stored, found, nil
}

// checkClientMessage looks message up among the stored client messages with queries. It returns the stored row with
// message's id, and true, when the id is stored under message's device. It returns ErrClientMessageTaken when the id is
// stored under another device, or when the device already used message's device_seq under another id. It returns false,
// with no error, when message is new.
func checkClientMessage(
	ctx context.Context, queries *sqlcgen.Queries, message ClientMessage,
) (ClientMessage, bool, error) {
	row, err := queries.GetClientMessageWithResult(ctx, message.ID)
	if err == nil {
		if row.ClientMessage.Device != message.Device {
			return ClientMessage{}, false, ErrClientMessageTaken
		}
		stored, convErr := clientMessageOf(row.ClientMessage, row.Result)
		return stored, true, convErr
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ClientMessage{}, false, fmt.Errorf("read client message %s: %w", message.ID, err)
	}
	_, seqErr := queries.GetClientMessageOfDeviceSeq(ctx, sqlcgen.GetClientMessageOfDeviceSeqParams{
		Device: message.Device, DeviceSeq: message.DeviceSeq,
	})
	if seqErr == nil {
		return ClientMessage{}, false, ErrClientMessageTaken
	}
	if !errors.Is(seqErr, sql.ErrNoRows) {
		return ClientMessage{}, false, fmt.Errorf("read seq %d of %s: %w", message.DeviceSeq, message.Device, seqErr)
	}
	return ClientMessage{}, false, nil
}

// insertClientMessageParams returns the parameters that store message as a new client_messages row. A message with no
// work takes NULL for work.
func insertClientMessageParams(message ClientMessage) sqlcgen.InsertClientMessageParams {
	var work any
	if message.Work != 0 {
		work = message.Work
	}
	return sqlcgen.InsertClientMessageParams{
		ID:        message.ID,
		Device:    message.Device,
		DeviceSeq: message.DeviceSeq,
		Kind:      message.Kind,
		Target:    message.Target,
		Body:      message.Body,
		Received:  message.Received,
		State:     message.State,
		StateAt:   message.StateAt,
		Code:      message.Code,
		Reason:    message.Reason,
		Work:      work,
		Queued:    boolInt(message.Queued),
		Told:      boolInt(message.Told),
	}
}

// ClientMessage returns the stored client message with id, with the settled Result of its work item. It wraps
// sql.ErrNoRows when no message has id.
func (s *Store) ClientMessage(ctx context.Context, id string) (ClientMessage, error) {
	row, err := sqlcgen.New(s.read).GetClientMessageWithResult(ctx, id)
	if err != nil {
		return ClientMessage{}, fmt.Errorf("read client message %s: %w", id, err)
	}
	return clientMessageOf(row.ClientMessage, row.Result)
}

// ClientMessageByWork returns the stored client message that queued host_inbox row work, with the settled Result of
// work. It wraps sql.ErrNoRows when no message queued work.
func (s *Store) ClientMessageByWork(ctx context.Context, work int64) (ClientMessage, error) {
	row, err := sqlcgen.New(s.read).GetClientMessageWithResultOfWork(ctx, work)
	if err != nil {
		return ClientMessage{}, fmt.Errorf("read client message of work %d: %w", work, err)
	}
	return clientMessageOf(row.ClientMessage, row.Result)
}

// PendingClientMessages returns the stored client messages that are neither delivered nor failed, in stored order, each
// with the settled Result of its work item.
func (s *Store) PendingClientMessages(ctx context.Context) ([]ClientMessage, error) {
	rows, err := sqlcgen.New(s.read).ListPendingClientMessages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending client messages: %w", err)
	}
	messages := make([]ClientMessage, 0, len(rows))
	for _, row := range rows {
		message, convErr := clientMessageOf(row.ClientMessage, row.Result)
		if convErr != nil {
			return nil, convErr
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// UntoldClientMessages returns the stored client messages whose written change of state is not yet queued to their
// devices, in stored order, each with the settled Result of its work item.
func (s *Store) UntoldClientMessages(ctx context.Context) ([]ClientMessage, error) {
	rows, err := sqlcgen.New(s.read).ListUntoldClientMessages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list untold client messages: %w", err)
	}
	messages := make([]ClientMessage, 0, len(rows))
	for _, row := range rows {
		message, convErr := clientMessageOf(row.ClientMessage, row.Result)
		if convErr != nil {
			return nil, convErr
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// BeginClientMessage records that the carry-out of the client message id began at at. It returns ErrClientMessageTaken
// when the carry-out has already begun, and an error that wraps sql.ErrNoRows when no message has id. The check and the
// mark are one write.
func (s *Store) BeginClientMessage(ctx context.Context, id string, at int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		row, err := queries.GetClientMessage(ctx, id)
		if err != nil {
			return fmt.Errorf("begin client message %s: %w", id, err)
		}
		if row.Begun != nil {
			return ErrClientMessageTaken
		}
		markErr := queries.SetClientMessageBegun(ctx, sqlcgen.SetClientMessageBegunParams{Begun: at, ID: id})
		if markErr != nil {
			return fmt.Errorf("begin client message %s: %w", id, markErr)
		}
		return nil
	})
}

// ChangeClientMessage records the client message id's change to state, with code and reason, at at, and clears its told
// mark in the same write, so the change waits to be queued to its device. It wraps sql.ErrNoRows when no message has
// id.
func (s *Store) ChangeClientMessage(ctx context.Context, id, state, code, reason string, at int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.ChangeClientMessageState(ctx, sqlcgen.ChangeClientMessageStateParams{
			State: state, Code: code, Reason: reason, StateAt: at, ID: id,
		})
		if err != nil {
			return fmt.Errorf("change client message %s: %w", id, err)
		}
		return clientMessageNamed(rows, "change", id)
	})
}

// ToldClientMessage records that the written change of state of the client message id is queued to its device. It wraps
// sql.ErrNoRows when no message has id.
func (s *Store) ToldClientMessage(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.SetClientMessageTold(ctx, id)
		if err != nil {
			return fmt.Errorf("tell client message %s: %w", id, err)
		}
		return clientMessageNamed(rows, "tell", id)
	})
}

// clientMessageNamed returns an error that wraps sql.ErrNoRows when a write that names one client message by id changed
// no row, and nil when it changed one. action names the write in the error.
func clientMessageNamed(changed int64, action, id string) error {
	if changed == 0 {
		return fmt.Errorf("%s client message %s: %w", action, id, sql.ErrNoRows)
	}
	return nil
}

// clientMessageOf returns the ClientMessage of a client_messages row and the result of its work item, which is nil
// until the item settles.
func clientMessageOf(row sqlcgen.ClientMessage, result any) (ClientMessage, error) {
	work := int64(0)
	if row.Work != nil {
		id, ok := row.Work.(int64)
		if !ok {
			return ClientMessage{}, fmt.Errorf("client message %s work: column holds %T, want int64", row.ID, row.Work)
		}
		work = id
	}
	blob, err := nullableBytes(result)
	if err != nil {
		return ClientMessage{}, fmt.Errorf("client message %s result: %w", row.ID, err)
	}
	return ClientMessage{
		ID: row.ID, Device: row.Device, DeviceSeq: row.DeviceSeq, Kind: row.Kind, Target: row.Target, Body: row.Body,
		Received: row.Received, State: row.State, StateAt: row.StateAt, Code: row.Code, Reason: row.Reason,
		Work: work, Queued: row.Queued != 0, Begun: row.Begun != nil, Told: row.Told != 0, Result: blob,
	}, nil
}
