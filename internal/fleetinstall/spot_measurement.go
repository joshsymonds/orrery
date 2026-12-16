package fleetinstall

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Premeasurement reads equipment for one protected slot before any worker
// exists. Every reading here is equipment fact only. None returns an SSH key
// that grants worker authority, a session, a worker mapping or a route; worker
// authority still comes only from SpotRoute.
//
//   - ReadPremeasurePin binds the identity's ready launch record and its
//     launcher key locally, through ProvisionalLaunchPin, before any probe. It
//     needs no machine: none is measured yet. Reconnect re-reads the record and
//     key, and a changed key is refused rather than replaced.
//   - PremeasureRead opens the equipment-only origin exchange for the bound key
//     and login. It accepts no caller argv: the origin admits only the literal
//     service probes, and this reader sends only the installation probe.
//   - ProbePremeasureOrigin reads the machine id and boot id from that probe.
//     The instance is bound by the pinned origin key and the launcher pin, not
//     by any asset tag.
//
// Every call re-checks the identity and the pin, so a reconnect verifies them
// again rather than trusting an earlier reading.

// PremeasureMachine is what the origin probe read from the machine. Its
// Incarnation is region/instance, the same form PremeasureObservation checks.
type PremeasureMachine struct {
	Machine     string
	KernelBoot  string
	Incarnation string
}

var premeasureMachineID = regexp.MustCompile("^[0-9a-f]{32}$")
var premeasureBootID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// Binds reports whether the pin names exactly the identity's operation, region,
// instance and name, and carries a key.
func (pin LaunchPin) Binds(id PremeasureIdentity) bool {
	return pin.Operation == id.LaunchOperation && pin.Region == id.Region &&
		pin.Instance == id.Instance && pin.Name == id.Name && pin.Key != ""
}

// ReadPremeasurePin binds the identity's launcher pin from the launcher state
// on this host. state is the launcher's ec2-fleet directory and root is the
// private binding store. Refusal of a missing ready record, a missing key or a
// changed key is ProvisionalLaunchPin's.
func ReadPremeasurePin(state, root string, id PremeasureIdentity) (LaunchPin, error) {
	bound, err := ProvisionalLaunchPin(state, root, id)
	if err != nil {
		return LaunchPin{}, err
	}
	if !bound.Pin.Binds(id) {
		return LaunchPin{}, errSpot
	}
	return bound.Pin, nil
}

// PremeasureRead returns the only origin reader a premeasurement uses. open is
// the authorized equipment-only relay exchange. login must be the class route to
// the identity's own name. The returned reader sends only the installation
// probe, on the pinned key; any other key, host or session is refused before
// the exchange opens.
func PremeasureRead(
	root, login string,
	bound ProvisionalPin,
	open func(context.Context, fleettransport.SSHRequest) (io.ReadWriteCloser, error),
) (func(context.Context, hostexec.CommandCall) ([]byte, error), error) {
	user, host, ok := strings.Cut(login, "@")
	if open == nil || !ok || user == "" || host != bound.Identity.Name ||
		!bound.Identity.Valid() || !bound.Pin.Binds(bound.Identity) {
		return nil, errSpot
	}
	origin := &fleettransport.OriginSSH{
		Open: func(ctx context.Context, req fleettransport.SSHRequest) (io.ReadWriteCloser, error) {
			if req.Host != login || req.Key != bound.Pin.Key || req.Session != "" {
				return nil, errSpot
			}
			return open(ctx, req)
		},
	}
	key, err := bound.KeyFile(root, origin)
	if err != nil {
		return nil, err
	}
	owner := fleettransport.SSHOwner{
		Host: login,
		AuthenticatedPeer: func() (fleet.Authority, bool) {
			return fleet.Authority{Name: bound.Identity.Name, Worker: true, LaunchedClass: bound.Identity.Class}, true
		},
		SpotPin: func(_ context.Context, target string, _ fleet.Authority) (fleettransport.SSHKey, error) {
			if target != login {
				return fleettransport.SSHKey{}, errSpot
			}
			return key, nil
		},
	}
	fixed, ok := fleetinventory.FixedProbe("installation")
	if !ok {
		return nil, errSpot
	}
	return func(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
		if call.Dir != fixed.Dir || !slices.Equal(call.Argv, fixed.Argv) {
			return nil, errSpot
		}
		return owner.SpotProbe(ctx, call)
	}, nil
}

// ProbePremeasureOrigin runs the fixed installation probe through read and
// checks that its machine id and boot id have the expected shape. The pin must
// bind the identity. read must be the reader PremeasureRead returns, which
// admits only that probe.
func ProbePremeasureOrigin(
	ctx context.Context,
	read func(context.Context, hostexec.CommandCall) ([]byte, error),
	id PremeasureIdentity,
	pin LaunchPin,
) (PremeasureMachine, error) {
	call, ok := fleetinventory.FixedProbe("installation")
	if ctx.Err() != nil || read == nil || !ok || !id.Valid() || !pin.Binds(id) {
		return PremeasureMachine{}, errSpot
	}
	out, err := read(ctx, call)
	if err != nil || ctx.Err() != nil {
		return PremeasureMachine{}, errSpot
	}
	var reply struct {
		Machine string `json:"machine"`
		Boot    string `json:"boot"`
	}
	if json.Unmarshal(out, &reply) != nil || !premeasureMachineID.MatchString(reply.Machine) ||
		!premeasureBootID.MatchString(reply.Boot) {
		return PremeasureMachine{}, errSpot
	}
	return PremeasureMachine{
		Machine:     reply.Machine,
		KernelBoot:  reply.Boot,
		Incarnation: id.Region + "/" + id.Instance,
	}, nil
}
