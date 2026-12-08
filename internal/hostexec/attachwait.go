package hostexec

import "time"

// AttachWait is the attach wait of a session's holder as its follow reports it. Waiting is set while the holder holds its
// session lock and has not answered its attach, and Since is the start of its first failed attempt to attach it. A process
// that does not implement AttachWaiter, or whose node sent no report, reads as attached: Waiting is false.
type AttachWait struct {
	Waiting bool
	Since   time.Time
}

// AttachWaiter is a process that reports its attach wait. AttachWait returns the wait as it stands, and a channel that closes
// at the next change in it.
type AttachWaiter interface {
	AttachWait() (AttachWait, <-chan struct{})
}
