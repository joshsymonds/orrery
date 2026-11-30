// Package fleetctl is the controller's side of the fleet protocol: it keeps each host's last report and its inbox, and
// answers the Fleet and Hosts RPCs that enginehost serves for them.
package fleetctl

import (
	"context"
	"errors"
	"log/slog"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProtocolVersion is the version of the fleet protocol this build speaks. A host reports it in its Heartbeat, and the
// controller reports it in each HostRecord.
const ProtocolVersion uint32 = 1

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
}

// New returns a Keeper that works over cfg.
func New(cfg Config) *Keeper {
	return &Keeper{cfg: cfg}
}

// Report records one report of host: its heartbeat, which renews its heard time, a pane report, which is passed to
// Transitions, or the Result of one Work, which settles that item of its inbox.
func (k *Keeper) Report(_ context.Context, _ string, _ *fleetv1.ReportRequest) error {
	return errKeeperNotYet
}

// Take streams the untaken work queued for host to send, one Work to each message, marking each taken as it is sent.
// It returns when ctx ends or send fails.
func (k *Keeper) Take(_ context.Context, _ string, _ func(*fleetv1.TakeResponse) error) error {
	return errKeeperNotYet
}

// QueueUpdate queues an UpdateOrrery that installs target on host, running argv on it, in host's inbox. It returns the
// id of the queued item, and queued is false when the item was not queued.
func (k *Keeper) QueueUpdate(_ context.Context, _, _ string, _ []string) (id string, queued bool, err error) {
	return "", false, errKeeperNotYet
}

// Hosts returns every hosts.toml host with the state it last reported and its unsettled UpdateOrrery items.
func (k *Keeper) Hosts(_ context.Context) ([]*fleetv1.HostRecord, error) {
	return nil, errKeeperNotYet
}
