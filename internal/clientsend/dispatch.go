package clientsend

import (
	"context"
	"errors"
	"sync"

	"github.com/joshsymonds/orrery/internal/store"
)

// dispatcher carries the messages of one target out one at a time, in the order they were stored. Its cancel ends its
// run, and it is the only thing that ends one.
type dispatcher struct {
	mu     sync.Mutex
	queue  []store.ClientMessage
	wake   chan struct{}
	cancel context.CancelFunc
}

// push appends msg to the messages the dispatcher carries, and wakes its run without waiting for it.
func (d *dispatcher) push(msg store.ClientMessage) {
	d.mu.Lock()
	d.queue = append(d.queue, msg)
	d.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// pop removes and returns the message the dispatcher carries next, and false when none waits.
func (d *dispatcher) pop() (store.ClientMessage, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.queue) == 0 {
		return store.ClientMessage{}, false
	}
	msg := d.queue[0]
	d.queue = d.queue[1:]
	return msg, true
}

// dispatch hands msg to the dispatcher of its target, which it starts when the target has none. A message dispatched
// after Close is not carried: the next Start carries it.
func (s *Sender) dispatch(ctx context.Context, msg store.ClientMessage) {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	if s.closed {
		s.cfg.Logger.WarnContext(
			ctx,
			"clientsend: message stored after close waits for the next start",
			"message", msg.ID,
		)
		return
	}
	disp, ok := s.targets[msg.Target]
	if !ok {
		// The carries outlive the request that stored the message, so the dispatcher's context keeps its values and
		// not its cancellation. Close ends it through cancel.
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		disp = &dispatcher{wake: make(chan struct{}, 1), cancel: cancel}
		s.targets[msg.Target] = disp
		s.wg.Add(1)
		go s.run(runCtx, disp)
	}
	disp.push(msg)
}

// run carries the messages queued on disp out one at a time, until ctx ends.
func (s *Sender) run(ctx context.Context, disp *dispatcher) {
	defer s.wg.Done()
	for ctx.Err() == nil {
		msg, ok := disp.pop()
		if !ok {
			select {
			case <-disp.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		s.carry(ctx, msg)
	}
}

// carry carries msg out once, through the Carrier, and records its outcome. A kind that is not Repeatable is marked
// begun before it is carried, so a restart ends it rather than carrying it again. A carry that ctx ends is not
// recorded.
func (s *Sender) carry(ctx context.Context, msg store.ClientMessage) {
	if ctx.Err() != nil {
		return
	}
	if !Repeatable(Kind(msg.Kind)) {
		err := s.cfg.Store.BeginClientMessage(ctx, msg.ID, s.cfg.Now().Unix())
		switch {
		case errors.Is(err, store.ErrClientMessageTaken):
			return
		case err != nil:
			s.cfg.Logger.ErrorContext(ctx, "clientsend: mark a message begun", "message", msg.ID, "error", err)
			return
		}
	}
	out := s.cfg.Carrier.Carry(ctx, msg)
	if ctx.Err() != nil {
		return
	}
	if err := s.settle(ctx, msg.ID, out); err != nil {
		s.cfg.Logger.ErrorContext(ctx, "clientsend: record the outcome of a carry", "message", msg.ID, "error", err)
	}
}
