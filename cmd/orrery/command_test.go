package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// testSession is the caller session the environment of the command verb's tests names.
const testSession = "caller-session"

// fakeCut is the message of the error a watch the fake cuts answers with.
const fakeCut = "fake commands cut the watch"

// fakeRunRefusal is the message of the error RunCommand refuses with when the fake is set to refuse.
const fakeRunRefusal = "fake commands refused the run"

// fakeWatch is one WatchCommand call of the fake, as it plays: the events it sends in order, then how it ends.
type fakeWatch struct {
	events []*v1.WatchCommandResponse
	// cut breaks the call after its events, with no end event, as a restart of orreryd does.
	cut bool
	// stop holds the call after its events until StopCommand arrives, then sends the run's end, stopped with the reason
	// of that stop.
	stop bool
}

// fakeCommands is an in-process Commands service for the command verb's tests. RunCommand records its call and answers
// with id, or refuses when refuse is set. Each WatchCommand call plays the next of watches, and a call past the end of
// watches fails. StopCommand records its request.
type fakeCommands struct {
	enginev1connect.UnimplementedCommandsHandler
	submissions []*fleetv1.FleetDimensions
	prior       []*fleetv1.FleetFeedback
	id          string
	refuse      bool
	watches     []fakeWatch
	watching    chan struct{}
	stopped     chan struct{}

	mu      sync.Mutex
	calls   []string
	offsets []commandOffsets
	stops   []*v1.StopCommandRequest
}

// newFakeCommands returns a fake that answers RunCommand with id and plays watches in order.
func newFakeCommands(id string, watches ...fakeWatch) *fakeCommands {
	return &fakeCommands{
		id: id, watches: watches, watching: make(chan struct{}), stopped: make(chan struct{}),
	}
}

// RunCommand implements enginev1connect.CommandsHandler. It records the argv, limit, directory and caller session of
// the call, and answers with the fake's id, or refuses.
func (f *fakeCommands) RunCommand(
	_ context.Context,
	req *connect.Request[v1.RunCommandRequest],
) (*connect.Response[v1.RunCommandResponse], error) {
	if req.Header().Get(protocol.HeaderCommandWatch) != protocol.HeaderSession {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("missing session watch capability"))
	}
	call := fmt.Sprintf("argv=%q limit=%d dir=%q session=%q",
		req.Msg.GetArgv(), req.Msg.GetLimit(), req.Msg.GetDir(), req.Header().Get(protocol.HeaderSession))
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.submissions = append(f.submissions, req.Msg.Estimate)
	f.mu.Unlock()
	if f.refuse {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(fakeRunRefusal))
	}
	return connect.NewResponse(&v1.RunCommandResponse{Id: f.id, Prior: f.prior}), nil
}

// StopCommand implements enginev1connect.CommandsHandler. It records the request, and releases a watch that waits for
// a stop.
func (f *fakeCommands) StopCommand(
	_ context.Context,
	req *connect.Request[v1.StopCommandRequest],
) (*connect.Response[v1.StopCommandResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, req.Msg)
	if len(f.stops) == 1 {
		close(f.stopped)
	}
	return connect.NewResponse(&v1.StopCommandResponse{}), nil
}

// WatchCommand implements enginev1connect.CommandsHandler. It records the offsets the call starts from, and plays the
// call's turn.
func (f *fakeCommands) WatchCommand(
	_ context.Context,
	req *connect.Request[v1.WatchCommandRequest],
	stream *connect.ServerStream[v1.WatchCommandResponse],
) error {
	if req.Header().Get(protocol.HeaderSession) != testSession {
		return connect.NewError(connect.CodePermissionDenied, errors.New("watch missing caller"))
	}
	turn, err := f.nextWatch(req.Msg)
	if err != nil {
		return err
	}
	for _, event := range turn.events {
		if err := stream.Send(event); err != nil {
			return fmt.Errorf("fake commands send: %w", err)
		}
	}
	if turn.cut {
		return connect.NewError(connect.CodeUnavailable, errors.New(fakeCut))
	}
	if turn.stop {
		<-f.stopped
		return stream.Send(endedEvent(v1.CommandEndState_COMMAND_END_STATE_STOPPED, 0, f.stopReason()))
	}
	return nil
}

// nextWatch records the offsets of a WatchCommand call and returns the turn it plays. The first call closes watching.
func (f *fakeCommands) nextWatch(req *v1.WatchCommandRequest) (fakeWatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offsets = append(f.offsets, commandOffsets{stdout: req.GetStdoutOffset(), stderr: req.GetStderrOffset()})
	if len(f.offsets) == 1 {
		close(f.watching)
	}
	turn := len(f.offsets) - 1
	if turn >= len(f.watches) {
		return fakeWatch{}, connect.NewError(connect.CodeInternal, errors.New("fake commands: watch not scripted"))
	}
	return f.watches[turn], nil
}

// stopReason returns the reason of the first StopCommand. It is called only once stopped is closed.
func (f *fakeCommands) stopReason() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stops[0].GetReason()
}

// received returns the RunCommand calls the fake has received, in order.
func (f *fakeCommands) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// watchOffsets returns the offsets each WatchCommand call started from, in order.
func (f *fakeCommands) watchOffsets() []commandOffsets {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.offsets)
}

// stopRequests returns the StopCommand requests the fake has received, in order.
func (f *fakeCommands) stopRequests() []*v1.StopCommandRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stops)
}

// queuedEvent is a queued event for a run that needs cpus cores and waits on machine for reason.
func queuedEvent(cpus int32, machine, reason string, again bool) *v1.WatchCommandResponse {
	return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Queued{Queued: &v1.CommandQueued{
		Cpus: cpus, Machine: machine, Reason: reason, Again: again,
	}}}
}

// runningEvent is a running event on machine, reached through runner when runner is set.
func runningEvent(machine, runner string) *v1.WatchCommandResponse {
	return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Running{Running: &v1.CommandRunning{
		Machine: machine, Runner: runner,
	}}}
}

// outputEvent is a piece of the run's output, data, written to stream at offset.
func outputEvent(stream v1.CommandStream, offset int64, data string) *v1.WatchCommandResponse {
	return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Output{Output: &v1.CommandOutput{
		Stream: stream, Offset: offset, Data: []byte(data),
	}}}
}

// endedEvent is the end of a run in state with exit and reason.
func endedEvent(state v1.CommandEndState, exit int32, reason string) *v1.WatchCommandResponse {
	return &v1.WatchCommandResponse{Event: &v1.WatchCommandResponse_Ended{Ended: &v1.CommandEnded{
		State: state, Exit: exit, Reason: reason,
	}}}
}

// serveCommands serves fake as Commands on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveCommands(t *testing.T, fake *fakeCommands) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewCommandsHandler(fake)
	mux.Handle(path, handler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close commands server: %v", err)
		}
	})
	return daemon
}

// commandClock is the clock a command verb's waits run on in a test. Each wait is over at once, and moves the time on
// by its length; the number of waits is counted. It is safe for the verb's goroutines to share.
type commandClock struct {
	mu    sync.Mutex
	now   time.Time
	waits int
}

// newCommandClock returns a commandClock at the Unix epoch.
func newCommandClock() *commandClock {
	return &commandClock{now: time.Unix(0, 0)}
}

// Now returns the clock's time.
func (c *commandClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After counts the wait, moves the time on by d, and returns a channel that has already fired.
func (c *commandClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits++
	c.now = c.now.Add(d)
	fired := make(chan time.Time, 1)
	fired <- c.now
	return fired
}

// count returns the number of waits so far.
func (c *commandClock) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waits
}

// commandVerbResult is what one `orrery command run` exited with and wrote.
type commandVerbResult struct {
	code   int
	stdout string
	stderr string
}

// startCommandVerb runs `orrery --socket daemon args...` on its own goroutine, on clock, with the caller session
// environment set. Its result arrives on the returned channel once it exits; the verb is not waited on by any timer.
func startCommandVerb(clock *commandClock, daemon string, args ...string) <-chan commandVerbResult {
	out := make(chan commandVerbResult, 1)
	getenv := envFrom(map[string]string{protocol.EnvSession: testSession})
	go func() {
		var stdout, stderr bytes.Buffer
		code := runWithClock(append([]string{"--socket", daemon}, args...), nil, &stdout, &stderr, getenv, clock)
		out <- commandVerbResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
	}()
	return out
}

// TestCommandVerbSendsArgvLimitAndDirForTheCaller queues the argv, limit and working directory of the verb with the
// caller session the environment names, and exits with the run's status.
func TestCommandVerbSendsArgvLimitAndDirForTheCaller(t *testing.T) {
	t.Parallel()
	fake := newFakeCommands("c7", fakeWatch{events: []*v1.WatchCommandResponse{
		endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 0, ""),
	}})
	daemon := serveCommands(t, fake)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	res := <-startCommandVerb(newCommandClock(), daemon,
		"command", "run", "--limit", "1800", "--", "scripts/in-devenv", "-c", "go test ./internal/build/")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	want := []string{fmt.Sprintf("argv=%q limit=1800 dir=%q session=%q",
		[]string{"scripts/in-devenv", "-c", "go test ./internal/build/"}, wd, testSession)}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
	sized := newFakeCommands(
		"c8",
		fakeWatch{events: []*v1.WatchCommandResponse{endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 0, "")}},
	)
	res = <-startCommandVerb(
		newCommandClock(),
		serveCommands(t, sized),
		"command",
		"run",
		"--limit",
		"1800",
		"--cores",
		"1.25",
		"--memory",
		"600",
		"--gpus",
		"2",
		"--vram",
		"3",
		"--",
		"scripts/in-devenv",
		"-c",
		"go test ./internal/build/",
	)
	if res.code != exitOK || !slices.Equal(sized.received(), want) {
		t.Fatalf("estimated command changed argv, limit, dir or session: %v", res)
	}
	d := sized.submissions[0]
	if d.GetCpuCores() != 1.25 || d.GetRamBytes() != 600 || d.GetGpuCount() != 2 || d.GetVramBytes() != 3 {
		t.Fatalf("estimate: %v", d)
	}
}

// TestCommandVerbUsageErrorsExitTwo refuses a command line with no limit, a limit of zero or less, or no command, with
// exit 2 and a message that names what is missing. Nothing reaches orreryd.
func TestCommandVerbUsageErrorsExitTwo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no limit", []string{"command", "run", "--", "make"}, "--limit"},
		{"zero limit", []string{"command", "run", "--limit", "0", "--", "make"}, "--limit"},
		{"negative limit", []string{"command", "run", "--limit", "-5", "--", "make"}, "--limit"},
		{"no command", []string{"command", "run", "--limit", "5"}, "COMMAND"},
		{"no command after --", []string{"command", "run", "--limit", "5", "--"}, "COMMAND"},
		{"no verb", []string{"command"}, "run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeCommands("c1")
			daemon := serveCommands(t, fake)
			res := <-startCommandVerb(newCommandClock(), daemon, tc.args...)
			if res.code != exitUsage {
				t.Errorf("exit status %d, want %d; stderr %q", res.code, exitUsage, res.stderr)
			}
			if !strings.Contains(res.stderr, tc.want) {
				t.Errorf("stderr %q does not name %q", res.stderr, tc.want)
			}
			if got := fake.received(); len(got) != 0 {
				t.Errorf("orreryd received %q, want no call", got)
			}
		})
	}
}

// TestCommandVerbUsageTextListsTheForm lists the command run form in the usage text.
func TestCommandVerbUsageTextListsTheForm(t *testing.T) {
	t.Parallel()
	if !strings.Contains(usageText, "command run --limit S [--] COMMAND ARGS...") {
		t.Errorf("usage text does not list command run:\n%s", usageText)
	}
	for _, flag := range []string{"--cores N", "--memory BYTES", "--gpus N", "--vram BYTES"} {
		if !strings.Contains(usageText, flag) {
			t.Errorf("usage missing %s", flag)
		}
	}
}

// TestCommandVerbRefusalPrintsReasonAndExitsOne writes orreryd's refusal of the run to stderr and exits 1, and does
// not follow a run that was never queued.
func TestCommandVerbRefusalPrintsReasonAndExitsOne(t *testing.T) {
	t.Parallel()
	fake := newFakeCommands("c1")
	fake.refuse = true
	daemon := serveCommands(t, fake)
	res := <-startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "make")
	if res.code != exitFailure {
		t.Errorf("exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
	}
	if !strings.Contains(res.stderr, fakeRunRefusal) {
		t.Errorf("stderr %q does not carry the refusal %q", res.stderr, fakeRunRefusal)
	}
	if got := fake.watchOffsets(); len(got) != 0 {
		t.Errorf("the verb watched a refused run %d times, want none", len(got))
	}
}

// TestCommandVerbExitPrintsQueuedAndRunningLines writes one line per state of the run to stderr, in order: queued,
// queued again after a grant it did not start on, and running on the machine, through its runner when it has one.
func TestCommandVerbExitPrintsQueuedAndRunningLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		running *v1.WatchCommandResponse
		want    string
	}{
		{"through a runner", runningEvent("m2", "r1"), "orrery: command c1 running on m2 through runner r1\n"},
		{"on orreryd's host", runningEvent("m2", ""), "orrery: command c1 running on m2\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeCommands("c1", fakeWatch{events: []*v1.WatchCommandResponse{
				queuedEvent(2, "m1", "waiting for room", false),
				queuedEvent(2, "m2", "grant lost", true),
				tc.running,
				endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 0, ""),
			}})
			daemon := serveCommands(t, fake)
			res := <-startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "make")
			if res.code != exitOK {
				t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
			}
			want := "orrery: command c1 queued: 2 cores, waits on m1 (waiting for room)\n" +
				"orrery: command c1 queued again: 2 cores, waits on m2 (grant lost)\n" + tc.want
			if res.stderr != want {
				t.Errorf("stderr %q, want %q", res.stderr, want)
			}
		})
	}
}

// TestCommandVerbExitWritesEachStreamToItsOwn writes the command's stdout to the verb's stdout and its stderr to the
// verb's stderr, each piece in the order it arrives.
func TestCommandVerbExitWritesEachStreamToItsOwn(t *testing.T) {
	t.Parallel()
	fake := newFakeCommands("c1", fakeWatch{events: []*v1.WatchCommandResponse{
		outputEvent(v1.CommandStream_COMMAND_STREAM_STDOUT, 0, "one\n"),
		outputEvent(v1.CommandStream_COMMAND_STREAM_STDERR, 0, "warn\n"),
		outputEvent(v1.CommandStream_COMMAND_STREAM_STDOUT, 4, "two\n"),
		outputEvent(v1.CommandStream_COMMAND_STREAM_STDERR, 5, "again\n"),
		endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 0, ""),
	}})
	daemon := serveCommands(t, fake)
	res := <-startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "make")
	if res.code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
	}
	if want := "one\ntwo\n"; res.stdout != want {
		t.Errorf("stdout %q, want %q", res.stdout, want)
	}
	if want := "warn\nagain\n"; res.stderr != want {
		t.Errorf("stderr %q, want %q", res.stderr, want)
	}
}

// TestCommandVerbExitStatusIsTheCommandsStatus exits with the status the command exited with, and writes nothing for an
// exit.
func TestCommandVerbExitStatusIsTheCommandsStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []int32{0, 7, 255} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			fake := newFakeCommands("c1", fakeWatch{events: []*v1.WatchCommandResponse{
				endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, status, ""),
			}})
			daemon := serveCommands(t, fake)
			res := <-startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "make")
			if res.code != int(status) {
				t.Errorf("exit status %d, want %d; stderr %q", res.code, status, res.stderr)
			}
			if res.stderr != "" {
				t.Errorf("stderr %q, want none for an exit", res.stderr)
			}
		})
	}
}

// TestCommandVerbExitLimitAndNotRunExitWithTheirReasons exits 124 for a run that ran past its limit and 75 for a run
// that did not start or was lost, and writes each end's reason to stderr.
func TestCommandVerbExitLimitAndNotRunExitWithTheirReasons(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		state  v1.CommandEndState
		reason string
		code   int
		want   string
	}{
		{"limit", v1.CommandEndState_COMMAND_END_STATE_LIMIT, "ran past its 5 second limit", 124,
			"orrery: command c1 limit: ran past its 5 second limit\n"},
		{"not run", v1.CommandEndState_COMMAND_END_STATE_NOT_RUN, "no machine was granted", 75,
			"orrery: command c1 not run: no machine was granted\n"},
		{"lost", v1.CommandEndState_COMMAND_END_STATE_LOST, "the machine was lost", 75,
			"orrery: command c1 lost: the machine was lost\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeCommands("c1", fakeWatch{events: []*v1.WatchCommandResponse{
				endedEvent(tc.state, 0, tc.reason),
			}})
			daemon := serveCommands(t, fake)
			res := <-startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "make")
			if res.code != tc.code {
				t.Errorf("exit status %d, want %d; stderr %q", res.code, tc.code, res.stderr)
			}
			if res.stderr != tc.want {
				t.Errorf("stderr %q, want %q", res.stderr, tc.want)
			}
		})
	}
}

// TestCommandVerbExitResumesBrokenWatch breaks the first watch after some output and takes the run up again from the
// bytes each stream has received. Each byte of the output is written once, in order, and one wait separates the
// watches.
func TestCommandVerbExitResumesBrokenWatch(t *testing.T) {
	t.Parallel()
	fake := newFakeCommands("c1",
		fakeWatch{
			events: []*v1.WatchCommandResponse{
				runningEvent("m1", ""),
				outputEvent(v1.CommandStream_COMMAND_STREAM_STDOUT, 0, "abc"),
				outputEvent(v1.CommandStream_COMMAND_STREAM_STDERR, 0, "E1"),
			},
			cut: true,
		},
		fakeWatch{events: []*v1.WatchCommandResponse{
			outputEvent(v1.CommandStream_COMMAND_STREAM_STDOUT, 3, "def"),
			outputEvent(v1.CommandStream_COMMAND_STREAM_STDERR, 2, "F"),
			endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 3, ""),
		}},
	)
	daemon := serveCommands(t, fake)
	clock := newCommandClock()
	res := <-startCommandVerb(clock, daemon, "command", "run", "--limit", "5", "--", "make")
	if res.code != 3 {
		t.Fatalf("exit status %d, want 3; stderr %q", res.code, res.stderr)
	}
	if got, want := fake.watchOffsets(), []commandOffsets{{0, 0}, {3, 2}}; !slices.Equal(got, want) {
		t.Errorf("watches started from %v, want %v", got, want)
	}
	if res.stdout != "abcdef" {
		t.Errorf("stdout %q, want %q", res.stdout, "abcdef")
	}
	want := "orrery: command c1 running on m1\n" +
		"E1" +
		"orrery: command c1 watch broke: unavailable: " + fakeCut + "; watching again\n" +
		"F"
	if res.stderr != want {
		t.Errorf("stderr %q, want %q", res.stderr, want)
	}
	if got := clock.count(); got != 1 {
		t.Errorf("the verb waited %d times, want 1 between the watches", got)
	}
}

// TestCommandStopSignalStopsTheRun sends SIGINT, SIGTERM or SIGHUP to the verb while its run is running. The verb
// calls StopCommand with a reason that names the signal, watches on to the run's end, which is stopped, and exits 128
// plus the signal's number.
func TestCommandStopSignalStopsTheRun(t *testing.T) {
	cases := []struct {
		name string
		sig  syscall.Signal
		exit int
	}{
		{"SIGINT", syscall.SIGINT, 130},
		{"SIGTERM", syscall.SIGTERM, 143},
		{"SIGHUP", syscall.SIGHUP, 129},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeCommands("c1", fakeWatch{
				events: []*v1.WatchCommandResponse{runningEvent("m1", "")},
				stop:   true,
			})
			daemon := serveCommands(t, fake)
			res := startCommandVerb(newCommandClock(), daemon, "command", "run", "--limit", "5", "--", "sleep", "60")
			<-fake.watching
			if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
				t.Fatalf("send %v: %v", tc.sig, err)
			}
			got := <-res
			if got.code != tc.exit {
				t.Errorf("exit status %d, want %d; stderr %q", got.code, tc.exit, got.stderr)
			}
			stops := fake.stopRequests()
			if len(stops) != 1 {
				t.Fatalf("StopCommand was called %d times, want 1", len(stops))
			}
			if want := tc.name + " received by orrery command run"; stops[0].GetReason() != want {
				t.Errorf("stop reason %q, want %q", stops[0].GetReason(), want)
			}
			if want := "orrery: command c1 running on m1\n" +
				"orrery: command c1 stopped: " + tc.name + " received by orrery command run\n"; got.stderr != want {
				t.Errorf("stderr %q, want %q", got.stderr, want)
			}
		})
	}
}
