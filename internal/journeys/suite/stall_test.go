package suite

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

// fleet-stall runs two real `orrery command run`s from two Director conversations of a private world. Each turn is a
// script whose actions run inside the conversation's own peer (t.call), so each command is queued as that
// conversation, granted by the real broker, run by the controller node's holder and measured by the holder's pulse.
//
// Each probe first runs once to pass with a stall of three seconds, so CommandStallPoint gives its command a stall
// point read from one passing run. The measured runs then share the gate pool: the quiet probe moves data with no
// output and progresses at every pulse sample, and the stall probe blocks until it is stopped. Only the stall outlasts
// its point, so only it is reported to the broker and wakes the controller's host Warden. The scripted Warden reads its
// board and each running grant's argv through `orrery tool warden_board` and returns stop for the stall probe's grant.
// The quiet run is released once the stalled run has ended.
//
// The holder samples on the wall clock (holder.SystemClock), so the case waits in real time for the stall to outlast
// its point: about the calibration stall plus two pulse samples. Every other ordering is an event barrier or a pipe.
//
// The project mirrors Orrery's own .orrery/project.toml: a runner whose machines class no host of the world is in.
// A command of a project with runners has the host that asks for it as its first candidate, so the broker places it
// on the controller, and the holder samples the run's process tree. An unplaced, unscoped run has no pulse at all.
const (
	// stallPipes holds the pipes the journey drives the probes through. The probes only read and write them.
	stallPipes = "/work/stall"
	// holdPipe is never opened for writing, so the stall probe blocks opening it until it is stopped.
	holdPipe = stallPipes + "/stall.hold"
	// runningPipe carries the quiet probe's line once its progress has begun, and releasePipe the journey's release.
	runningPipe = stallPipes + "/quiet.running"
	releasePipe = stallPipes + "/quiet.release"
	runningLine = "running\n"
	// canceledLine unblocks the journey's own read of runningPipe when the actor stops first.
	canceledLine = "canceled\n"
	// quietRunning is the barrier the stalled run's measured run starts after.
	quietRunning = "quiet-running"

	// The modes a probe reads, one line per run, from its mode pipe. Its argv stays the same, so every run of a
	// probe is one command with one stall point.
	calibrateMode = "calibrate"
	stallMode     = "stall"
	progressMode  = "progress"

	// probeDir holds the probes in the synthetic project.
	probeDir = "probes"
	// stallLimit bounds each run. It is far past the stall point, so only the Warden can end the stalled run in time.
	stallLimit = 30
	// statusMark heads the line the wrapper prints with the verb's exit status.
	statusMark = "journey-command-status"
	// commandWrapper runs `orrery command run` and keeps what it reports: its stderr lines and its exit status.
	commandWrapper = `"$@" 2>&1; printf '\n` + statusMark + ` %d\n' "$?"`
)

// stallRoles gives the conversations and the host Warden fixture models of the claude harness.
const stallRoles = "[director]\nharness = \"claude\"\nmodel = \"fixture-claude\"\n\n" + wardenRoles

const stallProjectTOML = `# The stall journey's project. Its runner names a class no host of the world is in, so a command's only candidate
# is the host that asks for it, where the broker places it, as a project with runners places commands on Vermissian.
[release]
then = "origin's main contains the released commit."

[[release.steps]]
step = "1 Fast-forward origin's main to the release candidate and push it, never forced."
target = "origin, branch main"
undo = "Push a revert of the change to main."
kind = "push-main"
branch = "main"

[[release.runners]]
name = "box"
argv = ["/bin/false"]
note = "No host of the journey's world is in this class, so every command runs on the host that asks for it."
machines = ["journey-remote"]
machine_env = "JOURNEY_MACHINE"

# The gate pool every command takes a member from: two on the controller, one for each run at once.
[pools.gate]
host = "controller"
cap = 2
members = ["slot-a", "slot-b"]
wake = ["/bin/bash", "-c", "exit 0"]
wake_limit = 10
status = ["/bin/bash", "-c", "exit 0"]
status_limit = 10
admit = ["/bin/bash", "-c", "exit 0"]
admit_limit = 10
`

var (
	// stallWake matches each exceptional run the host Warden's prompt rules on, and what woke it.
	stallWake = regexp.MustCompile(`(?m)^- Grant ([^\s,]+), mark [^\n]*\n  Woken by: ([^\n]*)`)
	// verbStatus and verbEnd read the wrapper's status line and the verb's line for a run that did not exit.
	verbStatus = regexp.MustCompile(`(?m)^` + statusMark + ` (\d+)$`)
	verbEnd    = regexp.MustCompile(`(?m)^orrery: command c\d+ (stopped|limit): `)
)

func modePipe(probe string) string { return filepath.Join(stallPipes, probe+".mode") }

func stallProject() map[string]string {
	return map[string]string{
		".orrery/project.toml": stallProjectTOML,
		probeDir + "/" + stallProbe: `#!/bin/bash
# The stall journey's stalled command. calibrate stalls for three seconds and passes, which gives the command its stall
# point. stall blocks opening a pipe no one writes, with no progress, until it is stopped.
set -u
IFS= read -r mode <` + modePipe(stallProbe) + `
case $mode in
` + calibrateMode + `) exec sleep 3 ;;
` + stallMode + `) exec cat ` + holdPipe + ` ;;
esac
exit 2
`,
		probeDir + "/" + quietProbe: `#!/bin/bash
# The stall journey's quietly progressing command. calibrate stalls for three seconds and passes, which gives the
# command its stall point. progress moves data with no output, so each pulse sample sees progress, says it runs, and
# ends once the journey releases it.
set -u
IFS= read -r mode <` + modePipe(quietProbe) + `
case $mode in
` + calibrateMode + `) exec sleep 3 ;;
` + progressMode + `)
	dd if=/dev/zero of=/dev/null bs=64K 2>/dev/null &
	pump=$!
	printf '` + strings.TrimSuffix(runningLine, "\n") + `\n' >` + runningPipe + `
	IFS= read -r _ <` + releasePipe + `
	kill "$pump"
	wait "$pump"
	exit 0
	;;
esac
exit 2
`,
	}
}

// stallSession is one Director conversation and the probe its turn runs. afterQuiet holds its measured run until the
// quiet run is running, so both runs are running when the stall is judged.
type stallSession struct {
	id, label, probe, mode string
	afterQuiet             bool
}

func (s stallSession) prompt() string { return "Run " + s.probe + " through orrery command run." }

func stallSessions() []stallSession {
	return []stallSession{
		{id: "a1e7a1e7a1e7a1e7a1e7a1e7a1e7a1e7", label: quietLabel, probe: quietProbe, mode: progressMode},
		{
			id: "57a11ed057a11ed057a11ed057a11ed0", label: stalledLabel, probe: stallProbe, mode: stallMode,
			afterQuiet: true,
		},
	}
}

// stallWorld is the fleet-stall case's world, its scripted participants and the pipes that drive the probes.
type stallWorld struct {
	rt       *runtime
	sessions []stallSession
	modes    map[string]*os.File
	release  *os.File

	mu sync.Mutex
	// abort ends the actor with a participant's failure, once the actor runs; early keeps one from before.
	abort  context.CancelCauseFunc
	early  error
	played map[string]bool
}

func stallScenario() journeys.Scenario {
	sw := &stallWorld{rt: new(runtime), sessions: stallSessions(), played: map[string]bool{}}
	return withIntervals(journeys.Scenario{
		Name: "fleet-stall", Sad: true, Groups: []string{"fleet"}, Required: stallRequired(),
		Setup: sw.setup, Actor: sw.act, Verdict: stallChecks, Cleanup: sw.close,
	}, stallSpans()...)
}

// setup installs the roles, makes the pipes and starts a world whose node has sent its first health, so the broker
// can judge a command on the controller from the first request.
func (sw *stallWorld) setup(ctx context.Context, rec journeys.Recorder) error {
	if err := os.MkdirAll(filepath.Dir(roleFile), 0o700); err != nil {
		return err
	}
	if err := routeWrite(roleFile, stallRoles); err != nil {
		return err
	}
	if err := sw.openPipes(); err != nil {
		return err
	}
	var err error
	if sw.rt.actors, err = listen(ctx, sw.route(rec)); err != nil {
		return err
	}
	if sw.rt.World, err = fixture.StartProject(ctx, rec, stallProject()); err != nil {
		return err
	}
	if sw.rt.client, err = device.New(sw.rt.URL, "journey-device"); err != nil {
		return err
	}
	if err := sw.rt.client.Register(ctx); err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "register", Phase: "end"})
	return nil
}

// openPipes makes every pipe and holds the mode and release pipes open for reading and writing, so a probe never
// blocks opening them and a line the journey writes waits there for the probe's read.
func (sw *stallWorld) openPipes() error {
	if err := os.Mkdir(stallPipes, 0o700); err != nil {
		return err
	}
	probes := []string{stallProbe, quietProbe}
	for _, path := range []string{modePipe(stallProbe), modePipe(quietProbe), holdPipe, runningPipe, releasePipe} {
		if err := unix.Mkfifo(path, 0o600); err != nil {
			return fmt.Errorf("make pipe %s: %w", path, err)
		}
	}
	sw.modes = make(map[string]*os.File, len(probes))
	for _, probe := range probes {
		f, err := os.OpenFile(modePipe(probe), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		sw.modes[probe] = f
	}
	var err error
	sw.release, err = os.OpenFile(releasePipe, os.O_RDWR, 0)
	return err
}

// close closes the pipes first, so a probe still reading one reads its end, then the world.
func (sw *stallWorld) close(ctx context.Context) error {
	var err error
	for _, f := range sw.modes {
		err = errors.Join(err, f.Close())
	}
	if sw.release != nil {
		err = errors.Join(err, sw.release.Close())
	}
	return errors.Join(err, sw.rt.close(ctx))
}

// route sends each conversation's turn to its probe script and every other model launch through the instrumented
// peer, whose turns are the host Warden's. A conversation's turn is no Warden turn, so it records no turn event.
func (sw *stallWorld) route(rec journeys.Recorder) script {
	warden := sw.rt.instrument(rec, sw.rule)
	return func(ctx context.Context, t *turn) (string, error) {
		s, ok := sw.session(t.Caller)
		if !ok || t.Start || peer.ShortRole(t.Args) != "" {
			return warden(ctx, t)
		}
		return sw.play(ctx, rec, t, s)
	}
}

func (sw *stallWorld) session(caller string) (stallSession, bool) {
	for _, s := range sw.sessions {
		if s.id == caller {
			return s, true
		}
	}
	return stallSession{}, false
}

// act starts both conversations, waits for the stalled run's end, releases the quiet run and waits for its end. A
// participant that fails ends the wait with its cause.
func (sw *stallWorld) act(ctx context.Context, rec journeys.Recorder) (err error) {
	ctx, abort := context.WithCancelCause(ctx)
	if early := sw.arm(abort); early != nil {
		abort(early)
		return early
	}
	running := make(chan error, 1)
	go func() { running <- awaitQuietRunning(ctx, rec) }()
	defer func() {
		abort(nil)
		err = errors.Join(err, <-running)
	}()
	for _, s := range sw.sessions {
		if err := sw.start(ctx, s); err != nil {
			return err
		}
	}
	if err := awaitCause(ctx, rec, isCommandRun(stalledLabel, "end")); err != nil {
		return err
	}
	if _, err = sw.release.WriteString("released\n"); err != nil {
		return fmt.Errorf("release the quiet run: %w", err)
	}
	return awaitCause(ctx, rec, isCommandRun(quietLabel, "end"))
}

func (sw *stallWorld) arm(abort context.CancelCauseFunc) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.abort = abort
	return sw.early
}

func (sw *stallWorld) fail(err error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.abort != nil {
		sw.abort(err)
		return
	}
	sw.early = errors.Join(sw.early, err)
}

func (sw *stallWorld) start(ctx context.Context, s stallSession) error {
	res, err := sw.rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: s.id, Dir: sw.rt.Repo, Harness: "claude", Model: "fixture-claude", Prompt: s.prompt(),
	}))
	if err != nil {
		return fmt.Errorf("start the %s conversation: %w", s.label, err)
	}
	if res.Msg.GetId() != s.id {
		return fmt.Errorf("the %s conversation started as another session", s.label)
	}
	return nil
}

// awaitCause waits for match and names the participant's failure that ended the wait, when one did.
func awaitCause(
	ctx context.Context, rec journeys.Recorder, match func(journeys.Event) bool,
) error {
	_, err := rec.Await(ctx, match)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(err, cause) {
			err = errors.Join(cause, err)
		}
	}
	return err
}

// awaitQuietRunning records the barrier once the quiet probe says its progress has begun. A cancel writes its own line,
// so the read ends without the probe.
func awaitQuietRunning(ctx context.Context, rec journeys.Recorder) error {
	pipe, err := os.OpenFile(runningPipe, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open the quiet run's pipe: %w", err)
	}
	woke := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		_, writeErr := pipe.WriteString(canceledLine)
		woke <- writeErr
	})
	line, err := bufio.NewReader(pipe).ReadString('\n')
	if !stop() {
		err = errors.Join(err, <-woke)
	}
	if err = errors.Join(err, pipe.Close()); err != nil {
		return fmt.Errorf("read the quiet run's pipe: %w", err)
	}
	switch {
	case line == runningLine:
		rec.Emit(journeys.Event{Source: stallSource, Kind: journeys.Barrier, Name: quietRunning})
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	}
	return errors.New("the quiet run's pipe carried an unexpected line")
}

func isQuietRunning(e journeys.Event) bool {
	return e.Source == stallSource && e.Kind == journeys.Barrier && e.Name == quietRunning
}

// play is a conversation's one turn: a passing run of its probe that sets the stall point, then the measured run.
func (sw *stallWorld) play(ctx context.Context, rec journeys.Recorder, t *turn, s stallSession) (string, error) {
	err := sw.claim(s)
	if err == nil && !strings.Contains(t.Prompt, s.prompt()) {
		err = errors.New("the turn does not carry the journey's request")
	}
	if err == nil {
		err = sw.measure(ctx, rec, t, s)
	}
	if err != nil {
		err = fmt.Errorf("%s conversation: %w", s.label, err)
		sw.fail(err)
		return "", err
	}
	return "Ran " + s.probe + ".", nil
}

func (sw *stallWorld) claim(s stallSession) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.played[s.label] {
		return errors.New("a second turn")
	}
	sw.played[s.label] = true
	return nil
}

func (sw *stallWorld) measure(ctx context.Context, rec journeys.Recorder, t *turn, s stallSession) error {
	outcome, err := sw.command(rec, t, s, s.label+"-calibration", calibrateMode)
	if err != nil {
		return err
	}
	if outcome != "exit-0" {
		return fmt.Errorf("the calibrating run of %s ended %s, so it sets no stall point", s.probe, outcome)
	}
	if s.afterQuiet {
		if _, err = rec.Await(ctx, isQuietRunning); err != nil {
			return err
		}
	}
	_, err = sw.command(rec, t, s, s.label, s.mode)
	return err
}

// command names the run's mode on the probe's pipe, then queues the probe through the conversation's own
// `orrery command run` and records the run's start and the end the verb reports: exit-N, stopped or limit.
func (sw *stallWorld) command(rec journeys.Recorder, t *turn, s stallSession, label, mode string) (string, error) {
	if _, err := sw.modes[s.probe].WriteString(mode + "\n"); err != nil {
		return "", fmt.Errorf("name the mode of %s: %w", label, err)
	}
	// An absolute checkout executable pins the command to its origin and
	// skips project placement. Use the runner's project-relative argv so
	// the controller measures the process tree, including calibration.
	probe := filepath.Join(probeDir, s.probe)
	e := journeys.Event{
		Source: stallSource, Kind: journeys.Command, Name: commandEvent, Host: t.Host, Attempt: label, Phase: "start",
	}
	start := rec.Emit(e)
	out, err := t.call(nil, "/bin/bash", "-c", commandWrapper, "journey-command",
		"/bin/orrery", "command", "run", "--limit", strconv.Itoa(stallLimit), "--", probe)
	e.Phase, e.Cause, e.Outcome = "end", start.ID, verbOutcome(out)
	rec.Emit(e)
	if err != nil {
		return e.Outcome, fmt.Errorf("run %s: %w", label, err)
	}
	return e.Outcome, nil
}

// verbOutcome reads how `orrery command run` reported its run's end: stopped or limit from its end line, and otherwise
// the exit status the wrapper printed. Output with no status is unreported.
func verbOutcome(out []byte) string {
	status := verbStatus.FindAllSubmatch(out, -1)
	if len(status) == 0 {
		return "unreported"
	}
	if end := verbEnd.FindSubmatch(out); end != nil {
		return string(end[1])
	}
	return "exit-" + string(status[len(status)-1][1])
}

// stallRuling is the host Warden's structured return, as enginehost's wardenSchema defines it.
type stallRuling struct {
	Status string `json:"status"`
	Choice string `json:"choice"`

	Reason string `json:"reason"`
}

// rule is the scripted host Warden. A failure also ends the actor, since no other participant can end the stalled run.
func (sw *stallWorld) rule(_ context.Context, t *turn) (string, error) {
	text, err := stopStalled(t)
	if err != nil {
		err = fmt.Errorf("scripted Warden: %w", err)
		sw.fail(err)
	}
	return text, err
}

// stopStalled rules only on a wake that names one exceptional run, woken for its stall. It reads the board and resolves
// every running grant's argv through the step's own tool, and stops the woken run when its argv runs the stall probe.
func stopStalled(t *turn) (string, error) {
	woken := stallWake.FindAllStringSubmatch(t.Prompt, -1)
	if len(woken) != 1 {
		return "", fmt.Errorf("the wake names %d exceptional runs, want the stalled one alone", len(woken))
	}
	grant := woken[0][1]
	if !strings.Contains(woken[0][2], "past the stall point") {
		return "", fmt.Errorf("run %s was not woken for a stall past its stall point", grant)
	}
	board, err := t.wardenBoard(boardEvent, nil)
	if err != nil {
		return "", err
	}
	argv := map[string][]string{}
	for _, e := range board.GetEntries() {
		if e.GetState() != "running" {
			continue
		}
		if argv[e.GetGrant()], err = t.wardenArgv(e.GetGrant()); err != nil {
			return "", err
		}
	}
	if program(argv[grant]) != stallProbe {
		return "", fmt.Errorf("the woken run %s is not a running %s", grant, stallProbe)
	}
	ruling := stallRuling{
		Status: "done", Choice: "stop",
		Reason: stallProbe + " has made no progress past its command's stall point",
	}
	if t.Structured, err = json.Marshal(ruling); err != nil {
		return "", err
	}
	// Keep the pinned offer beside the exact reply for the independent verdict.
	_, header, ok := strings.Cut(t.Prompt, "Host offers: ")
	line, _, _ := strings.Cut(header, "\n")
	var offered struct {
		Runs []string `json:"runs"`
	}
	if !ok || json.Unmarshal([]byte(line), &offered) != nil || len(offered.Runs) != 1 || offered.Runs[0] != grant {
		return "", errors.New("expected just the woken grant in Host offers")
	}
	data, err := json.Marshal(stallAnswer{Offered: offered.Runs, Reply: ruling})
	if err != nil {
		return "", err
	}
	t.rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Ruling, Name: choiceEvent, Attempt: t.Attempt,
		Data: data})
	return "Stopped the stalled run.", nil
}

// wardenArgv reads grant's argv with part=argv and records the exact stdout.
func (t *turn) wardenArgv(grant string) ([]string, error) {
	key := "argv:" + grant
	input, err := protojson.Marshal(&enginev1.WardenBoardRequest{Grant: grant, Part: "argv", Key: key})
	if err != nil {
		return nil, err
	}
	read, err := t.wardenBoard(argvEvent, input)
	if err != nil {
		return nil, err
	}
	for _, d := range read.GetDetails() {
		if d.GetKind() == "argv" && d.GetKey() == key {
			return d.GetArgv(), nil
		}
	}
	return nil, fmt.Errorf("warden_board gave no argv of %s", grant)
}
