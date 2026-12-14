package fleetinstall

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// SpotExchanges adapts the origin installation to the managed controller.
func SpotExchanges(ssh fleettransport.SpotSSH) ServeExchanges {
	return ssh.Serve
}

// SpotController adapts the independently authenticated destination service.
func SpotController(destination fleettransport.SpotDestination) OpenController {
	return func(ctx context.Context, id ServiceIdentity) (ControllerLink, error) {
		return destination.Open(ctx, id)
	}
}
