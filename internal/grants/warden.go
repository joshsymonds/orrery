package grants

import "time"

// WakeReason is a fact that wakes the warden: a host with requests waiting and nothing running on it, a running request
// that is behind what it was expected to cost, a check that WardenCheck asked for, a granted run past one of its
// exceptional points, or a request waiting on a host whose state cannot be read.
type WakeReason string

// The reasons a warden wake names. WakeNothingRuns is a host with requests waiting and none running on it.
// WakeBehindForecast is a running request that has taken longer than its expectation says it should. WakeCheck is a
// check that WardenCheck asked for, once its delay has passed. WakeExceptional is a granted run that has passed its
// failure point or its disaster point, as ExceptionalPoints gives them. WakeHostUnread is a request that waits because
// its host's state cannot be read, once two samples of the host taken while it waited have failed in a row.
// WakeGuidance is a request waiting for a repository whose owner guidance changed (see WakeOwnerGuidance).
const (
	WakeNothingRuns    WakeReason = "nothing runs"
	WakeBehindForecast WakeReason = "behind forecast"
	WakeCheck          WakeReason = "check"
	WakeExceptional    WakeReason = "exceptional run"
	WakeHostUnread     WakeReason = "host unread"
	WakeGuidance       WakeReason = "owner guidance"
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
// it runs for, where Ref is its unit: a capture id, a step id or a node check id. Task is the label T<n> of the task of
// its epic, empty when none, Repository is the absolute path of the repository it belongs to on its host, and Workspace
// is the directory it runs in. Kind and Command say what it runs, and Expected is what it was expected to cost. Current
// is its memory in bytes as the last sample read it, and CurrentSeen reports whether a sample read it. Since is when the
// run began. Limit is the time limit the run was given, zero for none. Machine is the machine the run reported it runs
// on, empty until it reports one. Normal is the normal run time of its command, NormalRuns how many runs that normal
// time is read from, and Point and Disaster are the exceptional points of the run as offsets from Since, zero when
// the run has no point. Mark is the mark the watch has put on the run, empty when none. Admit is the ruling that admitted
// the run's request although its host's state could not be read, the zero UnreadAdmit when none did. RepositoryHost is
// the host the Repository path is on: the request's Host, or this broker's own host when the request names none.
type BoardRun struct {
	Grant          string
	Epic           string
	Ref            string
	Project        string
	Task           string
	Repository     string
	RepositoryHost string
	Workspace      string
	Kind           Kind
	Command        []string
	Expected       Expectation
	Current        uint64
	CurrentSeen    bool
	Since          time.Time
	Limit          time.Duration
	Machine        string
	Normal         time.Duration
	NormalRuns     int
	Point          time.Duration
	Disaster       time.Duration
	Mark           RunMark
	Admit          UnreadAdmit
}

// BoardWait is a request waiting for the host of a Board. Request is the id the broker queued it under, and Epic, Ref,
// Project, Kind, Command and Expected say what it runs for, as they do on a BoardRun. Repository and RepositoryHost name
// the repository it belongs to, as they do on a BoardRun. Since is when it queued, and Reason is why it does not run yet.
// Admit is the ruling that admits it although its host's state cannot be read, the zero UnreadAdmit when none does.
type BoardWait struct {
	Request        string
	Epic           string
	Ref            string
	Project        string
	Repository     string
	RepositoryHost string
	Kind           Kind
	Command        []string
	Expected       Expectation
	Since          time.Time
	Reason         WaitReason
	Admit          UnreadAdmit
}
