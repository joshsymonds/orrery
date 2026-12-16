package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostexec"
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
			return fleetinstall.LaunchPin{}, fmt.Errorf("read premeasure pin: %w", err)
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
			return coldOrigin{}, fmt.Errorf("open premeasure read: %w", err)
		}
		machine, err := fleetinstall.ProbePremeasureOrigin(ctx, read, id, pin)
		if err != nil {
			return coldOrigin{}, fmt.Errorf("probe premeasure origin: %w", err)
		}
		return coldOrigin{
			Machine:     machine.Machine,
			KernelBoot:  machine.KernelBoot,
			Incarnation: machine.Incarnation,
		}, nil
	}
}

// guestMeasure measures a launched guest before any machine is known. The pin
// comes from the authenticated launcher host through the strict premeasurement
// query, never from the controller's files. The exchange is opened by an
// authorized origin, and the origin proves its own machine and boot before each
// open. The guest is named only in the request. It never authenticates, so any
// refusal leaves the guest unmeasured. The witness keeps the guest's first
// machine and boot, so a later reconnect that differs is refused.
func guestMeasure(
	launcher hostexec.Host,
	dir, address, root string,
	origin fleet.Authority,
	originHost hostexec.Host,
	authenticate func(context.Context, hostexec.Host, fleet.Authority) bool,
	open func(context.Context, hostexec.Host, fleet.Authority, string, fleettransport.SSHRequest) (io.ReadWriteCloser, error),
	witness *coldWitness,
) func(context.Context, fleetinstall.PremeasureIdentity) (coldOrigin, error) {
	return func(ctx context.Context, id fleetinstall.PremeasureIdentity) (coldOrigin, error) {
		pin, err := fleetinstall.ReadLauncherPremeasurePin(ctx, launcher, dir, id)
		if err != nil {
			return coldOrigin{}, fmt.Errorf("read launcher premeasure pin: %w", err)
		}
		login := strings.ReplaceAll(address, "{name}", id.Name)
		exchange := func(ctx context.Context, req fleettransport.SSHRequest) (io.ReadWriteCloser, error) {
			if !authenticate(ctx, originHost, origin) {
				return nil, fleetinstall.ErrApprovalPeer
			}
			return open(ctx, originHost, origin, dir, req)
		}
		origin, err := premeasureOrigin(exchange, login, root)(ctx, id, pin)
		if err != nil {
			return coldOrigin{}, err
		}
		// The first machine and boot read for the guest are witnessed, and a
		// later reading that differs is refused for this process.
		return origin, witness.admit(id, origin)
	}
}
