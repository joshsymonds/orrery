package grants

import "time"

// StallReport is a stall report a granted run's gate makes about its run. Stall is how long the run has stalled, Point the
// stall point its command is read to have, and PointRuns how many runs that point is read from. Ended reports that the
// run has moved on from its stall.
type StallReport struct {
	Stall     time.Duration
	Point     time.Duration
	PointRuns int
	Ended     bool
}

// ReportStall records a stall report for the granted run grant. A report that is not Ended marks the run stalled, and
// wakes its ruling once. Ended lifts only the stall mark, and wakes nothing. A grant that is not a granted run gives
// ErrNotRunning.
func (b *Broker) ReportStall(grant string, report StallReport) error {
	return nil
}
