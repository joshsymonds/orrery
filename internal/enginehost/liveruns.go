package enginehost

import "context"

// LiveRun is what the engine knows of a run that is live on its host now: Grant is the grant the run holds, Host is the
// host it runs on, and Dir is the directory it runs in. Machine is the machine it reported, empty until it reports one.
// Newest is the newest line it has printed, and KeyLines are the lines of its output that name what it is doing.
type LiveRun struct {
	Grant    string
	Host     string
	Dir      string
	Machine  string
	Newest   string
	KeyLines []string
}

// LiveRuns keeps the runs that are live on the engine's hosts, so that the exceptional-run watch can read each one's
// newest output as it runs. It passes the machine a run reports to the report function it was made with.
type LiveRuns struct {
	report func(grant, machine string)
}

// NewLiveRuns returns a LiveRuns that calls report with the grant and the machine of each run that reports its machine.
func NewLiveRuns(report func(grant, machine string)) *LiveRuns {
	return &LiveRuns{report: report}
}

// Live returns the live run that holds grant, and whether one does. It reads the run's newest output and its key lines
// as they stand when the call is made.
func (*LiveRuns) Live(_ context.Context, _ string) (LiveRun, bool) {
	// Stub: no run is live until the exceptional-run watch is built.
	return LiveRun{}, false
}
