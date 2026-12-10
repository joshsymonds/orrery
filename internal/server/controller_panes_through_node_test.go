package server_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// pickerHosts is the Hosts client of a controller whose picker runs its actions on the controller's own node. The
// controller is a host, so each open_pane Work the picker sends is carried out by a node.Agent over the controller's
// tmux, as a node carries out the Work it takes. The open configuration is the one picker returns, read as each Work is
// carried out. Only Call is served, since the picker's Run calls its host.
type pickerHosts struct {
	fleetv1connect.HostsClient
	tmux   *tmuxctl.Client
	picker func() (open.Config, error)
}

// pickerFleet returns the Hosts client that the picker of a controller over tmux runs its actions through, as
// pickerHosts describes.
func pickerFleet(tmux *tmuxctl.Client, picker func() (open.Config, error)) fleetv1connect.HostsClient {
	return pickerHosts{tmux: tmux, picker: picker}
}

// Call carries out the Work of req on the controller's node and answers with its Result, as the Hosts service answers a
// Call of a host that takes the Work.
func (h pickerHosts) Call(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	if h.picker == nil {
		return nil, errors.New("no picker configured for the controller's node")
	}
	cfg, err := h.picker()
	if err != nil {
		return nil, err
	}
	agent, err := node.NewAgent(node.AgentConfig{
		Holders: holderhost.NewLocal(holderhost.LocalConfig{}),
		Panes:   pickerPanes{tmux: h.tmux, cfg: cfg},
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&fleetv1.HostsCallResponse{Result: agent.Answer(ctx, req.Msg.GetWork())}), nil
}

// pickerPanes is the node.HostPanes of a controller's node in the picker tests. It serves the controller's panes over
// its tmux, and carries out each picker action as the node's open_pane op does: an action that opens or jumps to a pane
// answers the pane it reached, and otherwise the active pane of the session the action reached is looked up. A tmux
// with no server running wraps node.ErrNoServer and opens nothing.
type pickerPanes struct {
	tmux *tmuxctl.Client
	cfg  open.Config
}

// Handler serves the panes of the test's tmux as the node serves them.
func (p pickerPanes) Handler() http.Handler {
	_, handler := server.HostPanesHandler(server.HostPanesConfig{
		Tmux: p.tmux, Host: routingController, NewTimer: neverTimer,
	})
	return handler
}

// Watch waits for its context, since no picker test watches the controller's panes.
func (pickerPanes) Watch(ctx context.Context, _ func(node.PaneEvent) error) error {
	<-ctx.Done()
	return fmt.Errorf("the picker test's watch ends: %w", ctx.Err())
}

// DeclinePane refuses, since no picker test declines a pane's question.
func (pickerPanes) DeclinePane(context.Context, string, string) error {
	return errors.New("no picker test declines a pane")
}

// Open carries out the picker action req names, or only looks up the pane of req's session, and answers with the
// session and pane reached and whether the action ran.
func (p pickerPanes) Open(ctx context.Context, req *fleetv1.OpenPane) (*fleetv1.OpenAnswer, error) {
	if _, err := p.tmux.ListPanes(ctx); err != nil {
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "error connecting to") {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("%w: %w", node.ErrNoServer, err)
		}
		return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: list panes: %w", err)
	}
	answer := &fleetv1.OpenAnswer{Session: req.GetSession(), Acted: true}
	if action := req.GetAction(); action != nil {
		target, err := open.ExecuteAction(ctx, p.cfg, open.Action{
			Kind:    node.ActionKindOf(action.GetKind()),
			Pane:    action.GetPane(),
			Dir:     action.GetDir(),
			Prompt:  action.GetPrompt(),
			Session: action.GetSession(),
		})
		if err != nil {
			return &fleetv1.OpenAnswer{}, fmt.Errorf("panehost: picker action: %w", err)
		}
		answer.Session, answer.Pane = target.Session, target.Pane
	}
	if answer.Pane == "" {
		out, err := p.tmux.Run(ctx, "display-message", "-p", "-t", "="+answer.Session+":", "#{pane_id}")
		if err != nil {
			return answer, fmt.Errorf("panehost: session %q pane: %w", answer.Session, err)
		}
		answer.Pane = strings.TrimSpace(out)
	}
	return answer, nil
}

// startControllerNode runs the host loop of the controller's own node on rig until the test ends: fleetagent.Take for
// routingController, with its panes served by panes. It is the host loop that startHost runs for routingHost, under the
// controller's name, so each call and Work the controller's panes take comes through the controller's inbox.
func startControllerNode(t *testing.T, rig *paneWorkRig, panes node.HostPanes) {
	t.Helper()
	agent, err := node.NewAgent(node.AgentConfig{Holders: holderhost.NewLocal(holderhost.LocalConfig{}), Panes: panes})
	if err != nil {
		t.Fatalf("node agent of %s: %v", routingController, err)
	}
	cfg := fleetagent.Config{
		Host: routingController,
		Fleet: fleetv1connect.NewFleetClient(
			&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingController}}, rig.url,
		),
		HostWork: agent,
		Panes:    panes,
		Folders:  func() ([]string, []string) { return nil, nil },
		StateDir: t.TempDir(),
		Clock:    quietClock{},
		Logger:   slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("take of %s: %v", routingController, err)
		}
	})
}

// beatClock is the clock of a reporter in a test. Its After returns beats, on which the test sends one tick for each
// heartbeat the reporter is to send, so no timer runs.
type beatClock struct {
	beats chan time.Time
}

// After returns the channel the test sends each tick on.
func (c beatClock) After(time.Duration) <-chan time.Time {
	return c.beats
}

// awaitControllerNode waits until the open Take of routingController takes the rig's calls: until a call of the
// controller is no longer refused as unavailable.
func awaitControllerNode(t *testing.T, rig *paneWorkRig) {
	t.Helper()
	probe := &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &orreryv1.ScreenRequest{Pane: routingPane}}}
	waittest.Until(t, nil, "host "+routingController+" takes its work", func() bool {
		_, err := rig.fleet.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{
			Host: routingController, Work: probe,
		}))
		return connect.CodeOf(err) != connect.CodeUnavailable
	})
}

// controllerServe returns the guarded handler of a controller named routingController that admits allowedLogin, serves
// its panes from the reports stored at path, routes its calls to the hosts named by hosts through fleet, and runs over
// tmux. It takes the picker configuration picker, when non-nil.
func controllerServe(
	t *testing.T, tmux *tmuxctl.Client, path string, fleet fleetv1connect.HostsClient, hosts []string,
	picker func() (open.Config, error),
) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		Tmux:     tmux,
		Push:     newPushStore(t),
		HostName: routingController,
		Hosts:    hosts,
		Fleet:    fleet,
		Sessions: store.NewReader(path),
		Now:      reportNow,
		Picker:   picker,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// heartbeatWithPanes returns a heartbeat that reports panes, and no folders.
func heartbeatWithPanes(panes ...*orreryv1.Pane) *fleetv1.Heartbeat {
	heartbeat := &fleetv1.Heartbeat{}
	for _, pane := range panes {
		heartbeat.Panes = append(heartbeat.Panes, &fleetv1.HostPane{Pane: pane})
	}
	return heartbeat
}

// TestControllerPanesThroughNodeList lists the panes of a controller and of another host from the reports each stored,
// and no tmux that serve runs: a pane live on the controller's tmux that its node has not reported is not listed.
func TestControllerPanesThroughNodeList(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	startSession(t, tmux, "unreported", longCommand)
	path := seedReports(t,
		storedReport{
			host: routingController, heard: time.Unix(reportUnix, 0),
			heartbeat: heartbeatWithPanes(&orreryv1.Pane{Id: "%3", Session: "controller-session"}),
		},
		storedReport{
			host: routingHost, heard: time.Unix(reportUnix, 0),
			heartbeat: heartbeatWithPanes(&orreryv1.Pane{Id: "%4", Session: "host-session"}),
		},
	)
	handler := controllerServe(t, tmux, path, nil, []string{routingHost}, nil)

	got := map[string]string{}
	for _, pane := range listPanes(t, handler) {
		got[pane.GetId()] = pane.GetHost()
	}
	want := map[string]string{"%3": routingController, "%4": routingHost}
	if !maps.Equal(got, want) {
		t.Fatalf("Panes.List hosts by pane = %v, want %v: each host's panes from its stored report, and none from tmux",
			got, want)
	}
}

// TestControllerPanesThroughNodeReportsReachStore runs the reporter of the controller's node over the rig's Fleet, and
// sends it one tick. The heartbeat it sends lists the controller's pane, which reaches the store, so serve lists the pane
// from the store under the controller's name.
func TestControllerPanesThroughNodeReportsReachStore(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	startSession(t, tmux, "reported", longCommand)
	rig := newPaneWorkRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	beats := make(chan time.Time)
	reporting := make(chan error, 1)
	go func() {
		reporting <- fleetagent.Report(ctx, fleetagent.Config{
			Host: routingController,
			Fleet: fleetv1connect.NewFleetClient(
				&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingController}}, rig.url,
			),
			Panes:    pickerPanes{tmux: tmux, cfg: open.Config{}},
			Folders:  func() ([]string, []string) { return nil, nil },
			StateDir: t.TempDir(),
			Clock:    beatClock{beats: beats},
			Now:      reportNow,
			Logger:   slog.New(slog.DiscardHandler),
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-reporting; err != nil {
			t.Errorf("report of %s: %v", routingController, err)
		}
	})
	beats <- time.Time{}

	want := paneID(t, tmux, "reported")
	handler := controllerServe(t, tmux, rig.path, rig.fleet, []string{routingHost}, nil)
	waittest.Until(t, nil, "the controller's node reports its pane to the store", func() bool {
		for _, pane := range listPanes(t, handler) {
			if pane.GetId() == want && pane.GetHost() == routingController {
				return true
			}
		}
		return false
	})
}

// hostsRecorder is the Hosts service of a controller's fleet in the call tests. It answers each Call with a screen,
// each Send as queued, and each Watch with one delta that it then holds open, and it records the host each call names.
type hostsRecorder struct {
	fleetv1connect.UnimplementedHostsHandler
	mu    sync.Mutex
	hosts []string
}

// note records a call that names host.
func (h *hostsRecorder) note(host string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hosts = append(h.hosts, host)
}

// namedHosts returns the host of each call recorded so far, in arrival order.
func (h *hostsRecorder) namedHosts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.hosts...)
}

// Call records the host of req and answers with a screen.
func (h *hostsRecorder) Call(
	_ context.Context,
	req *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	h.note(req.Msg.GetHost())
	return connect.NewResponse(&fleetv1.HostsCallResponse{Result: &fleetv1.Result{
		Ok:     true,
		Answer: &fleetv1.Result_Screen{Screen: &orreryv1.ScreenResponse{Screen: []byte("synthetic screen")}},
	}}), nil
}

// Send records the host of req and answers queued, with no Result.
func (h *hostsRecorder) Send(
	_ context.Context,
	req *connect.Request[fleetv1.HostsSendRequest],
) (*connect.Response[fleetv1.HostsSendResponse], error) {
	h.note(req.Msg.GetHost())
	return connect.NewResponse(&fleetv1.HostsSendResponse{}), nil
}

// Watch records the host of req, sends one delta, and holds the stream open until its context ends.
func (h *hostsRecorder) Watch(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsWatchRequest],
	stream *connect.ServerStream[fleetv1.HostsWatchResponse],
) error {
	h.note(req.Msg.GetHost())
	if err := stream.Send(&fleetv1.HostsWatchResponse{Delta: &orreryv1.WatchConversationResponse{}}); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

// hostsFleet serves service as a Hosts service on a test server, and returns the Hosts client of that server.
func hostsFleet(t *testing.T, service fleetv1connect.HostsHandler) fleetv1connect.HostsClient {
	t.Helper()
	path, handler := fleetv1connect.NewHostsHandler(service)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fleetv1connect.NewHostsClient(srv.Client(), srv.URL)
}

// TestControllerPanesThroughNodeCalls makes each call of a controller pane that serve still forwards, with Host set to
// the controller, and requires that each one reach the Hosts client under the controller's name.
func TestControllerPanesThroughNodeCalls(t *testing.T) {
	t.Parallel()
	recorder := &hostsRecorder{}
	fleet := hostsFleet(t, recorder)
	tmux := newTmuxServer(t)
	startSession(t, tmux, "controller", longCommand)
	path := seedReports(t)
	client := panesClient(t, controllerServe(t, tmux, path, fleet, []string{routingHost}, nil))

	if _, err := client.Screen(t.Context(), connect.NewRequest(&orreryv1.ScreenRequest{
		Pane: routingPane, Host: routingController,
	})); err != nil {
		t.Fatalf("Panes.Screen of the controller's pane: %v", err)
	}
	if _, err := client.MarkSeen(t.Context(), connect.NewRequest(&orreryv1.MarkSeenRequest{
		Pane: routingPane, Host: routingController,
	})); err != nil {
		t.Fatalf("Panes.MarkSeen of the controller's pane: %v", err)
	}
	stream := openConversation(t, client, &orreryv1.WatchConversationRequest{
		Pane: routingPane, Host: routingController,
	})
	stream.next(t)

	want := []string{routingController, routingController, routingController}
	if got := recorder.namedHosts(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the Hosts client saw calls naming %v, want %v", got, want)
	}
}

// failingWatchHosts is a Hosts service whose Watch sends one delta and then fails, as the Hosts service does when the
// host's stream fails: with the Connect code and message of the host's failed Result.
type failingWatchHosts struct {
	fleetv1connect.UnimplementedHostsHandler
}

// Watch sends one delta, then fails the stream internal with the host's message.
func (failingWatchHosts) Watch(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsWatchRequest],
	stream *connect.ServerStream[fleetv1.HostsWatchResponse],
) error {
	if err := stream.Send(&fleetv1.HostsWatchResponse{Delta: &orreryv1.WatchConversationResponse{}}); err != nil {
		return err
	}
	return connect.NewError(connect.CodeInternal, errors.New("internal server error"))
}

// TestControllerPanesThroughNodeWatchFailureReachesClient makes a pane's WatchConversation through serve, whose host's
// stream fails after its first delta, and requires that the client's stream end with the host's code and message, not
// cleanly, so the client can say why the conversation does not load.
func TestControllerPanesThroughNodeWatchFailureReachesClient(t *testing.T) {
	t.Parallel()
	fleet := hostsFleet(t, failingWatchHosts{})
	tmux := newTmuxServer(t)
	startSession(t, tmux, "controller", longCommand)
	path := seedReports(t)
	client := panesClient(t, controllerServe(t, tmux, path, fleet, []string{routingHost}, nil))

	stream := openConversation(t, client, &orreryv1.WatchConversationRequest{
		Pane: routingPane, Host: routingController,
	})
	stream.next(t)
	err := stream.end(t)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInternal ||
		connectErr.Message() != "internal server error" {
		t.Fatalf("stream ended with %v, want internal with the host's message", err)
	}
}

// TestControllerPanesThroughNodePickerOpen runs a picker row on the controller, and requires that its open reaches the
// controller's inbox as an open_pane Work, carried out by the controller's own node.
func TestControllerPanesThroughNodePickerOpen(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	root := t.TempDir()
	paneDir := t.TempDir()
	startPickerDirSession(t, tmux, paneDir)
	claude, runs := installPickerClaude(t, "pane d1\ntask: no\n", false)
	cfg := pickerConfig(tmux, claude, root)
	picker := func() (open.Config, error) { return cfg, nil }
	rig := newPaneWorkRig(t)
	startControllerNode(t, rig, pickerPanes{tmux: tmux, cfg: cfg})
	awaitControllerNode(t, rig)
	handler := controllerServe(t, tmux, seedReports(t), rig.fleet, []string{routingHost}, picker)

	rows := askRows(t, handler, "example text")
	if len(rows) == 0 || rows[0].GetKind() != "pane" || rows[0].GetDir() != paneDir {
		t.Fatalf("rows = %d, want a pane row for %s first", len(rows), paneDir)
	}
	pane := runPane(t, handler, rows[0].GetToken())
	awaitClaudeRuns(t, tmux, runs, 2, pane)
	if got := rig.inboxKinds(t, routingController)["open_pane"]; got != 1 {
		t.Fatalf("the controller's inbox holds %d open_pane items, want 1", got)
	}
}
