package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// stepNotFound is the fixed message for a Steps call on an id that is not a step.
const stepNotFound = "step not found"

// stepsUnavailable is the fixed message for a Steps call when serve has no step client.
const stepsUnavailable = "step service unavailable"

// stepsServer answers orrery.v1.Steps by forwarding Hold, Nudge and Stop to steps. Each of them first asks StepStatus,
// and forwards only an id it finds. Result answers the row's result. A nil steps answers unavailable.
type stepsServer struct {
	steps   StepClient
	timeout time.Duration
	clock   rpcretry.Clock
}

// Hold forwards a hold on a step to the engine.
func (s stepsServer) Hold(
	ctx context.Context,
	req *connect.Request[orreryv1.StepsHoldRequest],
) (*connect.Response[orreryv1.StepsHoldResponse], error) {
	id := req.Msg.GetId()
	err := s.forward(ctx, id, rpcretry.Unavailable, func(ctx context.Context, steps StepClient) error {
		_, err := steps.HoldStep(ctx, connect.NewRequest(&enginev1.HoldStepRequest{Id: id}))
		return wrapEngine("hold", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.StepsHoldResponse{}), nil
}

// Nudge forwards the owner's text to a step. It is retried only when its connection was never made, so a nudge cut
// mid-call, which the step may already have taken, is answered and not sent again.
func (s stepsServer) Nudge(
	ctx context.Context,
	req *connect.Request[orreryv1.StepsNudgeRequest],
) (*connect.Response[orreryv1.StepsNudgeResponse], error) {
	id := req.Msg.GetId()
	text := req.Msg.GetText()
	err := s.forward(ctx, id, rpcretry.NeverConnected, func(ctx context.Context, steps StepClient) error {
		_, err := steps.NudgeStep(ctx, connect.NewRequest(&enginev1.NudgeStepRequest{Id: id, Text: text}))
		return wrapEngine("nudge", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.StepsNudgeResponse{}), nil
}

// Stop forwards a stop on a step to the engine.
func (s stepsServer) Stop(
	ctx context.Context,
	req *connect.Request[orreryv1.StepsStopRequest],
) (*connect.Response[orreryv1.StepsStopResponse], error) {
	id := req.Msg.GetId()
	err := s.forward(ctx, id, rpcretry.Unavailable, func(ctx context.Context, steps StepClient) error {
		_, err := steps.StopStep(ctx, connect.NewRequest(&enginev1.StopStepRequest{Id: id}))
		return wrapEngine("stop", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.StepsStopResponse{}), nil
}

// forward answers unavailable for a nil client, asks StepStatus about id, and then runs call. A lookup that finds no
// step answers not_found and runs nothing. call is retried while retryable accepts its error.
func (s stepsServer) forward(
	ctx context.Context,
	id string,
	retryable func(error) bool,
	call func(context.Context, StepClient) error,
) error {
	if s.steps == nil {
		return listError(connect.CodeUnavailable, stepsUnavailable)
	}
	if _, err := s.status(ctx, id); err != nil {
		return err
	}
	err := retryUnder(ctx, s.clock, s.timeout, retryable, func(ctx context.Context) error {
		return call(ctx, s.steps)
	})
	if err != nil {
		return translateError(err)
	}
	return nil
}

// Result answers the full result of a step. It asks StepStatus for the row and answers its result.
func (s stepsServer) Result(
	ctx context.Context,
	req *connect.Request[orreryv1.StepsResultRequest],
) (*connect.Response[orreryv1.StepsResultResponse], error) {
	if s.steps == nil {
		return nil, listError(connect.CodeUnavailable, stepsUnavailable)
	}
	step, err := s.status(ctx, req.Msg.GetId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.StepsResultResponse{Result: step.GetResult()}), nil
}

// status returns the row StepStatus finds for id. It retries an unavailable answer. not_found answers not_found
// "step not found", and any other StepStatus error answers as translateError does.
func (s stepsServer) status(ctx context.Context, id string) (*enginev1.Step, error) {
	var resp *connect.Response[enginev1.StepStatusResponse]
	err := retryUnder(ctx, s.clock, s.timeout, rpcretry.Unavailable, func(ctx context.Context) error {
		var err error
		resp, err = s.steps.StepStatus(ctx, connect.NewRequest(&enginev1.StepStatusRequest{Id: id}))
		if err != nil {
			return fmt.Errorf("server: step status: %w", err)
		}
		return nil
	})
	var connectErr *connect.Error
	switch {
	case err != nil && errors.As(err, &connectErr) && connectErr.Code() == connect.CodeNotFound:
		return nil, listError(connect.CodeNotFound, stepNotFound)
	case err != nil:
		return nil, translateError(err)
	}
	return resp.Msg.GetStep(), nil
}

// newStepsHandler returns the path and handler that serve Steps over steps, reading at most maxControlBody bytes of each
// request. A zero timeout is defaultControlTimeout. clock times the retries. Steps has no start: serve forwards no
// StartStep.
func newStepsHandler(
	steps StepClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewStepsHandler(
		stepsServer{steps: steps, timeout: timeout, clock: clock},
		options...,
	)
}

// readRunningCallers asks steps for the running steps in one call under ctx, with no retry, and returns the caller of
// each step that names one. A nil steps lists none. Any ListSteps failure answers unavailable with stepsUnavailable.
func readRunningCallers(ctx context.Context, steps StepClient) (map[string]bool, error) {
	callers := map[string]bool{}
	if steps == nil {
		return callers, nil
	}
	resp, err := steps.ListSteps(ctx, connect.NewRequest(&enginev1.ListStepsRequest{Running: true}))
	if err != nil {
		return nil, listError(connect.CodeUnavailable, stepsUnavailable)
	}
	for _, step := range resp.Msg.GetSteps() {
		if caller := step.GetCaller(); caller != "" {
			callers[caller] = true
		}
	}
	return callers, nil
}

// busyState returns the state a list answers for the row id, whose stored state is state. A done row that busy holds
// lists as working. Any other row keeps its stored state.
func busyState(busy map[string]bool, id, state string) string {
	if state == string(protocol.StateDone) && busy[id] {
		return string(protocol.StateWorking)
	}
	return state
}
