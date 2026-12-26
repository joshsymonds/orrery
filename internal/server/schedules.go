package server

import (
	"cmp"
	"context"
	"net/http"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
)

// schedulesUnavailable is the fixed message for a Schedules call when serve has no client of orreryd's Schedules.
const schedulesUnavailable = "schedule service unavailable"

// schedulesServer answers orrery.v1.Schedules by forwarding each call to orreryd, which keeps the schedules. A directory
// that the page names is first checked as Control.Start checks one, so a schedule runs nowhere the page could not start a
// conversation by hand. A read is retried across an orreryd restart. A write is retried only while it was never sent.
type schedulesServer struct {
	schedules orreryv1connect.SchedulesClient
	control   controlServer
	sessions  *store.Reader
	clock     rpcretry.Clock
}

func newSchedulesHandler(cfg Config) (string, http.Handler) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, cfg.HandlerOptions...)
	return orreryv1connect.NewSchedulesHandler(schedulesServer{
		schedules: cfg.Schedules,
		control: newControlServer(
			cfg.Engine, cfg.ControlTimeout, cfg.Home, cfg.Steps, cfg.HostName, cfg.Fleet, cfg.Hosts,
		),
		sessions: cfg.Sessions,
		clock:    rpcretry.SystemClock{},
	}, options...)
}

// forwardSchedule sends msg to orreryd with call, a method of the client, retried while retryable accepts the error.
func forwardSchedule[Req, Resp any](
	ctx context.Context, s schedulesServer, retryable func(error) bool, msg *Req,
	call func(orreryv1connect.SchedulesClient, context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
) (*connect.Response[Resp], error) {
	if s.schedules == nil {
		return nil, listError(connect.CodeUnavailable, schedulesUnavailable)
	}
	var answer *Resp
	err := retryUnder(ctx, s.clock, s.control.timeout, retryable, func(ctx context.Context) error {
		resp, err := call(s.schedules, ctx, connect.NewRequest(msg))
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

// checkDir refuses a directory that the page may not start in on host. An empty one is not checked.
func (s schedulesServer) checkDir(ctx context.Context, host, dir string) error {
	if dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.control.timeout)
	defer cancel()
	_, err := s.control.startDir(ctx, host, dir)
	return err
}

// Create checks the project the page names, unless a conversation already runs in it, and any directory it overrides.
func (s schedulesServer) Create(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesCreateRequest],
) (*connect.Response[orreryv1.SchedulesCreateResponse], error) {
	host, project := req.Msg.GetProject().GetHost(), req.Msg.GetProject().GetDir()
	if creator := req.Msg.GetCreator(); creator == "" {
		if err := s.checkDir(ctx, host, project); err != nil {
			return nil, err
		}
	} else if req.Msg.GetOverrides().GetDir() != "" && s.sessions != nil {
		history, err := s.sessions.EngineHistory(ctx, creator, 0, 1)
		if err != nil {
			return nil, listError(connect.CodeInvalidArgument, "creator: no such conversation")
		}
		host = history.Host
	}
	overrides := req.Msg.GetOverrides()
	if dirErr := s.checkDir(ctx, cmp.Or(overrides.GetHost(), host), overrides.GetDir()); dirErr != nil {
		return nil, dirErr
	}
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.Create)
}

// Update checks the directory that the schedule will override, when the request changes it or its host.
func (s schedulesServer) Update(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesUpdateRequest],
) (*connect.Response[orreryv1.SchedulesUpdateResponse], error) {
	if change := req.Msg.GetOverrides(); change != nil && (change.Host != nil || change.Dir != nil) {
		current, err := s.Get(ctx, connect.NewRequest(&orreryv1.SchedulesGetRequest{Id: req.Msg.GetId(), RunsLimit: 1}))
		if err != nil {
			return nil, err
		}
		kept := current.Msg.GetSchedule()
		dir, host := kept.GetOverrides().GetDir(), kept.GetOverrides().GetHost()
		if change.Dir != nil {
			dir = change.GetDir()
		}
		if change.Host != nil {
			host = change.GetHost()
		}
		if dirErr := s.checkDir(ctx, cmp.Or(host, kept.GetInherited().GetHost()), dir); dirErr != nil {
			return nil, dirErr
		}
	}
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.Update)
}

// List forwards a read of schedules.
func (s schedulesServer) List(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesListRequest],
) (*connect.Response[orreryv1.SchedulesListResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.Unavailable, req.Msg, orreryv1connect.SchedulesClient.List)
}

// Get forwards a read of one schedule.
func (s schedulesServer) Get(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesGetRequest],
) (*connect.Response[orreryv1.SchedulesGetResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.Unavailable, req.Msg, orreryv1connect.SchedulesClient.Get)
}

// Pause forwards a pause.
func (s schedulesServer) Pause(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesPauseRequest],
) (*connect.Response[orreryv1.SchedulesPauseResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.Pause)
}

// Resume forwards a resume.
func (s schedulesServer) Resume(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesResumeRequest],
) (*connect.Response[orreryv1.SchedulesResumeResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.Resume)
}

// Cancel forwards a cancel.
func (s schedulesServer) Cancel(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesCancelRequest],
) (*connect.Response[orreryv1.SchedulesCancelResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.Cancel)
}

// RunNow forwards a run by hand.
func (s schedulesServer) RunNow(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesRunNowRequest],
) (*connect.Response[orreryv1.SchedulesRunNowResponse], error) {
	return forwardSchedule(ctx, s, rpcretry.NeverConnected, req.Msg, orreryv1connect.SchedulesClient.RunNow)
}
