package hostexec

import "time"

// Stall is the stall report of a gate as its follow last reported it. Stalled is true while the run is stalled: Stall is
// then how long it has stalled, counted to the newest sample of its pulse, and Point and PointRuns are the stall point its
// command is judged against and the number of passing runs that point is read from. Stalled false with a zero Stall reads
// as no report, and Stalled false after a report means that progress ended the reported stall.
type Stall struct {
	Stalled   bool
	Stall     time.Duration
	Point     time.Duration
	PointRuns int
}

// StallWatcher is a process that reports its gate's stall. Stall returns the report as it stands, and a channel that
// closes at the next change in it.
type StallWatcher interface {
	Stall() (Stall, <-chan struct{})
}
