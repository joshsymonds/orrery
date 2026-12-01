package grants

import "time"

// WakeReason is a fact that wakes the warden: a host with requests waiting and nothing running on it, a running request
// that is behind what it was expected to cost, or a check that WardenCheck asked for.
type WakeReason string

// The reasons a warden wake names. WakeNothingRuns is a host with requests waiting and none running on it.
// WakeBehindForecast is a running request that has taken longer than its expectation says it should. WakeCheck is a
// check that WardenCheck asked for, once its delay has passed.
const (
	WakeNothingRuns    WakeReason = "nothing runs"
	WakeBehindForecast WakeReason = "behind forecast"
	WakeCheck          WakeReason = "check"
)

// WardenWake is one wake of the warden for Host, at At. Reasons holds the reasons that fired, and Why holds one line per
// fact that fired, each naming the requests that fact concerns.
type WardenWake struct {
	Host    string
	At      time.Time
	Reasons []WakeReason
	Why     []string
}

// Board is a host's board at At: the requests running on the host, the requests waiting for it in queue order, and the
// host's last sample.
type Board struct {
	Host    string
	At      time.Time
	Running []BoardRun
	Waiting []BoardWait
	Sample  HostSample
}

// BoardRun is a granted request running on the host of a Board. Grant is its grant id, and Epic, Ref and Project say what
// it runs for, where Ref is its unit: a capture id, a step id or a node check id. Kind and Command say what it runs, and
// Expected is what it was expected to cost. Current is its memory in bytes as the last sample read it, and CurrentSeen
// reports whether a sample read it. Since is when the run began.
type BoardRun struct {
	Grant       string
	Epic        string
	Ref         string
	Project     string
	Kind        Kind
	Command     []string
	Expected    Expectation
	Current     uint64
	CurrentSeen bool
	Since       time.Time
}

// BoardWait is a request waiting for the host of a Board. Request is the id the broker queued it under, and Epic, Ref,
// Project, Kind, Command and Expected say what it runs for, as they do on a BoardRun. Since is when it queued, and Reason
// is why it does not run yet.
type BoardWait struct {
	Request  string
	Epic     string
	Ref      string
	Project  string
	Kind     Kind
	Command  []string
	Expected Expectation
	Since    time.Time
	Reason   WaitReason
}
