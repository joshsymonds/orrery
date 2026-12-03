package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
)

// answerID is the id of each Work that the Answer tests answer. Answer names it in the Result and reads it no further.
const answerID = "h1"

// answerRig is what the Answer tests run against: an Agent over a holderhost.Local in a short state directory, and a root
// that its git, command, file and gate works may name.
type answerRig struct {
	agent *Agent
	root  string
	state string
}

// newAnswerRig returns the rig of an Agent configured as extra says. The rest of the configuration is what the Answer
// tests need: the holders of nodeLocal, the state directory, a root, and config and Claude directories of their own.
func newAnswerRig(t *testing.T, extra AgentConfig) answerRig {
	t.Helper()
	local, stateDir := nodeLocal(t)
	root := t.TempDir()
	cfg := extra
	cfg.Holders = local
	cfg.StateDir = stateDir
	cfg.Roots = []string{root}
	cfg.ConfigDir = t.TempDir()
	cfg.ClaudeDir = t.TempDir()
	agent, err := NewAgent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return answerRig{agent: agent, root: root, state: stateDir}
}

// answer returns the Result that the rig's Agent answers work with.
func (r answerRig) answer(t *testing.T, work *fleetv1.Work) *fleetv1.Result {
	t.Helper()
	return r.agent.Answer(t.Context(), work)
}

// launch starts session under a holder on the rig's Agent, and fails the test unless the launch is answered ok.
func (r answerRig) launch(t *testing.T, session string) {
	t.Helper()
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: session, Launch: &fleetv1.LaunchSpec{Dir: r.root},
	}}}
	wantResult(t, r.answer(t, work), &fleetv1.Result{Id: answerID, Ok: true})
}

// wantResult fails the test unless got is want, as proto.Equal compares them.
func wantResult(t *testing.T, got, want *fleetv1.Result) {
	t.Helper()
	if !proto.Equal(got, want) {
		t.Fatalf("Result = %v, want %v", got, want)
	}
}

// wantCode fails the test unless got is a failed Result whose result_code is code.
func wantCode(t *testing.T, got *fleetv1.Result, code fleetv1.ResultCode) {
	t.Helper()
	if got.GetOk() || got.GetResultCode() != code {
		t.Fatalf("Result = %v, want a failed Result with result_code %s", got, code)
	}
}

// TestAnswerWorkGit runs git through Answer. A run that succeeds answers with its stdout and exit code 0. A run that git
// ends with an error answers ok with its exit code and stderr. A run in a directory outside the agent's roots is refused.
func TestAnswerWorkGit(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	repo := filepath.Join(rig.root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	v2InitRepo(t, repo)
	gitWork := func(dir string, args ...string) *fleetv1.Work {
		spec := &fleetv1.GitSpec{Dir: dir, Args: args, Env: v2GitEnv()}
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{Git: spec}}}
	}
	wantResult(t, rig.answer(t, gitWork(repo, "rev-parse", "--is-inside-work-tree")), &fleetv1.Result{
		Id:     answerID,
		Ok:     true,
		Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: []byte("true\n")}},
	})
	failing := rig.answer(t, gitWork(repo, "rev-parse", "--verify", "no-such-ref"))
	if !failing.GetOk() || failing.GetGit().GetExitCode() == 0 || len(failing.GetGit().GetStderr()) == 0 {
		t.Fatalf("git that fails = %v, want ok with its exit code and stderr", failing)
	}
	wantCode(t, rig.answer(t, gitWork(v2Sibling(t, rig.root), "status")), fleetv1.ResultCode_RESULT_CODE_REFUSED)
}

// TestAnswerWorkCommand runs a program through Answer. A program that exits non-zero answers with its exit code, stdout and
// stderr. A program that cannot start answers ok with Started false and the reason. A directory outside the agent's roots
// is refused.
func TestAnswerWorkCommand(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	commandWork := func(dir string, argv ...string) *fleetv1.Work {
		spec := &fleetv1.CommandSpec{Dir: dir, Argv: argv}
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{Command: spec}}}
	}
	ran := rig.answer(t, commandWork(rig.root, "sh", "-c", "printf out; printf err >&2; exit 3"))
	wantResult(t, ran, &fleetv1.Result{
		Id: answerID,
		Ok: true,
		Answer: &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{
			Started: true, ExitCode: 3, Stdout: []byte("out"), Stderr: []byte("err"),
		}},
	})
	missing := rig.answer(t, commandWork(rig.root, filepath.Join(rig.root, "no-such-program")))
	if !missing.GetOk() || missing.GetCommand().GetStarted() || missing.GetDetail() == "" {
		t.Fatalf("program that cannot start = %v, want ok, not started, with the reason", missing)
	}
	wantCode(t, rig.answer(t, commandWork(v2Sibling(t, rig.root), "true")), fleetv1.ResultCode_RESULT_CODE_REFUSED)
}

// TestAnswerWorkFile runs file-system methods through Answer. A write and a read answer with what was written, a read of a
// missing file answers ok with its errno, and a path outside the agent's roots is refused.
func TestAnswerWorkFile(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	path := filepath.Join(rig.root, "note")
	fileWork := func(spec *fleetv1.FileSpec) *fleetv1.Work {
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}}}
	}
	written := fileWork(&fleetv1.FileSpec{Operation: fileOpWrite, Path: path, Data: []byte("hello"), Perm: 0o600})
	wantResult(t, rig.answer(t, written), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{}},
	})
	wantResult(t, rig.answer(t, fileWork(&fleetv1.FileSpec{Operation: fileOpRead, Path: path})), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Data: []byte("hello")}},
	})
	missing := filepath.Join(rig.root, "missing")
	wantResult(t, rig.answer(t, fileWork(&fleetv1.FileSpec{Operation: fileOpRead, Path: missing})), &fleetv1.Result{
		Id: answerID, Ok: true,
		Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Error: fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST}},
	})
	outside := filepath.Join(v2Sibling(t, rig.root), "note")
	wantCode(t, rig.answer(t, fileWork(&fleetv1.FileSpec{Operation: fileOpRead, Path: outside})),
		fleetv1.ResultCode_RESULT_CODE_REFUSED)
}

// TestAnswerWorkSessions launches a session and lists it. Stop ends it, and end answers with the record that the stop left.
// Clear removes the session, which sessions then no longer lists, and a stop of a session with no holder is answered gone.
func TestAnswerWorkSessions(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	const session = "listed"
	sessionsWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
	if got := rig.answer(t, sessionsWork).GetSessions().GetSessions(); len(got) != 0 {
		t.Fatalf("sessions before any launch = %v, want none", got)
	}
	rig.launch(t, session)
	if got := rig.answer(t, sessionsWork).GetSessions().GetSessions(); !slices.Equal(got, []string{session}) {
		t.Fatalf("sessions after the launch = %v, want [%s]", got, session)
	}
	stopWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: session}}}
	wantResult(t, rig.answer(t, stopWork), &fleetv1.Result{Id: answerID, Ok: true})
	endWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_End{End: &fleetv1.End{Session: session}}}
	ended := rig.answer(t, endWork)
	if exit := ended.GetEnd(); !exit.GetWritten() ||
		exit.GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_STOPPED {
		t.Fatalf("end after stop = %v, want the stopped exit record", ended)
	}
	clearWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Clear{Clear: &fleetv1.Clear{Session: session}}}
	wantResult(t, rig.answer(t, clearWork), &fleetv1.Result{Id: answerID, Ok: true})
	if got := rig.answer(t, sessionsWork).GetSessions().GetSessions(); len(got) != 0 {
		t.Fatalf("sessions after clear = %v, want none", got)
	}
	unknown := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: "nobody"}}}
	wantCode(t, rig.answer(t, unknown), fleetv1.ResultCode_RESULT_CODE_GONE)
}

// TestAnswerWorkEndNoExitRecord kills a session, which leaves no exit record, and then ends it. End answers ok with no exit
// record, and its answer says the holder wrote none.
func TestAnswerWorkEndNoExitRecord(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	const session = "killed"
	rig.launch(t, session)
	killWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Kill{Kill: &fleetv1.Kill{Session: session}}}
	wantResult(t, rig.answer(t, killWork), &fleetv1.Result{Id: answerID, Ok: true})
	endWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_End{End: &fleetv1.End{Session: session}}}
	wantResult(t, rig.answer(t, endWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_End{End: &fleetv1.ExitAnswer{}},
	})
}

// TestAnswerWorkGate runs a gate through Answer. It launches the gate and checks that its holder lives, and that a second
// launch of the live session answers HOLDER_LIVE. Gate-stop ends the holder, which leaves its exit record, and gate-clear
// removes the directory with that record.
func TestAnswerWorkGate(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	g := newV2Gate(t)
	const session = "gated"
	spec := v2GateSpec(rig.root, rig.state, g, session, v2HeldScript)
	launchWork := v2GateLaunchWork(spec)
	wantResult(t, rig.answer(t, launchWork), &fleetv1.Result{Id: answerID, Ok: true})
	dir := v2HolderDir(rig.state, session)
	g.awaitStarted(t)
	wantCode(t, rig.answer(t, launchWork), fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE)

	aliveWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_HolderAlive{
		HolderAlive: &fleetv1.HolderAlive{HolderDir: dir},
	}}
	wantResult(t, rig.answer(t, aliveWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{Alive: true}},
	})
	stopWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir}}}
	wantResult(t, rig.answer(t, stopWork), &fleetv1.Result{Id: answerID, Ok: true})
	wantResult(t, rig.answer(t, aliveWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{}},
	})

	exitWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ExitRecord{
		ExitRecord: &fleetv1.ExitRecord{HolderDir: dir},
	}}
	stopped := rig.answer(t, exitWork)
	if !stopped.GetExitRecord().GetWritten() ||
		stopped.GetExitRecord().GetExit().GetExitReason() != fleetv1.ExitReason_EXIT_REASON_STOPPED {
		t.Fatalf("exit record after gate-stop = %v, want a stopped record", stopped)
	}
	clearWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_GateClear{
		GateClear: &fleetv1.GateClear{HolderDir: dir},
	}}
	wantResult(t, rig.answer(t, clearWork), &fleetv1.Result{Id: answerID, Ok: true})
	v2Absent(t, dir)
	wantResult(t, rig.answer(t, exitWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_ExitRecord{ExitRecord: &fleetv1.ExitAnswer{}},
	})
}

// TestAnswerWorkAlive asks whether this test's process lives under its own start time and not under another. It asks
// whether a directory with no holder has a live holder, and refuses a holder directory outside the agent's roots.
func TestAnswerWorkAlive(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	self := os.Getpid()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", self))
	if err != nil {
		t.Fatal(err)
	}
	began, err := procStart(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	processWork := func(start int64) *fleetv1.Work {
		pid := &fleetv1.ProcessAlive{Pid: int64(self), Start: start}
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_ProcessAlive{ProcessAlive: pid}}
	}
	wantResult(t, rig.answer(t, processWork(began)), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: true}},
	})
	wantResult(t, rig.answer(t, processWork(began+1)), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{}},
	})

	idle := filepath.Join(rig.root, "idle")
	if err = os.Mkdir(idle, 0o700); err != nil {
		t.Fatal(err)
	}
	holderWork := func(dir string) *fleetv1.Work {
		return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_HolderAlive{
			HolderAlive: &fleetv1.HolderAlive{HolderDir: dir},
		}}
	}
	wantResult(t, rig.answer(t, holderWork(idle)), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{}},
	})
	wantCode(t, rig.answer(t, holderWork(v2Sibling(t, rig.root))), fleetv1.ResultCode_RESULT_CODE_REFUSED)
}

// TestAnswerWorkWakeDeclineAndState runs the pane and state kinds through Answer. Wake-pane types its text through the
// agent's WakePane and answers whether it did. Decline-pane declines the question through the agent's HostPanes, and keeps
// the code of a refusal. Host-state answers with the host's state.
func TestAnswerWorkWakeDeclineAndState(t *testing.T) {
	type wakeCall struct{ server, pane, text string }
	var woke []wakeCall
	panes := &fakeHostPanes{}
	rig := newAnswerRig(t, AgentConfig{
		Panes: panes,
		WakePane: func(_ context.Context, server, pane, text string) (bool, error) {
			woke = append(woke, wakeCall{server: server, pane: pane, text: text})
			return true, nil
		},
		HostState: func(context.Context) (grants.HostState, error) {
			return grants.HostState{
				MemTotal: 8, MemAvailable: 4, CPUs: 2, Scopes: map[string]uint64{"unit.scope": 1},
			}, nil
		},
	})

	wakeWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_WakePane{WakePane: &fleetv1.WakePane{
		Server: "work", Pane: "%4", Text: "continue",
	}}}
	wantResult(t, rig.answer(t, wakeWork), &fleetv1.Result{
		Id: answerID, Ok: true, Answer: &fleetv1.Result_WakePane{WakePane: &fleetv1.WakePaneAnswer{Woke: true}},
	})
	if want := []wakeCall{{server: "work", pane: "%4", text: "continue"}}; !slices.Equal(woke, want) {
		t.Fatalf("WakePane calls = %v, want %v", woke, want)
	}

	declineWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_DeclinePane{DeclinePane: &fleetv1.DeclinePane{
		Pane: "%4", QuestionHash: "qh",
	}}}
	wantResult(t, rig.answer(t, declineWork), &fleetv1.Result{Id: answerID, Ok: true})
	if want := [][2]string{{"%4", "qh"}}; !slices.Equal(panes.declined, want) {
		t.Fatalf("DeclinePane calls = %v, want %v", panes.declined, want)
	}
	panes.declineErr = ErrQuestionNotOpen
	wantCode(t, rig.answer(t, declineWork), fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN)

	stateWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_HostState{HostState: &fleetv1.HostState{}}}
	wantResult(t, rig.answer(t, stateWork), &fleetv1.Result{Id: answerID, Ok: true, Answer: &fleetv1.Result_HostState{
		HostState: &fleetv1.HostStateAnswer{
			MemTotal: 8, MemAvailable: 4, Cpus: 2, Scopes: map[string]uint64{"unit.scope": 1},
		},
	}})
}

// TestAnswerWorkUnservedKindUnimplemented answers an attach and a gone, which Link serves rather than Answer. Each is answered
// failed with result_code unimplemented, and its detail names the kind.
func TestAnswerWorkUnservedKindUnimplemented(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	for _, tc := range []struct {
		kind string
		work *fleetv1.Work
	}{
		{kind: "attach", work: &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{}}}},
		{kind: "gone", work: &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Gone{Gone: &fleetv1.Gone{}}}},
	} {
		got := rig.answer(t, tc.work)
		if got.GetOk() || got.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED {
			t.Fatalf("Result of %s = %v, want a failed Result with result_code UNIMPLEMENTED", tc.kind, got)
		}
		if !strings.Contains(got.GetDetail(), tc.kind) {
			t.Fatalf("detail of %s = %q, want it to name the kind", tc.kind, got.GetDetail())
		}
	}
}

// TestAnswerResultCodeNamesEachCode checks that each kind of failure gives the result_code of its class: each holder, path,
// question, pane and link failure the class names, an error that names its own code, and any other error FAILED. It also
// checks that each Connect code gives the ResultCode of its name, and the Connect code unknown gives RESULT_CODE_UNKNOWN.
func TestAnswerResultCodeNamesEachCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want fleetv1.ResultCode
	}{
		{name: "gone", err: fmt.Errorf("node: session x is unknown: %w", holder.ErrGone), want: fleetv1.ResultCode_RESULT_CODE_GONE},
		{name: "unattachable", err: holder.ErrUnattachable, want: fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE},
		{
			name: "refused", err: fmt.Errorf("%w: a/b", errOutside),
			want: fleetv1.ResultCode_RESULT_CODE_REFUSED,
		},
		{name: "question not open", err: ErrQuestionNotOpen, want: fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN},
		{
			name: "pane in a tmux mode", err: fmt.Errorf("copy mode: %w", ErrPaneInMode),
			want: fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE,
		},
		{name: "holder live", err: holderLive("x"), want: fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE},
		{name: "other", err: errors.New("tmux is gone"), want: fleetv1.ResultCode_RESULT_CODE_FAILED},
	} {
		if got := resultCodeOf(tc.err); got != tc.want {
			t.Errorf("resultCodeOf(%s) = %s, want %s", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		code connect.Code
		want fleetv1.ResultCode
	}{
		{code: connect.CodeCanceled, want: fleetv1.ResultCode_RESULT_CODE_CANCELED},
		{code: connect.CodeInvalidArgument, want: fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
		{code: connect.CodeUnimplemented, want: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED},
		{code: connect.CodeUnavailable, want: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE},
		{code: connect.CodeNotFound, want: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND},
		{code: connect.CodeDeadlineExceeded, want: fleetv1.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED},
		{code: connect.CodeAborted, want: fleetv1.ResultCode_RESULT_CODE_ABORTED},
		{code: connect.CodeUnknown, want: fleetv1.ResultCode_RESULT_CODE_UNKNOWN},
	} {
		if got := ResultCodeOf(tc.code); got != tc.want {
			t.Errorf("ResultCodeOf(%v) = %s, want %s", tc.code, got, tc.want)
		}
	}
}
