package enginehost

import (
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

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

// holderWaiter is a StepAdopter that also reports the attach wait of a session's holder, as Manager does. A StepAdopter that
// is not one reports no wait to its steps.
type holderWaiter interface {
	HolderWait(id string) (hostexec.AttachWait, <-chan struct{})
}

// holderWaitOf returns the HolderWait of the adopter the Steps was readopted with, the reader a re-adopted step's run reads its
// holder's wait with, or nil when that adopter reports no wait.
func (s *Steps) holderWaitOf() func(id string) (hostexec.AttachWait, <-chan struct{}) {
	s.mu.Lock()
	adopter := s.adopter
	s.mu.Unlock()
	waiter, ok := adopter.(holderWaiter)
	if !ok {
		return nil
	}
	return waiter.HolderWait
}
