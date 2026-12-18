package grants

import "time"

// WakeReason is a fact that wakes the warden: a host with requests waiting and nothing running on it, a waiting request
// that has waited longer than the forecast, a waiting request whose machine's reading shows room for it, an unsized
// request with no reading to judge it by, a check that WardenCheck asked for, a granted run past one of its exceptional
// points, or a request waiting on a host whose state cannot be read.
type WakeReason string

// The reasons a warden wake names. WakeNothingRuns is a host with requests waiting and none running on it.
// WakeBehindForecast is a request that has waited longer than the longest measured run time among the runs on its host.
// WakeRoomUnused is a request that waits for room on a machine whose reading holds what the request is expected to
// cost. WakeNoReading is an unsized request no machine it is judged on has a reading for, which only an admit starts.
// WakeCheck is a check that WardenCheck asked for, once its delay has passed. WakeExceptional is a granted run that has
// passed its failure point or its disaster point, as ExceptionalPoints gives them. WakeHostUnread is a request that
// waits because its host's state cannot be read, once two samples of the host taken while it waited have failed in a
// row. WakeGuidance is a request waiting for a repository whose owner guidance changed (see WakeOwnerGuidance).
const (
	WakeNothingRuns    WakeReason = "nothing runs"
	WakeBehindForecast WakeReason = "behind forecast"
	WakeRoomUnused     WakeReason = "room unused"
	WakeNoReading      WakeReason = "unsized with no reading"
	WakeCheck          WakeReason = "check"
	WakeExceptional    WakeReason = "exceptional run"
	WakeHostUnread     WakeReason = "host unread"
	WakeGuidance       WakeReason = "owner guidance"
)

// WakeFor is what an exceptional wake is for a run: WakeForStall a run that has stalled, WakeForFailure a run that has
// passed its failure point, WakeForDisaster a run that has passed its disaster point, and WakeForLook a run the watch was
// asked to look at again.
type WakeFor string

// The things an exceptional wake is for a run.
const (
	WakeForStall    WakeFor = "stall"
	WakeForFailure  WakeFor = "failure point"
	WakeForDisaster WakeFor = "disaster point"
	WakeForLook     WakeFor = "look"
)

// WokenRun is one run an exceptional wake is for, and For is what it is for. Grant is the run's grant id. Stall is how
// long the run has stalled, StallPoint the stall point its command is read to have, and StallPointRuns how many runs that
// point is read from; they are set for a stall. LookAt is the time the run was asked to be looked at, set for a look.
type WokenRun struct {
	Grant          string
	For            WakeFor
	Stall          time.Duration
	StallPoint     time.Duration
	StallPointRuns int
	LookAt         time.Time
}

// WardenWake is one wake of the warden for Host, at At. Reasons holds the reasons that fired, and Why holds one line per
// fact that fired, each naming the requests that fact concerns. Runs holds the runs the wake is for, one WokenRun each.
type WardenWake struct {
	Host    string
	At      time.Time
	Reasons []WakeReason
	Why     []string
	Runs    []WokenRun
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
// the run has no point. Mark is the mark the watch has put on the run, empty when none. Stalled reports whether the run
// bears the stall mark, and Stall is the stall last reported for it, zero when none was. Admit is the ruling that admitted
// the run's request whatever room its machines had, the zero AdmitRuling when none did. RepositoryHost is the host the
// Repository path is on: the request's Host, or this broker's own host when the request names none.
type BoardRun struct {
	Comparison     string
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
	Stalled        bool
	Stall          time.Duration
	Admit          AdmitRuling
}

// BoardWait is a request waiting for the host of a Board. Request is the id the broker queued it under, and Epic, Ref,
// Project, Kind, Command and Expected say what it runs for, as they do on a BoardRun. Repository and RepositoryHost name
// the repository it belongs to, as they do on a BoardRun. Since is when it queued, and Reason is why it does not run yet.
// ReasonOn is the machine Reason was judged on, empty for a reason no one machine holds (see Wait). Admit is the ruling
// that admits it whatever room its machines have, the zero AdmitRuling when none does.
type BoardWait struct {
	Comparison     string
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
	ReasonOn       string
	Admit          AdmitRuling

	// MemberRejection explains an unresolved answer without changing Reason.
	MemberRejection string `json:"memberRejection,omitempty"`
}
