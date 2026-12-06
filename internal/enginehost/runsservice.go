package enginehost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// runUnavailableMessage is the message every Runs RPC is refused with when there is no process run store.
const runUnavailableMessage = "process run store unavailable"

// RunStore is the set of process run operations the Runs service answers with. *store.Store satisfies it.
type RunStore interface {
	ProcessRuns(ctx context.Context, repository string) ([]store.ProcessRun, error)
	ProcessRun(ctx context.Context, id int64) (store.ProcessRun, []store.ProcessRunTest, error)
}

// runsService implements the Runs RPCs over runs. A nil runs answers every RPC as unavailable.
type runsService struct {
	enginev1connect.UnimplementedRunsHandler
	runs RunStore
}

// ready returns the refusal every Runs RPC gets when there is no process run store.
func (s *runsService) ready() error {
	if s.runs == nil {
		return refuseEpic(connect.CodeUnavailable, runUnavailableMessage)
	}
	return nil
}

// ListRuns returns the process runs of the repository the request names, or of every repository when it names none,
// newest first.
func (s *runsService) ListRuns(
	ctx context.Context,
	req *connect.Request[v1.ListRunsRequest],
) (*connect.Response[v1.ListRunsResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	runs, err := s.runs.ProcessRuns(ctx, req.Msg.GetRepository())
	if err != nil {
		return nil, epicStoreError(err)
	}
	messages, err := processRunMessages(runs)
	if err != nil {
		return nil, epicStoreError(err)
	}
	return connect.NewResponse(&v1.ListRunsResponse{Runs: messages}), nil
}

// GetRun returns the process run the request names, with its tests, longest first. An id no run has is refused as
// NotFound.
func (s *runsService) GetRun(
	ctx context.Context,
	req *connect.Request[v1.GetRunRequest],
) (*connect.Response[v1.GetRunResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	run, tests, err := s.runs.ProcessRun(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrProcessRunNotFound) {
			return nil, refuseEpic(connect.CodeNotFound, fmt.Sprintf("id: no process run %d", id))
		}
		return nil, epicStoreError(err)
	}
	message, err := processRunMessage(run)
	if err != nil {
		return nil, epicStoreError(err)
	}
	return connect.NewResponse(&v1.GetRunResponse{
		Run:   message,
		Tests: epicMap(tests, processRunTestMessage),
	}), nil
}

// processRunMessages returns runs as their messages, in order. It fails when a run's round or exit is outside the range
// of int32, which the message cannot carry.
func processRunMessages(runs []store.ProcessRun) ([]*v1.ProcessRun, error) {
	out := make([]*v1.ProcessRun, 0, len(runs))
	for _, run := range runs {
		message, err := processRunMessage(run)
		if err != nil {
			return nil, err
		}
		out = append(out, message)
	}
	return out, nil
}

// processRunMessage returns run as its message. Each optional field is set only when the run has its value, so a value
// the run lacks is absent rather than zero. It fails when the run's round or exit is outside the range of int32.
func processRunMessage(run store.ProcessRun) (*v1.ProcessRun, error) {
	round, err := int32Of("round", run.Round)
	if err != nil {
		return nil, err
	}
	out := &v1.ProcessRun{
		Id:               run.ID,
		Kind:             run.Kind,
		Repository:       run.Repository,
		Epic:             run.Epic,
		Task:             run.Task,
		Step:             run.Step,
		Gate:             run.Gate,
		Round:            round,
		Host:             run.Host,
		Argv:             run.Argv,
		Command:          run.Command,
		CommandKey:       run.CommandKey,
		Workspace:        run.Workspace,
		Revision:         run.Revision,
		StartedMs:        unixMilliOf(run.Started),
		EndedMs:          unixMilliOf(run.Ended),
		RunUsec:          run.RunUsec,
		Machine:          run.Machine,
		MachineInstance:  run.MachineInstance,
		Output:           run.Output,
		HostLoadStart:    optionalFloat64(run.HostLoadStart),
		HostLoadEnd:      optionalFloat64(run.HostLoadEnd),
		MachineLoadStart: optionalFloat64(run.MachineLoadStart),
		MachineLoadEnd:   optionalFloat64(run.MachineLoadEnd),
	}
	if run.Exit != nil {
		exit, exitErr := int32Of("exit", *run.Exit)
		if exitErr != nil {
			return nil, exitErr
		}
		out.Exit = &exit
	}
	if run.Killed != nil {
		killed := *run.Killed
		out.Killed = &killed
	}
	if run.Cost != nil {
		cpu, peak := run.Cost.CPUUsec, run.Cost.PeakBytes
		out.CpuUsec = &cpu
		out.PeakBytes = &peak
	}
	return out, nil
}

// processRunTestMessage returns test as its message.
func processRunTestMessage(test store.ProcessRunTest) *v1.ProcessRunTest {
	return &v1.ProcessRunTest{
		Name:         test.Name,
		Package:      test.Package,
		DurationUsec: test.Duration.Microseconds(),
		Outcome:      test.Outcome,
	}
}

// unixMilliOf returns t in unix milliseconds, and 0 for the zero time, which is not known.
func unixMilliOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// optionalFloat64 returns a copy of v, nil when v is unset, so a run and the message it became share no pointer.
func optionalFloat64(v *float64) *float64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}
