// Package clientsendtest holds fakes of the sender's Store and Carrier, for the tests of the sender and of the packages
// that use it.
package clientsendtest

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/store"
)

// stateDelivered and stateFailed are the states of a client message that settle it: a settled message is not pending.
const (
	stateDelivered = "delivered"
	stateFailed    = "failed"
)

// Store is a fake clientsend.Store. It keeps the client messages in memory, in stored order, and counts each call of a
// write method by the method's name, as Writes reports. Its rows survive a clientsend.New over it, so a test restarts a
// sender by building another over the same Store. It is safe for concurrent use.
type Store struct {
	mu     sync.Mutex
	rows   []store.ClientMessage
	writes map[string]int
}

var _ clientsend.Store = (*Store)(nil)

// NewStore returns a Store with no client message.
func NewStore() *Store {
	return &Store{writes: map[string]int{}}
}

// Writes returns how many calls the Store has had of the write method named method, such as "StoreClientMessage".
func (s *Store) Writes(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes[method]
}

// StoreClientMessage stores message, or reads back the stored message with its id, and reports whether the id was stored.
// As the store does, it refuses with store.ErrClientMessageTaken an id stored under another device, and a device_seq
// another message of message's device holds, and it stores nothing then.
func (s *Store) StoreClientMessage(
	_ context.Context,
	message store.ClientMessage,
) (store.ClientMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes["StoreClientMessage"]++
	if i := s.indexOf(message.ID); i >= 0 {
		if s.rows[i].Device != message.Device {
			return store.ClientMessage{}, false, store.ErrClientMessageTaken
		}
		return s.rows[i], true, nil
	}
	for _, row := range s.rows {
		if row.Device == message.Device && row.DeviceSeq == message.DeviceSeq {
			return store.ClientMessage{}, false, store.ErrClientMessageTaken
		}
	}
	s.rows = append(s.rows, message)
	return message, false, nil
}

// ClientMessage returns the stored client message with id. It wraps sql.ErrNoRows when no message has that id.
func (s *Store) ClientMessage(_ context.Context, id string) (store.ClientMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexOf(id)
	if i < 0 {
		return store.ClientMessage{}, fmt.Errorf("client message %s: %w", id, sql.ErrNoRows)
	}
	return s.rows[i], nil
}

// ClientMessageByWork returns the stored client message that queued host_inbox row work. It wraps sql.ErrNoRows when no
// message queued it.
func (s *Store) ClientMessageByWork(_ context.Context, work int64) (store.ClientMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.rows {
		if row.Work == work {
			return row, nil
		}
	}
	return store.ClientMessage{}, fmt.Errorf("client message queued work %d: %w", work, sql.ErrNoRows)
}

// PendingClientMessages returns the stored client messages that are neither delivered nor failed, in stored order.
func (s *Store) PendingClientMessages(context.Context) ([]store.ClientMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.ClientMessage
	for _, row := range s.rows {
		if row.State != stateDelivered && row.State != stateFailed {
			out = append(out, row)
		}
	}
	return out, nil
}

// UntoldClientMessages returns the stored client messages whose written change of state is not yet queued, in stored
// order.
func (s *Store) UntoldClientMessages(context.Context) ([]store.ClientMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.ClientMessage
	for _, row := range s.rows {
		if !row.Told {
			out = append(out, row)
		}
	}
	return out, nil
}

// BeginClientMessage records that the carry-out of the client message id began. It returns store.ErrClientMessageTaken
// when the carry-out already began. The Store keeps only that it began, not when.
func (s *Store) BeginClientMessage(_ context.Context, id string, _ int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes["BeginClientMessage"]++
	i := s.indexOf(id)
	if i < 0 {
		return fmt.Errorf("begin client message %s: %w", id, sql.ErrNoRows)
	}
	if s.rows[i].Begun {
		return store.ErrClientMessageTaken
	}
	s.rows[i].Begun = true
	return nil
}

// ChangeClientMessage records the client message id's change to state, with code and reason, at at, and clears its told
// mark.
func (s *Store) ChangeClientMessage(_ context.Context, id, state, code, reason string, at int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes["ChangeClientMessage"]++
	i := s.indexOf(id)
	if i < 0 {
		return fmt.Errorf("change client message %s: %w", id, sql.ErrNoRows)
	}
	s.rows[i].State = state
	s.rows[i].Code = code
	s.rows[i].Reason = reason
	s.rows[i].StateAt = at
	s.rows[i].Told = false
	return nil
}

// ToldClientMessage records that the written change of state of the client message id is queued to its device.
func (s *Store) ToldClientMessage(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes["ToldClientMessage"]++
	i := s.indexOf(id)
	if i < 0 {
		return fmt.Errorf("tell client message %s: %w", id, sql.ErrNoRows)
	}
	s.rows[i].Told = true
	return nil
}

// indexOf returns the position of the client message with id in stored order, or -1 when none has it. The caller holds
// the lock.
func (s *Store) indexOf(id string) int {
	for i, row := range s.rows {
		if row.ID == id {
			return i
		}
	}
	return -1
}

// carry is one client message's carry as the Carrier sees it: entered is closed when its Carry starts, and released when
// the test releases it.
type carry struct {
	entered   chan struct{}
	released  chan struct{}
	enterOnce sync.Once
	freeOnce  sync.Once
}

// Carrier is a fake clientsend.Carrier. Its Queued answers per target as the test sets it, and false for a target it was
// not set for. Its Carry records each call, and blocks until the test releases the message's carry with Release. Carry
// then returns the Outcome the test set for the message with SetOutcome, or the zero Outcome when none was set. It is
// safe for concurrent use.
type Carrier struct {
	mu       sync.Mutex
	queued   map[string]bool
	outcomes map[string]clientsend.Outcome
	calls    []store.ClientMessage
	carries  map[string]*carry
}

var _ clientsend.Carrier = (*Carrier)(nil)

// NewCarrier returns a Carrier with no target queued and no outcome set.
func NewCarrier() *Carrier {
	return &Carrier{
		queued:   map[string]bool{},
		outcomes: map[string]clientsend.Outcome{},
		carries:  map[string]*carry{},
	}
}

// SetQueued sets what Queued answers for a message to target: true when the target's host holds no open stream.
func (c *Carrier) SetQueued(target string, queued bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queued[target] = queued
}

// SetOutcome sets the Outcome Carry returns for the client message id.
func (c *Carrier) SetOutcome(id string, out clientsend.Outcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.outcomes[id] = out
}

// Calls returns the messages Carry has been called with, in call order.
func (c *Carrier) Calls() []store.ClientMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]store.ClientMessage(nil), c.calls...)
}

// Entered returns a channel that is closed once Carry has been called with the client message id.
func (c *Carrier) Entered(id string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.carryOf(id).entered
}

// Release lets the carry of the client message id return. A Carry for id that comes after it returns at once.
func (c *Carrier) Release(id string) {
	c.mu.Lock()
	cy := c.carryOf(id)
	c.mu.Unlock()
	cy.freeOnce.Do(func() { close(cy.released) })
}

// Queued answers whether msg's target is queued, as SetQueued set it.
func (c *Carrier) Queued(_ context.Context, msg store.ClientMessage) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queued[msg.Target], nil
}

// Carry records msg, and blocks until the test releases its carry. It then returns the Outcome set for msg, or the zero
// Outcome, which it returns at once when ctx is done.
func (c *Carrier) Carry(ctx context.Context, msg store.ClientMessage) clientsend.Outcome {
	c.mu.Lock()
	c.calls = append(c.calls, msg)
	cy := c.carryOf(msg.ID)
	c.mu.Unlock()
	cy.enterOnce.Do(func() { close(cy.entered) })

	select {
	case <-cy.released:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outcomes[msg.ID]
}

// carryOf returns the carry of the client message id, creating it when none exists. The caller holds the lock.
func (c *Carrier) carryOf(id string) *carry {
	cy, ok := c.carries[id]
	if !ok {
		cy = &carry{entered: make(chan struct{}), released: make(chan struct{})}
		c.carries[id] = cy
	}
	return cy
}
