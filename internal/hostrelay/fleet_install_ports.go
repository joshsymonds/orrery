package hostrelay

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// InstallProtocol is a separate purpose on the configured worker-initiated
// socket. T50 must authenticate both actual endpoints, configured roles,
// untagged device identities and common login using existing service trust
// and fresh reciprocal proofs on each connection. No FixedPeer operation
// accepts this transcript. Missing support leaves ordinary control untouched.
const InstallProtocol = "orrery-fixed-install/1"

// InstallChallenge binds both nonces to one installation generation.
type InstallChallenge struct {
	Protocol, ControllerNonce, WorkerNonce string
	Deployment                             fleetinstall.DeploymentID
}

// InstallMeasurement reports independent protected service observations.
type InstallMeasurement struct {
	Challenge         InstallChallenge
	Machine           *fv.FleetMachine
	Owner             fleetinstall.ServiceIdentity
	MeasurementSHA256 string
}

// InstallCommit binds the canonical commitment to the authenticated exchange.
type InstallCommit struct {
	Measurement InstallMeasurement
	Commitment  fleetinstall.DeploymentCommitment
	Journal     fleetinstall.ServiceIdentity
}

// InstallAck confirms durable publication for this exact transcript only.
type InstallAck struct {
	Challenge        InstallChallenge
	TranscriptSHA256 string
}

// InstallSession exposes only first installation. Revalidate measurements
// and protocol before publication. Cancel invalidates pending challenges.
// On ambiguous loss reconcile installed state before any further publication.
type InstallSession interface {
	Measure(context.Context, InstallChallenge) (InstallMeasurement, error)
	Commit(context.Context, InstallCommit) (InstallAck, error)
	Cancel(context.Context, InstallChallenge) error
}

// InstallPort is supplied only after reciprocal installation authentication.
// Check does no I/O and cannot open a control or work channel.
type InstallPort struct {
	Protocol      string
	Authenticated InstallSession
}

// Check refuses old peers and absent installation services.
func (p InstallPort) Check() error {
	if p.Protocol != InstallProtocol {
		return fleetinstall.ErrApprovalPeer
	}
	if fleetinstall.Missing(p.Authenticated) {
		return fleetinstall.ErrApprovalAbsent
	}
	return nil
}

// InstallEndpoint identifies a configured host by its configured address and
// the stable ID independently resolved for it. No published record is needed.
type InstallEndpoint struct {
	Name, Address, Principal string
}

// InstallLocal reads only the local installed service and permitted equipment.
// Observe must check the installed closure against independent release provenance.
type InstallLocal struct {
	Worker, Controller InstallEndpoint
	Observe            func(context.Context) (fleet.Authority, fleetinstall.ServiceIdentity, fleetinstall.RuntimeRelease, error)
}

// InstallController derives a commitment from protected policy and the
// measured pair. Current must repeat the read, including generation, on
// revalidation. Complete reconciles the exact durable worker acknowledgement.
type InstallController struct {
	InstallLocal
	Current  func(context.Context, fleetinstall.FixedBinding) (fleetinstall.DeploymentCommitment, error)
	Complete func(context.Context, fleetinstall.FixedBinding, InstallCommit, InstallAck) error
}

// InstallWorker supplies atomic, generation-fenced publication. Publish must
// independently verify local restrictions and reconcile previous generations.
type InstallWorker struct {
	InstallLocal
	Publish func(context.Context, fleetinstall.FixedBinding, InstallCommit) error
}
