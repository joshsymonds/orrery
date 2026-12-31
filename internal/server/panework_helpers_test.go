package server_test

import (
	"context"

	"github.com/joshsymonds/vada/internal/store/pgtest"

	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleetagent"
	"github.com/joshsymonds/vada/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	fleetv1connect "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/storetest"
	"github.com/joshsymonds/vada/internal/tmuxctl"
	"github.com/joshsymonds/vada/internal/waittest"
)

// paneWorkHeard returns the time the controller last heard routingHost's heartbeat at, which the pane work tests' keeper
// dates each report and each inbox item at.
func paneWorkHeard() time.Time {
	return time.Unix(1794300000, 0)
}

// paneWorkRig is the controller side of the pane work tests. It is a real fleetctl.Keeper over a new store in a
// temporary directory, served through enginehost's Hosts and Fleet handlers on a test server. fleet is the Hosts client
// that a controller's Config.Fleet is set to. A controller's Config.Hosts names routingHost. dials counts the
// connections that reach the fake agent of routingHost, which a controller holds no address of, so a test that counts
// zero dials has sent no call to the agent.
type paneWorkRig struct {
	liveSeen server.LiveSeenReporter
	fleet    fleetv1connect.HostsClient
	url      string
	path     string
	st       *store.Store
	keeper   *fleetctl.Keeper
	dials    *atomic.Int64
	// watches counts the WatchConversation calls that the host's Panes serve, once startHostWith has run.
	watches *watchCounter
	// armed receives a signal each time the keeper arms a timer, which a call does only when it waits on a host.
	armed chan struct{}
	// queued receives a signal each time the keeper queues an item in a host's inbox. The signal is sent after the store
	// write that queues the item, so a wait that reads the inbox after a signal sees every item queued before it.
	queued chan struct{}
}

// watchCounter is the handler of a host's Panes, and counts the WatchConversation calls it is still serving. A call is
// counted from the start of its handler to the handler's return, so a count of zero means the host holds no watch open.
type watchCounter struct {
	handler http.Handler
	running atomic.Int64
}

// ServeHTTP serves req through the handler, and counts it while it runs when it is a WatchConversation call.
func (c *watchCounter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == vadav1connect.PanesWatchConversationProcedure {
		c.running.Add(1)
		defer c.running.Add(-1)
	}
	c.handler.ServeHTTP(w, req)
}

// hostWatches returns how many WatchConversation calls the host's Panes are still serving.
func (r *paneWorkRig) hostWatches() int64 {
	return r.watches.running.Load()
}

// newPaneWorkRig returns a paneWorkRig whose keeper never fires a timer. No host loop runs for routingHost until
// startHost, so until then the host holds no Take.
func newPaneWorkRig(t *testing.T) *paneWorkRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vada.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	})
	armed := make(chan struct{}, 1)
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    paneWorkHeard,
		Logger: slog.New(slog.DiscardHandler),
		After: func(time.Duration) <-chan time.Time {
			select {
			case armed <- struct{}{}:
			default:
			}
			return make(chan time.Time)
		},
	})
	srv := httptest.NewServer(enginehost.NewHandler(enginehost.ServeConfig{
		Fleet: &enginehost.Fleet{Keeper: keeper, Work: keeper},
	}))
	t.Cleanup(srv.Close)
	queued := make(chan struct{}, 1)
	keeper.OnQueued(func(string, int64) {
		select {
		case queued <- struct{}{}:
		default:
		}
	})
	return &paneWorkRig{
		fleet:  fleetv1connect.NewHostsClient(srv.Client(), srv.URL),
		url:    srv.URL,
		path:   path,
		st:     st,
		keeper: keeper,
		dials:  dialCounter(t),
		armed:  armed,
		queued: queued,
	}
}

// startHost runs the host loop of routingHost until the test ends: fleetagent.Take for routingHost, with its Panes
// over the tmux server tmux, as the agent of a host serves its panes. Each Work the rig queues for the host is carried
// out there, and its Result is reported back to the rig.
func (r *paneWorkRig) startHost(t *testing.T, tmux *tmuxctl.Client) {
	t.Helper()
	r.startHostWith(t, tmux, neverTimer)
}

// startHostWith is startHost with the keepalive timers of the host's streams armed through newTimer.
func (r *paneWorkRig) startHostWith(
	t *testing.T, tmux *tmuxctl.Client, newTimer func(time.Duration) (<-chan time.Time, func() bool),
) {
	t.Helper()
	_, handler := server.HostPanesHandler(server.HostPanesConfig{
		Tmux: tmux, Host: routingHost, NewTimer: newTimer, LiveSeen: r.liveSeen,
	})
	r.watches = &watchCounter{handler: handler}
	cfg := fleetagent.Config{
		Host: routingHost,
		Fleet: fleetv1connect.NewFleetClient(
			&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingHost}}, r.url,
		),
		Panes:    routingPanes{handler: r.watches},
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
			t.Errorf("take of %s: %v", routingHost, err)
		}
	})
}

// awaitHost waits until the open Take of routingHost takes the rig's calls: until a call of the host is no longer
// refused as unavailable. A call refused that way queues nothing, so the probe leaves an item in the rig's inbox only
// once the host takes it. A test takes its counts of the inbox after awaitHost returns.
func (r *paneWorkRig) awaitHost(t *testing.T) {
	t.Helper()
	probe := &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &vadav1.ScreenRequest{Pane: routingPane}}}
	waittest.Until(t, nil, "host "+routingHost+" takes its work", func() bool {
		_, err := r.fleet.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{
			Host: routingHost, Work: probe,
		}))
		if connect.CodeOf(err) == connect.CodeUnavailable {
			return false
		}
		if err != nil {
			t.Fatalf("probe of host %s: %v", routingHost, err)
		}
		return true
	})
}

// awaitTake waits until the open Take of routingHost takes the rig's calls: until a call of the host is no longer
// refused as unavailable. Any other answer counts as taken, so the host need not hold the pane the probe names.
func (r *paneWorkRig) awaitTake(t *testing.T) {
	t.Helper()
	waittest.Until(t, nil, "host "+routingHost+" takes its work", func() bool {
		_, err := r.fleet.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{
			Host: routingHost,
			Work: &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &vadav1.ScreenRequest{Pane: routingPane}}},
		}))
		return connect.CodeOf(err) != connect.CodeUnavailable
	})
}

// openWatches returns the ids, in decimal, of the watch_conversation items of routingHost that no Result has settled
// yet, in id order.
func (r *paneWorkRig) openWatches(t *testing.T) []string {
	t.Helper()
	items, err := r.st.UnsettledWork(t.Context(), routingHost)
	if err != nil {
		t.Fatalf("read the unsettled work of %s: %v", routingHost, err)
	}
	var ids []string
	for _, item := range items {
		if item.Kind == fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION {
			ids = append(ids, strconv.FormatInt(item.ID, 10))
		}
	}
	return ids
}

// pushDelta reports one delta of the watch id from routingHost, as the host's loop reports each delta it reads, and
// returns the error the controller answers with.
func (r *paneWorkRig) pushDelta(t *testing.T, watch string) error {
	t.Helper()
	host := fleetv1connect.NewFleetClient(
		&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingHost}}, r.url,
	)
	_, err := host.Report(t.Context(), connect.NewRequest(&fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_PaneDelta{PaneDelta: &fleetv1.PaneDelta{
			Watch: watch, Delta: &vadav1.WatchConversationResponse{},
		}},
	}))
	return err
}

// reportHeard stores a heartbeat from routingHost that speaks the controller's protocol, which the controller hears at
// paneWorkHeard. A heartbeat of another protocol would make routingHost behind.
func (r *paneWorkRig) reportHeard(t *testing.T) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: fleetctl.ProtocolVersion},
	}}
	if _, err := r.keeper.Report(t.Context(), routingHost, req); err != nil {
		t.Fatalf("Report of the heartbeat of %s: %v", routingHost, err)
	}
}

// inboxKinds returns how many items of each kind host has queued in the rig's inbox, settled or not, keyed by the name
// of the kind, as the Work's oneof field names it. A kind with none is absent. It reads the store's file, since the
// store offers no count of settled items.
func (r *paneWorkRig) inboxKinds(t *testing.T, host string) map[string]int {
	t.Helper()
	db, err := pgtest.Open(t, r.path)
	if err != nil {
		t.Fatalf("open store for the inbox: %v", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close store for the inbox: %v", closeErr)
		}
	}()
	rows, err := db.QueryContext(
		t.Context(), "SELECT kind, COUNT(*) FROM host_inbox WHERE host = $1 GROUP BY kind", host,
	)
	if err != nil {
		t.Fatalf("count the inbox of %s: %v", host, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Errorf("close the inbox rows: %v", closeErr)
		}
	}()
	counts := make(map[string]int)
	for rows.Next() {
		var kind int64
		var n int
		if err = rows.Scan(&kind, &n); err != nil {
			t.Fatalf("read the inbox of %s: %v", host, err)
		}
		counts[kindNameOf(kind)] = n
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read the inbox of %s: %v", host, err)
	}
	return counts
}

// kindNameOf returns the name of the inbox kind that a host_inbox row stores as kind, which is the number of a
// WorkKind.
func kindNameOf(kind int64) string {
	return strings.ToLower(strings.TrimPrefix(fleetv1.WorkKind(kind).String(), "WORK_KIND_"))
}

// inboxQueued returns the items each kind gained between the inbox counts before and after, and a kind that gained none is
// absent.
func inboxQueued(before, after map[string]int) map[string]int {
	gained := make(map[string]int)
	for kind, n := range after {
		if d := n - before[kind]; d != 0 {
			gained[kind] = d
		}
	}
	return gained
}

// dialCounter serves a loopback listener for the fake agent of routingHost, which counts and closes each connection it
// accepts, and returns the count of the connections it accepted. A controller holds no address of the agent, so no call
// of a controller dials it. The listener is closed at the test's end.
func dialCounter(t *testing.T) *atomic.Int64 {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dials := &atomic.Int64{}
	served := make(chan struct{})
	go func() {
		defer close(served)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			dials.Add(1)
			if closeErr := conn.Close(); closeErr != nil {
				t.Errorf("close a dialed connection: %v", closeErr)
			}
		}
	}()
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close the fake agent: %v", closeErr)
		}
		<-served
	})
	return dials
}

// hostTransport is the http.RoundTripper of a host loop's client. It sets Vada-Host to host on each request, as the
// relay sets it for the calls of a host.
type hostTransport struct {
	base http.RoundTripper
	host string
}

// RoundTrip sends a copy of req with Vada-Host set to the host.
func (h hostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(protocol.HeaderHost, h.host)
	return h.base.RoundTrip(clone)
}

// answerAtOnce runs call and returns its answer. It fails the test when the call waits on a timer instead, since a call
// that waits arms the rig's keeper first, and the arming is seen before the call can answer. Any arming from before the
// call is cleared first.
func answerAtOnce[T any](t *testing.T, armed <-chan struct{}, what string, call func() (T, error)) (T, error) {
	t.Helper()
	select {
	case <-armed:
	default:
	}
	type answer struct {
		value T
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		value, err := call()
		done <- answer{value: value, err: err}
	}()
	select {
	case got := <-done:
		return got.value, got.err
	case <-armed:
		t.Fatalf("%s waits on a timer, want an answer at once", what)
	}
	var zero T
	return zero, nil
}
