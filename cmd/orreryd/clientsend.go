package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNoClientSender is the error a pane message's Result is settled with when no client sender is set to settle it.
var errNoClientSender = errors.New("no client sender is set")

// clientSettledRelay hands the Results that settle a pane message's Work to the client sender's Settled.
// startClientSender sets it once the sender exists, as ownedRelay is set for the flow. Until then, and with no store,
// settle returns errNoClientSender and hands nothing.
type clientSettledRelay struct {
	mu      sync.Mutex
	settled func(ctx context.Context, work int64, result *fleetv1.Result) error
}

// set makes settled the function that settle hands Results to.
func (r *clientSettledRelay) set(settled func(ctx context.Context, work int64, result *fleetv1.Result) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settled = settled
}

// settle hands the Result of the pane message's Work to the sender, outside the lock. It returns errNoClientSender
// when no sender is set.
func (r *clientSettledRelay) settle(ctx context.Context, work int64, result *fleetv1.Result) error {
	r.mu.Lock()
	settled := r.settled
	r.mu.Unlock()
	if settled == nil {
		return errNoClientSender
	}
	return settled(ctx, work, result)
}

// startClientSender builds the client sender over st, with the device registry and queue of h, and starts it, which
// resumes the messages st stored. Its carrier carries each message through the services of cfg, and the pane messages
// through the Keeper of opts.fleet, which is no Keeper when it has none. Once the sender has started, its Send and its
// conversation acks are set on h's handlers, and opts.clientSettled hands the Results of pane messages to it. The
// sender is set on h before it starts, so a start that fails is closed by shutdown.
func (h *sessionHost) startClientSender(
	ctx context.Context, opts options, st *store.Store, cfg enginehost.ServeConfig, logger *slog.Logger,
) error {
	if opts.clients != nil {
		h.clients = opts.clients
	}
	if opts.clientQueue != nil {
		h.clientQueue = opts.clientQueue
	}
	var keeper enginehost.PaneKeeper
	if opts.fleet != nil {
		keeper, _ = opts.fleet.Keeper.(enginehost.PaneKeeper)
	}
	sender := clientsend.New(clientsend.Config{
		Store:    st,
		Registry: h.clients,
		Queue:    h.clientQueue,
		Carrier:  enginehost.NewClientCarrier(cfg, keeper, st, h.clients),
		Now:      time.Now,
		Logger:   logger,
	})
	h.clientSender = sender
	// Start is not cut short by ctx, as CancelOrphans is not: a signal that ends the start must not leave the stored
	// messages half resumed, and the sender is closed by the shutdown that follows.
	if err := sender.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("start the client sender: %w", err)
	}
	h.clientHandlers.SetSend(sender.Part())
	h.clientHandlers.SetAckConversations(clientinbox.NewAckConversations(st, time.Now))
	if opts.clientSettled != nil {
		opts.clientSettled.set(func(ctx context.Context, work int64, result *fleetv1.Result) error {
			return sender.Settled(ctx, work, enginehost.ResultOutcome(result))
		})
	}
	return nil
}
