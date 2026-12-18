package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/cli"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/protocol"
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

// The private world's synthetic pieces. The role file is the only one the
// controller reads from the world's HOME: both Wardens fall back to [warden].
// The pool lives on the requester and has room for both requests, so only the
// Warden's ruling can hold beta. A wait of holdSeconds cannot elapse before the
// world's deadline, so beta's next ruling can only come from alpha's release.
const (
	requester      = "worker-a"
	contentionPool = "contention"
	roleFile       = "/work/home/.config/orrery/role-definitions.toml"
	wardenRoles    = "[warden]\nharness = \"claude\"\nmodel = \"fixture-warden\"\n"
	holdSeconds    = 3600
)

var (
	contentionRequired = []string{"woken", "board", "cause", "choice", "effect", "recovery", "single-grant"}
	stallRequired      = []string{"woken", "board", "cause", "choice", "effect", "quiet-progress", "settled"}
)

// The holder samples a run's pulse, and so its stall, on the wall clock: `orrery holder` builds holder.Config with no
// clock and holder.ChildConfig falls back to SystemClock. A stall reaches the Warden only once it outlasts its command's
// stall point, the longest stall of the command's passing runs, so the case would have to wait in real time. It stays
// red until the holder reads ORRERY_CLOCK and the controller's node runs on a driven clock.
var errStallClock = errors.New("fleet-stall: no driven clock reaches the holder that measures a run's stall")

// errReleased is the cause a requester cancels its own grant stream with.
var errReleased = errors.New("released by its requester")

func contentionCases() []journeys.Scenario {
	return []journeys.Scenario{contention(), stall()}
}

func contention() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: "fleet-contention", Groups: []string{"fleet"}, Required: contentionRequired,
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			if err := writeRoles(); err != nil {
				return err
			}
			return openFleet(ctx, rec, rt, admitAlphaFirst)
		},
		Actor:   func(ctx context.Context, rec journeys.Recorder) error { return contend(ctx, rec, rt) },
		Verdict: contentionChecks, Cleanup: rt.close,
	}
}

func stall() journeys.Scenario {
	return journeys.Scenario{
		Name: "fleet-stall", Sad: true, Groups: []string{"fleet"}, Required: stallRequired,
		Setup:   func(context.Context, journeys.Recorder) error { return errStallClock },
		Actor:   func(context.Context, journeys.Recorder) error { return errStallClock },
		Verdict: stallChecks, Cleanup: func(context.Context) error { return nil },
	}
}

func writeRoles() error {
	if err := os.MkdirAll(filepath.Dir(roleFile), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(roleFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(wardenRoles)
	return errors.Join(err, f.Close())
}

// openFleet is runtime.open for a fleet world with no owner device. Every model launch is held at its start until both
// requests queue, so the Warden's first turn begins after both waited without a sleep. The broker's offers are its own.
func openFleet(ctx context.Context, rec journeys.Recorder, rt *runtime, play script) error {
	var err error
	rt.actors, err = listen(ctx, afterQueued(rec, rt.instrument(rec, play)))
	if err != nil {
		return err
	}
	rt.World, err = fixture.StartFleet(ctx, rec)
	return err
}

func afterQueued(rec journeys.Recorder, next script) script {
	return func(ctx context.Context, t *turn) (string, error) {
		if t.Start {
			for _, label := range []string{alphaLabel, betaLabel} {
				if _, err := rec.Await(ctx, isAcquire(label, "queued")); err != nil {
					return "", err
				}
			}
		}
		return next(ctx, t)
	}
}

// contend holds alpha until the Warden has told beta to wait, then releases it and expects beta's grant.
func contend(ctx context.Context, rec journeys.Recorder, rt *runtime) (err error) {
	if err = memberReady(ctx, rec, rt); err != nil {
		return err
	}
	pid := os.Getpid()
	if pid > math.MaxInt32 {
		return errors.New("requester pid exceeds the wire's int32")
	}
	pools := enginev1connect.NewPoolsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(filepath.Join("/run", requester, "orrery", "orreryd.sock"))),
		cli.SessionBaseURL,
	)
	alpha := poolRequestStart(ctx, rec, pools, alphaLabel, poolRequest(alphaProject, int32(pid)))
	beta := poolRequestStart(ctx, rec, pools, betaLabel, poolRequest(betaProject, int32(pid)))
	defer func() { err = errors.Join(err, alpha.end(), beta.end()) }()
	if err = awaitGrant(ctx, rec, alphaLabel); err != nil {
		return err
	}
	if _, err = rec.Await(ctx, rules(betaLabel, "wait")); err != nil {
		return err
	}
	alpha.release(errReleased)
	if _, err = rec.Await(ctx, isAcquire(alphaLabel, "end")); err != nil {
		return err
	}
	if err = awaitGrant(ctx, rec, betaLabel); err != nil {
		return err
	}
	beta.release(errReleased)
	_, err = rec.Await(ctx, isAcquire(betaLabel, "end"))
	return err
}

// memberReady waits through the product for worker-a's node to take work. Its sessions.sock is bound before then.
func memberReady(ctx context.Context, rec journeys.Recorder, rt *runtime) error {
	hosts := fleetv1connect.NewHostsClient(cli.SessionHTTPClient(rt.Socket()), cli.SessionBaseURL)
	work := &fleetv1.Work{Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{Dir: "/work/" + requester}}}
	res, err := hosts.Call(ctx, connect.NewRequest(&fleetv1.HostsCallRequest{Host: requester, Work: work}))
	if err != nil {
		return err
	}
	if !res.Msg.GetResult().GetOk() {
		return fmt.Errorf("%s took no work: %s", requester, res.Msg.GetResult().GetResultCode())
	}
	rec.Emit(journeys.Event{Source: contentionSource, Kind: journeys.Barrier, Name: "member-ready", Host: requester})
	return nil
}

func poolRequest(project string, pid int32) *enginev1.AcquireRequest {
	ok := []string{"/bin/bash", "-c", "exit 0"}
	return &enginev1.AcquireRequest{
		Project:   project,
		ClientPid: pid,
		Pools: []*enginev1.PoolDefinition{{
			Name: contentionPool, Host: requester, Cap: 1, Members: []string{"slot-a", "slot-b"},
			Wake: ok, WakeLimitSeconds: 10, Status: ok, StatusLimitSeconds: 10, Admit: ok, AdmitLimitSeconds: 10,
		}},
		Needs: []*enginev1.PoolNeed{{Pool: contentionPool, Count: 1}},
	}
}

type acquisition struct {
	release context.CancelCauseFunc
	done    chan error
	once    sync.Once
	err     error
}

func poolRequestStart(
	ctx context.Context, rec journeys.Recorder, pools enginev1connect.PoolsClient, label string,
	msg *enginev1.AcquireRequest,
) *acquisition {
	held, release := context.WithCancelCause(ctx)
	a := &acquisition{release: release, done: make(chan error, 1)}
	go func() { a.done <- hold(held, rec, pools, label, msg) }()
	return a
}

// end releases the grant if it still stands and returns how its stream ended, once.
func (a *acquisition) end() error {
	a.once.Do(func() {
		a.release(errReleased)
		a.err = <-a.done
	})
	return a.err
}

// hold records the request's own stream. Only a release after the grant ends it as released.
func hold(
	ctx context.Context, rec journeys.Recorder, pools enginev1connect.PoolsClient, label string,
	msg *enginev1.AcquireRequest,
) error {
	event := func(phase string) journeys.Event {
		return journeys.Event{
			Source: contentionSource, Kind: journeys.Command, Name: acquireEvent, Host: requester,
			Attempt: label, Phase: phase,
		}
	}
	start := rec.Emit(event("start"))
	granted := false
	stream, err := pools.Acquire(ctx, connect.NewRequest(msg))
	if err == nil {
		granted, err = follow(rec, stream, event, start.ID)
	}
	released := errors.Is(context.Cause(ctx), errReleased)
	end := event("end")
	end.Cause = start.ID
	switch {
	case granted && released:
		end.Outcome, err = "released", nil
	case errors.Is(err, errStopped):
		end.Outcome = "stopped"
	case err != nil:
		end.Outcome = connect.CodeOf(err).String()
	default:
		end.Outcome, err = "closed", fmt.Errorf("%s: the grant stream closed before its release", label)
	}
	rec.Emit(end)
	if released {
		// A release before the grant is the actor's own failure path, which already returned its error.
		return nil
	}
	return err
}

var errStopped = errors.New("the broker stopped the grant")

func follow(
	rec journeys.Recorder, stream *connect.ServerStreamForClient[enginev1.AcquireResponse],
	event func(string) journeys.Event, cause string,
) (bool, error) {
	granted, queued := false, false
	for stream.Receive() {
		var e journeys.Event
		switch stream.Msg().GetEvent().(type) {
		case *enginev1.AcquireResponse_Queued:
			if queued {
				continue
			}
			queued, e = true, event("queued")
		case *enginev1.AcquireResponse_Granted:
			granted, e = true, event("granted")
		case *enginev1.AcquireResponse_Stop:
			return granted, errors.Join(errStopped, stream.Close())
		default:
			continue
		}
		e.Cause = cause
		rec.Emit(e)
	}
	return granted, errors.Join(stream.Err(), stream.Close())
}

func awaitGrant(ctx context.Context, rec journeys.Recorder, label string) error {
	granted, ended := isAcquire(label, "granted"), isAcquire(label, "end")
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return granted(e) || ended(e) })
	if err != nil {
		return err
	}
	if e.Phase != "granted" {
		return fmt.Errorf("%s ended %s before its grant", label, e.Outcome)
	}
	return nil
}

// The member step lists its offers as "row N request=<quoted id> ...". Row numbers bind only within that step.
var offerRow = regexp.MustCompile(`(?m)^row (\d+) request=("(?:[^"\\]|\\.)*")`)

type memberRuling struct {
	Rows    []int  `json:"rows"`
	Choice  string `json:"choice"`
	Place   int    `json:"place"`
	Reason  string `json:"reason"`
	Seconds int    `json:"seconds"`
}

// admitAlphaFirst is the scripted fleet Warden. It names requests from its board read, never from the prompt alone:
// alpha is approved, and beta waits while alpha is anywhere on the board.
func admitAlphaFirst(_ context.Context, t *turn) (string, error) {
	rows := offerRow.FindAllStringSubmatch(t.Prompt, -1)
	if len(rows) == 0 {
		return "", errors.New("not a member admission turn")
	}
	board, err := t.wardenBoard(boardEvent, nil)
	if err != nil {
		return "", err
	}
	projects := make(map[string]string, len(board.GetEntries()))
	alphaHeld := false
	for _, e := range board.GetEntries() {
		projects[e.GetRequest()] = e.GetProject()
		alphaHeld = alphaHeld || e.GetProject() == alphaProject
	}
	labels := map[string]string{alphaProject: alphaLabel, betaProject: betaLabel}
	choices := make(map[string]string, len(rows))
	decisions := make([]memberRuling, 0, len(rows))
	for _, row := range rows {
		n, atoiErr := strconv.Atoi(row[1])
		id, unquoteErr := strconv.Unquote(row[2])
		if atoiErr != nil || unquoteErr != nil {
			return "", errors.Join(atoiErr, unquoteErr)
		}
		label, ok := labels[projects[id]]
		if !ok {
			return "", fmt.Errorf("offer row %d is not a contention request", n)
		}
		d := memberRuling{Rows: []int{n}, Choice: "approve", Place: 1, Reason: "the pool has room for " + label}
		if label == betaLabel && alphaHeld {
			d = memberRuling{Rows: []int{n}, Choice: "wait", Seconds: holdSeconds,
				Reason: "alpha holds the pool; look again on its release"}
		}
		choices[label] = d.Choice
		decisions = append(decisions, d)
	}
	if t.Structured, err = json.Marshal(struct {
		Status    string         `json:"status"`
		Decisions []memberRuling `json:"decisions"`
	}{"done", decisions}); err != nil {
		return "", err
	}
	data, err := json.Marshal(choices)
	if err != nil {
		return "", err
	}
	t.rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Ruling, Name: choiceEvent, Attempt: t.Attempt, Data: data})
	return "Ruled on the offered rows.", nil
}

// wardenBoard reads the board through the step's own `orrery tool` and records the exact stdout.
func (t *turn) wardenBoard(name string, input []byte) (*enginev1.WardenBoardResponse, error) {
	e := journeys.Event{Source: "peer", Kind: journeys.Tool, Name: name, Attempt: t.Attempt, Phase: "start"}
	start := t.rec.Emit(e)
	out, err := t.call(input, "/bin/orrery", "tool", "warden_board")
	e.Phase, e.Cause, e.Outcome, e.Data = "end", start.ID, "ok", out
	if err != nil {
		e.Outcome = "failed"
	}
	t.rec.Emit(e)
	if err != nil {
		return nil, err
	}
	board, ok := parseBoard(out)
	if !ok {
		return nil, errors.New("warden_board printed no board")
	}
	return board, nil
}

func contentionChecks(events []journeys.Event) []journeys.Check {
	rs := wardenRulings(events)
	choices := make([]map[string]string, len(rs))
	parsed := len(rs) > 0
	for i, r := range rs {
		parsed = json.Unmarshal(r.data, &choices[i]) == nil && len(choices[i]) > 0 && parsed
	}
	boards, caused := parsed, parsed
	for i, r := range rs {
		board, read := boardBefore(events, r.attempt, r.at)
		boards = boards && read
		for label := range choices[i] {
			caused = caused && read && awaitingWarden(board, projectOf(label))
		}
	}
	firstChoice := func(label string) (string, int) {
		for i, r := range rs {
			if c, ok := choices[i][label]; ok {
				return c, r.at
			}
		}
		return "", -1
	}
	alphaChoice, alphaRuled := firstChoice(alphaLabel)
	betaChoice, _ := firstChoice(betaLabel)
	alphaGrant := slices.IndexFunc(events, isAcquire(alphaLabel, "granted"))
	alphaEnd := slices.IndexFunc(events, isAcquire(alphaLabel, "end"))
	released := alphaEnd >= 0 && events[alphaEnd].Outcome == "released"
	betaGrant := slices.IndexFunc(events, isAcquire(betaLabel, "granted"))
	betaEnd := slices.IndexFunc(events, isAcquire(betaLabel, "end"))
	second := -1
	for i, r := range rs {
		if r.at > alphaEnd && choices[i][betaLabel] == "approve" {
			second = r.at
			break
		}
	}
	wake := slices.IndexFunc(events, isTurnStart)
	alphaQueued := slices.IndexFunc(events, isAcquire(alphaLabel, "queued"))
	betaQueued := slices.IndexFunc(events, isAcquire(betaLabel, "queued"))
	return []journeys.Check{
		{Name: "woken", Pass: wake >= 0 && alphaQueued >= 0 && betaQueued >= 0 && alphaQueued < wake && betaQueued < wake},
		{Name: "board", Pass: boards},
		{Name: "cause", Pass: caused},
		{Name: "choice", Pass: parsed && alphaChoice == "approve" && betaChoice == "wait"},
		{Name: "effect", Pass: alphaRuled >= 0 && alphaGrant > alphaRuled && released && alphaEnd > alphaGrant &&
			(betaGrant < 0 || betaGrant > alphaEnd)},
		{Name: "recovery", Pass: released && second > alphaEnd && betaGrant > second && betaEnd > betaGrant &&
			events[betaEnd].Outcome == "released"},
		{Name: "single-grant", Pass: countOf(events, isAcquire(alphaLabel, "granted")) == 1 &&
			countOf(events, isAcquire(betaLabel, "granted")) == 1},
	}
}

// stallAnswer is the part of the host Warden's structured return the verdict reads.
type stallAnswer struct {
	Status string `json:"status"`
	Choice string `json:"choice"`
	Run    string `json:"run"`
}

func stallChecks(events []journeys.Event) []journeys.Check {
	rs := wardenRulings(events)
	boards, caused, chose, stop := len(rs) > 0, len(rs) > 0, false, -1
	for i, r := range rs {
		var ret stallAnswer
		ok := json.Unmarshal(r.data, &ret) == nil
		board, read := boardBefore(events, r.attempt, r.at)
		argv := argvBefore(events, r.attempt, r.at)
		resolved := read
		for _, e := range board.GetEntries() {
			if e.GetState() == "running" {
				_, has := argv[e.GetGrant()]
				resolved = resolved && has
			}
		}
		boards = boards && resolved
		caused = caused && ok && read && runningGrant(board, ret.Run) && program(argv[ret.Run]) == stallProbe
		if i == 0 && ok && ret.Status == "done" && ret.Choice == "stop" {
			chose, stop = true, r.at
		}
	}
	wake := slices.IndexFunc(events, isTurnStart)
	stalledStart := slices.IndexFunc(events, isCommandRun(stalledLabel, "start"))
	quietStart := slices.IndexFunc(events, isCommandRun(quietLabel, "start"))
	stalledEnd := slices.IndexFunc(events, isCommandRun(stalledLabel, "end"))
	quietEnd := slices.IndexFunc(events, isCommandRun(quietLabel, "end"))
	return []journeys.Check{
		{Name: "woken", Pass: wake >= 0 && stalledStart >= 0 && quietStart >= 0 && stalledStart < wake &&
			quietStart < wake},
		{Name: "board", Pass: boards},
		{Name: "cause", Pass: caused},
		{Name: "choice", Pass: chose},
		{Name: "effect", Pass: stop >= 0 && stalledEnd > stop && events[stalledEnd].Outcome == "stopped"},
		{Name: "quiet-progress", Pass: stop >= 0 && quietEnd > stop && events[quietEnd].Outcome == "exit-0" &&
			countOf(events, isCommandRun(quietLabel, "end")) == 1},
		{Name: "settled", Pass: countOf(events, isTurnStart) == 1 && len(rs) == 1},
	}
}

// Intervals are measured from the recorder's own elapsed times. A missing
// endpoint leaves the interval out; it is unavailable, not zero.
func contentionIntervals(events []journeys.Event) map[string]time.Duration {
	out := map[string]time.Duration{}
	queued := slices.IndexFunc(events, isAcquire(betaLabel, "queued"))
	granted := slices.IndexFunc(events, isAcquire(betaLabel, "granted"))
	released := slices.IndexFunc(events, isAcquire(alphaLabel, "end"))
	if queued >= 0 && granted > queued {
		out["wait"] = events[granted].Elapsed - events[queued].Elapsed
	}
	if released >= 0 && granted > released && events[released].Outcome == "released" {
		out["recovery"] = events[granted].Elapsed - events[released].Elapsed
	}
	return out
}

func stallIntervals(events []journeys.Event) map[string]time.Duration {
	out := map[string]time.Duration{}
	wake := slices.IndexFunc(events, isTurnStart)
	started := slices.IndexFunc(events, isCommandRun(stalledLabel, "start"))
	ended := slices.IndexFunc(events, isCommandRun(stalledLabel, "end"))
	if started >= 0 && wake > started {
		out["wait"] = events[wake].Elapsed - events[started].Elapsed
	}
	if wake >= 0 && ended > wake {
		out["recovery"] = events[ended].Elapsed - events[wake].Elapsed
	}
	return out
}

func isAcquire(label, phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Source == contentionSource && e.Kind == journeys.Command && e.Name == acquireEvent &&
			e.Attempt == label && e.Phase == phase
	}
}

func isCommandRun(label, phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Source == stallSource && e.Kind == journeys.Command && e.Name == commandEvent &&
			e.Attempt == label && e.Phase == phase
	}
}

func isTurnStart(e journeys.Event) bool {
	return e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "start"
}

// rules matches a contention ruling that gives label the choice.
func rules(label, choice string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		var choices map[string]string
		return e.Source == "peer" && e.Kind == journeys.Ruling && e.Name == choiceEvent &&
			json.Unmarshal(e.Data, &choices) == nil && choices[label] == choice
	}
}

func countOf(events []journeys.Event, match func(journeys.Event) bool) int {
	n := 0
	for _, e := range events {
		if match(e) {
			n++
		}
	}
	return n
}

type wardenRuling struct {
	at      int
	attempt string
	data    []byte
}

func wardenRulings(events []journeys.Event) []wardenRuling {
	var out []wardenRuling
	for i, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Ruling && e.Name == choiceEvent {
			out = append(out, wardenRuling{at: i, attempt: e.Attempt, data: e.Data})
		}
	}
	return out
}

// boardBefore returns the newest board the attempt itself read through the tool before index end.
func boardBefore(events []journeys.Event, attempt string, end int) (*enginev1.WardenBoardResponse, bool) {
	started := false
	var board *enginev1.WardenBoardResponse
	for _, e := range events[:end] {
		if e.Source != "peer" || e.Kind != journeys.Tool || e.Name != boardEvent || e.Attempt != attempt {
			continue
		}
		switch {
		case e.Phase == "start":
			started = true
		case e.Phase == "end" && e.Outcome == "ok" && started:
			if read, ok := parseBoard(e.Data); ok {
				board = read
			}
		}
	}
	return board, board != nil
}

// argvBefore returns each grant's arguments the attempt resolved with part=argv before index end.
func argvBefore(events []journeys.Event, attempt string, end int) map[string][]string {
	argv := map[string][]string{}
	for _, e := range events[:end] {
		if e.Source != "peer" || e.Kind != journeys.Tool || e.Name != argvEvent || e.Attempt != attempt ||
			e.Phase != "end" || e.Outcome != "ok" {
			continue
		}
		read, ok := parseBoard(e.Data)
		if !ok {
			continue
		}
		for _, d := range read.GetDetails() {
			if grant, found := strings.CutPrefix(d.GetKey(), "argv:"); found && d.GetKind() == "argv" {
				argv[grant] = d.GetArgv()
			}
		}
	}
	return argv
}

func parseBoard(data []byte) (*enginev1.WardenBoardResponse, bool) {
	var board enginev1.WardenBoardResponse
	if err := protojson.Unmarshal(bytes.TrimSpace(data), &board); err != nil {
		return nil, false
	}
	return &board, true
}

func projectOf(label string) string {
	switch label {
	case alphaLabel:
		return alphaProject
	case betaLabel:
		return betaProject
	}
	return ""
}

func awaitingWarden(board *enginev1.WardenBoardResponse, project string) bool {
	return project != "" && slices.ContainsFunc(board.GetEntries(), func(e *enginev1.WardenEntry) bool {
		return e.GetProject() == project && e.GetState() == "waiting" && e.GetReason() == string(grants.WaitWarden)
	})
}

func runningGrant(board *enginev1.WardenBoardResponse, grant string) bool {
	return grant != "" && slices.ContainsFunc(board.GetEntries(), func(e *enginev1.WardenEntry) bool {
		return e.GetGrant() == grant && e.GetState() == "running"
	})
}

func program(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return filepath.Base(argv[0])
}
