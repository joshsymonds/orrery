package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// presenceNegativeAge is the message Presence.Report answers an age below zero with.
const presenceNegativeAge = "input age is negative"

// presenceServer answers orrery.v1.Presence by dating each input at the clock's time less its age. A report that
// carries a device is also forwarded to devices, under timeout.
type presenceServer struct {
	report  InputReporter
	now     func() time.Time
	devices enginev1connect.DevicesClient
	timeout time.Duration
	logger  *slog.Logger
}

// registerPresence routes orrery.v1.Presence on mux, reporting each input to cfg.ReportInput, dating it by now, and
// forwarding each device's report to cfg.DeviceCommands. It returns the path it routes.
func registerPresence(mux *http.ServeMux, cfg Config, now func() time.Time) string {
	timeout := cfg.ControlTimeout
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	service := presenceServer{
		report: cfg.ReportInput, now: now, devices: cfg.DeviceCommands, timeout: timeout, logger: logger,
	}
	path, handler := orreryv1connect.NewPresenceHandler(service, cfg.HandlerOptions...)
	mux.Handle(path, handler)
	return path
}

// Report answers Presence.Report. A negative age is refused with invalid_argument and reports nothing. Otherwise the
// input is dated at the clock's time less the age, in unix seconds, and reported with the viewing key the request
// names, unless that time is not after the unix epoch. The subtraction runs in milliseconds and only when the age is
// below the clock's time, so no age overflows. A request that carries X-Orrery-Device also forwards the report to the
// engine's Devices.Report, and a failed forward is logged while the report still answers ok.
func (s presenceServer) Report(
	ctx context.Context,
	req *connect.Request[v1.PresenceReportRequest],
) (*connect.Response[v1.PresenceReportResponse], error) {
	age := req.Msg.GetInputAgeMs()
	if age < 0 {
		return nil, listError(connect.CodeInvalidArgument, presenceNegativeAge)
	}
	nowMs := s.now().UnixMilli()
	if s.report != nil && age < nowMs {
		s.report(time.UnixMilli(nowMs-age).Unix(), viewOf(req.Msg))
	}
	if device := req.Header().Get(clientinbox.HeaderDevice); device != "" {
		login := req.Header().Get(HeaderLogin)
		if err := s.reportDevice(ctx, login, device, req.Msg); err != nil {
			s.logger.WarnContext(ctx, "presence report not forwarded", "device", device, "err", err)
		}
	}
	return connect.NewResponse(&v1.PresenceReportResponse{}), nil
}

// reportDevice forwards the report of device for login to the engine's Devices.Report under the timeout. A nil
// devices client answers unavailable.
func (s presenceServer) reportDevice(ctx context.Context, login, device string, msg *v1.PresenceReportRequest) error {
	if s.devices == nil {
		return listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	_, err := s.devices.Report(ctx, connect.NewRequest(&enginev1.DevicesReportRequest{
		Login: login, Device: device, Request: msg,
	}))
	return wrapEngine("devices report", err)
}

// viewOf returns the viewing key msg names: the pane, session or epic its viewing oneof sets. A message that sets no
// viewing key returns the zero protocol.ViewKey.
func viewOf(msg *v1.PresenceReportRequest) protocol.ViewKey {
	switch viewing := msg.GetViewing().(type) {
	case *v1.PresenceReportRequest_ViewingPane:
		return protocol.ViewKey{Pane: viewing.ViewingPane}
	case *v1.PresenceReportRequest_ViewingSession:
		return protocol.ViewKey{Session: viewing.ViewingSession}
	case *v1.PresenceReportRequest_ViewingEpic:
		return protocol.ViewKey{Epic: viewing.ViewingEpic}
	default:
		return protocol.ViewKey{}
	}
}
