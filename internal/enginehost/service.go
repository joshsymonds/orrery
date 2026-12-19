package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/engine/session"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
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

// Listen returns a listener on the engine socket at socketPath. daemon.Listen creates the socket directory and
// makes the socket file mode 0600 so only its owner can send commands.
func Listen(socketPath string) (net.Listener, error) {
	ln, err := daemon.Listen(socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen engine: %w", err)
	}
	return ln, nil
}

// ServeConfig is what ServeWith serves. Fields shared with Serve have Serve's nil rules.
// Options apply to each handler.
type ServeConfig struct {
	ProofStages    ProjectStages
	DeliveryLogger *slog.Logger
	Commands       Commands
	Steps          StepCommands
	Epics          EpicCommands
	Steering       SteeringSessions
	Pools          PoolCommands
	Evidence       EvidenceCommands
	Captures       CaptureCommands
	Attacher       AttachCommands
	Lister         CaptureListCommands
	Leaver         LeaveCommands
	Crons          CronCommands
	Changes        *ChangeFeed
	Contracts      *Contracts
	Designs        *Designs
	// Delivery holds agreements, their plans and the executions they authorize. Nil refuses both calls.
	Delivery *store.Store
	// Proofs defaults to the Delivery store. Override both read paths together, never the caller's identity.
	Proofs ProofReads
	// Assessments addresses fulfillment assessments to the Design's working Director. Only the private ordinary
	// controller sets it; nil refuses the assessment context and the assess action as unavailable.
	Assessments DirectorAssessments
	Stage       enginev1connect.StageHandler
	PaneSends   PaneSendRecorder
	Accounts    *Accounts
	// Fleet is the Fleet service's router, desk and keeper. A nil Fleet refuses ReportSeen and WatchDesk as unavailable,
	// and a nil Keeper refuses Take, Report and the Hosts RPCs as unavailable.
	Fleet *Fleet
	// FleetProofControl and FleetReceipts are separate controller session socket handlers.
	// Each must authorize its own callers. Nil refuses that service as unavailable.
	FleetProofControl enginev1connect.FleetProofControlHandler
	FleetReceipts     enginev1connect.FleetReceiptsHandler
	// Failures is the failure ledger the Failures service reads and reopens items of. A nil Failures refuses every
	// Failures RPC as unavailable.
	Failures FailureStore
	// Runs is the process run record the Runs service reads. A nil Runs refuses every Runs RPC as unavailable.
	Runs RunStore
	// Machines is the machine reads the Machines service answers with. A nil Machines refuses every Machines RPC as
	// unavailable.
	Machines MachineReader
	Signals  SignalAccess
	// CommandRuns is the command runs the Commands service answers with. A nil CommandRuns refuses every Commands RPC as
	// unavailable, and any other answers each RPC as unimplemented until its behavior lands.
	CommandRuns CommandRunner
	// ClientInbox is the client inbox's handler parts, which serve the Devices and Inbox services. A nil ClientInbox
	// refuses every Devices and Inbox RPC as unavailable.
	ClientInbox *clientinbox.Handlers
	// Host is the name of the controller's host: its create checks run on the Host that Hosts resolves it to, and with
	// no Placement each epic the Epics service creates is stamped with it.
	Host string
	// CallerHost is the orrery name of the host whose panes a call on this listener comes from. ServeWith sets it as the
	// Orrery-Host of each request, over any Orrery-Host the request sent, and sends no Orrery-Host when it is empty.
	CallerHost string
	// Hosts resolves host names to the Hosts that run epic git. Nil resolves every name to this machine.
	Hosts hostexec.Hosts
	// Placement places the work of each call on the host it names, and names the default host.
	Placement HostPlacer
	// Roots lists each remote host's roots by its orrery name, for the checkouts that work on that host fetches.
	Roots   map[string]hostrepo.RootLister
	Options []connect.HandlerOption
}

// Serve answers the engine service on ln with commands, the steps service with steps, the epics service with epics and
// steering, the pools service with pools, the evidence service with evidence, the crons service with crons, the changes
// service with changes and the contracts service with contracts until ctx ends. It then shuts down within shutdownWait
// and returns nil. A nil commands refuses every engine RPC as unavailable, a nil steps refuses every step RPC as
// unavailable, a nil epics refuses every epic RPC as unavailable, a nil steering refuses as unavailable each epic
// create that needs a steering session started, a nil pools refuses every Acquire as unavailable, a nil evidence
// refuses every evidence RPC as unavailable, a nil crons refuses every cron call as unavailable, a nil changes
// refuses every Watch as unavailable, and a nil contracts refuses every Contracts RPC it serves as unavailable. The
// crons service answers each call for the session in the Orrery-Session header, and refuses a call with no such header
// as InvalidArgument. With steps served, the engine refuses Say, Answer, Interrupt, Stop and Resume on a step id,
// Decline on a headless step id, and NotNow and BringBack on a headless step id, since a step is driven only through
// the Steps service. opts apply to each of the nine handlers. Serve serves no pane sends, so the PaneSends service
// refuses every RPC as unavailable, no accounts, so the Accounts service refuses every RPC as unavailable, no designs,
// so the Designs service refuses every RPC as unavailable, no fleet, so the Fleet and Hosts services refuse every RPC
// they serve as unavailable, no failure ledger, so the Failures service refuses every RPC as unavailable, and no
// process run store, so the Runs service refuses every RPC as unavailable, and no machine reader, so the Machines
// service refuses every RPC as unavailable.
func Serve(
	ctx context.Context,
	ln net.Listener,
	commands Commands,
	steps StepCommands,
	epics EpicCommands,
	steering SteeringSessions,
	pools PoolCommands,
	evidence EvidenceCommands,
	crons CronCommands,
	changes *ChangeFeed,
	contracts *Contracts,
	opts ...connect.HandlerOption,
) error {
	return ServeWith(ctx, ln, ServeConfig{
		Commands:  commands,
		Steps:     steps,
		Epics:     epics,
		Steering:  steering,
		Pools:     pools,
		Evidence:  evidence,
		Crons:     crons,
		Changes:   changes,
		Contracts: contracts,
		Options:   opts,
	})
}

// NewHandler returns the handler that ServeWith serves: a mux that answers each service that cfg describes, Hosts and
// the client inbox's Devices and Inbox included, with the nil rules and the options that ServeWith documents.
func NewHandler(cfg ServeConfig) http.Handler {
	mux := newServiceMux(cfg)
	hostsPath, hostsHandler := fleetv1connect.NewHostsHandler(&hostsService{fleet: cfg.Fleet}, cfg.Options...)
	mux.Handle(hostsPath, hostsHandler)
	mountClientInbox(mux, cfg.ClientInbox, cfg.Options)
	mountFleetProof(mux, cfg)
	return mux
}

// NewRelayHandler returns the handler the relay of --relay-listen serves the calls it admits with: the mux that
// NewHandler builds without Hosts, Devices, Inbox, FleetProofControl or FleetReceipts. These are served only on the
// controller's session socket; through the relay they return not found, which Connect reads as unimplemented.
func NewRelayHandler(cfg ServeConfig) http.Handler {
	return newServiceMux(cfg)
}

// newServiceMux builds the shared services. Only NewHandler adds the session socket services.
func newServiceMux(cfg ServeConfig) *http.ServeMux {
	opts := cfg.Options
	path, handler := enginev1connect.NewEngineHandler(&service{commands: cfg.Commands, steps: cfg.Steps}, opts...)
	stepsPath, stepsHandler := enginev1connect.NewStepsHandler(
		&stepService{steps: cfg.Steps},
		opts...)
	poolsPath, poolsHandler := enginev1connect.NewPoolsHandler(
		&poolService{pools: cfg.Pools, callerHost: cfg.CallerHost}, opts...)
	cronsPath, cronsHandler := enginev1connect.NewCronsHandler(cronService{crons: cfg.Crons}, opts...)
	changesPath, changesHandler := NewChangesHandler(cfg.Changes, opts...)
	designsPath, designsHandler := enginev1connect.NewDesignsHandler(
		&designService{designs: cfg.Designs, delivery: cfg.Delivery != nil}, opts...)
	stage := cfg.Stage
	if stage == nil {
		stage = enginev1connect.UnimplementedStageHandler{}
	}
	stagePath, stageHandler := enginev1connect.NewStageHandler(stage, opts...)
	paneSendsPath, paneSendsHandler := enginev1connect.NewPaneSendsHandler(
		paneSendService{sends: cfg.PaneSends, now: time.Now}, opts...)
	accountsPath, accountsHandler := enginev1connect.NewAccountsHandler(
		&accountService{accounts: cfg.Accounts}, opts...)
	fleetPath, fleetHandler := fleetv1connect.NewFleetHandler(&fleetService{fleet: cfg.Fleet}, opts...)
	failuresPath, failuresHandler := enginev1connect.NewFailuresHandler(
		&failureService{ledger: cfg.Failures, now: time.Now, signals: cfg.Signals}, opts...)
	runsPath, runsHandler := enginev1connect.NewRunsHandler(&runsService{runs: cfg.Runs}, opts...)
	machinesPath, machinesHandler := enginev1connect.NewMachinesHandler(
		&machineService{reader: cfg.Machines, signals: cfg.Signals}, opts...)
	commandsPath, commandsHandler := enginev1connect.NewCommandsHandler(
		&commandService{runs: cfg.CommandRuns}, opts...)
	draftingPath, draftingHandler := enginev1connect.NewDraftingHandler(draftingStub{}, opts...)
	straysPath, straysHandler := enginev1connect.NewStraysHandler(straysStub{}, opts...)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	mux.Handle(stepsPath, stepsHandler)
	mountDelivery(mux, cfg)
	mux.Handle(poolsPath, poolsHandler)
	proofs := newProofService(cfg)
	mux.Handle(orreryv1connect.NewProofsHandler(proofs, opts...))
	mux.Handle(enginev1connect.NewEvidenceHandler(&evidenceService{
		proofs: proofs, evidence: cfg.Evidence, captures: cfg.Captures, attacher: cfg.Attacher,
		lister: cfg.Lister, leaver: cfg.Leaver,
	}, opts...))
	mux.Handle(cronsPath, cronsHandler)
	mux.Handle(changesPath, changesHandler)
	mux.Handle(designsPath, designsHandler)
	mux.Handle(stagePath, stageHandler)
	mux.Handle(paneSendsPath, paneSendsHandler)
	mux.Handle(accountsPath, accountsHandler)
	mux.Handle(fleetPath, fleetHandler)
	mux.Handle(failuresPath, failuresHandler)
	mux.Handle(runsPath, runsHandler)
	mux.Handle(machinesPath, machinesHandler)
	mux.Handle(commandsPath, commandsHandler)
	mux.Handle(draftingPath, draftingHandler)
	mux.Handle(straysPath, straysHandler)
	return mux
}

// newDeliveryService shares the controller's stage checks and execution preparation between their RPCs and plan activation.
func newDeliveryService(cfg ServeConfig) *deliveryService {
	epics := &epicService{
		stages: cfg.ProofStages,
		epics:  cfg.Epics, steps: cfg.Steps, steering: cfg.Steering, hosts: cfg.Hosts, host: cfg.Host,
		placement: cfg.Placement, roots: cfg.Roots, delivery: cfg.Delivery,
	}
	contracts := &contractService{contracts: cfg.Contracts, delivery: cfg.Delivery != nil}
	return &deliveryService{store: cfg.Delivery, contracts: contracts, epics: epics, assessments: cfg.Assessments}
}

func mountDelivery(mux *http.ServeMux, cfg ServeConfig) {
	delivery := newDeliveryService(cfg)
	epics, contracts := delivery.epics, delivery.contracts
	mux.Handle(enginev1connect.NewEpicsHandler(epics, cfg.Options...))
	mux.Handle(enginev1connect.NewContractsHandler(contracts, cfg.Options...))
	mux.Handle(orreryv1connect.NewDeliveryHandler(delivery, cfg.Options...))
}

// ServeWith answers the services that cfg describes on ln until ctx ends, as Serve does, and also answers the PaneSends
// service with cfg.PaneSends, the Accounts service with cfg.Accounts, the Designs service with cfg.Designs, the Stage
// service with cfg.Stage, the Fleet service with cfg.Fleet, the Failures service with cfg.Failures, the Runs service
// with cfg.Runs and the Machines service with cfg.Machines. It then shuts down within shutdownWait and returns nil. A nil
// cfg.PaneSends refuses every PaneSends RPC as unavailable, a nil cfg.Accounts refuses every Accounts RPC as unavailable,
// a nil cfg.Designs refuses every Designs RPC as unavailable, a nil cfg.Failures refuses every Failures RPC as
// unavailable, a nil cfg.Runs refuses every Runs RPC as unavailable, a nil cfg.Machines refuses every Machines RPC as
// unavailable, and a nil cfg.Stage answers every Stage RPC as unimplemented. A nil cfg.Fleet refuses ReportSeen and
// WatchDesk as unavailable, and a nil cfg.Fleet.Keeper refuses Take, Report and the Hosts RPCs as unavailable. A nil
// cfg.Captures refuses CaptureEvidence as unavailable, and a nil cfg.Attacher refuses AttachEvidence as unavailable. A
// nil cfg.Lister refuses ListCaptures as unavailable, and a nil cfg.Leaver refuses LeaveEvidence as unavailable. The
// other fields keep Serve's nil rules, and cfg.Options apply to each handler. Each request is served with its Orrery-Host set as
// cfg.CallerHost sets it, so no caller names another host.
func ServeWith(ctx context.Context, ln net.Listener, cfg ServeConfig) error {
	if cfg.Delivery != nil && cfg.Contracts != nil && cfg.Epics != nil {
		worker, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); newDeliveryService(cfg).runStarts(worker, cfg.DeliveryLogger) }()
		defer func() { cancel(); <-stopped }()
	}
	srv := &http.Server{
		Handler:           sessionHandler(ctx, cfg.CallerHost, NewHandler(cfg)),
		ConnContext:       sessionPeerContext,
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

// sessionHandler returns the handler that serves each request of next with its Orrery-Host set to host. It deletes
// any Orrery-Host the request sent first, so the name next sees is the one the listener admitted, and sets none when
// host is empty.
func sessionHandler(server context.Context, host string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Take waits indefinitely for more work. End it with the listener so
		// Shutdown can drain finite requests, including outstanding Reports.
		if req.URL.Path == fleetv1connect.FleetTakeProcedure {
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

// service implements the Engine RPCs over commands. steps, when set, names the step ids the engine refuses.
type service struct {
	commands Commands
	steps    StepCommands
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
	id, err := s.commands.Start(ctx, StartRequest{
		Dir:     req.Msg.GetDir(),
		Prompt:  req.Msg.GetPrompt(),
		Harness: req.Msg.GetHarness(),
		Model:   req.Msg.GetModel(),
		ID:      req.Msg.GetId(),
		Client:  req.Msg.GetClient(),
		Host:    req.Msg.GetHost(),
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
	if err := s.commands.Say(ctx, SayRequest{
		ID:       req.Msg.GetId(),
		Text:     req.Msg.GetText(),
		PromptID: req.Msg.GetPromptId(),
		Client:   req.Msg.GetClient(),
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
	case errors.Is(err, ErrNotResumable), errors.Is(err, ErrUnknownPrompt), errors.Is(err, ErrQuestionNotOpen),
		errors.Is(err, ErrPaneInMode):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, ErrNoPane):
		code = connect.CodeNotFound
	case errors.Is(err, ErrPutOffUnavailable), errors.Is(err, ErrHostUnreachable):
		code = connect.CodeUnavailable
	}
	return errors.Join(connect.NewError(code, err))
}
