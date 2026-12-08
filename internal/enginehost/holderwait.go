package enginehost

import "github.com/joshsymonds/orrery/internal/hostexec"

// HolderWait returns the attach wait of session id's re-adopted holder as its follow reports it, and the channel that closes
// at the next change in that wait. It is a stub for now: it returns the zero AttachWait and a nil channel.
func (m *Manager) HolderWait(_ string) (hostexec.AttachWait, <-chan struct{}) {
	return hostexec.AttachWait{}, nil
}
