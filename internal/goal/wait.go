package goal

import "time"

// Wake consumes the current wait after the runtime observes a matching event
// or the reconsideration time. It reports whether a continuation became ready.
func (g *State) Wake(reason string, now time.Time) bool {
	return false
}
