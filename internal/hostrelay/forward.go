package hostrelay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/peer"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

// ForwardConfig configures Forward: the controller's relay address, the dialer that reaches it over the tailnet, the
// logger, and the wait between two dials of a controller that cannot be reached.
type ForwardConfig struct {
	// StateDir holds the local session holders used to verify conversational Design calls.
	StateDir string
	// Address is the controller's relay address, as host:port.
	Address string
	// Dial connects to Address over the tailnet, as net.Dialer.DialContext does. Nil is the DialContext of a net.Dialer.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Secret is the fleet secret that Forward sets as HeaderSecret on each request it relays to Address.
	Secret string
	// Logger receives the forwarder's diagnostics. Nil discards them.
	Logger *slog.Logger
	// After returns the channel that receives once d has passed, as time.After does. Forward waits on it between two
	// dials of a controller that cannot be reached. Nil is time.After.
	After func(d time.Duration) <-chan time.Time
}

// flushImmediately is the ReverseProxy flush interval that flushes the response to the client after each write, so each
// message of a server stream reaches the client as it is sent.
const flushImmediately = -1

// Forward serves HTTP on ln, the listener of an agent's sessions.sock, and relays each request to the controller at
// cfg.Address, which cfg.Dial connects to. A request keeps its method, path, query, headers and body, and each response
// streams back to the client, flushed as each chunk arrives, so that the messages of a Connect server stream reach the
// client as they are sent. Each request carries cfg.Secret as protocol.HeaderSecret, which replaces any value the
// client sent.
//
// A request whose controller cannot be dialed waits for the controller to come back, as a restart of vadad takes it
// away for some seconds. The dial is made again after each wait on cfg.After, which is firstRedial at first and doubles
// up to maxRedial. No count of tries and no limit of the forwarder's ends the wait: it lasts as long as the request's
// context, so the caller's deadline or cancellation decides. A dial that failed delivered nothing, so the request is
// then sent once, whatever its method. A client that goes while its request waits ends that request, which is then not
// sent: the forwarder reads a waiting request's body ahead so that it sees its client go (see aheadBody). The outage is
// logged once when a dial first fails and once when a dial next succeeds, and not for each dial. Only the dial is made
// again: a request whose connection fails after it was made is answered 502, since the controller may have acted on it.
//
// Forward shuts down once ctx ends, when its handlers see ctx end and return, and then returns nil.
func Forward(ctx context.Context, ln net.Listener, cfg ForwardConfig) error {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	dialer := &controllerDialer{dial: cfg.Dial, after: cfg.After, logger: logger}
	if dialer.dial == nil {
		dialer.dial = (&net.Dialer{}).DialContext
	}
	if dialer.after == nil {
		dialer.after = time.After
	}
	transport := &http.Transport{DialContext: dialer.connect}
	defer transport.CloseIdleConnections()
	target := &url.URL{Scheme: "http", Host: cfg.Address}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Header.Set(protocol.HeaderSecret, cfg.Secret)
			pr.Out = relayed(pr.Out)
		},
		Transport:     transport,
		FlushInterval: flushImmediately,
		ErrorLog:      slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	srv := &http.Server{
		Handler:           fullDuplex(sessionForwarder{proxy, cfg.StateDir, peer.Authorize}, logger),
		ConnContext:       peer.ConnContext,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: headerTimeout,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		// Serve returns before ctx ends only when the listener fails.
		return fmt.Errorf("hostrelay: forward: %w", err)
	case <-ctx.Done():
	}
	shutdownErr := srv.Shutdown(context.WithoutCancel(ctx))
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("hostrelay: forward: %w", err)
	}
	if shutdownErr != nil {
		return fmt.Errorf("hostrelay: forward shut down: %w", shutdownErr)
	}
	return nil
}

// fullDuplex returns the handler that serves each request with next in full duplex mode
// (http.ResponseController.EnableFullDuplex). The proxy's transport reads a request's body on a goroutine of its own, and
// the read that ends the body can come after the controller's response headers, which the proxy writes as they arrive.
// An HTTP/1 server closes a request body that has been read when the headers of its response are written, unless the
// handler runs in full duplex, and the transport's read of the closed body then fails and closes the connection to the
// controller under the response it is streaming, such as a host's next Take. A writer that cannot run in full duplex,
// such as an HTTP/2 one, does not close the body there, so its request is served all the same.
func fullDuplex(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		err := http.NewResponseController(w).EnableFullDuplex()
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			logger.WarnContext(req.Context(), "hostrelay: forward: run the request in full duplex",
				"path", req.URL.Path, "error", err)
		}
		next.ServeHTTP(w, req)
	})
}

// sessionForwarder replaces caller claims with the node's own observation
// before the proxy forwards a call that a conversation makes as itself.
type sessionForwarder struct {
	next     http.Handler
	stateDir string
	// authorize is peer.Authorize.
	authorize func(ctx context.Context, stateDir, session string) error
}

func (f sessionForwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Header.Del(verifiedSession)
	r.Header.Del(verifiedPane)
	session, pane := r.Header.Get(protocol.HeaderSession), r.Header.Get(protocol.HeaderTmuxPane)
	switch r.URL.Path {
	case enginev1connect.DeliveryActProcedure,
		enginev1connect.DeliveryControlProcedure,
		enginev1connect.DeliveryInspectProcedure,
		enginev1connect.SessionPlacementMoveProcedure,
		enginev1connect.DesignsSubmitDesignsProcedure,
		enginev1connect.CommandsRunCommandProcedure,
		enginev1connect.DesignsReadDesignProcedure,
		enginev1connect.GoalsApplyGoalProcedure,
		enginev1connect.SessionPlacementSessionHistoryProcedure, enginev1connect.SessionPlacementInspectSessionProcedure,
		enginev1connect.StepsStartStepProcedure:
		f.vouch(r, verifiedSession, session, session)
	case vadav1connect.SchedulesCreateProcedure, vadav1connect.SchedulesListProcedure,
		vadav1connect.SchedulesGetProcedure, vadav1connect.SchedulesUpdateProcedure,
		vadav1connect.SchedulesPauseProcedure, vadav1connect.SchedulesResumeProcedure,
		vadav1connect.SchedulesCancelProcedure, vadav1connect.SchedulesRunNowProcedure:
		f.vouch(r, verifiedSession, session, session)
		if session == "" {
			f.vouch(r, verifiedPane, pane, "")
		}
	}
	f.next.ServeHTTP(w, r)
}

// vouch sets header to claim when the caller of r may act as session, or as the owner when session is empty.
func (f sessionForwarder) vouch(r *http.Request, header, claim, session string) {
	if claim != "" && f.authorize(r.Context(), f.stateDir, session) == nil {
		r.Header.Set(header, claim)
	}
}
