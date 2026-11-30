// Package fleetctl is the controller's side of the fleet protocol: it keeps each host's last report and its inbox, and
// answers the Fleet and Hosts RPCs that enginehost serves for them.
package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProtocolVersion is the version of the fleet protocol this build speaks. A host reports it in its Heartbeat, and the
// controller reports it in each HostRecord. It is protocol.FleetProtocolVersion.
const ProtocolVersion = protocol.FleetProtocolVersion

// HeartbeatInterval is how often a host reports its heartbeat to the controller.
const HeartbeatInterval = 10 * time.Second

// OfflineAfter is how long a host may go unheard before the controller counts it as offline.
const OfflineAfter = 60 * time.Second

// WaitingAfter is how long a host may hold an untaken inbox item before it is shown as waiting on its inbox.
const WaitingAfter = 60 * time.Second

// errKeeperNotYet is what the Keeper methods return until their bodies are written.
var errKeeperNotYet = errors.New("fleet keeper: not implemented yet")

// Online reports whether a host heard at heard is online at now: it has been heard, and not longer than OfflineAfter
// before now.
func Online(heard, now time.Time) bool {
	return !heard.IsZero() && now.Sub(heard) <= OfflineAfter
}

// Config is what a Keeper works with. Store holds the host reports and inboxes. Now is the clock, and Transitions
// receives each pane event a host reports a transition in, keyed by the host. Logger receives what the Keeper logs.
type Config struct {
	Store       *store.Store
	Now         func() time.Time
	Transitions func(host string, event node.PaneEvent)
	Logger      *slog.Logger
}

// Keeper is the controller's record of its hosts: each host's last report, and each host's inbox of work the controller
// queued for it. Its methods answer the Fleet RPCs a host calls and the Hosts RPCs the controller's clients call.
type Keeper struct {
	cfg Config
	// mu guards takes, the open Take of each host.
	mu    sync.Mutex
	takes map[string]*take
	// queueMu serializes QueueUpdate's check for an unsettled update with its queueing, so two calls for one target
	// cannot both queue it.
	queueMu sync.Mutex
}

// New returns a Keeper that works over cfg.
func New(cfg Config) *Keeper {
	return &Keeper{cfg: cfg, takes: make(map[string]*take)}
}

// Report records one report of host: its heartbeat, which renews its heard time, a pane report, which is passed to
// Transitions, or the Result of one Work, which settles that item of its inbox.
func (k *Keeper) Report(ctx context.Context, host string, req *fleetv1.ReportRequest) error {
	if result := req.GetResult(); result != nil {
		return k.settle(ctx, host, result)
	}
	return errKeeperNotYet
}

// Hosts returns each host with a stored report or an unsettled inbox item, in host order, with the state it last
// reported and its unsettled UpdateOrrery items.
func (k *Keeper) Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error) {
	states, err := k.cfg.Store.HostStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	records := make([]*fleetv1.HostRecord, 0, len(states))
	for _, state := range states {
		record, recordErr := hostRecordOf(state)
		if recordErr != nil {
			return nil, recordErr
		}
		records = append(records, record)
	}
	return records, nil
}
