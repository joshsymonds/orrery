package fleettransport

import (
	"context"
	"os"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// OwnerConnection binds one verified session image to a destination-owned
// supervisor. Recheck the endpoint and exact current grant independently at
// the destination. Neither the image digest nor possession of fd 4 suffices.
type OwnerConnection struct {
	Endpoint Endpoint
	Fence    *wire.Fence
	Grant    Grant
}

// OwnerHandoff supplies only an already connected descriptor (caller closes)
// for the pinned helper on existing local or SSH reach. No listening address,
// project command or forwarded credentials. Disconnect detaches one subscriber.
type OwnerHandoff interface {
	ConnectOwner(context.Context, OwnerConnection) (*os.File, error)
}

// OwnerFactory runs at the destination only. Recover one NewWorker per
// protected root before handing out sessions. The owner, not the session,
// provides WorkerAuthority, scope and busy custody across reconnects.
type OwnerFactory func(context.Context, WorkerConfig) (OwnerHandoff, error)

// RecoverableController adds the private restart index, not a launch path.
type RecoverableController interface {
	Controller
	Pending(context.Context) ([]Key, error)
}

var _ RecoverableController = (*JournalController)(nil)
