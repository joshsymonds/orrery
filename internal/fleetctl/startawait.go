package fleetctl

import (
	"fmt"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// StartAwaitError is the error a Keeper answers an await with when the await runs under orreryd's start context: the start
// awaits no host before READY, so the Keeper refuses to wait on one. Host is the host the await was for, and Kind is the
// kind of the Work it would have waited on.
type StartAwaitError struct {
	Host string
	Kind string
}

// Error names the host and the Work's kind, and says that orreryd's start awaits no host before READY.
func (e *StartAwaitError) Error() string {
	return fmt.Sprintf("host %s was awaited for %s work, but orreryd's start awaits no host before READY",
		e.Host, e.Kind)
}

// Is reports whether target is holderhost.ErrUnreachable. A host the start refused to await is unreachable to it, as an
// UnavailableError is, so the error matches it.
func (e *StartAwaitError) Is(target error) bool {
	return target == holderhost.ErrUnreachable
}

// refuseStart returns the StartAwaitError of an await of kind on host that the start context refuses. It calls Config.StartAwait
// once with the host and the kind, and does nothing else: the await stores no item and registers no waiter.
func (k *Keeper) refuseStart(host, kind string) error {
	if k.cfg.StartAwait != nil {
		k.cfg.StartAwait(host, kind)
	}
	return &StartAwaitError{Host: host, Kind: kind}
}

// workKindName returns the kind name that a refusal of work names it by. A Work that carries no kind is named unspecified.
func workKindName(work *fleetv1.Work) string {
	kind, err := workKindOf(work)
	if err != nil {
		kind = fleetv1.WorkKind_WORK_KIND_UNSPECIFIED
	}
	return kindName(kind)
}
