package server

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/rpcretry"
)

// schedulesUnavailable is the fixed message for a Schedules call when serve has no client of vadad's Schedules.
const schedulesUnavailable = "schedule service unavailable"

// schedulesServer answers vada.v1.Schedules by forwarding each call to vadad, which keeps the schedules. Each call says
// that it is the page's. vadad knows where a run executes, so it is the one to refuse a folder in which the page could
// not start a conversation by hand. A read is retried across a vadad restart. A write is retried only while it was
// never sent.
type schedulesServer struct {
	schedules vadav1connect.SchedulesClient
	timeout   time.Duration
	clock     rpcretry.Clock
}

func newSchedulesHandler(cfg Config) (string, http.Handler) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, cfg.HandlerOptions...)
	return vadav1connect.NewSchedulesHandler(schedulesServer{
		schedules: cfg.Schedules,
		timeout:   cmp.Or(cfg.ControlTimeout, defaultControlTimeout),
		clock:     rpcretry.SystemClock{},
	}, options...)
}

// forwardSchedule sends msg to vadad with call, a method of the client, retried while retryable accepts the error.
func forwardSchedule[Req, Resp any](
	ctx context.Context, s schedulesServer, retryable func(error) bool, msg *Req,
	call func(vadav1connect.SchedulesClient, context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
) (*connect.Response[Resp], error) {
	if s.schedules == nil {
		return nil, listError(connect.CodeUnavailable, schedulesUnavailable)
	}
	var answer *Resp
	err := retryUnder(ctx, s.clock, s.timeout, retryable, func(ctx context.Context) error {
		req := connect.NewRequest(msg)
		req.Header().Set(protocol.HeaderPage, "1")
		resp, err := call(s.schedules, ctx, req)
		if err != nil {
			return wrapEngine("schedules", err)
		}
		answer = resp.Msg
		return nil
	})
	if err != nil {
		return nil, translateError(err)
	}
	return connect.NewResponse(answer), nil
}

// Create forwards a new schedule.
func (s schedulesServer) Create(
	ctx context.Context, req *connect.Request[vadav1.SchedulesCreateRequest],
) (*connect.Response[vadav1.SchedulesCreateResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.Create)
}

// Update forwards an edit.
func (s schedulesServer) Update(
	ctx context.Context, req *connect.Request[vadav1.SchedulesUpdateRequest],
) (*connect.Response[vadav1.SchedulesUpdateResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.Update)
}

// List forwards a read of schedules.
func (s schedulesServer) List(
	ctx context.Context, req *connect.Request[vadav1.SchedulesListRequest],
) (*connect.Response[vadav1.SchedulesListResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.Unavailable, req.Msg, vadav1connect.SchedulesClient.List)
}

// Get forwards a read of one schedule.
func (s schedulesServer) Get(
	ctx context.Context, req *connect.Request[vadav1.SchedulesGetRequest],
) (*connect.Response[vadav1.SchedulesGetResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.Unavailable, req.Msg, vadav1connect.SchedulesClient.Get)
}

// Pause forwards a pause.
func (s schedulesServer) Pause(
	ctx context.Context, req *connect.Request[vadav1.SchedulesPauseRequest],
) (*connect.Response[vadav1.SchedulesPauseResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.Pause)
}

// Resume forwards a resume.
func (s schedulesServer) Resume(
	ctx context.Context, req *connect.Request[vadav1.SchedulesResumeRequest],
) (*connect.Response[vadav1.SchedulesResumeResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.Resume)
}

// Cancel forwards a cancel.
func (s schedulesServer) Cancel(
	ctx context.Context, req *connect.Request[vadav1.SchedulesCancelRequest],
) (*connect.Response[vadav1.SchedulesCancelResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.Cancel)
}

// RunNow forwards a run by hand.
func (s schedulesServer) RunNow(
	ctx context.Context, req *connect.Request[vadav1.SchedulesRunNowRequest],
) (*connect.Response[vadav1.SchedulesRunNowResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, vadav1connect.SchedulesClient.RunNow)
}
