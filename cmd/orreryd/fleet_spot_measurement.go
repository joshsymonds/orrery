package main

import (
	"context"
	"io"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// These are the production Pin and Origin seams of coldSeams. They only read
// equipment through the fleetinstall premeasurement functions. Head, Fresh and
// Now stay with the caller, who owns the journal. Neither seam is a worker
// route, so the readings they produce never grant worker authority.

// premeasurePin binds the identity's launcher pin from the launcher state on
// this host. No machine is named: the pin is bound from the ready launch record
// before any machine has been measured.
func premeasurePin(
	state, root string,
) func(context.Context, fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error) {
	return func(ctx context.Context, id fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error) {
		if err := ctx.Err(); err != nil {
			return fleetinstall.LaunchPin{}, err
		}
		return fleetinstall.ReadPremeasurePin(state, root, id)
	}
}

// premeasureOrigin probes the origin with the bound pin through the
// equipment-only relay exchange open. It runs only the fixed installation probe,
// on the login and key the pin binds, and it returns only the machine facts.
// root holds the private known_hosts file for the bound key.
func premeasureOrigin(
	open func(context.Context, fleettransport.SSHRequest) (io.ReadWriteCloser, error),
	login, root string,
) func(context.Context, fleetinstall.PremeasureIdentity, fleetinstall.LaunchPin) (coldOrigin, error) {
	return func(
		ctx context.Context,
		id fleetinstall.PremeasureIdentity,
		pin fleetinstall.LaunchPin,
	) (coldOrigin, error) {
		bound := fleetinstall.ProvisionalPin{Identity: id, Pin: pin}
		read, err := fleetinstall.PremeasureRead(root, login, bound, open)
		if err != nil {
			return coldOrigin{}, err
		}
		machine, err := fleetinstall.ProbePremeasureOrigin(ctx, read, id, pin)
		if err != nil {
			return coldOrigin{}, err
		}
		return coldOrigin{
			Machine:     machine.Machine,
			KernelBoot:  machine.KernelBoot,
			Incarnation: machine.Incarnation,
		}, nil
	}
}
