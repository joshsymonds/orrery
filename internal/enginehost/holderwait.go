package enginehost

import (
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// awaitingReasonPrefix starts the reason a session whose re-adoption waits for its holder's answer records (see AwaitingHolderReason).
const awaitingReasonPrefix = "awaiting its holder's answer since "

// AwaitingHolderReason returns the reason a session records while its re-adoption waits for its holder's answer, since the time its
// wait began, in RFC 3339 UTC. The server lists it as the session's summary (see IsAwaitingHolderReason).
func AwaitingHolderReason(since time.Time) string {
	return awaitingReasonPrefix + since.UTC().Format(time.RFC3339)
}

// IsAwaitingHolderReason reports whether reason is one AwaitingHolderReason returns.
func IsAwaitingHolderReason(reason string) bool {
	return strings.HasPrefix(reason, awaitingReasonPrefix)
}

// HolderWait returns the attach wait of session id's holder as its process reports it, and the channel that closes at the next
// change in that wait. The process is the live session's, or the one of a re-adoption that waits for its holder's answer (see
// readoptHolder). A session with no process that reports a wait reads as attached, and its channel is nil.
func (m *Manager) HolderWait(id string) (hostexec.AttachWait, <-chan struct{}) {
	m.mu.Lock()
	live, waiting := m.sessions[id], m.attachWaits[id]
	var process holderhost.Process
	if live != nil {
		process = live.process
	}
	m.mu.Unlock()
	if live == nil && waiting != nil {
		return waiting.attachWait()
	}
	return processWait(process)
}
