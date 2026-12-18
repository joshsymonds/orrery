package suite

import (
	"context"
	"errors"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// R8 drives the real broker and a scripted Warden. Two cases share the "fleet"
// group with fleet-join:
//
//   - fleet-contention: two acquisitions arrive from worker-a through that
//     member's own forwarded sessions.sock, so the relay names worker-a and the
//     broker holds both on "awaiting Warden" (grants.WaitWarden). Each wakes the
//     fleet Warden's member step. Its script reads warden_board through
//     `orrery tool`, approves alpha and returns wait for beta. Beta's grant must
//     follow alpha's release and a second ruling, never the wait's timer.
//   - fleet-stall: a stalled and a quietly progressing command run under the
//     controller's host Warden. Only the stalled one may wake it. The script
//     reads warden_board, resolves both grants by part=argv and stops the
//     stalled run. The quiet run must finish untouched.
//
// Verdicts read only the requesters' own streams and the Warden's tool output.
// They never trust the script's text.
const (
	// The worker-a requester (Command): Attempt is a request label, Phase is
	// start, queued, granted or end, and an end's Outcome is released or a
	// Connect code.
	contentionSource = "member"
	acquireEvent     = "acquire"
	// The session that queues the stall case's command runs (Command): Attempt
	// is a run label, Phase is start or end, and an end's Outcome is exit-N,
	// stopped or limit, as `orrery command run` reports it.
	stallSource  = "session"
	commandEvent = "command"
	// The Warden's script (Tool): end Data is the tool's exact stdout. Attempt
	// and the instrumented turn identify one Warden process.
	boardEvent = "warden-board"
	argvEvent  = "warden-argv"
	// The Warden's return (Ruling): Data is the object the script reported.
	// The contention script reports request labels to choices. The stall
	// script reports the structured return it sent.
	choiceEvent = "warden-choice"

	alphaLabel   = "alpha"
	betaLabel    = "beta"
	stalledLabel = "stalled"
	quietLabel   = "quiet"
	// The projects the two acquisitions name. The board's waiting entries are
	// matched to requests by these.
	alphaProject = "contention-alpha"
	betaProject  = "contention-beta"
	// The stall case's synthetic programs, matched in the Warden's argv read.
	stallProbe = "stall-probe"
	quietProbe = "quiet-probe"
)

var (
	contentionRequired = []string{"woken", "board", "cause", "choice", "effect", "recovery", "single-grant"}
	stallRequired      = []string{"woken", "board", "cause", "choice", "effect", "quiet-progress", "settled"}
)

var errContentionPending = errors.New("fleet Warden journey is not driven yet")

func contentionCases() []journeys.Scenario {
	return []journeys.Scenario{contention(), stall()}
}

func contention() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: "fleet-contention", Groups: []string{"fleet"}, Required: contentionRequired,
		Setup:   func(context.Context, journeys.Recorder) error { return errContentionPending },
		Actor:   func(context.Context, journeys.Recorder) error { return errContentionPending },
		Verdict: contentionChecks, Cleanup: rt.close,
	}
}

func stall() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: "fleet-stall", Sad: true, Groups: []string{"fleet"}, Required: stallRequired,
		Setup:   func(context.Context, journeys.Recorder) error { return errContentionPending },
		Actor:   func(context.Context, journeys.Recorder) error { return errContentionPending },
		Verdict: stallChecks, Cleanup: rt.close,
	}
}

func contentionChecks([]journeys.Event) []journeys.Check { return nil }

func stallChecks([]journeys.Event) []journeys.Check { return nil }

// Intervals are measured from the recorder's own elapsed times. A missing
// endpoint leaves the interval out; it is unavailable, not zero.
func contentionIntervals([]journeys.Event) map[string]time.Duration { return nil }

func stallIntervals([]journeys.Event) map[string]time.Duration { return nil }
