// Package fleetinstall describes private service dependencies. It discovers
// no authority from the environment, a work session or a heartbeat.
package fleetinstall

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// Missing includes typed nil implementations of private service ports.
func Missing(port any) bool {
	v := reflect.ValueOf(port)
	switch v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// Owner is one authenticated service connection for status and handoff.
// ConnectOwner must recheck the current endpoint and grant on each call.
type Owner interface {
	fleetinventory.Channel
	fleettransport.OwnerHandoff
}

// Destination is local to the protected service root. Recover the owner once
// before publication. Closing a work session never closes this service.
// Authority reads current local journal, intent and policy on every use.
type Destination struct {
	Authority fleettransport.DestinationAuthority
	Owner     Owner
	// Installed independently resolves current host and approved component pins.
	Installed func(context.Context) (fleet.Authority, fleet.ExecutionPins, error)
}

// Status has the fleetagent.Executor signature. Recheck before publication
// and each advertisement. A failed check exposes no partial identity.
func (d Destination) Status(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, fleet.OwnerStatus, error) {
	refuse := func(err error) (fleet.Authority, fleet.ExecutionPins, fleet.OwnerStatus, error) {
		failure := fmt.Errorf("destination unavailable: %w", err)
		return fleet.Authority{}, fleet.ExecutionPins{}, fleet.OwnerStatus{}, failure
	}
	if !d.complete() {
		return refuse(errors.New("incomplete local installation"))
	}
	host, pins, err := d.Installed(ctx)
	if err != nil {
		return refuse(fmt.Errorf("installed components: %w", err))
	}
	peer, ok := d.Owner.Peer()
	if !ok || !fleetinventory.SameBinding(host, peer) {
		return refuse(errors.New("unauthenticated installed endpoint"))
	}
	status, err := d.Owner.Owner(ctx)
	if err != nil || !fleetinventory.SameBinding(host, status.Authority) {
		return refuse(errors.New("owner identity unavailable or changed"))
	}
	if err = pins.Check(status, d.Authority.Clock.Now(), fleettransport.ProtocolVersion); err != nil {
		return refuse(err)
	}
	if err = ctx.Err(); err != nil {
		return refuse(err)
	}
	return host, pins, status, nil
}

func (d Destination) complete() bool {
	a := d.Authority
	source := a.Evidence != nil || !Missing(a.Journal) && a.Lookup != nil
	return source && !Missing(a.Clock) && !Missing(a.Site) && a.Sample != nil &&
		!Missing(d.Owner) &&
		d.Installed != nil
}
