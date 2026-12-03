package node

import (
	"context"
	"fmt"
	"io/fs"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
)

// Answer runs the host-work item work and returns the Result it answers with. It serves the host-work kinds from launch on,
// except attach, gate_attach and gone, which Link serves. Each kind has the outcome and the checks of the op of the same
// name, since it runs the same method of the agent that the op runs. A Response with a Code becomes a failed Result, whose
// result_code is the ResultCode that Code names and whose detail is its message. Any other kind is answered failed with
// result_code unimplemented, which names the kind.
func (a *Agent) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	req, ok := requestOf(work)
	if !ok {
		return unimplemented(work)
	}
	resp := a.serve(ctx, req)
	result := &fleetv1.Result{Id: work.GetId(), Ok: resp.Code == "", Detail: resp.Message}
	if resp.Code != "" {
		result.ResultCode = resultCodeOfCode(resp.Code)
	}
	if resp.Code == "" {
		setAnswer(result, work, resp)
	}
	return result
}

// resultCodeOfCode returns the ResultCode that a failed Response's Code names. Each node Code has its own value, and any
// other failure is RESULT_CODE_FAILED, which the Result's detail describes.
func resultCodeOfCode(code Code) fleetv1.ResultCode {
	switch code {
	case CodeGone:
		return fleetv1.ResultCode_RESULT_CODE_GONE
	case CodeUnattachable:
		return fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE
	case CodeNoAnswer:
		return fleetv1.ResultCode_RESULT_CODE_NO_ANSWER
	case CodeRefused:
		return fleetv1.ResultCode_RESULT_CODE_REFUSED
	case CodeQuestionNotOpen:
		return fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN
	case CodePaneInMode:
		return fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE
	case CodeHolderLive:
		return fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE
	default:
		return fleetv1.ResultCode_RESULT_CODE_FAILED
	}
}

// ResultCodeOf returns the ResultCode of a failed call whose Connect code is code. Each Connect code has the ResultCode of
// the same name, and a code that is not one of them is RESULT_CODE_UNKNOWN, which has no code of its own.
func ResultCodeOf(code connect.Code) fleetv1.ResultCode {
	for _, pair := range connectResultCodePairs() {
		if pair.code == code {
			return pair.result
		}
	}
	return fleetv1.ResultCode_RESULT_CODE_UNKNOWN
}

// connectResultCodePair pairs a Connect code with the ResultCode of the same name.
type connectResultCodePair struct {
	code   connect.Code
	result fleetv1.ResultCode
}

// connectResultCodePairs returns the pair of each Connect code with the ResultCode of the same name, which ResultCodeOf
// looks up.
func connectResultCodePairs() []connectResultCodePair {
	return []connectResultCodePair{
		{connect.CodeCanceled, fleetv1.ResultCode_RESULT_CODE_CANCELED},
		{connect.CodeInvalidArgument, fleetv1.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
		{connect.CodeDeadlineExceeded, fleetv1.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED},
		{connect.CodeNotFound, fleetv1.ResultCode_RESULT_CODE_NOT_FOUND},
		{connect.CodeUnimplemented, fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED},
		{connect.CodeUnavailable, fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE},
		{connect.CodeAlreadyExists, fleetv1.ResultCode_RESULT_CODE_ALREADY_EXISTS},
		{connect.CodePermissionDenied, fleetv1.ResultCode_RESULT_CODE_PERMISSION_DENIED},
		{connect.CodeResourceExhausted, fleetv1.ResultCode_RESULT_CODE_RESOURCE_EXHAUSTED},
		{connect.CodeFailedPrecondition, fleetv1.ResultCode_RESULT_CODE_FAILED_PRECONDITION},
		{connect.CodeAborted, fleetv1.ResultCode_RESULT_CODE_ABORTED},
		{connect.CodeOutOfRange, fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE},
		{connect.CodeInternal, fleetv1.ResultCode_RESULT_CODE_INTERNAL},
		{connect.CodeDataLoss, fleetv1.ResultCode_RESULT_CODE_DATA_LOSS},
		{connect.CodeUnauthenticated, fleetv1.ResultCode_RESULT_CODE_UNAUTHENTICATED},
	}
}

// serve returns the Response to req, which Answer serves. Git, command and end run on ctx alone, since a Work has no
// connection whose end would end them: the run ends when its ctx ends, which on a host is when the controller withdraws the
// item or the Take stream that delivered it ends. Every other op is answered as answer gives it.
func (a *Agent) serve(ctx context.Context, req Request) Response {
	switch req.Op {
	case OpGit:
		return a.git(ctx, req.Git)
	case OpCommand:
		return a.command(ctx, req.Command)
	case OpEnd:
		return a.endOf(ctx, req.Session)
	default:
		return a.answer(ctx, req)
	}
}

// KindName returns the name of work's kind as the Work's oneof names it, such as launch or gate_stop, and "" when work has
// no kind.
func KindName(work *fleetv1.Work) string {
	msg := work.ProtoReflect()
	field := msg.WhichOneof(msg.Descriptor().Oneofs().ByName("kind"))
	if field == nil {
		return ""
	}
	return string(field.Name())
}

// unimplemented returns the failed Result that answers work, a kind that Answer does not serve, with result_code
// unimplemented. Its detail names the kind.
func unimplemented(work *fleetv1.Work) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         work.GetId(),
		ResultCode: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
		Detail:     fmt.Sprintf("node: Answer does not serve work kind %s", KindName(work)),
	}
}

// requestOf returns the Request that the op of work's kind takes, and whether Answer serves work's kind.
func requestOf(work *fleetv1.Work) (Request, bool) {
	if req, ok := sessionRequest(work); ok {
		return req, true
	}
	return hostRequest(work)
}

// sessionRequest returns the Request of work when its kind acts on a session, and whether it does.
func sessionRequest(work *fleetv1.Work) (Request, bool) {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Launch:
		return Request{
			Op:      OpLaunch,
			Session: kind.Launch.GetSession(),
			Launch:  launchSpecOf(kind.Launch.GetLaunch()),
		}, true
	case *fleetv1.Work_Stop:
		return Request{Op: OpStop, Session: kind.Stop.GetSession()}, true
	case *fleetv1.Work_Kill:
		return Request{Op: OpKill, Session: kind.Kill.GetSession()}, true
	case *fleetv1.Work_Clear:
		return Request{Op: OpClear, Session: kind.Clear.GetSession()}, true
	case *fleetv1.Work_StopOrphan:
		return Request{Op: OpStopOrphan, Session: kind.StopOrphan.GetSession()}, true
	case *fleetv1.Work_End:
		return Request{Op: OpEnd, Session: kind.End.GetSession()}, true
	case *fleetv1.Work_Sessions:
		return Request{Op: OpSessions}, true
	default:
		return Request{}, false
	}
}

// hostRequest returns the Request of work when its kind runs a git, file, gate, leftover, liveness, host-state or pane
// call, and whether it does.
func hostRequest(work *fleetv1.Work) (Request, bool) {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Git:
		return Request{Op: OpGit, Git: gitSpecOf(kind.Git.GetGit())}, true
	case *fleetv1.Work_Command:
		return Request{Op: OpCommand, Command: commandSpecOf(kind.Command.GetCommand())}, true
	case *fleetv1.Work_File:
		return Request{Op: OpFile, File: fileSpecOf(kind.File.GetFile())}, true
	case *fleetv1.Work_GateLaunch:
		return Request{Op: OpGateLaunch, Gate: gateSpecOf(kind.GateLaunch.GetGate())}, true
	case *fleetv1.Work_GateStop:
		return Request{Op: OpGateStop, HolderDir: kind.GateStop.GetHolderDir()}, true
	case *fleetv1.Work_GateClear:
		return Request{Op: OpGateClear, HolderDir: kind.GateClear.GetHolderDir()}, true
	case *fleetv1.Work_ExitRecord:
		return Request{Op: OpExitRecord, HolderDir: kind.ExitRecord.GetHolderDir()}, true
	case *fleetv1.Work_KillLeftovers:
		return Request{Op: OpKillLeftovers, HolderDir: kind.KillLeftovers.GetHolderDir()}, true
	case *fleetv1.Work_ProcessAlive:
		return Request{
			Op:    OpProcessAlive,
			PID:   int(kind.ProcessAlive.GetPid()),
			Start: kind.ProcessAlive.GetStart(),
		}, true
	case *fleetv1.Work_HolderAlive:
		return Request{Op: OpHolderAlive, HolderDir: kind.HolderAlive.GetHolderDir()}, true
	case *fleetv1.Work_HostState:
		return Request{Op: OpHostState}, true
	case *fleetv1.Work_WakePane:
		return Request{
			Op:     OpWakePane,
			Server: kind.WakePane.GetServer(),
			Pane:   kind.WakePane.GetPane(),
			Text:   kind.WakePane.GetText(),
		}, true
	case *fleetv1.Work_DeclinePane:
		return Request{
			Op:           OpDeclinePane,
			Pane:         kind.DeclinePane.GetPane(),
			QuestionHash: kind.DeclinePane.GetQuestionHash(),
		}, true
	default:
		return Request{}, false
	}
}

// launchSpecOf returns the LaunchSpec that spec describes, or nil when spec is nil, so the launch names no spec.
func launchSpecOf(spec *fleetv1.LaunchSpec) *LaunchSpec {
	if spec == nil {
		return nil
	}
	return &LaunchSpec{
		Dir:    spec.GetDir(),
		Resume: spec.GetResume(),
		Model:  spec.GetModel(),
		Agent:  spec.GetAgent(),
		Agents: spec.GetAgents(),
		Schema: spec.GetSchema(),
		Step:   spec.GetStep(),
	}
}

// gitSpecOf returns the GitSpec that spec describes, or nil when spec is nil, so the git names no run.
func gitSpecOf(spec *fleetv1.GitSpec) *GitSpec {
	if spec == nil {
		return nil
	}
	return &GitSpec{
		Dir:       spec.GetDir(),
		Args:      spec.GetArgs(),
		Env:       spec.GetEnv(),
		Stdin:     spec.GetStdin(),
		Remote:    spec.GetRemote(),
		WaitDelay: time.Duration(spec.GetWaitDelay()),
	}
}

// commandSpecOf returns the CommandSpec that spec describes, or nil when spec is nil, so the command names no program.
func commandSpecOf(spec *fleetv1.CommandSpec) *CommandSpec {
	if spec == nil {
		return nil
	}
	return &CommandSpec{Dir: spec.GetDir(), Argv: spec.GetArgv()}
}

// fileSpecOf returns the FileSpec that spec describes, or nil when spec is nil, so the file op names no spec.
func fileSpecOf(spec *fleetv1.FileSpec) *FileSpec {
	if spec == nil {
		return nil
	}
	return &FileSpec{
		Op:      FileOp(spec.GetOp()),
		Path:    spec.GetPath(),
		Root:    spec.GetRoot(),
		Name:    spec.GetName(),
		Target:  spec.GetTarget(),
		Pattern: spec.GetPattern(),
		Data:    spec.GetData(),
		Perm:    fs.FileMode(spec.GetPerm()),
	}
}

// gateSpecOf returns the GateSpec that spec describes, or nil when spec is nil, so the gate launch names no gate.
func gateSpecOf(spec *fleetv1.GateSpec) *GateSpec {
	if spec == nil {
		return nil
	}
	return &GateSpec{
		Scope:    spec.GetScope(),
		StateDir: spec.GetStateDir(),
		Session:  spec.GetSession(),
		Path:     spec.GetPath(),
		Args:     spec.GetArgs(),
		Dir:      spec.GetDir(),
		Env:      spec.GetEnv(),
		Limit:    time.Duration(spec.GetLimit()),
		Tail:     int(spec.GetTail()),
	}
}

// setAnswer sets the answer that work's kind carries, from resp, the Response that answers work without a Code. A kind
// that carries no answer sets none.
func setAnswer(result *fleetv1.Result, work *fleetv1.Work, resp Response) {
	switch work.GetKind().(type) {
	case *fleetv1.Work_Sessions:
		result.Answer = &fleetv1.Result_Sessions{Sessions: &fleetv1.SessionsAnswer{Sessions: resp.Sessions}}
	case *fleetv1.Work_End:
		result.Answer = &fleetv1.Result_End{End: exitAnswer(resp.Exit)}
	case *fleetv1.Work_ExitRecord:
		result.Answer = &fleetv1.Result_ExitRecord{ExitRecord: exitAnswer(resp.Exit)}
	case *fleetv1.Work_Git:
		result.Answer = &fleetv1.Result_Git{Git: gitAnswer(resp.Git)}
	case *fleetv1.Work_Command:
		result.Answer = &fleetv1.Result_Command{Command: commandAnswer(resp.Command)}
	case *fleetv1.Work_File:
		result.Answer = &fleetv1.Result_File{File: fileAnswer(resp.File)}
	case *fleetv1.Work_ProcessAlive:
		result.Answer = &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: resp.Alive}}
	case *fleetv1.Work_HolderAlive:
		result.Answer = &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{Alive: resp.Alive}}
	case *fleetv1.Work_HostState:
		result.Answer = &fleetv1.Result_HostState{HostState: hostStateAnswer(resp.HostState)}
	case *fleetv1.Work_WakePane:
		result.Answer = &fleetv1.Result_WakePane{WakePane: &fleetv1.WakePaneAnswer{Woke: resp.Woke}}
	}
}

// exitAnswer returns the ExitAnswer of exit, which is nil when the holder wrote no exit record.
func exitAnswer(exit *holder.Exit) *fleetv1.ExitAnswer {
	if exit == nil {
		return &fleetv1.ExitAnswer{}
	}
	return &fleetv1.ExitAnswer{Written: true, Exit: exitOf(exit)}
}

// exitOf returns the Exit that the exit record exit holds.
func exitOf(exit *holder.Exit) *fleetv1.Exit {
	out := &fleetv1.Exit{
		Reason:      exit.Reason,
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		Stderr:      exit.Stderr,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		out.Cost = &fleetv1.GateCost{CpuUsec: exit.Cost.CPUUsec, PeakBytes: exit.Cost.PeakBytes}
	}
	return out
}

// gitAnswer returns the GitAnswer of git. The Response of a git that is not failed always carries its GitResult.
func gitAnswer(git *GitResult) *fleetv1.GitAnswer {
	return &fleetv1.GitAnswer{
		Started:  git.Started,
		ExitCode: int64(git.ExitCode),
		Stdout:   git.Stdout,
		Stderr:   git.Stderr,
	}
}

// commandAnswer returns the CommandAnswer of command. The Response of a command that is not failed always carries its
// CommandResult.
func commandAnswer(command *CommandResult) *fleetv1.CommandAnswer {
	return &fleetv1.CommandAnswer{
		Started:  command.Started,
		ExitCode: int64(command.ExitCode),
		Stdout:   command.Stdout,
		Stderr:   command.Stderr,
	}
}

// fileAnswer returns the FileAnswer of file. The Response of a file op that is not failed always carries its FileResult.
func fileAnswer(file *FileResult) *fleetv1.FileAnswer {
	out := &fleetv1.FileAnswer{Data: file.Data, Path: file.Path, Errno: string(file.Errno)}
	if file.Info != nil {
		out.Info = protoFileInfo(*file.Info)
	}
	out.Entries = make([]*fleetv1.FileInfo, 0, len(file.Entries))
	for _, entry := range file.Entries {
		out.Entries = append(out.Entries, protoFileInfo(entry))
	}
	return out
}

// protoFileInfo returns the proto FileInfo of info.
func protoFileInfo(info FileInfo) *fleetv1.FileInfo {
	return &fleetv1.FileInfo{
		Name:    info.Name,
		Size:    info.Size,
		Mode:    uint32(info.Mode),
		ModTime: timestamppb.New(info.ModTime),
		IsDir:   info.IsDir,
	}
}

// hostStateAnswer returns the HostStateAnswer of state. The Response of a host-state op that is not failed always carries
// its HostState.
func hostStateAnswer(state *grants.HostState) *fleetv1.HostStateAnswer {
	return &fleetv1.HostStateAnswer{
		PressureSomeAvg10: state.PressureSomeAvg10,
		PressureRead:      state.PressureRead,
		MemTotal:          state.MemTotal,
		MemAvailable:      state.MemAvailable,
		Cpus:              int64(state.CPUs),
		GateSliceCpuUsec:  state.GateSliceCPUUsec,
		GateSliceMemory:   state.GateSliceMemory,
		Scopes:            state.Scopes,
	}
}
