// Package alertinboxtest holds a fake of the alert inbox's Relay, for the tests of the packages that use it.
package alertinboxtest

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/push"
)

// ErrRefused is the error a Relay returns for a publish it was told to refuse.
var ErrRefused = errors.New("alertinboxtest: relay refused the publish")

// PublishAttempt is one publish a Relay was asked to send: the endpoint it went to, its notification, and whether the
// relay accepted it.
type PublishAttempt struct {
	Endpoint     string
	Notification push.Notification
	Accepted     bool
}

// ClearAttempt is one clear a Relay was asked to send: the endpoint it went to and its clear. A Relay accepts every
// clear, so each attempt is an accepted clear.
type ClearAttempt struct {
	Endpoint string
	Clear    push.Clear
}

// Relay is a fake alertinbox.Relay. A test sets its subscriptions with SetSubscriptions and makes its next publishes
// fail with Refuse. It records each publish and clear it is asked to send, and WaitPublishes and WaitClears let a test
// wait for a count of them without a sleep. It is safe for concurrent use.
type Relay struct {
	mu            sync.Mutex
	subscriptions []push.Subscription
	refuse        int
	publishes     []PublishAttempt
	clears        []ClearAttempt
	changed       chan struct{}
}

var _ alertinbox.Relay = (*Relay)(nil)

// NewRelay returns a Relay with no subscription, which accepts every clear and every publish not refused.
func NewRelay() *Relay {
	return &Relay{changed: make(chan struct{})}
}

// SetSubscriptions sets the subscriptions Subscriptions returns.
func (r *Relay) SetSubscriptions(subs []push.Subscription) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subscriptions = append([]push.Subscription(nil), subs...)
}

// Refuse makes the next n publishes fail with ErrRefused, adding n to the publishes already to fail.
func (r *Relay) Refuse(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse += n
}

// Subscriptions returns the subscriptions SetSubscriptions set.
func (r *Relay) Subscriptions() ([]push.Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]push.Subscription(nil), r.subscriptions...), nil
}

// PublishTo records the publish of note to sub's endpoint. It returns ErrRefused, and records the publish as not
// accepted, while a refusal is left; otherwise the publish is accepted.
func (r *Relay) PublishTo(_ context.Context, sub push.Subscription, note push.Notification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	accepted := r.refuse == 0
	if !accepted {
		r.refuse--
	}
	r.publishes = append(r.publishes, PublishAttempt{Endpoint: sub.Endpoint, Notification: note, Accepted: accepted})
	r.signalLocked()
	if !accepted {
		return ErrRefused
	}
	return nil
}

// PublishClearTo records the clear c sent to sub's endpoint, and accepts it.
func (r *Relay) PublishClearTo(_ context.Context, sub push.Subscription, c push.Clear) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clears = append(r.clears, ClearAttempt{Endpoint: sub.Endpoint, Clear: c})
	r.signalLocked()
	return nil
}

// Publishes returns each publish attempted so far, in order, accepted or not.
func (r *Relay) Publishes() []PublishAttempt {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]PublishAttempt(nil), r.publishes...)
}

// Clears returns each clear sent so far, in order.
func (r *Relay) Clears() []ClearAttempt {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ClearAttempt(nil), r.clears...)
}

// WaitPublishes blocks until at least n publishes have been attempted. It returns ctx's error when ctx ends first.
func (r *Relay) WaitPublishes(ctx context.Context, n int) error {
	return r.wait(ctx, func() bool { return len(r.publishes) >= n })
}

// WaitClears blocks until at least n clears have been sent. It returns ctx's error when ctx ends first.
func (r *Relay) WaitClears(ctx context.Context, n int) error {
	return r.wait(ctx, func() bool { return len(r.clears) >= n })
}

// wait blocks until done reports true, which it does with the lock held, and returns ctx's error when ctx ends first.
// Each change of the relay's records wakes it.
func (r *Relay) wait(ctx context.Context, done func() bool) error {
	for {
		r.mu.Lock()
		if done() {
			r.mu.Unlock()
			return nil
		}
		changed := r.changed
		r.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("alertinboxtest: wait ended: %w", ctx.Err())
		}
	}
}

// signalLocked wakes every waiter, by closing the channel they wait on and replacing it. The lock must be held.
func (r *Relay) signalLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
}
