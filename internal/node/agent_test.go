package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// fakeClaudeScript stands in for claude. It writes two stdout lines, and then reads its stdin until the stdin ends.
// Handle the holder’s first stop signal so the shell does not wait for escalation.
const fakeClaudeScript = `#!/bin/sh
trap "exit 0" QUIT
printf '%s\n' '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"fake","n":2}'
while IFS= read -r _; do :; done
`

// firstLine and secondLine are the two stdout lines that the fake claude writes.
const (
	firstLine  = "{\"type\":\"system\",\"subtype\":\"init\"}\n"
	secondLine = "{\"type\":\"fake\",\"n\":2}\n"
)

// newShortRoot creates a temporary directory to use as a state directory. A socket path must fit in the socket address
// limit, which a t.TempDir path can exceed. The caller removes the root.
func newShortRoot() (string, error) {
	root, err := os.MkdirTemp("", "node")
	if err != nil {
		return "", fmt.Errorf("make state directory: %w", err)
	}
	return root, nil
}

// shortStateDir returns a state directory from newShortRoot, which is removed when the test ends.
func shortStateDir(t *testing.T) string {
	t.Helper()
	root, err := newShortRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	return root
}

// nodeLocal returns the Local that an agent serves in these tests, and the state directory it keeps its holders in. The
// Local runs the fake claude under sh and has a HOME of its own. Every session it holds is cleared when the test ends.
func nodeLocal(t *testing.T) (*holderhost.Local, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(fakeClaudeScript), 0o700)
	stateDir := shortStateDir(t)
	local := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateDir,
	})
	t.Cleanup(func() { clearSessions(t, local) })
	return local, stateDir
}

// clearSessions clears every session that local holds, so that no holder outlives the test.
func clearSessions(t *testing.T, local *holderhost.Local) {
	t.Helper()
	ids, err := local.Sessions(context.Background())
	if err != nil {
		t.Errorf("list sessions: %v", err)
	}
	for _, id := range ids {
		if err = local.Clear(context.Background(), id); err != nil {
			t.Errorf("clear session %s: %v", id, err)
		}
	}
}

// exitStopped reports whether exit is the exit record of a child that a stop ended: the holder wrote the record, and it says
// the child was stopped.
func exitStopped(exit *fleetv1.ExitAnswer) bool {
	return exit.GetWritten() && exit.GetExit().GetExitReason() == fleetv1.ExitReason_EXIT_REASON_STOPPED
}

// newKeptAgent returns an Agent over holders and stateDir. A test calls Follow or Answer on it.
func newKeptAgent(t *testing.T, holders holderhost.Host, stateDir string) *Agent {
	t.Helper()
	agent, err := NewAgent(AgentConfig{Holders: holders, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

// launchKeptSession launches the headless session id on agent. Its holder runs on, unattached.
func launchKeptSession(t *testing.T, agent *Agent, id string) {
	t.Helper()
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: id, Launch: &fleetv1.LaunchSpec{Dir: t.TempDir()},
	}}}
	if res := agent.Answer(t.Context(), work); !res.GetOk() {
		t.Fatalf("launch %s: %v", id, res)
	}
}

// followUntilStdout follows session on agent from offset from, until the stdout the follow has pushed is want, and then
// cancels the follow. It returns the pushes the follow made. The child runs on after the cancel, so the follow settles
// failed.
func followUntilStdout(t *testing.T, agent *Agent, session string, from int64, want string) *followPushes {
	t.Helper()
	echo := newEchoFollow()
	pushes := &followPushes{reply: echo.reply}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan *fleetv1.Result, 1)
	go func() { done <- agent.Follow(ctx, followWork(session, from), pushes.push) }()
	echo.awaitStdout(t, want)
	cancel()
	if res := <-done; res.GetOk() {
		t.Fatalf("follow of %s ended by its cancel = %v, want a failed Result", session, res)
	}
	return pushes
}

// launchRecorder is a holderhost.Host that records the Spec of each launch, and refuses the launch, so a test sees the
// Spec an agent hands its Holders without a session starting. Every other op is the embedded Local's.
type launchRecorder struct {
	*holderhost.Local
	specs chan holderhost.Spec
}

// Launch records spec, and refuses the launch with an error that names it.
func (r launchRecorder) Launch(_ context.Context, spec holderhost.Spec) (*session.Attached, error) {
	r.specs <- spec
	return nil, errors.New("recorded launch")
}

// call returns the Result that the agent answers work with, as Answer answers it.
func call(t *testing.T, agent *Agent, work *fleetv1.Work) *fleetv1.Result {
	t.Helper()
	return agent.Answer(t.Context(), work)
}

// The file operations that the tests name, each by the operation of its name.
const (
	fileOpRead         = fleetv1.FileOperation_FILE_OPERATION_READ
	fileOpReadRooted   = fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED
	fileOpStat         = fleetv1.FileOperation_FILE_OPERATION_STAT
	fileOpLstat        = fleetv1.FileOperation_FILE_OPERATION_LSTAT
	fileOpReadDir      = fleetv1.FileOperation_FILE_OPERATION_READ_DIR
	fileOpWrite        = fleetv1.FileOperation_FILE_OPERATION_WRITE
	fileOpSymlink      = fleetv1.FileOperation_FILE_OPERATION_SYMLINK
	fileOpMkdirTemp    = fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP
	fileOpMkdirAll     = fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL
	fileOpRemove       = fleetv1.FileOperation_FILE_OPERATION_REMOVE
	fileOpRemoveAll    = fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL
	fileOpEvalSymlinks = fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS
)

// sessionWork returns the Work of answerID that the session op of its name carries out on session: stop, kill, clear or
// stop_orphan, as the test names it. Any other name is a Work with no kind, which Answer does not serve.
func sessionWork(kind, session string) *fleetv1.Work {
	switch kind {
	case "stop":
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: session}}}
	case "kill":
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Kill{Kill: &fleetv1.Kill{Session: session}}}
	case "clear":
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Clear{Clear: &fleetv1.Clear{Session: session}}}
	case "stop-orphan":
		return &fleetv1.Work{
			Id:   answerID,
			Kind: &fleetv1.Work_StopOrphan{StopOrphan: &fleetv1.StopOrphan{Session: session}},
		}
	default:
		return &fleetv1.Work{Id: answerID}
	}
}

// TestNodeAgentLaunchesAttachesAndStaysAttached launches a headless session on the agent's Local, under the agent's
// state directory. It follows the session's holder from the start and then from an offset, reading the child's output
// each time. Once each follow ends, the session's holder is still live.
func TestNodeAgentLaunchesAttachesAndStaysAttached(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "s1")
	if _, err := os.Stat(filepath.Join(stateDir, holdersName, "s1")); err != nil {
		t.Fatalf("the session has no holder directory under the agent's state directory: %v", err)
	}

	wantAll := firstLine + secondLine
	wantStream(t, followUntilStdout(t, agent, "s1", 0, wantAll).all(), 0, wantAll)

	from := int64(len(firstLine))
	wantStream(t, followUntilStdout(t, agent, "s1", from, secondLine).all(), from, secondLine)
	if live, err := holder.Live(v2HolderDir(stateDir, "s1")); err != nil || !live {
		t.Fatalf("holder live after the follows = %v, %v, want the session still running", live, err)
	}
}

// TestNodeAgentPassesStepAndClaudeOptionsToHolders hands a step launch, and a launch that names claude's agent, agents or
// schema options, to the agent's Holders with each field set, since steps and such sessions run on the agent's machine.
func TestNodeAgentPassesStepAndClaudeOptionsToHolders(t *testing.T) {
	local, stateDir := nodeLocal(t)
	specs := make(chan holderhost.Spec, 4)
	agent := newKeptAgent(t, launchRecorder{Local: local, specs: specs}, stateDir)
	for _, tc := range []struct {
		name string
		spec *fleetv1.LaunchSpec
		want holderhost.Spec
	}{
		{name: "step", spec: &fleetv1.LaunchSpec{Step: true}, want: holderhost.Spec{Step: true}},
		{name: "agent", spec: &fleetv1.LaunchSpec{Agent: "reviewer"}, want: holderhost.Spec{Agent: "reviewer"}},
		{name: "agents", spec: &fleetv1.LaunchSpec{Agents: `{"a":{}}`}, want: holderhost.Spec{Agents: `{"a":{}}`}},
		{name: "schema", spec: &fleetv1.LaunchSpec{Schema: `{"type":"object"}`}, want: holderhost.Spec{Schema: `{"type":"object"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			spec.Dir = t.TempDir()
			work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
				Session: tc.name, Launch: spec,
			}}}
			wantCode(t, call(t, agent, work), fleetv1.ResultCode_RESULT_CODE_FAILED)
			select {
			case got := <-specs:
				want := tc.want
				want.Session = tc.name
				want.Dir = spec.Dir
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("holders got spec %+v, want %+v", got, want)
				}
			default:
				t.Fatalf("launch with %s never reached the agent's holders", tc.name)
			}
		})
	}
}

// TestNodeAgentSessionsListsSessionAndAnswersUnknownsWithErrors lists the session that a launch started. It answers a
// Work with no kind, which Answer does not serve, and an op on a session the agent does not know, with a failed Result, and a
// follow of such a session settles with gone.
func TestNodeAgentSessionsListsSessionAndAnswersUnknownsWithErrors(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "listed")

	listed := call(t, agent, &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}})
	if !slices.Equal(listed.GetSessions().GetSessions(), []string{"listed"}) {
		t.Fatalf("sessions = %v, want [listed]", listed.GetSessions().GetSessions())
	}
	unserved := &fleetv1.Work{Id: answerID}
	wantCode(t, call(t, agent, unserved), fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED)
	for _, kind := range []string{"stop", "kill", "clear", "stop-orphan"} {
		wantCode(t, call(t, agent, sessionWork(kind, "unknown")), fleetv1.ResultCode_RESULT_CODE_GONE)
	}
	pushes := &followPushes{}
	wantCode(t, agent.Follow(t.Context(), followWork("unknown", 0), pushes.push), fleetv1.ResultCode_RESULT_CODE_GONE)
}

// TestNodeAgentEndWaitsUntilStop has a follow of a session run while the controller stops it, and the follow settles with
// the exit record that the stop left.
func TestNodeAgentEndWaitsUntilStop(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "ended")

	done := runFollow(t, agent, followWork("ended", 0), &followPushes{})
	stopSession(t, agent, "ended")
	if res := <-done; !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %+v, want ok and the stopped exit record", res)
	}
}

// TestNodeAgentStopKillAndClearEndSession ends three sessions. Stop ends one, and a follow of it then settles with the record
// of that stop. Kill ends another, and a follow of it settles ok once its lock is free. Clear removes the third holder's
// directory, so a follow of it settles GONE, and sessions no longer lists it.
func TestNodeAgentStopKillAndClearEndSession(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	for _, id := range []string{"stopped", "killed", "cleared"} {
		launchKeptSession(t, agent, id)
	}

	if res := call(t, agent, sessionWork("stop", "stopped")); !res.GetOk() {
		t.Fatalf("stop: %+v", res)
	}
	stopped := agent.Follow(t.Context(), followWork("stopped", 0), (&followPushes{}).push)
	if !stopped.GetOk() || !exitStopped(stopped.GetFollow()) {
		t.Fatalf("follow after stop = %+v, want ok and the stopped exit record", stopped)
	}

	if res := call(t, agent, sessionWork("kill", "killed")); !res.GetOk() {
		t.Fatalf("kill: %+v", res)
	}
	if res := agent.Follow(t.Context(), followWork("killed", 0), (&followPushes{}).push); !res.GetOk() {
		t.Fatalf("follow after kill = %+v, want ok", res)
	}

	if res := call(t, agent, sessionWork("clear", "cleared")); !res.GetOk() {
		t.Fatalf("clear: %+v", res)
	}
	wantCode(t, agent.Follow(t.Context(), followWork("cleared", 0), (&followPushes{}).push),
		fleetv1.ResultCode_RESULT_CODE_GONE)

	listed := call(t, agent, &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}})
	if !slices.Equal(listed.GetSessions().GetSessions(), []string{"killed", "stopped"}) {
		t.Fatalf("sessions after clear = %v, want [killed stopped]", listed.GetSessions().GetSessions())
	}
}

// TestFollowTakesOverSecondFollowOfHolder follows a session, and then follows it again while the first follow runs.
// The second follow takes the holder over: the first follow settles CANCELED, and the second attaches and pushes the
// holder's stdout from the start, until its child is stopped.
func TestFollowTakesOverSecondFollowOfHolder(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "twice")
	firstEcho := newEchoFollow()
	first := runFollow(t, agent, followWork("twice", 0), &followPushes{reply: firstEcho.reply})
	firstEcho.awaitStdout(t, firstLine+secondLine)

	secondEcho := newEchoFollow()
	second := runFollow(t, agent, followWork("twice", 0), &followPushes{reply: secondEcho.reply})
	wantCode(t, <-first, fleetv1.ResultCode_RESULT_CODE_CANCELED)
	secondEcho.awaitStdout(t, firstLine+secondLine)
	stopSession(t, agent, "twice")
	if res := <-second; !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("second follow = %v, want ok with the exit record of a stopped child", res)
	}
}
