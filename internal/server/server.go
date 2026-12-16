// Package server serves orreryd's HTTP surface on a loopback listener: the Connect services and the web page, behind a
// login check that admits only the Tailscale logins it is given, and a guard that refuses a Connect call lacking the
// client header or, for a POST, a Connect content type.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/conversation"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/state"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// HeaderLogin names the header Tailscale serve sets to the signed-in login of a request.
const HeaderLogin = "Tailscale-User-Login"

// HeaderClient names the header a write must carry to show it came from an orrery client.
const HeaderClient = "X-Orrery-Client"

// questionHashKey is the key listPanes adds to each pane, holding protocol.QuestionHash of its question.
const questionHashKey = "question_hash"

// newestReplyKey is the key listPanes adds to each pane, holding the unix seconds of the newest reply or
// question in its transcript, or 0 when it has none.
const newestReplyKey = "newest_reply"

// lastTurnEndKey is the key listPanes adds to each pane, holding the unix seconds its @orrery_id session last went
// done according to the store, or 0 when it is unknown.
const lastTurnEndKey = "last_turn_end"

// orreryIDKey is the key listPanes adds to each pane, holding its @orrery_id option, or "" when it is unset.
const orreryIDKey = "orrery_id"

// Query keys screenFlags reads, and the largest history value it accepts, in lines.
const (
	queryANSI        = "ansi"
	queryHistory     = "history"
	screenHistoryMax = 2000
)

// queryLimit is the query key conversationLimit reads, the number of newest items a conversation answers with.
// conversationLimitDefault is the value when limit is absent, and conversationLimitMax the largest value it accepts.
const (
	queryLimit               = "limit"
	conversationLimitDefault = 30
	conversationLimitMax     = 100
)

// jsonContentType is the media type of a JSON request body, which a Connect call may send.
const jsonContentType = "application/json"

// badRequestMessage is the message of a 400 answer to a malformed body or an invalid value in one.
const badRequestMessage = "bad request body"

// badQueryMessage is the message of a 400 answer to a malformed query, such as a conversation limit out of range.
const badQueryMessage = "bad request query"

// flagPane is the cli.Send and cli.Seen flag that names the target pane.
const flagPane = "--pane"

// errMalformedPaneID reports a pane ID that is not % followed by digits.
var errMalformedPaneID = errors.New("malformed pane id")

// errPaneNotFound reports a well-formed pane ID that tmux does not list.
var errPaneNotFound = errors.New("pane not found")

// StepClient is the part of orreryd's Steps service serve uses. It has no StartStep, so serve cannot start a step.
type StepClient interface {
	StepStatus(
		context.Context,
		*connect.Request[enginev1.StepStatusRequest],
	) (*connect.Response[enginev1.StepStatusResponse], error)
	ListSteps(
		context.Context,
		*connect.Request[enginev1.ListStepsRequest],
	) (*connect.Response[enginev1.ListStepsResponse], error)
	HoldStep(
		context.Context,
		*connect.Request[enginev1.HoldStepRequest],
	) (*connect.Response[enginev1.HoldStepResponse], error)
	NudgeStep(
		context.Context,
		*connect.Request[enginev1.NudgeStepRequest],
	) (*connect.Response[enginev1.NudgeStepResponse], error)
	StopStep(
		context.Context,
		*connect.Request[enginev1.StopStepRequest],
	) (*connect.Response[enginev1.StopStepResponse], error)
}

// EpicStoreClient is the part of orreryd's Epics service serve uses: ListEpics and GetEpic, which the Epics service
// lists and gets epics from. It has no CreateEpic; the owner's epic commands go through Config.EpicCommands.
type EpicStoreClient interface {
	ListEpics(
		context.Context,
		*connect.Request[enginev1.ListEpicsRequest],
	) (*connect.Response[enginev1.ListEpicsResponse], error)
	GetEpic(
		context.Context,
		*connect.Request[enginev1.GetEpicRequest],
	) (*connect.Response[enginev1.GetEpicResponse], error)
}

// EvidenceClient is the part of orreryd's Evidence service serve uses: ListEvidence, which Epics.Get merges into each
// Requirement, and GetEvidenceArtifact, which Evidence.Artifact answers from. It has no RunEvidence, so serve cannot
// start a run.
type EvidenceClient interface {
	ListEvidence(
		context.Context,
		*connect.Request[enginev1.ListEvidenceRequest],
	) (*connect.Response[enginev1.ListEvidenceResponse], error)
	GetEvidenceArtifact(
		context.Context,
		*connect.Request[enginev1.GetEvidenceArtifactRequest],
	) (*connect.Response[enginev1.GetEvidenceArtifactResponse], error)
}

// ReadReporter receives the pane ID and the unix seconds of each read of a pane the phone makes through
// Panes.Conversation or Panes.Screen.
type ReadReporter func(pane string, at int64)

// InputReporter receives the unix seconds of each input the page reports through Presence.Report, dated by Now, and
// the key the page views with it. The view is the zero protocol.ViewKey when the page views no key.
type InputReporter func(input int64, view protocol.ViewKey)

// DeviceLookup reads the device a client inbox call names, by its id. *store.Reader satisfies it.
type DeviceLookup interface {
	Device(ctx context.Context, id string) (store.Device, error)
}

var _ DeviceLookup = (*store.Reader)(nil)

// Config holds the guard settings for New.
type Config struct {
	// TabDir stores the synced tab strips for admitted logins.
	TabDir string
	// Logins lists the Tailscale logins admitted by the guard, matched exactly.
	Logins []string
	// HostName is the controller's orrery name. Each pane call that names it is served by this controller's own panes,
	// and each pane it lists names it as its host. Empty takes os.Hostname.
	HostName string
	// Hosts holds the orrery name of each hosts.toml host, in file order. A pane call that names one of them goes to that
	// host through Fleet. While Hosts is empty, a pane call that names no host is served by this controller's own panes.
	Hosts []string
	// Fleet is orreryd's Hosts client on sessions.sock, which remote pane calls and remote starts go through, or nil,
	// which answers them unavailable.
	Fleet fleetv1connect.HostsClient
	// Tmux runs the tmux commands behind the phone services.
	Tmux *tmuxctl.Client
	// Push holds the push subscriptions Push.Register and Push.Unregister write.
	Push *push.Store
	// Sessions reads the store behind the Sessions and Events Connect APIs, the turn ends of Panes, the sessions
	// of Epics.Get, and the reports of each hosts.toml host that Panes.List, Host.Status and Picker.Propose answer from,
	// or is nil when there is no store reader: Sessions and Events answer unavailable, Panes report no turn ends,
	// Epics.Get lists no sessions, and no host has reported.
	Sessions *store.Reader
	// Changes is orreryd's change feed, which wakes each Events.Watch, Panes.WatchConversation and
	// Sessions.WatchConversation stream that follows a session it names, and every stream when it opens. It is nil,
	// which wakes none: a stream then reads only when it opens and when its own timers fire.
	Changes enginev1connect.ChangesClient
	// NewTimer arms the retry timer of the change feed, the keepalive timers of the Panes.WatchConversation and
	// Sessions.WatchConversation streams, and the background timers of the Sessions.WatchConversation streams, each a
	// timer that sends on its channel once, after a duration, and returns the timer's stop, or is nil for
	// time.NewTimer.
	NewTimer func(time.Duration) (<-chan time.Time, func() bool)
	// EventSendTimeout bounds each Events.Watch, Panes.WatchConversation and Sessions.WatchConversation send, or is zero
	// for the default. A send that does not complete in time ends its stream, and no other.
	EventSendTimeout time.Duration
	// ConversationKeepalive is the time without a message after which Panes.WatchConversation and
	// Sessions.WatchConversation send a keepalive, or zero for the default.
	ConversationKeepalive time.Duration
	// Shutdown ends every open Events.Watch, Panes.WatchConversation and Sessions.WatchConversation stream when it
	// closes, or is nil to leave streams open.
	Shutdown <-chan struct{}
	// Engine forwards the Control API to orreryd's engine socket, or is nil, which answers unavailable.
	Engine enginev1connect.EngineClient
	// Pools forwards the Pools API to orreryd's engine Pools service, or is nil, which answers unavailable.
	Pools enginev1connect.PoolsClient
	// ControlTimeout bounds each forward to Engine and Pools, or is zero for the default.
	ControlTimeout time.Duration
	// Steps is orreryd's Steps client, which Control asks before it forwards a session command, or is nil, which
	// forwards every session command as before.
	Steps StepClient
	// EpicStore is orreryd's Epics client, which List and Get answer the epics of and Contracts.Get reads each accepted
	// contract's work from, or nil for no epics.
	EpicStore EpicStoreClient
	// EpicCommands is orreryd's Epics client, which Pause, Resume, Stop and Retry forward the owner's commands
	// to, or nil, which answers unavailable.
	EpicCommands enginev1connect.EpicsClient
	// ContractCommands is orreryd's Contracts client, which Accept, SetAside and Reopen forward the owner's commands
	// to, or nil, which answers unavailable.
	ContractCommands enginev1connect.ContractsClient
	// StageCommands is orreryd's Stage client, which Designs.Continue forward to and Contracts.Keep,
	// Strike and Shown forward to, or nil, which answers unavailable.
	StageCommands enginev1connect.StageClient
	// DeliveryCommands forwards Delivery and Designs.Begin as the owner, or nil for unavailable.
	DeliveryCommands orreryv1connect.DeliveryClient
	// Proofs forwards read-only proof inspection to the controller, or nil for unavailable.
	Proofs orreryv1connect.ProofsClient
	// AccountCommands is orreryd's Accounts client, which Accounts.Add, Rename, Remove and SetDefault, Pins.Put and
	// Remove, and Routes.Replace forward the owner's commands to, or nil, which answers unavailable.
	AccountCommands enginev1connect.AccountsClient
	// Devices looks up the device each client inbox call names, or is nil, which checks no device.
	Devices DeviceLookup
	// DeviceCommands is orreryd's Devices client on its private socket, which the client inbox's device calls forward
	// to, or nil, which answers unavailable.
	DeviceCommands enginev1connect.DevicesClient
	// InboxCommands is orreryd's Inbox client on its private socket, which the client inbox's inbox calls forward to,
	// or nil, which answers unavailable.
	InboxCommands enginev1connect.InboxClient
	// Ledger is the reader of the LLM ledger the Usage API answers from, or nil, which answers every Usage read
	// unavailable.
	Ledger *ledger.Reader
	// Evidence is orreryd's Evidence client, which Epics.Get and Contracts.Get read each Requirement's runs from and
	// Evidence.Artifact reads artifacts from, or nil for no runs and no artifacts.
	Evidence EvidenceClient
	// Home is the home directory a Control start must name a directory under, after symlinks resolve. An empty,
	// relative or root Home, or one that does not exist, refuses every start.
	Home string
	// Picker resolves the open configuration each Picker.Ask uses, or is nil, which answers not found.
	Picker func() (open.Config, error)
	// Now returns the current time, which dates the expiry of each picker token and the retention window of
	// ListHeadless, or is nil for time.Now.
	Now func() time.Time
	// ReportInput receives the unix seconds of each input Presence.Report dates by Now, or is nil to report
	// nothing.
	ReportInput InputReporter
	// Web holds the built page, with index.html at its root and its assets beside it, or is nil for no page.
	// After the login check, GET and HEAD answer a file of Web at its path, and "/" answers index.html.
	Web fs.FS
	// HandlerOptions apply to every Connect handler New mounts, or are nil for none.
	HandlerOptions []connect.HandlerOption
	// Logger receives the cause of each internal error a handler answers with, which the caller sees only as the
	// internal server error message. Nil discards them.
	Logger *slog.Logger
}

// New returns a handler that admits only the configured logins, and never emits CORS headers. A request to
// a Connect path must carry the HeaderClient header, and a POST there one of the Connect content types. When cfg.Devices
// is set, a Connect call must also name a device of its login, with the exceptions deviceAdmitted documents. Requests
// that pass the guard reach the Connect services or, when cfg.Web is set, the page, and every other path answers 404.
func New(cfg Config) (http.Handler, error) {
	allowed, hostName, err := checkConfig(cfg)
	if err != nil {
		return nil, err
	}
	cfg = withDefaults(cfg)
	sendTimeout, conversationKeepalive := cfg.EventSendTimeout, cfg.ConversationKeepalive

	mux := http.NewServeMux()
	now := cfg.Now
	tokens := &pickerTokens{entries: make(map[string]pickerEntry)}
	changes := newChangeHub(cfg.Changes, cfg.NewTimer)
	sessionsPath, sessions := newSessionsHandler(
		cfg.Sessions, cfg.Home, now, cfg.Steps, cfg.EpicStore, changes, cfg.NewTimer, conversationKeepalive,
		sendTimeout, cfg.Shutdown, cfg.HandlerOptions...,
	)
	mux.Handle(sessionsPath, sessions)
	mux.Handle(imagePath, conversationImages{cfg, hostName})
	eventsPath, events := newEventsHandler(cfg.Sessions, changes, sendTimeout, cfg.Shutdown, cfg.HandlerOptions...)
	mux.Handle(eventsPath, events)
	controlPath, control := newControlHandler(
		cfg.Engine, cfg.ControlTimeout, cfg.Home, cfg.Steps, cfg.HostName, cfg.Fleet, cfg.Hosts,
		cfg.HandlerOptions...,
	)
	mux.Handle(controlPath, control)
	epicsPath, evidencePath, contractsPath, designsPath, deliveryPath := registerEpicServices(mux, cfg, now)
	proofsPath := mountProofs(mux, cfg)
	accountsPath, pinsPath, routesPath, usagePath := registerAccountServices(mux, cfg, hostName)
	stepsPath, stepsService := newStepsHandler(
		cfg.Steps, cfg.ControlTimeout, rpcretry.SystemClock{}, cfg.HandlerOptions...,
	)
	mux.Handle(stepsPath, stepsService)
	poolsPath, pools := newPoolsHandler(cfg.Pools, cfg.ControlTimeout, cfg.HandlerOptions...)
	mux.Handle(poolsPath, pools)
	panesPath, panesService := newPanesRouter(
		cfg.Sessions, now, hostName, cfg.Hosts, cfg.Fleet, sendTimeout, cfg.Shutdown, cfg.HandlerOptions...,
	)
	mux.Handle(panesPath, panesService)
	hostPath, hostService := newHostHandler(cfg.Web, hostName, cfg.Sessions, now, cfg.Hosts, cfg.HandlerOptions...)
	mux.Handle(hostPath, hostService)
	presencePath := registerPresence(mux, cfg, now)
	devicesPath, inboxPath := registerClientInbox(mux, cfg)
	pushPath, pushService := newPushHandler(cfg.Push, cfg.HandlerOptions...)
	mux.Handle(pushPath, pushService)
	pickerPath, pickerService := newPickerHandler(
		cfg.Picker, tokens, cfg.Tmux, cfg.Fleet, cfg.Sessions, now, hostName, cfg.Hosts, cfg.HandlerOptions...,
	)
	mux.Handle(pickerPath, pickerService)
	blueprintsPath := registerBlueprintsStubs(mux, cfg.HandlerOptions...)
	projectsPath, fieldPath := registerMagnumStubs(mux, cfg.HandlerOptions...)
	if cfg.Web != nil {
		mux.Handle("/", newPageHandler(cfg.Web))
	}
	tabsPath := mountTabs(mux, cfg)
	connectPaths := []string{
		imagePath, sessionsPath, eventsPath, controlPath, epicsPath, evidencePath, stepsPath, poolsPath, panesPath,
		hostPath, pushPath, pickerPath, presencePath, contractsPath, usagePath, designsPath, accountsPath, pinsPath,
		routesPath, blueprintsPath, projectsPath, fieldPath, devicesPath, inboxPath, deliveryPath, proofsPath, tabsPath,
	}
	guard := deviceGuard{devices: cfg.Devices, logger: deviceLogger(cfg.Logger)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := allowed[r.Header.Get(HeaderLogin)]; !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !guardAdmits(r, connectPaths) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if onConnectPath(r, connectPaths) {
			if refusal := guard.refusal(r); refusal != nil {
				if writeErr := connect.NewErrorWriter().Write(w, r, refusal); writeErr != nil {
					guard.logger.ErrorContext(r.Context(), "write a device refusal", "path", r.URL.Path,
						"err", writeErr)
				}
				return
			}
		}
		mux.ServeHTTP(w, r)
	}), nil
}

// registerEpicServices mounts Epics, Evidence, Contracts, Designs and Delivery on
// mux, all over the steps, epic store, epic commands, evidence client, contract commands and store reader of cfg, and
// returns their paths. The Epics service also lists the sessions of cfg's store reader, and dates each listed epic's
// archive rule from now. The Contracts service reads each accepted contract's work from cfg's epic store and evidence
// client. The Contracts service and the Designs service forward their stage calls to cfg's stage commands.
func registerEpicServices(
	mux *http.ServeMux,
	cfg Config,
	now func() time.Time,
) (string, string, string, string, string) {
	epicsPath, epicsService := newEpicsHandler(
		cfg.Steps, cfg.EpicStore, cfg.EpicCommands, cfg.Evidence, cfg.Sessions, cfg.ControlTimeout, now,
		rpcretry.SystemClock{}, cfg.HandlerOptions...,
	)
	mux.Handle(epicsPath, epicsService)
	evidencePath, evidenceService := newEvidenceHandler(cfg.Evidence, cfg.ControlTimeout, cfg.HandlerOptions...)
	mux.Handle(evidencePath, evidenceService)
	contractsPath, contractsService := newContractsHandler(
		cfg.Sessions, cfg.EpicStore, cfg.Evidence, cfg.ContractCommands, cfg.StageCommands, cfg.ControlTimeout,
		rpcretry.SystemClock{}, cfg.HandlerOptions...,
	)
	mux.Handle(contractsPath, contractsService)
	delivery := deliveryServer{client: cfg.DeliveryCommands, timeout: cfg.ControlTimeout}
	deliveryPath, deliveryHandler := orreryv1connect.NewDeliveryHandler(delivery, cfg.HandlerOptions...)
	mux.Handle(deliveryPath, deliveryHandler)
	designsPath, designsService := newDesignsHandler(
		cfg.Sessions, cfg.StageCommands, delivery, cfg.ControlTimeout, rpcretry.SystemClock{}, cfg.HandlerOptions...,
	)
	mux.Handle(designsPath, designsService)
	return epicsPath, evidencePath, contractsPath, designsPath, deliveryPath
}

// registerAccountServices mounts the Accounts service, the Pins service and the Routes service on mux, reading the
// store reader of cfg and forwarding their commands to cfg.AccountCommands, and the Usage service, reading cfg.Ledger
// and the store reader of cfg, and returns their paths. Accounts reads cfg.Ledger for each billed account's
// fingerprint. Pins counts the conversations of the controller named hostName. Accounts, Pins and Routes time their
// retries on the system clock.
func registerAccountServices(mux *http.ServeMux, cfg Config, hostName string) (string, string, string, string) {
	accountsPath, accountsService := newAccountsHandler(
		cfg.Sessions, hostName, cfg.Ledger, cfg.AccountCommands, cfg.ControlTimeout, rpcretry.SystemClock{},
		cfg.HandlerOptions...,
	)
	mux.Handle(accountsPath, accountsService)
	pinsPath, pinsService := newPinsHandler(
		cfg.Sessions, hostName, cfg.AccountCommands, cfg.ControlTimeout, rpcretry.SystemClock{}, cfg.Ledger,
		cfg.HandlerOptions...,
	)
	mux.Handle(pinsPath, pinsService)
	routesPath, routesService := newRoutesHandler(
		cfg.Sessions, cfg.AccountCommands, cfg.ControlTimeout, rpcretry.SystemClock{}, cfg.HandlerOptions...,
	)
	mux.Handle(routesPath, routesService)
	usagePath, usageService := newUsageHandler(cfg.Ledger, cfg.Sessions, cfg.HandlerOptions...)
	mux.Handle(usagePath, usageService)
	return accountsPath, pinsPath, routesPath, usagePath
}

// newPageHandler returns the handler that answers GET and HEAD of a file of web, with "/" answering index.html.
// A path web lacks, a directory, and any other method answer 404. Every answer carries the page's CSP and nosniff
// headers.
func newPageHandler(web fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: https: http:; "+
			"frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		info, err := fs.Stat(web, name)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		body, err := fs.ReadFile(web, name)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		// Only isolated diagrams and equations can be framed by the reader. The
		// generated SVG needs inline styles, but no network data or app access.
		if name == "math.html" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; "+
				"style-src 'self' 'unsafe-inline'; font-src data:; frame-ancestors 'self'; sandbox allow-scripts")
		}
		if name == "diagram.html" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; "+
				"style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox allow-scripts")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	})
}

// withDefaults returns cfg with the defaults Config documents filled in: the event send timeout, the conversation
// keepalive and the clock, and the internal error log after its handler options (withInternalLog).
func withDefaults(cfg Config) Config {
	if cfg.EventSendTimeout == 0 {
		cfg.EventSendTimeout = defaultEventSendTimeout
	}
	if cfg.ConversationKeepalive == 0 {
		cfg.ConversationKeepalive = defaultConversationKeepalive
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.HandlerOptions = withInternalLog(cfg)
	return cfg
}

// checkConfig refuses a Config New cannot serve. It returns its allowed logins as a set, and its controller's host
// name: cfg.HostName, or os.Hostname when cfg names none.
func checkConfig(cfg Config) (map[string]struct{}, string, error) {
	if len(cfg.Logins) == 0 {
		return nil, "", errors.New("server: no allowed logins configured")
	}
	if cfg.Tmux == nil {
		return nil, "", errors.New("server: no tmux client configured")
	}
	if cfg.Push == nil {
		return nil, "", errors.New("server: no push store configured")
	}
	allowed := make(map[string]struct{}, len(cfg.Logins))
	for _, login := range cfg.Logins {
		if login == "" {
			return nil, "", errors.New("server: empty allowed login")
		}
		allowed[login] = struct{}{}
	}
	if cfg.ConversationKeepalive < 0 {
		return nil, "", fmt.Errorf("server: negative conversation keepalive interval %v", cfg.ConversationKeepalive)
	}
	if cfg.ControlTimeout < 0 {
		return nil, "", fmt.Errorf("server: negative control timeout %v", cfg.ControlTimeout)
	}
	hostName := cfg.HostName
	if hostName == "" {
		name, err := os.Hostname()
		if err != nil {
			return nil, "", fmt.Errorf("server: host name: %w", err)
		}
		hostName = name
	}
	return allowed, hostName, nil
}

// listPanes returns the panes cli.List writes for tmux, each carrying the question_hash of its question, the
// newest_reply of its transcript, as paneNewestReply gives it, and the last_turn_end of its @orrery_id session, as
// paneTurnEnd gives it. Working and waiting panes whose transcripts show an interruption after their turn started are
// ended first, by endInterruptedTurns, so the listing shows them as done. newest keeps each transcript's newest time across
// requests, and reader is the store the turn ends are read from once per listing. With no running server the listing
// is empty. Any failure is a routeError with status 500. Each pane names host as its host.
func listPanes(
	ctx context.Context,
	tmux *tmuxctl.Client,
	host string,
	newest *conversation.Newest,
	reader *store.Reader,
) ([]listedPane, error) {
	panes, err := listedPanes(ctx, tmux, host)
	if err != nil {
		return nil, internalError(err)
	}
	ended, err := endInterruptedTurns(ctx, tmux, newest, panes)
	if err != nil {
		return nil, internalError(err)
	}
	if ended {
		panes, err = listedPanes(ctx, tmux, host)
		if err != nil {
			return nil, internalError(err)
		}
	}
	ends := turnEnds(ctx, reader)
	for _, pane := range panes {
		if err = addPaneFields(newest, ends, pane); err != nil {
			return nil, internalError(err)
		}
	}
	return panes, nil
}

// turnEnds returns the turn ends reader reads from the store, keyed by session id. A nil reader, or a store read
// that fails for any reason, gives nil, so every pane's last_turn_end is 0 and the listing still answers.
func turnEnds(ctx context.Context, reader *store.Reader) map[string]int64 {
	if reader == nil {
		return nil
	}
	ends, err := reader.LastTurnEnds(ctx)
	if err != nil {
		return nil
	}
	return ends
}

// listedPane is one pane of a listing: its JSON object, with the keys cli.List writes, and the values the listing read
// for it.
type listedPane struct {
	fields map[string]json.RawMessage
	listed tmuxctl.Listed
}

// listedPanes returns the panes of one cli.Panes listing for tmux, each naming host as its host, with the JSON object
// cli.List writes for it.
func listedPanes(ctx context.Context, tmux *tmuxctl.Client, host string) ([]listedPane, error) {
	listed, err := cli.Panes(ctx, tmux)
	if err != nil {
		return nil, fmt.Errorf("server: list panes: %w", err)
	}
	panes := make([]listedPane, 0, len(listed))
	for _, entry := range listed {
		entry.Host = host
		var fields map[string]json.RawMessage
		if fields, err = paneObject(entry.Pane); err != nil {
			return nil, err
		}
		panes = append(panes, listedPane{fields: fields, listed: entry})
	}
	return panes, nil
}

// paneObject returns the JSON object of pane, decoded one level deep, which cli.List writes for it.
func paneObject(pane protocol.Pane) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(pane)
	if err != nil {
		return nil, fmt.Errorf("server: encode pane: %w", err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("server: decode pane: %w", err)
	}
	return fields, nil
}

// paneObjects returns the JSON object of each pane of panes, in order.
func paneObjects(panes []listedPane) []map[string]json.RawMessage {
	objects := make([]map[string]json.RawMessage, 0, len(panes))
	for _, pane := range panes {
		objects = append(objects, pane.fields)
	}
	return objects
}

// endInterruptedTurns passes each working or waiting pane of panes whose transcript shows an interruption after the
// pane's turn started to state.EndInterruptedTurn, with that interruption's time and now. The turn started at the later of the
// listed changed time and turn start, so an interruption that is not later than that is left alone. A transcript file
// that does not exist is skipped, and any other error is returned. It reports whether any pane's turn ended.
func endInterruptedTurns(
	ctx context.Context,
	tmux *tmuxctl.Client,
	newest *conversation.Newest,
	panes []listedPane,
) (bool, error) {
	now := time.Now()
	ended := false
	for _, pane := range panes {
		id := pane.listed.ID
		live := pane.listed.State == protocol.StateWorking || pane.listed.State == protocol.StateWaiting
		if !live || pane.listed.Transcript == "" {
			continue
		}
		interrupted, err := newest.Interrupted(pane.listed.Transcript)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("server: interruption of pane %s: %w", id, err)
		}
		started := max(pane.listed.Changed, pane.listed.TurnStart)
		if interrupted <= started {
			continue
		}
		done, err := state.EndInterruptedTurn(ctx, tmux, id, interrupted, now)
		if err != nil {
			return false, fmt.Errorf("server: end interrupted turn of pane %s: %w", id, err)
		}
		if done {
			ended = true
		}
	}
	return ended, nil
}

// addPaneFields sets the questionHashKey, newestReplyKey, lastTurnEndKey and orreryIDKey fields of the JSON object of
// pane, from the values its listing read. ends holds the turn ends turnEnds reads for the listing.
func addPaneFields(newest *conversation.Newest, ends map[string]int64, pane listedPane) error {
	hash, err := json.Marshal(protocol.QuestionHash(pane.listed.Question))
	if err != nil {
		return fmt.Errorf("server: encode question hash: %w", err)
	}
	at, err := paneNewestReply(newest, pane.listed)
	if err != nil {
		return err
	}
	newestJSON, err := json.Marshal(at)
	if err != nil {
		return fmt.Errorf("server: encode newest reply: %w", err)
	}
	turnEndJSON, err := json.Marshal(paneTurnEnd(ends, pane.listed.OrreryID))
	if err != nil {
		return fmt.Errorf("server: encode last turn end: %w", err)
	}
	orreryIDJSON, err := json.Marshal(pane.listed.OrreryID)
	if err != nil {
		return fmt.Errorf("server: encode orrery id: %w", err)
	}
	pane.fields[questionHashKey] = hash
	pane.fields[newestReplyKey] = newestJSON
	pane.fields[lastTurnEndKey] = turnEndJSON
	pane.fields[orreryIDKey] = orreryIDJSON
	return nil
}

// paneTurnEnd returns the turn end of the session that orreryID names: its entry in ends, or 0 when orreryID is empty,
// which is a pane with no @orrery_id option, or ends has no entry for it.
func paneTurnEnd(ends map[string]int64, orreryID string) int64 {
	if orreryID == "" {
		return 0
	}
	return ends[orreryID]
}

// paneNewestReply returns the unix seconds of the newest reply or question in the transcript of the pane listed, as
// its listing gives the pane's state and @orrery_transcript option. It returns 0 when the pane has no state, no
// transcript, or a transcript file that does not exist. Any other read error is returned.
func paneNewestReply(newest *conversation.Newest, listed tmuxctl.Listed) (int64, error) {
	if listed.State == "" || listed.Transcript == "" {
		return 0, nil
	}
	at, err := newest.Time(listed.Transcript)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("server: newest reply of pane %s: %w", listed.ID, err)
	}
	return at, nil
}

// screenFlags returns the capture-pane arguments for a screen query, and false when ansi or history is not a
// valid value. An absent ansi or ansi=0 is plain text and ansi=1 keeps escape sequences. An absent history adds
// no scrollback, and history=N with N from 0 to screenHistoryMax adds N lines of it.
func screenFlags(query url.Values) ([]string, bool) {
	flags := []string{"capture-pane", "-p", "-J"}
	if values, present := query[queryANSI]; present {
		switch singleValue(values) {
		case "0":
		case "1":
			flags = append(flags, "-e")
		default:
			return nil, false
		}
	}
	if values, present := query[queryHistory]; present {
		lines, ok := boundedDecimal(values, 0, screenHistoryMax)
		if !ok {
			return nil, false
		}
		flags = append(flags, "-S", "-"+strconv.Itoa(lines))
	}
	return flags, true
}

// conversationAnswer returns the conversation of the pane with the ID id: its opening prompt, its newest limit items,
// its active goal and its waiting messages. The goal comes from goals and the waiting messages from queues. Each
// remembers how far each transcript has been read across requests. When the pane is done, the waiting messages are
// idle and the answer lists only the canceled ones. The transcript is the path in the pane's @orrery_transcript
// option, never a request value. It fails with a routeError: 404 unless the pane has a live Claude session and that
// file exists, 400 or 404 for a malformed or absent pane, and 500 otherwise.
func conversationAnswer(
	ctx context.Context,
	tmux *tmuxctl.Client,
	goals *conversation.Goals,
	queues *conversation.Queues,
	id string,
	limit int,
) (conversation.Conversation, error) {
	pane, err := checkPane(ctx, tmux, id)
	if err != nil {
		return conversation.Conversation{}, paneRouteError(err)
	}
	if pane.State == "" {
		return conversation.Conversation{}, routeError{status: http.StatusNotFound, message: "no live session"}
	}
	path, ok, err := tmux.PaneOption(ctx, pane.ID, protocol.OptionTranscript)
	if err != nil {
		return conversation.Conversation{}, internalError(err)
	}
	if !ok || path == "" {
		return conversation.Conversation{}, routeError{status: http.StatusNotFound, message: "no transcript"}
	}
	conv, err := conversation.Read(path, limit)
	if err == nil {
		conv.Goal, err = goals.Goal(path)
	}
	if err == nil {
		conv.Waiting, err = queues.Waiting(path, protocol.Idle(pane.State, pane.Held))
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return conversation.Conversation{}, routeError{status: http.StatusNotFound, message: "transcript not found"}
	case err != nil:
		return conversation.Conversation{}, internalError(err)
	}
	return conv, nil
}

// conversationLimit returns the limit query value, or conversationLimitDefault when limit is absent. It returns
// false unless limit holds exactly one decimal integer from 1 to conversationLimitMax.
func conversationLimit(query url.Values) (int, bool) {
	values, present := query[queryLimit]
	if !present {
		return conversationLimitDefault, true
	}
	return boundedDecimal(values, 1, conversationLimitMax)
}

// singleValue returns the one value in values, or "" when there are none or several.
func singleValue(values []string) string {
	if len(values) != 1 {
		return ""
	}
	return values[0]
}

// boundedDecimal returns the integer in values, and false unless values holds exactly one string of decimal
// digits from low to high inclusive.
func boundedDecimal(values []string, low, high int) (int, bool) {
	value := singleValue(values)
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < low || n > high {
		return 0, false
	}
	return n, true
}

// paneLocks holds one mutex per pane ID, so that text sends to one pane run one after the other.
type paneLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// lock returns the mutex for pane id, creating it on first use.
func (p *paneLocks) lock(id string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	mu, ok := p.locks[id]
	if !ok {
		mu = &sync.Mutex{}
		p.locks[id] = mu
	}
	return mu
}

// sendText sends text to pane id as `orrery send --text` does: typed into a Claude pane showing its input box, else
// pasted, then Enter. The send holds the pane's lock, so two texts to one pane never interleave. A pane whose Claude no
// longer runs is 409 and is sent nothing, and a tmux failure is internalError. The caller has checked that the pane
// exists.
func sendText(ctx context.Context, tmux *tmuxctl.Client, locks *paneLocks, id, text string) error {
	mu := locks.lock(id)
	mu.Lock()
	err := cli.Send(ctx, tmux, []string{flagPane, id, "--text", text}, io.Discard)
	mu.Unlock()
	switch {
	case errors.Is(err, cli.ErrClaudeGone):
		return claudeGoneError()
	case err != nil:
		return internalError(err)
	}
	return nil
}

// claudeGoneError is the 409 of a send refused because Claude Code no longer runs in the pane.
func claudeGoneError() routeError {
	return routeError{status: http.StatusConflict, message: cli.ErrClaudeGone.Error()}
}

// sendKeys sends keys to pane id. A non-nil expectQuestion makes the send conditional
// on the pane's question: when that question does not match, nothing is sent and the answer is 409. A pane whose Claude
// no longer runs is 409 too, and is sent nothing. An empty key list is 400. A tmux failure is internalError. The caller
// has checked that the pane exists.
func sendKeys(ctx context.Context, tmux *tmuxctl.Client, id string, keys []string, expectQuestion *string) error {
	if len(keys) == 0 {
		return routeError{status: http.StatusBadRequest, message: badRequestMessage}
	}
	args := []string{flagPane, id}
	if expectQuestion != nil {
		args = append(args, "--expect-question", *expectQuestion)
	}
	// The -- ends flag parsing, so a key spelled like a flag is typed into the pane as a key.
	args = append(args, "--keys", "--")
	args = append(args, keys...)
	switch err := cli.Send(ctx, tmux, args, io.Discard); {
	case errors.Is(err, cli.ErrQuestionRefused):
		return routeError{status: http.StatusConflict, message: "question refused"}
	case errors.Is(err, cli.ErrClaudeGone):
		return claudeGoneError()
	case err != nil:
		return internalError(err)
	}
	return nil
}

// markPaneSeen sets pane id's seen time: now when readUpTo is nil, else the time it
// points to, which must be 0 or more. After the mark is written, report receives the pane and the stored time; a nil
// report, or a pane that still holds no seen time, reports nothing. The pane's lock covers the write and the report,
// so two seen posts to one pane never store an earlier time last, and their reports arrive in the order the times
// were stored. A negative time is 400, and a failed write or report is internalError, with the mark kept. The caller
// has checked that the pane exists.
func markPaneSeen(
	ctx context.Context,
	tmux *tmuxctl.Client,
	locks *paneLocks,
	report cli.SeenReporter,
	id string,
	readUpTo *int64,
) error {
	if readUpTo != nil && *readUpTo < 0 {
		return routeError{status: http.StatusBadRequest, message: badRequestMessage}
	}
	mu := locks.lock(id)
	mu.Lock()
	seen, err := markSeen(ctx, tmux, id, readUpTo)
	if err == nil && report != nil && seen > 0 {
		err = report(id, seen)
	}
	mu.Unlock()
	if err != nil {
		return internalError(err)
	}
	return nil
}

// markSeen sets pane id's seen time and returns the time the pane holds afterwards. Without a readUpTo it is now, as
// `orrery seen` sets it. With one, it is the later of the stored time and that one, so the stored time never moves
// back. An unset stored time counts as 0. The caller holds the pane's lock.
func markSeen(ctx context.Context, tmux *tmuxctl.Client, id string, readUpTo *int64) (int64, error) {
	if readUpTo == nil {
		// cli.Seen hands back the time it wrote; the lock keeps the pane at that time until the caller reports it.
		var written int64
		capture := func(_ string, seen int64) error {
			written = seen
			return nil
		}
		if err := cli.Seen(ctx, tmux, capture, []string{flagPane, id}, io.Discard); err != nil {
			return 0, fmt.Errorf("server: seen: %w", err)
		}
		return written, nil
	}
	value, set, err := tmux.PaneOption(ctx, id, protocol.OptionSeen)
	if err != nil {
		return 0, fmt.Errorf("server: read seen time: %w", err)
	}
	var stored int64
	if set {
		if stored, err = strconv.ParseInt(value, 10, 64); err != nil {
			return 0, fmt.Errorf("server: seen time %q: %w", value, err)
		}
	}
	if *readUpTo <= stored {
		return stored, nil
	}
	if err = tmux.SetPaneOption(ctx, id, protocol.OptionSeen, strconv.FormatInt(*readUpTo, 10)); err != nil {
		return 0, fmt.Errorf("server: set seen time: %w", err)
	}
	return *readUpTo, nil
}

// paneRouteError returns the routeError of a failed checkPane: 400 for a malformed pane ID, 404 for an absent
// pane, else 500.
func paneRouteError(err error) routeError {
	switch {
	case errors.Is(err, errMalformedPaneID):
		return routeError{status: http.StatusBadRequest, message: "malformed pane id"}
	case errors.Is(err, errPaneNotFound):
		return routeError{status: http.StatusNotFound, message: "pane not found"}
	default:
		return internalError(err)
	}
}

// registerSubscription stores sub for Push.Register. It returns a routeError of 400 for
// an invalid subscription, 422 for an endpoint the store refuses, and internal for any other store error.
func registerSubscription(store *push.Store, sub push.Subscription) error {
	err := store.Add(sub)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, push.ErrInvalidSubscription):
		return routeError{status: http.StatusBadRequest, message: badRequestMessage}
	case errors.Is(err, push.ErrEndpointNotAllowed):
		return routeError{status: http.StatusUnprocessableEntity, message: "endpoint not allowed"}
	default:
		return internalError(err)
	}
}

// unregisterSubscription removes the subscription stored for endpoint for Push.Unregister. It returns a routeError of
// 404 when none is stored and internal for any other store error.
func unregisterSubscription(store *push.Store, endpoint string) error {
	err := store.Remove(endpoint)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, push.ErrNotRegistered):
		return routeError{status: http.StatusNotFound, message: "endpoint not registered"}
	default:
		return internalError(err)
	}
}

// checkPane returns the pane tmux lists with id. It returns errMalformedPaneID unless id is % followed by
// digits, and errPaneNotFound unless tmux lists a pane with id. Any other failure is the wrapped tmux error.
func checkPane(ctx context.Context, tmux *tmuxctl.Client, id string) (protocol.Pane, error) {
	if !validPaneID(id) {
		return protocol.Pane{}, errMalformedPaneID
	}
	panes, err := tmux.ListPanes(ctx)
	if err != nil {
		return protocol.Pane{}, fmt.Errorf("server: list panes: %w", err)
	}
	for _, pane := range panes {
		if pane.ID == id {
			return pane, nil
		}
	}
	return protocol.Pane{}, errPaneNotFound
}

// validPaneID reports whether id is % followed by one or more decimal digits.
func validPaneID(id string) bool {
	digits, found := strings.CutPrefix(id, "%")
	if !found || digits == "" {
		return false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// routeError is a failure of a shared core: the HTTP status and plain-text message the core reports, and the
// message its Connect error carries too.
type routeError struct {
	status  int
	message string
	// cause is the error behind an internal failure, which its message does not show. serve logs it (see
	// internalLogger), and the caller sees only the message.
	cause error
}

// Error returns the message of the failure.
func (e routeError) Error() string {
	return e.message
}

// Unwrap returns the error behind the failure, nil for one with none.
func (e routeError) Unwrap() error {
	return e.cause
}

// internalError returns the routeError of a failure no caller can act on, cause: 500 with the internal server error
// message, which is all the caller sees. cause is kept for serve's log.
func internalError(cause error) routeError {
	return routeError{status: http.StatusInternalServerError, message: "internal server error", cause: cause}
}

// connectError returns the Connect error of err, carrying err's message. The code follows the routeError's status
// by the Phone API table of docs/contract.md: 400 and 422 are invalid_argument, 404 is not_found, 409 is aborted,
// 410 is failed_precondition, 500 is internal, and 502 is unavailable. The status alone decides the code, so every
// 409 is aborted. An error that is not a routeError is internal, with err as its cause. The Connect error carries the
// routeError itself, so its message is the routeError's and its cause stays behind it for serve's log.
func connectError(err error) *connect.Error {
	var route routeError
	if !errors.As(err, &route) {
		route = internalError(err)
	}
	var code connect.Code
	switch route.status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		code = connect.CodeInvalidArgument
	case http.StatusNotFound:
		code = connect.CodeNotFound
	case http.StatusConflict:
		code = connect.CodeAborted
	case http.StatusGone:
		code = connect.CodeFailedPrecondition
	case http.StatusBadGateway:
		code = connect.CodeUnavailable
	default:
		code = connect.CodeInternal
	}
	return connect.NewError(code, route)
}

// guardAdmits reports whether the guard passes r past the login check. A request to a path under one of
// connectPaths needs the client header, and a POST there one of the Connect content types. Every other request
// passes, and the mux answers it 404.
func guardAdmits(r *http.Request, connectPaths []string) bool {
	for _, connectPath := range connectPaths {
		if strings.HasPrefix(r.URL.Path, connectPath) {
			return r.Header.Get(HeaderClient) != "" && (r.Method != http.MethodPost || isConnectContentType(r))
		}
	}
	return true
}

// cliClient is the HeaderClient value the orrery CLI sends with its calls to serve (internal/cli/events.go). A call
// the CLI makes names no device, so the device check admits it on the Sessions, Events, Control and Usage services.
const cliClient = "orrery events"

// Messages of the device refusals. A client reads them to learn what to do: update the app, or register the device.
const (
	noDeviceMessage    = "the app names no device and must be updated to a version that registers one"
	unregisteredDevice = "the device is not registered and must register with Devices.Register"
	otherLoginDevice   = "the device belongs to another login"
	deviceLookupFailed = "the device lookup failed; try again"
)

// deviceGuard refuses a Connect call that names no device of its login, or a device the store does not hold for it. It
// checks nothing when devices is nil.
type deviceGuard struct {
	devices DeviceLookup
	logger  *slog.Logger
}

// refusal returns the Connect error that refuses r, or nil when the guard admits it. A call to Devices.Register is
// always admitted, and so is a CLI call on the Sessions, Events and Control services. Any other Connect call must name
// in HeaderDevice a device that the store holds for the request's login. A lookup that fails is logged, and refused
// unavailable with a message that does not carry its cause.
func (g deviceGuard) refusal(r *http.Request) *connect.Error {
	if g.devices == nil || deviceAdmitted(r) {
		return nil
	}
	id := r.Header.Get(clientinbox.HeaderDevice)
	if id == "" {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(noDeviceMessage))
	}
	row, err := g.devices.Device(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrDeviceNotFound):
		return connect.NewError(connect.CodeUnauthenticated, errors.New(unregisteredDevice))
	case err != nil:
		g.logger.ErrorContext(r.Context(), "device lookup failed", "path", r.URL.Path, "device", id, "err", err)
		return connect.NewError(connect.CodeUnavailable, errors.New(deviceLookupFailed))
	case row.User != r.Header.Get(HeaderLogin):
		return connect.NewError(connect.CodePermissionDenied, errors.New(otherLoginDevice))
	}
	return nil
}

// deviceLogger returns logger, or a logger that discards when logger is nil.
func deviceLogger(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return logger
}

// deviceAdmitted reports whether r is a call the device check admits without a device: Devices.Register, and a CLI call
// on the Sessions, Events or Control service.
func deviceAdmitted(r *http.Request) bool {
	if r.URL.Path == orreryv1connect.DevicesRegisterProcedure {
		return true
	}
	if r.Header.Get(HeaderClient) != cliClient {
		return false
	}
	// The prefixes are the services a CLI call with cliClient may reach without a device.
	for _, prefix := range []string{
		"/orrery.v1.Sessions/", "/orrery.v1.Events/", "/orrery.v1.Control/", "/orrery.v1.Usage/",
	} {
		if strings.HasPrefix(r.URL.Path, prefix) {
			return true
		}
	}
	return false
}

// onConnectPath reports whether the path of r is under one of connectPaths.
func onConnectPath(r *http.Request, connectPaths []string) bool {
	for _, connectPath := range connectPaths {
		if strings.HasPrefix(r.URL.Path, connectPath) {
			return true
		}
	}
	return false
}

// isConnectContentType reports whether r carries one of the four content types a Connect POST may send.
func isConnectContentType(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return false
	}
	switch mediaType {
	case "application/proto", jsonContentType, "application/connect+proto", "application/connect+json":
		return true
	default:
		return false
	}
}

// Listen binds a tcp listener on addr only when addr's host is a loopback IP literal. Any other
// host, including the empty host, a wildcard address, a hostname, or a non-loopback address, is
// refused before anything is bound.
func Listen(ctx context.Context, addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("server: listen address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("server: listen address %q is not a loopback IP literal", addr)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("server: listen %q: %w", addr, err)
	}
	return ln, nil
}
