package fleetctl

import (
	"fmt"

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
