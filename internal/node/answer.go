package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// Answer runs the host-work item work and returns the Result it answers with. It serves the host-work kinds from launch
// on, except follow, which Follow serves. Each kind has the outcome and the checks of the op of the
// same name, since it runs the same method of the agent that the op runs. A run that fails answers a failed Result,
// whose result_code is the ResultCode that resultCodeOf gives the failure and whose detail is its message. Any other
// kind is answered failed with result_code unimplemented, which names the kind.
func (a *Agent) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	result := &fleetv1.Result{Id: work.GetId(), Ok: true}
	if err := a.carryOut(ctx, work, result); err != nil {
		failed := failedResult(work.GetId(), err)
		failed.Answer = result.GetAnswer()
		return failed
	}
	return result
}

// carryOut runs the work of work's kind, which Answer serves, and sets the answer it gives on result. The holder, gate and
// session kinds, and the write and cursor kinds of a follow, run here, and the host's own kinds in carryOutHost. Git and command
// run on ctx alone, since a Work has no connection whose end would end them: the run ends when its ctx ends, which on
// a host is when the controller withdraws the item or the Take stream that delivered it ends.
func (a *Agent) carryOut(ctx context.Context, work *fleetv1.Work, result *fleetv1.Result) error {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Launch:
		return a.launch(ctx, kind.Launch)
	case *fleetv1.Work_Stop:
		return a.holderOp(ctx, kind.Stop.GetSession(), a.cfg.Holders.Stop)
	case *fleetv1.Work_Kill:
		return a.holderOp(ctx, kind.Kill.GetSession(), a.cfg.Holders.Kill)
	case *fleetv1.Work_Clear:
		return a.holderOp(ctx, kind.Clear.GetSession(), a.cfg.Holders.Clear)
	case *fleetv1.Work_StopOrphan:
		return a.holderOp(ctx, kind.StopOrphan.GetSession(), a.cfg.Holders.StopOrphan)
	case *fleetv1.Work_Sessions:
		return a.sessions(ctx, result)
	case *fleetv1.Work_GateLaunch:
		return a.gateLaunch(ctx, kind.GateLaunch.GetGate())
	case *fleetv1.Work_GateStop:
		return a.gateStop(ctx, kind.GateStop.GetHolderDir(), kind.GateStop.GetKill())
	case *fleetv1.Work_GateClear:
		return a.gateClear(ctx, kind.GateClear.GetHolderDir())
	case *fleetv1.Work_ExitRecord:
		return a.exitRecord(kind.ExitRecord.GetHolderDir(), result)
	case *fleetv1.Work_KillLeftovers:
		return a.killLeftovers(kind.KillLeftovers.GetHolderDir())
	case *fleetv1.Work_Write:
		return a.write(ctx, kind.Write, result)
	case *fleetv1.Work_Cursor:
		return a.cursor(kind.Cursor)
	default:
		return a.carryOutHost(ctx, work, result)
	}
}

// carryOutHost runs the work of work's kind when carryOut does not hold it: the host's own git, command, file, liveness,
// pane and agent folder kinds. Any other kind is unimplemented here.
func (a *Agent) carryOutHost(ctx context.Context, work *fleetv1.Work, result *fleetv1.Result) error {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Git:
		return a.git(ctx, kind.Git.GetGit(), result)
	case *fleetv1.Work_Command:
		return a.command(ctx, kind.Command.GetCommand(), result)
	case *fleetv1.Work_File:
		return a.file(ctx, kind.File.GetFile(), result)
	case *fleetv1.Work_ProcessAlive:
		alive := kind.ProcessAlive
		result.Answer = &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{
			Alive: processAlive(int(alive.GetPid()), alive.GetStart()),
		}}
		return nil
	case *fleetv1.Work_HolderAlive:
		return a.holderAlive(kind.HolderAlive.GetHolderDir(), result)
	case *fleetv1.Work_WakePane:
		return a.wakePane(ctx, kind.WakePane, result)
	case *fleetv1.Work_DeclinePane:
		return a.declinePane(ctx, kind.DeclinePane)
	case *fleetv1.Work_OpenPane:
		return a.openPane(ctx, kind.OpenPane, result)
	case *fleetv1.Work_AgentFolder:
		return a.agentFolder(ctx, kind.AgentFolder, result)
	default:
		return codedError{
			code: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
			err:  fmt.Errorf("node: Answer does not serve work kind %s", KindName(work)),
		}
	}
}

// openPane carries out the picker action open names on this machine's own tmux, through the agent's PaneOpener, and
// answers with the session and pane the action reached. A failed open still answers, with whether the action ran, so
// that serve retries the pane lookup alone. An agent whose panes cannot open a pane fails the op.
func (a *Agent) openPane(ctx context.Context, open *fleetv1.OpenPane, result *fleetv1.Result) error {
	opener, ok := a.cfg.Panes.(PaneOpener)
	if !ok {
		return errors.New("agent opens no panes")
	}
	answer, err := opener.Open(ctx, open)
	result.Answer = &fleetv1.Result_OpenPane{OpenPane: answer}
	if err != nil {
		return fmt.Errorf("node: open a picker pane: %w", err)
	}
	return nil
}

// codedError is an error that a failed Result reports with the result_code it carries, rather than the one that its
// cause classes it by. Its message is the Result's detail.
type codedError struct {
	code fleetv1.ResultCode
	err  error
}

// Error returns the message of the error that e carries.
func (e codedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the error that e carries, so that errors.Is still finds its cause.
func (e codedError) Unwrap() error {
	return e.err
}

// failedResult returns the failed Result that answers the Work id with err. Its result_code is resultCodeOf(err), and
// its detail is err's message.
func failedResult(id string, err error) *fleetv1.Result {
	return &fleetv1.Result{Id: id, ResultCode: resultCodeOf(err), Detail: err.Error()}
}

// resultCodeOf returns the result_code of a failed Result whose cause is err. An error that carries its code keeps it.
// Otherwise an error that wraps holder.ErrGone or holder.ErrUnattachable is GONE or UNATTACHABLE, one that wraps
// errOutside is REFUSED, one that wraps ErrQuestionNotOpen or ErrPaneInMode is QUESTION_NOT_OPEN or PANE_IN_MODE, and
// any other error is FAILED, which the Result's detail describes. An error that wraps ErrNoServer is FAILED_PRECONDITION.
func resultCodeOf(err error) fleetv1.ResultCode {
	var coded codedError
	switch {
	case errors.As(err, &coded):
		return coded.code
	case errors.Is(err, ErrNoServer):
		return fleetv1.ResultCode_RESULT_CODE_FAILED_PRECONDITION
	case errors.Is(err, holder.ErrGone):
		return fleetv1.ResultCode_RESULT_CODE_GONE
	case errors.Is(err, holder.ErrUnattachable):
		return fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE
	case errors.Is(err, errOutside):
		return fleetv1.ResultCode_RESULT_CODE_REFUSED
	case errors.Is(err, ErrQuestionNotOpen):
		return fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN
	case errors.Is(err, ErrPaneInMode):
		return fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE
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

// exitAnswer returns the ExitAnswer of exit, which is empty when the holder wrote no exit record.
func exitAnswer(exit *holder.Exit) *fleetv1.ExitAnswer {
	if exit == nil {
		return &fleetv1.ExitAnswer{}
	}
	return &fleetv1.ExitAnswer{Written: true, Exit: exitOf(exit)}
}

// exitOf returns the Exit that the exit record exit holds.
func exitOf(exit *holder.Exit) *fleetv1.Exit {
	out := &fleetv1.Exit{
		ExitReason:  exitReasonOf(exit.Reason),
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		StdoutBytes: exit.StdoutBytes,
		Stderr:      exit.Stderr,
		StderrBytes: exit.StderrBytes,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		out.Cost = &fleetv1.GateCost{
			CpuUsec:          exit.Cost.CPUUsec,
			PeakBytes:        exit.Cost.PeakBytes,
			LongestStallUsec: exit.Cost.LongestStallUsec,
			HeldUsec:         exit.Cost.HeldUsec,
			Gpu:              gpuUseOf(exit.Cost.GPU),
		}
	}
	return out
}

// gpuUseOf returns the fleet/v1 GPUUse that use is, or nil for no GPU use.
func gpuUseOf(use *holder.GPUUse) *fleetv1.GPUUse {
	if use == nil {
		return nil
	}
	return &fleetv1.GPUUse{GpuUsec: use.GPUUsec, PeakVramBytes: use.PeakVRAMBytes}
}

// exitReasonOf returns the ExitReason that the holder's reason names, or EXIT_REASON_UNSPECIFIED when it names none.
func exitReasonOf(reason string) fleetv1.ExitReason {
	switch reason {
	case holder.ReasonExited:
		return fleetv1.ExitReason_EXIT_REASON_EXITED
	case holder.ReasonStopped:
		return fleetv1.ExitReason_EXIT_REASON_STOPPED
	case holder.ReasonLimit:
		return fleetv1.ExitReason_EXIT_REASON_LIMIT
	default:
		return fleetv1.ExitReason_EXIT_REASON_UNSPECIFIED
	}
}

// protoFileInfo returns the proto FileInfo of info.
func protoFileInfo(info fs.FileInfo) *fleetv1.FileInfo {
	return &fleetv1.FileInfo{
		Name:    info.Name(),
		Size:    info.Size(),
		Mode:    uint32(info.Mode()),
		ModTime: timestamppb.New(info.ModTime()),
		IsDir:   info.IsDir(),
	}
}
