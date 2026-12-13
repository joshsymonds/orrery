package fleet

import (
	"context"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Selection comes from the requester and trusted controller installation,
// never the project file. An empty InstalledCommit means no installed source
// was selected. CommonDir belongs to Repository, not an arbitrary ref supplier.
type Selection struct {
	Repository      string
	CommonDir       string
	CodeCommit      string
	InstalledCommit string
	RequiredProfile string
	RequiredSource  fleetv1.FleetSource
	Edits           []Edit
}

// Edit binds the allowed delta from the code commit, including deletions.
type Edit struct {
	Path    string
	SHA256  string
	Deleted bool
}

// Resolution is the result of read-only local object lookup. No declaration
// is different from a failed lookup. Draft bytes never enter this interface.
type Resolution struct {
	Source      fleetv1.FleetSource
	Code        *fleetv1.FleetRevision
	Declaration *fleetv1.FleetRevision
	Manifest    *Declaration
	LockSHA256  map[string]string // by lock path in the pinned code tree
}

// Resolver reads only immutable local Git objects from the requesting repository.
type Resolver interface {
	Resolve(context.Context, Selection) (Resolution, error)
}

// Binding carries the real occurrence keys and independent controller pins.
// A reproduction has its own key and a reference to the original work.
type Binding struct {
	Selection    Selection
	RequestID    string
	Arrived      time.Time
	Keys         []*fleetv1.FleetWorkKey
	Reproduces   *fleetv1.FleetWorkKey
	Argv         []string
	Origin       *fleetv1.FleetMachine
	Runner       *fleetv1.FleetComponent
	Capabilities *fleetv1.FleetComponent
	Policy       *fleetv1.FleetComponent
}

// Binder resolves anew for Revalidate and refuses every changed pin. Only
// genuinely unconfigured work may produce a legacy, origin-only request.
// Failure yields no request, never an instruction to execute locally.
type Binder interface {
	Bind(context.Context, Binding) (*fleetv1.FleetRequest, error)
	Revalidate(context.Context, Binding, *fleetv1.FleetRequest) error
}
