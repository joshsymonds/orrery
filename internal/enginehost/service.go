package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/clientinbox"
	"github.com/joshsymonds/vada/internal/daemon"
	"github.com/joshsymonds/vada/internal/delivery/peer"
	"github.com/joshsymonds/vada/internal/engine/session"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/hostrelay"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
)

// shutdownWait bounds how long Serve waits for in-flight requests once its context ends.
const shutdownWait = 5 * time.Second

// readHeaderTimeout bounds how long a client may take to send its request headers.
const readHeaderTimeout = 5 * time.Second

// unavailableMessage is the message every RPC is refused with when there is no session store.
const unavailableMessage = "session store unavailable"

// Commands is the set of session operations the engine service answers with. Manager satisfies it.
type Commands interface {
	Start(ctx context.Context, req StartRequest) (string, error)
	Say(ctx context.Context, req SayRequest) error
	Answer(ctx context.Context, id, requestID, answer string) error
	OwnerInterrupt(ctx context.Context, id string) ([]string, error)
	Decline(ctx context.Context, id, requestID string) ([]string, error)
	DeclinePane(ctx context.Context, host, pane, questionHash string) error
	Stop(ctx context.Context, id string) error
	Seen(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) error
	Withdraw(ctx context.Context, id, promptID string) ([]string, error)
	NotNow(ctx context.Context, req PutOffRequest) error
	BringBack(ctx context.Context, req PutOffRequest) error
	Rename(ctx context.Context, id, title string) error
}

// RowArchiver stores the owner's archive marks on list rows. store.Store satisfies it.
type RowArchiver interface {
	ArchiveRow(ctx context.Context, kind, id string, at time.Time) error
	UnarchiveRow(ctx context.Context, kind, id string, at time.Time) error
}

// Listen returns a listener on the engine socket at socketPath. daemon.Listen creates the socket directory and
// makes the socket file mode 0600 so only its owner can send commands.
func Listen(socketPath string) (net.Listener, error) {
	ln, err := daemon.Listen(socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen engine: %w", err)
	}
	return ln, nil
}

// ServeConfig is what ServeWith serves. Fields shared with Serve have Serve's nil rules. Options apply to each handler.
type ServeConfig struct {
	Delivery enginev1connect.DeliveryHandler
	Designs  enginev1connect.DesignsHandler
	Runs     enginev1connect.CommandsHandler
	Goals    *Goals
	// OwnerPeer checks provenance for Design decisions without restricting ordinary prompts.
	OwnerPeer  func(context.Context) bool
	Threads    enginev1connect.ServiceThreadsHandler
	ServiceSay func(context.Context, store.ClientMessage, string) error
	Commands   Commands
	Steps      StepCommands
	Crons      CronCommands
	// Schedules serves the projects' schedules. Nil leaves the service out.
	Schedules *Schedules
	Changes   *ChangeFeed
	PaneSends PaneSendRecorder
	Accounts  *Accounts
	// Rows stores the archive marks of the Engine's ArchiveRow and UnarchiveRow. A nil Rows refuses both as unavailable.
	Rows RowArchiver
	// Fleet is the Fleet service's router, desk and keeper. A nil Fleet refuses ReportSeen and WatchDesk as unavailable,
	// and a nil Keeper refuses Take, Report and the Hosts RPCs as unavailable.
	Fleet *Fleet
	// ClientInbox is the client inbox's handler parts, which serve the Devices and Inbox services. A nil ClientInbox
	// refuses every Devices and Inbox RPC as unavailable.
	ClientInbox *clientinbox.Handlers
	// CallerHost is the Vada name of the host whose panes a call on this listener comes from. ServeWith sets it as the
	// Vada-Host of each request, over any Vada-Host the request sent, and sends no Vada-Host when it is empty.
	CallerHost string
	Options    []connect.HandlerOption
}

// Serve answers the engine service on ln with commands, the steps service with steps, the crons service with crons and the
// changes service with changes until ctx ends. It then shuts down within shutdownWait and returns nil. A nil commands
// refuses every engine RPC as unavailable, a nil steps refuses every step RPC as unavailable, a nil crons refuses every
// cron call as unavailable, and a nil changes refuses every Watch as unavailable. The crons service answers each call for
// the session in the Vada-Session header, and refuses a call with no such header as InvalidArgument. With steps served,
// the engine refuses Say, Answer, Interrupt, Stop and Resume on a step id, Decline on a headless step id, and NotNow and
// BringBack on a headless step id, since a step is driven only through the Steps service. opts apply to each handler.
// Serve serves no pane sends, no accounts and no fleet, so the PaneSends, Accounts, Fleet and Hosts services refuse every
// RPC they serve as unavailable. It serves no archive marks, so the engine refuses ArchiveRow and UnarchiveRow as
// unavailable.
func Serve(
	ctx context.Context,
	ln net.Listener,
	commands Commands,
	steps StepCommands,
	crons CronCommands,
	changes *ChangeFeed,
	opts ...connect.HandlerOption,
) error {
	return ServeWith(ctx, ln, ServeConfig{
		Commands: commands,
		Steps:    steps,
		Crons:    crons,
		Changes:  changes,
		Options:  opts,
	})
}

// NewHandler returns the handler that ServeWith serves: a mux that answers each service that cfg describes, Hosts and
// the client inbox's Devices and Inbox included, with the nil rules and the options that ServeWith documents.
func NewHandler(cfg ServeConfig) http.Handler {
	mux, opts := newServiceMux(cfg)
	if cfg.Delivery != nil {
		mux.Handle(enginev1connect.NewDeliveryHandler(cfg.Delivery, opts...))
	}
	hosts := &hostsService{fleet: cfg.Fleet}
	if manager, ok := cfg.Commands.(*Manager); ok {
		hosts.manager = manager
	}
	hostsPath, hostsHandler := fleetv1connect.NewHostsHandler(hosts, cfg.Options...)
	mux.Handle(hostsPath, hostsHandler)
	if cfg.Threads != nil {
		mux.Handle(enginev1connect.NewServiceThreadsHandler(cfg.Threads, cfg.Options...))
	}
	mountClientInbox(mux, cfg.ClientInbox, cfg.Options)
	return mux
}

// NewRelayHandler returns the handler the relay of --relay-listen serves the calls it admits with: the mux that
// NewHandler builds without owner Delivery operations, Hosts, Devices and Inbox.
// Remote Delivery roles must prove their session on the node for each call.
func NewRelayHandler(cfg ServeConfig) http.Handler {
	mux, opts := newServiceMux(cfg)
	if cfg.Delivery != nil {
		_, roles := enginev1connect.NewDeliveryHandler(cfg.Delivery, opts...)
		mux.Handle(enginev1connect.DeliveryActProcedure, roles)
		mux.Handle(enginev1connect.DeliveryInspectProcedure, roles)
		// Control also serves the private owner socket. Only expose the
		// conversational entry point here. Delivery checks the owner message
		// and permitted action against the session on its current host.
		mux.HandleFunc(enginev1connect.DeliveryControlProcedure, func(w http.ResponseWriter, r *http.Request) {
			if hostrelay.VerifiedSessionHost(r.Context(), r.Header, r.Header.Get(protocol.HeaderSession)) == "" {
				http.NotFound(w, r)
				return
			}
			roles.ServeHTTP(w, r)
		})
	}
	return mux
}

// newServiceMux builds the shared services. Only NewHandler adds the session socket services.
func newServiceMux(cfg ServeConfig) (*http.ServeMux, []connect.HandlerOption) {
	opts := cfg.Options
	mux := http.NewServeMux()
	getenv := os.Getenv
	if m, ok := cfg.Commands.(*Manager); ok && m != nil {
		getenv = m.getenv
		opts = append(
			opts[:len(opts):len(opts)],
			connect.WithInterceptors(connect.UnaryInterceptorFunc(m.guardGeneration)),
		)
		mux.Handle(
			enginev1connect.NewSessionPlacementHandler(
				placementService{m: m, owner: cfg.OwnerPeer, goals: cfg.Goals},
				opts...),
		)
	}
	if cfg.Goals != nil {
		mux.Handle(enginev1connect.NewGoalsHandler(cfg.Goals, opts...))
	}
	if cfg.Runs != nil {
		mux.Handle(enginev1connect.NewCommandsHandler(cfg.Runs, opts...))
	}
	if cfg.Designs != nil {
		mux.Handle(enginev1connect.NewDesignsHandler(cfg.Designs, opts...))
	}
	mux.Handle(enginev1connect.NewEngineHandler(
		&service{
			threads:   cfg.Threads,
			goals:     cfg.Goals,
			commands:  cfg.Commands,
			rows:      cfg.Rows,
			steps:     cfg.Steps,
			ownerPeer: cfg.OwnerPeer,
		},
		opts...,
	))
	mux.Handle(
		enginev1connect.NewStepsHandler(&stepService{steps: cfg.Steps, goals: cfg.Goals, getenv: getenv}, opts...),
	)
	mux.Handle(enginev1connect.NewCronsHandler(cronService{crons: cfg.Crons}, opts...))
	if cfg.Schedules != nil {
		mux.Handle(vadav1connect.NewSchedulesHandler(cfg.Schedules, opts...))
	}
	mux.Handle(NewChangesHandler(cfg.Changes, opts...))
	mux.Handle(enginev1connect.NewPaneSendsHandler(paneSendService{sends: cfg.PaneSends, now: time.Now}, opts...))
	mux.Handle(enginev1connect.NewAccountsHandler(&accountService{accounts: cfg.Accounts}, opts...))
	mux.Handle(fleetv1connect.NewFleetHandler(&fleetService{fleet: cfg.Fleet}, opts...))
	return mux, opts
}

// ServeWith answers the services that cfg describes on ln until ctx ends, as Serve does, and also answers the PaneSends
// service with cfg.PaneSends, the Accounts service with cfg.Accounts, and the Fleet and Hosts services with cfg.Fleet. It
// then shuts down within shutdownWait and returns nil. A nil cfg.PaneSends refuses every PaneSends RPC as unavailable, and
// a nil cfg.Accounts refuses every Accounts RPC as unavailable. A nil cfg.Fleet refuses ReportSeen and WatchDesk as
// unavailable, and a nil cfg.Fleet.Keeper refuses Take, Report and the Hosts RPCs as unavailable. The other fields keep
// Serve's nil rules, and cfg.Options apply to each handler. Each request is served with its Vada-Host set as
// cfg.CallerHost sets it, so no caller names another host.
func ServeWith(ctx context.Context, ln net.Listener, cfg ServeConfig) error {
	srv := &http.Server{
		Handler:           sessionHandler(ctx, cfg.CallerHost, NewHandler(cfg)),
		ConnContext:       peer.ConnContext,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return fmt.Errorf("serve engine: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownWait)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Shutdown ran out of time with requests still in flight. Close drops them.
		if closeErr := srv.Close(); closeErr != nil {
			return fmt.Errorf("close engine server: %w", closeErr)
		}
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve engine: %w", err)
	}
	return nil
}

// mountClientInbox mounts the Devices and Inbox services on mux, served from parts, or refused as unavailable when parts
// is nil.
func mountClientInbox(mux *http.ServeMux, parts *clientinbox.Handlers, opts []connect.HandlerOption) {
	var devices enginev1connect.DevicesHandler = unavailableClientInbox{}
	var inbox enginev1connect.InboxHandler = unavailableClientInbox{}
	if parts != nil {
		sessions := parts.Sessions()
		devices, inbox = sessions, sessions
	}
	devicesPath, devicesHandler := enginev1connect.NewDevicesHandler(devices, opts...)
	inboxPath, inboxHandler := enginev1connect.NewInboxHandler(inbox, opts...)
	mux.Handle(devicesPath, devicesHandler)
	mux.Handle(inboxPath, inboxHandler)
}

// unavailableClientInbox refuses every Devices and Inbox RPC as unavailable, which is what a ServeConfig with no
// ClientInbox answers.
type unavailableClientInbox struct{}

// Register refuses the call as unavailable.
func (unavailableClientInbox) Register(
	context.Context,
	*connect.Request[v1.DevicesRegisterRequest],
) (*connect.Response[v1.DevicesRegisterResponse], error) {
	return nil, clientInboxUnavailable()
}

// Report refuses the call as unavailable.
func (unavailableClientInbox) Report(
	context.Context,
	*connect.Request[v1.DevicesReportRequest],
) (*connect.Response[v1.DevicesReportResponse], error) {
	return nil, clientInboxUnavailable()
}

// Take refuses the call as unavailable.
func (unavailableClientInbox) Take(
	context.Context,
	*connect.Request[v1.InboxTakeRequest],
	*connect.ServerStream[v1.InboxTakeResponse],
) error {
	return clientInboxUnavailable()
}

// Ack refuses the call as unavailable.
func (unavailableClientInbox) Ack(
	context.Context,
	*connect.Request[v1.InboxAckRequest],
) (*connect.Response[v1.InboxAckResponse], error) {
	return nil, clientInboxUnavailable()
}

// Send refuses the call as unavailable.
func (unavailableClientInbox) Send(
	context.Context,
	*connect.Request[v1.InboxSendRequest],
) (*connect.Response[v1.InboxSendResponse], error) {
	return nil, clientInboxUnavailable()
}

// List refuses the call as unavailable.
func (unavailableClientInbox) List(
	context.Context,
	*connect.Request[v1.InboxListRequest],
) (*connect.Response[v1.InboxListResponse], error) {
	return nil, clientInboxUnavailable()
}

// clientInboxUnavailable returns the refusal of a Devices or Inbox call that has no client inbox to serve it.
func clientInboxUnavailable() error {
	return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New(unavailableMessage)))
}

// sessionHandler returns the handler that serves each request of next with its Vada-Host set to host. It deletes
// any Vada-Host the request sent first, so the name next sees is the one the listener admitted, and sets none when
// host is empty.
func sessionHandler(server context.Context, host string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Take waits indefinitely for more work. End it with the listener so
		// Shutdown can drain finite requests, including outstanding Reports.
		if req.URL.Path == fleetv1connect.FleetTakeProcedure ||
			req.URL.Path == enginev1connect.DeliveryInspectProcedure {
			ctx, cancel := takeContext(req.Context(), server)
			defer cancel()
			req = req.WithContext(ctx)
		}
		req.Header.Del(protocol.HeaderHost)
		if host != "" {
			req.Header.Set(protocol.HeaderHost, host)
		}
		next.ServeHTTP(w, req)
	})
}

// takeContext preserves the request's peer identity and ends on either disconnect or server shutdown.
func takeContext(request, server context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(request)
	stop := context.AfterFunc(server, cancel)
	return ctx, func() { stop(); cancel() }
}

// service implements the Engine RPCs over commands, and its archive RPCs over rows. steps, when set, names the step ids
// the engine refuses.
type service struct {
	threads   enginev1connect.ServiceThreadsHandler
	goals     *Goals
	ownerPeer func(context.Context) bool
	commands  Commands
	rows      RowArchiver
	steps     StepCommands
}

// ready returns the refusal every RPC gets when there is no session store.
func (s *service) ready() error {
	if s.commands == nil {
		return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New(unavailableMessage)))
	}
	return nil
}

// refuseStep returns the refusal for a session command on id when id names a step. A step runs its own loop, and a raw
// session command on it would drive the step around that loop. It returns nil when id is not a step or there is no step
// store, and an internal error when the step lookup itself fails.
func (s *service) refuseStep(ctx context.Context, id string) error {
	if s.steps == nil {
		return nil
	}
	_, err := s.steps.Status(ctx, id)
	switch {
	case err == nil:
		return errors.Join(connect.NewError(
			connect.CodeFailedPrecondition,
			fmt.Errorf("%s is a step: drive it through the Steps service", id),
		))
	case errors.Is(err, store.ErrNoStep):
		return nil
	default:
		return errors.Join(connect.NewError(connect.CodeInternal, err))
	}
}

func (s *service) Start(
	ctx context.Context,
	req *connect.Request[v1.StartRequest],
) (*connect.Response[v1.StartResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if req.Msg.Goal != nil && (s.ownerPeer == nil || !s.ownerPeer(ctx)) {
		return nil, errors.Join(
			connect.NewError(connect.CodePermissionDenied, errors.New("start a Goal from an owner client")),
		)
	}
	id, err := s.commands.Start(ctx, StartRequest{
		Goal:          req.Msg.Goal,
		OwnerVerified: s.ownerPeer != nil && s.ownerPeer(ctx),
		Dir:           cmp.Or(req.Msg.GuardedDir, req.Msg.PageDir, req.Msg.Dir),
		PageFolder:    req.Msg.GuardedDir != "" || req.Msg.PageDir != "",
		project:       projectGuard{expected: req.Msg.ExpectedRepositoryId, threads: s.threads},
		ExactModel:    req.Msg.ExactModel,
		Prompt:        req.Msg.GetPrompt(),
		Harness:       req.Msg.GetHarness(),
		Model:         req.Msg.GetModel(),
		ID:            req.Msg.GetId(),
		Client:        req.Msg.GetClient(),
		Host:          req.Msg.GetHost(), PageDefault: req.Msg.GetPageDefault(),
	})
	if err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.StartResponse{Id: id}), nil
}

func (s *service) Say(
	ctx context.Context,
	req *connect.Request[v1.SayRequest],
) (*connect.Response[v1.SayResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	if s.goals != nil && isGoalCommand(req.Msg.Text) {
		return s.goalCommand(ctx, req.Msg)
	}
	if err := s.commands.Say(ctx, SayRequest{
		OwnerVerified: s.ownerPeer != nil && s.ownerPeer(ctx),
		ID:            req.Msg.GetId(),
		Text:          req.Msg.GetText(),
		PromptID:      req.Msg.GetPromptId(),
		Client:        req.Msg.GetClient(),
	}); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.SayResponse{}), nil
}

func (s *service) Answer(
	ctx context.Context,
	req *connect.Request[v1.AnswerRequest],
) (*connect.Response[v1.AnswerResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	err := s.commands.Answer(ctx, req.Msg.GetId(), req.Msg.GetRequestId(), req.Msg.GetAnswer())
	if err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.AnswerResponse{}), nil
}

func (s *service) Interrupt(
	ctx context.Context,
	req *connect.Request[v1.InterruptRequest],
) (*connect.Response[v1.InterruptResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	texts, err := s.commands.OwnerInterrupt(ctx, req.Msg.GetId())
	if err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.InterruptResponse{Texts: texts}), nil
}

// Decline routes by kind. A pane is declined by its question_hash on its host with no step check, since a step is never a pane, and
// answers no texts. A headless call, or one with an empty kind, is refused on a step id and otherwise declined by its
// request_id. Any other kind is an InvalidArgument.
func (s *service) Decline(
	ctx context.Context,
	req *connect.Request[v1.DeclineRequest],
) (*connect.Response[v1.DeclineResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	switch kind := req.Msg.GetKind(); kind {
	case store.PutOffPane:
		if err := s.commands.DeclinePane(
			ctx,
			req.Msg.GetHost(),
			req.Msg.GetId(),
			req.Msg.GetQuestionHash(),
		); err != nil {
			return nil, commandError(err)
		}
		return connect.NewResponse(&v1.DeclineResponse{}), nil
	case "", store.PutOffHeadless:
		if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
			return nil, err
		}
		texts, err := s.commands.Decline(ctx, req.Msg.GetId(), req.Msg.GetRequestId())
		if err != nil {
			return nil, commandError(err)
		}
		return connect.NewResponse(&v1.DeclineResponse{Texts: texts}), nil
	default:
		return nil, errors.Join(connect.NewError(
			connect.CodeInvalidArgument,
			fmt.Errorf("decline kind %q is neither %s nor %s", kind, store.PutOffHeadless, store.PutOffPane),
		))
	}
}

// Rename sets a headless session's title to the owner's words. A step is refused as Stop refuses it, and the title is
// cleaned and stored by Commands.Rename.
func (s *service) Rename(
	ctx context.Context,
	req *connect.Request[v1.RenameRequest],
) (*connect.Response[v1.RenameResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	if err := s.commands.Rename(ctx, req.Msg.GetId(), req.Msg.GetTitle()); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.RenameResponse{}), nil
}

// ArchiveRow stores the archive mark of the list row of kind and id at the time of this call, and answers an empty
// reply. A kind other than session or headless, and an empty id, are refused as the store refuses them.
func (s *service) ArchiveRow(
	ctx context.Context,
	req *connect.Request[v1.ArchiveRowRequest],
) (*connect.Response[v1.ArchiveRowResponse], error) {
	if s.rows == nil {
		return nil, refuse(connect.CodeUnavailable, unavailableMessage)
	}
	kind := req.Msg.GetKind()
	if err := s.rows.ArchiveRow(ctx, kind, req.Msg.GetId(), time.Now()); err != nil {
		return nil, rowError(kind, err)
	}
	return connect.NewResponse(&v1.ArchiveRowResponse{}), nil
}

// UnarchiveRow stores the unarchive time of the list row of kind and id at the time of this call, which clears its
// archive mark, and answers an empty reply. The refusals are those of ArchiveRow.
func (s *service) UnarchiveRow(
	ctx context.Context,
	req *connect.Request[v1.UnarchiveRowRequest],
) (*connect.Response[v1.UnarchiveRowResponse], error) {
	if s.rows == nil {
		return nil, refuse(connect.CodeUnavailable, unavailableMessage)
	}
	kind := req.Msg.GetKind()
	if err := s.rows.UnarchiveRow(ctx, kind, req.Msg.GetId(), time.Now()); err != nil {
		return nil, rowError(kind, err)
	}
	return connect.NewResponse(&v1.UnarchiveRowResponse{}), nil
}

func (s *service) Stop(
	ctx context.Context,
	req *connect.Request[v1.StopRequest],
) (*connect.Response[v1.StopResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	if err := s.commands.Stop(ctx, req.Msg.GetId()); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.StopResponse{}), nil
}

func (s *service) Seen(
	ctx context.Context,
	req *connect.Request[v1.SeenRequest],
) (*connect.Response[v1.SeenResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.commands.Seen(ctx, req.Msg.GetId()); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.SeenResponse{}), nil
}

func (s *service) Resume(
	ctx context.Context,
	req *connect.Request[v1.ResumeRequest],
) (*connect.Response[v1.ResumeResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	if err := s.commands.Resume(ctx, req.Msg.GetId()); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.ResumeResponse{}), nil
}

func (s *service) Withdraw(
	ctx context.Context,
	req *connect.Request[v1.WithdrawRequest],
) (*connect.Response[v1.WithdrawResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.refuseStep(ctx, req.Msg.GetId()); err != nil {
		return nil, err
	}
	texts, err := s.commands.Withdraw(ctx, req.Msg.GetId(), req.Msg.GetPromptId())
	if err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.WithdrawResponse{Texts: texts}), nil
}

func (s *service) NotNow(
	ctx context.Context,
	req *connect.Request[v1.NotNowRequest],
) (*connect.Response[v1.NotNowResponse], error) {
	put := PutOffRequest{
		Kind:         req.Msg.GetKind(),
		Host:         req.Msg.GetHost(),
		ID:           req.Msg.GetId(),
		RequestID:    req.Msg.GetRequestId(),
		QuestionHash: req.Msg.GetQuestionHash(),
		Changed:      req.Msg.GetChanged(),
	}
	if err := s.checkPutOff(ctx, put); err != nil {
		return nil, err
	}
	if err := s.commands.NotNow(ctx, put); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.NotNowResponse{}), nil
}

func (s *service) BringBack(
	ctx context.Context,
	req *connect.Request[v1.BringBackRequest],
) (*connect.Response[v1.BringBackResponse], error) {
	put := PutOffRequest{
		Kind:         req.Msg.GetKind(),
		Host:         req.Msg.GetHost(),
		ID:           req.Msg.GetId(),
		RequestID:    req.Msg.GetRequestId(),
		QuestionHash: req.Msg.GetQuestionHash(),
		Changed:      req.Msg.GetChanged(),
	}
	if err := s.checkPutOff(ctx, put); err != nil {
		return nil, err
	}
	if err := s.commands.BringBack(ctx, put); err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.BringBackResponse{}), nil
}

// checkPutOff returns the refusal a NotNow or BringBack gets before the commands see it: the refusal ready gives, and for
// a headless call, the refusal refuseStep gives for its id. A pane call gets no step check.
func (s *service) checkPutOff(ctx context.Context, req PutOffRequest) error {
	if err := s.ready(); err != nil {
		return err
	}
	if req.Kind == store.PutOffHeadless {
		return s.refuseStep(ctx, req.ID)
	}
	return nil
}

// rowError maps an error from archiving or unarchiving a list row of kind to its Connect error: a kind the store does
// not hold is InvalidArgument on kind, an empty id is InvalidArgument on id, and any other error is internal.
func rowError(kind string, err error) error {
	switch {
	case errors.Is(err, store.ErrBadRowKind):
		return refuse(connect.CodeInvalidArgument, fmt.Sprintf("kind: %q is not session or headless", kind))
	case errors.Is(err, store.ErrEmptyRowID):
		return refuse(connect.CodeInvalidArgument, "id: empty")
	default:
		return errors.Join(connect.NewError(connect.CodeInternal, err))
	}
}

// commandError maps a Commands error to its Connect code. The error's text is the message.
func commandError(err error) error {
	code := connect.CodeInternal
	switch {
	case errors.Is(err, ErrNoSession), errors.Is(err, session.ErrNoPendingRequest):
		code = connect.CodeNotFound
	case errors.Is(err, ErrBadDir), errors.Is(err, ErrEmptyPrompt), errors.Is(err, ErrBadModel),
		errors.Is(err, roles.ErrBadHarness), errors.Is(err, ErrBadID), errors.Is(err, ErrBadAnswer),
		errors.Is(err, session.ErrUnverifiedAnswer), errors.Is(err, ErrBadPutOff), errors.Is(err, ErrUnknownHost),
		errors.Is(err, store.ErrBadTitle):
		code = connect.CodeInvalidArgument
	case errors.Is(err, errStartPlacement),
		errors.Is(err, ErrNotResumable),
		errors.Is(err, ErrUnknownPrompt),
		errors.Is(err, ErrQuestionNotOpen),
		errors.Is(err, ErrPaneInMode),
		errors.Is(err, ErrDeliveryRefused):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, ErrNoPane):
		code = connect.CodeNotFound
	case errors.Is(err, ErrPutOffUnavailable), errors.Is(err, ErrHostUnreachable):
		code = connect.CodeUnavailable
	}
	return errors.Join(connect.NewError(code, err))
}

// refuse returns the Connect error with code and message that an RPC is refused with.
func refuse(code connect.Code, message string) error {
	return errors.Join(connect.NewError(code, errors.New(message)))
}
